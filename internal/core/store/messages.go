package store

import (
	"context"
	"fmt"
)

// MessageRecord is one persisted agent-broker envelope.
type MessageRecord struct {
	EnvelopeID    string `json:"envelope_id"`
	SessionID     string `json:"session_id"`
	Seq           int64  `json:"seq"`
	SentAt        string `json:"sent_at"`
	Sender        string `json:"sender"`
	SenderRole    string `json:"sender_role"`
	Recipient     string `json:"recipient"`
	RecipientRole string `json:"recipient_role"`
	Kind          string `json:"kind"`
	Ref           string `json:"ref,omitempty"`
	Body          string `json:"body,omitempty"`
	RecordedAt    string `json:"recorded_at"`
}

// InsertMessage records m unless a row with the same envelope ID exists, so
// replaying a session journal is idempotent. It reports whether a new row was
// written. It is safe for concurrent use.
func (s *Store) InsertMessage(ctx context.Context, m MessageRecord) (bool, error) {
	if m.EnvelopeID == "" || m.SessionID == "" || m.Sender == "" || m.Recipient == "" || m.Kind == "" {
		return false, fmt.Errorf("store: message missing required fields")
	}
	if m.RecordedAt == "" {
		m.RecordedAt = nowRFC3339()
	}
	res, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO broker_messages
		(envelope_id, session_id, seq, sent_at, sender, sender_role, recipient, recipient_role, kind, ref, body, recorded_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.EnvelopeID, m.SessionID, m.Seq, m.SentAt, m.Sender, m.SenderRole, m.Recipient, m.RecipientRole, m.Kind, m.Ref, m.Body, m.RecordedAt)
	if err != nil {
		return false, fmt.Errorf("store: insert message %s: %w", m.EnvelopeID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store: insert message rows: %w", err)
	}
	return n == 1, nil
}

// ListMessages returns up to limit messages (default and maximum 10000) for
// sessionID ordered by seq; an empty sessionID lists all sessions.
func (s *Store) ListMessages(ctx context.Context, sessionID string, limit int) ([]MessageRecord, error) {
	if limit <= 0 || limit > 10000 {
		limit = 10000
	}
	q := `SELECT envelope_id, session_id, seq, sent_at, sender, sender_role, recipient, recipient_role, kind, ref, body, recorded_at
		FROM broker_messages`
	args := []any{}
	if sessionID != "" {
		q += ` WHERE session_id = ?`
		args = append(args, sessionID)
	}
	q += ` ORDER BY session_id, seq LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list messages: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []MessageRecord
	for rows.Next() {
		var m MessageRecord
		if err := rows.Scan(&m.EnvelopeID, &m.SessionID, &m.Seq, &m.SentAt, &m.Sender, &m.SenderRole,
			&m.Recipient, &m.RecipientRole, &m.Kind, &m.Ref, &m.Body, &m.RecordedAt); err != nil {
			return nil, fmt.Errorf("store: scan message: %w", err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate messages: %w", err)
	}
	return out, nil
}
