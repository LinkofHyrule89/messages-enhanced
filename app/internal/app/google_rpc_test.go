package app

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"go.mau.fi/mautrix-gmessages/pkg/libgm"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/events"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"
)

func TestGoogleRPCKindReportsCodesOnly(t *testing.T) {
	kind, httpStatus, gmType := GoogleRPCKind(libgm.ErrResponseTimeout)
	if kind != "timeout" || httpStatus != 0 || gmType != 0 {
		t.Fatalf("timeout = %s %d %d", kind, httpStatus, gmType)
	}

	err := events.RequestError{
		Data: &gmproto.ErrorResponse{Type: 5, Message: "Requested entity was not found."},
		HTTP: &events.HTTPError{Resp: &http.Response{StatusCode: 404}},
	}
	kind, httpStatus, gmType = GoogleRPCKind(err)
	if kind != "google_rpc" || httpStatus != 404 || gmType != 5 {
		t.Fatalf("rpc = %s %d %d", kind, httpStatus, gmType)
	}
}

func TestGoogleSendRejectedMessageDistinguishesFailure2(t *testing.T) {
	msg := GoogleSendRejectedMessage(gmproto.SendMessageResponse_FAILURE_2.String(), true)
	if !strings.Contains(msg, "FAILURE_2") || !strings.Contains(msg, "did not send") {
		t.Fatalf("FAILURE_2 message = %q", msg)
	}
	if strings.Contains(msg, "default SMS") {
		t.Fatalf("FAILURE_2 is not the default-SMS status: %q", msg)
	}
	if strings.Contains(GoogleSendRejectedMessage(gmproto.SendMessageResponse_FAILURE_4.String(), true), "did not send") {
		t.Fatal("FAILURE_4 should stay the default-SMS error")
	}
}

func TestAdjustGoogleReplyTargetRemapsDisplayID(t *testing.T) {
	page := []*gmproto.Message{{
		AnotherMessageID: &gmproto.AnotherMessageID{
			MessageID: "rpc-cursor",
			AnotherID: "display-id",
		},
	}}
	got, action := AdjustGoogleReplyTarget(page, "display-id")
	if got != "rpc-cursor" || action != "remapped" {
		t.Fatalf("display id -> %q %s", got, action)
	}
	got, action = AdjustGoogleReplyTarget(page, "rpc-cursor")
	if got != "rpc-cursor" || action != "unchanged" {
		t.Fatalf("cursor id -> %q %s", got, action)
	}
	got, action = AdjustGoogleReplyTarget(page, "ac451e41-1111-4111-8111-111111111111")
	if got != "" || action != "dropped_placeholder" {
		t.Fatalf("uuid reply -> %q %s", got, action)
	}
	displayOnly := []*gmproto.Message{{
		AnotherMessageID: &gmproto.AnotherMessageID{AnotherID: "display-only"},
	}}
	got, action = AdjustGoogleReplyTarget(displayOnly, "display-only")
	if got != "" || action != "dropped_no_cursor" {
		t.Fatalf("no cursor -> %q %s", got, action)
	}
	got, action = AdjustGoogleReplyTarget(page, "older-field-1")
	if got != "older-field-1" || action != "unchanged" {
		t.Fatalf("unknown id -> %q %s", got, action)
	}

	legacy := []*gmproto.Message{{
		MessageID: "202085",
		AnotherMessageID: &gmproto.AnotherMessageID{
			MessageID: "vb-cursor",
			AnotherID: "MxDisplayExample",
		},
	}}
	got, action = AdjustGoogleReplyTarget(legacy, "202085")
	if got != "vb-cursor" || action != "remapped" {
		t.Fatalf("legacy id -> %q %s", got, action)
	}
	got, action = AdjustGoogleReplyTarget(legacy, "MxDisplayExample")
	if got != "vb-cursor" || action != "remapped" {
		t.Fatalf("display id on a legacy message -> %q %s", got, action)
	}
}

func TestPrepareGoogleReplyIDUsesStoredCursorForLegacyID(t *testing.T) {
	got := PrepareGoogleReplyID(zerolog.Nop(), "c1", "202085", func() ([]*gmproto.Message, error) {
		return nil, nil
	}, func(id string) string {
		if id == "202085" {
			return "vb-cursor"
		}
		return ""
	})
	if got != "vb-cursor" {
		t.Fatalf("stored cursor = %q", got)
	}
}

func TestGoogleReadCursorSkipsTombstoneAndPlaceholder(t *testing.T) {
	msgs := []*gmproto.Message{
		{
			MessageID: "tmp_111",
			Timestamp: 300,
			MessageStatus: &gmproto.MessageStatus{
				Status: gmproto.MessageStatusType_OUTGOING_COMPLETE,
			},
		},
		{
			MessageID:     "tomb",
			Timestamp:     200,
			MessageStatus: &gmproto.MessageStatus{Status: gmproto.MessageStatusType_TOMBSTONE_PARTICIPANT_JOINED},
		},
		{
			Timestamp: 100,
			MessageStatus: &gmproto.MessageStatus{
				Status: gmproto.MessageStatusType_INCOMING_COMPLETE,
			},
			AnotherMessageID: &gmproto.AnotherMessageID{
				MessageID: "rpc-cursor",
				AnotherID: "display-id",
			},
		},
	}
	if got := GoogleReadCursor(msgs); got != "rpc-cursor" {
		t.Fatalf("cursor = %q", got)
	}
}

func TestPrepareGoogleReplyIDDropsPlaceholderWithoutFetch(t *testing.T) {
	called := false
	got := PrepareGoogleReplyID(zerolog.Nop(), "c1", "tm-local", func() ([]*gmproto.Message, error) {
		called = true
		return nil, errors.New("should not fetch")
	})
	if got != "" || called {
		t.Fatalf("got %q called %v", got, called)
	}
}

func TestLogGoogleSendFailureIncludesStatusCode(t *testing.T) {
	var buf strings.Builder
	logger := zerolog.New(&buf)
	LogGoogleSendFailure(logger, "2", &gmproto.SendMessageResponse{
		Status: gmproto.SendMessageResponse_FAILURE_2,
	}, nil)
	line := buf.String()
	if !strings.Contains(line, `"gm_status":"FAILURE_2"`) || !strings.Contains(line, `"gm_status_code":2`) {
		t.Fatalf("log = %s", line)
	}
	if strings.Contains(line, "body") || strings.Contains(line, "+1") {
		t.Fatalf("log included content: %s", line)
	}
}
