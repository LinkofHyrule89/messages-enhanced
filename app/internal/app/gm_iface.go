package app

import (
	"context"

	"go.mau.fi/mautrix-gmessages/pkg/libgm"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"
)

// GMClient abstracts the libgm methods used by backfill so we can test with
// a mock implementation. The real implementation wraps *libgm.Client.
type GMClient interface {
	ListConversationsWithCursor(count int, folder gmproto.ListConversationsRequest_Folder, cursor *gmproto.Cursor) (*gmproto.ListConversationsResponse, error)
	FetchMessages(conversationID string, count int64, cursor *gmproto.Cursor) (*gmproto.ListMessagesResponse, error)
	GetOrCreateConversation(req *gmproto.GetOrCreateConversationRequest) (*gmproto.GetOrCreateConversationResponse, error)
	ListContacts() (*gmproto.ListContactsResponse, error)
	GetParticipantThumbnail(participantIDs ...string) (*gmproto.GetThumbnailResponse, error)
	GetContactThumbnail(contactIDs ...string) (*gmproto.GetThumbnailResponse, error)
	// DownloadAvatar fetches an avatar image by URL (group conversation icons).
	DownloadAvatar(ctx context.Context, url string) ([]byte, error)
	// DeleteMessage deletes one message on the paired phone (delete for me;
	// the protocol request carries only the message ID).
	DeleteMessage(messageID string) (*gmproto.DeleteMessageResponse, error)
	// UpdateConversation changes a conversation on the phone (archive /
	// unarchive via UpdateData status, delete via DeleteData).
	UpdateConversation(req *gmproto.UpdateConversationRequest) (*gmproto.UpdateConversationResponse, error)
	// GetConversation reads one conversation from the phone.
	GetConversation(conversationID string) (*gmproto.Conversation, error)
	// MarkRead marks a conversation read on the phone up to messageID.
	MarkRead(conversationID, messageID string) error
}

// realGMClient wraps *libgm.Client to implement GMClient.
type realGMClient struct {
	gm *libgm.Client
}

func newRealGMClient(gm *libgm.Client) GMClient {
	return &realGMClient{gm: gm}
}

func (r *realGMClient) ListConversationsWithCursor(count int, folder gmproto.ListConversationsRequest_Folder, cursor *gmproto.Cursor) (*gmproto.ListConversationsResponse, error) {
	return r.gm.ListConversationsWithCursor(count, folder, cursor)
}

func (r *realGMClient) FetchMessages(conversationID string, count int64, cursor *gmproto.Cursor) (*gmproto.ListMessagesResponse, error) {
	return r.gm.FetchMessages(conversationID, count, cursor)
}

func (r *realGMClient) GetOrCreateConversation(req *gmproto.GetOrCreateConversationRequest) (*gmproto.GetOrCreateConversationResponse, error) {
	return r.gm.GetOrCreateConversation(req)
}

func (r *realGMClient) ListContacts() (*gmproto.ListContactsResponse, error) {
	return r.gm.ListContacts()
}

func (r *realGMClient) GetParticipantThumbnail(participantIDs ...string) (*gmproto.GetThumbnailResponse, error) {
	return r.gm.GetParticipantThumbnail(participantIDs...)
}

func (r *realGMClient) GetContactThumbnail(contactIDs ...string) (*gmproto.GetThumbnailResponse, error) {
	return r.gm.GetContactThumbnail(contactIDs...)
}

func (r *realGMClient) DownloadAvatar(ctx context.Context, url string) ([]byte, error) {
	return r.gm.DownloadAvatar(ctx, url)
}

func (r *realGMClient) DeleteMessage(messageID string) (*gmproto.DeleteMessageResponse, error) {
	return r.gm.DeleteMessage(messageID)
}

func (r *realGMClient) UpdateConversation(req *gmproto.UpdateConversationRequest) (*gmproto.UpdateConversationResponse, error) {
	return r.gm.UpdateConversation(req)
}

func (r *realGMClient) GetConversation(conversationID string) (*gmproto.Conversation, error) {
	return r.gm.GetConversation(conversationID)
}

func (r *realGMClient) MarkRead(conversationID, messageID string) error {
	return r.gm.MarkRead(conversationID, messageID)
}

func (r *realGMClient) SendReaction(payload *gmproto.SendReactionRequest) (*gmproto.SendReactionResponse, error) {
	return r.gm.SendReaction(payload)
}

// GMExtras are optional phone actions (block, resend, MMS download,
// full-size images, top contacts). Kept out of GMClient so test mocks
// don't need them; callers type-assert.
type GMExtras interface {
	ResendMessage(messageID string) error
	DownloadMessage(messageID string) error
	GetFullSizeImage(messageID, actionMessageID string) (*gmproto.GetFullSizeImageResponse, error)
	ListTopContacts() (*gmproto.ListTopContactsResponse, error)
}

func (r *realGMClient) ResendMessage(id string) error   { return r.gm.ResendMessage(id) }
func (r *realGMClient) DownloadMessage(id string) error { return r.gm.DownloadMessage(id) }
func (r *realGMClient) GetFullSizeImage(id, action string) (*gmproto.GetFullSizeImageResponse, error) {
	return r.gm.GetFullSizeImage(id, action)
}
func (r *realGMClient) ListTopContacts() (*gmproto.ListTopContactsResponse, error) {
	return r.gm.ListTopContacts()
}
