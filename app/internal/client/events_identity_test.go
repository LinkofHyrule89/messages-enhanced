package client

import (
	"testing"

	"github.com/rs/zerolog"
	"go.mau.fi/mautrix-gmessages/pkg/libgm"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"

	"github.com/maxghenis/openmessage/internal/db"
)

func TestHandleMessageStoresNestedIDs(t *testing.T) {
	store, err := db.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	msg := &gmproto.Message{
		MessageStatus: &gmproto.MessageStatus{Status: gmproto.MessageStatusType_INCOMING_COMPLETE},
		Timestamp:     2_000_000,
		SomeKindOfGroupID: &gmproto.SomeKindOfGroupID{
			ConversationID: "conv-nested",
		},
		AnotherMessageID: &gmproto.AnotherMessageID{AnotherID: "msg-nested"},
		MessageInfo: []*gmproto.MessageInfo{{
			Data: &gmproto.MessageInfo_MessageContent{
				MessageContent: &gmproto.MessageContent{Content: "hello"},
			},
		}},
	}
	h := &EventHandler{Store: store, Logger: zerolog.Nop()}
	h.handleMessage(&libgm.WrappedMessage{Message: msg})

	got, err := store.GetMessageByID("msg-nested")
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.ConversationID != "conv-nested" || got.Body != "hello" {
		t.Fatalf("stored message = %+v", got)
	}
	blank, err := store.GetMessageByID("")
	if err != nil {
		t.Fatal(err)
	}
	if blank != nil {
		t.Fatal("empty message id was stored")
	}
}

func TestHandleMessageSkipsUnresolvableID(t *testing.T) {
	store, err := db.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	var refetches []string
	h := &EventHandler{
		Store:  store,
		Logger: zerolog.Nop(),
		OnRealtimeGapRecovered: func(reason string) {
			refetches = append(refetches, reason)
		},
	}
	h.handleMessage(&libgm.WrappedMessage{Message: &gmproto.Message{
		MessageStatus: &gmproto.MessageStatus{Status: gmproto.MessageStatusType_INCOMING_COMPLETE},
		SomeKindOfGroupID: &gmproto.SomeKindOfGroupID{
			ConversationID: "conv-only",
		},
		MessageInfo: []*gmproto.MessageInfo{{
			Data: &gmproto.MessageInfo_MessageContent{
				MessageContent: &gmproto.MessageContent{Content: "x"},
			},
		}},
	}})
	blank, err := store.GetMessageByID("")
	if err != nil {
		t.Fatal(err)
	}
	if blank != nil {
		t.Fatal("unresolvable message was stored")
	}
	if len(refetches) != 1 || refetches[0] != "unresolved_message_id" {
		t.Fatalf("refetch reasons = %v", refetches)
	}
}

func TestStoreConversationUsesPreviewTimestamp(t *testing.T) {
	store, err := db.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	conv := &gmproto.Conversation{
		Name:                 "Alex",
		LastMessageTimestamp: 1_000_000,
		SomeKindOfGroupID: &gmproto.SomeKindOfGroupID{
			ConversationID: "conv-nested",
		},
	}
	setUnknownMessage(conv, 33, previewPayload("latest", 5_000))
	h := &EventHandler{Store: store, Logger: zerolog.Nop()}
	if !h.storeConversation(conv) {
		t.Fatal("conversation was not stored")
	}
	got, err := store.GetConversation("conv-nested")
	if err != nil || got == nil {
		t.Fatalf("conversation = %+v err=%v", got, err)
	}
	if got.LastMessageTS != 5_000 {
		t.Fatalf("last_message_ts = %d, want preview time 5000", got.LastMessageTS)
	}
	if got.Name != "Alex" {
		t.Fatalf("name = %q", got.Name)
	}
}
