package db

import (
	"testing"
	"time"
)

func TestFailedOutgoingDeletable(t *testing.T) {
	now := time.Now().UnixMilli()
	stale := now - OutgoingPlaceholderMatchWindowMS - 1
	fresh := now - 1000
	uuid := "11111111-1111-4111-8111-111111111111"
	cases := []struct {
		name string
		m    *Message
		want bool
	}{
		{"nil", nil, false},
		{"failed generic", &Message{MessageID: "g1", IsFromMe: true, Status: "OUTGOING_FAILED_GENERIC"}, true},
		{"failed exact", &Message{MessageID: "g2", IsFromMe: true, Status: "OUTGOING_FAILED"}, true},
		{"failed lower", &Message{MessageID: "g3", IsFromMe: true, Status: "failed"}, true},
		{"not from me", &Message{MessageID: "g4", IsFromMe: false, Status: "OUTGOING_FAILED"}, false},
		{"sent", &Message{MessageID: "g5", IsFromMe: true, Status: "OUTGOING_DELIVERED"}, false},
		{"received", &Message{MessageID: "g6", IsFromMe: false, Status: "INCOMING_COMPLETE"}, false},
		{"canceled", &Message{MessageID: "g7", IsFromMe: true, Status: "OUTGOING_CANCELED"}, false},
		{"stale tm", &Message{MessageID: "tm-1", IsFromMe: true, Status: "OUTGOING_SENDING", TimestampMS: stale}, true},
		{"fresh tm", &Message{MessageID: "tm-2", IsFromMe: true, Status: "OUTGOING_SENDING", TimestampMS: fresh}, false},
		{"stale tmp", &Message{MessageID: "tmp_9", IsFromMe: true, Status: "OUTGOING_YET_TO_SEND", TimestampMS: stale}, true},
		{"stale uuid no sender", &Message{MessageID: uuid, IsFromMe: true, Status: "OUTGOING_SENDING", TimestampMS: stale}, true},
		{"stale uuid with sender", &Message{MessageID: uuid, IsFromMe: true, Status: "OUTGOING_SENDING", TimestampMS: stale, SenderName: "Me"}, false},
		{"zero timestamp placeholder", &Message{MessageID: "tm-0", IsFromMe: true, Status: "OUTGOING_SENDING"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := FailedOutgoingDeletable(tc.m, now); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestPurgeFailedOutgoingCleansRelatedRowsAndRecency(t *testing.T) {
	store := newTestStore(t)
	const conv = "c1"
	if err := store.UpsertConversation(&Conversation{ConversationID: conv, Name: "Ann", LastMessageTS: 5000}); err != nil {
		t.Fatal(err)
	}
	kept := &Message{MessageID: "kept", ConversationID: conv, Body: "still here", TimestampMS: 1000, Status: "OUTGOING_DELIVERED", IsFromMe: true}
	gone := &Message{MessageID: "tm-gone", ConversationID: conv, Body: "never sent", TimestampMS: 5000, Status: "OUTGOING_FAILED", IsFromMe: true, Reactions: `[{"emoji":"👍"}]`}
	if err := store.UpsertMessage(kept); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertMessage(gone); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ClaimOutgoingSendKey("tm-gone", conv); err != nil {
		t.Fatal(err)
	}
	if err := store.CompleteOutgoingSendKey("tm-gone", "tm-gone", OutgoingSendStatusFailed); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ClaimOutgoingSendKey("other-key", conv); err != nil {
		t.Fatal(err)
	}
	if err := store.CompleteOutgoingSendKey("other-key", "tm-gone", OutgoingSendStatusFailed); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkMessageEdited(gone.MessageID, conv); err != nil {
		t.Fatal(err)
	}
	if err := store.SetMessageStatusText(gone.MessageID, conv, "Not sent"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetMessageEncryption(gone.MessageID, conv, gone.TimestampMS, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`CREATE TABLE message_pins (message_id TEXT PRIMARY KEY, conversation_id TEXT NOT NULL DEFAULT '')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`INSERT INTO message_pins (message_id, conversation_id) VALUES (?, ?)`, gone.MessageID, conv); err != nil {
		t.Fatal(err)
	}

	if err := store.PurgeFailedOutgoing(gone); err != nil {
		t.Fatal(err)
	}
	if m, err := store.GetMessageByID(gone.MessageID); err != nil || m != nil {
		t.Fatalf("message still present: %+v %v", m, err)
	}
	if m, err := store.GetMessageByID(kept.MessageID); err != nil || m == nil {
		t.Fatalf("kept message: %+v %v", m, err)
	}
	if key, err := store.GetOutgoingSendKey("tm-gone"); err != nil || key != nil {
		t.Fatalf("idempotency key: %+v %v", key, err)
	}
	if key, err := store.GetOutgoingSendKey("other-key"); err != nil || key != nil {
		t.Fatalf("linked key: %+v %v", key, err)
	}
	filled := []*Message{{MessageID: gone.MessageID, IsFromMe: true}}
	store.FillEdited(filled)
	store.FillStatusText(filled)
	if filled[0].Edited || filled[0].StatusText != "" {
		t.Fatalf("edit/status leftover: %+v", filled[0])
	}
	if _, _, encrypted, err := store.ConversationEncryption(conv, 10); err != nil {
		t.Fatal(err)
	} else if len(encrypted) != 0 {
		t.Fatalf("encryption rows: %v", encrypted)
	}
	var pins int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM message_pins`).Scan(&pins); err != nil {
		t.Fatal(err)
	}
	if pins != 0 {
		t.Fatalf("pins left: %d", pins)
	}
	c, err := store.GetConversation(conv)
	if err != nil {
		t.Fatal(err)
	}
	if c.LastMessageTS != 1000 {
		t.Fatalf("last_message_ts = %d, want 1000", c.LastMessageTS)
	}
	previews, err := store.LatestConversationPreviews([]string{conv})
	if err != nil {
		t.Fatal(err)
	}
	if previews[conv] != "You: still here" {
		t.Fatalf("preview = %q", previews[conv])
	}
	if store.ftsEnabled {
		got, err := store.SearchMessages("never sent", "", 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 0 {
			t.Fatalf("search still finds the deleted body: %d", len(got))
		}
	}

	// A newer metadata stamp is not pulled backward by an older delete.
	if err := store.UpsertConversation(&Conversation{ConversationID: conv, Name: "Ann", LastMessageTS: 9000}); err != nil {
		t.Fatal(err)
	}
	older := &Message{MessageID: "tm-old", ConversationID: conv, Body: "old fail", TimestampMS: 2000, Status: "OUTGOING_FAILED", IsFromMe: true}
	if err := store.UpsertMessage(older); err != nil {
		t.Fatal(err)
	}
	if err := store.PurgeFailedOutgoing(older); err != nil {
		t.Fatal(err)
	}
	c, err = store.GetConversation(conv)
	if err != nil {
		t.Fatal(err)
	}
	if c.LastMessageTS != 9000 {
		t.Fatalf("metadata recency changed: %d", c.LastMessageTS)
	}
}
