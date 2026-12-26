package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

// PromotionRecord persists a promote.Proposal summary + full JSON blob in SQLite.
type PromotionRecord struct {
	ProposalID       string `json:"proposal_id"`
	Status           string `json:"status"`
	Mode             string `json:"mode"`
	TargetHarness    string `json:"target_harness"`
	PromotionsRoot   string `json:"promotions_root"`
	StagedHarnessDir string `json:"staged_harness_dir"`
	BackupHarnessDir string `json:"backup_harness_dir,omitempty"`
	DiffPath         string `json:"diff_path,omitempty"`
	AlwaysOnBefore   int    `json:"always_on_before"`
	AlwaysOnAfter    int    `json:"always_on_after"`
	AfterHarnessFP   string `json:"after_harness_fp,omitempty"`
	Valid            bool   `json:"valid"`
	ProposalJSON     string `json:"proposal_json"`
	CreatedAt        string `json:"created_at"`
	UpdatedAt        string `json:"updated_at"`
}

// PromotionLedgerRecord persists one apply or rollback audit entry.
type PromotionLedgerRecord struct {
	EntryID       string   `json:"entry_id"`
	Timestamp     string   `json:"timestamp"`
	Action        string   `json:"action"`
	ProposalID    string   `json:"proposal_id"`
	TargetHarness string   `json:"target_harness"`
	Mode          string   `json:"mode"`
	LessonIDs     []string `json:"lesson_ids"`
	ChangedFiles  []string `json:"changed_files"`
	AlwaysOnBytes int      `json:"always_on_bytes"`
}

// UpsertPromotion inserts or updates a PromotionRecord by proposal_id.
func (s *Store) UpsertPromotion(ctx context.Context, p PromotionRecord) error {
	if strings.TrimSpace(p.ProposalID) == "" {
		return errors.New("store: proposal_id is required")
	}
	now := nowRFC3339()
	if p.CreatedAt == "" {
		p.CreatedAt = now
	}
	if p.UpdatedAt == "" {
		p.UpdatedAt = now
	}
	if p.ProposalJSON == "" {
		p.ProposalJSON = "{}"
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO promotions(
			proposal_id, status, mode, target_harness, promotions_root,
			staged_harness_dir, backup_harness_dir, diff_path,
			always_on_before, always_on_after, after_harness_fp, valid, proposal_json,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(proposal_id) DO UPDATE SET
			status=excluded.status,
			mode=excluded.mode,
			target_harness=excluded.target_harness,
			promotions_root=excluded.promotions_root,
			staged_harness_dir=excluded.staged_harness_dir,
			backup_harness_dir=excluded.backup_harness_dir,
			diff_path=excluded.diff_path,
			always_on_before=excluded.always_on_before,
			always_on_after=excluded.always_on_after,
			after_harness_fp=CASE WHEN excluded.after_harness_fp != '' THEN excluded.after_harness_fp ELSE promotions.after_harness_fp END,
			valid=excluded.valid,
			proposal_json=excluded.proposal_json,
			updated_at=excluded.updated_at`,
		p.ProposalID, p.Status, p.Mode, p.TargetHarness, p.PromotionsRoot,
		p.StagedHarnessDir, p.BackupHarnessDir, p.DiffPath,
		p.AlwaysOnBefore, p.AlwaysOnAfter, p.AfterHarnessFP, boolToInt(p.Valid), p.ProposalJSON,
		p.CreatedAt, p.UpdatedAt,
	)
	return err
}

// ListPromotions returns all PromotionRecords newest-first.
func (s *Store) ListPromotions(ctx context.Context) ([]PromotionRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT proposal_id, status, mode, target_harness, promotions_root,
		       staged_harness_dir, backup_harness_dir, diff_path,
		       always_on_before, always_on_after, after_harness_fp, valid, proposal_json,
		       created_at, updated_at
		FROM promotions
		ORDER BY created_at DESC, proposal_id DESC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []PromotionRecord
	for rows.Next() {
		var p PromotionRecord
		var validInt int
		if err := rows.Scan(
			&p.ProposalID, &p.Status, &p.Mode, &p.TargetHarness, &p.PromotionsRoot,
			&p.StagedHarnessDir, &p.BackupHarnessDir, &p.DiffPath,
			&p.AlwaysOnBefore, &p.AlwaysOnAfter, &p.AfterHarnessFP, &validInt, &p.ProposalJSON,
			&p.CreatedAt, &p.UpdatedAt,
		); err != nil {
			return nil, err
		}
		p.Valid = validInt != 0
		out = append(out, p)
	}
	return out, rows.Err()
}

// UpsertPromotionLedger inserts or ignores a PromotionLedgerRecord by deterministic entry_id.
func (s *Store) UpsertPromotionLedger(ctx context.Context, e PromotionLedgerRecord) error {
	if e.Timestamp == "" {
		e.Timestamp = nowRFC3339()
	}
	if e.EntryID == "" {
		e.EntryID = SHA256Hex([]byte(e.Timestamp + "|" + e.Action + "|" + e.ProposalID))[:16]
	}
	lessonsJSON := "[]"
	if len(e.LessonIDs) > 0 {
		if b, err := json.Marshal(e.LessonIDs); err == nil {
			lessonsJSON = string(b)
		}
	}
	filesJSON := "[]"
	if len(e.ChangedFiles) > 0 {
		if b, err := json.Marshal(e.ChangedFiles); err == nil {
			filesJSON = string(b)
		}
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO promotion_ledger(
			entry_id, timestamp, action, proposal_id, target_harness,
			mode, lesson_ids_json, changed_files_json, always_on_bytes
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(entry_id) DO NOTHING`,
		e.EntryID, e.Timestamp, e.Action, e.ProposalID, e.TargetHarness,
		e.Mode, lessonsJSON, filesJSON, e.AlwaysOnBytes,
	)
	return err
}

// ListPromotionLedger returns ledger entries ordered chronologically.
func (s *Store) ListPromotionLedger(ctx context.Context) ([]PromotionLedgerRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT entry_id, timestamp, action, proposal_id, target_harness,
		       mode, lesson_ids_json, changed_files_json, always_on_bytes
		FROM promotion_ledger
		ORDER BY timestamp ASC, entry_id ASC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []PromotionLedgerRecord
	for rows.Next() {
		var e PromotionLedgerRecord
		var lessonsJSON, filesJSON string
		if err := rows.Scan(
			&e.EntryID, &e.Timestamp, &e.Action, &e.ProposalID, &e.TargetHarness,
			&e.Mode, &lessonsJSON, &filesJSON, &e.AlwaysOnBytes,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(lessonsJSON), &e.LessonIDs)
		_ = json.Unmarshal([]byte(filesJSON), &e.ChangedFiles)
		out = append(out, e)
	}
	return out, rows.Err()
}
