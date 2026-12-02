package db

import (
	"errors"
	"testing"
)

func TestUpsertRejectsEmptyIdentity(t *testing.T) {
	store := newTestStore(t)
	err := store.UpsertMessage(&Message{MessageID: "", ConversationID: "conv-1", Body: "x"})
	if !errors.Is(err, ErrEmptyIdentity) {
		t.Fatalf("empty message id: %v", err)
	}
	err = store.UpsertMessage(&Message{MessageID: "msg-1", ConversationID: "  ", Body: "x"})
	if !errors.Is(err, ErrEmptyIdentity) {
		t.Fatalf("blank conversation id: %v", err)
	}
	err = store.UpsertConversation(&Conversation{ConversationID: ""})
	if !errors.Is(err, ErrEmptyIdentity) {
		t.Fatalf("empty conversation: %v", err)
	}
	if _, err := store.GetMessageByID(""); err != nil {
		t.Fatalf("lookup: %v", err)
	}
	if got, _ := store.GetMessageByID(""); got != nil {
		t.Fatal("empty id must not be stored")
	}
}

func TestDeleteBlankIdentityRows(t *testing.T) {
	store := newTestStore(t)
	if err := store.UpsertMessage(&Message{
		MessageID: "real-msg", ConversationID: "real-conv", Body: "kept", TimestampMS: 10,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertConversation(&Conversation{
		ConversationID: "real-conv", Name: "Kept", LastMessageTS: 10,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`INSERT INTO messages (message_id, conversation_id, body, status, media_id) VALUES ('', '', 'hi', 'INCOMING_COMPLETE', 'media-1')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`INSERT INTO messages_fts (message_id, body) VALUES ('', 'hi')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`INSERT INTO conversations (conversation_id, name, last_message_ts) VALUES ('', 'Renamed', 20)`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`INSERT INTO drafts (draft_id, conversation_id, body) VALUES ('draft-blank', '', 'draft')`); err != nil {
		t.Fatal(err)
	}

	messages, conversations, err := store.DeleteBlankIdentityRows()
	if err != nil {
		t.Fatal(err)
	}
	if messages != 1 || conversations != 1 {
		t.Fatalf("removed messages=%d conversations=%d", messages, conversations)
	}
	got, err := store.GetMessageByID("real-msg")
	if err != nil || got == nil || got.Body != "kept" {
		t.Fatalf("real message = %+v err=%v", got, err)
	}
	conv, err := store.GetConversation("real-conv")
	if err != nil || conv == nil || conv.Name != "Kept" {
		t.Fatalf("real conversation = %+v err=%v", conv, err)
	}
	var blank int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM messages WHERE TRIM(message_id) = ''`).Scan(&blank); err != nil {
		t.Fatal(err)
	}
	if blank != 0 {
		t.Fatalf("blank messages left: %d", blank)
	}
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM conversations WHERE TRIM(conversation_id) = ''`).Scan(&blank); err != nil {
		t.Fatal(err)
	}
	if blank != 0 {
		t.Fatalf("blank conversations left: %d", blank)
	}
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM drafts WHERE TRIM(conversation_id) = ''`).Scan(&blank); err != nil {
		t.Fatal(err)
	}
	if blank != 0 {
		t.Fatalf("blank drafts left: %d", blank)
	}
}
