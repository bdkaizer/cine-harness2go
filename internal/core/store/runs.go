package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// RunRecord is the canonical SQLite representation of one Harness² sweep,
// daily-driver work batch, or Gemini VM run.
type RunRecord struct {
	RunID                string   `json:"run_id"`
	Kind                 string   `json:"kind"`   // "run" | "work" | "gemvm"
	Origin               string   `json:"origin"` // "local-adapt" | "local-work" | "gemvm"
	Label                string   `json:"label,omitempty"`
	Path                 string   `json:"path,omitempty"`
	Suite                string   `json:"suite,omitempty"`
	Mode                 string   `json:"mode,omitempty"`
	K                    int      `json:"k,omitempty"`
	Tag                  string   `json:"tag,omitempty"`
	SolverModel          string   `json:"solver_model,omitempty"`
	ProposerModel        string   `json:"proposer_model,omitempty"`
	SelectorModel        string   `json:"selector_model,omitempty"`
	JudgeModel           string   `json:"judge_model,omitempty"`
	LLMJudgeMode         string   `json:"llm_judge_mode,omitempty"`
	LibraryRoot          string   `json:"library_root,omitempty"`
	BaseHarnessFP        string   `json:"base_harness_fp,omitempty"`
	Status               string   `json:"status,omitempty"`
	TasksTotal           int      `json:"tasks_total"`
	TasksGraded          int      `json:"tasks_graded"`
	MeanScorePct         *float64 `json:"mean_score_pct,omitempty"`
	AllPassPct           *float64 `json:"all_pass_pct,omitempty"`
	MeanCovPct           *float64 `json:"mean_cov_pct,omitempty"`
	CIPassCount          int      `json:"ci_pass_count"`
	CITotalCount         int      `json:"ci_total_count"`
	TotalTests           int      `json:"total_tests"`
	TotalProdLOC         int      `json:"total_prod_loc"`
	TotalTestLOC         int      `json:"total_test_loc"`
	TotalStaticBlocking  int      `json:"total_static_blocking,omitempty"`
	TotalLLMBlocking     int      `json:"total_llm_blocking,omitempty"`
	TotalFailFirstRepros int      `json:"total_fail_first_repros,omitempty"`
	DurationSec          float64  `json:"duration_sec"`
	SpendUSD             float64  `json:"spend_usd,omitempty"`
	StartedAt            string   `json:"started_at,omitempty"`
	FinishedAt           string   `json:"finished_at,omitempty"`
	UpdatedAt            string   `json:"updated_at,omitempty"`
	MetaJSON             string   `json:"meta_json,omitempty"`
}

// TaskResultRecord captures per-task verification, coverage, token, and patch telemetry.
type TaskResultRecord struct {
	RunID            string   `json:"run_id"`
	TaskID           string   `json:"task_id"`
	Label            string   `json:"label,omitempty"`
	Domain           string   `json:"domain,omitempty"`
	Repo             string   `json:"repo,omitempty"`
	Branch           string   `json:"branch,omitempty"`
	BaseSHA          string   `json:"base_sha,omitempty"`
	RunDir           string   `json:"run_dir,omitempty"`
	PatchPath        string   `json:"patch_path,omitempty"`
	PatchSHA256      string   `json:"patch_sha256,omitempty"`
	PatchText        string   `json:"patch_text,omitempty"`
	Chosen           bool     `json:"chosen"`
	ChosenIsBase     bool     `json:"chosen_is_base,omitempty"`
	OK               bool     `json:"ok"`
	Graded           bool     `json:"graded"`
	AllPass          bool     `json:"all_pass"`
	NPassed          int      `json:"n_passed"`
	NCriteria        int      `json:"n_criteria"`
	ScorePct         *float64 `json:"score_pct,omitempty"`
	TestPassed       int      `json:"test_passed"`
	TestTotal        int      `json:"test_total"`
	VetOK            *bool    `json:"vet_ok,omitempty"`
	LintOK           *bool    `json:"lint_ok,omitempty"`
	CIOK             *bool    `json:"ci_ok,omitempty"`
	CoveragePct      *float64 `json:"coverage_pct,omitempty"`
	ProdLOC          int      `json:"prod_loc"`
	TestLOC          int      `json:"test_loc"`
	ChangedFiles     []string `json:"changed_files,omitempty"`
	DurationSec      float64  `json:"duration_sec"`
	InputTokens      int      `json:"input_tokens,omitempty"`
	OutputTokens     int      `json:"output_tokens,omitempty"`
	ThinkingTokens   int      `json:"thinking_tokens,omitempty"`
	CacheReadTokens  int      `json:"cache_read_tokens,omitempty"`
	TranscriptPath   string   `json:"transcript_path,omitempty"`
	TranscriptSHA256 string   `json:"transcript_sha256,omitempty"`
	HarnessFP        string   `json:"harness_fp,omitempty"`
	StaticBlocking   int      `json:"static_blocking,omitempty"`
	StaticAdvisory   int      `json:"static_advisory,omitempty"`
	LLMJudgeModel    string   `json:"llm_judge_model,omitempty"`
	LLMJudgeVerdict  string   `json:"llm_judge_verdict,omitempty"`
	LLMBlocking      int      `json:"llm_blocking,omitempty"`
	LLMMinor         int      `json:"llm_minor,omitempty"`
	FailFirstRepros  int      `json:"fail_first_repros,omitempty"`
	JudgeJSON        string   `json:"judge_json,omitempty"`
	Error            string   `json:"error,omitempty"`
	UpdatedAt        string   `json:"updated_at,omitempty"`
}

// RunFilter restricts ListRuns queries.
type RunFilter struct {
	Kind  string
	Suite string
	Limit int
}

// UpsertRun inserts or replaces a RunRecord by run_id.
func (s *Store) UpsertRun(ctx context.Context, r RunRecord) error {
	if strings.TrimSpace(r.RunID) == "" {
		return errors.New("store: run_id is required")
	}
	if r.Kind == "" {
		r.Kind = "work"
	}
	if r.Origin == "" {
		r.Origin = "local-" + r.Kind
	}
	if r.Status == "" {
		r.Status = "ok"
	}
	if r.UpdatedAt == "" {
		r.UpdatedAt = nowRFC3339()
	}
	if r.MetaJSON == "" {
		r.MetaJSON = "{}"
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO runs(
			run_id, kind, origin, label, path, suite, mode, k, tag,
			solver_model, proposer_model, selector_model, judge_model, llm_judge_mode, library_root, base_harness_fp,
			status, tasks_total, tasks_graded, mean_score_pct, all_pass_pct, mean_cov_pct,
			ci_pass_count, ci_total_count, total_tests, total_prod_loc, total_test_loc,
			total_static_blocking, total_llm_blocking, total_fail_first_repros,
			duration_sec, spend_usd, started_at, finished_at, updated_at, meta_json
		) VALUES (
			?, ?, ?, ?, ?, ?, ?, ?, ?,
			?, ?, ?, ?, ?, ?, ?,
			?, ?, ?, ?, ?, ?,
			?, ?, ?, ?, ?,
			?, ?, ?,
			?, ?, ?, ?, ?, ?
		)
		ON CONFLICT(run_id) DO UPDATE SET
			kind=excluded.kind,
			origin=excluded.origin,
			label=excluded.label,
			path=excluded.path,
			suite=excluded.suite,
			mode=excluded.mode,
			k=excluded.k,
			tag=excluded.tag,
			solver_model=excluded.solver_model,
			proposer_model=excluded.proposer_model,
			selector_model=excluded.selector_model,
			judge_model=CASE WHEN excluded.judge_model != '' THEN excluded.judge_model ELSE runs.judge_model END,
			llm_judge_mode=CASE WHEN excluded.llm_judge_mode != '' THEN excluded.llm_judge_mode ELSE runs.llm_judge_mode END,
			library_root=excluded.library_root,
			base_harness_fp=excluded.base_harness_fp,
			status=excluded.status,
			tasks_total=excluded.tasks_total,
			tasks_graded=excluded.tasks_graded,
			mean_score_pct=excluded.mean_score_pct,
			all_pass_pct=excluded.all_pass_pct,
			mean_cov_pct=excluded.mean_cov_pct,
			ci_pass_count=excluded.ci_pass_count,
			ci_total_count=excluded.ci_total_count,
			total_tests=excluded.total_tests,
			total_prod_loc=excluded.total_prod_loc,
			total_test_loc=excluded.total_test_loc,
			total_static_blocking=excluded.total_static_blocking,
			total_llm_blocking=excluded.total_llm_blocking,
			total_fail_first_repros=excluded.total_fail_first_repros,
			duration_sec=excluded.duration_sec,
			spend_usd=excluded.spend_usd,
			started_at=excluded.started_at,
			finished_at=excluded.finished_at,
			updated_at=excluded.updated_at,
			meta_json=excluded.meta_json`,
		r.RunID, r.Kind, r.Origin, r.Label, r.Path, r.Suite, r.Mode, r.K, r.Tag,
		r.SolverModel, r.ProposerModel, r.SelectorModel, r.JudgeModel, r.LLMJudgeMode, r.LibraryRoot, r.BaseHarnessFP,
		r.Status, r.TasksTotal, r.TasksGraded, nullFloatToSQL(r.MeanScorePct), nullFloatToSQL(r.AllPassPct), nullFloatToSQL(r.MeanCovPct),
		r.CIPassCount, r.CITotalCount, r.TotalTests, r.TotalProdLOC, r.TotalTestLOC,
		r.TotalStaticBlocking, r.TotalLLMBlocking, r.TotalFailFirstRepros,
		r.DurationSec, r.SpendUSD, r.StartedAt, r.FinishedAt, r.UpdatedAt, r.MetaJSON,
	)
	return err
}

// UpsertTaskResult inserts or updates a TaskResultRecord.
func (s *Store) UpsertTaskResult(ctx context.Context, t TaskResultRecord) error {
	if strings.TrimSpace(t.RunID) == "" || strings.TrimSpace(t.TaskID) == "" {
		return errors.New("store: run_id and task_id are required")
	}
	if t.UpdatedAt == "" {
		t.UpdatedAt = nowRFC3339()
	}
	if t.PatchText != "" && t.PatchSHA256 == "" {
		t.PatchSHA256 = SHA256Hex([]byte(t.PatchText))
	}
	filesJSON := "[]"
	if len(t.ChangedFiles) > 0 {
		if enc, err := json.Marshal(t.ChangedFiles); err == nil {
			filesJSON = string(enc)
		}
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO task_results(
			run_id, task_id, label, domain, repo, branch, base_sha, run_dir,
			patch_path, patch_sha256, patch_text, chosen, chosen_is_base, ok, graded, all_pass,
			n_passed, n_criteria, score_pct, test_passed, test_total,
			vet_ok, lint_ok, ci_ok, coverage_pct, prod_loc, test_loc, changed_files_json,
			duration_sec, input_tokens, output_tokens, thinking_tokens, cache_read_tokens,
			transcript_path, transcript_sha256, harness_fp,
			static_blocking, static_advisory, llm_judge_model, llm_judge_verdict,
			llm_blocking, llm_minor, fail_first_repros, judge_json,
			error, updated_at
		) VALUES (
			?, ?, ?, ?, ?, ?, ?, ?,
			?, ?, ?, ?, ?, ?, ?, ?,
			?, ?, ?, ?, ?,
			?, ?, ?, ?, ?, ?, ?,
			?, ?, ?, ?, ?,
			?, ?, ?,
			?, ?, ?, ?,
			?, ?, ?, ?,
			?, ?
		)
		ON CONFLICT(run_id, task_id, label) DO UPDATE SET
			domain=excluded.domain,
			repo=excluded.repo,
			branch=excluded.branch,
			base_sha=excluded.base_sha,
			run_dir=excluded.run_dir,
			patch_path=excluded.patch_path,
			patch_sha256=CASE WHEN excluded.patch_sha256 != '' THEN excluded.patch_sha256 ELSE task_results.patch_sha256 END,
			patch_text=CASE WHEN excluded.patch_text != '' THEN excluded.patch_text ELSE task_results.patch_text END,
			chosen=excluded.chosen,
			chosen_is_base=excluded.chosen_is_base,
			ok=excluded.ok,
			graded=excluded.graded,
			all_pass=excluded.all_pass,
			n_passed=excluded.n_passed,
			n_criteria=excluded.n_criteria,
			score_pct=excluded.score_pct,
			test_passed=excluded.test_passed,
			test_total=excluded.test_total,
			vet_ok=excluded.vet_ok,
			lint_ok=excluded.lint_ok,
			ci_ok=excluded.ci_ok,
			coverage_pct=excluded.coverage_pct,
			prod_loc=excluded.prod_loc,
			test_loc=excluded.test_loc,
			changed_files_json=excluded.changed_files_json,
			duration_sec=excluded.duration_sec,
			input_tokens=excluded.input_tokens,
			output_tokens=excluded.output_tokens,
			thinking_tokens=excluded.thinking_tokens,
			cache_read_tokens=excluded.cache_read_tokens,
			transcript_path=CASE WHEN excluded.transcript_path != '' THEN excluded.transcript_path ELSE task_results.transcript_path END,
			transcript_sha256=CASE WHEN excluded.transcript_sha256 != '' THEN excluded.transcript_sha256 ELSE task_results.transcript_sha256 END,
			harness_fp=CASE WHEN excluded.harness_fp != '' THEN excluded.harness_fp ELSE task_results.harness_fp END,
			static_blocking=excluded.static_blocking,
			static_advisory=excluded.static_advisory,
			llm_judge_model=CASE WHEN excluded.llm_judge_model != '' THEN excluded.llm_judge_model ELSE task_results.llm_judge_model END,
			llm_judge_verdict=CASE WHEN excluded.llm_judge_verdict != '' THEN excluded.llm_judge_verdict ELSE task_results.llm_judge_verdict END,
			llm_blocking=CASE WHEN excluded.llm_judge_verdict != '' THEN excluded.llm_blocking ELSE task_results.llm_blocking END,
			llm_minor=CASE WHEN excluded.llm_judge_verdict != '' THEN excluded.llm_minor ELSE task_results.llm_minor END,
			fail_first_repros=CASE WHEN excluded.llm_judge_verdict != '' THEN excluded.fail_first_repros ELSE task_results.fail_first_repros END,
			judge_json=CASE WHEN excluded.judge_json != '' THEN excluded.judge_json ELSE task_results.judge_json END,
			error=excluded.error,
			updated_at=excluded.updated_at`,
		t.RunID, t.TaskID, t.Label, t.Domain, t.Repo, t.Branch, t.BaseSHA, t.RunDir,
		t.PatchPath, t.PatchSHA256, t.PatchText, boolToInt(t.Chosen), boolToInt(t.ChosenIsBase),
		boolToInt(t.OK), boolToInt(t.Graded), boolToInt(t.AllPass),
		t.NPassed, t.NCriteria, nullFloatToSQL(t.ScorePct), t.TestPassed, t.TestTotal,
		nullBoolToSQL(t.VetOK), nullBoolToSQL(t.LintOK), nullBoolToSQL(t.CIOK), nullFloatToSQL(t.CoveragePct),
		t.ProdLOC, t.TestLOC, filesJSON,
		t.DurationSec, t.InputTokens, t.OutputTokens, t.ThinkingTokens, t.CacheReadTokens,
		t.TranscriptPath, t.TranscriptSHA256, t.HarnessFP,
		t.StaticBlocking, t.StaticAdvisory, t.LLMJudgeModel, t.LLMJudgeVerdict,
		t.LLMBlocking, t.LLMMinor, t.FailFirstRepros, t.JudgeJSON,
		t.Error, t.UpdatedAt,
	)
	return err
}

// GetRun returns one RunRecord by run_id, or sql.ErrNoRows if absent.
func (s *Store) GetRun(ctx context.Context, runID string) (RunRecord, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT run_id, kind, origin, label, path, suite, mode, k, tag,
		       solver_model, proposer_model, selector_model, judge_model, llm_judge_mode, library_root, base_harness_fp,
		       status, tasks_total, tasks_graded, mean_score_pct, all_pass_pct, mean_cov_pct,
		       ci_pass_count, ci_total_count, total_tests, total_prod_loc, total_test_loc,
		       total_static_blocking, total_llm_blocking, total_fail_first_repros,
		       duration_sec, spend_usd, started_at, finished_at, updated_at, meta_json
		FROM runs WHERE run_id = ?`, runID)
	return scanRun(row)
}

// ListRuns returns runs ordered newest-first matching filter.
func (s *Store) ListRuns(ctx context.Context, filter RunFilter) ([]RunRecord, error) {
	var conds []string
	var args []any
	if filter.Kind != "" {
		conds = append(conds, "kind = ?")
		args = append(args, filter.Kind)
	}
	if filter.Suite != "" {
		conds = append(conds, "suite = ?")
		args = append(args, filter.Suite)
	}
	q := `SELECT run_id, kind, origin, label, path, suite, mode, k, tag,
		       solver_model, proposer_model, selector_model, judge_model, llm_judge_mode, library_root, base_harness_fp,
		       status, tasks_total, tasks_graded, mean_score_pct, all_pass_pct, mean_cov_pct,
		       ci_pass_count, ci_total_count, total_tests, total_prod_loc, total_test_loc,
		       total_static_blocking, total_llm_blocking, total_fail_first_repros,
		       duration_sec, spend_usd, started_at, finished_at, updated_at, meta_json
		FROM runs`
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	q += " ORDER BY updated_at DESC, run_id ASC"
	if filter.Limit > 0 {
		q += fmt.Sprintf(" LIMIT %d", filter.Limit)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []RunRecord
	for rows.Next() {
		r, sErr := scanRun(rows)
		if sErr != nil {
			return nil, sErr
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListTaskResults returns all task_results belonging to runID ordered by task_id, label.
func (s *Store) ListTaskResults(ctx context.Context, runID string) ([]TaskResultRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT run_id, task_id, label, domain, repo, branch, base_sha, run_dir,
		       patch_path, patch_sha256, patch_text, chosen, chosen_is_base, ok, graded, all_pass,
		       n_passed, n_criteria, score_pct, test_passed, test_total,
		       vet_ok, lint_ok, ci_ok, coverage_pct, prod_loc, test_loc, changed_files_json,
		       duration_sec, input_tokens, output_tokens, thinking_tokens, cache_read_tokens,
		       transcript_path, transcript_sha256, harness_fp,
		       static_blocking, static_advisory, llm_judge_model, llm_judge_verdict,
		       llm_blocking, llm_minor, fail_first_repros, judge_json,
		       error, updated_at
		FROM task_results
		WHERE run_id = ?
		ORDER BY task_id ASC, label ASC`, runID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanTaskResults(rows)
}

func scanTaskResults(rows *sql.Rows) ([]TaskResultRecord, error) {
	var out []TaskResultRecord
	for rows.Next() {
		var t TaskResultRecord
		var chosen, chosenBase, okFlag, graded, allPass int
		var scorePct, covPct sql.NullFloat64
		var vetOK, lintOK, ciOK sql.NullInt64
		var filesJSON string
		if err := rows.Scan(
			&t.RunID, &t.TaskID, &t.Label, &t.Domain, &t.Repo, &t.Branch, &t.BaseSHA, &t.RunDir,
			&t.PatchPath, &t.PatchSHA256, &t.PatchText, &chosen, &chosenBase, &okFlag, &graded, &allPass,
			&t.NPassed, &t.NCriteria, &scorePct, &t.TestPassed, &t.TestTotal,
			&vetOK, &lintOK, &ciOK, &covPct, &t.ProdLOC, &t.TestLOC, &filesJSON,
			&t.DurationSec, &t.InputTokens, &t.OutputTokens, &t.ThinkingTokens, &t.CacheReadTokens,
			&t.TranscriptPath, &t.TranscriptSHA256, &t.HarnessFP,
			&t.StaticBlocking, &t.StaticAdvisory, &t.LLMJudgeModel, &t.LLMJudgeVerdict,
			&t.LLMBlocking, &t.LLMMinor, &t.FailFirstRepros, &t.JudgeJSON,
			&t.Error, &t.UpdatedAt,
		); err != nil {
			return nil, err
		}
		t.Chosen = chosen != 0
		t.ChosenIsBase = chosenBase != 0
		t.OK = okFlag != 0
		t.Graded = graded != 0
		t.AllPass = allPass != 0
		t.ScorePct = sqlToNullFloat(scorePct)
		t.CoveragePct = sqlToNullFloat(covPct)
		t.VetOK = sqlToNullBool(vetOK)
		t.LintOK = sqlToNullBool(lintOK)
		t.CIOK = sqlToNullBool(ciOK)
		if filesJSON != "" && filesJSON != "[]" {
			_ = json.Unmarshal([]byte(filesJSON), &t.ChangedFiles)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanRun(sc rowScanner) (RunRecord, error) {
	var r RunRecord
	var meanScore, allPass, meanCov sql.NullFloat64
	if err := sc.Scan(
		&r.RunID, &r.Kind, &r.Origin, &r.Label, &r.Path, &r.Suite, &r.Mode, &r.K, &r.Tag,
		&r.SolverModel, &r.ProposerModel, &r.SelectorModel, &r.JudgeModel, &r.LLMJudgeMode, &r.LibraryRoot, &r.BaseHarnessFP,
		&r.Status, &r.TasksTotal, &r.TasksGraded, &meanScore, &allPass, &meanCov,
		&r.CIPassCount, &r.CITotalCount, &r.TotalTests, &r.TotalProdLOC, &r.TotalTestLOC,
		&r.TotalStaticBlocking, &r.TotalLLMBlocking, &r.TotalFailFirstRepros,
		&r.DurationSec, &r.SpendUSD, &r.StartedAt, &r.FinishedAt, &r.UpdatedAt, &r.MetaJSON,
	); err != nil {
		return RunRecord{}, err
	}
	r.MeanScorePct = sqlToNullFloat(meanScore)
	r.AllPassPct = sqlToNullFloat(allPass)
	r.MeanCovPct = sqlToNullFloat(meanCov)
	return r, nil
}
