package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// VMDispatchRecord tracks a Gemini Sandbox VM run from `gemvm pack` through
// `gemvm ingest` (verification) and `gemvm integrate` (`gem-apply`).
type VMDispatchRecord struct {
	DispatchID           string `json:"dispatch_id"`
	Repo                 string `json:"repo"`
	Domain               string `json:"domain"`
	Branch               string `json:"branch"`
	BaseSHA              string `json:"base_sha"`
	WorkspaceManifestSHA string `json:"workspace_manifest_sha,omitempty"`
	PRTitle              string `json:"pr_title,omitempty"`
	UseSpannerCG         bool   `json:"use_spannercg"`
	HarnessFP            string `json:"harness_fp,omitempty"`
	PromptSHA256         string `json:"prompt_sha256,omitempty"`
	PromptText           string `json:"prompt_text,omitempty"`
	LessonsJSON          string `json:"lessons_json,omitempty"`
	InBriefPath          string `json:"in_brief_path,omitempty"`
	Status               string `json:"status"` // packed | ingested | verified | integrated | superseded | failed
	IngestedPatchPath    string `json:"ingested_patch_path,omitempty"`
	IngestedPatchSHA256  string `json:"ingested_patch_sha256,omitempty"`
	IngestedMetaJSON     string `json:"ingested_meta_json,omitempty"`
	VMResultJSON         string `json:"vm_result_json,omitempty"`
	VerifyScoreJSON      string `json:"verify_score_json,omitempty"`
	RunID                string `json:"run_id,omitempty"`
	StaleBase            bool   `json:"stale_base,omitempty"`
	Error                string `json:"error,omitempty"`
	CreatedAt            string `json:"created_at,omitempty"`
	UpdatedAt            string `json:"updated_at,omitempty"`
}

// NextDispatchID allocates the next sequential UTC day dispatch ID (`vm-YYYYMMDD-NNN`).
func (s *Store) NextDispatchID(ctx context.Context, now time.Time) (string, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	prefix := "vm-" + now.UTC().Format("20060102") + "-"
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM vm_dispatches WHERE dispatch_id LIKE ?`, prefix+"%").Scan(&count); err != nil {
		return "", err
	}
	for seq := count + 1; seq < count+1000; seq++ {
		cand := fmt.Sprintf("%s%03d", prefix, seq)
		var exists int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM vm_dispatches WHERE dispatch_id = ?`, cand).Scan(&exists); err != nil {
			return "", err
		}
		if exists == 0 {
			return cand, nil
		}
	}
	return fmt.Sprintf("%s%d", prefix, now.Unix()), nil
}

// AllocateAndInsertDispatch atomically allocates the next sequential UTC day
// dispatch ID (`vm-YYYYMMDD-NNN`) and inserts d inside a single IMMEDIATE
// write transaction so concurrent CLI and web writers never collide or overwrite.
func (s *Store) AllocateAndInsertDispatch(ctx context.Context, now time.Time, d VMDispatchRecord) (VMDispatchRecord, error) {
	if strings.TrimSpace(d.Repo) == "" {
		return VMDispatchRecord{}, errors.New("store: repo is required")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	normNow := nowRFC3339()
	if d.CreatedAt == "" {
		d.CreatedAt = normNow
	}
	if d.UpdatedAt == "" {
		d.UpdatedAt = normNow
	}
	if d.Domain == "" {
		d.Domain = "general"
	}
	if d.Status == "" {
		d.Status = "packed"
	}
	if d.LessonsJSON == "" {
		d.LessonsJSON = "[]"
	}
	if d.PromptText != "" && d.PromptSHA256 == "" {
		d.PromptSHA256 = SHA256Hex([]byte(d.PromptText))
	}

	conn, err := s.db.Conn(ctx)
	if err != nil {
		return VMDispatchRecord{}, err
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return VMDispatchRecord{}, fmt.Errorf("store: begin immediate: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.Background(), `ROLLBACK`)
		}
	}()

	prefix := "vm-" + now.UTC().Format("20060102") + "-"
	var count int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM vm_dispatches WHERE dispatch_id LIKE ?`, prefix+"%").Scan(&count); err != nil {
		return VMDispatchRecord{}, err
	}
	allocated := ""
	for seq := count + 1; seq < count+1000; seq++ {
		cand := fmt.Sprintf("%s%03d", prefix, seq)
		var exists int
		if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM vm_dispatches WHERE dispatch_id = ?`, cand).Scan(&exists); err != nil {
			return VMDispatchRecord{}, err
		}
		if exists == 0 {
			allocated = cand
			break
		}
	}
	if allocated == "" {
		allocated = fmt.Sprintf("%s%d", prefix, now.UnixNano())
	}
	d.DispatchID = allocated

	if _, err := conn.ExecContext(ctx, `
		INSERT INTO vm_dispatches(
			dispatch_id, repo, domain, branch, base_sha, workspace_manifest_sha,
			pr_title, use_spannercg, harness_fp, prompt_sha256, prompt_text,
			lessons_json, in_brief_path, status,
			ingested_patch_path, ingested_patch_sha256, ingested_meta_json,
			vm_result_json, verify_score_json, run_id, stale_base, error,
			created_at, updated_at
		) VALUES (
			?, ?, ?, ?, ?, ?,
			?, ?, ?, ?, ?,
			?, ?, ?,
			?, ?, ?,
			?, ?, ?, ?, ?,
			?, ?
		)`,
		d.DispatchID, d.Repo, d.Domain, d.Branch, d.BaseSHA, d.WorkspaceManifestSHA,
		d.PRTitle, boolToInt(d.UseSpannerCG), d.HarnessFP, d.PromptSHA256, d.PromptText,
		d.LessonsJSON, d.InBriefPath, d.Status,
		d.IngestedPatchPath, d.IngestedPatchSHA256, d.IngestedMetaJSON,
		d.VMResultJSON, d.VerifyScoreJSON, d.RunID, boolToInt(d.StaleBase), d.Error,
		d.CreatedAt, d.UpdatedAt,
	); err != nil {
		return VMDispatchRecord{}, fmt.Errorf("store: insert dispatch %s: %w", d.DispatchID, err)
	}
	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		return VMDispatchRecord{}, fmt.Errorf("store: commit dispatch %s: %w", d.DispatchID, err)
	}
	committed = true
	return d, nil
}

// UpsertDispatch inserts or updates a VMDispatchRecord.
func (s *Store) UpsertDispatch(ctx context.Context, d VMDispatchRecord) error {
	if strings.TrimSpace(d.DispatchID) == "" || strings.TrimSpace(d.Repo) == "" {
		return errors.New("store: dispatch_id and repo are required")
	}
	now := nowRFC3339()
	if d.CreatedAt == "" {
		d.CreatedAt = now
	}
	if d.UpdatedAt == "" {
		d.UpdatedAt = now
	}
	if d.Domain == "" {
		d.Domain = "general"
	}
	if d.Status == "" {
		d.Status = "packed"
	}
	if d.LessonsJSON == "" {
		d.LessonsJSON = "[]"
	}
	if d.PromptText != "" && d.PromptSHA256 == "" {
		d.PromptSHA256 = SHA256Hex([]byte(d.PromptText))
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO vm_dispatches(
			dispatch_id, repo, domain, branch, base_sha, workspace_manifest_sha,
			pr_title, use_spannercg, harness_fp, prompt_sha256, prompt_text,
			lessons_json, in_brief_path, status,
			ingested_patch_path, ingested_patch_sha256, ingested_meta_json,
			vm_result_json, verify_score_json, run_id, stale_base, error,
			created_at, updated_at
		) VALUES (
			?, ?, ?, ?, ?, ?,
			?, ?, ?, ?, ?,
			?, ?, ?,
			?, ?, ?,
			?, ?, ?, ?, ?,
			?, ?
		)
		ON CONFLICT(dispatch_id) DO UPDATE SET
			repo=excluded.repo,
			domain=excluded.domain,
			branch=excluded.branch,
			base_sha=excluded.base_sha,
			workspace_manifest_sha=excluded.workspace_manifest_sha,
			pr_title=excluded.pr_title,
			use_spannercg=excluded.use_spannercg,
			harness_fp=excluded.harness_fp,
			prompt_sha256=excluded.prompt_sha256,
			prompt_text=excluded.prompt_text,
			lessons_json=excluded.lessons_json,
			in_brief_path=excluded.in_brief_path,
			status=excluded.status,
			ingested_patch_path=excluded.ingested_patch_path,
			ingested_patch_sha256=excluded.ingested_patch_sha256,
			ingested_meta_json=excluded.ingested_meta_json,
			vm_result_json=excluded.vm_result_json,
			verify_score_json=excluded.verify_score_json,
			run_id=excluded.run_id,
			stale_base=excluded.stale_base,
			error=excluded.error,
			updated_at=excluded.updated_at`,
		d.DispatchID, d.Repo, d.Domain, d.Branch, d.BaseSHA, d.WorkspaceManifestSHA,
		d.PRTitle, boolToInt(d.UseSpannerCG), d.HarnessFP, d.PromptSHA256, d.PromptText,
		d.LessonsJSON, d.InBriefPath, d.Status,
		d.IngestedPatchPath, d.IngestedPatchSHA256, d.IngestedMetaJSON,
		d.VMResultJSON, d.VerifyScoreJSON, d.RunID, boolToInt(d.StaleBase), d.Error,
		d.CreatedAt, d.UpdatedAt,
	)
	return err
}

// GetDispatch retrieves one VMDispatchRecord by dispatch_id.
func (s *Store) GetDispatch(ctx context.Context, dispatchID string) (VMDispatchRecord, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT dispatch_id, repo, domain, branch, base_sha, workspace_manifest_sha,
		       pr_title, use_spannercg, harness_fp, prompt_sha256, prompt_text,
		       lessons_json, in_brief_path, status,
		       ingested_patch_path, ingested_patch_sha256, ingested_meta_json,
		       vm_result_json, verify_score_json, run_id, stale_base, error,
		       created_at, updated_at
		FROM vm_dispatches WHERE dispatch_id = ?`, dispatchID)
	return scanDispatch(row)
}

// FindDispatchByPatchSHA returns a dispatch already matching patchSHA256, if any.
func (s *Store) FindDispatchByPatchSHA(ctx context.Context, patchSHA256 string) (VMDispatchRecord, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT dispatch_id, repo, domain, branch, base_sha, workspace_manifest_sha,
		       pr_title, use_spannercg, harness_fp, prompt_sha256, prompt_text,
		       lessons_json, in_brief_path, status,
		       ingested_patch_path, ingested_patch_sha256, ingested_meta_json,
		       vm_result_json, verify_score_json, run_id, stale_base, error,
		       created_at, updated_at
		FROM vm_dispatches WHERE ingested_patch_sha256 = ? LIMIT 1`, patchSHA256)
	return scanDispatch(row)
}

// FindActiveDispatchByRepoBranch looks up the newest non-integrated/non-superseded
// dispatch for `(repo, branch)`.
func (s *Store) FindActiveDispatchByRepoBranch(ctx context.Context, repo, branch string) (VMDispatchRecord, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT dispatch_id, repo, domain, branch, base_sha, workspace_manifest_sha,
		       pr_title, use_spannercg, harness_fp, prompt_sha256, prompt_text,
		       lessons_json, in_brief_path, status,
		       ingested_patch_path, ingested_patch_sha256, ingested_meta_json,
		       vm_result_json, verify_score_json, run_id, stale_base, error,
		       created_at, updated_at
		FROM vm_dispatches
		WHERE repo = ? AND branch = ? AND status NOT IN ('integrated', 'superseded')
		ORDER BY created_at DESC LIMIT 1`, repo, branch)
	return scanDispatch(row)
}

// MarkSupersededDispatches marks older non-integrated dispatches for `(repo, branch)`
// other than keepID as `superseded`.
func (s *Store) MarkSupersededDispatches(ctx context.Context, repo, branch, keepID string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE vm_dispatches
		SET status = 'superseded', updated_at = ?
		WHERE repo = ? AND branch = ? AND dispatch_id != ?
		  AND status NOT IN ('integrated', 'superseded')`,
		nowRFC3339(), repo, branch, keepID,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ListDispatches returns dispatches newest-first, optionally filtered by status and repo.
func (s *Store) ListDispatches(ctx context.Context, status, repo string, limit int) ([]VMDispatchRecord, error) {
	var conds []string
	var args []any
	if s := strings.TrimSpace(status); s != "" {
		conds = append(conds, "status = ?")
		args = append(args, s)
	}
	if r := strings.TrimSpace(repo); r != "" {
		conds = append(conds, "repo = ?")
		args = append(args, r)
	}
	q := `SELECT dispatch_id, repo, domain, branch, base_sha, workspace_manifest_sha,
		       pr_title, use_spannercg, harness_fp, prompt_sha256, prompt_text,
		       lessons_json, in_brief_path, status,
		       ingested_patch_path, ingested_patch_sha256, ingested_meta_json,
		       vm_result_json, verify_score_json, run_id, stale_base, error,
		       created_at, updated_at
		FROM vm_dispatches`
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	q += " ORDER BY created_at DESC, dispatch_id DESC"
	if limit > 0 {
		q += fmt.Sprintf(" LIMIT %d", limit)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []VMDispatchRecord
	for rows.Next() {
		d, err := scanDispatch(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func scanDispatch(sc rowScanner) (VMDispatchRecord, error) {
	var d VMDispatchRecord
	var useSpanner, staleBase int
	if err := sc.Scan(
		&d.DispatchID, &d.Repo, &d.Domain, &d.Branch, &d.BaseSHA, &d.WorkspaceManifestSHA,
		&d.PRTitle, &useSpanner, &d.HarnessFP, &d.PromptSHA256, &d.PromptText,
		&d.LessonsJSON, &d.InBriefPath, &d.Status,
		&d.IngestedPatchPath, &d.IngestedPatchSHA256, &d.IngestedMetaJSON,
		&d.VMResultJSON, &d.VerifyScoreJSON, &d.RunID, &staleBase, &d.Error,
		&d.CreatedAt, &d.UpdatedAt,
	); err != nil {
		return VMDispatchRecord{}, err
	}
	d.UseSpannerCG = useSpanner != 0
	d.StaleBase = staleBase != 0
	return d, nil
}
