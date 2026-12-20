package client

import (
	"errors"
	"strings"

	"github.com/rs/zerolog"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/events"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"

	"github.com/maxghenis/openmessage/internal/db"
)

// GoogleConversationDeleted reports a conversation Google says was deleted
// (on the phone or from Messages for web); it must not be stored again.
func GoogleConversationDeleted(conv *gmproto.Conversation) bool {
	return conv.GetStatus() == gmproto.ConversationStatus_DELETED
}

// GoogleConversationGone reports that GetConversation says the thread is
// gone: a not-found error, an empty reply, or status DELETED. Other errors
// (network, auth) are not treated as a delete.
func GoogleConversationGone(err error, conv *gmproto.Conversation) bool {
	if err != nil {
		return googleConversationNotFound(err)
	}
	if conv == nil {
		return true
	}
	return GoogleConversationDeleted(conv)
}

func googleConversationNotFound(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, events.ErrRequestedEntityNotFound) {
		return true
	}
	var req events.RequestError
	if errors.As(err, &req) && req.Data.GetType() == 5 {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "requested entity was not found") ||
		strings.Contains(msg, "conversation not found")
}

// ApplyGoogleFolderStatus fills in archive/spam/inbox from the folder Google
// listed the conversation in. List pages often omit Status, which would
// otherwise leave a phone-side archive or spam sitting in Recent.
func ApplyGoogleFolderStatus(conv *gmproto.Conversation, folder gmproto.ListConversationsRequest_Folder) {
	if conv == nil || GoogleConversationDeleted(conv) {
		return
	}
	switch folder {
	case gmproto.ListConversationsRequest_ARCHIVE:
		if conv.GetStatus() != gmproto.ConversationStatus_KEEP_ARCHIVED {
			conv.Status = gmproto.ConversationStatus_ARCHIVED
		}
	case gmproto.ListConversationsRequest_SPAM_BLOCKED:
		if conv.GetStatus() != gmproto.ConversationStatus_BLOCKED_FOLDER {
			conv.Status = gmproto.ConversationStatus_SPAM_FOLDER
		}
	case gmproto.ListConversationsRequest_INBOX:
		if conv.GetStatus() == gmproto.ConversationStatus_UNKNOWN_CONVERSATION_STATUS {
			conv.Status = gmproto.ConversationStatus_ACTIVE
		}
	}
}

// ConversationStatusUnknown reports a live update that did not carry folder
// state, so the caller should ask Google for the current conversation.
func ConversationStatusUnknown(conv *gmproto.Conversation) bool {
	return conv != nil && conv.GetStatus() == gmproto.ConversationStatus_UNKNOWN_CONVERSATION_STATUS
}

// MirrorGoogleConversationStatus keeps the local archive tab in step with
// the phone: archived there -> "archive" here, active again (e.g. a new
// message) -> back to Recent. Other statuses leave the tab alone.
func MirrorGoogleConversationStatus(store *db.Store, logger zerolog.Logger, conv *gmproto.Conversation) {
	id := ConversationID(conv)
	if id == "" {
		return
	}
	// Google's conversation type drives the composer's "RCS message" /
	// "Text message" placeholder.
	switch conv.GetType() {
	case gmproto.ConversationType_RCS:
		_ = store.SetConversationDisplayProtocol(id, "RCS")
	case gmproto.ConversationType_SMS:
		_ = store.SetConversationDisplayProtocol(id, "Text")
	}
	var archived bool
	switch conv.GetStatus() {
	case gmproto.ConversationStatus_ARCHIVED, gmproto.ConversationStatus_KEEP_ARCHIVED:
		archived = true
	case gmproto.ConversationStatus_ACTIVE:
		archived = false
		if changed, _ := store.UnmirrorGoogleSpam(id); changed {
			logger.Info().Str("conv_id", id).Msg("Conversation left Google spam/blocked")
		}
	case gmproto.ConversationStatus_SPAM_FOLDER, gmproto.ConversationStatus_BLOCKED_FOLDER:
		if changed, err := store.MirrorGoogleSpam(id); err != nil {
			logger.Warn().Err(err).Str("conv_id", id).Msg("Failed to mirror Google spam state")
		} else if changed {
			logger.Info().Str("conv_id", id).Msg("Mirrored Google spam/blocked state")
		}
		return
	default:
		return
	}
	if changed, err := store.MirrorGoogleArchive(id, archived); err != nil {
		logger.Warn().Err(err).Str("conv_id", id).Msg("Failed to mirror Google archive state")
	} else if changed {
		logger.Info().Str("conv_id", id).Bool("archived", archived).Msg("Mirrored Google archive state")
	}
}
