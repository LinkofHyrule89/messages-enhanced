package client

import (
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/rs/zerolog"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/maxghenis/openmessage/internal/db"
)

// Identity fields below are the ones the public Messages for Web client
// (config build 20261130) still reads. Field numbers only — the client
// script is not vendored.
//
// Message id: string field 1. When that is empty, nested id message at
// field 24, then (if it carries a different id) field 28's nested id at
// its field 3. Inside an id message, string field 2 wins over field 1.
// A local send placeholder (tm-/tmp_/uuid) loses to a non-placeholder id
// in the other slot so a temporary id cannot become the stored key.
// The stored row keeps field 1 when it is set. Field 24, field 28, and the
// read cursor (field 24 field 1, else field 1) are recorded as aliases so a
// later payload that only carries the nested id updates that same row.
//
// Conversation id: message field 7, or conversation field 1. When that is
// empty, SomeKindOfGroupID field 1, else its nested id (field 2, string 1)
// when that value is not a phone number. The web client hashes group
// field 3 with a per-browser salt for its own id; that raw value is not
// stored here.
//
// Conversation recency: max of field 5 (microseconds) and field 33's
// field 2, which the web client uses as the preview time in milliseconds.

const (
	messageAlternateIDField  protowire.Number = 24
	messageRevisionField     protowire.Number = 28
	revisionIDField          protowire.Number = 3
	conversationPreviewField protowire.Number = 33
	previewTimestampField    protowire.Number = 2
	groupPhoneField          protowire.Number = 3

	// previewTimestampMicroseconds is large enough that a Messages timestamp
	// in milliseconds cannot reach it (year 5138) and a microsecond timestamp
	// from 2026 does.
	previewTimestampMicroseconds uint64 = 100_000_000_000_000
)

// MessageID is the id to store for msg. An empty string means none of the
// id fields the web client reads were set.
func MessageID(msg *gmproto.Message) string {
	id, _ := resolveMessageID(msg)
	return id
}

// MessageReadCursorID is the id Google's read and reply RPCs address.
// The web client (build 20261130) calls this message.Vb: field 24's field 1
// when that is set, otherwise message field 1. Field 24's field 2 and field
// 28 replace the display id (MessageID) and are not this cursor. MESSAGE_READ
// puts Vb in request field 3, and a reply puts Vb in the reply payload.
func MessageReadCursorID(msg *gmproto.Message) string {
	if msg == nil {
		return ""
	}
	field1, _ := anotherIDFields(msg.GetAnotherMessageID())
	if id := strings.TrimSpace(field1); id != "" {
		return id
	}
	return strings.TrimSpace(msg.GetMessageID())
}

// GoogleStoredIDs is every id Google attached to msg.
// Canonical is field 1 when it is set, otherwise MessageID (the nested id).
// Display is the nested id the web client shows. Cursor is message.Vb.
// Extra holds the other field 24 / field 28 strings. The store records every
// id other than Canonical as an alias of the row it keeps.
func GoogleStoredIDs(msg *gmproto.Message) db.GoogleStoredIDs {
	if msg == nil {
		return db.GoogleStoredIDs{}
	}
	legacy := strings.TrimSpace(msg.GetMessageID())
	canonical := legacy
	if canonical == "" {
		canonical = MessageID(msg)
	}
	field1, field2 := anotherIDFields(msg.GetAnotherMessageID())
	rev1, rev2 := revisionIDFields(msg)
	return db.GoogleStoredIDs{
		Canonical: canonical,
		Legacy:    legacy,
		Display:   nestedDisplayID(field1, field2, rev1, rev2),
		Cursor:    strings.TrimSpace(MessageReadCursorID(msg)),
		Extra:     []string{field1, field2, rev1, rev2},
	}
}

func nestedDisplayID(field1, field2, rev1, rev2 string) string {
	from24 := preferID(field2, field1)
	from28 := preferID(rev2, rev1)
	id := from24
	if from28 != "" && from28 != id {
		id = from28
	}
	if isPlaceholderMessageID(id) {
		for _, cand := range []string{from28, field1, rev1, field2, rev2} {
			cand = strings.TrimSpace(cand)
			if cand != "" && !isPlaceholderMessageID(cand) {
				return cand
			}
		}
	}
	return strings.TrimSpace(id)
}

// MessageConversationID is the conversation id to store for msg.
func MessageConversationID(msg *gmproto.Message) string {
	id, _ := resolveMessageConversationID(msg)
	return id
}

// ConversationID is the id to store for conv.
func ConversationID(conv *gmproto.Conversation) string {
	id, _ := resolveConversationID(conv)
	return id
}

// ConversationRecencyMS is the conversation's last-message time in
// milliseconds, preferring the newer of field 5 and the field 33 preview.
func ConversationRecencyMS(conv *gmproto.Conversation) int64 {
	if conv == nil {
		return 0
	}
	primary := conv.GetLastMessageTimestamp() / 1000
	preview := previewTimestampMS(conv)
	if preview > primary {
		return preview
	}
	return primary
}

func resolveMessageID(msg *gmproto.Message) (string, string) {
	if msg == nil {
		return "", ""
	}
	if primary := strings.TrimSpace(msg.GetMessageID()); primary != "" {
		return primary, "primary"
	}
	field1, field2 := anotherIDFields(msg.GetAnotherMessageID())
	from24 := preferID(field2, field1)
	rev1, rev2 := revisionIDFields(msg)
	from28 := preferID(rev2, rev1)
	id := from24
	source := "another_message_id"
	if id == "" {
		source = ""
	}
	if from28 != "" && from28 != id {
		id = from28
		source = "message_field_28"
	}
	if id == "" {
		return "", ""
	}
	if isPlaceholderMessageID(id) {
		for _, cand := range []struct{ id, src string }{
			{from28, "message_field_28"},
			{field1, "another_message_id"},
			{rev1, "message_field_28"},
			{field2, "another_message_id"},
			{rev2, "message_field_28"},
		} {
			cand.id = strings.TrimSpace(cand.id)
			if cand.id != "" && !isPlaceholderMessageID(cand.id) {
				return cand.id, cand.src
			}
		}
	}
	return id, source
}

func resolveMessageConversationID(msg *gmproto.Message) (string, string) {
	if msg == nil {
		return "", ""
	}
	if id := strings.TrimSpace(msg.GetConversationID()); id != "" {
		return id, "primary"
	}
	return groupID(msg.GetSomeKindOfGroupID())
}

func resolveConversationID(conv *gmproto.Conversation) (string, string) {
	if conv == nil {
		return "", ""
	}
	if id := strings.TrimSpace(conv.GetConversationID()); id != "" {
		return id, "primary"
	}
	return groupID(conv.GetSomeKindOfGroupID())
}

func groupID(g *gmproto.SomeKindOfGroupID) (string, string) {
	if g == nil {
		return "", ""
	}
	if id := strings.TrimSpace(g.GetConversationID()); id != "" {
		return id, "group_conversation_id"
	}
	if nested := g.GetNestedID(); nested != nil {
		if id := strings.TrimSpace(nested.GetId()); id != "" && !looksLikePhone(id) {
			return id, "group_nested_id"
		}
	}
	return "", ""
}

func preferID(preferred, fallback string) string {
	if id := strings.TrimSpace(preferred); id != "" {
		return id
	}
	return strings.TrimSpace(fallback)
}

func anotherIDFields(other *gmproto.AnotherMessageID) (field1, field2 string) {
	if other == nil {
		return "", ""
	}
	return other.GetMessageID(), other.GetAnotherID()
}

func revisionIDFields(msg *gmproto.Message) (field1, field2 string) {
	payload, ok := unknownBytes(msg.ProtoReflect(), messageRevisionField)
	if !ok {
		return "", ""
	}
	nested, ok := idBytesField(payload, revisionIDField)
	if !ok {
		return "", ""
	}
	return idStringField(nested, 1), idStringField(nested, 2)
}

func previewTimestampMS(conv *gmproto.Conversation) int64 {
	payload, ok := unknownBytes(conv.ProtoReflect(), conversationPreviewField)
	if !ok {
		return 0
	}
	raw, ok := idVarintField(payload, previewTimestampField)
	if !ok || raw == 0 {
		return 0
	}
	if raw >= previewTimestampMicroseconds {
		raw /= 1000
	}
	if raw > uint64(^uint64(0)>>1) {
		return 0
	}
	return int64(raw)
}

func isPlaceholderMessageID(id string) bool {
	return db.IsOutgoingPlaceholderID(id) || db.IsOpaqueClientPlaceholderID(id)
}

func looksLikePhone(id string) bool {
	id = strings.TrimSpace(id)
	id = strings.TrimPrefix(id, "+")
	if len(id) < 8 || len(id) > 15 {
		return false
	}
	for _, r := range id {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func unknownBytes(m protoreflect.Message, want protowire.Number) ([]byte, bool) {
	if !m.IsValid() {
		return nil, false
	}
	b := m.GetUnknown()
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return nil, false
		}
		b = b[n:]
		if typ == protowire.BytesType && num == want {
			v, k := protowire.ConsumeBytes(b)
			if k < 0 {
				return nil, false
			}
			return v, true
		}
		k := protowire.ConsumeFieldValue(num, typ, b)
		if k < 0 {
			return nil, false
		}
		b = b[k:]
	}
	return nil, false
}

func idBytesField(b []byte, want protowire.Number) ([]byte, bool) {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return nil, false
		}
		b = b[n:]
		if typ == protowire.BytesType && num == want {
			v, k := protowire.ConsumeBytes(b)
			if k < 0 {
				return nil, false
			}
			return v, true
		}
		k := protowire.ConsumeFieldValue(num, typ, b)
		if k < 0 {
			return nil, false
		}
		b = b[k:]
	}
	return nil, false
}

func idStringField(b []byte, want protowire.Number) string {
	v, ok := idBytesField(b, want)
	if !ok {
		return ""
	}
	return string(v)
}

func idVarintField(b []byte, want protowire.Number) (uint64, bool) {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return 0, false
		}
		b = b[n:]
		if typ == protowire.VarintType && num == want {
			v, k := protowire.ConsumeVarint(b)
			if k < 0 {
				return 0, false
			}
			return v, true
		}
		k := protowire.ConsumeFieldValue(num, typ, b)
		if k < 0 {
			return 0, false
		}
		b = b[k:]
	}
	return 0, false
}

func unknownFieldNumbers(m protoreflect.Message) []int {
	if !m.IsValid() {
		return nil
	}
	seen := map[protowire.Number]struct{}{}
	var nums []int
	b := m.GetUnknown()
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			break
		}
		b = b[n:]
		if _, ok := seen[num]; !ok {
			seen[num] = struct{}{}
			nums = append(nums, int(num))
		}
		k := protowire.ConsumeFieldValue(num, typ, b)
		if k < 0 {
			break
		}
		b = b[k:]
	}
	sort.Ints(nums)
	return nums
}

func joinInts(nums []int) string {
	if len(nums) == 0 {
		return ""
	}
	parts := make([]string, len(nums))
	for i, n := range nums {
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, ",")
}

// GoogleIDDebugEnabled reports OPENMESSAGES_GM_ID_DEBUG. It is off unless
// set to 1, true, yes, or on. Logs from that path name which id field was
// present. They do not include message text, phone numbers, or id values.
func GoogleIDDebugEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("OPENMESSAGES_GM_ID_DEBUG"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

type messagePresence struct {
	messageIDField1     bool
	anotherField1       bool
	anotherField2       bool
	field28             bool
	field28ID           bool
	conversationIDField bool
	groupConversationID bool
	groupNestedID       bool
	groupField3         bool
	hasStatus           bool
	status              string
	hasTimestamp        bool
	bodyLen             int
	hasMedia            bool
	unknownFields       string
}

func messagePresenceOf(msg *gmproto.Message) messagePresence {
	var p messagePresence
	if msg == nil {
		return p
	}
	p.messageIDField1 = strings.TrimSpace(msg.GetMessageID()) != ""
	if other := msg.GetAnotherMessageID(); other != nil {
		p.anotherField1 = strings.TrimSpace(other.GetMessageID()) != ""
		p.anotherField2 = strings.TrimSpace(other.GetAnotherID()) != ""
	}
	if payload, ok := unknownBytes(msg.ProtoReflect(), messageRevisionField); ok {
		p.field28 = true
		if nested, ok := idBytesField(payload, revisionIDField); ok {
			p.field28ID = strings.TrimSpace(idStringField(nested, 1)) != "" || strings.TrimSpace(idStringField(nested, 2)) != ""
		}
	}
	p.conversationIDField = strings.TrimSpace(msg.GetConversationID()) != ""
	p.groupConversationID, p.groupNestedID, p.groupField3 = groupPresence(msg.GetSomeKindOfGroupID())
	if st := msg.GetMessageStatus(); st != nil {
		p.hasStatus = true
		p.status = st.GetStatus().String()
	}
	p.hasTimestamp = msg.GetTimestamp() != 0
	p.bodyLen = len(ExtractMessageBody(msg))
	if media := ExtractMediaInfo(msg); media != nil && strings.TrimSpace(media.MediaID) != "" {
		p.hasMedia = true
	}
	p.unknownFields = joinInts(unknownFieldNumbers(msg.ProtoReflect()))
	return p
}

func groupPresence(g *gmproto.SomeKindOfGroupID) (conversationID, nestedID, field3 bool) {
	if g == nil {
		return false, false, false
	}
	conversationID = strings.TrimSpace(g.GetConversationID()) != ""
	if nested := g.GetNestedID(); nested != nil {
		nestedID = strings.TrimSpace(nested.GetId()) != ""
	}
	_, field3 = unknownBytes(g.ProtoReflect(), groupPhoneField)
	return conversationID, nestedID, field3
}

func (p messagePresence) fields(evt *zerolog.Event) *zerolog.Event {
	return evt.
		Bool("message_id_field", p.messageIDField1).
		Bool("another_message_id_field1", p.anotherField1).
		Bool("another_message_id_field2", p.anotherField2).
		Bool("message_field_28", p.field28).
		Bool("message_field_28_id", p.field28ID).
		Bool("conversation_id_field", p.conversationIDField).
		Bool("group_conversation_id", p.groupConversationID).
		Bool("group_nested_id", p.groupNestedID).
		Bool("group_field3", p.groupField3).
		Bool("has_status", p.hasStatus).
		Str("status", p.status).
		Bool("has_timestamp", p.hasTimestamp).
		Int("body_len", p.bodyLen).
		Bool("has_media", p.hasMedia).
		Str("unknown_fields", p.unknownFields)
}

// LogSkippedMessage records why a Google message was not stored. The line
// names which id fields were present. It does not include the body, a phone
// number, or the id values.
func LogSkippedMessage(logger zerolog.Logger, msg *gmproto.Message) {
	p := messagePresenceOf(msg)
	p.fields(logger.Warn()).Msg("Skipped Google message with empty message_id or conversation_id")
}

// LogSkippedConversation records why a Google conversation was not stored.
func LogSkippedConversation(logger zerolog.Logger, conv *gmproto.Conversation) {
	evt := logger.Warn()
	if conv == nil {
		evt.Msg("Skipped Google conversation with empty conversation_id")
		return
	}
	groupConv, groupNested, groupField3 := groupPresence(conv.GetSomeKindOfGroupID())
	_, hasPreview := unknownBytes(conv.ProtoReflect(), conversationPreviewField)
	evt.
		Bool("conversation_id_field", strings.TrimSpace(conv.GetConversationID()) != "").
		Bool("group_conversation_id", groupConv).
		Bool("group_nested_id", groupNested).
		Bool("group_field3", groupField3).
		Bool("has_preview_field_33", hasPreview).
		Bool("has_field5_timestamp", conv.GetLastMessageTimestamp() != 0).
		Str("unknown_fields", joinInts(unknownFieldNumbers(conv.ProtoReflect()))).
		Msg("Skipped Google conversation with empty conversation_id")
}

// LogGoogleIDDebug logs which fallback supplied an id, when
// OPENMESSAGES_GM_ID_DEBUG is on. Primary-only messages are not logged.
func LogGoogleIDDebug(logger zerolog.Logger, msg *gmproto.Message) {
	if !GoogleIDDebugEnabled() || msg == nil {
		return
	}
	messageID, messageSource := resolveMessageID(msg)
	conversationID, conversationSource := resolveMessageConversationID(msg)
	if messageSource == "primary" && conversationSource == "primary" {
		return
	}
	p := messagePresenceOf(msg)
	p.fields(logger.Info()).
		Str("message_id_source", messageSource).
		Str("conversation_id_source", conversationSource).
		Bool("resolved_message_id", messageID != "").
		Bool("resolved_conversation_id", conversationID != "").
		Msg("Google message id fields")
}
