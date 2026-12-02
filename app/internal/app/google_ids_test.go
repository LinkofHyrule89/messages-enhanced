package app

import (
	"testing"

	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"

	"github.com/maxghenis/openmessage/internal/db"
)

func TestStoreMessageReusesLegacyID(t *testing.T) {
	a := newTestApp(t, &mockGMClient{})
	if err := a.Store.UpsertMessage(&db.Message{
		MessageID: "202085", ConversationID: "c1", Body: "hello",
		TimestampMS: 1_700_000_000_000, Status: "INCOMING_COMPLETE", SourcePlatform: "sms",
	}); err != nil {
		t.Fatal(err)
	}
	msg := &gmproto.Message{
		ConversationID: "c1",
		Timestamp:      1_700_000_000_000 * 1000,
		MessageStatus:  &gmproto.MessageStatus{Status: gmproto.MessageStatusType_INCOMING_COMPLETE},
		AnotherMessageID: &gmproto.AnotherMessageID{
			MessageID: "vb-cursor",
			AnotherID: "MxDisplayExample",
		},
		MessageInfo: []*gmproto.MessageInfo{{
			Data: &gmproto.MessageInfo_MessageContent{
				MessageContent: &gmproto.MessageContent{Content: "hello"},
			},
		}},
	}
	a.storeMessage(msg)
	a.storeMessage(msg)

	msgs, err := a.Store.GetMessagesByConversation("c1", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || msgs[0].MessageID != "202085" {
		t.Fatalf("messages = %+v", msgs)
	}
	cursor, err := a.Store.GoogleCursorID("202085")
	if err != nil || cursor != "vb-cursor" {
		t.Fatalf("cursor = %q err=%v", cursor, err)
	}
}

func TestRecentReconcileStopsWhenNestedIDMatchesStoredLegacy(t *testing.T) {
	old := &gmproto.Message{
		ConversationID: "c1",
		Timestamp:      100 * 1000,
		MessageStatus:  &gmproto.MessageStatus{Status: gmproto.MessageStatusType_INCOMING_COMPLETE},
		AnotherMessageID: &gmproto.AnotherMessageID{
			MessageID: "m-old",
			AnotherID: "MxDisplayExample",
		},
		MessageInfo: []*gmproto.MessageInfo{{
			Data: &gmproto.MessageInfo_MessageContent{
				MessageContent: &gmproto.MessageContent{Content: "existing"},
			},
		}},
	}
	mock := &mockGMClient{
		conversations: map[gmproto.ListConversationsRequest_Folder][][]*gmproto.Conversation{
			gmproto.ListConversationsRequest_INBOX: {{makeConv("c1", "Alex")}},
		},
		messages: map[string][][]*gmproto.Message{
			"c1": {
				{makeMsg("m-new", "c1", "newer", 500), old},
				{makeMsg("m-ancient", "c1", "older", 50)},
			},
		},
		fetchCalls: map[string]int{},
	}
	a := newTestApp(t, mock)
	if err := a.Store.UpsertConversation(&db.Conversation{ConversationID: "c1", Name: "Alex", LastMessageTS: 100}); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.UpsertMessage(&db.Message{
		MessageID: "m-old", ConversationID: "c1", Body: "existing", TimestampMS: 100,
		Status: "INCOMING_COMPLETE", SourcePlatform: "sms",
	}); err != nil {
		t.Fatal(err)
	}

	a.reconcileRecentConversations("test")

	if mock.fetchCalls["c1"] != 1 {
		t.Fatalf("fetch calls = %d, want 1 page once the stored id is recognized", mock.fetchCalls["c1"])
	}
	msgs, err := a.Store.GetMessagesByConversation("c1", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 {
		t.Fatalf("messages = %d, want the new message and the legacy row", len(msgs))
	}
	for _, m := range msgs {
		if m.MessageID == "MxDisplayExample" || m.MessageID == "m-ancient" {
			t.Fatalf("unexpected row %s", m.MessageID)
		}
	}
}
