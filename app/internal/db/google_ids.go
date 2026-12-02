package db

import (
	"database/sql"
	"sort"
	"strings"
)

// NestedDisplayIDPrefix is the display-id shape Google's web client writes
// in field 24 field 2 and field 28 ("Mx..."). Older messages were stored
// under field 1, which is often all digits.
const NestedDisplayIDPrefix = "Mx"

// GoogleStoredIDs is the set of ids on one Google message payload.
// Canonical is the id to insert when no row exists yet: field 1 when Google
// filled it in, otherwise the nested display id.
type GoogleStoredIDs struct {
	Canonical string
	Legacy    string
	Display   string
	Cursor    string
	Extra     []string
}

// IsNestedDisplayMessageID reports the Mx display-id shape.
func IsNestedDisplayMessageID(id string) bool {
	return strings.HasPrefix(strings.TrimSpace(id), NestedDisplayIDPrefix)
}

// Matches reports whether id is one of the ids on this payload, including
// placeholders. Reconcile and reply lookup use it to recognize a message
// that is already stored under a different id.
func (ids GoogleStoredIDs) Matches(id string) bool {
	id = strings.TrimSpace(id)
	if id == "" {
		return false
	}
	for _, cand := range ids.LookupIDs() {
		if cand == id {
			return true
		}
	}
	for _, cand := range []string{ids.Canonical, ids.Legacy, ids.Display, ids.Cursor} {
		if strings.TrimSpace(cand) == id {
			return true
		}
	}
	for _, cand := range ids.Extra {
		if strings.TrimSpace(cand) == id {
			return true
		}
	}
	return false
}

// LookupIDs is the non-placeholder ids to match against stored rows and aliases.
func (ids GoogleStoredIDs) LookupIDs() []string {
	var out []string
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" || IsOutgoingPlaceholderID(id) || IsOpaqueClientPlaceholderID(id) {
			return
		}
		for _, have := range out {
			if have == id {
				return
			}
		}
		out = append(out, id)
	}
	add(ids.Canonical)
	add(ids.Legacy)
	add(ids.Display)
	add(ids.Cursor)
	for _, id := range ids.Extra {
		add(id)
	}
	return out
}

// ResolveGoogleMessageID returns the message_id to write. An existing row
// wins over the payload's canonical id. A nested display id with an exact
// content twin under a non-Mx id reuses that twin instead of inserting.
func (s *Store) ResolveGoogleMessageID(ids GoogleStoredIDs, hint *Message) (string, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	return resolveGoogleKeeperTx(tx, hint, ids)
}

// GoogleIDRefersTo reports whether id is messageID or an alias of it.
func (s *Store) GoogleIDRefersTo(id, messageID string) (bool, error) {
	id = strings.TrimSpace(id)
	messageID = strings.TrimSpace(messageID)
	if id == "" || messageID == "" {
		return false, nil
	}
	if id == messageID {
		return true, nil
	}
	canon, err := s.CanonicalMessageID(id)
	if err != nil {
		return false, err
	}
	if canon == messageID {
		return true, nil
	}
	target, err := s.CanonicalMessageID(messageID)
	if err != nil {
		return false, err
	}
	return canon != "" && canon == target, nil
}

// GoogleIDKnown reports whether id is a stored message or an alias of one.
func (s *Store) GoogleIDKnown(id string) (bool, error) {
	canon, err := s.CanonicalMessageID(id)
	if err != nil {
		return false, err
	}
	return canon != "", nil
}

// CanonicalMessageID maps id to the stored message_id. A real row wins.
// An alias is used only when its target row still exists.
func (s *Store) CanonicalMessageID(id string) (string, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	return canonicalMessageIDTx(tx, id)
}

// GoogleCursorID is the stored read/reply cursor for a message known by any
// of its ids. An empty string means the stored message_id is the cursor.
func (s *Store) GoogleCursorID(anyID string) (string, error) {
	canon, err := s.CanonicalMessageID(anyID)
	if err != nil {
		return "", err
	}
	if canon == "" {
		return "", nil
	}
	var cursor string
	err = s.db.QueryRow(`SELECT alias FROM message_aliases WHERE message_id = ? AND kind = 'cursor' LIMIT 1`, canon).Scan(&cursor)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	cursor = strings.TrimSpace(cursor)
	if cursor == "" || cursor == canon || IsOutgoingPlaceholderID(cursor) || IsOpaqueClientPlaceholderID(cursor) {
		return "", nil
	}
	return cursor, nil
}

// UpsertGoogleMessage writes m under one stored id. When the payload's other
// ids, or an exact content twin of an Mx id, already point at a row, that
// row is updated and the other ids are recorded as aliases.
func (s *Store) UpsertGoogleMessage(m *Message, ids GoogleStoredIDs) error {
	if m == nil {
		return ErrEmptyIdentity
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	keeper, err := resolveGoogleKeeperTx(tx, m, ids)
	if err != nil {
		return err
	}
	if strings.TrimSpace(keeper) == "" {
		return ErrEmptyIdentity
	}
	m.MessageID = keeper
	if canon, err := canonicalMessageIDTx(tx, m.ReplyToID); err != nil {
		return err
	} else if canon != "" {
		m.ReplyToID = canon
	}
	if err := upsertMessageTx(tx, m); err != nil {
		return err
	}
	if err := s.absorbGoogleDuplicatesTx(tx, keeper, m, ids); err != nil {
		return err
	}
	if err := saveGoogleAliasesTx(tx, keeper, ids); err != nil {
		return err
	}
	body, err := messageSearchBodyTx(tx, keeper)
	if err != nil {
		return err
	}
	if err := s.syncMessageSearchIndex(tx, keeper, body); err != nil {
		return err
	}
	return tx.Commit()
}

// CleanupDuplicateGoogleMessages removes Mx display-id copies of a message
// that is already stored under exactly one non-Mx id with the same
// conversation, direction, timestamp, body, and media id. Reactions and
// reply_to references move to the kept row. A second call removes nothing.
func (s *Store) CleanupDuplicateGoogleMessages() (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	rows, err := tx.Query(`
		SELECT conversation_id, is_from_me, timestamp_ms, body, IFNULL(media_id, '')
		FROM messages
		WHERE source_platform = 'sms' AND timestamp_ms > 0
		GROUP BY conversation_id, is_from_me, timestamp_ms, body, IFNULL(media_id, '')
		HAVING COUNT(*) > 1
			AND SUM(CASE WHEN message_id GLOB 'Mx*' THEN 1 ELSE 0 END) > 0
			AND SUM(CASE WHEN message_id NOT GLOB 'Mx*' THEN 1 ELSE 0 END) = 1
	`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	type group struct {
		conv   string
		fromMe int
		ts     int64
		body   string
		media  string
	}
	var groups []group
	for rows.Next() {
		var g group
		if err := rows.Scan(&g.conv, &g.fromMe, &g.ts, &g.body, &g.media); err != nil {
			return 0, err
		}
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}

	removed := 0
	for _, g := range groups {
		ids, err := messageIDsForSignatureTx(tx, g.conv, g.fromMe, g.ts, g.body, g.media)
		if err != nil {
			return 0, err
		}
		var keeper string
		var losers []string
		for _, id := range ids {
			if IsNestedDisplayMessageID(id) {
				losers = append(losers, id)
				continue
			}
			keeper = id
		}
		if keeper == "" || IsOutgoingPlaceholderID(keeper) || IsOpaqueClientPlaceholderID(keeper) {
			continue
		}
		for _, loser := range losers {
			ok, err := s.absorbGoogleRowTx(tx, keeper, loser, "display")
			if err != nil {
				return 0, err
			}
			if ok {
				removed++
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	if removed > 0 && s.ftsEnabled {
		if err := s.forceRebuildFTS(); err != nil {
			return removed, err
		}
	}
	return removed, nil
}

func resolveGoogleKeeperTx(tx *sql.Tx, hint *Message, ids GoogleStoredIDs) (string, error) {
	// A filled-in legacy field is the stored id, same as before nested ids.
	if legacy := strings.TrimSpace(ids.Legacy); legacy != "" && !IsNestedDisplayMessageID(legacy) && !IsOutgoingPlaceholderID(legacy) && !IsOpaqueClientPlaceholderID(legacy) {
		return legacy, nil
	}
	var found []string
	for _, id := range ids.LookupIDs() {
		exists, err := messageRowExistsTx(tx, id)
		if err != nil {
			return "", err
		}
		if exists {
			found = append(found, id)
		}
		canon, err := aliasTargetTx(tx, id)
		if err != nil {
			return "", err
		}
		if canon == "" {
			continue
		}
		exists, err = messageRowExistsTx(tx, canon)
		if err != nil {
			return "", err
		}
		if exists {
			found = append(found, canon)
		}
	}
	// One non-Mx content twin is unambiguous; two is not.
	if googleContentHint(hint) && IsNestedDisplayMessageID(ids.Canonical) {
		twins, err := nonMxContentTwinsTx(tx, hint)
		if err != nil {
			return "", err
		}
		if len(twins) == 1 {
			found = append(found, twins[0])
		}
	}
	if len(found) == 0 {
		return strings.TrimSpace(ids.Canonical), nil
	}
	keeper := preferGoogleKeeper(found, ids.Legacy)
	if keeper == "" {
		return strings.TrimSpace(ids.Canonical), nil
	}
	return keeper, nil
}

func preferGoogleKeeper(candidates []string, legacy string) string {
	legacy = strings.TrimSpace(legacy)
	seen := map[string]bool{}
	var digits, plain, mx []string
	for _, id := range candidates {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		switch {
		case IsNestedDisplayMessageID(id):
			mx = append(mx, id)
		case allDigits(id):
			digits = append(digits, id)
		default:
			plain = append(plain, id)
		}
	}
	if legacy != "" && seen[legacy] && !IsNestedDisplayMessageID(legacy) {
		return legacy
	}
	if len(digits) > 0 {
		sort.Strings(digits)
		return digits[0]
	}
	if len(plain) > 0 {
		sort.Strings(plain)
		return plain[0]
	}
	if len(mx) > 0 {
		sort.Strings(mx)
		return mx[0]
	}
	return ""
}

func googleContentHint(m *Message) bool {
	if m == nil || m.TimestampMS <= 0 {
		return false
	}
	platform := strings.TrimSpace(m.SourcePlatform)
	return platform == "" || platform == "sms"
}

func nonMxContentTwinsTx(tx *sql.Tx, m *Message) ([]string, error) {
	rows, err := tx.Query(`
		SELECT message_id FROM messages
		WHERE conversation_id = ?
			AND is_from_me = ?
			AND timestamp_ms = ?
			AND body = ?
			AND IFNULL(media_id, '') = ?
			AND source_platform = 'sms'
			AND message_id NOT GLOB 'Mx*'
	`, m.ConversationID, m.IsFromMe, m.TimestampMS, m.Body, m.MediaID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if IsOutgoingPlaceholderID(id) || IsOpaqueClientPlaceholderID(id) {
			continue
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func messageIDsForSignatureTx(tx *sql.Tx, conv string, fromMe int, ts int64, body, media string) ([]string, error) {
	rows, err := tx.Query(`
		SELECT message_id FROM messages
		WHERE conversation_id = ?
			AND is_from_me = ?
			AND timestamp_ms = ?
			AND body = ?
			AND IFNULL(media_id, '') = ?
			AND source_platform = 'sms'
	`, conv, fromMe, ts, body, media)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Store) absorbGoogleDuplicatesTx(tx *sql.Tx, keeper string, hint *Message, ids GoogleStoredIDs) error {
	for _, id := range ids.LookupIDs() {
		if id == keeper {
			continue
		}
		exists, err := messageRowExistsTx(tx, id)
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		if _, err := s.absorbGoogleRowTx(tx, keeper, id, aliasKind(id, ids)); err != nil {
			return err
		}
	}
	if !googleContentHint(hint) || IsNestedDisplayMessageID(keeper) {
		return retargetSideTablesTx(tx, keeper, ids)
	}
	rows, err := tx.Query(`
		SELECT message_id FROM messages
		WHERE conversation_id = ?
			AND is_from_me = ?
			AND timestamp_ms = ?
			AND body = ?
			AND IFNULL(media_id, '') = ?
			AND source_platform = 'sms'
			AND message_id GLOB 'Mx*'
			AND message_id != ?
	`, hint.ConversationID, hint.IsFromMe, hint.TimestampMS, hint.Body, hint.MediaID, keeper)
	if err != nil {
		return err
	}
	defer rows.Close()
	var mxIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		mxIDs = append(mxIDs, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range mxIDs {
		if _, err := s.absorbGoogleRowTx(tx, keeper, id, "display"); err != nil {
			return err
		}
	}
	return retargetSideTablesTx(tx, keeper, ids)
}

func retargetSideTablesTx(tx *sql.Tx, keeper string, ids GoogleStoredIDs) error {
	for _, id := range ids.LookupIDs() {
		if id == "" || id == keeper {
			continue
		}
		for _, table := range []string{"message_edits", "message_status_text", "message_enc"} {
			if err := retargetKeyedMessageTx(tx, table, keeper, id); err != nil {
				return err
			}
		}
	}
	return nil
}

// absorbGoogleRowTx moves one duplicate row onto keeper. ok is false when
// loser was not a stored message.
func (s *Store) absorbGoogleRowTx(tx *sql.Tx, keeper, loser, kind string) (bool, error) {
	keeper = strings.TrimSpace(keeper)
	loser = strings.TrimSpace(loser)
	if keeper == "" || loser == "" || keeper == loser {
		return false, nil
	}
	var reactions, replyTo string
	err := tx.QueryRow(`SELECT IFNULL(reactions, ''), IFNULL(reply_to_id, '') FROM messages WHERE message_id = ?`, loser).Scan(&reactions, &replyTo)
	if err == sql.ErrNoRows {
		return false, saveGoogleAliasTx(tx, loser, keeper, kind)
	}
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(reactions) != "" {
		if _, err := tx.Exec(`UPDATE messages SET reactions = ? WHERE message_id = ? AND IFNULL(reactions, '') = ''`, reactions, keeper); err != nil {
			return false, err
		}
	}
	if replyTo != "" && replyTo != loser && replyTo != keeper {
		if _, err := tx.Exec(`UPDATE messages SET reply_to_id = ? WHERE message_id = ? AND IFNULL(reply_to_id, '') = ''`, replyTo, keeper); err != nil {
			return false, err
		}
	}
	if _, err := tx.Exec(`UPDATE messages SET reply_to_id = ? WHERE reply_to_id = ?`, keeper, loser); err != nil {
		return false, err
	}
	if _, err := tx.Exec(`UPDATE scheduled_messages SET reply_to_id = ? WHERE reply_to_id = ?`, keeper, loser); err != nil {
		return false, err
	}
	if _, err := tx.Exec(`UPDATE scheduled_messages SET sent_message_id = ? WHERE sent_message_id = ?`, keeper, loser); err != nil {
		return false, err
	}
	if _, err := tx.Exec(`UPDATE outgoing_send_keys SET message_id = ? WHERE message_id = ?`, keeper, loser); err != nil {
		return false, err
	}
	for _, table := range []string{"message_edits", "message_status_text", "message_enc"} {
		if err := retargetKeyedMessageTx(tx, table, keeper, loser); err != nil {
			return false, err
		}
	}
	if _, err := tx.Exec(`UPDATE message_aliases SET message_id = ? WHERE message_id = ? AND alias != ?`, keeper, loser, keeper); err != nil {
		return false, err
	}
	if _, err := tx.Exec(`DELETE FROM message_aliases WHERE alias = ?`, keeper); err != nil {
		return false, err
	}
	if s.ftsEnabled {
		if _, err := tx.Exec(`DELETE FROM messages_fts WHERE message_id = ?`, loser); err != nil {
			return false, err
		}
	}
	if _, err := tx.Exec(`DELETE FROM messages WHERE message_id = ?`, loser); err != nil {
		return false, err
	}
	if err := saveGoogleAliasTx(tx, loser, keeper, kind); err != nil {
		return false, err
	}
	return true, nil
}

func retargetKeyedMessageTx(tx *sql.Tx, table, keeper, loser string) error {
	switch table {
	case "message_edits", "message_status_text", "message_enc":
	default:
		return nil
	}
	ok, err := tableExistsTx(tx, table)
	if err != nil || !ok {
		return err
	}
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM `+table+` WHERE message_id = ?`, keeper).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		_, err = tx.Exec(`UPDATE `+table+` SET message_id = ? WHERE message_id = ?`, keeper, loser)
		return err
	}
	_, err = tx.Exec(`DELETE FROM `+table+` WHERE message_id = ?`, loser)
	return err
}

func tableExistsTx(tx *sql.Tx, name string) (bool, error) {
	var n int
	err := tx.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&n)
	return n > 0, err
}

func saveGoogleAliasesTx(tx *sql.Tx, keeper string, ids GoogleStoredIDs) error {
	for _, id := range ids.LookupIDs() {
		if id == "" || id == keeper {
			continue
		}
		if err := saveGoogleAliasTx(tx, id, keeper, aliasKind(id, ids)); err != nil {
			return err
		}
	}
	return nil
}

func aliasKind(id string, ids GoogleStoredIDs) string {
	if id == strings.TrimSpace(ids.Cursor) && strings.TrimSpace(ids.Cursor) != "" {
		return "cursor"
	}
	if id == strings.TrimSpace(ids.Display) && strings.TrimSpace(ids.Display) != "" {
		return "display"
	}
	if id == strings.TrimSpace(ids.Legacy) && strings.TrimSpace(ids.Legacy) != "" {
		return "legacy"
	}
	return "other"
}

func saveGoogleAliasTx(tx *sql.Tx, alias, messageID, kind string) error {
	alias = strings.TrimSpace(alias)
	messageID = strings.TrimSpace(messageID)
	if alias == "" || messageID == "" || alias == messageID {
		return nil
	}
	if IsOutgoingPlaceholderID(alias) || IsOpaqueClientPlaceholderID(alias) {
		return nil
	}
	_, err := tx.Exec(`
		INSERT INTO message_aliases (alias, message_id, kind) VALUES (?, ?, ?)
		ON CONFLICT(alias) DO UPDATE SET message_id = excluded.message_id, kind = excluded.kind
	`, alias, messageID, kind)
	return err
}

func canonicalMessageIDTx(tx *sql.Tx, id string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return "", nil
	}
	exists, err := messageRowExistsTx(tx, id)
	if err != nil {
		return "", err
	}
	if exists {
		return id, nil
	}
	target, err := aliasTargetTx(tx, id)
	if err != nil || target == "" {
		return "", err
	}
	exists, err = messageRowExistsTx(tx, target)
	if err != nil || !exists {
		return "", err
	}
	return target, nil
}

func aliasTargetTx(tx *sql.Tx, alias string) (string, error) {
	alias = strings.TrimSpace(alias)
	if alias == "" {
		return "", nil
	}
	var target string
	err := tx.QueryRow(`SELECT message_id FROM message_aliases WHERE alias = ?`, alias).Scan(&target)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(target), nil
}

func messageRowExistsTx(tx *sql.Tx, id string) (bool, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return false, nil
	}
	var one int
	err := tx.QueryRow(`SELECT 1 FROM messages WHERE message_id = ? LIMIT 1`, id).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

func allDigits(id string) bool {
	if id == "" {
		return false
	}
	for _, r := range id {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
