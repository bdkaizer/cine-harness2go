package mcpcine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/atif"
	"github.com/bdkaizer/cine-harness2go/internal/bench/godev"
	"github.com/bdkaizer/cine-harness2go/internal/config"
	"github.com/bdkaizer/cine-harness2go/internal/mailbox"
	"github.com/bdkaizer/cine-harness2go/internal/preflight"
	"github.com/bdkaizer/cine-harness2go/internal/procx"
)

type workerDispatchArgs struct {
	MailboxTaskID string   `json:"mailbox_task_id"`
	Repo          string   `json:"repo"`
	Branch        string   `json:"branch"`
	Title         string   `json:"title"`
	Prompt        string   `json:"prompt"`
	Seeds         []string `json:"seeds"`
	RunCI         *bool    `json:"run_ci"`
	MaxWallSec    int      `json:"max_wall_sec"`
	PreviewToken  string   `json:"preview_token"`
	ApprovalID    string   `json:"approval_id"`
	ApprovalCode  string   `json:"approval_code"`
}

// evaluateWorkerDispatchGate runs synchronously BEFORE spawning an async MCP
// Task so Tier 1 (`preview_required` + `preview_token`) and Tier 2
// (`approval_required` + `approval_id`) pauses return immediately to the caller
// without creating orphan background tasks!
func evaluateWorkerDispatchGate(ctx context.Context, s *Server, raw json.RawMessage) (*toolOutput, error) {
	if s.role != RoleOrchestrator {
		return nil, ErrForbidden
	}
	var a workerDispatchArgs
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	mbTaskID := strings.TrimSpace(a.MailboxTaskID)
	repo := strings.TrimSpace(a.Repo)
	prompt := strings.TrimSpace(a.Prompt)
	if mbTaskID == "" && (repo == "" || prompt == "") {
		return nil, fmt.Errorf("either mailbox_task_id or (repo and prompt) is required")
	}

	var rep *preflight.Report
	if mbTaskID != "" && strings.TrimSpace(s.opts.MailboxDir) != "" {
		if mb, mErr := mailbox.Open(s.opts.MailboxDir, s.now); mErr == nil {
			if tk, tErr := mb.Task(mbTaskID); tErr == nil {
				repo = tk.Repo
				rep = tk.Preflight
			}
		}
	}
	if rep == nil && len(a.Seeds) > 0 && repo != "" {
		for _, sym := range a.Seeds {
			if !preflight.ValidSymbol(strings.TrimSpace(sym)) {
				return nil, fmt.Errorf("invalid seed symbol %q", sym)
			}
		}
		g, _ := s.resolveGraph()
		r, err := preflight.Analyze(ctx, g, preflight.Task{
			ID:    "dispatch-gate",
			Repo:  repo,
			Seeds: a.Seeds,
		}, preflight.DefaultDepth)
		if err == nil {
			rep = &r
		}
	}

	// Without seeds on an ad-hoc dispatch, only evaluate if preflight report exists.
	if rep == nil {
		return nil, nil
	}

	runCI := true
	if a.RunCI != nil {
		runCI = *a.RunCI
	}
	digest := CanonicalArgsDigest("worker.dispatch", map[string]any{
		"mailbox_task_id": mbTaskID,
		"repo":            repo,
		"branch":          strings.TrimSpace(a.Branch),
		"title":           strings.TrimSpace(a.Title),
		"prompt":          prompt,
		"seeds":           a.Seeds,
		"run_ci":          runCI,
	})
	preview := map[string]any{
		"repo":        repo,
		"size":        rep.Size,
		"cross_repo":  rep.CrossRepo,
		"degraded":    rep.Degraded,
		"warning":     rep.Warning,
		"repos":       rep.Repos,
		"files":       rep.Files[:min(24, len(rep.Files))],
		"total_files": len(rep.Files) + rep.TruncatedFiles,
	}

	// Tier 2 Hard Human Gate: cross-repo blast radius (`CrossRepo == true`).
	if rep.CrossRepo && !s.opts.AutoApproveRisky {
		if strings.TrimSpace(a.ApprovalID) == "" {
			preview["reason"] = "cross_repo_blast_radius"
			out, err := s.stageHumanApproval(
				"worker.dispatch",
				repo,
				fmt.Sprintf("Cross-repo worker.dispatch touching %s (%d files)", strings.Join(rep.Repos, ", "), len(rep.Files)+rep.TruncatedFiles),
				digest,
				preview,
			)
			if err != nil {
				return nil, err
			}
			return &out, nil
		}
		if err := s.vault.VerifyAndConsume(a.ApprovalID, a.ApprovalCode, "worker.dispatch", digest); err != nil {
			return nil, err
		}
		return nil, nil
	}

	// Tier 1 Agent Self-Check (`preview_token`): single-repo `Size == "M" | "L"` or `Degraded`.
	if rep.Degraded || rep.Size == "M" || rep.Size == "L" {
		if strings.TrimSpace(a.PreviewToken) == "" {
			preview["reason"] = "non_trivial_blast_radius"
			out, err := s.issuePreviewToken(
				"worker.dispatch",
				fmt.Sprintf("Blast radius `%s` (%d files, degraded=%v) on `%s` — inspect affected files below and re-call with `preview_token` to confirm.",
					rep.Size, len(rep.Files)+rep.TruncatedFiles, rep.Degraded, repo),
				digest,
				preview,
			)
			if err != nil {
				return nil, err
			}
			return &out, nil
		}
		if err := s.vault.VerifyPreviewToken(a.PreviewToken, "worker.dispatch", digest); err != nil {
			return nil, err
		}
	}

	// Tier 0: Size == "S" single-repo -> fast 1-shot!
	return nil, nil
}

func runWorkerDispatch(ctx context.Context, s *Server, args json.RawMessage, th *TaskHandle) (toolOutput, error) {
	if s.role != RoleOrchestrator {
		return toolOutput{}, ErrForbidden
	}
	var a workerDispatchArgs
	if err := decode(args, &a); err != nil {
		return toolOutput{}, err
	}
	runCI := true
	if a.RunCI != nil {
		runCI = *a.RunCI
	}
	req := WorkerDispatchRequest{
		MailboxTaskID: strings.TrimSpace(a.MailboxTaskID),
		Repo:          strings.TrimSpace(a.Repo),
		Branch:        strings.TrimSpace(a.Branch),
		Title:         strings.TrimSpace(a.Title),
		Prompt:        strings.TrimSpace(a.Prompt),
		Seeds:         a.Seeds,
		RunCI:         runCI,
		MaxWallSec:    a.MaxWallSec,
	}
	if req.MailboxTaskID == "" && (req.Repo == "" || req.Prompt == "") {
		return toolOutput{}, fmt.Errorf("either mailbox_task_id or (repo and prompt) is required")
	}

	runner := s.opts.WorkerRunner
	if runner == nil {
		runner = defaultSupervisedWorkerRunner
	}
	res, err := runner(ctx, s, req, th)
	if err != nil {
		return toolOutput{Data: res}, err
	}
	summary := fmt.Sprintf("Worker session `%s` on task `%s` (%s) finished with status **%s**.",
		res.SessionID, res.TaskID, res.Repo, res.Status)
	if res.PatchPath != "" {
		summary += fmt.Sprintf(" Patch: `%s`.", filepath.Base(res.PatchPath))
	}
	return toolOutput{
		Summary: summary,
		Data:    res,
		IsError: res.Status != "completed",
	}, nil
}

func runWorkerTaskStatus(ctx context.Context, s *Server, args json.RawMessage, _ *TaskHandle) (toolOutput, error) {
	if s.role != RoleOrchestrator {
		return toolOutput{}, ErrForbidden
	}
	var a struct {
		TaskID          string `json:"task_id"`
		WaitMS          int    `json:"wait_ms"`
		WakeOnMilestone *bool  `json:"wake_on_milestone"`
	}
	if err := decode(args, &a); err != nil {
		return toolOutput{}, err
	}
	wakeMS := true
	if a.WakeOnMilestone != nil {
		wakeMS = *a.WakeOnMilestone
	}
	v, err := s.tasks.Get(ctx, strings.TrimSpace(a.TaskID), a.WaitMS, wakeMS)
	if err != nil {
		return toolOutput{}, err
	}
	summary := fmt.Sprintf("Task `%s` status: **%s** — %s", v.TaskID, v.Status, v.StatusMessage)
	return toolOutput{Summary: summary, Data: v}, nil
}

func runWorkerTaskCancel(ctx context.Context, s *Server, args json.RawMessage, _ *TaskHandle) (toolOutput, error) {
	if s.role != RoleOrchestrator {
		return toolOutput{}, ErrForbidden
	}
	var a struct {
		TaskID       string `json:"task_id"`
		Reason       string `json:"reason"`
		PreviewToken string `json:"preview_token"`
		ApprovalID   string `json:"approval_id"`
		ApprovalCode string `json:"approval_code"`
	}
	if err := decode(args, &a); err != nil {
		return toolOutput{}, err
	}
	tid := strings.TrimSpace(a.TaskID)
	reason := strings.TrimSpace(a.Reason)

	cur, err := s.tasks.Get(ctx, tid, 0, false)
	if err != nil {
		return toolOutput{}, err
	}

	// 3-Rung Gate on active `working` tasks based on accumulated milestones:
	//   0 milestones    -> Tier 0 (1-shot immediate cancel)
	//   1..2 milestones -> Tier 1 (preview_token 2-phase agent check)
	//   >= 3 milestones -> Tier 2 (out-of-band Human Gate approval_id)
	if cur.Status == TaskStatusWorking {
		msCount := len(cur.Milestones)
		digest := CanonicalArgsDigest("worker.task_cancel", map[string]any{
			"task_id": tid,
		})
		preview := map[string]any{
			"task_id":         tid,
			"tool_name":       cur.ToolName,
			"status_message":  cur.StatusMessage,
			"milestone_count": msCount,
			"milestones":      cur.Milestones,
		}
		if msCount >= 3 && !s.opts.AutoApproveRisky {
			if strings.TrimSpace(a.ApprovalID) == "" {
				preview["reason"] = "active_deep_worker_cancel"
				return s.stageHumanApproval(
					"worker.task_cancel",
					"",
					fmt.Sprintf("Cancel active worker task %s with %d recorded milestones", tid, msCount),
					digest,
					preview,
				)
			}
			if vErr := s.vault.VerifyAndConsume(a.ApprovalID, a.ApprovalCode, "worker.task_cancel", digest); vErr != nil {
				return toolOutput{}, vErr
			}
		} else if msCount >= 1 {
			if strings.TrimSpace(a.PreviewToken) == "" {
				preview["reason"] = "active_worker_cancel_preview"
				return s.issuePreviewToken(
					"worker.task_cancel",
					fmt.Sprintf("Task `%s` is actively working (%d milestone(s): %q) — review milestones and re-call with `preview_token` to cancel.",
						tid, msCount, cur.StatusMessage),
					digest,
					preview,
				)
			}
			if vErr := s.vault.VerifyPreviewToken(a.PreviewToken, "worker.task_cancel", digest); vErr != nil {
				return toolOutput{}, vErr
			}
		}
	}

	v, err := s.tasks.Cancel(tid, reason)
	if err != nil {
		return toolOutput{}, err
	}
	// Also revoke the underlying mailbox lease if this task already claimed one.
	if v.MailboxTaskID != "" && strings.TrimSpace(s.opts.MailboxDir) != "" {
		if mb, mErr := mailbox.Open(s.opts.MailboxDir, s.now); mErr == nil {
			_, _ = mb.Cancel(v.MailboxTaskID, reason)
		}
	}
	summary := fmt.Sprintf("Cancelled task `%s` (`%s`).", v.TaskID, v.Status)
	return toolOutput{Summary: summary, Data: v}, nil
}

func defaultSupervisedWorkerRunner(ctx context.Context, s *Server, req WorkerDispatchRequest, th *TaskHandle) (WorkerDispatchResult, error) {
	mbRoot := strings.TrimSpace(s.opts.MailboxDir)
	if mbRoot == "" {
		mbRoot = filepath.Join(os.TempDir(), "charness-mcp-mailbox")
	}
	mb, err := mailbox.Open(mbRoot, s.now)
	if err != nil {
		return WorkerDispatchResult{}, err
	}

	taskID := req.MailboxTaskID
	if taskID == "" {
		taskID = fmt.Sprintf("mcp-%d", s.now().UTC().UnixNano())
		var rep *preflight.Report
		if len(req.Seeds) > 0 {
			g, _ := s.resolveGraph()
			if r, pErr := preflight.Analyze(ctx, g, preflight.Task{ID: taskID, Repo: req.Repo, Seeds: req.Seeds}, preflight.DefaultDepth); pErr == nil {
				rep = &r
			}
		}
		tk := mailbox.Task{
			TaskID:    taskID,
			Repo:      req.Repo,
			Branch:    req.Branch,
			Title:     req.Title,
			Brief:     req.Prompt,
			Preflight: rep,
		}
		if err := mb.Post(tk); err != nil {
			return WorkerDispatchResult{}, err
		}
	}

	host, _ := os.Hostname()
	sid := fmt.Sprintf("mcpw-%d-%s", os.Getpid(), strconv.FormatInt(s.now().UTC().UnixNano(), 36))

	workRoot, err := os.MkdirTemp("", "charness-mcp-work-")
	if err != nil {
		return WorkerDispatchResult{}, err
	}
	defer func() { _ = os.RemoveAll(workRoot) }()
	wsDir := filepath.Join(workRoot, "ws")

	env := &atif.Environment{OS: runtime.GOOS, Arch: runtime.GOARCH, Cwd: wsDir}
	sess, task, err := mb.StartSession(taskID, sid, host, atif.AgentMetadata{Name: "cine-mcp-worker", Role: "worker"}, env)
	if err != nil {
		return WorkerDispatchResult{}, err
	}
	defer func() { _ = sess.Close() }()

	if th != nil {
		th.BindSession(sid, task.TaskID)
		th.UpdateStatus("claimed " + task.TaskID + " for " + task.Repo)
	}

	maxWall := mailbox.DefaultMaxWall
	if req.MaxWallSec > 0 {
		maxWall = time.Duration(req.MaxWallSec) * time.Second
	}
	sup, err := mailbox.NewSupervisor(sess, mailbox.WatchdogConfig{MaxWall: maxWall})
	if err != nil {
		_ = sess.Abort("supervisor_init", err.Error(), true)
		return WorkerDispatchResult{}, err
	}

	var exportedPatch, exportedMeta string
	var changedFiles []string
	var ciPassed bool

	status, runErr := sup.Run(ctx, func(wctx context.Context, rep mailbox.ActivityReporter) (mailbox.Outcome, error) {
		bridge := &teeActivityReporter{primary: rep, th: th}
		sb, _ := mailbox.StartSidebandServer(bridge)
		if sb != nil {
			defer func() { _ = sb.Close() }()
		}

		// Clone isolated working tree from local checkout or /tmp/cine-bundles/<repo>.bundle.
		bridge.Milestone("cloning isolated workspace for "+task.Repo, true)
		srcClone, err := s.resolveCloneSource(task.Repo)
		if err != nil {
			return mailbox.Outcome{}, err
		}
		cloneRes, cErr := procx.Run(wctx, procx.Spec{
			Bin:     "git",
			Args:    []string{"clone", "--quiet", srcClone, wsDir},
			Timeout: 2 * time.Minute,
		})
		if cErr != nil || cloneRes.ExitCode != 0 {
			return mailbox.Outcome{}, fmt.Errorf("git clone %s: %s", srcClone, strings.TrimSpace(cloneRes.Stderr))
		}
		baseSHA, _ := gitTreeFingerprint(wctx, wsDir)

		bin := strings.TrimSpace(s.opts.AgyBin)
		if bin == "" {
			bin = "agy"
		}
		model := strings.TrimSpace(s.opts.SolverModel)
		if model == "" {
			model = config.DefaultSolverModel
		}
		var cmdArgs []string
		isCustom := len(req.Command) > 0
		if isCustom {
			bin = req.Command[0]
			cmdArgs = req.Command[1:]
		} else {
			cmdArgs = []string{
				"-p", task.Brief,
				"--output-format", "stream-json",
				"--model", model,
				"--dangerously-skip-permissions",
				"--print-timeout", fmt.Sprintf("%ds", max(60, int(maxWall.Seconds()))),
			}
		}

		childEnv := append(os.Environ(),
			"GOWORK=off",
			"CHARNESS_TASK_ID="+task.TaskID,
			"CHARNESS_SESSION_ID="+sid,
			"CHARNESS_TASK_REPO="+task.Repo,
		)
		if sb != nil {
			childEnv = append(childEnv, mailbox.SidebandEnvVar+"="+sb.SocketPath())
		}

		if isCustom {
			bridge.EnterTool(filepath.Base(bin), strings.Join(cmdArgs, " "))
		}
		res, execErr := procx.Run(wctx, procx.Spec{
			Bin:  bin,
			Args: cmdArgs,
			Dir:  wsDir,
			Env:  childEnv,
			OnStart: func(pgid int) {
				bridge.SetPGID(pgid)
			},
			OnOutput: func(n int) {
				bridge.TouchOutput(n)
			},
			OnStdoutLine: func(line string) {
				mailbox.ParseAgyStreamLine(line, bridge)
			},
		})
		bridge.SetPGID(0)
		if isCustom {
			bridge.ExitTool(filepath.Base(bin))
		}
		if wctx.Err() != nil {
			return mailbox.Outcome{}, wctx.Err()
		}
		if execErr != nil {
			return mailbox.Outcome{}, execErr
		}
		if res.ExitCode != 0 {
			return mailbox.Outcome{}, fmt.Errorf("worker exited %d: %s", res.ExitCode, strings.TrimSpace(res.Stderr))
		}

		var ciExit *int
		if req.RunCI {
			bridge.EnterTool("scripts/ci.sh", "verifying "+task.Repo)
			ciRes, ciErr := procx.Run(wctx, procx.Spec{
				Bin:  "bash",
				Args: []string{"scripts/ci.sh"},
				Dir:  wsDir,
				Env:  ciEnv(),
				OnStart: func(pgid int) {
					bridge.SetPGID(pgid)
				},
				OnOutput: func(n int) {
					bridge.TouchOutput(n)
				},
			})
			bridge.SetPGID(0)
			bridge.ExitTool("scripts/ci.sh")
			if wctx.Err() != nil {
				return mailbox.Outcome{}, wctx.Err()
			}
			if ciErr != nil {
				return mailbox.Outcome{}, ciErr
			}
			code := ciRes.ExitCode
			ciExit = &code
			ciPassed = code == 0
		}

		patchPath, files, hErr := harvestWorkspacePatch(wctx, wsDir, baseSHA, workRoot)
		if hErr != nil {
			return mailbox.Outcome{CIExit: ciExit}, hErr
		}
		changedFiles = files
		if patchPath != "" && strings.TrimSpace(s.opts.OutDir) != "" && (!req.RunCI || ciPassed) {
			branch := task.Branch
			if branch == "" {
				branch = "feat/" + task.TaskID
			}
			title := task.Title
			if title == "" {
				title = fmt.Sprintf("feat(%s): %s", task.Repo, task.TaskID)
			}
			exportedPatch, exportedMeta, _ = godev.ExportGemPatch(godev.GemExportOptions{
				OutDir:          s.opts.OutDir,
				RepoName:        task.Repo,
				Branch:          branch,
				BaseSHA:         baseSHA,
				FormatPatchPath: patchPath,
				PRTitle:         title,
				CIPassed:        ciPassed,
				Timestamp:       s.now().UTC(),
			})
		}

		return mailbox.Outcome{
			PatchPath: patchPath,
			CIExit:    ciExit,
			Note:      "completed under cine-mcp supervision",
		}, nil
	})

	finalPatch := exportedPatch
	if finalPatch == "" && status == "completed" {
		finalPatch = sess.PatchPath()
	}
	out := WorkerDispatchResult{
		SessionID: sid,
		TaskID:    task.TaskID,
		Repo:      task.Repo,
		Branch:    task.Branch,
		Status:    status,
		PatchPath: finalPatch,
		MetaPath:  exportedMeta,
		CIPassed:  ciPassed,
		Changed:   changedFiles,
		Summary:   sess.Summary(5),
	}
	if runErr != nil {
		if errors.Is(runErr, context.Canceled) {
			out.Status = TaskStatusCancelled
		}
		return out, runErr
	}
	return out, nil
}

func (s *Server) resolveCloneSource(repo string) (string, error) {
	if dir, err := s.reg.RepoDir(repo); err == nil {
		if _, stErr := os.Stat(filepath.Join(dir, ".git")); stErr == nil {
			return dir, nil
		}
	}
	bundlesDir := strings.TrimSpace(s.opts.BundlesDir)
	if bundlesDir == "" {
		bundlesDir = "/tmp/cine-bundles"
	}
	bundlePath := filepath.Join(bundlesDir, repo+".bundle")
	if st, err := os.Stat(bundlePath); err == nil && st.Mode().IsRegular() {
		return bundlePath, nil
	}
	return "", fmt.Errorf("no git checkout or bundle found for %q", repo)
}

func harvestWorkspacePatch(ctx context.Context, wsDir, baseSHA, scratchDir string) (string, []string, error) {
	if baseSHA == "" {
		return "", nil, nil
	}
	headSHA, _ := gitTreeFingerprint(ctx, wsDir)
	var patchText string
	if headSHA != "" && headSHA != baseSHA {
		fp, err := procx.Run(ctx, procx.Spec{
			Bin:     "git",
			Args:    []string{"format-patch", "--stdout", "--binary", baseSHA + "..HEAD"},
			Dir:     wsDir,
			Timeout: 30 * time.Second,
		})
		if err != nil || fp.ExitCode != 0 {
			return "", nil, fmt.Errorf("git format-patch: %s", strings.TrimSpace(fp.Stderr))
		}
		patchText = fp.Stdout
	} else {
		df, err := procx.Run(ctx, procx.Spec{
			Bin:     "git",
			Args:    []string{"diff", "--binary", baseSHA},
			Dir:     wsDir,
			Timeout: 30 * time.Second,
		})
		if err != nil || df.ExitCode != 0 {
			return "", nil, fmt.Errorf("git diff: %s", strings.TrimSpace(df.Stderr))
		}
		patchText = df.Stdout
	}
	if len(bytes.TrimSpace([]byte(patchText))) == 0 {
		return "", nil, nil
	}
	nm, _ := procx.Run(ctx, procx.Spec{
		Bin:     "git",
		Args:    []string{"diff", "--name-only", baseSHA},
		Dir:     wsDir,
		Timeout: 10 * time.Second,
	})
	var files []string
	for ln := range strings.SplitSeq(nm.Stdout, "\n") {
		if f := strings.TrimSpace(ln); f != "" {
			files = append(files, f)
		}
	}
	dst := filepath.Join(scratchDir, "deliverable.patch")
	if err := os.WriteFile(dst, []byte(patchText), 0o600); err != nil {
		return "", files, err
	}
	return dst, files, nil
}

type teeActivityReporter struct {
	primary mailbox.ActivityReporter
	th      *TaskHandle
}

func (t *teeActivityReporter) SetPGID(pgid int)     { t.primary.SetPGID(pgid) }
func (t *teeActivityReporter) TouchOutput(n int)    { t.primary.TouchOutput(n) }
func (t *teeActivityReporter) ExitTool(tool string) { t.primary.ExitTool(tool) }
func (t *teeActivityReporter) TouchModel(detail string) {
	t.primary.TouchModel(detail)
	if detail != "" && t.th != nil {
		t.th.UpdateStatus(detail)
	}
}
func (t *teeActivityReporter) EnterTool(name, detail string) {
	t.primary.EnterTool(name, detail)
	if t.th != nil {
		msg := "tool: " + name
		if detail != "" {
			msg += " — " + detail
		}
		t.th.UpdateStatus(msg)
	}
}
func (t *teeActivityReporter) Milestone(status string, force bool) {
	t.primary.Milestone(status, force)
	if t.th != nil && status != "" {
		t.th.UpdateStatus(status)
	}
}
