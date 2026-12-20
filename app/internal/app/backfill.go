package app

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"

	"github.com/maxghenis/openmessage/internal/client"
	"github.com/maxghenis/openmessage/internal/db"
)

const (
	recentReconcileConversationLimit = 50
	recentReconcileMessageLimit      = 30
	recentReconcileMaxPages          = 4
)

// orphanContactDiscoveryEnabled reports whether deep backfill should run
// Phase C (contact-based orphan discovery).
//
// Phase C calls GetOrCreateConversation for every contact without prior
// message history. Google Messages treats GetOrCreateConversation as a
// thread-creation call: for each contact that has no existing thread, an
// empty SMS thread is created on the user's phone. For users who only want
// a deep history sync, that is an unwanted side effect.
//
// Phase C is therefore opt-in. Set OPENMESSAGES_BACKFILL_DISCOVER_ORPHANS=1
// (or "true"/"yes"/"on") to enable. Default is disabled.
func orphanContactDiscoveryEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("OPENMESSAGES_BACKFILL_DISCOVER_ORPHANS"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func (a *App) abortBackfillForGoogleAuthError(err error, phase, detail string) bool {
	if !a.HandleGoogleAuthExpiredError(err) {
		return false
	}
	if detail != "" {
		a.BackfillProgress.addError(detail)
	}
	a.Logger.Warn().Err(err).Str("phase", phase).Msg("Deep backfill aborted because Google auth expired")
	return true
}

// Backfill fetches existing conversations and recent messages from
// Google Messages and stores them in the local database.
func (a *App) Backfill() error {
	if !a.beginBackfill() {
		return fmt.Errorf("backfill already running")
	}
	defer a.endBackfill()

	gm, clientToken := a.currentBackfillClient()
	if gm == nil {
		return fmt.Errorf("client not connected")
	}

	a.Logger.Info().Msg("Starting backfill of conversations and messages")

	resp, err := gm.ListConversationsWithCursor(100, gmproto.ListConversationsRequest_INBOX, nil)
	if err != nil {
		a.HandleGoogleAuthExpiredError(err)
		return fmt.Errorf("list conversations: %w", err)
	}

	convos := resp.GetConversations()
	a.Logger.Info().Int("count", len(convos)).Msg("Fetched conversations")

	for _, conv := range convos {
		client.ApplyGoogleFolderStatus(conv, gmproto.ListConversationsRequest_INBOX)
		convID := client.ConversationID(conv)
		var prevTS int64
		if convID != "" {
			if existing, err := a.Store.GetConversation(convID); err == nil && existing != nil {
				prevTS = existing.LastMessageTS
			}
		}
		googleTS := client.ConversationRecencyMS(conv)
		if err := a.storeConversation(conv); err != nil {
			a.Logger.Error().Err(err).Str("conv_id", convID).Msg("Failed to store conversation")
			continue
		}
		if convID == "" {
			continue
		}
		// Google's preview time moved past the local copy (the Dec 2026 id
		// change left field 5 frozen). Page until the stored messages, the
		// same limit as recent reconcile: 30 per page, 4 pages.
		if googleTS > prevTS {
			a.Logger.Info().
				Str("conv_id", convID).
				Int64("google_ms", googleTS).
				Int64("local_ms", prevTS).
				Msg("Backfill refetching messages newer than the local copy")
			if _, aborted := a.reconcileRecentConversationMessages(gm, convID, clientToken); aborted {
				return fmt.Errorf("fetch messages %s: client disconnected", convID)
			}
			continue
		}

		msgResp, err := gm.FetchMessages(convID, 20, nil)
		if err != nil {
			if a.HandleGoogleAuthExpiredError(err) {
				return fmt.Errorf("fetch messages %s: %w", convID, err)
			}
			a.Logger.Warn().Err(err).Str("conv_id", convID).Msg("Failed to fetch messages")
			continue
		}

		for _, msg := range msgResp.GetMessages() {
			a.storeMessage(msg)
		}
	}

	a.Logger.Info().Int("conversations", len(convos)).Msg("Backfill complete")
	a.emitConversationsChange()
	a.emitMessagesChange("")
	return nil
}

// DeepBackfill fetches ALL conversations from ALL folders with cursor pagination,
// fetches ALL messages for each conversation, and discovers conversations via
// contacts that may not appear in any folder listing.
func (a *App) DeepBackfill() {
	if !a.beginBackfill() {
		a.Logger.Warn().Msg("Deep backfill already running")
		return
	}
	a.deepBackfill()
}

func (a *App) deepBackfill() {
	defer a.endBackfill()

	gm, clientToken := a.currentBackfillClient()
	if gm == nil {
		a.Logger.Error().Msg("Deep backfill: client not connected")
		return
	}

	a.BackfillProgress.reset()
	defer a.BackfillProgress.finish()

	a.Logger.Info().Msg("Starting deep backfill of all messages")

	// Phase A: Paginate ALL folders to discover conversations
	seen := map[string]bool{}
	folders := []gmproto.ListConversationsRequest_Folder{
		gmproto.ListConversationsRequest_INBOX,
		gmproto.ListConversationsRequest_ARCHIVE,
		gmproto.ListConversationsRequest_SPAM_BLOCKED,
	}

	for _, folder := range folders {
		n, aborted := a.paginateFolder(gm, folder, seen, clientToken)
		if aborted {
			a.emitConversationsChange()
			a.emitMessagesChange("")
			return
		}
		a.BackfillProgress.add(0, 0, 0, 1)
		a.Logger.Info().
			Str("folder", folder.String()).
			Int("conversations", n).
			Msg("Deep backfill: folder scan complete")
	}

	// Phase B: Deep backfill messages for each discovered conversation
	a.BackfillProgress.setPhase(BackfillPhaseMessages)

	for convID := range seen {
		n, aborted := a.deepBackfillConversationWithToken(gm, convID, clientToken)
		a.BackfillProgress.add(0, n, 0, 0)
		if aborted {
			a.emitConversationsChange()
			a.emitMessagesChange("")
			return
		}
	}

	// Phase C: Contact-based discovery for orphan phone numbers.
	// Off by default because GetOrCreateConversation creates an empty SMS
	// thread on the user's phone for each contact lacking one. Opt in via
	// OPENMESSAGES_BACKFILL_DISCOVER_ORPHANS=1.
	if orphanContactDiscoveryEnabled() {
		a.BackfillProgress.setPhase(BackfillPhaseContacts)
		if a.discoverFromContacts(gm, seen, clientToken) {
			a.emitConversationsChange()
			a.emitMessagesChange("")
			return
		}
	} else {
		a.Logger.Info().
			Msg("Skipping Phase C (orphan-contact discovery); set OPENMESSAGES_BACKFILL_DISCOVER_ORPHANS=1 to enable. Note: enabling creates empty SMS threads for contacts without prior message history.")
	}

	progress := a.BackfillProgress.snapshot()
	a.Logger.Info().
		Int("conversations", progress.ConversationsFound).
		Int("messages", progress.MessagesFound).
		Int("contacts_checked", progress.ContactsChecked).
		Int("errors", progress.Errors).
		Msg("Deep backfill complete")
	a.emitConversationsChange()
	a.emitMessagesChange("")
}

func (a *App) deepBackfillShouldAbort(clientToken any, phase string) bool {
	if clientToken == nil || a.backfillClientStillCurrent(clientToken) {
		return false
	}
	a.Logger.Warn().Str("phase", phase).Msg("Deep backfill aborted because client changed or disconnected")
	return true
}

// paginateFolder fetches all conversations in a folder using cursor pagination.
// It stores each conversation and adds its ID to the seen map. Returns the
// number of new conversations found in this folder.
func (a *App) paginateFolder(gm GMClient, folder gmproto.ListConversationsRequest_Folder, seen map[string]bool, clientToken any) (int, bool) {
	found := 0
	var cursor *gmproto.Cursor

	for {
		if a.deepBackfillShouldAbort(clientToken, "folders") {
			return found, true
		}
		resp, err := gm.ListConversationsWithCursor(100, folder, cursor)
		if err != nil {
			if a.abortBackfillForGoogleAuthError(err, "folders", fmt.Sprintf("list %s: %v", folder.String(), err)) {
				return found, true
			}
			a.Logger.Error().Err(err).Str("folder", folder.String()).Msg("Deep backfill: list conversations failed")
			a.BackfillProgress.addError(fmt.Sprintf("list %s: %v", folder.String(), err))
			break
		}

		convos := resp.GetConversations()
		if len(convos) == 0 {
			break
		}

		batchFound := 0
		batchErrors := 0
		for _, conv := range convos {
			client.ApplyGoogleFolderStatus(conv, folder)
			convID := client.ConversationID(conv)
			if convID == "" {
				client.LogSkippedConversation(a.Logger, conv)
				continue
			}
			if seen[convID] {
				continue
			}
			seen[convID] = true
			found++

			if err := a.storeConversation(conv); err != nil {
				a.Logger.Error().Err(err).Str("conv_id", convID).Msg("Deep backfill: store conversation failed")
				batchErrors++
				continue
			}
			batchFound++
		}
		a.BackfillProgress.add(batchFound, 0, 0, 0)
		if batchErrors > 0 {
			// Record count but don't spam ErrorDetails with per-conversation store failures
			for range batchErrors {
				a.BackfillProgress.addError("")
			}
		}

		cursor = resp.GetCursor()
		if cursor == nil {
			break
		}

		a.Logger.Debug().
			Str("folder", folder.String()).
			Int("batch", len(convos)).
			Int("found_so_far", found).
			Msg("Deep backfill: fetched conversation batch")
	}

	return found, false
}

// deepBackfillConversation fetches all messages in a conversation using cursor pagination.
func (a *App) deepBackfillConversation(gm GMClient, convID string) int {
	total, _ := a.deepBackfillConversationWithToken(gm, convID, nil)
	return total
}

func (a *App) deepBackfillConversationWithToken(gm GMClient, convID string, clientToken any) (int, bool) {
	total := 0
	var cursor *gmproto.Cursor

	for {
		if a.deepBackfillShouldAbort(clientToken, "messages") {
			return total, true
		}
		resp, err := gm.FetchMessages(convID, 50, cursor)
		if err != nil {
			if a.abortBackfillForGoogleAuthError(err, "messages", fmt.Sprintf("fetch messages %s: %v", convID, err)) {
				return total, true
			}
			a.Logger.Warn().Err(err).Str("conv_id", convID).Msg("Deep backfill: fetch messages failed")
			a.BackfillProgress.addError(fmt.Sprintf("fetch messages %s: %v", convID, err))
			break
		}

		msgs := resp.GetMessages()
		if len(msgs) == 0 {
			break
		}

		for _, msg := range msgs {
			a.storeMessage(msg)
			total++
		}

		cursor = resp.GetCursor()
		if cursor == nil {
			break
		}

		a.Logger.Debug().
			Str("conv_id", convID).
			Int("batch", len(msgs)).
			Int("total_so_far", total).
			Msg("Deep backfill: fetched message batch")
	}

	if total > 0 {
		a.Logger.Info().
			Str("conv_id", convID).
			Int("messages", total).
			Msg("Deep backfill: conversation complete")
	}

	return total, false
}

// discoverFromContacts lists all contacts and tries to find conversations
// for phone numbers not already seen in the folder scan.
func (a *App) discoverFromContacts(gm GMClient, seen map[string]bool, clientToken any) bool {
	if a.deepBackfillShouldAbort(clientToken, "contacts") {
		return true
	}
	contactsResp, err := gm.ListContacts()
	if err != nil {
		if a.abortBackfillForGoogleAuthError(err, "contacts", fmt.Sprintf("list contacts: %v", err)) {
			return true
		}
		a.Logger.Warn().Err(err).Msg("Deep backfill: list contacts failed")
		a.BackfillProgress.addError(fmt.Sprintf("list contacts: %v", err))
		return false
	}

	contacts := contactsResp.GetContacts()
	a.Logger.Info().Int("count", len(contacts)).Msg("Deep backfill: checking contacts for orphan conversations")

	for _, contact := range contacts {
		if a.deepBackfillShouldAbort(clientToken, "contacts") {
			return true
		}
		num := contact.GetNumber()
		if num == nil || num.GetNumber() == "" {
			continue
		}
		phone := num.GetNumber()

		a.BackfillProgress.add(0, 0, 1, 0)

		convResp, err := gm.GetOrCreateConversation(&gmproto.GetOrCreateConversationRequest{
			Numbers: []*gmproto.ContactNumber{
				{
					MysteriousInt: 2,
					Number:        phone,
					Number2:       phone,
				},
			},
		})
		if err != nil {
			if a.abortBackfillForGoogleAuthError(err, "contacts", fmt.Sprintf("get or create conversation %s: %v", phone, err)) {
				return true
			}
			a.Logger.Debug().Err(err).Str("phone", phone).Msg("Deep backfill: GetOrCreateConversation failed for contact")
			a.BackfillProgress.addError("")
			continue
		}

		conv := convResp.GetConversation()
		if conv == nil {
			continue
		}

		convID := client.ConversationID(conv)
		if convID == "" {
			client.LogSkippedConversation(a.Logger, conv)
			continue
		}
		if seen[convID] {
			continue
		}
		seen[convID] = true

		if err := a.storeConversation(conv); err != nil {
			a.Logger.Error().Err(err).Str("conv_id", convID).Msg("Deep backfill: store contact conversation failed")
			continue
		}

		n, aborted := a.deepBackfillConversationWithToken(gm, convID, clientToken)
		a.BackfillProgress.add(1, n, 0, 0)
		if aborted {
			return true
		}

		a.Logger.Info().
			Str("phone", phone).
			Str("conv_id", convID).
			Int("messages", n).
			Msg("Deep backfill: discovered conversation via contact")
	}
	return false
}

// BackfillConversationByPhone looks up or creates a conversation for a specific
// phone number, stores it, and deep-backfills all its messages.
func (a *App) BackfillConversationByPhone(phone string) error {
	gm := a.getGMClient()
	if gm == nil {
		return fmt.Errorf("client not connected")
	}

	convResp, err := gm.GetOrCreateConversation(&gmproto.GetOrCreateConversationRequest{
		Numbers: NewContactNumbers([]string{phone}),
	})
	if err != nil {
		a.HandleGoogleAuthExpiredError(err)
		return fmt.Errorf("get or create conversation: %w", err)
	}

	conv := convResp.GetConversation()
	if conv == nil {
		return fmt.Errorf("no conversation returned for %s", phone)
	}

	if err := a.storeConversation(conv); err != nil {
		return fmt.Errorf("store conversation: %w", err)
	}

	convID := client.ConversationID(conv)
	n := a.deepBackfillConversation(gm, convID)
	a.Logger.Info().
		Str("phone", phone).
		Str("conv_id", convID).
		Int("messages", n).
		Msg("Phone backfill complete")
	a.emitConversationsChange()
	a.emitMessagesChange(convID)

	return nil
}

func (a *App) reconcileRecentConversations(reason string) {
	defer a.reconcileRunning.Store(false)

	gm, clientToken := a.currentBackfillClient()
	if gm == nil {
		a.Logger.Warn().Str("reason", reason).Msg("Skipping recent reconcile because client is not connected")
		return
	}

	a.Logger.Info().
		Str("reason", reason).
		Int("conversation_limit", recentReconcileConversationLimit).
		Int("message_limit", recentReconcileMessageLimit).
		Msg("Reconciling recent conversations")

	resp, err := gm.ListConversationsWithCursor(recentReconcileConversationLimit, gmproto.ListConversationsRequest_INBOX, nil)
	if err != nil {
		if a.HandleGoogleAuthExpiredError(err) {
			a.Logger.Warn().Err(err).Str("reason", reason).Msg("Recent reconcile aborted because Google auth expired")
			return
		}
		a.Logger.Warn().Err(err).Str("reason", reason).Msg("Recent reconcile: list conversations failed")
		return
	}

	convos := resp.GetConversations()

	var changed bool
	for _, conv := range convos {
		if !a.backfillClientStillCurrent(clientToken) {
			a.Logger.Warn().Str("reason", reason).Msg("Recent reconcile aborted because client changed or disconnected")
			return
		}

		client.ApplyGoogleFolderStatus(conv, gmproto.ListConversationsRequest_INBOX)
		convID := client.ConversationID(conv)
		if convID == "" {
			client.LogSkippedConversation(a.Logger, conv)
			continue
		}
		if local, err := a.Store.GetConversation(convID); err == nil && local != nil {
			if googleTS := client.ConversationRecencyMS(conv); googleTS > local.LastMessageTS {
				a.Logger.Info().
					Str("conv_id", convID).
					Int64("google_ms", googleTS).
					Int64("local_ms", local.LastMessageTS).
					Msg("Recent reconcile refetching messages newer than the local copy")
			}
		}
		if err := a.storeConversation(conv); err != nil {
			a.Logger.Warn().Err(err).Str("conv_id", convID).Msg("Recent reconcile: store conversation failed")
		} else {
			changed = true
		}

		storedMessages, aborted := a.reconcileRecentConversationMessages(gm, convID, clientToken)
		if aborted {
			a.Logger.Warn().Str("reason", reason).Str("conv_id", convID).Msg("Recent reconcile aborted while fetching messages")
			return
		}
		if storedMessages {
			changed = true
		}
	}

	if a.syncGoogleFolderState(gm, clientToken, "recent_reconcile") {
		changed = true
	}

	if changed {
		a.emitConversationsChange()
		a.emitMessagesChange("")
	}
}

// resolveGoogleConversation is the live-update fallback when Google's
// conversation event omitted archive/spam/trash status.
func (a *App) resolveGoogleConversation(conversationID string) (*gmproto.Conversation, error) {
	gm := a.getGMClient()
	if gm == nil {
		return nil, fmt.Errorf("Google Messages isn't connected")
	}
	return gm.GetConversation(conversationID)
}

// syncGoogleFolderState lists Archive and Spam and re-checks recent local
// threads that disappeared from Google's folders (archived, spam, or
// trashed on the phone). Reports whether local state changed.
func (a *App) syncGoogleFolderState(gm GMClient, clientToken any, reason string) bool {
	if gm == nil || a.Store == nil {
		return false
	}
	seen := map[string]bool{}
	changed := false
	var oldestInboxMS int64
	folders := []struct {
		f     gmproto.ListConversationsRequest_Folder
		count int
		name  string
	}{
		{gmproto.ListConversationsRequest_INBOX, refreshInboxCount, "inbox"},
		{gmproto.ListConversationsRequest_ARCHIVE, refreshFolderCount, "archive"},
		{gmproto.ListConversationsRequest_SPAM_BLOCKED, refreshFolderCount, "spam"},
	}
	for i, fo := range folders {
		if clientToken != nil && !a.backfillClientStillCurrent(clientToken) {
			return changed
		}
		resp, err := gm.ListConversationsWithCursor(fo.count, fo.f, nil)
		if err != nil {
			if a.HandleGoogleAuthExpiredError(err) {
				return changed
			}
			if i == 0 {
				a.Logger.Warn().Err(err).Str("reason", reason).Msg("Folder sync: inbox list failed")
			} else {
				a.Logger.Warn().Err(err).Str("reason", reason).Str("folder", fo.name).Msg("Folder sync: folder list failed")
			}
			continue
		}
		for _, conv := range resp.GetConversations() {
			client.ApplyGoogleFolderStatus(conv, fo.f)
			id := client.ConversationID(conv)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			if fo.name == "inbox" {
				if ts := client.ConversationRecencyMS(conv); ts > 0 && (oldestInboxMS == 0 || ts < oldestInboxMS) {
					oldestInboxMS = ts
				}
			}
			if fo.name == "spam" && !a.Store.ConversationExists(id) {
				continue
			}
			if err := a.storeConversation(conv); err != nil {
				a.Logger.Warn().Err(err).Str("conv_id", id).Str("reason", reason).Msg("Folder sync: store conversation failed")
				continue
			}
			changed = true
		}
	}
	if oldestInboxMS == 0 {
		return changed
	}
	ids, _ := a.Store.VisibleSMSConversationIDsSince(oldestInboxMS, 200)
	checked := 0
	for _, id := range ids {
		if seen[id] || checked >= refreshStaleCheckMax {
			continue
		}
		checked++
		conv, err := gm.GetConversation(id)
		if client.GoogleConversationGone(err, conv) {
			if delErr := a.Store.DeleteConversation(id); delErr != nil {
				a.Logger.Warn().Err(delErr).Str("conv_id", id).Msg("Folder sync: delete missing conversation failed")
			} else {
				changed = true
			}
			continue
		}
		if err != nil || conv == nil || client.ConversationID(conv) == "" {
			continue
		}
		if err := a.storeConversation(conv); err == nil {
			changed = true
		}
	}
	return changed
}

func (a *App) reconcileRecentConversationMessages(gm GMClient, convID string, clientToken any) (bool, bool) {
	localLatest, err := a.Store.GetMessagesByConversation(convID, 1)
	if err != nil {
		a.Logger.Warn().Err(err).Str("conv_id", convID).Msg("Recent reconcile: read local boundary failed")
	}

	var (
		localLatestTS int64
		localLatestID string
		cursor        *gmproto.Cursor
		storedAny     bool
	)
	if len(localLatest) > 0 {
		localLatestTS = localLatest[0].TimestampMS
		localLatestID = localLatest[0].MessageID
	}

	for page := 0; page < recentReconcileMaxPages; page++ {
		if !a.backfillClientStillCurrent(clientToken) {
			return storedAny, true
		}

		msgResp, err := gm.FetchMessages(convID, recentReconcileMessageLimit, cursor)
		if err != nil {
			if a.HandleGoogleAuthExpiredError(err) {
				return storedAny, true
			}
			a.Logger.Warn().Err(err).Str("conv_id", convID).Int("page", page).Msg("Recent reconcile: fetch messages failed")
			return storedAny, false
		}

		msgs := msgResp.GetMessages()
		if len(msgs) == 0 {
			return storedAny, false
		}

		for _, msg := range msgs {
			a.storeMessage(msg)
		}
		storedAny = true

		if localLatestTS == 0 {
			return storedAny, false
		}
		if reconcileBatchReachedLocalBoundary(msgs, localLatestTS, localLatestID, func(msg *gmproto.Message) bool {
			return googlePayloadMatchesStoredID(a.Store, msg, localLatestID)
		}) {
			return storedAny, false
		}

		cursor = msgResp.GetCursor()
		if cursor == nil {
			return storedAny, false
		}
	}

	return storedAny, false
}

func (a *App) refreshPendingMediaMessageWithSchedule(convID, messageID string, schedule []time.Duration) {
	for idx, delay := range schedule {
		if idx > 0 && delay > 0 {
			time.Sleep(delay)
		}
		refreshed, resolved := a.refreshPendingMediaMessageAttempt(convID, messageID)
		if refreshed {
			a.emitMessagesChange(convID)
		}
		if resolved {
			return
		}
	}
}

func (a *App) refreshPendingMediaMessageAttempt(convID, messageID string) (bool, bool) {
	gm, clientToken := a.currentBackfillClient()
	if gm == nil {
		a.Logger.Warn().Str("conv_id", convID).Str("msg_id", messageID).Msg("Pending media refresh skipped because client is not connected")
		return false, true
	}

	var cursor *gmproto.Cursor
	for page := 0; page < recentReconcileMaxPages; page++ {
		if clientToken != nil && !a.backfillClientStillCurrent(clientToken) {
			a.Logger.Warn().Str("conv_id", convID).Str("msg_id", messageID).Msg("Pending media refresh aborted because client changed or disconnected")
			return false, true
		}
		msgResp, err := gm.FetchMessages(convID, recentReconcileMessageLimit, cursor)
		if err != nil {
			if a.HandleGoogleAuthExpiredError(err) {
				return false, true
			}
			a.Logger.Warn().Err(err).Str("conv_id", convID).Str("msg_id", messageID).Msg("Pending media refresh fetch failed")
			return false, false
		}
		msgs := msgResp.GetMessages()
		if len(msgs) == 0 {
			return false, false
		}

		for _, msg := range msgs {
			if !googlePayloadMatchesStoredID(a.Store, msg, messageID) {
				continue
			}
			a.storeMessage(msg)
			refreshed, resolved := a.pendingMediaRefreshResolved(msg)
			return refreshed, resolved
		}

		cursor = msgResp.GetCursor()
		if cursor == nil {
			return false, false
		}
	}

	return false, false
}

func (a *App) pendingMediaRefreshResolved(msg *gmproto.Message) (bool, bool) {
	if msg == nil {
		return false, false
	}
	if media := client.ExtractMediaInfo(msg); media != nil && strings.TrimSpace(media.MediaID) != "" {
		return true, true
	}
	body := strings.ToLower(strings.TrimSpace(client.ExtractMessageBody(msg)))
	if msg.GetType() != 3 && !strings.HasSuffix(body, "from phone") {
		return true, true
	}
	return true, false
}

func reconcileBatchReachedLocalBoundary(msgs []*gmproto.Message, localLatestTS int64, localLatestID string, same func(*gmproto.Message) bool) bool {
	if localLatestTS == 0 || len(msgs) == 0 {
		return true
	}

	oldestTS := msgs[0].GetTimestamp() / 1000
	for _, msg := range msgs {
		ts := msg.GetTimestamp() / 1000
		if ts < oldestTS {
			oldestTS = ts
		}
		if localLatestID == "" {
			continue
		}
		if same != nil && same(msg) {
			return true
		}
		if same == nil && client.MessageID(msg) == localLatestID {
			return true
		}
	}

	return oldestTS < localLatestTS
}

// googlePayloadMatchesStoredID reports whether msg is the message stored
// under storedID, including a nested display id or read cursor for that row.
func googlePayloadMatchesStoredID(store *db.Store, msg *gmproto.Message, storedID string) bool {
	storedID = strings.TrimSpace(storedID)
	if msg == nil || storedID == "" {
		return false
	}
	ids := client.GoogleStoredIDs(msg)
	if ids.Matches(storedID) {
		return true
	}
	if store == nil {
		return false
	}
	for _, id := range ids.LookupIDs() {
		ok, err := store.GoogleIDRefersTo(id, storedID)
		if err == nil && ok {
			return true
		}
	}
	return false
}

func (a *App) storeConversation(conv *gmproto.Conversation) error {
	cands, err := a.storeConversationSnapshot(conv, client.SelfAvatarDue())
	if err != nil {
		return err
	}
	a.QueueGoogleAvatarCandidates(cands)
	return nil
}

// storeConversationSnapshot saves Google's view of a conversation (name,
// members, pin, archive/spam state; deleted -> removed) and returns the
// photos to fetch (group icon first).
func (a *App) storeConversationSnapshot(conv *gmproto.Conversation, includeSelf bool) ([]db.ContactAvatarCandidate, error) {
	convID := client.ConversationID(conv)
	if client.GoogleConversationDeleted(conv) {
		if convID == "" {
			client.LogSkippedConversation(a.Logger, conv)
			return nil, nil
		}
		return nil, a.Store.DeleteConversation(convID)
	}
	if convID == "" {
		client.LogSkippedConversation(a.Logger, conv)
		return nil, db.ErrEmptyIdentity
	}
	participantsJSON, avatarCandidates := client.ParticipantsSnapshot(conv, "backfill", includeSelf)

	client.LogGroupAvatarPresence(a.Logger, conv)
	if groupCandidate, ok := client.GroupAvatarCandidate(conv, "backfill"); ok {
		avatarCandidates = append([]db.ContactAvatarCandidate{groupCandidate}, avatarCandidates...)
	}

	unread := 0
	if conv.GetUnread() {
		unread = 1
	}
	pinned := conv.GetPinned()

	if err := a.Store.ApplyConversationSnapshot(&db.Conversation{
		ConversationID: convID,
		Name:           conv.GetName(),
		IsGroup:        conv.GetIsGroupChat(),
		Participants:   participantsJSON,
		LastMessageTS:  client.ConversationRecencyMS(conv),
		UnreadCount:    unread,
		// Pinned on the phone (read-only flag).
		GooglePinnedSnapshot: &pinned,
	}); err != nil {
		return nil, err
	}
	client.MirrorGoogleConversationStatus(a.Store, a.Logger, conv)
	return avatarCandidates, nil
}

func (a *App) storeMessage(msg *gmproto.Message) {
	if msg == nil {
		return
	}
	ids := client.GoogleStoredIDs(msg)
	messageID := ids.Canonical
	conversationID := client.MessageConversationID(msg)
	client.LogGoogleIDDebug(a.Logger, msg)
	if messageID == "" || conversationID == "" {
		client.LogSkippedMessage(a.Logger, msg)
		return
	}
	if msg.GetMessageStatus().GetStatus() == gmproto.MessageStatusType_MESSAGE_DELETED {
		// Deleted in Google Messages: never re-store it, but an incoming
		// message we already have becomes a "This message was deleted" placeholder.
		hint := &db.Message{
			ConversationID: conversationID,
			Body:           client.ExtractMessageBody(msg),
			TimestampMS:    msg.GetTimestamp() / 1000,
			IsFromMe:       client.MessageIsFromMe(msg),
			SourcePlatform: "sms",
		}
		if media := client.ExtractMediaInfo(msg); media != nil {
			hint.MediaID = media.MediaID
		}
		if keeper, err := a.Store.ResolveGoogleMessageID(ids, hint); err == nil && keeper != "" {
			messageID = keeper
		}
		if old, err := a.Store.GetMessageByID(messageID); err == nil && old != nil && !old.IsFromMe && old.Status != db.StatusMessageDeleted {
			_ = a.Store.MarkMessageDeletedForEveryone(old.MessageID)
		}
		return
	}
	client.RecordMessageEncryption(a.Store, msg)
	client.RecordMessageStatusText(a.Store, msg)
	body := client.ExtractMessageBody(msg)
	senderName, senderNumber := client.ExtractSenderInfo(msg)

	status := "unknown"
	if ms := msg.GetMessageStatus(); ms != nil {
		status = ms.GetStatus().String()
	}

	dbMsg := &db.Message{
		MessageID:      ids.Canonical,
		ConversationID: conversationID,
		SenderName:     senderName,
		SenderNumber:   senderNumber,
		Body:           body,
		TimestampMS:    msg.GetTimestamp() / 1000,
		Status:         status,
		IsFromMe:       client.MessageIsFromMe(msg),
		SourcePlatform: "sms",
	}

	if media := client.ExtractMediaInfo(msg); media != nil {
		dbMsg.MediaID = media.MediaID
		dbMsg.MimeType = media.MimeType
		dbMsg.DecryptionKey = hex.EncodeToString(media.DecryptionKey)
	}

	if reactions := client.ExtractReactions(msg); reactions != nil {
		if b, err := json.Marshal(reactions); err == nil {
			dbMsg.Reactions = string(b)
		}
	}
	dbMsg.ReplyToID = client.ExtractReplyToID(msg)
	if keeper, err := a.Store.ResolveGoogleMessageID(ids, dbMsg); err != nil {
		a.Logger.Error().Err(err).Str("conv_id", dbMsg.ConversationID).Msg("Failed to resolve Google message id")
		return
	} else if keeper != "" {
		dbMsg.MessageID = keeper
	}

	// Skip empty contentless stubs so backfill doesn't repopulate "Empty
	// message" rows that the live path and startup repair remove.
	if db.IsEmptyStubMessage(dbMsg) {
		return
	}

	prevBody := ""
	isNewOwn := false
	if dbMsg.IsFromMe {
		existing, err := a.Store.GetMessageByID(dbMsg.MessageID)
		isNewOwn = err == nil && existing == nil
		if existing != nil {
			prevBody = existing.Body
		}
	}
	if err := a.Store.UpsertGoogleMessage(dbMsg, ids); err != nil {
		a.Logger.Error().Err(err).Str("msg_id", dbMsg.MessageID).Msg("Failed to store backfill message")
		return
	}
	if err := a.Store.AdvanceConversationRecency(dbMsg); err != nil {
		a.Logger.Warn().Err(err).Str("conv_id", dbMsg.ConversationID).Msg("Failed to update conversation timestamp from backfill message")
	}
	// Own messages fetched here (recent reconcile, backfill, pending-media
	// refresh) replace the send placeholder too, just like live echoes in
	// client.EventHandler. Fetched copies often carry the temporary id on a
	// field other than Message.tmpID, and a later page can be the first copy
	// that has the body.
	if dbMsg.IsFromMe {
		bodyArrived := strings.TrimSpace(prevBody) == "" && strings.TrimSpace(dbMsg.Body) != ""
		if removed, err := a.Store.ReconcileOwnEchoIDs(dbMsg, client.PlaceholderIDs(msg), isNewOwn || bodyArrived); err != nil {
			a.Logger.Warn().Err(err).Str("msg_id", dbMsg.MessageID).Msg("Failed to clean up send placeholder")
		} else if removed != "" {
			a.Logger.Debug().Str("tmp_id", removed).Str("msg_id", dbMsg.MessageID).Str("conv_id", dbMsg.ConversationID).Msg("Cleaned up tmp message (fetched copy)")
		}
	}
}
