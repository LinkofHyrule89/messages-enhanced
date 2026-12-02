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

// PrepareGoogleReplyID resolves replyToID against one page of live messages.
// fetch is called only when the id is not a local placeholder. A fetch error
// keeps the original id. storedCursor, when set, supplies the Vb saved for a
// message that is not on this page (a legacy stored id whose cursor differs).
func PrepareGoogleReplyID(logger zerolog.Logger, conversationID, replyToID string, fetch func() ([]*gmproto.Message, error), storedCursor ...func(string) string) string {
	replyToID = strings.TrimSpace(replyToID)
	if replyToID == "" {
		return ""
	}
	if adjusted, action := AdjustGoogleReplyTarget(nil, replyToID); action == "dropped_placeholder" {
		logger.Info().Str("conv_id", conversationID).Str("reply_adjust", action).Msg("Google reply target adjusted")
		return adjusted
	}
	if fetch == nil {
		return applyStoredReplyCursor(logger, conversationID, replyToID, storedCursor)
	}
	msgs, err := fetch()
	if err != nil {
		logGoogleRPC(logger, conversationID, "Google reply lookup failed", err)
		return applyStoredReplyCursor(logger, conversationID, replyToID, storedCursor)
	}
	adjusted, action := AdjustGoogleReplyTarget(msgs, replyToID)
	if action == "unchanged" {
		return applyStoredReplyCursor(logger, conversationID, adjusted, storedCursor)
	}
	if action == "remapped" || action == "dropped_no_cursor" {
		logger.Info().Str("conv_id", conversationID).Str("reply_adjust", action).Msg("Google reply target adjusted")
	}
	return adjusted
}

func applyStoredReplyCursor(logger zerolog.Logger, conversationID, replyToID string, storedCursor []func(string) string) string {
	if replyToID == "" || len(storedCursor) == 0 || storedCursor[0] == nil {
		return replyToID
	}
	vb := strings.TrimSpace(storedCursor[0](replyToID))
	if vb == "" || vb == replyToID || db.IsOutgoingPlaceholderID(vb) || db.IsOpaqueClientPlaceholderID(vb) {
		return replyToID
	}
	logger.Info().Str("conv_id", conversationID).Str("reply_adjust", "remapped_stored").Msg("Google reply target adjusted")
	return vb
}

// PrepareGoogleReplyID resolves a reply target using the live Google client.
func (a *App) PrepareGoogleReplyID(conversationID, replyToID string) string {
	if a == nil {
		return strings.TrimSpace(replyToID)
	}
	gm := a.getGMClient()
	return PrepareGoogleReplyID(a.Logger, conversationID, replyToID, func() ([]*gmproto.Message, error) {
		if gm == nil {
			return nil, errors.New("not connected")
		}
		resp, err := gm.FetchMessages(conversationID, GoogleReplyLookupCount, nil)
		if err != nil {
			return nil, err
		}
		return resp.GetMessages(), nil
	}, a.storedGoogleCursor)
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
