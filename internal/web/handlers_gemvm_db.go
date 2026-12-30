package web

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/bdkaizer/cine-harness2go/internal/bench/godev"
	"github.com/bdkaizer/cine-harness2go/internal/config"
	"github.com/bdkaizer/cine-harness2go/internal/core/migrate"
	"github.com/bdkaizer/cine-harness2go/internal/core/store"
)

var rxDispatchID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)

func decodeJSONBody(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any, allowEmpty bool) bool {
	if r.Body == nil {
		if allowEmpty {
			return true
		}
		writeError(w, http.StatusBadRequest, "request body required")
		return false
	}
	limited := http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(limited)
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) && allowEmpty {
			return true
		}
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return false
		}
		writeError(w, http.StatusBadRequest, "decode json: "+err.Error())
		return false
	}
	return true
}

func (s *Server) handleDBBackup(w http.ResponseWriter, r *http.Request) {
	if s.db == nil {
		writeError(w, http.StatusServiceUnavailable, "sqlite store not initialized")
		return
	}
	cfg, baseDir := s.currentConfig()
	rt := cfg.ToRuntime(baseDir)
	res, err := s.db.BackupTo(r.Context(), rt.DBBackupDir, rt.DBBackupKeep)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleDBMigrate(w http.ResponseWriter, r *http.Request) {
	if s.db == nil {
		writeError(w, http.StatusServiceUnavailable, "sqlite store not initialized")
		return
	}
	var req struct {
		Backup bool `json:"backup"`
	}
	if !decodeJSONBody(w, r, 1<<16, &req, true) {
		return
	}
	cfg, baseDir := s.currentConfig()
	rt := cfg.ToRuntime(baseDir)
	sum, err := migrate.BackfillFromDisk(r.Context(), s.db, migrate.BackfillOptions{
		RunsDir:     rt.RunsDir,
		BaseHarness: config.ResolveConfigPath(baseDir, cfg.Runtime.BaseHarness),
		GemOutDir:   config.ResolveHomeOrConfigPath(baseDir, cfg.GemVM.OutDir),
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	resp := map[string]any{"backfill": sum}
	if stats, sErr := s.db.Stats(r.Context()); sErr == nil {
		resp["stats"] = stats
	}
	if req.Backup && rt.DBBackupDir != "" {
		if bres, bErr := s.db.BackupTo(r.Context(), rt.DBBackupDir, rt.DBBackupKeep); bErr == nil {
			resp["backup"] = bres
		} else {
			log.Printf("web: post-migrate backup failed: %v", bErr)
			resp["backup_error"] = bErr.Error()
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleDBLessons(w http.ResponseWriter, r *http.Request) {
	if s.db == nil {
		writeJSON(w, http.StatusOK, map[string]any{"lessons": []any{}})
		return
	}
	q := r.URL.Query()
	limit := 25
	if rawLim := strings.TrimSpace(q.Get("limit")); rawLim != "" {
		if n, err := strconv.Atoi(rawLim); err == nil && n > 0 && n <= 200 {
			limit = n
		}
	}
	onlyHelped := q.Get("only_helped") == "1" || strings.EqualFold(q.Get("only_helped"), "true")
	hits, err := s.db.SearchLessons(r.Context(), store.LessonSearchOptions{
		Domain:     strings.TrimSpace(q.Get("domain")),
		Verdict:    strings.TrimSpace(q.Get("verdict")),
		Query:      strings.TrimSpace(q.Get("q")),
		OnlyHelped: onlyHelped,
		Limit:      limit,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"lessons": hits})
}

func (s *Server) handleGemVMRepos(w http.ResponseWriter, _ *http.Request) {
	cfg, baseDir := s.currentConfig()
	wsTar := config.ResolveHomeOrConfigPath(baseDir, cfg.Work.Delivery.GemPackOut)
	if wsTar == "" {
		writeJSON(w, http.StatusOK, map[string]any{"workspace_tar": "", "repos": []any{}})
		return
	}
	m, mSHA, err := godev.ReadWorkspaceManifest(wsTar)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"workspace_tar": wsTar,
			"error":         err.Error(),
			"repos":         []any{},
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"workspace_tar": wsTar,
		"generated_utc": m.GeneratedUTC,
		"manifest_sha":  mSHA,
		"repos":         m.Repos,
	})
}

func (s *Server) handleGetVMDispatch(w http.ResponseWriter, r *http.Request) {
	if s.db == nil {
		writeError(w, http.StatusServiceUnavailable, "sqlite store not initialized")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	rec, err := s.db.GetDispatch(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	patchText := ""
	var findings []store.JudgeFindingRecord
	if rec.RunID != "" {
		if rows, rErr := s.db.ListTaskResults(r.Context(), rec.RunID); rErr == nil && len(rows) > 0 {
			patchText = rows[0].PatchText
		}
		if flist, fErr := s.db.ListFindings(r.Context(), store.FindingFilter{RunID: rec.RunID}); fErr == nil {
			findings = flist
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"dispatch":   rec,
		"patch_text": patchText,
		"findings":   findings,
	})
}

func (s *Server) handleGemVMPack(w http.ResponseWriter, r *http.Request) {
	if s.db == nil {
		writeError(w, http.StatusServiceUnavailable, "sqlite store not initialized")
		return
	}
	var req struct {
		Repo         string `json:"repo"`
		Domain       string `json:"domain"`
		Branch       string `json:"branch"`
		Workflow     string `json:"workflow"`
		PRTitle      string `json:"pr_title"`
		Prompt       string `json:"prompt"`
		UseSpannerCG *bool  `json:"use_spannercg"`
		MaxLessons   int    `json:"max_lessons"`
		DryRun       bool   `json:"dry_run"`
	}
	if !decodeJSONBody(w, r, 2<<20, &req, false) {
		return
	}
	cfg, baseDir := s.currentConfig()
	rt := cfg.ToRuntime(baseDir)
	useSpanner := cfg.GemVM.DefaultSpannerCG
	if req.UseSpannerCG != nil {
		useSpanner = *req.UseSpannerCG
	}
	maxLessons := cfg.GemVM.MaxLessons
	if req.MaxLessons > 0 {
		maxLessons = req.MaxLessons
	}
	res, err := godev.PackVMDispatch(r.Context(), s.db, godev.PackVMOptions{
		Repo:         req.Repo,
		Domain:       req.Domain,
		Branch:       req.Branch,
		Workflow:     req.Workflow,
		PRTitle:      req.PRTitle,
		Prompt:       req.Prompt,
		WorkspaceTar: config.ResolveHomeOrConfigPath(baseDir, cfg.Work.Delivery.GemPackOut),
		ReposRoot:    config.ResolveHomeOrConfigPath(baseDir, cfg.Work.Delivery.ReposRoot),
		InDir:        config.ResolveHomeOrConfigPath(baseDir, cfg.GemVM.InDir),
		BaseHarness:  config.ResolveConfigPath(baseDir, cfg.Runtime.BaseHarness),
		UseSpannerCG: useSpanner,
		MaxLessons:   maxLessons,
		DryRun:       req.DryRun,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	autoBackup := cfg.GemVM.AutoBackup == nil || *cfg.GemVM.AutoBackup
	if !req.DryRun && autoBackup && rt.DBBackupDir != "" {
		if _, bErr := s.db.BackupTo(r.Context(), rt.DBBackupDir, rt.DBBackupKeep); bErr != nil {
			log.Printf("web: auto-backup after gemvm pack failed: %v", bErr)
		}
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleGemVMIngest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Repo           string `json:"repo"`
		SkipVerify     bool   `json:"skip_verify"`
		Reverify       bool   `json:"reverify"`
		KeepBrief      bool   `json:"keep_brief"`
		LLMJudge       bool   `json:"llm_judge"`
		FailFirstJudge bool   `json:"fail_first_judge"`
	}
	if !decodeJSONBody(w, r, 1<<16, &req, true) {
		return
	}
	args := []string{"gemvm", "ingest"}
	if s.configPath != "" {
		args = append(args, "--config", s.configPath)
	}
	if s.db != nil && s.db.Path() != "" {
		args = append(args, "--db", s.db.Path())
	}
	if strings.TrimSpace(req.Repo) != "" {
		args = append(args, "--repo", strings.TrimSpace(req.Repo))
	}
	if req.SkipVerify {
		args = append(args, "--skip-verify")
	}
	if req.Reverify {
		args = append(args, "--reverify")
	}
	if req.KeepBrief {
		args = append(args, "--keep-brief")
	}
	if req.LLMJudge {
		args = append(args, "--llm-judge")
	}
	if req.FailFirstJudge {
		args = append(args, "--fail-first-judge")
	}
	job, err := s.jobs.Start("gemvm-ingest", args)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) handleGemVMIntegrate(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "dispatch id required")
		return
	}
	if !rxDispatchID.MatchString(id) {
		writeError(w, http.StatusBadRequest, "invalid dispatch id")
		return
	}
	var req struct {
		Merge  bool `json:"merge"`
		Pack   bool `json:"pack"`
		NoPush bool `json:"no_push"`
		DryRun bool `json:"dry_run"`
		Force  bool `json:"force"`
		Keep   bool `json:"keep"`
	}
	if !decodeJSONBody(w, r, 1<<16, &req, true) {
		return
	}
	args := []string{"gemvm", "integrate"}
	if s.configPath != "" {
		args = append(args, "--config", s.configPath)
	}
	if s.db != nil && s.db.Path() != "" {
		args = append(args, "--db", s.db.Path())
	}
	if req.Merge {
		args = append(args, "--merge")
	}
	if req.Pack {
		args = append(args, "--pack")
	}
	if req.NoPush {
		args = append(args, "--no-push")
	}
	if req.Keep {
		args = append(args, "--keep")
	}
	if req.DryRun {
		args = append(args, "--dry-run")
	}
	if req.Force {
		args = append(args, "--force")
	}
	args = append(args, "--", id)

	job, err := s.jobs.Start("gemvm-integrate", args)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) handleDBCrossChecks(w http.ResponseWriter, r *http.Request) {
	if s.db == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"stats":       store.CrossCheckStats{},
			"crosschecks": []any{},
			"open_gaps":   []any{},
		})
		return
	}
	q := r.URL.Query()
	repo := strings.TrimSpace(q.Get("repo"))
	workflow := strings.TrimSpace(q.Get("workflow"))
	limit := 25
	if rawLim := strings.TrimSpace(q.Get("limit")); rawLim != "" {
		if n, err := strconv.Atoi(rawLim); err == nil && n > 0 && n <= 200 {
			limit = n
		}
	}
	includeFindings := q.Get("findings") == "1" || strings.EqualFold(q.Get("findings"), "true")

	stats, err := s.db.ComputeCrossCheckStats(r.Context(), store.CrossCheckFilter{
		Repo:     repo,
		Workflow: workflow,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	rows, err := s.db.ListCrossChecks(r.Context(), store.CrossCheckFilter{
		Repo:            repo,
		Workflow:        workflow,
		IncludeFindings: includeFindings,
		Limit:           limit,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if rows == nil {
		rows = []store.CrossCheckRecord{}
	}
	gaps, err := s.db.SummarizeCrossCheckGaps(r.Context(), repo, true)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if gaps == nil {
		gaps = []store.CrossCheckGapSummary{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"stats":       stats,
		"crosschecks": rows,
		"open_gaps":   gaps,
	})
}
