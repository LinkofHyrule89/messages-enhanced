package db

import "testing"

func TestUpsertGoogleMessageReusesLegacyID(t *testing.T) {
	store := newTestStore(t)
	existing := &Message{
		MessageID:      "202085",
		ConversationID: "c1",
		Body:           "hello",
		MediaID:        "media-1",
		TimestampMS:    1_700_000_000_000,
		Status:         "INCOMING_COMPLETE",
		SourcePlatform: "sms",
	}
	if err := store.UpsertMessage(existing); err != nil {
		t.Fatal(err)
	}

	incoming := &Message{
		MessageID:      "MxDisplayExample",
		ConversationID: "c1",
		Body:           "hello",
		MediaID:        "media-1",
		TimestampMS:    1_700_000_000_000,
		Status:         "INCOMING_COMPLETE",
		SourcePlatform: "sms",
	}
	ids := GoogleStoredIDs{
		Canonical: "MxDisplayExample",
		Display:   "MxDisplayExample",
		Cursor:    "202085",
	}
	if err := store.UpsertGoogleMessage(incoming, ids); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertGoogleMessage(incoming, ids); err != nil {
		t.Fatal(err)
	}

	msgs, err := store.GetMessagesByConversation("c1", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || msgs[0].MessageID != "202085" {
		t.Fatalf("messages = %+v", msgs)
	}
	viaDisplay, err := store.GetMessageByID("MxDisplayExample")
	if err != nil || viaDisplay == nil || viaDisplay.MessageID != "202085" {
		t.Fatalf("display lookup = %+v err=%v", viaDisplay, err)
	}
	cursor, err := store.GoogleCursorID("202085")
	if err != nil {
		t.Fatal(err)
	}
	if cursor != "" {
		t.Fatalf("cursor = %q, want empty when the stored id is the cursor", cursor)
	}
}

func TestUpsertGoogleMessageMergesOnContentAndRecordsCursor(t *testing.T) {
	store := newTestStore(t)
	if err := store.UpsertMessage(&Message{
		MessageID: "202085", ConversationID: "c1", Body: "hello", MediaID: "media-1",
		TimestampMS: 1_700_000_000_000, Status: "INCOMING_COMPLETE", SourcePlatform: "sms",
		Reactions: `[{"emoji":"👍"}]`,
	}); err != nil {
		t.Fatal(err)
	}
	incoming := &Message{
		MessageID: "MxDisplayExample", ConversationID: "c1", Body: "hello", MediaID: "media-1",
		TimestampMS: 1_700_000_000_000, IsFromMe: false, Status: "INCOMING_COMPLETE", SourcePlatform: "sms",
	}
	ids := GoogleStoredIDs{Canonical: "MxDisplayExample", Display: "MxDisplayExample", Cursor: "vb-cursor"}
	if err := store.UpsertGoogleMessage(incoming, ids); err != nil {
		t.Fatal(err)
	}
	msgs, err := store.GetMessagesByConversation("c1", 10)
	if err != nil || len(msgs) != 1 || msgs[0].MessageID != "202085" {
		t.Fatalf("messages = %+v err=%v", msgs, err)
	}
	if msgs[0].Reactions != `[{"emoji":"👍"}]` {
		t.Fatalf("reactions = %q", msgs[0].Reactions)
	}
	cursor, err := store.GoogleCursorID("MxDisplayExample")
	if err != nil || cursor != "vb-cursor" {
		t.Fatalf("cursor = %q err=%v", cursor, err)
	}
	if incoming.MessageID != "202085" {
		t.Fatalf("caller id = %q, want the kept row", incoming.MessageID)
	}
}

func TestUpsertGoogleMessageDoesNotMergeDistinctRows(t *testing.T) {
	store := newTestStore(t)
	first := &Message{
		MessageID: "MxOne", ConversationID: "c1", Body: "same", TimestampMS: 50,
		Status: "INCOMING_COMPLETE", SourcePlatform: "sms",
	}
	second := &Message{
		MessageID: "MxTwo", ConversationID: "c1", Body: "same", TimestampMS: 50,
		Status: "INCOMING_COMPLETE", SourcePlatform: "sms",
	}
	if err := store.UpsertGoogleMessage(first, GoogleStoredIDs{Canonical: "MxOne", Display: "MxOne"}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertGoogleMessage(second, GoogleStoredIDs{Canonical: "MxTwo", Display: "MxTwo"}); err != nil {
		t.Fatal(err)
	}
	left := &Message{
		MessageID: "111", ConversationID: "c1", Body: "same", TimestampMS: 60,
		Status: "INCOMING_COMPLETE", SourcePlatform: "sms",
	}
	right := &Message{
		MessageID: "222", ConversationID: "c1", Body: "same", TimestampMS: 60,
		Status: "INCOMING_COMPLETE", SourcePlatform: "sms",
	}
	if err := store.UpsertGoogleMessage(left, GoogleStoredIDs{Canonical: "111", Legacy: "111"}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertGoogleMessage(right, GoogleStoredIDs{Canonical: "222", Legacy: "222"}); err != nil {
		t.Fatal(err)
	}
	msgs, err := store.GetMessagesByConversation("c1", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 4 {
		t.Fatalf("messages = %d, want both Mx rows and both legacy rows", len(msgs))
	}
}

func TestCleanupDuplicateGoogleMessagesIsIdempotent(t *testing.T) {
	store := newTestStore(t)
	rows := []*Message{
		{MessageID: "202085", ConversationID: "c1", Body: "hello", MediaID: "media-1", TimestampMS: 100, IsFromMe: true, Status: "OUTGOING_COMPLETE", SourcePlatform: "sms"},
		{MessageID: "MxTwin", ConversationID: "c1", Body: "hello", MediaID: "media-1", TimestampMS: 100, IsFromMe: true, Status: "OUTGOING_COMPLETE", SourcePlatform: "sms", Reactions: `[{"emoji":"❤️"}]`},
		{MessageID: "reply-1", ConversationID: "c1", Body: "reply", TimestampMS: 110, Status: "INCOMING_COMPLETE", SourcePlatform: "sms", ReplyToID: "MxTwin"},
		{MessageID: "MxOnly", ConversationID: "c2", Body: "newer", TimestampMS: 200, Status: "INCOMING_COMPLETE", SourcePlatform: "sms"},
	}
	for _, row := range rows {
		if err := store.UpsertMessage(row); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.MarkMessageEdited("MxTwin", "c1"); err != nil {
		t.Fatal(err)
	}

	removed, err := store.CleanupDuplicateGoogleMessages()
	if err != nil {
		t.Fatal(err)
	}
	if removed != 1 {
		t.Fatalf("removed = %d, want 1", removed)
	}
	kept, err := store.GetMessageByID("202085")
	if err != nil || kept == nil || kept.Reactions != `[{"emoji":"❤️"}]` {
		t.Fatalf("kept = %+v err=%v", kept, err)
	}
	if twin, err := store.getMessageByExactID("MxTwin"); err != nil || twin != nil {
		t.Fatalf("Mx row = %+v err=%v", twin, err)
	}
	viaAlias, err := store.GetMessageByID("MxTwin")
	if err != nil || viaAlias == nil || viaAlias.MessageID != "202085" {
		t.Fatalf("alias lookup = %+v err=%v", viaAlias, err)
	}
	reply, err := store.GetMessageByID("reply-1")
	if err != nil || reply == nil || reply.ReplyToID != "202085" {
		t.Fatalf("reply = %+v err=%v", reply, err)
	}
	only, err := store.GetMessageByID("MxOnly")
	if err != nil || only == nil {
		t.Fatalf("Mx-only row = %+v err=%v", only, err)
	}
	var fts int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM messages_fts WHERE message_id = ?`, "MxTwin").Scan(&fts); err != nil {
		t.Fatal(err)
	}
	if fts != 0 {
		t.Fatalf("fts rows for removed id = %d", fts)
	}
	var edited string
	if err := store.db.QueryRow(`SELECT message_id FROM message_edits WHERE conversation_id = ?`, "c1").Scan(&edited); err != nil {
		t.Fatal(err)
	}
	if edited != "202085" {
		t.Fatalf("edit row = %q", edited)
	}

	again, err := store.CleanupDuplicateGoogleMessages()
	if err != nil || again != 0 {
		t.Fatalf("second cleanup removed %d err=%v", again, err)
	}
}
