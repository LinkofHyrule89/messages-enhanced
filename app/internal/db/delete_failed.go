package db

import (
	"database/sql"
	"errors"
	"strings"
)

// FailedOutgoingDeletable reports whether m may be removed from this server
// without Google's permission. It is an outgoing message whose status is
// OUTGOING_FAILED* (the send never succeeded), or a still-sending placeholder
// (tm-, tmp_, a UUID, or 32 hex characters) older than
// OutgoingPlaceholderMatchWindowMS. A fresh "Sending…" row is left alone: the
// echo may still arrive. A message that was sent or received is not deletable
// here.
func FailedOutgoingDeletable(m *Message, nowMS int64) bool {
	if m == nil || !m.IsFromMe || strings.TrimSpace(m.MessageID) == "" {
		return false
	}
	if isOutgoingFailedStatus(m.Status) {
		return true
	}
	if !localPlaceholderRow(m) {
		return false
	}
	if m.TimestampMS <= 0 {
		return true
	}
	return nowMS-m.TimestampMS >= OutgoingPlaceholderMatchWindowMS
}

func isOutgoingFailedStatus(status string) bool {
	s := strings.ToUpper(strings.TrimSpace(status))
	return strings.HasPrefix(s, "OUTGOING_FAILED") || s == "FAILED"
}

// PurgeFailedOutgoing removes one message and the rows that belong to it:
// the search index, edits, status text, encryption, reactions stored on the
// message, optional pin/reaction tables, and outgoing_send_keys keyed by this
// id. It then recomputes the conversation's last_message_ts when this message
// was what set it. The list preview is not stored; the next read uses the
// newest remaining message. The caller decides whether the message is allowed
// to be purged.
func (s *Store) PurgeFailedOutgoing(m *Message) error {
	if m == nil || strings.TrimSpace(m.MessageID) == "" {
		return nil
	}
	s.ensureEditsTable()
	s.ensureStatusTextTable()
	s.ensureEncTable()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := s.deleteMessages(tx, `message_id = ?`, m.MessageID); err != nil {
		return err
	}
	for _, q := range []string{
		`DELETE FROM message_edits WHERE message_id = ?`,
		`DELETE FROM message_status_text WHERE message_id = ?`,
		`DELETE FROM message_enc WHERE message_id = ?`,
	} {
		if _, err := tx.Exec(q, m.MessageID); err != nil {
			return err
		}
	}
	if err := deleteOptionalMessageRows(tx, m.MessageID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM outgoing_send_keys WHERE idempotency_key = ? OR message_id = ?`, m.MessageID, m.MessageID); err != nil {
		return err
	}
	if err := recomputeConversationRecency(tx, m.ConversationID, m.TimestampMS); err != nil {
		return err
	}
	return tx.Commit()
}

// ReleaseOutgoingSendKeysForMessage drops idempotency rows whose key or
// stored message id is messageID. It returns the conversation ids those rows
// named. Used when the message itself is already gone, so a repeated delete
// still clears a leftover key.
func (s *Store) ReleaseOutgoingSendKeysForMessage(messageID string) ([]string, error) {
	messageID = strings.TrimSpace(messageID)
	if messageID == "" {
		return nil, nil
	}
	rows, err := s.db.Query(`
		SELECT DISTINCT conversation_id FROM outgoing_send_keys
		WHERE idempotency_key = ? OR message_id = ?
	`, messageID, messageID)
	if err != nil {
		return nil, err
	}
	var convs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		if strings.TrimSpace(id) != "" {
			convs = append(convs, id)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if _, err := s.db.Exec(`DELETE FROM outgoing_send_keys WHERE idempotency_key = ? OR message_id = ?`, messageID, messageID); err != nil {
		return nil, err
	}
	return convs, nil
}

// deleteOptionalMessageRows removes rows from tables that only some databases
// have (the retired per-message pins table, and a reactions table). Reactions
// on the message row itself leave with that row.
func deleteOptionalMessageRows(tx *sql.Tx, messageID string) error {
	for _, table := range []string{"message_pins", "message_reactions", "reactions", "reaction_snapshot_fences"} {
		ok, err := sqliteTableExists(tx, table)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		has, err := sqliteTableHasColumn(tx, table, "message_id")
		if err != nil {
			return err
		}
		if !has {
			continue
		}
		if _, err := tx.Exec(`DELETE FROM `+table+` WHERE message_id = ?`, messageID); err != nil {
			return err
		}
	}
	return nil
}

func sqliteTableExists(tx *sql.Tx, table string) (bool, error) {
	var name string
	err := tx.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func sqliteTableHasColumn(tx *sql.Tx, table, column string) (bool, error) {
	rows, err := tx.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid, notnull, pk int
		var name, ctype string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

// recomputeConversationRecency lowers last_message_ts to the newest remaining
// message when the deleted message was the one setting it. A stamp that is
// already newer (history that has not been backfilled) is left as it is.
// The preview text is derived from that newest message on the next list read.
func recomputeConversationRecency(tx *sql.Tx, conversationID string, deletedTS int64) error {
	conversationID = strings.TrimSpace(conversationID)
	if conversationID == "" {
		return nil
	}
	var current int64
	err := tx.QueryRow(`SELECT last_message_ts FROM conversations WHERE conversation_id = ?`, conversationID).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if deletedTS < current {
		return nil
	}
	var next sql.NullInt64
	if err := tx.QueryRow(`SELECT MAX(timestamp_ms) FROM messages WHERE conversation_id = ?`, conversationID).Scan(&next); err != nil {
		return err
	}
	ts := int64(0)
	if next.Valid {
		ts = next.Int64
	}
	_, err = tx.Exec(`UPDATE conversations SET last_message_ts = ? WHERE conversation_id = ?`, ts, conversationID)
	return err
}
