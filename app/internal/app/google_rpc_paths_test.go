package app

import (
	"testing"

	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"

	"github.com/maxghenis/openmessage/internal/db"
)

// googleRPCCase is one stored id and the id a Google RPC should send.
type googleRPCCase struct {
	name        string
	storedID    string
	cursor      string
	onPage      bool
	liveCursor  string
	placeholder bool
	wantWire    string
}

func googleRPCCases() []googleRPCCase {
	return []googleRPCCase{
		{name: "legacy", storedID: "202085", wantWire: "202085"},
		{name: "legacy stored cursor", storedID: "202085", cursor: "vb-cursor", wantWire: "vb-cursor"},
		{name: "display stored cursor", storedID: "MxDisplayExample", cursor: "vb-cursor", wantWire: "vb-cursor"},
		{name: "display live page", storedID: "MxDisplayExample", onPage: true, liveCursor: "201111", wantWire: "201111"},
		{name: "placeholder", storedID: "tmp_123", placeholder: true},
	}
}

func seedGoogleRPCMessage(t *testing.T, a *App, tc googleRPCCase, status string, fromMe bool) {
	t.Helper()
	if err := a.Store.UpsertConversation(&db.Conversation{ConversationID: "c1", SourcePlatform: "sms"}); err != nil {
		t.Fatal(err)
	}
	msg := &db.Message{
		MessageID: tc.storedID, ConversationID: "c1", TimestampMS: 1_700_000_000_000,
		Status: status, Body: "hi", IsFromMe: fromMe, SourcePlatform: "sms",
	}
	if tc.placeholder {
		if err := a.Store.UpsertMessage(msg); err != nil {
			t.Fatal(err)
		}
		return
	}
	ids := db.GoogleStoredIDs{Canonical: tc.storedID, Cursor: tc.cursor}
	if db.IsNestedDisplayMessageID(tc.storedID) {
		ids.Display = tc.storedID
	} else {
		ids.Legacy = tc.storedID
	}
	if err := a.Store.UpsertGoogleMessage(msg, ids); err != nil {
		t.Fatal(err)
	}
}

func mockForGoogleRPCCase(tc googleRPCCase) *mockGMClient {
	mock := &mockGMClient{}
	if !tc.onPage {
		return mock
	}
	mock.messages = map[string][][]*gmproto.Message{
		"c1": {{&gmproto.Message{
			Timestamp: 9_000_000,
			MessageStatus: &gmproto.MessageStatus{
				Status: gmproto.MessageStatusType_INCOMING_COMPLETE,
			},
			AnotherMessageID: &gmproto.AnotherMessageID{
				MessageID: tc.liveCursor,
				AnotherID: tc.storedID,
			},
		}}},
	}
	return mock
}

func TestReactionRPCUsesResolvedID(t *testing.T) {
	for _, tc := range googleRPCCases() {
		t.Run(tc.name, func(t *testing.T) {
			for _, action := range []string{"add", "remove", "switch"} {
				t.Run(action, func(t *testing.T) {
					mock := mockForGoogleRPCCase(tc)
					a := newTestApp(t, mock)
					seedGoogleRPCMessage(t, a, tc, "INCOMING_COMPLETE", false)
					err := a.SendGoogleReaction("c1", tc.storedID, "😂", action)
					if tc.placeholder {
						if err == nil || len(mock.reactionCalls) != 0 || mock.fetchAttempts != 0 {
							t.Fatalf("err=%v calls=%v fetches=%d", err, mock.reactionCalls, mock.fetchAttempts)
						}
						return
					}
					if err != nil {
						t.Fatal(err)
					}
					if len(mock.reactionCalls) != 1 || mock.reactionCalls[0] != tc.wantWire {
						t.Fatalf("reaction id = %v, want %s", mock.reactionCalls, tc.wantWire)
					}
					if tc.cursor != "" && mock.fetchAttempts != 0 {
						t.Fatalf("stored cursor fetched %d times", mock.fetchAttempts)
					}
					if tc.onPage && mock.fetchAttempts == 0 {
						t.Fatal("display id with no stored cursor did not fetch")
					}
				})
			}
		})
	}
}

func TestReplyRPCUsesResolvedID(t *testing.T) {
	for _, tc := range googleRPCCases() {
		t.Run(tc.name, func(t *testing.T) {
			mock := mockForGoogleRPCCase(tc)
			a := newTestApp(t, mock)
			seedGoogleRPCMessage(t, a, tc, "INCOMING_COMPLETE", false)
			got := a.PrepareGoogleReplyID("c1", tc.storedID)
			if got != tc.wantWire {
				t.Fatalf("reply id = %q, want %q", got, tc.wantWire)
			}
			if tc.cursor != "" && mock.fetchAttempts != 0 {
				t.Fatalf("stored cursor fetched %d times", mock.fetchAttempts)
			}
		})
	}
}

func TestMarkReadFallbackUsesResolvedID(t *testing.T) {
	for _, tc := range googleRPCCases() {
		t.Run(tc.name, func(t *testing.T) {
			mock := mockForGoogleRPCCase(tc)
			a := newTestApp(t, mock)
			seedGoogleRPCMessage(t, a, tc, "INCOMING_COMPLETE", false)
			if _, err := a.MarkReadOnGoogle("c1"); err != nil {
				t.Fatal(err)
			}
			mock.mu.Lock()
			calls := append([][2]string{}, mock.markReadCalls...)
			mock.mu.Unlock()
			if tc.placeholder {
				if len(calls) != 0 {
					t.Fatalf("MarkRead calls = %v, want none", calls)
				}
				return
			}
			want := tc.wantWire
			if len(calls) != 1 || calls[0] != [2]string{"c1", want} {
				t.Fatalf("MarkRead calls = %v, want %s", calls, want)
			}
		})
	}
}

func TestDeleteRPCUsesResolvedID(t *testing.T) {
	for _, tc := range googleRPCCases() {
		t.Run(tc.name, func(t *testing.T) {
			mock := mockForGoogleRPCCase(tc)
			a := newTestApp(t, mock)
			seedGoogleRPCMessage(t, a, tc, "INCOMING_COMPLETE", false)
			res, err := a.CarDeleteMessage(tc.storedID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.placeholder {
				if res.Scope != "local" || len(mock.deleteCalls) != 0 {
					t.Fatalf("result=%+v calls=%v", res, mock.deleteCalls)
				}
			} else {
				if res.Scope != "google" || len(mock.deleteCalls) != 1 || mock.deleteCalls[0] != tc.wantWire {
					t.Fatalf("result=%+v calls=%v, want %s", res, mock.deleteCalls, tc.wantWire)
				}
			}
			if res.MessageID != tc.storedID {
				t.Fatalf("local id = %q, want stored %s", res.MessageID, tc.storedID)
			}
			if m, _ := a.Store.GetMessageByID(tc.storedID); m != nil {
				t.Fatal("local row kept")
			}
		})
	}
}

func TestFailedDeleteRPCUsesResolvedID(t *testing.T) {
	for _, tc := range googleRPCCases() {
		t.Run(tc.name, func(t *testing.T) {
			mock := mockForGoogleRPCCase(tc)
			a := newTestApp(t, mock)
			seedGoogleRPCMessage(t, a, tc, "OUTGOING_FAILED", true)
			res, err := a.DeleteFailedOutgoing(tc.storedID)
			if err != nil {
				t.Fatal(err)
			}
			if !res.Deleted || res.MessageID != tc.storedID {
				t.Fatalf("result = %+v", res)
			}
			if tc.placeholder {
				if res.Google != "skipped" || len(mock.deleteCalls) != 0 {
					t.Fatalf("result=%+v calls=%v", res, mock.deleteCalls)
				}
			} else if res.Google != "deleted" || len(mock.deleteCalls) != 1 || mock.deleteCalls[0] != tc.wantWire {
				t.Fatalf("result=%+v calls=%v, want %s", res, mock.deleteCalls, tc.wantWire)
			}
			if m, _ := a.Store.GetMessageByID(tc.storedID); m != nil {
				t.Fatal("local row kept")
			}
		})
	}
}

func TestMessageActionRPCsUseResolvedID(t *testing.T) {
	for _, action := range []string{"resend", "download", "fullsize"} {
		t.Run(action, func(t *testing.T) {
			for _, tc := range googleRPCCases() {
				t.Run(tc.name, func(t *testing.T) {
					mock := mockForGoogleRPCCase(tc)
					a := newTestApp(t, mock)
					seedGoogleRPCMessage(t, a, tc, "INCOMING_COMPLETE", false)
					got, err := a.CarMessageAction(tc.storedID, action)
					if tc.placeholder {
						if err == nil || len(mock.extraCalls) != 0 {
							t.Fatalf("err=%v calls=%v", err, mock.extraCalls)
						}
						return
					}
					if err != nil {
						t.Fatal(err)
					}
					if got["message_id"] != tc.storedID {
						t.Fatalf("response id = %v, want stored %s", got["message_id"], tc.storedID)
					}
					if len(mock.extraCalls) != 1 || mock.extraCalls[0].action != action || mock.extraCalls[0].messageID != tc.wantWire {
						t.Fatalf("calls = %+v, want %s %s", mock.extraCalls, action, tc.wantWire)
					}
					if action == "fullsize" {
						actionID := mock.extraCalls[0].actionMessageID
						if actionID == "" || actionID == tc.storedID || actionID == tc.wantWire {
							t.Fatalf("fullsize action id = %q", actionID)
						}
					}
				})
			}
		})
	}
}
