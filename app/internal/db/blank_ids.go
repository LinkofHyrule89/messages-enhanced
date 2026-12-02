package db

import (
	"errors"
	"strings"
)

// ErrEmptyIdentity is returned when a write would store a message or
// conversation whose id is empty or only whitespace. An empty string is a
// legal SQLite primary key, so those writes used to collapse onto one row.
var ErrEmptyIdentity = errors.New("refusing to store a message or conversation with an empty id")

func blankID(id string) bool {
	return strings.TrimSpace(id) == ""
}

// DeleteBlankIdentityRows removes message and conversation rows whose id is
// empty. Those rows were written before empty ids were rejected, and each new
// blank insert overwrote the same primary key. Real rows are left in place.
// Counts are messages removed, then conversations removed.
func (s *Store) DeleteBlankIdentityRows() (messages, conversations int, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()

	msgRes, err := s.deleteMessages(tx, `TRIM(message_id) = '' OR TRIM(conversation_id) = ''`)
	if err != nil {
		return 0, 0, err
	}
	msgN, err := msgRes.RowsAffected()
	if err != nil {
		return 0, 0, err
	}
	convRes, err := tx.Exec(`DELETE FROM conversations WHERE TRIM(conversation_id) = ''`)
	if err != nil {
		return 0, 0, err
	}
	convN, err := convRes.RowsAffected()
	if err != nil {
		return 0, 0, err
	}
	if _, err := tx.Exec(`DELETE FROM drafts WHERE TRIM(conversation_id) = ''`); err != nil && !isNoSuchTable(err) {
		return 0, 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	return int(msgN), int(convN), nil
}

func isNoSuchTable(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "no such table")
}
