package app

import (
	"errors"
	"strings"

	"github.com/rs/zerolog"
	"go.mau.fi/mautrix-gmessages/pkg/libgm"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/events"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"

	"github.com/maxghenis/openmessage/internal/client"
	"github.com/maxghenis/openmessage/internal/db"
)

// googleReplyLookupCount is one page of recent messages, enough for a reply
// to the message the user is looking at.
const GoogleReplyLookupCount int64 = 30

// GoogleRPCKind classifies a Google RPC error for logs. It returns a short
// kind, the HTTP status when the RPC failed at HTTP, and Google's error type
// number when the body was an ErrorResponse. It does not include the response
// text, which can quote request data.
func GoogleRPCKind(err error) (kind string, httpStatus int, gmType int64) {
	if err == nil {
		return "", 0, 0
	}
	if errors.Is(err, libgm.ErrResponseTimeout) {
		return "timeout", 0, 0
	}
	var req events.RequestError
	if errors.As(err, &req) {
		kind = "google_rpc"
		if req.Data != nil {
			gmType = req.Data.GetType()
		}
		if req.HTTP != nil && req.HTTP.Resp != nil {
			httpStatus = req.HTTP.Resp.StatusCode
		}
		return kind, httpStatus, gmType
	}
	var httpErr events.HTTPError
	if errors.As(err, &httpErr) && httpErr.Resp != nil {
		return "http", httpErr.Resp.StatusCode, 0
	}
	return "transport", 0, 0
}

// LogGoogleSendFailure records a send that Google rejected or that failed
// before a status came back. FAILURE_2 is a permanent phone rejection: the
// message was not created, and sending the same payload again gets the same
// status, so this does not retry. FAILURE_3 is the temporary status.
func LogGoogleSendFailure(logger zerolog.Logger, conversationID string, resp *gmproto.SendMessageResponse, err error) {
	ev := logger.Warn().Str("conv_id", strings.TrimSpace(conversationID))
	if resp != nil {
		status := resp.GetStatus()
		ev = ev.Str("gm_status", status.String()).Int32("gm_status_code", int32(status))
		switch status {
		case gmproto.SendMessageResponse_FAILURE_3:
			ev = ev.Bool("retryable", true)
		case gmproto.SendMessageResponse_FAILURE_2, gmproto.SendMessageResponse_FAILURE_4:
			ev = ev.Bool("retryable", false)
		}
	}
	if err != nil {
		kind, httpStatus, gmType := GoogleRPCKind(err)
		ev = ev.Str("rpc_error", kind)
		if httpStatus != 0 {
			ev = ev.Int("http_status", httpStatus)
		}
		if gmType != 0 {
			ev = ev.Int64("gm_error_type", gmType)
		}
	}
	ev.Msg("Google send failed")
}

func logGoogleRPC(logger zerolog.Logger, conversationID, message string, err error) {
	kind, httpStatus, gmType := GoogleRPCKind(err)
	ev := logger.Warn().Str("conv_id", strings.TrimSpace(conversationID)).Str("rpc_error", kind)
	if httpStatus != 0 {
		ev = ev.Int("http_status", httpStatus)
	}
	if gmType != 0 {
		ev = ev.Int64("gm_error_type", gmType)
	}
	ev.Msg(message)
}

// GoogleReadCursor is the newest message id MarkRead should send.
// Tombstones and local send placeholders are skipped. Timestamps are compared
// as Google sends them (microseconds); equal timestamps keep the earlier item.
func GoogleReadCursor(msgs []*gmproto.Message) string {
	bestID := ""
	var bestTS int64
	have := false
	for _, msg := range msgs {
		if msg == nil || googleProtoTombstone(msg) {
			continue
		}
		id := strings.TrimSpace(client.MessageReadCursorID(msg))
		if id == "" || db.IsOutgoingPlaceholderID(id) || db.IsOpaqueClientPlaceholderID(id) {
			continue
		}
		ts := msg.GetTimestamp()
		if !have || ts > bestTS {
			bestID = id
			bestTS = ts
			have = true
		}
	}
	return bestID
}

func googleProtoTombstone(msg *gmproto.Message) bool {
	status := msg.GetMessageStatus().GetStatus().String()
	return strings.Contains(strings.ToUpper(status), "TOMBSTONE")
}

// AdjustGoogleReplyTarget returns the reply id to put on the send RPC.
// action is "unchanged", "remapped", "dropped_placeholder", or "dropped_no_cursor".
// A local placeholder is dropped so the text still sends. A stored display id
// (field 24 field 2 / field 28) or the legacy field-1 id is rewritten to the
// read cursor when this page contains that message. An id that is not on the
// page is left alone so the caller can apply a cursor saved with the row.
func AdjustGoogleReplyTarget(messages []*gmproto.Message, replyToID string) (string, string) {
	replyToID = strings.TrimSpace(replyToID)
	if replyToID == "" {
		return "", ""
	}
	if db.IsOutgoingPlaceholderID(replyToID) || db.IsOpaqueClientPlaceholderID(replyToID) {
		return "", "dropped_placeholder"
	}
	var matched *gmproto.Message
	for _, msg := range messages {
		if msg == nil {
			continue
		}
		if client.GoogleStoredIDs(msg).Matches(replyToID) {
			matched = msg
			break
		}
	}
	if matched == nil {
		return replyToID, "unchanged"
	}
	cursor := strings.TrimSpace(client.MessageReadCursorID(matched))
	if cursor == "" || db.IsOutgoingPlaceholderID(cursor) || db.IsOpaqueClientPlaceholderID(cursor) {
		return "", "dropped_no_cursor"
	}
	if cursor != replyToID {
		return cursor, "remapped"
	}
	return cursor, "unchanged"
}

// GoogleRPCID is the id a Google message RPC should send.
// ID is empty when the target must not be sent (a local placeholder, or a
// display id whose live page has no cursor). Kind describes the stored id.
// Action is unchanged, remapped_stored, remapped_live, dropped_placeholder,
// or dropped_no_cursor. Local database lookups stay on the stored id.
type GoogleRPCID struct {
	ID     string
	Kind   string
	Action string
}

// GoogleMessageIDKind classifies a stored id for logs. It never returns the
// id itself. Cursor-shaped ids and legacy field-1 ids share "legacy".
func GoogleMessageIDKind(id string) string {
	id = strings.TrimSpace(id)
	switch {
	case id == "":
		return "empty"
	case db.IsOutgoingPlaceholderID(id) || db.IsOpaqueClientPlaceholderID(id):
		return "placeholder"
	case db.IsNestedDisplayMessageID(id):
		return "display"
	default:
		return "legacy"
	}
}

// ResolveGoogleRPCID maps any stored message id to the id Google's RPCs
// address (message.Vb). A stored cursor alias wins and skips the fetch.
// Legacy ids and ids that are already the cursor are left unchanged.
// A display id with no stored cursor is matched on one fetched page.
// Placeholders are dropped without a fetch. A fetch error keeps the display id.
func ResolveGoogleRPCID(logger zerolog.Logger, conversationID, anyID string, fetch func() ([]*gmproto.Message, error), storedCursor func(string) string) GoogleRPCID {
	id := strings.TrimSpace(anyID)
	out := GoogleRPCID{ID: id, Kind: GoogleMessageIDKind(id), Action: "unchanged"}
	if id == "" {
		return out
	}
	if out.Kind == "placeholder" {
		out.ID = ""
		out.Action = "dropped_placeholder"
		logGoogleIDAdjust(logger, conversationID, out)
		return out
	}
	if cursor := storedWireCursor(id, storedCursor); cursor != "" {
		out.ID = cursor
		out.Action = "remapped_stored"
		logGoogleIDAdjust(logger, conversationID, out)
		return out
	}
	if out.Kind != "display" || fetch == nil {
		return out
	}
	page, err := fetch()
	if err != nil {
		logGoogleMessageRPC(logger, conversationID, out.Kind, "Google message lookup failed", err)
		return out
	}
	adjusted, action := AdjustGoogleReplyTarget(page, id)
	switch action {
	case "remapped":
		out.ID = adjusted
		out.Action = "remapped_live"
		logGoogleIDAdjust(logger, conversationID, out)
	case "dropped_no_cursor":
		out.ID = ""
		out.Action = "dropped_no_cursor"
		logGoogleIDAdjust(logger, conversationID, out)
	default:
		out.ID = adjusted
		out.Action = action
	}
	return out
}

func storedWireCursor(id string, storedCursor func(string) string) string {
	if storedCursor == nil {
		return ""
	}
	cursor := strings.TrimSpace(storedCursor(id))
	if cursor == "" || cursor == id || db.IsOutgoingPlaceholderID(cursor) || db.IsOpaqueClientPlaceholderID(cursor) {
		return ""
	}
	return cursor
}

func logGoogleIDAdjust(logger zerolog.Logger, conversationID string, resolved GoogleRPCID) {
	logger.Info().
		Str("conv_id", strings.TrimSpace(conversationID)).
		Str("id_kind", resolved.Kind).
		Str("id_adjust", resolved.Action).
		Msg("Google message id adjusted")
}

func logGoogleMessageRPC(logger zerolog.Logger, conversationID, idKind, message string, err error) {
	if err == nil {
		return
	}
	kind, httpStatus, gmType := GoogleRPCKind(err)
	ev := logger.Warn().
		Str("conv_id", strings.TrimSpace(conversationID)).
		Str("id_kind", idKind).
		Str("rpc_error", kind)
	if httpStatus != 0 {
		ev = ev.Int("http_status", httpStatus)
	}
	if gmType != 0 {
		ev = ev.Int64("gm_error_type", gmType)
	}
	ev.Msg(message)
}

// LogGoogleReactionFailure records a reaction Google rejected or that failed
// in transport. The log has the conversation id and the stored id's kind.
func LogGoogleReactionFailure(logger zerolog.Logger, conversationID, idKind string, err error, rejected bool) {
	if err != nil {
		logGoogleMessageRPC(logger, conversationID, idKind, "Google reaction failed", err)
		return
	}
	if !rejected {
		return
	}
	logger.Warn().
		Str("conv_id", strings.TrimSpace(conversationID)).
		Str("id_kind", idKind).
		Bool("rejected", true).
		Msg("Google reaction failed")
}

// PrepareGoogleReplyID resolves a reply target. It is ResolveGoogleRPCID's
// wire id: empty when the quote must be omitted.
func PrepareGoogleReplyID(logger zerolog.Logger, conversationID, replyToID string, fetch func() ([]*gmproto.Message, error), storedCursor ...func(string) string) string {
	var stored func(string) string
	if len(storedCursor) > 0 {
		stored = storedCursor[0]
	}
	return ResolveGoogleRPCID(logger, conversationID, replyToID, fetch, stored).ID
}

// ResolveGoogleMessageID resolves anyID with this app's stored cursors and,
// for a display id that has none, one page from the live Google client.
func (a *App) ResolveGoogleMessageID(conversationID, anyID string) GoogleRPCID {
	if a == nil {
		return ResolveGoogleRPCID(zerolog.Nop(), conversationID, anyID, nil, nil)
	}
	var fetch func() ([]*gmproto.Message, error)
	if gm := a.getGMClient(); gm != nil {
		fetch = func() ([]*gmproto.Message, error) {
			resp, err := gm.FetchMessages(conversationID, GoogleReplyLookupCount, nil)
			if err != nil {
				return nil, err
			}
			if resp == nil {
				return nil, nil
			}
			return resp.GetMessages(), nil
		}
	}
	return ResolveGoogleRPCID(a.Logger, conversationID, anyID, fetch, a.storedGoogleCursor)
}

// SendGoogleReaction resolves messageID and sends the reaction. A rejected
// response is an error. The log records the conversation id and id kind.
func (a *App) SendGoogleReaction(conversationID, messageID, emoji, action string) error {
	if a == nil {
		return errors.New("not connected")
	}
	resolved := a.ResolveGoogleMessageID(conversationID, messageID)
	if resolved.ID == "" {
		return errors.New("message cannot be addressed on Google")
	}
	gm := a.getGMClient()
	sender, ok := gm.(googleReactionSender)
	if gm == nil || !ok {
		return errors.New("not connected")
	}
	var sim *gmproto.SIMPayload
	if conv, err := sender.GetConversation(conversationID); err == nil {
		_, sim = ExtractSIMAndParticipant(conv)
	}
	payload := BuildReactionPayload(resolved.ID, emoji, action, sim)
	resp, err := sender.SendReaction(payload)
	if err != nil {
		a.HandleGoogleAuthExpiredError(err)
		LogGoogleReactionFailure(a.Logger, conversationID, resolved.Kind, err, false)
		return err
	}
	if resp == nil || !resp.GetSuccess() {
		LogGoogleReactionFailure(a.Logger, conversationID, resolved.Kind, nil, true)
		return errors.New("Google Messages rejected the reaction")
	}
	return nil
}

type googleReactionSender interface {
	GetConversation(conversationID string) (*gmproto.Conversation, error)
	SendReaction(payload *gmproto.SendReactionRequest) (*gmproto.SendReactionResponse, error)
}

// PrepareGoogleReplyID resolves a reply target using the live Google client.
func (a *App) PrepareGoogleReplyID(conversationID, replyToID string) string {
	if a == nil {
		return ResolveGoogleRPCID(zerolog.Nop(), conversationID, replyToID, nil, nil).ID
	}
	return a.ResolveGoogleMessageID(conversationID, replyToID).ID
}

func (a *App) storedGoogleCursor(id string) string {
	if a == nil || a.Store == nil {
		return ""
	}
	vb, err := a.Store.GoogleCursorID(id)
	if err != nil {
		return ""
	}
	return vb
}
