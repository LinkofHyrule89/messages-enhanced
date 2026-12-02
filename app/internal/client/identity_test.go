package client

import (
	"testing"

	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

func TestMessageIDKeepsPrimary(t *testing.T) {
	msg := &gmproto.Message{
		MessageID:      "server-msg-1",
		ConversationID: "conv-1",
		AnotherMessageID: &gmproto.AnotherMessageID{
			MessageID: "tmp_should_not_win",
			AnotherID: "other-id",
		},
	}
	setUnknownMessage(msg, 28, idMessage("field-28-id", ""))
	if got := MessageID(msg); got != "server-msg-1" {
		t.Fatalf("primary id = %q", got)
	}
	if got := MessageConversationID(msg); got != "conv-1" {
		t.Fatalf("primary conversation id = %q", got)
	}
}

func TestMessageIDFallsBackToNestedIDs(t *testing.T) {
	msg := &gmproto.Message{
		MessageStatus: &gmproto.MessageStatus{Status: gmproto.MessageStatusType_INCOMING_COMPLETE},
		SomeKindOfGroupID: &gmproto.SomeKindOfGroupID{
			ConversationID: "group-conv-1",
		},
		AnotherMessageID: &gmproto.AnotherMessageID{
			MessageID: "pair-field-1",
			AnotherID: "pair-field-2",
		},
	}
	if got := MessageID(msg); got != "pair-field-2" {
		t.Fatalf("field 24 id = %q, want field 2", got)
	}
	if got := MessageConversationID(msg); got != "group-conv-1" {
		t.Fatalf("group conversation id = %q", got)
	}

	setUnknownMessage(msg, 28, nestedBytes(3, idMessage("revision-id", "")))
	if got := MessageID(msg); got != "revision-id" {
		t.Fatalf("field 28 id = %q", got)
	}
}

func TestGoogleStoredIDsKeepsLegacyField(t *testing.T) {
	msg := &gmproto.Message{
		MessageID: "202085",
		AnotherMessageID: &gmproto.AnotherMessageID{
			MessageID: "vb-cursor",
			AnotherID: "MxDisplayExample",
		},
	}
	ids := GoogleStoredIDs(msg)
	if ids.Canonical != "202085" || ids.Legacy != "202085" || ids.Display != "MxDisplayExample" || ids.Cursor != "vb-cursor" {
		t.Fatalf("ids = %+v", ids)
	}
	if !ids.Matches("202085") || !ids.Matches("MxDisplayExample") || !ids.Matches("vb-cursor") {
		t.Fatal("payload ids must all match the stored row")
	}

	nestedOnly := &gmproto.Message{
		AnotherMessageID: &gmproto.AnotherMessageID{
			MessageID: "vb-cursor",
			AnotherID: "MxDisplayExample",
		},
	}
	ids = GoogleStoredIDs(nestedOnly)
	if ids.Canonical != "MxDisplayExample" || ids.Legacy != "" || ids.Cursor != "vb-cursor" {
		t.Fatalf("nested ids = %+v", ids)
	}
}

func TestMessageReadCursorIDUsesField24Field1(t *testing.T) {
	msg := &gmproto.Message{
		MessageID: "field-1",
		AnotherMessageID: &gmproto.AnotherMessageID{
			MessageID: "rpc-cursor",
			AnotherID: "display-id",
		},
	}
	setUnknownMessage(msg, 28, nestedBytes(3, idMessage("revision-id", "")))
	if got := MessageReadCursorID(msg); got != "rpc-cursor" {
		t.Fatalf("cursor = %q, want field 24 field 1", got)
	}
	if got := MessageID(msg); got != "field-1" {
		t.Fatalf("stored id = %q, want the primary id", got)
	}

	nestedOnly := &gmproto.Message{
		AnotherMessageID: &gmproto.AnotherMessageID{
			MessageID: "rpc-cursor",
			AnotherID: "display-id",
		},
	}
	if got := MessageReadCursorID(nestedOnly); got != "rpc-cursor" {
		t.Fatalf("nested cursor = %q", got)
	}
	if got := MessageID(nestedOnly); got != "display-id" {
		t.Fatalf("display id = %q, want field 24 field 2", got)
	}

	displayOnly := &gmproto.Message{
		AnotherMessageID: &gmproto.AnotherMessageID{AnotherID: "display-id"},
	}
	if got := MessageReadCursorID(displayOnly); got != "" {
		t.Fatalf("cursor without field 1 = %q, want empty", got)
	}
}

func TestMessageIDPrefersRealIDOverPlaceholder(t *testing.T) {
	msg := &gmproto.Message{
		AnotherMessageID: &gmproto.AnotherMessageID{
			MessageID: "server-msg-real",
			AnotherID: "tmp_264794425382",
		},
	}
	if got := MessageID(msg); got != "server-msg-real" {
		t.Fatalf("id = %q, want the non-placeholder id", got)
	}
}

func TestMessageConversationIDUsesNestedGroupID(t *testing.T) {
	msg := &gmproto.Message{
		SomeKindOfGroupID: &gmproto.SomeKindOfGroupID{
			NestedID: &gmproto.SomeKindOfGroupID_NestedID{Id: "nested-group-id"},
		},
	}
	if got := MessageConversationID(msg); got != "nested-group-id" {
		t.Fatalf("nested group id = %q", got)
	}

	phone := &gmproto.Message{
		SomeKindOfGroupID: &gmproto.SomeKindOfGroupID{
			NestedID: &gmproto.SomeKindOfGroupID_NestedID{Id: "+15551212001"},
		},
	}
	if got := MessageConversationID(phone); got != "" {
		t.Fatalf("phone-shaped nested id = %q, want empty", got)
	}
}

func TestConversationIDAndRecency(t *testing.T) {
	conv := &gmproto.Conversation{
		LastMessageTimestamp: 1_700_000_000_000 * 1000,
		SomeKindOfGroupID: &gmproto.SomeKindOfGroupID{
			ConversationID: "conv-from-group",
		},
	}
	setUnknownMessage(conv, 33, previewPayload("latest-msg", 1_800_000_000_000))
	if got := ConversationID(conv); got != "conv-from-group" {
		t.Fatalf("conversation id = %q", got)
	}
	if got := ConversationRecencyMS(conv); got != 1_800_000_000_000 {
		t.Fatalf("recency = %d, want field 33 milliseconds", got)
	}

	primary := &gmproto.Conversation{ConversationID: "primary-conv"}
	if got := ConversationID(primary); got != "primary-conv" {
		t.Fatalf("primary conversation id = %q", got)
	}
}

func TestConversationRecencyTreatsHugePreviewAsMicroseconds(t *testing.T) {
	conv := &gmproto.Conversation{}
	setUnknownMessage(conv, 33, previewPayload("latest-msg", 1_800_000_000_000_000))
	if got := ConversationRecencyMS(conv); got != 1_800_000_000_000 {
		t.Fatalf("recency = %d", got)
	}
}

func TestEmptyIDsStayEmpty(t *testing.T) {
	if MessageID(nil) != "" || MessageConversationID(nil) != "" || ConversationID(nil) != "" {
		t.Fatal("nil messages must not invent an id")
	}
	if MessageID(&gmproto.Message{}) != "" || MessageConversationID(&gmproto.Message{}) != "" {
		t.Fatal("a message with no id fields must stay empty")
	}
}

func idMessage(field1, field2 string) []byte {
	var b []byte
	if field1 != "" {
		b = protowire.AppendTag(b, 1, protowire.BytesType)
		b = protowire.AppendString(b, field1)
	}
	if field2 != "" {
		b = protowire.AppendTag(b, 2, protowire.BytesType)
		b = protowire.AppendString(b, field2)
	}
	return b
}

func nestedBytes(field protowire.Number, payload []byte) []byte {
	b := protowire.AppendTag(nil, field, protowire.BytesType)
	return protowire.AppendBytes(b, payload)
}

func previewPayload(messageID string, timestamp uint64) []byte {
	b := nestedBytes(1, idMessage(messageID, ""))
	b = protowire.AppendTag(b, 2, protowire.VarintType)
	return protowire.AppendVarint(b, timestamp)
}

func setUnknownMessage(m proto.Message, field protowire.Number, payload []byte) {
	m.ProtoReflect().SetUnknown(nestedBytes(field, payload))
}
