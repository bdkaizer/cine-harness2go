package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// ComponentUsageRecord tracks one harness component activation inside a task rollout.
type ComponentUsageRecord struct {
	RunID         string `json:"run_id"`
	TaskID        string `json:"task_id"`
	Label         string `json:"label,omitempty"`
	ComponentPath string `json:"component_path"`
	Kind          string `json:"kind"` // "skill" | "script" | "subagent" | "hook"
	CallCount     int    `json:"call_count"`
	FirstStep     int    `json:"first_step,omitempty"`
	HarnessFP     string `json:"harness_fp,omitempty"`
	Source        string `json:"source,omitempty"`
	RecordedAt    string `json:"recorded_at,omitempty"`
}

// LessonUsageRecord attributes a task rollout to an originating lesson_id via either
// an activated promoted component or an embedded Gemini VM brief lesson.
type LessonUsageRecord struct {
	RunID         string `json:"run_id"`
	TaskID        string `json:"task_id"`
	Label         string `json:"label,omitempty"`
	LessonID      string `json:"lesson_id"`
	ProposalID    string `json:"proposal_id,omitempty"`
	ComponentPath string `json:"component_path,omitempty"`
	UsageKind     string `json:"usage_kind"` // "activated_component" | "gemvm_brief"
	CallCount     int    `json:"call_count"`
	RecordedAt    string `json:"recorded_at,omitempty"`
}

// UsageFilter restricts ListComponentUsage / ListLessonUsage queries.
type UsageFilter struct {
	RunID         string
	TaskID        string
	ComponentPath string
	Kind          string
	LessonID      string
	Since         string
}

// ReplaceTaskComponentUsage replaces all component_usage rows for (runID, taskID, label).
func (s *Store) ReplaceTaskComponentUsage(ctx context.Context, runID, taskID, label string, recs []ComponentUsageRecord) error {
	if strings.TrimSpace(runID) == "" || strings.TrimSpace(taskID) == "" {
		return errors.New("store: run_id and task_id are required for component_usage")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx,
		`DELETE FROM component_usage WHERE run_id = ? AND task_id = ? AND label = ?`,
		runID, taskID, label,
	); err != nil {
		return err
	}
	now := nowRFC3339()
	for _, r := range recs {
		if strings.TrimSpace(r.ComponentPath) == "" {
			continue
		}
		if r.CallCount <= 0 {
			r.CallCount = 1
		}
		if r.Source == "" {
			r.Source = "transcript"
		}
		if r.RecordedAt == "" {
			r.RecordedAt = now
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT OR REPLACE INTO component_usage(
				run_id, task_id, label, component_path, kind,
				call_count, first_step, harness_fp, source, recorded_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			runID, taskID, label, r.ComponentPath, r.Kind,
			r.CallCount, r.FirstStep, r.HarnessFP, r.Source, r.RecordedAt,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ReplaceTaskLessonUsage replaces all lesson_usage rows for (runID, taskID, label) matching usageKind
// (or all kinds when usageKind is empty).
func (s *Store) ReplaceTaskLessonUsage(ctx context.Context, runID, taskID, label, usageKind string, recs []LessonUsageRecord) error {
	if strings.TrimSpace(runID) == "" || strings.TrimSpace(taskID) == "" {
		return errors.New("store: run_id and task_id are required for lesson_usage")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if strings.TrimSpace(usageKind) != "" {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM lesson_usage WHERE run_id = ? AND task_id = ? AND label = ? AND usage_kind = ?`,
			runID, taskID, label, usageKind,
		); err != nil {
			return err
		}
	} else {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM lesson_usage WHERE run_id = ? AND task_id = ? AND label = ?`,
			runID, taskID, label,
		); err != nil {
			return err
		}
	}

	now := nowRFC3339()
	for _, r := range recs {
		if strings.TrimSpace(r.LessonID) == "" {
			continue
		}
		uk := r.UsageKind
		if uk == "" {
			uk = usageKind
		}
		if uk == "" {
			uk = "activated_component"
		}
		if r.CallCount <= 0 {
			r.CallCount = 1
		}
		if r.RecordedAt == "" {
			r.RecordedAt = now
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT OR REPLACE INTO lesson_usage(
				run_id, task_id, label, lesson_id, proposal_id,
				component_path, usage_kind, call_count, recorded_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			runID, taskID, label, r.LessonID, r.ProposalID,
			r.ComponentPath, uk, r.CallCount, r.RecordedAt,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ListComponentUsage returns component_usage rows matching filter.
func (s *Store) ListComponentUsage(ctx context.Context, filter UsageFilter) ([]ComponentUsageRecord, error) {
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
	if v := strings.TrimSpace(filter.ComponentPath); v != "" {
		conds = append(conds, "component_path = ?")
		args = append(args, v)
	}
	if v := strings.TrimSpace(filter.Kind); v != "" {
		conds = append(conds, "kind = ?")
		args = append(args, v)
	}
	if v := strings.TrimSpace(filter.Since); v != "" {
		conds = append(conds, "recorded_at >= ?")
		args = append(args, v)
	}
	q := `SELECT run_id, task_id, label, component_path, kind, call_count, first_step, harness_fp, source, recorded_at FROM component_usage`
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	q += " ORDER BY recorded_at DESC, run_id ASC, task_id ASC, component_path ASC"
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []ComponentUsageRecord
	for rows.Next() {
		var r ComponentUsageRecord
		if err := rows.Scan(&r.RunID, &r.TaskID, &r.Label, &r.ComponentPath, &r.Kind, &r.CallCount, &r.FirstStep, &r.HarnessFP, &r.Source, &r.RecordedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListLessonUsage returns lesson_usage rows matching filter.
func (s *Store) ListLessonUsage(ctx context.Context, filter UsageFilter) ([]LessonUsageRecord, error) {
	var conds []string
	var args []any
	if v := strings.TrimSpace(filter.RunID); v != "" {
		conds = append(conds, "run_id = ?")
		args = append(args, v)
	}
	if v := strings.TrimSpace(filter.LessonID); v != "" {
		conds = append(conds, "lesson_id = ?")
		args = append(args, v)
	}
	if v := strings.TrimSpace(filter.ComponentPath); v != "" {
		conds = append(conds, "component_path = ?")
		args = append(args, v)
	}
	if v := strings.TrimSpace(filter.Since); v != "" {
		conds = append(conds, "recorded_at >= ?")
		args = append(args, v)
	}
	q := `SELECT run_id, task_id, label, lesson_id, proposal_id, component_path, usage_kind, call_count, recorded_at FROM lesson_usage`
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	q += " ORDER BY recorded_at DESC, lesson_id ASC, run_id ASC, task_id ASC"
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []LessonUsageRecord
	for rows.Next() {
		var r LessonUsageRecord
		if err := rows.Scan(&r.RunID, &r.TaskID, &r.Label, &r.LessonID, &r.ProposalID, &r.ComponentPath, &r.UsageKind, &r.CallCount, &r.RecordedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListAllTaskResults returns all task_results rows across all runs (optionally filtered by since timestamp).
func (s *Store) ListAllTaskResults(ctx context.Context, since string) ([]TaskResultRecord, error) {
	q := `
		SELECT run_id, task_id, label, domain, repo, branch, base_sha, run_dir,
		       patch_path, patch_sha256, '', chosen, chosen_is_base, ok, graded, all_pass,
		       n_passed, n_criteria, score_pct, test_passed, test_total,
		       vet_ok, lint_ok, ci_ok, coverage_pct, prod_loc, test_loc, changed_files_json,
		       duration_sec, input_tokens, output_tokens, thinking_tokens, cache_read_tokens,
		       transcript_path, transcript_sha256, harness_fp,
		       static_blocking, static_advisory, llm_judge_model, llm_judge_verdict,
		       llm_blocking, llm_minor, fail_first_repros, judge_json,
		       error, updated_at
		FROM task_results`
	var args []any
	if strings.TrimSpace(since) != "" {
		q += " WHERE updated_at >= ?"
		args = append(args, strings.TrimSpace(since))
	}
	q += " ORDER BY updated_at ASC, run_id ASC, task_id ASC"
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list all task results: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return scanTaskResults(rows)
}

// ListAllLessons returns all LessonRecords ordered newest-first.
func (s *Store) ListAllLessons(ctx context.Context) ([]LessonRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT lesson_id, suite, library_root, mode, domain, source_run, source_task, task_slug,
		       adopted_label, component, verdict, confidence, confidence_level,
		       cue, lesson, evidence, edits_json, judge_score_json, modified_files_json,
		       harness_dir, experience_path, why, components_summary, promoted_proposal_id,
		       created_at, updated_at
		FROM lessons
		ORDER BY updated_at DESC, lesson_id ASC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []LessonRecord
	for rows.Next() {
		var l LessonRecord
		if err := rows.Scan(
			&l.LessonID, &l.Suite, &l.LibraryRoot, &l.Mode, &l.Domain, &l.SourceRun, &l.SourceTask, &l.TaskSlug,
			&l.AdoptedLabel, &l.Component, &l.Verdict, &l.Confidence, &l.ConfidenceLevel,
			&l.Cue, &l.Lesson, &l.Evidence, &l.EditsJSON, &l.JudgeScoreJSON, &l.ModifiedFilesJSON,
			&l.HarnessDir, &l.ExperiencePath, &l.Why, &l.ComponentsSummary, &l.PromotedProposalID,
			&l.CreatedAt, &l.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}
