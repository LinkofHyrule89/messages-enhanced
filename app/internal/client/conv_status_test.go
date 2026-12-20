package client

import (
	"errors"
	"testing"

	"github.com/rs/zerolog"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/events"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"

	"github.com/maxghenis/openmessage/internal/db"
)

func TestApplyGoogleFolderStatusFillsMissingStatus(t *testing.T) {
	archived := &gmproto.Conversation{ConversationID: "a1"}
	ApplyGoogleFolderStatus(archived, gmproto.ListConversationsRequest_ARCHIVE)
	if archived.GetStatus() != gmproto.ConversationStatus_ARCHIVED {
		t.Fatalf("archive folder status = %s", archived.GetStatus())
	}
	spam := &gmproto.Conversation{ConversationID: "s1"}
	ApplyGoogleFolderStatus(spam, gmproto.ListConversationsRequest_SPAM_BLOCKED)
	if spam.GetStatus() != gmproto.ConversationStatus_SPAM_FOLDER {
		t.Fatalf("spam folder status = %s", spam.GetStatus())
	}
	inbox := &gmproto.Conversation{ConversationID: "i1"}
	ApplyGoogleFolderStatus(inbox, gmproto.ListConversationsRequest_INBOX)
	if inbox.GetStatus() != gmproto.ConversationStatus_ACTIVE {
		t.Fatalf("inbox folder status = %s", inbox.GetStatus())
	}
	keep := &gmproto.Conversation{ConversationID: "k1", Status: gmproto.ConversationStatus_KEEP_ARCHIVED}
	ApplyGoogleFolderStatus(keep, gmproto.ListConversationsRequest_ARCHIVE)
	if keep.GetStatus() != gmproto.ConversationStatus_KEEP_ARCHIVED {
		t.Fatalf("keep archived overwritten: %s", keep.GetStatus())
	}
	deleted := &gmproto.Conversation{ConversationID: "d1", Status: gmproto.ConversationStatus_DELETED}
	ApplyGoogleFolderStatus(deleted, gmproto.ListConversationsRequest_INBOX)
	if deleted.GetStatus() != gmproto.ConversationStatus_DELETED {
		t.Fatal("deleted status must stay deleted")
	}
}

func TestGoogleConversationGone(t *testing.T) {
	if !GoogleConversationGone(events.ErrRequestedEntityNotFound, nil) {
		t.Fatal("not-found error should count as gone")
	}
	if !GoogleConversationGone(errors.New("conversation not found"), nil) {
		t.Fatal("mock not-found should count as gone")
	}
	if GoogleConversationGone(errors.New("connection reset"), nil) {
		t.Fatal("network error must not count as gone")
	}
	if !GoogleConversationGone(nil, nil) {
		t.Fatal("empty GetConversation reply should count as gone")
	}
	if !GoogleConversationGone(nil, &gmproto.Conversation{ConversationID: "d1", Status: gmproto.ConversationStatus_DELETED}) {
		t.Fatal("DELETED status should count as gone")
	}
	if GoogleConversationGone(nil, &gmproto.Conversation{ConversationID: "a1", Status: gmproto.ConversationStatus_ARCHIVED}) {
		t.Fatal("archived conversation is not gone")
	}
}

func TestLiveConversationUnknownStatusResolvesArchiveAndDelete(t *testing.T) {
	store, err := db.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, id := range []string{"arch", "gone"} {
		if err := store.UpsertConversation(&db.Conversation{ConversationID: id, Name: id, LastMessageTS: 1000, SourcePlatform: "sms"}); err != nil {
			t.Fatal(err)
		}
	}
	changes := 0
	h := &EventHandler{
		Store:  store,
		Logger: zerolog.Nop(),
		OnConversationsChange: func() {
			changes++
		},
		ResolveConversation: func(id string) (*gmproto.Conversation, error) {
			switch id {
			case "arch":
				return &gmproto.Conversation{ConversationID: "arch", Status: gmproto.ConversationStatus_ARCHIVED}, nil
			case "gone":
				return nil, errors.New("conversation not found")
			default:
				return nil, errors.New("connection reset")
			}
		},
	}
	h.Handle(&gmproto.Conversation{ConversationID: "arch"})
	if c, _ := store.GetConversation("arch"); c == nil || c.Tab != db.TabArchive {
		t.Fatalf("unknown live status should resolve to archive: %+v", c)
	}
	h.Handle(&gmproto.Conversation{ConversationID: "gone"})
	if store.ConversationExists("gone") {
		t.Fatal("not-found live resolve should delete the local copy")
	}
	if changes < 2 {
		t.Fatalf("clients not notified: %d", changes)
	}
}
