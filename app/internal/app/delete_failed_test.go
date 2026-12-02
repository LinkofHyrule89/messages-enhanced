package app

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/maxghenis/openmessage/internal/db"
)

func seedFailedConv(t *testing.T, a *App) {
	t.Helper()
	if err := a.Store.UpsertConversation(&db.Conversation{ConversationID: "c1", Name: "Ann", LastMessageTS: 5000}); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.UpsertMessage(&db.Message{
		MessageID: "kept", ConversationID: "c1", Body: "hello", TimestampMS: 1000,
		Status: "OUTGOING_DELIVERED", IsFromMe: true,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestDeleteFailedOutgoingRemovesLocalRowWhenGoogleAgrees(t *testing.T) {
	mock := &mockGMClient{}
	a := newTestApp(t, mock)
	seedFailedConv(t, a)
	var messages, convs int
	a.OnMessagesChange = func(id string) {
		if id != "c1" {
			t.Errorf("messages event conv = %q", id)
		}
		messages++
	}
	a.OnConversationsChange = func() { convs++ }
	failed := &db.Message{
		MessageID: "g-fail", ConversationID: "c1", Body: "nope", TimestampMS: 5000,
		Status: "OUTGOING_FAILED_GENERIC", IsFromMe: true, SourcePlatform: "sms",
		Reactions: `[{"emoji":"👍"}]`,
	}
	if err := a.Store.UpsertMessage(failed); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.Store.ClaimOutgoingSendKey("send-key", "c1"); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.CompleteOutgoingSendKey("send-key", "g-fail", db.OutgoingSendStatusFailed); err != nil {
		t.Fatal(err)
	}

	res, err := a.DeleteFailedOutgoing("g-fail")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Deleted || res.Scope != "local" || res.Google != "deleted" || res.ConversationID != "c1" || res.AlreadyGone {
		t.Fatalf("result = %+v", res)
	}
	if len(mock.deleteCalls) != 1 || mock.deleteCalls[0] != "g-fail" {
		t.Fatalf("Google calls = %v", mock.deleteCalls)
	}
	if m, _ := a.Store.GetMessageByID("g-fail"); m != nil {
		t.Fatal("failed row still stored")
	}
	if m, _ := a.Store.GetMessageByID("kept"); m == nil {
		t.Fatal("older message was deleted")
	}
	if key, _ := a.Store.GetOutgoingSendKey("send-key"); key != nil {
		t.Fatalf("send key left: %+v", key)
	}
	c, err := a.Store.GetConversation("c1")
	if err != nil {
		t.Fatal(err)
	}
	if c.LastMessageTS != 1000 {
		t.Fatalf("last_message_ts = %d", c.LastMessageTS)
	}
	previews, err := a.Store.LatestConversationPreviews([]string{"c1"})
	if err != nil {
		t.Fatal(err)
	}
	if previews["c1"] != "You: hello" {
		t.Fatalf("preview = %q", previews["c1"])
	}
	if messages != 1 || convs != 1 {
		t.Fatalf("events messages=%d conversations=%d", messages, convs)
	}

	again, err := a.DeleteFailedOutgoing("g-fail")
	if err != nil || !again.AlreadyGone || !again.Deleted {
		t.Fatalf("second delete = %+v %v", again, err)
	}
	if len(mock.deleteCalls) != 1 {
		t.Fatalf("Google called again: %v", mock.deleteCalls)
	}
}

func TestDeleteFailedOutgoingRefusesSentAndReceived(t *testing.T) {
	mock := &mockGMClient{}
	a := newTestApp(t, mock)
	seedFailedConv(t, a)
	putMsg(t, a.Store, "sent", "c1", "sms", true)
	if err := a.Store.UpsertMessage(&db.Message{
		MessageID: "sent", ConversationID: "c1", Body: "sent ok", TimestampMS: 2000,
		Status: "OUTGOING_COMPLETE", IsFromMe: true, SourcePlatform: "sms",
	}); err != nil {
		t.Fatal(err)
	}
	putMsg(t, a.Store, "in", "c1", "sms", false)
	fresh := time.Now().UnixMilli()
	if err := a.Store.UpsertMessage(&db.Message{
		MessageID: "tm-fresh", ConversationID: "c1", Body: "still sending", TimestampMS: fresh,
		Status: "OUTGOING_SENDING", IsFromMe: true,
	}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"sent", "in", "tm-fresh", "kept"} {
		if _, err := a.DeleteFailedOutgoing(id); carStatus(t, err) != http.StatusConflict {
			t.Fatalf("%s err = %v", id, err)
		}
		if m, _ := a.Store.GetMessageByID(id); m == nil {
			t.Fatalf("%s was deleted", id)
		}
	}
	if len(mock.deleteCalls) != 0 {
		t.Fatalf("Google called for refused deletes: %v", mock.deleteCalls)
	}
	if _, err := a.DeleteFailedOutgoing("  "); carStatus(t, err) != http.StatusBadRequest {
		t.Fatalf("blank err = %v", err)
	}
}

func TestDeleteFailedOutgoingKeepsLocalRowWhenGoogleErrors(t *testing.T) {
	mock := &mockGMClient{deleteErr: errors.New("phone unreachable")}
	a := newTestApp(t, mock)
	seedFailedConv(t, a)
	if err := a.Store.UpsertMessage(&db.Message{
		MessageID: "g-err", ConversationID: "c1", Body: "stuck", TimestampMS: 4000,
		Status: "OUTGOING_FAILED", IsFromMe: true, SourcePlatform: "sms",
	}); err != nil {
		t.Fatal(err)
	}
	res, err := a.DeleteFailedOutgoing("g-err")
	if err != nil {
		t.Fatal(err)
	}
	if res.Google != "error" || !res.Deleted {
		t.Fatalf("result = %+v", res)
	}
	if m, _ := a.Store.GetMessageByID("g-err"); m != nil {
		t.Fatal("local row kept after Google error")
	}
	if len(mock.deleteCalls) != 1 {
		t.Fatalf("Google calls = %v", mock.deleteCalls)
	}

	mock.deleteErr = nil
	mock.deleteFailure = true
	if err := a.Store.UpsertMessage(&db.Message{
		MessageID: "g-no", ConversationID: "c1", Body: "refused", TimestampMS: 4500,
		Status: "OUTGOING_FAILED_TOO_LARGE", IsFromMe: true,
	}); err != nil {
		t.Fatal(err)
	}
	res, err = a.DeleteFailedOutgoing("g-no")
	if err != nil || res.Google != "error" {
		t.Fatalf("refused google = %+v %v", res, err)
	}
	if m, _ := a.Store.GetMessageByID("g-no"); m != nil {
		t.Fatal("local row kept after Google refusal")
	}

	d := newDisconnectedApp(t)
	seedFailedConv(t, d)
	if err := d.Store.UpsertMessage(&db.Message{
		MessageID: "g-off", ConversationID: "c1", Body: "offline", TimestampMS: 3000,
		Status: "OUTGOING_FAILED", IsFromMe: true,
	}); err != nil {
		t.Fatal(err)
	}
	res, err = d.DeleteFailedOutgoing("g-off")
	if err != nil || res.Google != "skipped" || !res.Deleted {
		t.Fatalf("disconnected = %+v %v", res, err)
	}
	if m, _ := d.Store.GetMessageByID("g-off"); m != nil {
		t.Fatal("local row kept while Google was disconnected")
	}
}

func TestDeleteFailedOutgoingPlaceholderSkipsGoogle(t *testing.T) {
	mock := &mockGMClient{}
	a := newTestApp(t, mock)
	seedFailedConv(t, a)
	stale := time.Now().UnixMilli() - db.OutgoingPlaceholderMatchWindowMS - 5000
	uuid := "11111111-1111-4111-8111-111111111111"
	for _, m := range []*db.Message{
		{MessageID: "tm-old", ConversationID: "c1", Body: "old", TimestampMS: stale, Status: "OUTGOING_SENDING", IsFromMe: true},
		{MessageID: "tmp_4", ConversationID: "c1", Body: "tmp fail", TimestampMS: stale, Status: "OUTGOING_FAILED", IsFromMe: true},
		{MessageID: uuid, ConversationID: "c1", Body: "uuid", TimestampMS: stale, Status: "OUTGOING_SENDING", IsFromMe: true},
		{MessageID: "wa-fail", ConversationID: "c1", Body: "wa", TimestampMS: stale, Status: "OUTGOING_FAILED", IsFromMe: true, SourcePlatform: "whatsapp"},
	} {
		if err := a.Store.UpsertMessage(m); err != nil {
			t.Fatal(err)
		}
		res, err := a.DeleteFailedOutgoing(m.MessageID)
		if err != nil || res.Google != "skipped" || !res.Deleted {
			t.Fatalf("%s: %+v %v", m.MessageID, res, err)
		}
	}
	if len(mock.deleteCalls) != 0 {
		t.Fatalf("Google called for placeholders: %v", mock.deleteCalls)
	}
}
