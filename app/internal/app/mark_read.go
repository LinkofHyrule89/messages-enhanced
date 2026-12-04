package app

import (
	"strings"
	"sync"
	"time"

	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"

	"github.com/maxghenis/openmessage/internal/db"
)

// markReadFetchCount is the one page of recent messages we ask Google for
// when choosing the read cursor. The web client sends message.Vb, which is
// not always the id we store.
const markReadFetchCount int64 = 20

// markReadResendAfter: the same conversation/message pair isn't sent to
// Google again within this window (the web app may ask repeatedly as
// messages re-render, the tab regains focus, etc.).
const markReadResendAfter = 10 * time.Minute

type markReadSent struct {
	messageID string
	at        time.Time
}

var markReadSentMu sync.Mutex

// MarkReadOnGoogle tells Google Messages that a conversation is read up to
// its latest message (as Messages for Web does when a chat is viewed), so
// the phone marks it read and clears its notifications. Returns "google"
// when sent (or already sent for that message recently), "local" when there
// was nothing to send (not connected, no Google message). Only the web app's
// viewed-chat path calls this; MCP/API reads never do.
func (a *App) MarkReadOnGoogle(conversationID string) (string, error) {
	conversationID = strings.TrimSpace(conversationID)
	if a == nil || a.Store == nil || conversationID == "" {
		return "local", nil
	}
	gm := a.getGMClient()
	if gm == nil {
		return "local", nil
	}
	msgs, err := a.Store.GetMessagesByConversation(conversationID, 10)
	if err != nil {
		return "local", err
	}
	localGen := latestGoogleMessageForRead(msgs)
	markReadSentMu.Lock()
	if a.markReadSent == nil {
		a.markReadSent = map[string]markReadSent{}
	}
	prev, ok := a.markReadSent[conversationID]
	if ok && localGen != "" && prev.messageID == localGen && time.Since(prev.at) < markReadResendAfter {
		markReadSentMu.Unlock()
		return "google", nil
	}
	markReadSentMu.Unlock()

	cursor, source, err := a.googleReadCursor(gm, conversationID, localGen)
	if err != nil {
		return "local", err
	}
	if cursor == "" {
		return "local", nil
	}
	if err := gm.MarkRead(conversationID, cursor); err != nil {
		a.HandleGoogleAuthExpiredError(err)
		logGoogleRPC(a.Logger, conversationID, "Google mark read failed", err)
		return "local", err
	}
	generation := localGen
	if generation == "" {
		generation = cursor
	}
	markReadSentMu.Lock()
	a.markReadSent[conversationID] = markReadSent{messageID: generation, at: time.Now()}
	if len(a.markReadSent) > 2000 {
		for k, v := range a.markReadSent {
			if time.Since(v.at) > markReadResendAfter {
				delete(a.markReadSent, k)
			}
		}
	}
	markReadSentMu.Unlock()
	a.Logger.Info().Str("conv_id", conversationID).Str("cursor_source", source).Msg("Marked read on Google")
	return "google", nil
}

// googleReadCursor prefers the id the web client sends (message.Vb) from a
// live page. When that page is empty or the lookup fails, a cursor saved
// with the stored row is used so a legacy id still mark-reads as Vb. A
// stored display id is not sent when the page has messages and none of them
// carry a cursor. source is "live", "stored", or "local".
func (a *App) googleReadCursor(gm GMClient, conversationID, localGen string) (string, string, error) {
	resp, err := gm.FetchMessages(conversationID, markReadFetchCount, nil)
	if err != nil {
		if a.HandleGoogleAuthExpiredError(err) {
			logGoogleRPC(a.Logger, conversationID, "Google mark read lookup failed", err)
			return "", "", err
		}
		logGoogleRPC(a.Logger, conversationID, "Google mark read lookup failed", err)
		id, source := a.fallbackReadCursor(conversationID, localGen)
		return id, source, nil
	}
	page := []*gmproto.Message(nil)
	if resp != nil {
		page = resp.GetMessages()
	}
	if cursor := GoogleReadCursor(page); cursor != "" {
		return cursor, "live", nil
	}
	if len(page) > 0 {
		a.Logger.Warn().Str("conv_id", conversationID).Msg("Google mark read skipped: no read cursor")
		return "", "live", nil
	}
	id, source := a.fallbackReadCursor(conversationID, localGen)
	return id, source, nil
}

// fallbackReadCursor uses a cursor saved with the row. It does not fetch
// again. A display id with no stored cursor stays that stored id.
func (a *App) fallbackReadCursor(conversationID, localGen string) (string, string) {
	resolved := ResolveGoogleRPCID(a.Logger, conversationID, localGen, nil, a.storedGoogleCursor)
	if resolved.ID == "" {
		return "", "local"
	}
	if resolved.Action == "remapped_stored" || resolved.Action == "remapped_live" {
		return resolved.ID, "stored"
	}
	return resolved.ID, "local"
}

// latestGoogleMessageForRead picks the newest message (msgs newest first)
// Google knows about: Google platform, not a local send placeholder;
// system tombstones only when there's nothing else.
func latestGoogleMessageForRead(msgs []*db.Message) string {
	tomb := ""
	for _, m := range msgs {
		if m == nil || !isGooglePlatform(m.SourcePlatform) || m.MessageID == "" ||
			strings.HasPrefix(m.MessageID, "tmp_") || db.IsOutgoingPlaceholderID(m.MessageID) ||
			db.IsOpaqueClientPlaceholderID(m.MessageID) {
			continue
		}
		if strings.Contains(strings.ToUpper(m.Status), "TOMBSTONE") {
			if tomb == "" {
				tomb = m.MessageID
			}
			continue
		}
		return m.MessageID
	}
	return tomb
}
