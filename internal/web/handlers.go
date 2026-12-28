package web

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/bdkaizer/cine-harness2go/internal/bench/godev"
	"github.com/bdkaizer/cine-harness2go/internal/config"
	"github.com/bdkaizer/cine-harness2go/internal/core/eval"
	"github.com/bdkaizer/cine-harness2go/internal/core/library"
	"github.com/bdkaizer/cine-harness2go/internal/core/promote"
	"github.com/bdkaizer/cine-harness2go/internal/core/store"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
)

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	cfg, baseDir := s.currentConfig()
	rt := cfg.ToRuntime(baseDir)

	runs := s.listMergedRuns(r)
	libs, _ := eval.DiscoverLibraries(rt.RunsDir)
	evalOut := config.ResolveConfigPath(baseDir, cfg.Eval.OutputDir)
	if evalOut == "" {
		evalOut = filepath.Join(rt.RunsDir, "evals")
	}
	evals, _ := eval.DiscoverEvals(evalOut)
	props, _ := promote.ListProposals(filepath.Join(rt.RunsDir, "promotions"))
	jobs := s.jobs.List()
	activeJobs := 0
	for _, j := range jobs {
		if j.Status == "running" {
			activeJobs++
		}
	}
	vmDispatchCount := 0
	dbPath := ""
	if s.db != nil {
		dbPath = s.db.Path()
		if st, err := s.db.Stats(r.Context()); err == nil {
			vmDispatchCount = st.VMDispatches
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"config_path":       s.configPath,
		"base_dir":          baseDir,
		"runs_dir":          rt.RunsDir,
		"db_path":           dbPath,
		"models":            cfg.Runtime.Models,
		"suite_count":       len(cfg.Suites),
		"run_count":         len(runs),
		"vm_dispatch_count": vmDispatchCount,
		"eval_count":        len(evals),
		"library_count":     len(libs),
		"proposal_count":    len(props),
		"active_jobs":       activeJobs,
		"target_harness":    config.ResolveConfigPath(baseDir, cfg.Promote.TargetHarness),
	})
}

func (s *Server) handleGetConfig(w http.ResponseWriter, _ *http.Request) {
	cfg, baseDir := s.currentConfig()
	writeJSON(w, http.StatusOK, map[string]any{
		"path":     s.configPath,
		"base_dir": baseDir,
		"config":   cfg,
	})
}

func (s *Server) handlePutConfig(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "read body: "+err.Error())
		return
	}
	cfg, err := config.ParseProjectConfig(body)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := config.SaveProjectConfig(s.configPath, cfg); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.setConfig(cfg)
	writeJSON(w, http.StatusOK, map[string]any{
		"saved":  true,
		"path":   s.configPath,
		"config": cfg,
	})
}

func (s *Server) handleValidateConfig(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	cfg, err := config.ParseProjectConfig(body)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"valid": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"valid": true, "suites": len(cfg.Suites)})
}

func (s *Server) handleConfigSchema(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, config.ProjectConfigJSONSchema())
}

func (s *Server) handleListSuites(w http.ResponseWriter, _ *http.Request) {
	cfg, baseDir := s.currentConfig()
	names := make([]string, 0, len(cfg.Suites))
	for name := range cfg.Suites {
		names = append(names, name)
	}
	slices.Sort(names)

	items := make([]map[string]any, 0, len(names))
	for _, name := range names {
		sc, err := cfg.ResolveSuite(name, baseDir)
		if err != nil {
			continue
		}
		taskCount := 0
		if sc.Manifest != "" {
			if _, tasks, _, mErr := godev.LoadManifest(sc.Manifest); mErr == nil {
				taskCount = len(tasks)
			}
		}
		issueCount := 0
		if sc.Issues != "" {
			if issues, iErr := godev.LoadIssuesFile(sc.Issues); iErr == nil {
				issueCount = len(issues)
			}
		}
		items = append(items, map[string]any{
			"name":        name,
			"suite":       sc,
			"task_count":  taskCount,
			"issue_count": issueCount,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"suites": items})
}

func (s *Server) handleGetSuite(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	cfg, baseDir := s.currentConfig()
	sc, err := cfg.ResolveSuite(name, baseDir)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	resp := map[string]any{
		"name":  name,
		"suite": sc,
	}
	if sc.Manifest != "" {
		if m, tasks, _, mErr := godev.LoadManifest(sc.Manifest); mErr == nil {
			resp["manifest"] = m
			taskPreviews := make([]map[string]any, 0, len(tasks))
			for _, t := range tasks {
				taskPreviews = append(taskPreviews, map[string]any{
					"id":          t.ID,
					"domain":      t.Domain,
					"bundle":      t.Bundle,
					"timeout_sec": t.TimeoutSec,
					"verify":      t.Verify,
					"prompt":      t.ResolvedText,
				})
			}
			resp["tasks"] = taskPreviews
		}
	}
	if sc.Issues != "" {
		if issues, iErr := godev.LoadIssuesFile(sc.Issues); iErr == nil {
			resp["issues"] = issues
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) listMergedRuns(r *http.Request) []eval.RunSummaryItem {
	cfg, baseDir := s.currentConfig()
	byID := make(map[string]eval.RunSummaryItem)
	if diskRuns, err := eval.DiscoverRuns(cfg.ToRuntime(baseDir).RunsDir); err == nil {
		for _, it := range diskRuns {
			byID[it.ID] = it
		}
	}
	if s.db != nil {
		if dbRuns, err := eval.DiscoverRunsFromStore(r.Context(), s.db); err == nil {
			for _, it := range dbRuns {
				byID[it.ID] = it
			}
		}
	}
	out := make([]eval.RunSummaryItem, 0, len(byID))
	for _, it := range byID {
		out = append(out, it)
	}
	slices.SortFunc(out, func(a, b eval.RunSummaryItem) int {
		if c := cmp.Compare(b.UpdatedAt, a.UpdatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out
}

func (s *Server) handleListRuns(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"runs": s.listMergedRuns(r)})
}

func (s *Server) handleDBStatus(w http.ResponseWriter, r *http.Request) {
	if s.db == nil {
		writeError(w, http.StatusServiceUnavailable, "sqlite store not initialized")
		return
	}
	stats, err := s.db.Stats(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, stats)
}

func (s *Server) handleListVMDispatches(w http.ResponseWriter, r *http.Request) {
	if s.db == nil {
		writeJSON(w, http.StatusOK, map[string]any{"dispatches": []any{}})
		return
	}
	status := r.URL.Query().Get("status")
	repo := r.URL.Query().Get("repo")
	list, err := s.db.ListDispatches(r.Context(), status, repo, 200)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"dispatches": list})
}

func (s *Server) resolveRunDir(kind, id string) (string, error) {
	cfg, baseDir := s.currentConfig()
	runsDir := cfg.ToRuntime(baseDir).RunsDir
	cleanID := filepath.Base(strings.TrimSpace(id))
	if cleanID == "" || cleanID == "." || cleanID == ".." {
		return "", fmt.Errorf("invalid run id %q", id)
	}
	switch kind {
	case "run":
		return containPath(filepath.Join(runsDir, "adapt"), filepath.Join(runsDir, "adapt", cleanID))
	case "work":
		return containPath(runsDir, filepath.Join(runsDir, cleanID))
	default:
		return "", fmt.Errorf("unknown run kind %q", kind)
	}
}

func (s *Server) handleGetRun(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	id := r.PathValue("id")
	if kind == "gemvm" && s.db != nil {
		snap, err := eval.LoadRunSnapshotFromStore(r.Context(), s.db, id, "")
		if err != nil {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, snap)
		return
	}
	dir, err := s.resolveRunDir(kind, id)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	snap, err := eval.LoadRunSnapshot(dir, "")
	if err != nil {
		if s.db != nil {
			if dbSnap, dErr := eval.LoadRunSnapshotFromStore(r.Context(), s.db, id, ""); dErr == nil {
				writeJSON(w, http.StatusOK, dbSnap)
				return
			}
		}
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleEvalUtility(w http.ResponseWriter, r *http.Request) {
	if s.db == nil {
		writeError(w, http.StatusServiceUnavailable, "sqlite store not initialized")
		return
	}
	cfg, baseDir := s.currentConfig()
	q := r.URL.Query()
	minElig := 10
	if raw := strings.TrimSpace(q.Get("min_eligible")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			minElig = n
		}
	}
	pruneOnly := q.Get("prune_candidates") == "1" || strings.EqualFold(q.Get("prune_candidates"), "true")
	rep, err := eval.ComputeUtilityReport(r.Context(), s.db, eval.UtilityOptions{
		TargetHarness:       config.ResolveConfigPath(baseDir, cfg.Promote.TargetHarness),
		Domain:              strings.TrimSpace(q.Get("domain")),
		Kind:                strings.TrimSpace(q.Get("kind")),
		Since:               strings.TrimSpace(q.Get("since")),
		MinEligibleTasks:    minElig,
		PruneCandidatesOnly: pruneOnly,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"report":   rep,
		"markdown": eval.RenderUtilityMarkdown(rep),
	})
}

func (s *Server) handleGetRunFindings(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	id := r.PathValue("id")
	taskFilter := strings.TrimSpace(r.URL.Query().Get("task_id"))
	if s.db != nil {
		if rows, err := s.db.ListFindings(r.Context(), store.FindingFilter{
			RunID:  id,
			TaskID: taskFilter,
		}); err == nil && len(rows) > 0 {
			writeJSON(w, http.StatusOK, map[string]any{"run_id": id, "findings": rows})
			return
		}
	}
	dir, err := s.resolveRunDir(kind, id)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"run_id": id, "findings": []any{}})
		return
	}
	snap, err := eval.LoadRunSnapshot(dir, "")
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"run_id": id, "findings": []any{}})
		return
	}
	var out []store.JudgeFindingRecord
	for _, tid := range snap.TaskOrder {
		if taskFilter != "" && tid != taskFilter {
			continue
		}
		tm := snap.Tasks[tid]
		for _, f := range tm.Findings {
			out = append(out, store.JudgeFindingRecord{
				RunID:        id,
				TaskID:       tid,
				Label:        tm.Label,
				Layer:        f.Layer,
				Axis:         f.Axis,
				RuleID:       f.RuleID,
				Severity:     f.Severity,
				FilePath:     f.File,
				LineNum:      f.Line,
				ReqRef:       f.ReqRef,
				Title:        f.Title,
				Detail:       f.Detail,
				SuggestedFix: f.SuggestedFix,
				TestName:     f.TestName,
				TestStatus:   f.TestStatus,
				TestCode:     f.TestCode,
				TestOutput:   f.TestOutput,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"run_id": id, "findings": out})
}

func (s *Server) handleDiagnoseRun(w http.ResponseWriter, r *http.Request) {
	dir, err := s.resolveRunDir(r.PathValue("kind"), r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	snap, err := eval.LoadRunSnapshot(dir, "")
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	diags := eval.DiagnoseRun(snap)
	writeJSON(w, http.StatusOK, map[string]any{
		"run_id":      snap.ID,
		"suite":       snap.Suite,
		"diagnostics": diags,
	})
}

func (s *Server) handleGetTaskPatch(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	id := r.PathValue("id")
	taskID := r.PathValue("taskID")
	if kind == "gemvm" && s.db != nil {
		rows, err := s.db.ListTaskResults(r.Context(), id)
		if err != nil {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		for _, tr := range rows {
			if tr.TaskID == taskID {
				writeJSON(w, http.StatusOK, map[string]any{
					"task_id":    taskID,
					"patch_path": tr.PatchPath,
					"patch":      tr.PatchText,
				})
				return
			}
		}
		writeError(w, http.StatusNotFound, "unknown task "+taskID)
		return
	}
	dir, err := s.resolveRunDir(kind, id)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	snap, err := eval.LoadRunSnapshot(dir, "")
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	tm, ok := snap.Tasks[taskID]
	if !ok {
		writeError(w, http.StatusNotFound, "unknown task "+taskID)
		return
	}
	if tm.PatchPath == "" {
		writeJSON(w, http.StatusOK, map[string]any{"task_id": taskID, "patch": ""})
		return
	}
	cfg, baseDir := s.currentConfig()
	safePatch, cErr := containPath(cfg.ToRuntime(baseDir).RunsDir, tm.PatchPath)
	if cErr != nil {
		writeError(w, http.StatusForbidden, cErr.Error())
		return
	}
	raw, rErr := os.ReadFile(safePatch)
	if rErr != nil {
		writeError(w, http.StatusNotFound, rErr.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"task_id":    taskID,
		"patch_path": safePatch,
		"patch":      string(raw),
	})
}

func (s *Server) handleListJobs(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"jobs": s.jobs.List()})
}

func (s *Server) handleGetJob(w http.ResponseWriter, r *http.Request) {
	j, ok := s.jobs.Get(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "job not found")
		return
	}
	writeJSON(w, http.StatusOK, j)
}

func (s *Server) handleCancelJob(w http.ResponseWriter, r *http.Request) {
	if err := s.jobs.Cancel(r.PathValue("id")); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"cancelled": true})
}

func (s *Server) handleStartJob(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind            string   `json:"kind"` // check | run | work | judge | pipeline | integrate | pack-workspace | promote-curator
		Suite           string   `json:"suite"`
		Stages          []string `json:"stages"`
		OnlyTasks       string   `json:"only_tasks"`
		Tag             string   `json:"tag"`
		WorkDir         string   `json:"work_dir"`
		IntegrateBranch string   `json:"integrate_branch"`
		Mode            string   `json:"mode"`
		Workers         int      `json:"workers"`
		K               int      `json:"k"`
		Offline         bool     `json:"offline"`
		DryRun          bool     `json:"dry_run"`
		Bases           bool     `json:"bases"`
		AutoApply       bool     `json:"auto_apply"`
		LLMJudge        bool     `json:"llm_judge"`
		FailFirstJudge  bool     `json:"fail_first_judge"`
		MaxFixPasses    int      `json:"max_fix_passes"`
		BaselineRun     string   `json:"baseline_run"`
		LessonIDs       []string `json:"lesson_ids"`
	}
	if !decodeJSONBody(w, r, 1<<20, &req, false) {
		return
	}

	cfg, baseDir := s.currentConfig()
	runsDir := cfg.ToRuntime(baseDir).RunsDir
	if strings.TrimSpace(req.WorkDir) != "" {
		contained, err := containPath(runsDir, req.WorkDir)
		if err != nil {
			writeError(w, http.StatusBadRequest, "work_dir must stay within runs_dir: "+err.Error())
			return
		}
		req.WorkDir = contained
	}
	if strings.TrimSpace(req.BaselineRun) != "" {
		contained, err := containPath(runsDir, req.BaselineRun)
		if err != nil {
			writeError(w, http.StatusBadRequest, "baseline_run must stay within runs_dir: "+err.Error())
			return
		}
		req.BaselineRun = contained
	}

	args := buildJobCLIArgs(s.configPath, req.Kind, req.Suite, req.Stages, req.OnlyTasks, req.Tag, req.WorkDir, req.IntegrateBranch, req.Mode, req.BaselineRun, req.Workers, req.K, req.MaxFixPasses, req.Offline, req.DryRun, req.Bases, req.AutoApply, req.LLMJudge, req.FailFirstJudge, req.LessonIDs)
	if len(args) == 0 {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("unsupported job kind %q", req.Kind))
		return
	}
	job, err := s.jobs.Start(req.Kind, args)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, job)
}

func buildJobCLIArgs(
	configPath, kind, suite string,
	stages []string,
	onlyTasks, tag, workDir, integrateBranch, mode, baselineRun string,
	workers, k, maxFixPasses int,
	offline, dryRun, bases, autoApply, llmJudge, failFirstJudge bool,
	lessonIDs []string,
) []string {
	var args []string
	addCfg := func() {
		if configPath != "" {
			args = append(args, "--config", configPath)
		}
		if strings.TrimSpace(suite) != "" {
			args = append(args, "--suite", strings.TrimSpace(suite))
		}
	}

	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "check":
		args = append(args, "check")
		addCfg()
		if offline {
			args = append(args, "--offline")
		}
	case "run":
		args = append(args, "run")
		addCfg()
		if k > 0 {
			args = append(args, "--k", fmt.Sprintf("%d", k))
		}
		if workers > 0 {
			args = append(args, "--workers", fmt.Sprintf("%d", workers))
		}
		if strings.TrimSpace(tag) != "" {
			args = append(args, "--tag", strings.TrimSpace(tag))
		}
		if strings.TrimSpace(onlyTasks) != "" {
			args = append(args, "--only-tasks", strings.TrimSpace(onlyTasks))
		}
		if dryRun {
			args = append(args, "--dry-run")
		}
		if offline {
			args = append(args, "--offline")
		}
	case "work":
		args = append(args, "work")
		addCfg()
		if strings.TrimSpace(mode) != "" {
			args = append(args, "--mode", strings.TrimSpace(mode))
		}
		if workers > 0 {
			args = append(args, "--workers", fmt.Sprintf("%d", workers))
		}
		if strings.TrimSpace(workDir) != "" {
			args = append(args, "--runs-dir", strings.TrimSpace(workDir))
		}
		if llmJudge {
			args = append(args, "--llm-judge")
		}
		if failFirstJudge {
			args = append(args, "--fail-first-judge")
		}
		if maxFixPasses > 0 {
			args = append(args, "--max-fix-passes", fmt.Sprintf("%d", maxFixPasses))
		}
		if offline {
			args = append(args, "--offline")
		}
	case "judge":
		args = append(args, "judge")
		addCfg()
		if strings.TrimSpace(tag) != "" {
			args = append(args, "--tag", strings.TrimSpace(tag))
		}
		if strings.TrimSpace(workDir) != "" {
			args = append(args, "--work-dir", strings.TrimSpace(workDir))
		}
		if bases {
			args = append(args, "--bases")
		}
		if llmJudge {
			args = append(args, "--llm-judge")
		}
		if failFirstJudge {
			args = append(args, "--fail-first-judge")
		}
		if offline {
			args = append(args, "--offline")
		}
	case "pipeline":
		args = append(args, "pipeline")
		addCfg()
		if len(stages) > 0 {
			args = append(args, "--stages", strings.Join(stages, ","))
		}
		if strings.TrimSpace(onlyTasks) != "" {
			args = append(args, "--only-tasks", strings.TrimSpace(onlyTasks))
		}
		if strings.TrimSpace(tag) != "" {
			args = append(args, "--tag", strings.TrimSpace(tag))
		}
		if strings.TrimSpace(workDir) != "" {
			args = append(args, "--work-dir", strings.TrimSpace(workDir))
		}
		if strings.TrimSpace(integrateBranch) != "" {
			args = append(args, "--integrate-branch", strings.TrimSpace(integrateBranch))
		}
		if strings.TrimSpace(baselineRun) != "" {
			args = append(args, "--baseline", strings.TrimSpace(baselineRun))
		}
		if autoApply {
			args = append(args, "--auto-apply")
		}
		if llmJudge {
			args = append(args, "--llm-judge")
		}
		if failFirstJudge {
			args = append(args, "--fail-first-judge")
		}
		if offline {
			args = append(args, "--offline")
		}
	case "integrate":
		args = append(args, "integrate")
		addCfg()
		if strings.TrimSpace(workDir) != "" {
			args = append(args, "--work-dir", strings.TrimSpace(workDir))
		}
		if strings.TrimSpace(integrateBranch) != "" {
			args = append(args, "--branch", strings.TrimSpace(integrateBranch))
		}
	case "pack-workspace":
		args = append(args, "pack-workspace")
		if configPath != "" {
			args = append(args, "--config", configPath)
		}
		if offline {
			args = append(args, "--no-fetch")
		}
	case "promote-curator":
		args = append(args, "promote", "plan", "--mode", "curator")
		if configPath != "" {
			args = append(args, "--config", configPath)
		}
		if len(lessonIDs) > 0 {
			args = append(args, "--ids", strings.Join(lessonIDs, ","))
		}
		if offline {
			args = append(args, "--offline")
		}
	default:
		return nil
	}
	return args
}

func (s *Server) handleJobEvents(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	history, status, ch, unsub, ok := s.jobs.Subscribe(id)
	if !ok {
		writeError(w, http.StatusNotFound, "job not found")
		return
	}
	defer unsub()

	flusher, okF := w.(http.Flusher)
	if !okF {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	sendEv := func(ev JobEvent) {
		b, _ := json.Marshal(ev)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		flusher.Flush()
	}

	for _, ln := range history {
		sendEv(JobEvent{Type: "log", Line: ln})
	}
	if ch == nil {
		sendEv(JobEvent{Type: "status", Status: status})
		return
	}
	sawStatus := false
	for {
		select {
		case <-r.Context().Done():
			return
		case ev, open := <-ch:
			if !open {
				if !sawStatus {
					if snap, ok := s.jobs.Get(id); ok {
						sendEv(JobEvent{
							Type:   "status",
							Time:   snap.FinishedAt,
							Status: snap.Status,
							Error:  snap.Error,
						})
					}
				}
				return
			}
			if ev.Type == "status" {
				sawStatus = true
			}
			sendEv(ev)
		}
	}
}

func (s *Server) handleListEvals(w http.ResponseWriter, _ *http.Request) {
	cfg, baseDir := s.currentConfig()
	outDir := config.ResolveConfigPath(baseDir, cfg.Eval.OutputDir)
	if outDir == "" {
		outDir = filepath.Join(cfg.ToRuntime(baseDir).RunsDir, "evals")
	}
	items, err := eval.DiscoverEvals(outDir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"evals": items})
}

func (s *Server) handleGetEval(w http.ResponseWriter, r *http.Request) {
	cfg, baseDir := s.currentConfig()
	outDir := config.ResolveConfigPath(baseDir, cfg.Eval.OutputDir)
	if outDir == "" {
		outDir = filepath.Join(cfg.ToRuntime(baseDir).RunsDir, "evals")
	}
	id := filepath.Base(r.PathValue("id"))
	jp, err := containPath(outDir, filepath.Join(outDir, id, "eval_report.json"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	rep, err := eval.LoadSavedReport(jp)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"report":   rep,
		"markdown": eval.RenderMarkdown(rep),
	})
}

func (s *Server) handleCompareEvals(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Runs []struct {
			Kind  string `json:"kind"`
			ID    string `json:"id"`
			Path  string `json:"path"`
			Label string `json:"label"`
		} `json:"runs"`
		Save bool `json:"save"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(req.Runs) < 2 {
		writeError(w, http.StatusBadRequest, "select at least two runs to compare")
		return
	}

	cfg, baseDir := s.currentConfig()
	runsDir := cfg.ToRuntime(baseDir).RunsDir
	snaps := make([]eval.RunSnapshot, 0, len(req.Runs))
	for _, item := range req.Runs {
		var dir string
		var err error
		if item.Kind != "" && item.ID != "" {
			dir, err = s.resolveRunDir(item.Kind, item.ID)
		} else {
			dir, err = containPath(runsDir, item.Path)
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		snap, lErr := eval.LoadRunSnapshot(dir, item.Label)
		if lErr != nil {
			writeError(w, http.StatusNotFound, lErr.Error())
			return
		}
		snaps = append(snaps, snap)
	}

	rep := eval.CompareRuns(snaps, eval.CompareOptions{
		MinCoveragePct:        cfg.Eval.MinCoveragePct,
		MaxScoreRegressionPct: cfg.Eval.MaxScoreRegressionPct,
	})
	var jsonPath, mdPath string
	if req.Save {
		outDir := config.ResolveConfigPath(baseDir, cfg.Eval.OutputDir)
		if outDir == "" {
			outDir = filepath.Join(runsDir, "evals")
		}
		var sErr error
		jsonPath, mdPath, sErr = eval.SaveReport(outDir, rep)
		if sErr != nil {
			writeError(w, http.StatusInternalServerError, sErr.Error())
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"report":    rep,
		"markdown":  eval.RenderMarkdown(rep),
		"json_path": jsonPath,
		"md_path":   mdPath,
	})
}

func (s *Server) handleListLibraries(w http.ResponseWriter, r *http.Request) {
	cfg, baseDir := s.currentConfig()
	rt := cfg.ToRuntime(baseDir)
	targetHarness := config.ResolveConfigPath(baseDir, cfg.Promote.TargetHarness)
	includeConfounded := r.URL.Query().Get("include_confounded") == "true"

	libs, err := eval.DiscoverLibraries(rt.RunsDir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var allLessons []eval.LessonCandidate
	for _, lb := range libs {
		jp := findJudgedForLibrary(rt.RunsDir, lb)
		got, eErr := eval.ExtractLessons(eval.ExtractLessonsOptions{
			LibraryRoot:  lb.Path,
			JudgedPath:   jp,
			BaseHarness:  targetHarness,
			Suite:        lb.Suite,
			ExcludePaths: cfg.Promote.ExcludePaths,
		})
		if eErr == nil {
			allLessons = append(allLessons, got...)
		}
	}
	pol := promote.Policy{
		TargetHarness:       targetHarness,
		Mode:                cfg.Promote.Mode,
		MinScoreFrac:        cfg.Promote.MinScoreFrac,
		RequireCIPass:       cfg.Promote.RequireCIPass,
		AllowedVerdicts:     cfg.Promote.AllowedVerdicts,
		MinConfidence:       cfg.Promote.MinConfidence,
		AlwaysOnBudgetBytes: cfg.Promote.AlwaysOnBudgetBytes,
		ExcludePaths:        cfg.Promote.ExcludePaths,
		IncludeConfounded:   includeConfounded,
	}
	filtered := promote.FilterCandidates(allLessons, pol)
	dismissed, _ := promote.LoadDismissedLessons(filepath.Join(rt.RunsDir, "promotions"))

	writeJSON(w, http.StatusOK, map[string]any{
		"libraries":     libs,
		"lessons":       allLessons,
		"eligible":      filtered.Eligible,
		"skipped":       filtered.Skipped,
		"dismissed_ids": dismissed,
	})
}

func (s *Server) handleDismissLesson(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID        string `json:"id"`
		Dismissed bool   `json:"dismissed"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	cfg, baseDir := s.currentConfig()
	promoRoot := filepath.Join(cfg.ToRuntime(baseDir).RunsDir, "promotions")
	s.promoMu.Lock()
	defer s.promoMu.Unlock()
	next, err := promote.SetLessonDismissed(promoRoot, req.ID, req.Dismissed)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"dismissed_ids": next})
}

func (s *Server) handlePrunePromotion(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeleteFiles []string         `json:"delete_files"`
		RemoveLines map[string][]int `json:"remove_lines"`
		Rationale   string           `json:"rationale"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	cfg, baseDir := s.currentConfig()
	rt := cfg.ToRuntime(baseDir)
	targetHarness := config.ResolveConfigPath(baseDir, cfg.Promote.TargetHarness)

	s.promoMu.Lock()
	defer s.promoMu.Unlock()
	prop, err := promote.StagePruneProposal(r.Context(), promote.StagePruneOptions{
		PromotionsRoot:      filepath.Join(rt.RunsDir, "promotions"),
		TargetHarness:       targetHarness,
		DeleteFiles:         req.DeleteFiles,
		RemoveLines:         req.RemoveLines,
		AlwaysOnBudgetBytes: cfg.Promote.AlwaysOnBudgetBytes,
		Rationale:           req.Rationale,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"proposal": prop})
}

func findJudgedForLibrary(runsDir string, lb eval.LibrarySummary) string {
	adaptDir := filepath.Join(runsDir, "adapt")
	entries, err := os.ReadDir(adaptDir)
	if err != nil {
		return ""
	}
	var tagSuffix string
	if idx := strings.Index(lb.Variant, "-agy-"); idx >= 0 {
		tagSuffix = lb.Variant[idx+len("-agy"):]
	}
	for _, ent := range entries {
		if !ent.IsDir() || !strings.HasPrefix(ent.Name(), lb.Suite+"-") {
			continue
		}
		if tagSuffix != "" && !strings.HasSuffix(ent.Name(), tagSuffix) {
			continue
		}
		cand := filepath.Join(adaptDir, ent.Name(), "judged.json")
		if st, sErr := os.Stat(cand); sErr == nil && st.Mode().IsRegular() {
			return cand
		}
	}
	return ""
}

func (s *Server) handleListPromotions(w http.ResponseWriter, _ *http.Request) {
	cfg, baseDir := s.currentConfig()
	promoRoot := filepath.Join(cfg.ToRuntime(baseDir).RunsDir, "promotions")
	props, err := promote.ListProposals(promoRoot)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"promotions": props})
}

func (s *Server) handleGetPromotionLedger(w http.ResponseWriter, _ *http.Request) {
	cfg, baseDir := s.currentConfig()
	promoRoot := filepath.Join(cfg.ToRuntime(baseDir).RunsDir, "promotions")
	entries, err := promote.LoadLedger(promoRoot)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ledger": entries})
}

func (s *Server) handleGetPromotion(w http.ResponseWriter, r *http.Request) {
	cfg, baseDir := s.currentConfig()
	promoRoot := filepath.Join(cfg.ToRuntime(baseDir).RunsDir, "promotions")
	prop, err := promote.LoadProposal(promoRoot, r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, prop)
}

func (s *Server) handlePlanPromotion(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mode              string   `json:"mode"` // "direct" | "curator"
		LessonIDs         []string `json:"lesson_ids"`
		Files             []string `json:"files"`
		IncludeConfounded bool     `json:"include_confounded"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	cfg, baseDir := s.currentConfig()
	if mode == "" {
		mode = cfg.Promote.Mode
	}
	if mode == "" {
		mode = "direct"
	}

	// Curator mode runs an LLM session -> dispatch asynchronously via JobManager for SSE streaming.
	if mode == "curator" {
		args := buildJobCLIArgs(s.configPath, "promote-curator", "", nil, "", "", "", "", "", "", 0, 0, 0, false, false, false, false, false, false, req.LessonIDs)
		job, err := s.jobs.Start("promote-curator", args)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"async": true, "job": job})
		return
	}

	rt := cfg.ToRuntime(baseDir)
	targetHarness := config.ResolveConfigPath(baseDir, cfg.Promote.TargetHarness)
	libs, err := eval.DiscoverLibraries(rt.RunsDir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var allLessons []eval.LessonCandidate
	for _, lb := range libs {
		got, eErr := eval.ExtractLessons(eval.ExtractLessonsOptions{
			LibraryRoot:  lb.Path,
			JudgedPath:   findJudgedForLibrary(rt.RunsDir, lb),
			BaseHarness:  targetHarness,
			Suite:        lb.Suite,
			ExcludePaths: cfg.Promote.ExcludePaths,
		})
		if eErr == nil {
			allLessons = append(allLessons, got...)
		}
	}

	pol := promote.Policy{
		TargetHarness:       targetHarness,
		Mode:                "direct",
		MinScoreFrac:        cfg.Promote.MinScoreFrac,
		RequireCIPass:       cfg.Promote.RequireCIPass,
		AllowedVerdicts:     cfg.Promote.AllowedVerdicts,
		MinConfidence:       cfg.Promote.MinConfidence,
		AlwaysOnBudgetBytes: cfg.Promote.AlwaysOnBudgetBytes,
		ExcludePaths:        cfg.Promote.ExcludePaths,
		IncludeConfounded:   req.IncludeConfounded,
		SelectedIDs:         req.LessonIDs,
		SelectedFiles:       req.Files,
	}
	filtered := promote.FilterCandidates(allLessons, pol)
	if len(filtered.Eligible) == 0 {
		writeError(w, http.StatusBadRequest, "no eligible lessons matched selection/policy")
		return
	}

	s.promoMu.Lock()
	defer s.promoMu.Unlock()
	prop, err := promote.StageProposal(r.Context(), promote.StageOptions{
		PromotionsRoot: filepath.Join(rt.RunsDir, "promotions"),
		Policy:         pol,
		Candidates:     filtered.Eligible,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"async": false, "proposal": prop})
}

func (s *Server) handleApplyPromotion(w http.ResponseWriter, r *http.Request) {
	cfg, baseDir := s.currentConfig()
	promoRoot := filepath.Join(cfg.ToRuntime(baseDir).RunsDir, "promotions")
	s.promoMu.Lock()
	defer s.promoMu.Unlock()
	prop, err := promote.ApplyProposal(r.Context(), promoRoot, r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, prop)
}

func (s *Server) handleRollbackPromotion(w http.ResponseWriter, r *http.Request) {
	cfg, baseDir := s.currentConfig()
	promoRoot := filepath.Join(cfg.ToRuntime(baseDir).RunsDir, "promotions")
	s.promoMu.Lock()
	defer s.promoMu.Unlock()
	prop, err := promote.RollbackProposal(promoRoot, r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, prop)
}

func (s *Server) harnessesRoot() string {
	_, baseDir := s.currentConfig()
	return filepath.Join(baseDir, "harnesses")
}

func (s *Server) handleListHarnesses(w http.ResponseWriter, _ *http.Request) {
	hRoot := s.harnessesRoot()
	entries, err := os.ReadDir(hRoot)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"harnesses": []any{}})
		return
	}
	surf := tree.AgySurface()
	var items []map[string]any
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		dir := filepath.Join(hRoot, ent.Name())
		tr, _, rErr := tree.ReadTree(surf, dir)
		if rErr != nil {
			continue
		}
		onBytes := tree.AlwaysOnSize(surf, tree.AlwaysOnText(surf, tr))
		items = append(items, map[string]any{
			"name":            ent.Name(),
			"path":            dir,
			"file_count":      len(tr),
			"inventory":       library.Inventory(surf, tr),
			"always_on_bytes": onBytes,
			"always_on_max":   surf.AlwaysOnMax,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"harnesses": items})
}

func (s *Server) handleGetHarness(w http.ResponseWriter, r *http.Request) {
	hRoot := s.harnessesRoot()
	name := filepath.Base(r.PathValue("name"))
	dir, err := containPath(hRoot, filepath.Join(hRoot, name))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	surf := tree.AgySurface()
	tr, rejected, err := tree.ReadTree(surf, dir)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	files := make([]string, 0, len(tr))
	for k := range tr {
		files = append(files, k)
	}
	slices.Sort(files)
	onBytes := tree.AlwaysOnSize(surf, tree.AlwaysOnText(surf, tr))
	writeJSON(w, http.StatusOK, map[string]any{
		"name":            name,
		"path":            dir,
		"files":           files,
		"contents":        tr,
		"rejected":        rejected,
		"inventory":       library.Inventory(surf, tr),
		"always_on_bytes": onBytes,
		"always_on_max":   surf.AlwaysOnMax,
	})
}

func (s *Server) handlePutHarnessFile(w http.ResponseWriter, r *http.Request) {
	hRoot := s.harnessesRoot()
	name := filepath.Base(r.PathValue("name"))
	dir, err := containPath(hRoot, filepath.Join(hRoot, name))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var req struct {
		Path    string `json:"path"`
		Content string `json:"content"`
		Delete  bool   `json:"delete"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	surf := tree.AgySurface()
	norm, err := tree.NormalizeRel(req.Path)
	if err != nil || !tree.IsAllowed(surf, norm) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("path %q is not on the editable harness surface", req.Path))
		return
	}

	s.promoMu.Lock()
	defer s.promoMu.Unlock()

	tr, _, err := tree.ReadTree(surf, dir)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if req.Delete {
		delete(tr, norm)
	} else {
		tr[norm] = req.Content
	}
	if err := tree.WriteTree(surf, tr, dir, false); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	onBytes := tree.AlwaysOnSize(surf, tree.AlwaysOnText(surf, tr))
	writeJSON(w, http.StatusOK, map[string]any{
		"saved":           true,
		"path":            norm,
		"always_on_bytes": onBytes,
		"always_on_max":   surf.AlwaysOnMax,
	})
}

func (s *Server) handleValidateHarness(w http.ResponseWriter, r *http.Request) {
	hRoot := s.harnessesRoot()
	name := filepath.Base(r.PathValue("name"))
	dir, err := containPath(hRoot, filepath.Join(hRoot, name))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	surf := tree.AgySurface()
	tr, rejected, err := tree.ReadTree(surf, dir)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	vs := promote.ValidateStagedTree(r.Context(), surf, tr, tr, surf.AlwaysOnMax)
	if len(rejected) > 0 {
		vs.Valid = false
		vs.Errors = append(vs.Errors, fmt.Sprintf("off-surface files: %v", rejected))
	}
	writeJSON(w, http.StatusOK, vs)
}
