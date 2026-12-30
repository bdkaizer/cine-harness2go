package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
)

// CrossCheckRecord stores one multi-pass review cross-check run in `review_crosschecks`.
type CrossCheckRecord struct {
	CheckID          string                    `json:"check_id"`
	Repo             string                    `json:"repo"`
	Branch           string                    `json:"branch"`
	BaseSHA          string                    `json:"base_sha,omitempty"`
	LandedSHA        string                    `json:"landed_sha,omitempty"`
	PRURL            string                    `json:"pr_url,omitempty"`
	Workflow         string                    `json:"workflow"` // "interactive_build" | "fast_flow_review" | "gemvm_review" | "h2go_ab_audit"
	LinkedRunID      string                    `json:"linked_run_id,omitempty"`
	CIPassedBeforeP2 bool                      `json:"ci_passed_before_p2"`
	PassesRun        int                       `json:"passes_run"`
	EarlyTerminated  bool                      `json:"early_terminated"`
	Pass2Blocking    int                       `json:"pass2_blocking"`
	Pass2Minor       int                       `json:"pass2_minor"`
	Pass3Blocking    int                       `json:"pass3_blocking"`
	Pass3Minor       int                       `json:"pass3_minor"`
	FalsePositives   int                       `json:"false_positives"`
	FixedCount       int                       `json:"fixed_count"`
	DeferredCount    int                       `json:"deferred_count"`
	ReviewerModels   string                    `json:"reviewer_models,omitempty"`
	SubagentIDs      []string                  `json:"subagent_ids,omitempty"`
	ParentConvID     string                    `json:"parent_conv_id,omitempty"`
	InputTokens      int                       `json:"input_tokens"`
	OutputTokens     int                       `json:"output_tokens"`
	CacheReadTokens  int                       `json:"cache_read_tokens"`
	ToolCalls        int                       `json:"tool_calls"`
	DurationSec      float64                   `json:"duration_sec"`
	EstCostUSD       float64                   `json:"est_cost_usd"`
	Outcome          string                    `json:"outcome"` // "clean_pass2" | "caught_and_fixed" | "escalated" | "post_merge_escape"
	Notes            string                    `json:"notes,omitempty"`
	CreatedAt        string                    `json:"created_at,omitempty"`
	UpdatedAt        string                    `json:"updated_at,omitempty"`
	Findings         []CrossCheckFindingRecord `json:"findings,omitempty"`
}

// CrossCheckFindingRecord stores one classified defect from a Pass 2/3 review
// cross-check in `review_crosscheck_findings`, including its `h2go_gap` tag.
type CrossCheckFindingRecord struct {
	FindingID      string `json:"finding_id"`
	CheckID        string `json:"check_id"`
	PassNum        int    `json:"pass_num"`
	Severity       string `json:"severity"`    // "blocking" | "minor" | "nit"
	Disposition    string `json:"disposition"` // "fixed" | "deferred" | "false_positive"
	Axis           string `json:"axis"`
	FilePath       string `json:"file_path,omitempty"`
	LineNum        int    `json:"line_num,omitempty"`
	Title          string `json:"title"`
	Detail         string `json:"detail,omitempty"`
	H2GoGap        string `json:"h2go_gap"` // "would_catch_layer3_fail_first" | "gap_ci_env" | "gap_layer2_ast" | "gap_layer3_rubric" | "gap_harness_skill" | "out_of_scope" | "unclassified"
	RemediationRef string `json:"remediation_ref,omitempty"`
	CreatedAt      string `json:"created_at,omitempty"`
}

// CrossCheckFilter restricts ListCrossChecks and CrossCheckStats queries.
type CrossCheckFilter struct {
	Repo            string
	Branch          string
	Workflow        string
	Outcome         string
	IncludeFindings bool
	Limit           int
}

// CrossCheckStats summarizes empirical ROI across recorded multi-pass review cross-checks.
type CrossCheckStats struct {
	TotalChecks             int            `json:"total_checks"`
	CIPassedBeforeP2Count   int            `json:"ci_passed_before_p2_count"`
	EarlyTerminatedCount    int            `json:"early_terminated_count"`
	EarlyTerminationPct     float64        `json:"early_termination_pct"`
	ChecksWithBlockingCatch int            `json:"checks_with_blocking_catch"`
	BlockingCatchRatePct    float64        `json:"blocking_catch_rate_pct"`
	ChecksWithAnyCatch      int            `json:"checks_with_any_catch"`
	AnyCatchRatePct         float64        `json:"any_catch_rate_pct"`
	TotalBlockingCaught     int            `json:"total_blocking_caught"`
	TotalMinorCaught        int            `json:"total_minor_caught"`
	TotalFalsePositives     int            `json:"total_false_positives"`
	TotalFixed              int            `json:"total_fixed"`
	TotalDeferred           int            `json:"total_deferred"`
	PrecisionPct            float64        `json:"precision_pct"`
	TotalInputTokens        int            `json:"total_input_tokens"`
	TotalOutputTokens       int            `json:"total_output_tokens"`
	TotalCacheReadTokens    int            `json:"total_cache_read_tokens"`
	TotalToolCalls          int            `json:"total_tool_calls"`
	TotalDurationSec        float64        `json:"total_duration_sec"`
	TotalEstCostUSD         float64        `json:"total_est_cost_usd"`
	MeanTokensPerCheck      int            `json:"mean_tokens_per_check"`
	MeanDurationSec         float64        `json:"mean_duration_sec"`
	TokensPerBlockingCatch  int            `json:"tokens_per_blocking_catch"`
	CostUSDPerBlockingCatch float64        `json:"cost_usd_per_blocking_catch"`
	ByWorkflow              map[string]int `json:"by_workflow"`
	OpenGapsByCategory      map[string]int `json:"open_gaps_by_category"`
}

// CrossCheckGapSummary groups post-CI defects by `h2go_gap` category.
type CrossCheckGapSummary struct {
	H2GoGap       string                    `json:"h2go_gap"`
	TotalCount    int                       `json:"total_count"`
	OpenCount     int                       `json:"open_count"`
	BlockingCount int                       `json:"blocking_count"`
	MinorCount    int                       `json:"minor_count"`
	Findings      []CrossCheckFindingRecord `json:"findings,omitempty"`
}

// DeterministicCrossCheckID computes a stable `xc-<sha16>` key from `(repo, branch, baseSHA)`.
func DeterministicCrossCheckID(repo, branch, baseSHA string) string {
	raw := strings.TrimSpace(repo) + "|" + strings.TrimSpace(branch) + "|" + strings.TrimSpace(baseSHA)
	return "xc-" + SHA256Hex([]byte(raw))[:16]
}

// DeterministicCrossCheckFindingID computes a stable `xcf-<sha16>` primary key.
func DeterministicCrossCheckFindingID(f CrossCheckFindingRecord) string {
	raw := fmt.Sprintf("%s|%d|%s|%s|%s|%d|%s",
		f.CheckID, f.PassNum, f.Severity, f.Axis, f.FilePath, f.LineNum, f.Title)
	return "xcf-" + SHA256Hex([]byte(raw))[:16]
}

func normalizeCrossCheckOutcome(r CrossCheckRecord) string {
	if out := strings.TrimSpace(r.Outcome); out != "" {
		return out
	}
	if r.Pass3Blocking > 0 {
		return "escalated"
	}
	if r.Pass2Blocking > 0 || r.Pass2Minor > 0 || r.Pass3Minor > 0 {
		return "caught_and_fixed"
	}
	return "clean_pass2"
}

// UpsertCrossCheck inserts or updates a `review_crosschecks` row and (when
// `rec.Findings` is non-nil) transactionally replaces its `review_crosscheck_findings`.
func (s *Store) UpsertCrossCheck(ctx context.Context, rec CrossCheckRecord) (CrossCheckRecord, error) {
	rec.Repo = strings.TrimSpace(rec.Repo)
	rec.Branch = strings.TrimSpace(rec.Branch)
	if rec.Repo == "" || rec.Branch == "" {
		return rec, errors.New("store: repo and branch are required for review_crosschecks")
	}
	if strings.TrimSpace(rec.CheckID) == "" {
		rec.CheckID = DeterministicCrossCheckID(rec.Repo, rec.Branch, rec.BaseSHA)
	}
	if strings.TrimSpace(rec.Workflow) == "" {
		rec.Workflow = "interactive_build"
	}
	if rec.PassesRun <= 0 {
		if rec.Pass2Blocking > 0 || rec.Pass3Blocking > 0 || rec.Pass3Minor > 0 {
			rec.PassesRun = 3
		} else {
			rec.PassesRun = 2
		}
	}
	rec.Pass2Blocking = max(0, rec.Pass2Blocking)
	rec.Pass2Minor = max(0, rec.Pass2Minor)
	rec.Pass3Blocking = max(0, rec.Pass3Blocking)
	rec.Pass3Minor = max(0, rec.Pass3Minor)
	rec.FalsePositives = max(0, rec.FalsePositives)
	rec.FixedCount = max(0, rec.FixedCount)
	rec.DeferredCount = max(0, rec.DeferredCount)
	rec.InputTokens = max(0, rec.InputTokens)
	rec.OutputTokens = max(0, rec.OutputTokens)
	rec.CacheReadTokens = max(0, rec.CacheReadTokens)
	rec.ToolCalls = max(0, rec.ToolCalls)
	rec.Outcome = normalizeCrossCheckOutcome(rec)
	if math.IsNaN(rec.DurationSec) || math.IsInf(rec.DurationSec, 0) || rec.DurationSec < 0 {
		rec.DurationSec = 0
	}
	if math.IsNaN(rec.EstCostUSD) || math.IsInf(rec.EstCostUSD, 0) || rec.EstCostUSD < 0 {
		rec.EstCostUSD = 0
	}

	now := nowRFC3339()
	if strings.TrimSpace(rec.CreatedAt) == "" {
		rec.CreatedAt = now
	}
	rec.UpdatedAt = now

	subIDs := rec.SubagentIDs
	if subIDs == nil {
		subIDs = []string{}
	}
	subJSON, err := json.Marshal(subIDs)
	if err != nil {
		return rec, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return rec, err
	}
	defer func() { _ = tx.Rollback() }()

	// Preserve original created_at and landed_sha/pr_url on re-upsert unless explicitly set.
	var prevCreated, prevLanded, prevPR string
	if qErr := tx.QueryRowContext(ctx,
		`SELECT created_at, landed_sha, pr_url FROM review_crosschecks WHERE check_id = ?`,
		rec.CheckID,
	).Scan(&prevCreated, &prevLanded, &prevPR); qErr == nil {
		if prevCreated != "" {
			rec.CreatedAt = prevCreated
		}
		if rec.LandedSHA == "" && prevLanded != "" {
			rec.LandedSHA = prevLanded
		}
		if rec.PRURL == "" && prevPR != "" {
			rec.PRURL = prevPR
		}
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO review_crosschecks(
			check_id, repo, branch, base_sha, landed_sha, pr_url, workflow, linked_run_id,
			ci_passed_before_p2, passes_run, early_terminated,
			pass2_blocking, pass2_minor, pass3_blocking, pass3_minor,
			false_positives, fixed_count, deferred_count,
			reviewer_models, subagent_ids_json, parent_conv_id,
			input_tokens, output_tokens, cache_read_tokens, tool_calls,
			duration_sec, est_cost_usd, outcome, notes, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(check_id) DO UPDATE SET
			repo                = excluded.repo,
			branch              = excluded.branch,
			base_sha            = excluded.base_sha,
			landed_sha          = excluded.landed_sha,
			pr_url              = excluded.pr_url,
			workflow            = excluded.workflow,
			linked_run_id       = excluded.linked_run_id,
			ci_passed_before_p2 = excluded.ci_passed_before_p2,
			passes_run          = excluded.passes_run,
			early_terminated    = excluded.early_terminated,
			pass2_blocking      = excluded.pass2_blocking,
			pass2_minor         = excluded.pass2_minor,
			pass3_blocking      = excluded.pass3_blocking,
			pass3_minor         = excluded.pass3_minor,
			false_positives     = excluded.false_positives,
			fixed_count         = excluded.fixed_count,
			deferred_count      = excluded.deferred_count,
			reviewer_models     = excluded.reviewer_models,
			subagent_ids_json   = excluded.subagent_ids_json,
			parent_conv_id      = excluded.parent_conv_id,
			input_tokens        = excluded.input_tokens,
			output_tokens       = excluded.output_tokens,
			cache_read_tokens   = excluded.cache_read_tokens,
			tool_calls          = excluded.tool_calls,
			duration_sec        = excluded.duration_sec,
			est_cost_usd        = excluded.est_cost_usd,
			outcome             = excluded.outcome,
			notes               = excluded.notes,
			updated_at          = excluded.updated_at`,
		rec.CheckID, rec.Repo, rec.Branch, rec.BaseSHA, rec.LandedSHA, rec.PRURL,
		rec.Workflow, rec.LinkedRunID,
		boolToInt(rec.CIPassedBeforeP2), rec.PassesRun, boolToInt(rec.EarlyTerminated),
		rec.Pass2Blocking, rec.Pass2Minor, rec.Pass3Blocking, rec.Pass3Minor,
		rec.FalsePositives, rec.FixedCount, rec.DeferredCount,
		rec.ReviewerModels, string(subJSON), rec.ParentConvID,
		rec.InputTokens, rec.OutputTokens, rec.CacheReadTokens, rec.ToolCalls,
		rec.DurationSec, rec.EstCostUSD, rec.Outcome, rec.Notes,
		rec.CreatedAt, rec.UpdatedAt,
	); err != nil {
		return rec, err
	}

	if rec.Findings != nil {
		// Preserve any existing remediation_ref values keyed by finding_id before replacing.
		prevRefs := map[string]string{}
		refRows, rErr := tx.QueryContext(ctx,
			`SELECT finding_id, remediation_ref FROM review_crosscheck_findings WHERE check_id = ? AND remediation_ref != ''`,
			rec.CheckID,
		)
		if rErr == nil {
			for refRows.Next() {
				var fid, rref string
				if refRows.Scan(&fid, &rref) == nil && fid != "" && rref != "" {
					prevRefs[fid] = rref
				}
			}
			_ = refRows.Close()
		}

		if _, err := tx.ExecContext(ctx, `DELETE FROM review_crosscheck_findings WHERE check_id = ?`, rec.CheckID); err != nil {
			return rec, err
		}
		normFindings := make([]CrossCheckFindingRecord, 0, len(rec.Findings))
		for _, f := range rec.Findings {
			f.CheckID = rec.CheckID
			if f.PassNum <= 0 {
				f.PassNum = 2
			}
			f.Severity = strings.ToLower(strings.TrimSpace(f.Severity))
			if f.Severity == "" {
				f.Severity = "minor"
			}
			f.Disposition = strings.ToLower(strings.TrimSpace(f.Disposition))
			if f.Disposition == "" {
				f.Disposition = "fixed"
			}
			f.Axis = strings.TrimSpace(f.Axis)
			if f.Axis == "" {
				f.Axis = "spec_completeness"
			}
			f.H2GoGap = strings.TrimSpace(f.H2GoGap)
			if f.H2GoGap == "" {
				f.H2GoGap = "unclassified"
			}
			if strings.TrimSpace(f.FindingID) == "" {
				f.FindingID = DeterministicCrossCheckFindingID(f)
			}
			if strings.TrimSpace(f.RemediationRef) == "" {
				if prev, ok := prevRefs[f.FindingID]; ok {
					f.RemediationRef = prev
				}
			}
			if strings.TrimSpace(f.CreatedAt) == "" {
				f.CreatedAt = now
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO review_crosscheck_findings(
					finding_id, check_id, pass_num, severity, disposition, axis,
					file_path, line_num, title, detail, h2go_gap, remediation_ref, created_at
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT(finding_id) DO UPDATE SET
					pass_num        = excluded.pass_num,
					severity        = excluded.severity,
					disposition     = excluded.disposition,
					axis            = excluded.axis,
					file_path       = excluded.file_path,
					line_num        = excluded.line_num,
					title           = excluded.title,
					detail          = excluded.detail,
					h2go_gap        = excluded.h2go_gap,
					remediation_ref = CASE WHEN excluded.remediation_ref != '' THEN excluded.remediation_ref ELSE review_crosscheck_findings.remediation_ref END`,
				f.FindingID, f.CheckID, f.PassNum, f.Severity, f.Disposition, f.Axis,
				f.FilePath, f.LineNum, f.Title, f.Detail, f.H2GoGap, f.RemediationRef, f.CreatedAt,
			); err != nil {
				return rec, err
			}
			normFindings = append(normFindings, f)
		}
		rec.Findings = normFindings
	}

	if err := tx.Commit(); err != nil {
		return rec, err
	}
	return rec, nil
}

// StampCrossCheckLanded updates unlanded `review_crosschecks` rows matching
// `(repo, branch)` (or `checkID` when non-empty) with `landed_sha` and `pr_url`,
// returning the number of rows updated.
func (s *Store) StampCrossCheckLanded(ctx context.Context, checkID, repo, branch, landedSHA, prURL string) (int, error) {
	now := nowRFC3339()
	if strings.TrimSpace(checkID) != "" {
		res, err := s.db.ExecContext(ctx, `
			UPDATE review_crosschecks
			   SET landed_sha = CASE WHEN ? != '' THEN ? ELSE landed_sha END,
			       pr_url     = CASE WHEN ? != '' THEN ? ELSE pr_url END,
			       updated_at = ?
			 WHERE check_id = ?`,
			strings.TrimSpace(landedSHA), strings.TrimSpace(landedSHA),
			strings.TrimSpace(prURL), strings.TrimSpace(prURL),
			now, strings.TrimSpace(checkID),
		)
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		return int(n), nil
	}
	if strings.TrimSpace(repo) == "" || strings.TrimSpace(branch) == "" {
		return 0, errors.New("store: check_id or (repo, branch) required to stamp landed cross-check")
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE review_crosschecks
		   SET landed_sha = CASE WHEN ? != '' THEN ? ELSE landed_sha END,
		       pr_url     = CASE WHEN ? != '' THEN ? ELSE pr_url END,
		       updated_at = ?
		 WHERE repo = ? AND branch = ? AND (landed_sha = '' OR pr_url = '')`,
		strings.TrimSpace(landedSHA), strings.TrimSpace(landedSHA),
		strings.TrimSpace(prURL), strings.TrimSpace(prURL),
		now, strings.TrimSpace(repo), strings.TrimSpace(branch),
	)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// ResolveCrossCheckGap sets `remediation_ref` on a finding (e.g. `AP-06` or PR `#36`).
func (s *Store) ResolveCrossCheckGap(ctx context.Context, findingID, remediationRef string) error {
	if strings.TrimSpace(findingID) == "" || strings.TrimSpace(remediationRef) == "" {
		return errors.New("store: finding_id and remediation_ref are required")
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE review_crosscheck_findings SET remediation_ref = ? WHERE finding_id = ?`,
		strings.TrimSpace(remediationRef), strings.TrimSpace(findingID),
	)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// ListCrossChecks returns recorded cross-check rows ordered newest-first.
func (s *Store) ListCrossChecks(ctx context.Context, filter CrossCheckFilter) ([]CrossCheckRecord, error) {
	conds, args := buildCrossCheckWhere(filter)
	q := `SELECT check_id, repo, branch, base_sha, landed_sha, pr_url, workflow, linked_run_id,
	             ci_passed_before_p2, passes_run, early_terminated,
	             pass2_blocking, pass2_minor, pass3_blocking, pass3_minor,
	             false_positives, fixed_count, deferred_count,
	             reviewer_models, subagent_ids_json, parent_conv_id,
	             input_tokens, output_tokens, cache_read_tokens, tool_calls,
	             duration_sec, est_cost_usd, outcome, notes, created_at, updated_at
	        FROM review_crosschecks`
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	q += " ORDER BY created_at DESC, check_id DESC"
	if filter.Limit > 0 {
		q += fmt.Sprintf(" LIMIT %d", filter.Limit)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []CrossCheckRecord
	for rows.Next() {
		var r CrossCheckRecord
		var ciInt, earlyInt int
		var subJSON string
		if err := rows.Scan(
			&r.CheckID, &r.Repo, &r.Branch, &r.BaseSHA, &r.LandedSHA, &r.PRURL, &r.Workflow, &r.LinkedRunID,
			&ciInt, &r.PassesRun, &earlyInt,
			&r.Pass2Blocking, &r.Pass2Minor, &r.Pass3Blocking, &r.Pass3Minor,
			&r.FalsePositives, &r.FixedCount, &r.DeferredCount,
			&r.ReviewerModels, &subJSON, &r.ParentConvID,
			&r.InputTokens, &r.OutputTokens, &r.CacheReadTokens, &r.ToolCalls,
			&r.DurationSec, &r.EstCostUSD, &r.Outcome, &r.Notes, &r.CreatedAt, &r.UpdatedAt,
		); err != nil {
			return nil, err
		}
		r.CIPassedBeforeP2 = ciInt != 0
		r.EarlyTerminated = earlyInt != 0
		_ = json.Unmarshal([]byte(subJSON), &r.SubagentIDs)
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if filter.IncludeFindings && len(out) > 0 {
		for i := range out {
			finds, fErr := s.ListCrossCheckFindings(ctx, out[i].CheckID, "", false)
			if fErr != nil {
				return nil, fErr
			}
			out[i].Findings = finds
		}
	}
	return out, nil
}

// ListCrossCheckFindings returns findings filtered by optional checkID, h2goGap, and onlyOpen.
func (s *Store) ListCrossCheckFindings(ctx context.Context, checkID, h2goGap string, onlyOpen bool) ([]CrossCheckFindingRecord, error) {
	var conds []string
	var args []any
	if v := strings.TrimSpace(checkID); v != "" {
		conds = append(conds, "check_id = ?")
		args = append(args, v)
	}
	if v := strings.TrimSpace(h2goGap); v != "" {
		conds = append(conds, "h2go_gap = ?")
		args = append(args, v)
	}
	if onlyOpen {
		conds = append(conds, "remediation_ref = '' AND disposition != 'false_positive'")
	}
	q := `SELECT finding_id, check_id, pass_num, severity, disposition, axis,
	             file_path, line_num, title, detail, h2go_gap, remediation_ref, created_at
	        FROM review_crosscheck_findings`
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	q += ` ORDER BY
	       CASE severity WHEN 'blocking' THEN 0 WHEN 'minor' THEN 1 ELSE 2 END,
	       pass_num ASC, created_at DESC, finding_id ASC`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []CrossCheckFindingRecord
	for rows.Next() {
		var f CrossCheckFindingRecord
		if err := rows.Scan(
			&f.FindingID, &f.CheckID, &f.PassNum, &f.Severity, &f.Disposition, &f.Axis,
			&f.FilePath, &f.LineNum, &f.Title, &f.Detail, &f.H2GoGap, &f.RemediationRef, &f.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// ComputeCrossCheckStats computes aggregate ROI, precision, token/cost efficiency,
// and open `h2go_gap` counts across cross-checks matching filter.
func (s *Store) ComputeCrossCheckStats(ctx context.Context, filter CrossCheckFilter) (CrossCheckStats, error) {
	filter.IncludeFindings = false
	filter.Limit = 0
	checks, err := s.ListCrossChecks(ctx, filter)
	if err != nil {
		return CrossCheckStats{}, err
	}

	st := CrossCheckStats{
		ByWorkflow:         map[string]int{},
		OpenGapsByCategory: map[string]int{},
	}
	checkIDSet := make(map[string]struct{}, len(checks))
	for _, c := range checks {
		checkIDSet[c.CheckID] = struct{}{}
		st.TotalChecks++
		st.ByWorkflow[c.Workflow]++
		if c.CIPassedBeforeP2 {
			st.CIPassedBeforeP2Count++
		}
		if c.EarlyTerminated {
			st.EarlyTerminatedCount++
		}
		blk := c.Pass2Blocking + c.Pass3Blocking
		mnr := c.Pass2Minor + c.Pass3Minor
		if blk > 0 {
			st.ChecksWithBlockingCatch++
		}
		if blk+mnr > 0 {
			st.ChecksWithAnyCatch++
		}
		st.TotalBlockingCaught += blk
		st.TotalMinorCaught += mnr
		st.TotalFalsePositives += c.FalsePositives
		st.TotalFixed += c.FixedCount
		st.TotalDeferred += c.DeferredCount
		st.TotalInputTokens += c.InputTokens
		st.TotalOutputTokens += c.OutputTokens
		st.TotalCacheReadTokens += c.CacheReadTokens
		st.TotalToolCalls += c.ToolCalls
		if !math.IsNaN(c.DurationSec) && !math.IsInf(c.DurationSec, 0) && c.DurationSec > 0 {
			st.TotalDurationSec += c.DurationSec
		}
		if !math.IsNaN(c.EstCostUSD) && !math.IsInf(c.EstCostUSD, 0) && c.EstCostUSD > 0 {
			st.TotalEstCostUSD += c.EstCostUSD
		}
	}

	if st.TotalChecks > 0 {
		st.EarlyTerminationPct = roundPct(float64(st.EarlyTerminatedCount) * 100.0 / float64(st.TotalChecks))
		st.BlockingCatchRatePct = roundPct(float64(st.ChecksWithBlockingCatch) * 100.0 / float64(st.TotalChecks))
		st.AnyCatchRatePct = roundPct(float64(st.ChecksWithAnyCatch) * 100.0 / float64(st.TotalChecks))
		totalTok := st.TotalInputTokens + st.TotalOutputTokens
		st.MeanTokensPerCheck = totalTok / st.TotalChecks
		st.MeanDurationSec = math.Round((st.TotalDurationSec/float64(st.TotalChecks))*10) / 10
		if st.TotalBlockingCaught > 0 {
			st.TokensPerBlockingCatch = totalTok / st.TotalBlockingCaught
			st.CostUSDPerBlockingCatch = math.Round((st.TotalEstCostUSD/float64(st.TotalBlockingCaught))*10000) / 10000
		}
	}
	trueFinds := st.TotalBlockingCaught + st.TotalMinorCaught
	if denom := trueFinds + st.TotalFalsePositives; denom > 0 {
		st.PrecisionPct = roundPct(float64(trueFinds) * 100.0 / float64(denom))
	} else if st.TotalChecks > 0 {
		st.PrecisionPct = 100.0
	}

	openFinds, err := s.ListCrossCheckFindings(ctx, "", "", true)
	if err != nil {
		return st, err
	}
	for _, f := range openFinds {
		if _, ok := checkIDSet[f.CheckID]; !ok {
			continue
		}
		st.OpenGapsByCategory[f.H2GoGap]++
	}
	return st, nil
}

// SummarizeCrossCheckGaps groups recorded cross-check findings by `h2go_gap`
// category (filtered to open findings when `onlyOpen` is true).
func (s *Store) SummarizeCrossCheckGaps(ctx context.Context, repo string, onlyOpen bool) ([]CrossCheckGapSummary, error) {
	var allowedChecks map[string]struct{}
	if strings.TrimSpace(repo) != "" {
		checks, err := s.ListCrossChecks(ctx, CrossCheckFilter{Repo: repo})
		if err != nil {
			return nil, err
		}
		allowedChecks = make(map[string]struct{}, len(checks))
		for _, c := range checks {
			allowedChecks[c.CheckID] = struct{}{}
		}
	}

	allFinds, err := s.ListCrossCheckFindings(ctx, "", "", false)
	if err != nil {
		return nil, err
	}

	byGap := map[string]*CrossCheckGapSummary{}
	var order []string
	for _, f := range allFinds {
		if allowedChecks != nil {
			if _, ok := allowedChecks[f.CheckID]; !ok {
				continue
			}
		}
		if f.Disposition == "false_positive" {
			continue
		}
		isOpen := strings.TrimSpace(f.RemediationRef) == ""
		if onlyOpen && !isOpen {
			continue
		}
		g, exists := byGap[f.H2GoGap]
		if !exists {
			g = &CrossCheckGapSummary{H2GoGap: f.H2GoGap}
			byGap[f.H2GoGap] = g
			order = append(order, f.H2GoGap)
		}
		g.TotalCount++
		if isOpen {
			g.OpenCount++
		}
		switch f.Severity {
		case "blocking":
			g.BlockingCount++
		case "minor":
			g.MinorCount++
		}
		g.Findings = append(g.Findings, f)
	}

	out := make([]CrossCheckGapSummary, 0, len(order))
	for _, k := range order {
		out = append(out, *byGap[k])
	}
	return out, nil
}

func buildCrossCheckWhere(filter CrossCheckFilter) ([]string, []any) {
	var conds []string
	var args []any
	if v := strings.TrimSpace(filter.Repo); v != "" {
		conds = append(conds, "repo = ?")
		args = append(args, v)
	}
	if v := strings.TrimSpace(filter.Branch); v != "" {
		conds = append(conds, "branch = ?")
		args = append(args, v)
	}
	if v := strings.TrimSpace(filter.Workflow); v != "" {
		conds = append(conds, "workflow = ?")
		args = append(args, v)
	}
	if v := strings.TrimSpace(filter.Outcome); v != "" {
		conds = append(conds, "outcome = ?")
		args = append(args, v)
	}
	return conds, args
}

func roundPct(v float64) float64 {
	return math.Round(v*10) / 10
}
