package app

import (
	"database/sql"
	"errors"
	"testing"

	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/maxghenis/openmessage/internal/db"
)

func TestBackfillPagesNestedIDsWhenPreviewIsNewer(t *testing.T) {
	const (
		localTS = int64(1_700_000_000_000)
		newerTS = localTS + 120_000
	)
	conv := &gmproto.Conversation{
		Name:                 "Alex",
		LastMessageTimestamp: localTS * 1000,
		SomeKindOfGroupID: &gmproto.SomeKindOfGroupID{
			ConversationID: "c-real",
		},
	}
	setPreview(conv, uint64(newerTS))

	newMsg := &gmproto.Message{
		Timestamp:     newerTS * 1000,
		MessageStatus: &gmproto.MessageStatus{Status: gmproto.MessageStatusType_INCOMING_COMPLETE},
		SomeKindOfGroupID: &gmproto.SomeKindOfGroupID{
			ConversationID: "c-real",
		},
		AnotherMessageID: &gmproto.AnotherMessageID{AnotherID: "m-new"},
		MessageInfo: []*gmproto.MessageInfo{{
			Data: &gmproto.MessageInfo_MessageContent{
				MessageContent: &gmproto.MessageContent{Content: "caught up"},
			},
		}},
	}
	unresolved := &gmproto.Message{
		Timestamp:     newerTS * 1000,
		MessageStatus: &gmproto.MessageStatus{Status: gmproto.MessageStatusType_INCOMING_COMPLETE},
		MessageInfo: []*gmproto.MessageInfo{{
			Data: &gmproto.MessageInfo_MessageContent{
				MessageContent: &gmproto.MessageContent{Content: "no id"},
			},
		}},
	}

	mock := &mockGMClient{
		conversations: map[gmproto.ListConversationsRequest_Folder][][]*gmproto.Conversation{
			gmproto.ListConversationsRequest_INBOX: {{
				conv,
				{Name: "No ID"},
			}},
		},
		messages: map[string][][]*gmproto.Message{
			"c-real": {
				{newMsg, unresolved},
				{makeMsg("m-old", "c-real", "existing", localTS)},
			},
		},
		fetchCalls: map[string]int{},
	}
	a := newTestApp(t, mock)
	if err := a.Store.UpsertConversation(&db.Conversation{
		ConversationID: "c-real",
		Name:           "Alex",
		LastMessageTS:  localTS,
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.UpsertMessage(&db.Message{
		MessageID:      "m-old",
		ConversationID: "c-real",
		Body:           "existing",
		TimestampMS:    localTS,
	}); err != nil {
		t.Fatal(err)
	}

	if err := a.Backfill(); err != nil {
		t.Fatal(err)
	}
	if mock.fetchCalls["c-real"] != 2 {
		t.Fatalf("fetch calls = %d, want 2 pages until the stored message", mock.fetchCalls["c-real"])
	}
	got, err := a.Store.GetMessageByID("m-new")
	if err != nil || got == nil || got.ConversationID != "c-real" || got.Body != "caught up" {
		t.Fatalf("new message = %+v err=%v", got, err)
	}
	blank, err := a.Store.GetMessageByID("")
	if err != nil || blank != nil {
		t.Fatalf("blank message = %+v err=%v", blank, err)
	}
	stored, err := a.Store.GetConversation("c-real")
	if err != nil || stored == nil {
		t.Fatalf("conversation err=%v", err)
	}
	if stored.LastMessageTS < newerTS {
		t.Fatalf("last_message_ts = %d, want at least %d", stored.LastMessageTS, newerTS)
	}
	emptyConv, err := a.Store.GetConversation("")
	if err == nil && emptyConv != nil {
		t.Fatalf("blank conversation = %+v", emptyConv)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
}

func setPreview(m proto.Message, timestampMS uint64) {
	payload := protowire.AppendTag(nil, 1, protowire.BytesType)
	payload = protowire.AppendBytes(payload, protowire.AppendString(protowire.AppendTag(nil, 1, protowire.BytesType), "latest"))
	payload = protowire.AppendTag(payload, 2, protowire.VarintType)
	payload = protowire.AppendVarint(payload, timestampMS)
	unknown := protowire.AppendTag(nil, 33, protowire.BytesType)
	unknown = protowire.AppendBytes(unknown, payload)
	m.ProtoReflect().SetUnknown(unknown)
}
