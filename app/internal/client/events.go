package client

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/mautrix-gmessages/pkg/libgm"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/events"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"

	"github.com/maxghenis/openmessage/internal/db"
)

// OnSessionInvalid is called when the session is genuinely dead (server-side
// logout / invalid credentials) and the user must re-pair. The session file
// should be deleted.
type OnSessionInvalid func()

// OnConnectionLost is called when the live connection dropped but the session
// is (likely) still valid — a transient error. The session must be KEPT so a
// reconnect can succeed; deleting it here would force a spurious manual re-pair
// on a mere network blip or token-refresh race.
type OnConnectionLost func()

type EventHandler struct {
	Store                 *db.Store
	Logger                zerolog.Logger
	SessionPath           string
	Client                *Client
	Now                   func() time.Time
	PersistCookiesEvery   time.Duration
	OnConversationsChange func()
	OnSessionInvalid      OnSessionInvalid
	OnConnectionLost      OnConnectionLost
	OnIncomingMessage     func(*db.Message)
	// OnLiveMessage: a new live message (yours or incoming, not history).
	OnLiveMessage            func(*db.Message)
	OnPendingMedia           func(conversationID, messageID string)
	OnMessagesChange         func(string)
	OnRealtimeGapRecovered   func(string)
	OnTypingChange           func(conversationID, senderName, senderNumber string, typing bool)
	OnGoogleAvatarCandidates func([]db.ContactAvatarCandidate)
	OnPhoneRespondingChange  func(bool)
	// ResolveConversation asks Google for the current conversation when a
	// live update omitted folder/status (archive, spam, trash).
	ResolveConversation func(conversationID string) (*gmproto.Conversation, error)

	cookieSaveMu     sync.Mutex
	nextCookieSaveAt time.Time
	lastCookieHash   [32]byte
}

// cookieSaveRetryDivisor shortens the cookie-persist throttle after a failed
// save. A transient failure then costs a fraction of the interval instead of a
// full one, while a persistent failure still cannot turn every inbound event
// into a write attempt.
const cookieSaveRetryDivisor = 10

func (h *EventHandler) Handle(rawEvt any) {
	switch evt := rawEvt.(type) {
	case *events.ClientReady:
		h.handleClientReady(evt)
	case *libgm.WrappedMessage:
		h.handleMessage(evt)
	case *gmproto.Conversation:
		h.handleConversation(evt)
	case *events.AuthTokenRefreshed:
		h.handleAuthRefresh()
	case *events.PairSuccessful:
		h.Logger.Info().Str("phone_id", evt.PhoneID).Msg("Pairing successful")
	case *events.ListenFatalError:
		// Treat as transient: mark the connection lost (keep the session) and
		// let the reconnect watchdog retry. libgm raises this on a single
		// failed token refresh or a one-off 401, so deleting the session here
		// would force a needless re-pair. A genuine logout arrives separately
		// as GaiaLoggedOut (handled below) and DOES drop the session.
		h.Logger.Error().Err(evt.Error).Msg("Listen fatal error — marking connection lost")
		if h.OnConnectionLost != nil {
			h.OnConnectionLost()
		}
	case *events.GaiaLoggedOut:
		// Explicit server-side logout: the session is genuinely dead. Without
		// handling this, libgm keeps long-polling and getting "logged out"
		// replies while Connected stays true — the classic zombie where SMS
		// silently stops for months.
		h.Logger.Warn().Msg("Google account logged out server-side — session invalid")
		if h.OnSessionInvalid != nil {
			h.OnSessionInvalid()
		}
	case *events.PingFailed:
		// Repeated ping failures mean the long-poll is no longer healthy.
		// Surface it and, once it persists, mark the connection lost so the
		// watchdog reconnects instead of sitting in a silent zombie state.
		h.Logger.Warn().Err(evt.Error).Int("count", evt.ErrorCount).Msg("Google Messages ping failed")
		if evt.ErrorCount >= 3 && h.OnConnectionLost != nil {
			h.OnConnectionLost()
		}
	case *events.NoDataReceived:
		h.Logger.Debug().Msg("Google Messages long-poll received no data")
	case *events.ListenTemporaryError:
		h.Logger.Warn().Err(evt.Error).Msg("Listen temporary error")
	case *events.ListenRecovered:
		h.Logger.Info().Msg("Listen recovered")
		if h.OnRealtimeGapRecovered != nil {
			h.OnRealtimeGapRecovered("listen_recovered")
		}
	case *events.PhoneNotResponding:
		h.Logger.Warn().Msg("Phone not responding")
		if h.OnPhoneRespondingChange != nil {
			h.OnPhoneRespondingChange(false)
		}
	case *events.PhoneRespondingAgain:
		h.Logger.Info().Msg("Phone responding again")
		if h.OnPhoneRespondingChange != nil {
			h.OnPhoneRespondingChange(true)
		}
		if h.OnRealtimeGapRecovered != nil {
			h.OnRealtimeGapRecovered("phone_responding_again")
		}
	case *gmproto.TypingData:
		h.handleTyping(evt)
	default:
		h.Logger.Debug().Type("type", evt).Msg("Unhandled event")
	}

	switch rawEvt.(type) {
	case *libgm.WrappedMessage, *gmproto.Conversation, *events.ListenRecovered, *events.ClientReady:
		h.maybePersistRotatedCookies()
	}
}

func (h *EventHandler) handleClientReady(evt *events.ClientReady) {
	h.Logger.Info().
		Str("session_id", evt.SessionID).
		Int("conversations", len(evt.Conversations)).
		Msg("Client ready")
	if h.OnPhoneRespondingChange != nil {
		h.OnPhoneRespondingChange(true)
	}

	for _, conv := range evt.Conversations {
		h.storeConversation(conv)
	}
	if len(evt.Conversations) > 0 && h.OnConversationsChange != nil {
		h.OnConversationsChange()
	}
}

func (h *EventHandler) handleMessage(evt *libgm.WrappedMessage) {
	msg := evt.Message
	ids := GoogleStoredIDs(msg)
	messageID := ids.Canonical
	conversationID := MessageConversationID(msg)
	LogGoogleIDDebug(h.Logger, msg)
	if messageID == "" || conversationID == "" {
		LogSkippedMessage(h.Logger, msg)
		// The conversation is known but the message id is not. A targeted
		// refetch can still land the message under the id Google lists.
		if conversationID != "" && h.OnRealtimeGapRecovered != nil {
			h.OnRealtimeGapRecovered("unresolved_message_id")
		}
		return
	}
	// A message deleted on the phone (or through DeleteMessage) comes back as
	// an update with status MESSAGE_DELETED: drop the local row instead of
	// re-storing it.
	if msg.GetMessageStatus().GetStatus() == gmproto.MessageStatusType_MESSAGE_DELETED {
		if h.Store != nil {
			hint := &db.Message{
				ConversationID: conversationID,
				Body:           ExtractMessageBody(msg),
				TimestampMS:    msg.GetTimestamp() / 1000,
				IsFromMe:       MessageIsFromMe(msg),
				SourcePlatform: "sms",
			}
			if media := ExtractMediaInfo(msg); media != nil {
				hint.MediaID = media.MediaID
			}
			if keeper, err := h.Store.ResolveGoogleMessageID(ids, hint); err == nil && keeper != "" {
				messageID = keeper
			}
		}
		if existing, err := h.Store.GetMessageByID(messageID); err == nil && existing != nil && !existing.IsFromMe {
			// Incoming message the sender deleted for everyone: keep a
			// "This message was deleted" placeholder instead of vanishing.
			h.Logger.Info().Str("conv_id", existing.ConversationID).Str("msg_id", existing.MessageID).Msg("Incoming message deleted for everyone")
			if err := h.Store.MarkMessageDeletedForEveryone(existing.MessageID); err != nil {
				h.Logger.Warn().Err(err).Str("conv_id", existing.ConversationID).Msg("Failed to mark deleted message")
				return
			}
			if h.OnMessagesChange != nil {
				h.OnMessagesChange(existing.ConversationID)
			}
			if h.OnConversationsChange != nil {
				h.OnConversationsChange()
			}
		} else if err == nil && existing != nil {
			if err := h.Store.DeleteMessageByID(existing.MessageID); err != nil {
				h.Logger.Warn().Err(err).Str("conv_id", existing.ConversationID).Msg("Failed to remove deleted message")
				return
			}
			h.Logger.Debug().Str("conv_id", existing.ConversationID).Msg("Removed message deleted in Google Messages")
			if h.OnMessagesChange != nil {
				h.OnMessagesChange(existing.ConversationID)
			}
			if h.OnConversationsChange != nil {
				h.OnConversationsChange()
			}
		}
		return
	}
	RecordMessageEncryption(h.Store, msg)
	RecordMessageStatusText(h.Store, msg)
	body := ExtractMessageBody(msg)
	if IsLocationMessage(msg) {
		body = LocationBody(body)
	}
	senderName, senderNumber := ExtractSenderInfo(msg)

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
		TimestampMS:    msg.GetTimestamp() / 1000, // proto timestamp is microseconds
		Status:         status,
		IsFromMe:       MessageIsFromMe(msg),
	}

	if media := ExtractMediaInfo(msg); media != nil {
		dbMsg.MediaID = media.MediaID
		dbMsg.MimeType = media.MimeType
		dbMsg.DecryptionKey = hex.EncodeToString(media.DecryptionKey)
		// Older location encoding: an RCS location push document as the
		// attachment. When it is inline, store it as a Maps link body.
		if IsPushLocationMime(media.MimeType) && len(media.InlineData) > 0 && strings.TrimSpace(dbMsg.Body) == "" {
			if lb := PushLocationBody(media.InlineData); lb != "" {
				dbMsg.Body = lb
			}
		}
	}

	if reactions := ExtractReactions(msg); reactions != nil {
		if b, err := json.Marshal(reactions); err == nil {
			dbMsg.Reactions = string(b)
		}
	}
	dbMsg.ReplyToID = ExtractReplyToID(msg)
	if h.Store != nil {
		if keeper, err := h.Store.ResolveGoogleMessageID(ids, dbMsg); err != nil {
			h.Logger.Error().Err(err).Str("conv_id", dbMsg.ConversationID).Msg("Failed to resolve Google message id")
			return
		} else if keeper != "" {
			dbMsg.MessageID = keeper
		}
	}

	// iMessage tapbacks (e.g. `Loved "see you then"`) arrive from iPhones as
	// plain SMS/RCS text. Convert them into an emoji reaction on the message
	// they refer to instead of storing them as a separate message.
	if applied, err := h.Store.ApplyTapback(dbMsg); err != nil {
		h.Logger.Warn().Err(err).Str("msg_id", dbMsg.MessageID).Msg("Failed to apply tapback")
	} else if applied {
		h.Logger.Debug().Str("msg_id", dbMsg.MessageID).Str("conv_id", dbMsg.ConversationID).Msg("Applied tapback as reaction")
		if h.OnMessagesChange != nil {
			h.OnMessagesChange(dbMsg.ConversationID)
		}
		if h.OnConversationsChange != nil {
			h.OnConversationsChange()
		}
		return
	}

	// Drop completed contentless stubs (e.g. an empty message that group
	// activity leaks into a 1:1 thread). They would render as "Empty message"
	// and wrongly surface the conversation in recents.
	// A stub we already stored (e.g. while it was sending) still takes its
	// status update, so it cannot stay stuck on the pending clock.
	if db.IsEmptyStubMessage(dbMsg) && !h.messageStored(dbMsg.MessageID) {
		h.Logger.Debug().Str("msg_id", dbMsg.MessageID).Str("conv_id", dbMsg.ConversationID).Msg("Skipped empty stub message")
		return
	}

	// Whether this own message is new decides if the placeholder fallback
	// below may run (a status-only re-delivery must not consume a placeholder).
	// A first echo that arrived with an empty body, then a later copy that
	// fills the body, is still the send's real row and may clear the placeholder.
	prevBody := ""
	isNew := true
	if existing, err := h.Store.GetMessageByID(dbMsg.MessageID); err != nil {
		isNew = false
	} else if existing != nil {
		isNew = false
		prevBody = existing.Body
	}
	bodyArrived := strings.TrimSpace(prevBody) == "" && strings.TrimSpace(dbMsg.Body) != ""

	if err := h.Store.UpsertGoogleMessage(dbMsg, ids); err != nil {
		h.Logger.Error().Err(err).Str("msg_id", dbMsg.MessageID).Msg("Failed to store message")
		return
	}
	// Only real content advances inbox recency. A contentless stub (e.g. an
	// emoji reaction made in a group that arrives as an empty message in the
	// reactor's 1:1 thread) must not float that conversation to the top.
	if err := h.Store.AdvanceConversationRecency(dbMsg); err != nil {
		h.Logger.Warn().Err(err).Str("conv_id", dbMsg.ConversationID).Msg("Failed to update conversation timestamp from message")
	}

	// When our sent message echoes back with a real server ID, clean up the
	// placeholder we stored at send time. Match every tm-/tmp_ id the echo
	// carries (group/MMS often omits Message.tmpID), then the same
	// conversation, from-me, and body within the match window.
	if dbMsg.IsFromMe {
		if removed, err := h.Store.ReconcileOwnEchoIDs(dbMsg, PlaceholderIDs(msg), isNew || bodyArrived); err != nil {
			h.Logger.Warn().Err(err).Str("msg_id", dbMsg.MessageID).Msg("Failed to clean up send placeholder")
		} else if removed != "" {
			h.Logger.Debug().Str("tmp_id", removed).Str("msg_id", dbMsg.MessageID).Str("conv_id", dbMsg.ConversationID).Msg("Cleaned up tmp message")
		}
	}

	h.Logger.Debug().
		Str("msg_id", dbMsg.MessageID).
		Str("from", senderName).
		Bool("is_old", evt.IsOld).
		Msg("Stored message")

	if !dbMsg.IsFromMe && !evt.IsOld && h.OnIncomingMessage != nil {
		h.OnIncomingMessage(dbMsg)
	}
	if isNew && !evt.IsOld && h.OnLiveMessage != nil {
		h.OnLiveMessage(dbMsg)
	}
	if !dbMsg.IsFromMe && !evt.IsOld && h.OnPhoneRespondingChange != nil {
		h.OnPhoneRespondingChange(true)
	}
	if !dbMsg.IsFromMe && !evt.IsOld && h.OnPendingMedia != nil && messageNeedsPendingMediaRefresh(msg, dbMsg) {
		h.OnPendingMedia(dbMsg.ConversationID, dbMsg.MessageID)
	}
	if h.OnMessagesChange != nil {
		h.OnMessagesChange(dbMsg.ConversationID)
	}
	if h.OnConversationsChange != nil {
		h.OnConversationsChange()
	}
}

func (h *EventHandler) handleConversation(conv *gmproto.Conversation) {
	if !h.storeConversation(conv) {
		return
	}
	if h.OnConversationsChange != nil {
		h.OnConversationsChange()
	}
}

func (h *EventHandler) storeConversation(conv *gmproto.Conversation) bool {
	convID := ConversationID(conv)
	if convID != "" && ConversationStatusUnknown(conv) && h.ResolveConversation != nil {
		resolved, err := h.ResolveConversation(convID)
		if GoogleConversationGone(err, resolved) {
			if err := h.Store.DeleteConversation(convID); err != nil {
				h.Logger.Warn().Err(err).Str("conv_id", convID).Msg("Failed to delete conversation removed in Google Messages")
			}
			return true
		}
		if err == nil && resolved != nil && ConversationID(resolved) != "" {
			conv = resolved
			convID = ConversationID(conv)
		}
	}
	if GoogleConversationDeleted(conv) {
		// Deleted on the phone / from the car page: drop the local copy
		// instead of re-creating it from this update.
		if convID == "" {
			LogSkippedConversation(h.Logger, conv)
			return false
		}
		if err := h.Store.DeleteConversation(convID); err != nil {
			h.Logger.Warn().Err(err).Str("conv_id", convID).Msg("Failed to delete conversation removed in Google Messages")
		}
		return true
	}
	if convID == "" {
		LogSkippedConversation(h.Logger, conv)
		return false
	}
	participantsJSON, avatarCandidates := ParticipantsSnapshot(conv, "live", false)

	LogGroupAvatarPresence(h.Logger, conv)
	if groupCandidate, ok := GroupAvatarCandidate(conv, "live"); ok {
		avatarCandidates = append([]db.ContactAvatarCandidate{groupCandidate}, avatarCandidates...)
	}

	unread := 0
	if conv.GetUnread() {
		unread = 1
	}
	pinned := conv.GetPinned()

	dbConv := &db.Conversation{
		ConversationID: convID,
		Name:           conv.GetName(),
		IsGroup:        conv.GetIsGroupChat(),
		Participants:   participantsJSON,
		LastMessageTS:  ConversationRecencyMS(conv),
		UnreadCount:    unread,
		// Pinned on the phone (read-only; pin/unpin there is sent as a
		// conversation update, which lands here).
		GooglePinnedSnapshot: &pinned,
	}

	if err := h.Store.ApplyConversationSnapshot(dbConv); err != nil {
		h.Logger.Error().Err(err).Str("conv_id", dbConv.ConversationID).Msg("Failed to store conversation")
		return false
	}
	MirrorGoogleConversationStatus(h.Store, h.Logger, conv)
	if h.OnGoogleAvatarCandidates != nil && len(avatarCandidates) > 0 {
		h.OnGoogleAvatarCandidates(avatarCandidates)
	}
	h.Logger.Debug().Str("conv_id", dbConv.ConversationID).Str("name", dbConv.Name).Msg("Stored conversation")
	return true
}

func (h *EventHandler) handleTyping(evt *gmproto.TypingData) {
	if evt == nil || h.OnTypingChange == nil {
		return
	}
	conversationID := strings.TrimSpace(evt.GetConversationID())
	if conversationID == "" {
		return
	}
	senderNumber := strings.TrimSpace(evt.GetUser().GetNumber())
	senderName := h.typingSenderName(conversationID, senderNumber)
	typing := evt.GetType() == gmproto.TypingTypes_STARTED_TYPING
	h.Logger.Debug().
		Str("conv_id", conversationID).
		Str("sender_number", senderNumber).
		Bool("typing", typing).
		Msg("Received typing event")
	h.OnTypingChange(conversationID, senderName, senderNumber, typing)
}

func (h *EventHandler) typingSenderName(conversationID, senderNumber string) string {
	conv, err := h.Store.GetConversation(conversationID)
	if err != nil || conv == nil {
		return ""
	}

	type participant struct {
		Name   string `json:"name"`
		Number string `json:"number"`
		IsMe   bool   `json:"is_me,omitempty"`
	}
	var participants []participant
	if err := json.Unmarshal([]byte(conv.Participants), &participants); err == nil {
		normalizedSender := normalizeTypingParticipant(senderNumber)
		for _, participant := range participants {
			if participant.IsMe {
				continue
			}
			if normalizedSender != "" && normalizeTypingParticipant(participant.Number) == normalizedSender {
				return strings.TrimSpace(participant.Name)
			}
		}
	}

	if !conv.IsGroup {
		return strings.TrimSpace(conv.Name)
	}
	return ""
}

func messageNeedsPendingMediaRefresh(msg *gmproto.Message, dbMsg *db.Message) bool {
	if msg == nil || dbMsg == nil || dbMsg.IsFromMe {
		return false
	}
	if ExtractMediaInfo(msg) != nil {
		return false
	}
	if msg.GetType() == 3 {
		return true
	}
	body := strings.ToLower(strings.TrimSpace(dbMsg.Body))
	return body != "" && strings.HasSuffix(body, "from phone")
}

func normalizeTypingParticipant(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	replacer := strings.NewReplacer(" ", "", "-", "", "(", "", ")", "")
	return replacer.Replace(value)
}

func (h *EventHandler) handleAuthRefresh() {
	if h.Client == nil || h.SessionPath == "" {
		return
	}
	authData := h.Client.GM.AuthData
	authData.CookiesLock.RLock()
	sessionData, err := h.Client.SessionData()
	authData.CookiesLock.RUnlock()
	if err != nil {
		h.Logger.Error().Err(err).Msg("Failed to get session data for save")
		return
	}
	if err := SaveSession(h.SessionPath, sessionData); err != nil {
		h.Logger.Error().Err(err).Msg("Failed to save refreshed session")
		return
	}
	h.Logger.Debug().Msg("Saved refreshed auth token")
}

func (h *EventHandler) maybePersistRotatedCookies() {
	if h.Client == nil || h.SessionPath == "" {
		return
	}

	now := time.Now()
	if h.Now != nil {
		now = h.Now()
	}
	interval := h.PersistCookiesEvery
	if interval == 0 {
		interval = 5 * time.Minute
	}

	h.cookieSaveMu.Lock()
	defer h.cookieSaveMu.Unlock()
	if !h.nextCookieSaveAt.IsZero() && now.Before(h.nextCookieSaveAt) {
		return
	}
	// The throttle covers every outcome, not just a successful save: these
	// events arrive per message, so an unthrottled failure path would marshal
	// and rewrite the session on each one. Failures instead come back after
	// interval/cookieSaveRetryDivisor and leave lastCookieHash untouched, so
	// the retry still sees the pending rotation and a transient error does not
	// cost a full interval of durability.
	h.nextCookieSaveAt = now.Add(interval)
	retryAt := now.Add(interval / cookieSaveRetryDivisor)

	authData := h.Client.GM.AuthData
	authData.CookiesLock.RLock()
	cookiesJSON, err := json.Marshal(authData.Cookies)
	if err != nil {
		// Keeps the full interval on purpose: a marshal failure is deterministic
		// for these cookies, so an early retry only repeats it.
		authData.CookiesLock.RUnlock()
		h.Logger.Warn().Err(err).Msg("Failed to marshal rotated Google cookies")
		return
	}
	cookieHash := sha256.Sum256(cookiesJSON)
	if cookieHash == h.lastCookieHash {
		authData.CookiesLock.RUnlock()
		return
	}
	sessionData, err := h.Client.SessionData()
	authData.CookiesLock.RUnlock()
	if err != nil {
		h.nextCookieSaveAt = retryAt
		h.Logger.Warn().Err(err).Msg("Failed to get session data for rotated cookie save")
		return
	}
	if err := SaveSession(h.SessionPath, sessionData); err != nil {
		h.nextCookieSaveAt = retryAt
		h.Logger.Warn().Err(err).Msg("Failed to persist rotated Google cookies")
		return
	}
	h.lastCookieHash = cookieHash
	h.Logger.Debug().Msg("persisted rotated Google cookies")
}

func (h *EventHandler) messageStored(id string) bool {
	if id == "" || h.Store == nil {
		return false
	}
	ok, err := h.Store.MessageExists(id)
	return err == nil && ok
}
