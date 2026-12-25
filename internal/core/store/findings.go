package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// JudgeFindingRecord stores one normalized Layer 2 (static) or Layer 3 (LLM rubric /
// fail-first test) finding in SQLite `judge_findings`.
type JudgeFindingRecord struct {
	FindingID    string `json:"finding_id"`
	RunID        string `json:"run_id"`
	TaskID       string `json:"task_id"`
	Label        string `json:"label,omitempty"`
	Layer        string `json:"layer"`             // "static" | "llm_rubric" | "fail_first"
	Axis         string `json:"axis,omitempty"`    // "spec_completeness" | "concurrency_shutdown" | "security_input_bounds" | "test_edge_coverage" | "static"
	RuleID       string `json:"rule_id,omitempty"` // "AP-01".."AP-05" or "JF-01"
	Severity     string `json:"severity"`          // "blocking" | "minor" | "advisory"
	FilePath     string `json:"file_path,omitempty"`
	LineNum      int    `json:"line_num,omitempty"`
	ReqRef       string `json:"req_ref,omitempty"`
	Title        string `json:"title,omitempty"`
	Detail       string `json:"detail,omitempty"`
	SuggestedFix string `json:"suggested_fix,omitempty"`
	TestName     string `json:"test_name,omitempty"`
	TestStatus   string `json:"test_status,omitempty"` // "failed_repro" | "passed_no_repro" | "compile_error" | "timeout" | "not_run"
	TestCode     string `json:"test_code,omitempty"`
	TestOutput   string `json:"test_output,omitempty"`
	CreatedAt    string `json:"created_at,omitempty"`
}

// FindingFilter restricts ListFindings queries.
type FindingFilter struct {
	RunID      string
	TaskID     string
	Layer      string
	Severity   string
	TestStatus string
	Limit      int
}

// DeterministicFindingID computes a stable finding primary key for idempotent upserts.
func DeterministicFindingID(f JudgeFindingRecord) string {
	raw := fmt.Sprintf("%s|%s|%s|%s|%s|%s|%d|%s|%s",
		f.RunID, f.TaskID, f.Label, f.Layer, f.RuleID, f.FilePath, f.LineNum, f.TestName, f.Title)
	return "jf-" + SHA256Hex([]byte(raw))[:16]
}

// ReplaceTaskFindings replaces all judge_findings rows for (runID, taskID, label)
// transactionally so re-judging a task leaves no stale findings behind.
func (s *Store) ReplaceTaskFindings(ctx context.Context, runID, taskID, label string, findings []JudgeFindingRecord) error {
	if strings.TrimSpace(runID) == "" || strings.TrimSpace(taskID) == "" {
		return errors.New("store: run_id and task_id are required for judge findings")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	if _, err := tx.ExecContext(ctx,
		`DELETE FROM judge_findings WHERE run_id = ? AND task_id = ? AND label = ?`,
		runID, taskID, label,
	); err != nil {
		return err
	}

	now := nowRFC3339()
	for _, f := range findings {
		f.RunID = runID
		f.TaskID = taskID
		f.Label = label
		if strings.TrimSpace(f.FindingID) == "" {
			f.FindingID = DeterministicFindingID(f)
		}
		if strings.TrimSpace(f.CreatedAt) == "" {
			f.CreatedAt = now
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT OR REPLACE INTO judge_findings(
				finding_id, run_id, task_id, label, layer, axis, rule_id, severity,
				file_path, line_num, req_ref, title, detail, suggested_fix,
				test_name, test_status, test_code, test_output, created_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			f.FindingID, f.RunID, f.TaskID, f.Label, f.Layer, f.Axis, f.RuleID, f.Severity,
			f.FilePath, f.LineNum, f.ReqRef, f.Title, f.Detail, f.SuggestedFix,
			f.TestName, f.TestStatus, f.TestCode, f.TestOutput, f.CreatedAt,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ListFindings returns judge_findings matching filter ordered by severity, layer, file, line.
func (s *Store) ListFindings(ctx context.Context, filter FindingFilter) ([]JudgeFindingRecord, error) {
	var conds []string
	var args []any
	if v := strings.TrimSpace(filter.RunID); v != "" {
		conds = append(conds, "run_id = ?")
		args = append(args, v)
	}
	if v := strings.TrimSpace(filter.TaskID); v != "" {
		conds = append(conds, "task_id = ?")
		args = append(args, v)
	}
	if v := strings.TrimSpace(filter.Layer); v != "" {
		conds = append(conds, "layer = ?")
		args = append(args, v)
	}
	if v := strings.TrimSpace(filter.Severity); v != "" {
		conds = append(conds, "severity = ?")
		args = append(args, v)
	}
	if v := strings.TrimSpace(filter.TestStatus); v != "" {
		conds = append(conds, "test_status = ?")
		args = append(args, v)
	}
	q := `SELECT finding_id, run_id, task_id, label, layer, axis, rule_id, severity,
	             file_path, line_num, req_ref, title, detail, suggested_fix,
	             test_name, test_status, test_code, test_output, created_at
	      FROM judge_findings`
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	q += ` ORDER BY
	       CASE severity WHEN 'blocking' THEN 0 WHEN 'minor' THEN 1 ELSE 2 END,
	       CASE layer WHEN 'fail_first' THEN 0 WHEN 'llm_rubric' THEN 1 ELSE 2 END,
	       task_id ASC, file_path ASC, line_num ASC, rule_id ASC`
	if filter.Limit > 0 {
		q += fmt.Sprintf(" LIMIT %d", filter.Limit)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []JudgeFindingRecord
	for rows.Next() {
		var f JudgeFindingRecord
		if err := rows.Scan(
			&f.FindingID, &f.RunID, &f.TaskID, &f.Label, &f.Layer, &f.Axis, &f.RuleID, &f.Severity,
			&f.FilePath, &f.LineNum, &f.ReqRef, &f.Title, &f.Detail, &f.SuggestedFix,
			&f.TestName, &f.TestStatus, &f.TestCode, &f.TestOutput, &f.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}
