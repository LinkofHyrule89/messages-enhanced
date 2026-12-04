package google

import (
	"context"
	"strings"
	"testing"
	"time"

	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"

	"github.com/maxghenis/openmessage/internal/bridge"
	"github.com/maxghenis/openmessage/internal/db"
)

func TestGoogleAdapterRPCsUseStoredCursor(t *testing.T) {
	const (
		conv   = "remote-conversation"
		stored = "MxDisplayExample"
		cursor = "vb-cursor"
	)
	seed := func(t *testing.T, hostStore *db.Store) {
		t.Helper()
		if err := hostStore.UpsertConversation(&db.Conversation{ConversationID: conv, SourcePlatform: "sms"}); err != nil {
			t.Fatal(err)
		}
		if err := hostStore.UpsertGoogleMessage(&db.Message{
			MessageID: stored, ConversationID: conv, TimestampMS: 1000,
			Status: "INCOMING_COMPLETE", Body: "hi", SourcePlatform: "sms",
		}, db.GoogleStoredIDs{
			Canonical: stored,
			Display:   stored,
			Cursor:    cursor,
		}); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("reaction", func(t *testing.T) {
		fake := &fakeReactionSendClient{
			conversationResult: &gmproto.Conversation{ConversationID: conv},
			sendResult:         &gmproto.SendReactionResponse{Success: true},
		}
		a := newReactionSendTestAdapter(t, fake)
		seed(t, a.host.Store)
		for _, action := range []bridge.ReactionAction{bridge.ReactionAdd, bridge.ReactionRemove, bridge.ReactionSwitch} {
			fake.sent = nil
			if _, err := a.SendReaction(context.Background(), bridge.ReactionRequest{
				Conversation: bridge.ConversationRef{RemoteID: conv},
				Target:       bridge.MessageRef{RemoteID: stored},
				Emoji:        "😂",
				Action:       action,
			}); err != nil {
				t.Fatal(err)
			}
			if fake.sent.GetMessageID() != cursor {
				t.Fatalf("%s wire id = %q, want %s", action, fake.sent.GetMessageID(), cursor)
			}
		}
	})

	t.Run("reply", func(t *testing.T) {
		fake := &fakeTextSendClient{
			conversationResult: &gmproto.Conversation{ConversationID: conv},
			sendResult:         &gmproto.SendMessageResponse{Status: gmproto.SendMessageResponse_SUCCESS},
		}
		a := newTextSendTestAdapter(t, fake)
		seed(t, a.host.Store)
		if _, err := a.SendText(context.Background(), bridge.TextRequest{
			Conversation: bridge.ConversationRef{RemoteID: conv},
			Body:         "hello",
			ReplyTo:      &bridge.MessageRef{RemoteID: stored},
			RequestID:    "transport-request-id",
		}); err != nil {
			t.Fatal(err)
		}
		if fake.sent.GetReply().GetMessageID() != cursor {
			t.Fatalf("reply id = %q, want %s", fake.sent.GetReply().GetMessageID(), cursor)
		}
		if fake.sent.GetTmpID() != "transport-request-id" {
			t.Fatalf("tmp id = %q", fake.sent.GetTmpID())
		}
	})

	t.Run("caption reply", func(t *testing.T) {
		fake := &fakeMediaSendClient{
			uploadResult:       &gmproto.MediaContent{MediaID: "media-id"},
			conversationResult: &gmproto.Conversation{ConversationID: conv},
			sendResults: []*gmproto.SendMessageResponse{
				{Status: gmproto.SendMessageResponse_SUCCESS},
				{Status: gmproto.SendMessageResponse_SUCCESS},
			},
		}
		a := newMediaSendTestAdapter(t, fake)
		seed(t, a.host.Store)
		if _, err := a.SendMedia(context.Background(), bridge.MediaRequest{
			Conversation: bridge.ConversationRef{RemoteID: conv},
			Reader:       strings.NewReader("x"),
			Size:         1,
			Caption:      "caption",
			ReplyTo:      &bridge.MessageRef{RemoteID: stored},
			RequestID:    "media-request-id",
		}); err != nil {
			t.Fatal(err)
		}
		if len(fake.sent) != 2 {
			t.Fatalf("sends = %d, want media plus caption", len(fake.sent))
		}
		if fake.sent[0].GetReply() != nil {
			t.Fatal("media payload carried a reply id")
		}
		if fake.sent[1].GetReply().GetMessageID() != cursor {
			t.Fatalf("caption reply id = %q, want %s", fake.sent[1].GetReply().GetMessageID(), cursor)
		}
	})

	t.Run("mark read", func(t *testing.T) {
		fake := &fakeReadSendClient{}
		a := newReadSendTestAdapter(t, fake)
		seed(t, a.host.Store)
		if err := a.MarkRead(context.Background(), bridge.ReadReceiptRequest{
			Conversation: bridge.ConversationRef{RemoteID: conv},
			Messages:     []bridge.MessageRef{{RemoteID: stored}},
			ReadAt:       time.Date(2026, time.July, 15, 13, 14, 15, 0, time.UTC),
		}); err != nil {
			t.Fatal(err)
		}
		if fake.messageID != cursor {
			t.Fatalf("mark read id = %q, want %s", fake.messageID, cursor)
		}
	})
}
