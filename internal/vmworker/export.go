package vmworker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/bench/godev"
	"github.com/bdkaizer/cine-harness2go/internal/config"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
	"github.com/bdkaizer/cine-harness2go/internal/fsx"
	"github.com/bdkaizer/cine-harness2go/internal/mcpcine"
	"github.com/bdkaizer/cine-harness2go/internal/procx"
	"github.com/bdkaizer/cine-harness2go/internal/v3drive"
)

const (
	maxUntrackedFileBytes  = 2 << 20 // 2 MiB guard against accidentally committing scratch binaries/archives
	defaultExportCITimeout = 30 * time.Minute
)

// ExportOptions configures [Export] (`h2go vm export` / `h2go vm pack`).
type ExportOptions struct {
	StageDir          string
	Repo              string   // optional override (auto-inferred from stage state or go.mod)
	Branch            string   // optional override (auto-inherited from stage state or current branch)
	Title             string   // PR / commit title (auto-inherited from stage state / brief / HEAD)
	Body              string   // optional PR body
	BriefPath         string   // optional vm-<id>.md brief override
	DispatchID        string   // optional dispatch ID override
	Notes             string   // optional concise notes for .result.json
	Lessons           []string // repeatable "cue|lesson|evidence" or plain string lessons
	OutDir            string   // output directory (default /tmp/gem-out/<stage-id>)
	StateDir          string   // state directory for stage bookkeeping & ci_receipt vault (default /tmp/h2go/state)
	BaseRef           string   // optional explicit base git ref override (default saved base_sha or main)
	GoPlusStdDir      string   // optional explicit goplus-cmplt/std dir override for gosmt-cmplt check-all.sh GOWORK
	StrictLedgerFence bool     // fail export if shared ledgers (PLAN.md/REVIEW_BACKLOG.md/REVIEW_LEDGER.md) were modified
	SkipCommit        bool     // require working tree to be already committed
	AllowBinary       bool     // allow staging untracked binary or >2 MiB files
	NoResult          bool     // skip emitting <stem>.result.json sidecar
	CITimeout         time.Duration
	HeartbeatInterval time.Duration                                                                                        // 0 defaults to 5m; < 0 disables heartbeat
	EventOut          io.Writer                                                                                            // optional writer for single-line audit events
	CIRunner          func(ctx context.Context, stageDir string, env []string, timeout time.Duration) (int, string, error) // optional test hook
	Now               time.Time
}

// ExportResult summarizes one completed `h2go vm export` run.
type ExportResult struct {
	StageID        string   `json:"stage_id"`
	StageDir       string   `json:"stage_dir"`
	Repo           string   `json:"repo"`
	Branch         string   `json:"branch"`
	BaseSHA        string   `json:"base_sha"`
	HeadSHA        string   `json:"head_sha"`
	DispatchID     string   `json:"dispatch_id,omitempty"`
	CIPassed       bool     `json:"ci_passed"`
	CIReceipt      string   `json:"ci_receipt,omitempty"`
	CoveragePct    float64  `json:"coverage_pct,omitempty"`
	TestPassed     int      `json:"test_passed,omitempty"`
	TestTotal      int      `json:"test_total,omitempty"`
	DurationSec    float64  `json:"duration_sec,omitempty"`
	OutDir         string   `json:"out_dir"`
	PatchPath      string   `json:"patch_path"`
	MetaPath       string   `json:"meta_path"`
	ResultPath     string   `json:"result_path,omitempty"`
	AuditLogPath   string   `json:"audit_log_path,omitempty"`
	OutputFiles    []string `json:"output_files"`
	CleanedFiles   []string `json:"cleaned_files,omitempty"`
	FormattedFiles []string `json:"formatted_files,omitempty"`
	LedgerWarnings []string `json:"ledger_warnings,omitempty"`
}

// Export runs the deterministic single-command VM export pipeline on
// `opts.StageDir`: cleans `.convergence-queue.json*`, formats changed Go files
// (excluding `internal/oracle/` and `runs/`), checks for stray untracked
// binaries, non-destructively creates the target branch if still on `main`,
// runs [mcpcine.AuditWorkspaceDiff], commits changes, runs `scripts/ci.sh` with
// `REQUIRE_LINT=1`, mints a tree-hash `ci_receipt`, and writes `.patch`,
// `.meta.json`, and (unless `NoResult`) `.result.json` into a per-stage output
// directory.
func Export(ctx context.Context, opts ExportOptions) (ExportResult, error) {
	nowFn := func() time.Time {
		if !opts.Now.IsZero() {
			return opts.Now.UTC()
		}
		return time.Now().UTC()
	}
	stageDirRaw := strings.TrimSpace(opts.StageDir)
	if stageDirRaw == "" {
		return ExportResult{}, errors.New("vmworker export: stage directory is required")
	}
	stageDir, err := filepath.Abs(stageDirRaw)
	if err != nil {
		return ExportResult{}, fmt.Errorf("vmworker export: resolve stage dir: %w", err)
	}
	if st, sErr := os.Stat(filepath.Join(stageDir, ".git")); sErr != nil || !st.IsDir() {
		return ExportResult{}, fmt.Errorf("vmworker export: %s is not a git checkout", stageDir)
	}

	stateDir := strings.TrimSpace(opts.StateDir)
	if stateDir == "" {
		stateDir = DefaultStateDir
	}
	stageID := filepath.Base(stageDir)
	if !ValidStageID(stageID) {
		return ExportResult{}, fmt.Errorf("vmworker export: stage directory name %q is not a valid stage id", stageID)
	}

	saved, hasSaved, err := LoadStageState(stateDir, stageID)
	if err != nil {
		return ExportResult{}, err
	}

	var (
		repo       = strings.TrimSpace(opts.Repo)
		branch     = strings.TrimSpace(opts.Branch)
		title      = strings.TrimSpace(opts.Title)
		dispatchID = strings.TrimSpace(opts.DispatchID)
		baseRef    = strings.TrimSpace(opts.BaseRef)
	)

	recordFailure := func(e error) (ExportResult, error) {
		_ = AppendAuditEvent(stateDir, stageID, opts.EventOut, AuditEvent{
			Timestamp: nowFn(),
			Host:      "gemvm",
			Stage:     stageID,
			Repo:      repo,
			Branch:    branch,
			Event:     "FAIL",
			Fields:    []AuditKV{{Key: "error", Value: e.Error()}},
		})
		if hasSaved {
			saved.Status = StageStatusFailed
			saved.UpdatedAtUTC = nowFn().Format(time.RFC3339)
			saved.LastError = e.Error()
			_ = SaveStageState(stateDir, saved)
		}
		return ExportResult{}, e
	}

	// Merge metadata: CLI flags > --brief > saved stage state > inferred defaults.

	if bp := strings.TrimSpace(opts.BriefPath); bp != "" {
		fm, bErr := ParseBriefFile(bp)
		if bErr != nil {
			return recordFailure(bErr)
		}
		if repo == "" {
			repo = fm.Repo
		}
		if branch == "" {
			branch = fm.Branch
		}
		if title == "" {
			title = fm.PRTitle
		}
		if dispatchID == "" {
			dispatchID = fm.DispatchID
		}
		if baseRef == "" && fm.BaseSHA != "" {
			baseRef = fm.BaseSHA
		}
	}
	if hasSaved {
		if repo == "" {
			repo = saved.Repo
		}
		if branch == "" {
			branch = saved.Branch
		}
		if title == "" {
			title = saved.PRTitle
		}
		if dispatchID == "" {
			dispatchID = saved.DispatchID
		}
		if baseRef == "" && saved.BaseSHA != "" {
			baseRef = saved.BaseSHA
		}
	}
	if repo == "" {
		repo = inferRepoName(stageDir)
	}
	if err := v3drive.ValidateRepoName(repo); err != nil {
		return recordFailure(fmt.Errorf("vmworker export: cannot determine valid repo name (%w); pass --repo", err))
	}
	if dispatchID != "" && !ValidStageID(dispatchID) {
		return recordFailure(fmt.Errorf("vmworker export: invalid dispatch_id %q", dispatchID))
	}

	curBranch, err := runGitOut(ctx, stageDir, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return recordFailure(fmt.Errorf("vmworker export: current branch: %w", err))
	}
	if branch == "" && curBranch != "" && curBranch != "HEAD" && curBranch != "main" && curBranch != "master" {
		branch = curBranch
	}
	if branch == "" || branch == "main" || branch == "master" {
		return recordFailure(errors.New("vmworker export: target --branch (e.g. feat/my-change or fix/my-bug) is required when exporting from main"))
	}
	if err := v3drive.ValidateRef(branch); err != nil {
		return recordFailure(fmt.Errorf("vmworker export: invalid branch %q: %w", branch, err))
	}
	if baseRef == "" {
		baseRef = "main"
	}
	if !ValidGitRef(baseRef) {
		return recordFailure(fmt.Errorf("vmworker export: invalid base ref %q", baseRef))
	}
	baseSHA, err := runGitOut(ctx, stageDir, "rev-parse", "--verify", "--end-of-options", baseRef+"^{commit}")
	if err != nil {
		return recordFailure(fmt.Errorf("vmworker export: resolve base ref %q: %w", baseRef, err))
	}

	// Step 1: Delete temporary .convergence-queue.json* checkpoint files.
	cleaned, err := cleanConvergenceQueueFiles(stageDir)
	if err != nil {
		return recordFailure(err)
	}

	// Step 2: Run gofmt -s -w strictly on modified/untracked .go files (excluding internal/oracle/ and runs/).
	formatted, err := formatTouchedGoFiles(ctx, stageDir, baseSHA)
	if err != nil {
		return recordFailure(err)
	}

	// Step 3: Guard against accidentally committing stray binary or oversized untracked artifacts.
	if !opts.AllowBinary {
		if bErr := checkUntrackedArtifacts(ctx, stageDir); bErr != nil {
			return recordFailure(bErr)
		}
	}

	// Step 4: Ensure HEAD is on target branch (non-destructively creating it if
	// currently on main/master/detached HEAD or switching/branching on override).
	if curBranch != branch {
		if bErr := ensureBranchCheckedOut(ctx, stageDir, branch); bErr != nil {
			return recordFailure(bErr)
		}
	}

	// Step 5: Run shared Go AST AP-01..05 + answer-free taint + ledger-fence audit.
	auditRes, err := mcpcine.AuditWorkspaceDiff(ctx, mcpcine.WorkspaceDiffAuditOptions{
		Repo:             repo,
		Dir:              stageDir,
		BaseRef:          baseSHA,
		Mode:             godev.StaticAuditModeBlocking,
		CheckWorkerFence: true,
	})
	if err != nil {
		return recordFailure(fmt.Errorf("vmworker export: diff audit: %w", err))
	}
	auditStatus := "OK"
	taintVal := "clean"
	if !auditRes.VerdictClean {
		auditStatus = "BLOCKED"
		taintVal = "dirty"
	} else if auditRes.BlockingCount > 0 {
		auditStatus = "BLOCKED"
	}
	_ = AppendAuditEvent(stateDir, stageID, opts.EventOut, AuditEvent{
		Timestamp: nowFn(),
		Host:      "gemvm",
		Stage:     stageID,
		Repo:      repo,
		Branch:    branch,
		Event:     "AUDIT",
		Fields: []AuditKV{
			{Key: "status", Value: auditStatus},
			{Key: "blocking", Value: strconv.Itoa(auditRes.BlockingCount)},
			{Key: "advisory", Value: strconv.Itoa(auditRes.AdvisoryCount)},
			{Key: "taint", Value: taintVal},
		},
	})
	if !auditRes.VerdictClean {
		return recordFailure(fmt.Errorf("vmworker export: blocked by answer-free taint check: %s", auditRes.VerdictError))
	}
	if auditRes.BlockingCount > 0 {
		return recordFailure(fmt.Errorf("vmworker export: blocked by %d AST static anti-pattern finding(s):\n%s", auditRes.BlockingCount, auditRes.Summary))
	}
	if opts.StrictLedgerFence && len(auditRes.LedgerWarnings) > 0 {
		return recordFailure(fmt.Errorf("vmworker export: blocked by --strict-ledger-fence: %s", strings.Join(auditRes.LedgerWarnings, "; ")))
	}

	// Step 6: Stage and commit changes if working tree has uncommitted edits.
	statusOut, err := runGitOut(ctx, stageDir, "status", "--porcelain=v1", "-uall")
	if err != nil {
		return recordFailure(fmt.Errorf("vmworker export: git status: %w", err))
	}
	if statusOut != "" {
		if opts.SkipCommit {
			return recordFailure(fmt.Errorf("vmworker export: working tree has uncommitted changes with --skip-commit:\n%s", statusOut))
		}
		if title == "" {
			return recordFailure(errors.New("vmworker export: --title is required to commit changes"))
		}
		if err := runGitOK(ctx, stageDir, "add", "-A"); err != nil {
			return recordFailure(fmt.Errorf("vmworker export: git add: %w", err))
		}
		if err := runGitOK(ctx, stageDir, "commit", "-q", "-m", title); err != nil {
			return recordFailure(fmt.Errorf("vmworker export: git commit: %w", err))
		}
	}
	if title == "" {
		if subj, sErr := runGitOut(ctx, stageDir, "log", "-1", "--format=%s"); sErr == nil && subj != "" {
			title = subj
		}
	}
	if title == "" {
		return recordFailure(errors.New("vmworker export: --title is required"))
	}

	preHead, preTree := mcpcine.GitTreeFingerprint(ctx, stageDir)
	if preHead == "" || preHead == baseSHA {
		return recordFailure(fmt.Errorf("vmworker export: no committed changes between %s and HEAD", shortSHA(baseSHA)))
	}

	// Step 7: Run full CI (REQUIRE_LINT=1 BASH_ENV= GOWORK=off bash scripts/ci.sh) and mint ci_receipt.
	ciTimeout := opts.CITimeout
	if ciTimeout <= 0 {
		ciTimeout = defaultExportCITimeout
	}
	hbInterval := opts.HeartbeatInterval
	if hbInterval == 0 {
		hbInterval = DefaultHeartbeatInterval
	}
	stopHB := StartHeartbeat(ctx, hbInterval, func(elapsedSec int) {
		_ = AppendAuditEvent(stateDir, stageID, opts.EventOut, AuditEvent{
			Timestamp: time.Now().UTC(),
			Host:      "gemvm",
			Stage:     stageID,
			Repo:      repo,
			Branch:    branch,
			Event:     "HEARTBEAT",
			Fields: []AuditKV{
				{Key: "phase", Value: "ci"},
				{Key: "elapsed_s", Value: strconv.Itoa(elapsedSec)},
			},
		})
	})
	ciStart := time.Now()
	ciSpec, hasRepoCI := v3drive.ResolveRepoCI(stageDir)
	if !hasRepoCI {
		ciSpec = v3drive.RepoCISpec{
			Label:          "go-test-fallback",
			Bin:            "bash",
			Args:           []string{"-c", "set -euo pipefail; go vet ./... && go test -count=1 ./..."},
			ForceGoWorkOff: true,
			DisplayCmd:     "GOWORK=off BASH_ENV= go vet ./... && go test -count=1 ./...",
		}
	}
	ciEnv := v3drive.BuildRepoCIEnv(buildExportCIEnv(), ciSpec)
	ciEnv = setEnvKV(ciEnv, "H2GO_CI_BASE_REF", baseSHA)
	// When running gosmt-cmplt inside an isolated GemVM /tmp/work/<stage-id> dir,
	// ../goplus-cmplt/std does not sit adjacent to stageDir. Resolve the companion
	// goplus-cmplt/std directory (explicit --goplus-std > adjacent sibling >
	// active/exported goplus-cmplt stage > hydrated DefaultReposRoot base) and
	// synthesize a temporary go.work outside stageDir when needed.
	var tmpGoWork string
	if ciSpec.Label == "scripts/check-all.sh" {
		hasExplicitGoWork := hasNonEmptyEnvValue(ciEnv, "GOWORK")
		if strings.TrimSpace(opts.GoPlusStdDir) != "" || !hasExplicitGoWork {
			candStd, isAdjacent, stdErr := resolveGoPlusStdDir(stageDir, stateDir, opts.GoPlusStdDir, DefaultReposRoot)
			if stdErr != nil {
				stopHB()
				return recordFailure(stdErr)
			}
			if candStd != "" && !isAdjacent {
				if wf, wErr := os.CreateTemp("", "h2go-gosmt-*.work"); wErr == nil {
					tmpGoWork = wf.Name()
					_, _ = fmt.Fprintf(wf, "go 1.26.0\n\nuse (\n\t%s\n\t%s\n)\n", stageDir, candStd)
					_ = wf.Close()
					ciEnv = setEnvKV(ciEnv, "GOWORK", tmpGoWork)
				}
			}
		}
		ciEnv = applyPinnedZ3Env(ciEnv)
	}
	if tmpGoWork != "" {
		defer func() { _ = os.Remove(tmpGoWork) }()
	}
	var (
		ciExit   int
		ciOutput string
	)
	if opts.CIRunner != nil {
		ciExit, ciOutput, err = opts.CIRunner(ctx, stageDir, ciEnv, ciTimeout)
	} else {
		ciRes, runErr := procx.Run(ctx, procx.Spec{
			Bin:     ciSpec.Bin,
			Args:    ciSpec.Args,
			Dir:     stageDir,
			Env:     ciEnv,
			Timeout: ciTimeout,
			Grace:   5 * time.Second,
		})
		ciExit = ciRes.ExitCode
		ciOutput = ciRes.Stdout + ciRes.Stderr
		err = runErr
		if ciRes.TimedOut {
			err = fmt.Errorf("%s timed out after %s", ciSpec.Label, ciTimeout)
		}
	}
	stopHB()
	ciElapsed := int(time.Since(ciStart).Seconds())
	if err != nil && ciExit == 0 {
		return recordFailure(fmt.Errorf("vmworker export: run %s: %w", ciSpec.Label, err))
	}
	if ciExit != 0 {
		_ = AppendAuditEvent(stateDir, stageID, opts.EventOut, AuditEvent{
			Timestamp: nowFn(),
			Host:      "gemvm",
			Stage:     stageID,
			Repo:      repo,
			Branch:    branch,
			Event:     "CI",
			Fields: []AuditKV{
				{Key: "status", Value: "FAIL"},
				{Key: "exit", Value: strconv.Itoa(ciExit)},
				{Key: "elapsed_s", Value: strconv.Itoa(ciElapsed)},
			},
		})
		return recordFailure(fmt.Errorf("vmworker export: %s failed (exit %d):\n%s", ciSpec.Label, ciExit, mcpcine.SummarizeCI(ciOutput, false)))
	}

	postHead, postTree := mcpcine.GitTreeFingerprint(ctx, stageDir)
	if postHead != preHead || postTree != preTree {
		return recordFailure(fmt.Errorf("vmworker export: working tree changed during %s; keep CI side-effect free and retry", ciSpec.Label))
	}

	doneNow := nowFn()
	vault, err := mcpcine.OpenApprovalVault(stateDir, func() time.Time { return doneNow })
	if err != nil {
		return recordFailure(fmt.Errorf("vmworker export: open ci_receipt vault: %w", err))
	}
	receiptTok, err := vault.MintCIReceipt(repo, postHead, postTree, 0)
	if err != nil {
		return recordFailure(fmt.Errorf("vmworker export: mint ci_receipt: %w", err))
	}
	// Verify in-memory with explicit token so concurrent same-repo exports in one VM never race on disk slot.
	if _, ok := vault.VerifyCIReceipt(receiptTok, repo, postHead, postTree); !ok {
		return recordFailure(errors.New("vmworker export: minted ci_receipt failed self-verification"))
	}

	// Step 8: Emit format-patch --binary and export .patch + .meta.json via godev.ExportGemPatch.
	fpRes, err := procx.Run(ctx, procx.Spec{
		Bin:     "git",
		Args:    []string{"format-patch", "--stdout", "--binary", baseSHA + "..HEAD"},
		Dir:     stageDir,
		Timeout: 30 * time.Second,
	})
	if err != nil || fpRes.ExitCode != 0 {
		return recordFailure(fmt.Errorf("vmworker export: git format-patch failed (err=%v): %s", err, strings.TrimSpace(fpRes.Stderr)))
	}
	if int64(len(fpRes.Stdout)) > v3drive.DefaultMaxArchiveBytes {
		return recordFailure(fmt.Errorf("vmworker export: patch size %d bytes exceeds %d-byte Workflow v3 limit", len(fpRes.Stdout), v3drive.DefaultMaxArchiveBytes))
	}
	for _, m := range tree.GraderVerdictMarkers {
		if strings.Contains(fpRes.Stdout, m) {
			return recordFailure(fmt.Errorf("vmworker export: formatted patch contains forbidden grader-verdict marker %q", m))
		}
	}

	outDir := strings.TrimSpace(opts.OutDir)
	if outDir == "" {
		outDir = filepath.Join(DefaultOutRoot, stageID)
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return recordFailure(fmt.Errorf("vmworker export: create out dir %s: %w", outDir, err))
	}

	tmpPatch, err := os.CreateTemp(outDir, ".raw-*.patch")
	if err != nil {
		return recordFailure(err)
	}
	tmpPatchPath := tmpPatch.Name()
	defer func() { _ = os.Remove(tmpPatchPath) }()
	if _, err := tmpPatch.WriteString(fpRes.Stdout); err != nil {
		_ = tmpPatch.Close()
		return recordFailure(err)
	}
	if err := tmpPatch.Close(); err != nil {
		return recordFailure(err)
	}

	patchPath, metaPath, err := godev.ExportGemPatch(godev.GemExportOptions{
		OutDir:          outDir,
		RepoName:        repo,
		Branch:          branch,
		BaseSHA:         baseSHA,
		FormatPatchPath: tmpPatchPath,
		PRTitle:         title,
		PRBody:          strings.TrimSpace(opts.Body),
		CIPassed:        true,
		DispatchID:      dispatchID,
		Origin:          "gemvm",
		Timestamp:       doneNow,
	})
	if err != nil {
		return recordFailure(fmt.Errorf("vmworker export: %w", err))
	}

	// Step 9: Parse best-effort CI metrics and write <same-stem>.result.json unless --no-result.
	covPct, testPassed, testTotal := parseCIMetrics(ciOutput)
	durationSec := computeDurationSec(saved.StartedAtUTC, doneNow)

	_ = AppendAuditEvent(stateDir, stageID, opts.EventOut, AuditEvent{
		Timestamp: doneNow,
		Host:      "gemvm",
		Stage:     stageID,
		Repo:      repo,
		Branch:    branch,
		Event:     "CI",
		Fields: []AuditKV{
			{Key: "status", Value: "PASS"},
			{Key: "cov", Value: fmt.Sprintf("%.1f", covPct)},
			{Key: "tests", Value: fmt.Sprintf("%d/%d", testPassed, testTotal)},
			{Key: "elapsed_s", Value: strconv.Itoa(ciElapsed)},
		},
	})

	outputFiles := []string{patchPath, metaPath}
	resultPath := ""
	if !opts.NoResult {
		resultPath = strings.TrimSuffix(patchPath, ".patch") + ".result.json"
		vc := auditRes.VerdictClean
		rep := godev.VMResultReport{
			DispatchID:   dispatchID,
			Host:         "gemvm",
			CIPassed:     true,
			TestPassed:   testPassed,
			TestTotal:    testTotal,
			CoveragePct:  covPct,
			DurationSec:  durationSec,
			ASTBlocking:  auditRes.BlockingCount,
			ASTAdvisory:  auditRes.AdvisoryCount,
			VerdictClean: &vc,
			Notes:        strings.TrimSpace(opts.Notes),
			Lessons:      parseLessonFlags(opts.Lessons),
		}
		rawRep, mErr := json.MarshalIndent(rep, "", "  ")
		if mErr != nil {
			return recordFailure(mErr)
		}
		if wErr := fsx.AtomicWrite(resultPath, append(rawRep, '\n'), 0o644); wErr != nil {
			return recordFailure(fmt.Errorf("vmworker export: write %s: %w", resultPath, wErr))
		}
		outputFiles = append(outputFiles, resultPath)
	}

	_ = AppendAuditEvent(stateDir, stageID, opts.EventOut, AuditEvent{
		Timestamp: doneNow,
		Host:      "gemvm",
		Stage:     stageID,
		Repo:      repo,
		Branch:    branch,
		Event:     "EXPORT",
		Fields: []AuditKV{
			{Key: "status", Value: "OK"},
			{Key: "files", Value: strconv.Itoa(len(outputFiles) + 1)},
			{Key: "patch", Value: filepath.Base(patchPath)},
		},
	})

	auditLogPath := ""
	bootEvents := ReadCappedBootEvents(stateDir, 64<<10)
	var stageLogBytes []byte
	if stageLog, lErr := StageAuditLogPath(stateDir, stageID); lErr == nil {
		if rawLog, rErr := os.ReadFile(stageLog); rErr == nil && len(rawLog) > 0 {
			stageLogBytes = rawLog
		}
	}
	if len(bootEvents) > 0 || len(stageLogBytes) > 0 {
		combined := make([]byte, 0, len(bootEvents)+len(stageLogBytes))
		combined = append(combined, bootEvents...)
		combined = append(combined, stageLogBytes...)
		auditLogPath = strings.TrimSuffix(patchPath, ".patch") + ".audit.log"
		if wErr := fsx.AtomicWrite(auditLogPath, combined, 0o644); wErr != nil {
			return recordFailure(fmt.Errorf("vmworker export: write %s: %w", auditLogPath, wErr))
		}
		outputFiles = append(outputFiles, auditLogPath)
	}

	// Step 10: Persist updated stage bookkeeping.
	stRec := saved
	if !hasSaved {
		stRec = StageState{
			StageID:      stageID,
			StageDir:     stageDir,
			StartedAtUTC: doneNow.Format(time.RFC3339),
		}
	}
	stRec.Repo = repo
	stRec.Branch = branch
	stRec.BaseSHA = baseSHA
	stRec.DispatchID = dispatchID
	stRec.PRTitle = title
	stRec.Status = StageStatusExported
	stRec.UpdatedAtUTC = doneNow.Format(time.RFC3339)
	stRec.ExportedFiles = outputFiles
	stRec.LastError = ""
	_ = SaveStageState(stateDir, stRec)

	return ExportResult{
		StageID:        stageID,
		StageDir:       stageDir,
		Repo:           repo,
		Branch:         branch,
		BaseSHA:        baseSHA,
		HeadSHA:        postHead,
		DispatchID:     dispatchID,
		CIPassed:       true,
		CIReceipt:      receiptTok,
		CoveragePct:    covPct,
		TestPassed:     testPassed,
		TestTotal:      testTotal,
		DurationSec:    durationSec,
		OutDir:         outDir,
		PatchPath:      patchPath,
		MetaPath:       metaPath,
		ResultPath:     resultPath,
		AuditLogPath:   auditLogPath,
		OutputFiles:    outputFiles,
		CleanedFiles:   cleaned,
		FormattedFiles: formatted,
		LedgerWarnings: auditRes.LedgerWarnings,
	}, nil
}

// FormatExport renders a concise upload checklist for ExportResult.
func FormatExport(res ExportResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Exported %s (%s @ %s -> %s, ci_passed=true", res.Repo, res.StageID, shortSHA(res.BaseSHA), res.Branch)
	if res.CoveragePct > 0 {
		fmt.Fprintf(&b, ", cov=%.1f%%", res.CoveragePct)
	}
	if res.TestTotal > 0 {
		fmt.Fprintf(&b, ", tests=%d/%d", res.TestPassed, res.TestTotal)
	}
	b.WriteString(")\n")
	if len(res.CleanedFiles) > 0 {
		fmt.Fprintf(&b, "  cleaned:  %s\n", strings.Join(res.CleanedFiles, ", "))
	}
	for _, w := range res.LedgerWarnings {
		fmt.Fprintf(&b, "  WARN:     %s\n", w)
	}
	b.WriteString("  upload to gdrive/gem/git/out/ (mime_type: application/octet-stream):\n")
	for _, f := range res.OutputFiles {
		fmt.Fprintf(&b, "    - %s\n", f)
	}
	return b.String()
}

func cleanConvergenceQueueFiles(stageDir string) ([]string, error) {
	entries, err := os.ReadDir(stageDir)
	if err != nil {
		return nil, err
	}
	var removed []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), ".convergence-queue.json") {
			continue
		}
		if rmErr := os.Remove(filepath.Join(stageDir, e.Name())); rmErr != nil {
			return removed, fmt.Errorf("vmworker export: remove %s: %w", e.Name(), rmErr)
		}
		removed = append(removed, e.Name())
	}
	slices.Sort(removed)
	return removed, nil
}

func formatTouchedGoFiles(ctx context.Context, stageDir, baseSHA string) ([]string, error) {
	namesOut, _ := runGitOut(ctx, stageDir, "diff", "--name-only", baseSHA)
	untrackedOut, _ := runGitOut(ctx, stageDir, "ls-files", "--others", "--exclude-standard")
	seen := map[string]bool{}
	var targets []string
	for _, raw := range []string{namesOut, untrackedOut} {
		for ln := range strings.SplitSeq(raw, "\n") {
			rel := filepath.ToSlash(strings.TrimSpace(ln))
			if rel == "" || seen[rel] || !strings.HasSuffix(rel, ".go") {
				continue
			}
			// Never touch generated Dafny oracle files or local runs/ artifacts.
			if strings.HasPrefix(rel, "internal/oracle/") || strings.HasPrefix(rel, "runs/") {
				continue
			}
			full := filepath.Join(stageDir, filepath.FromSlash(rel))
			// Use Lstat + IsRegular so symlinks pointing outside stageDir are never overwritten.
			if st, err := os.Lstat(full); err != nil || !st.Mode().IsRegular() {
				continue
			}
			seen[rel] = true
			targets = append(targets, rel)
		}
	}
	slices.Sort(targets)
	if len(targets) == 0 {
		return nil, nil
	}
	args := append([]string{"-s", "-w", "--"}, targets...)
	res, err := procx.Run(ctx, procx.Spec{
		Bin:     "gofmt",
		Args:    args,
		Dir:     stageDir,
		Timeout: 30 * time.Second,
	})
	if err != nil || res.ExitCode != 0 {
		return nil, fmt.Errorf("vmworker export: gofmt failed (err=%v): %s", err, strings.TrimSpace(res.Stderr))
	}
	return targets, nil
}

func checkUntrackedArtifacts(ctx context.Context, stageDir string) error {
	out, err := runGitOut(ctx, stageDir, "ls-files", "--others", "--exclude-standard")
	if err != nil || out == "" {
		return nil
	}
	var bad []string
	for ln := range strings.SplitSeq(out, "\n") {
		rel := strings.TrimSpace(ln)
		if rel == "" {
			continue
		}
		full := filepath.Join(stageDir, filepath.FromSlash(rel))
		st, sErr := os.Lstat(full)
		if sErr != nil || !st.Mode().IsRegular() {
			continue
		}
		if st.Size() > maxUntrackedFileBytes {
			bad = append(bad, fmt.Sprintf("%s (%d bytes > %d)", rel, st.Size(), maxUntrackedFileBytes))
			continue
		}
		if isBinaryFile(full) {
			bad = append(bad, fmt.Sprintf("%s (binary file)", rel))
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("vmworker export: refusing to auto-stage suspicious untracked file(s): %s (remove them or pass --allow-binary)", strings.Join(bad, ", "))
	}
	return nil
}

func isBinaryFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, 8192)
	n, _ := io.ReadFull(f, buf)
	return bytes.IndexByte(buf[:n], 0) >= 0
}

func ensureBranchCheckedOut(ctx context.Context, stageDir, branch string) error {
	// If branch already exists locally, only switch to it if it points to the
	// current HEAD (never silently discard or jump away from commits made on main).
	if err := runGitOK(ctx, stageDir, "show-ref", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
		headSHA, hErr := runGitOut(ctx, stageDir, "rev-parse", "HEAD")
		branchSHA, bErr := runGitOut(ctx, stageDir, "rev-parse", "refs/heads/"+branch)
		if hErr != nil || bErr != nil || headSHA != branchSHA {
			return fmt.Errorf("vmworker export: target branch %q already exists at %s (HEAD is %s); pass a new --branch name", branch, shortSHA(branchSHA), shortSHA(headSHA))
		}
		return runGitOK(ctx, stageDir, "checkout", "-q", branch)
	}
	return runGitOK(ctx, stageDir, "checkout", "-q", "-b", branch)
}

func inferRepoName(stageDir string) string {
	raw, err := os.ReadFile(filepath.Join(stageDir, "go.mod"))
	if err == nil {
		for ln := range strings.SplitSeq(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
			t := strings.TrimSpace(ln)
			if strings.HasPrefix(t, "module ") {
				mod := strings.Trim(strings.TrimSpace(strings.TrimPrefix(t, "module ")), `"`)
				parts := strings.Split(mod, "/")
				if len(parts) > 0 && parts[len(parts)-1] != "" {
					return parts[len(parts)-1]
				}
			}
		}
	}
	return filepath.Base(stageDir)
}

func buildExportCIEnv() []string {
	base := config.ScrubEnv(nil)
	if goBin := discoverPreferredGoBin(); goBin != "" {
		base = prependEnvPath(base, goBin)
	}
	hasSpark := false
	if st, err := os.Stat("/home/spark"); err == nil && st.IsDir() {
		if os.MkdirAll("/home/spark/gotmp", 0o755) == nil {
			hasSpark = true
		}
	}
	explicitGoWork := ""
	env := make([]string, 0, len(base)+8)
	for _, kv := range base {
		if strings.HasPrefix(kv, "GOWORK=") {
			val := strings.TrimSpace(strings.TrimPrefix(kv, "GOWORK="))
			if val != "" && !strings.EqualFold(val, "off") {
				explicitGoWork = val
			}
			continue
		}
		if strings.HasPrefix(kv, "BASH_ENV=") ||
			strings.HasPrefix(kv, "REQUIRE_LINT=") ||
			strings.HasPrefix(kv, "GOPRIVATE=") ||
			strings.HasPrefix(kv, "GONOSUMDB=") ||
			(hasSpark && (strings.HasPrefix(kv, "GOTMPDIR=") || strings.HasPrefix(kv, "TMPDIR="))) {
			continue
		}
		env = append(env, kv)
	}
	goWorkVal := "off"
	if explicitGoWork != "" {
		goWorkVal = explicitGoWork
	}
	env = append(env,
		"BASH_ENV=",
		"GOWORK="+goWorkVal,
		"REQUIRE_LINT=1",
		"GOPRIVATE=github.com/bdkaizer/*",
		"GONOSUMDB=github.com/bdkaizer/*",
	)
	if hasSpark {
		env = append(env, "GOTMPDIR=/home/spark/gotmp", "TMPDIR=/home/spark/gotmp")
	}
	return ensureGoToolchainAuto(env)
}

func hasNonEmptyEnvValue(env []string, key string) bool {
	prefix := key + "="
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			if strings.TrimSpace(strings.TrimPrefix(kv, prefix)) != "" {
				return true
			}
		}
	}
	return false
}

// resolveGoPlusStdDir selects the companion `goplus-cmplt/std` module directory
// for `gosmt-cmplt` verification in priority order:
//  1. Explicit `overrideDir` (errors if `go.mod` is missing)
//  2. Adjacent sibling `<stageDir>/../goplus-cmplt/std` (returns isAdjacent=true)
//  3. Most recently updated active or exported `goplus-cmplt` stage under `stateDir`
//  4. Hydrated base `<reposRoot>/goplus-cmplt/std`
func resolveGoPlusStdDir(stageDir, stateDir, overrideDir, reposRoot string) (string, bool, error) {
	if raw := strings.TrimSpace(overrideDir); raw != "" {
		abs, err := filepath.Abs(raw)
		if err != nil {
			return "", false, fmt.Errorf("vmworker export: resolve --goplus-std %q: %w", raw, err)
		}
		if isFile(filepath.Join(abs, "go.mod")) {
			return abs, false, nil
		}
		if sub := filepath.Join(abs, "std"); isFile(filepath.Join(sub, "go.mod")) {
			return sub, false, nil
		}
		return "", false, fmt.Errorf("vmworker export: --goplus-std %q does not contain go.mod (or std/go.mod)", abs)
	}

	if adj := filepath.Join(stageDir, "..", "goplus-cmplt", "std"); isFile(filepath.Join(adj, "go.mod")) {
		return adj, true, nil
	}

	if states, err := ListStageStates(stateDir); err == nil && len(states) > 0 {
		var candidates []StageState
		for _, st := range states {
			if st.Repo != "goplus-cmplt" {
				continue
			}
			if st.Status != StageStatusActive && st.Status != StageStatusExported {
				continue
			}
			if strings.TrimSpace(st.StageDir) == "" {
				continue
			}
			if isFile(filepath.Join(st.StageDir, "std", "go.mod")) {
				candidates = append(candidates, st)
			}
		}
		if len(candidates) > 0 {
			slices.SortFunc(candidates, func(a, b StageState) int {
				ta := strings.TrimSpace(a.UpdatedAtUTC)
				if ta == "" {
					ta = a.StartedAtUTC
				}
				tb := strings.TrimSpace(b.UpdatedAtUTC)
				if tb == "" {
					tb = b.StartedAtUTC
				}
				if ta != tb {
					return strings.Compare(tb, ta) // newest first
				}
				return strings.Compare(b.StageID, a.StageID)
			})
			return filepath.Join(candidates[0].StageDir, "std"), false, nil
		}
	}

	if strings.TrimSpace(reposRoot) != "" {
		cand := filepath.Join(reposRoot, "goplus-cmplt", "std")
		if isFile(filepath.Join(cand, "go.mod")) {
			return cand, false, nil
		}
	}
	return "", false, nil
}

// applyPinnedZ3Env detects a cached pinned Z3 4.16.0 binary (provisioned by
// boot.sh under $GOSMT_Z3_DIR or /tmp/z3-4.16.0) and sets GOSMT_Z3 and
// GOSMT_REQUIRE_Z3=1 when not already explicitly configured in env.
func applyPinnedZ3Env(env []string) []string {
	hasZ3 := false
	hasRequire := false
	z3Dir := ""
	cleaned := make([]string, 0, len(env)+2)
	for _, kv := range env {
		if strings.HasPrefix(kv, "GOSMT_Z3=") {
			if strings.TrimSpace(strings.TrimPrefix(kv, "GOSMT_Z3=")) == "" {
				continue
			}
			hasZ3 = true
		}
		if strings.HasPrefix(kv, "GOSMT_REQUIRE_Z3=") {
			if strings.TrimSpace(strings.TrimPrefix(kv, "GOSMT_REQUIRE_Z3=")) == "" {
				continue
			}
			hasRequire = true
		}
		if strings.HasPrefix(kv, "GOSMT_Z3_DIR=") {
			z3Dir = strings.TrimSpace(strings.TrimPrefix(kv, "GOSMT_Z3_DIR="))
		}
		cleaned = append(cleaned, kv)
	}
	if !hasZ3 {
		roots := []string{"/tmp/z3-4.16.0"}
		if z3Dir != "" {
			roots = append([]string{z3Dir}, roots...)
		}
		if bin := detectPinnedZ3Bin(roots...); bin != "" {
			cleaned = append(cleaned, "GOSMT_Z3="+bin)
			hasZ3 = true
		}
	}
	if hasZ3 && !hasRequire {
		cleaned = append(cleaned, "GOSMT_REQUIRE_Z3=1")
	}
	return cleaned
}

func detectPinnedZ3Bin(roots ...string) string {
	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		matches, err := filepath.Glob(filepath.Join(root, "z3-4.16.0-*", "bin", "z3"))
		if err != nil {
			continue
		}
		slices.Sort(matches)
		for _, cand := range matches {
			if st, sErr := os.Stat(cand); sErr == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
				return cand
			}
		}
	}
	return ""
}

var (
	rxTotalCov = regexp.MustCompile(`(?m)^total:\s+\(statements\)\s+([0-9]+(?:\.[0-9]+)?)%`)
	rxTestPass = regexp.MustCompile(`(?m)^--- PASS:`)
	rxTestFail = regexp.MustCompile(`(?m)^--- FAIL:`)
)

func parseCIMetrics(output string) (covPct float64, testPassed, testTotal int) {
	if matches := rxTotalCov.FindAllStringSubmatch(output, -1); len(matches) > 0 {
		last := matches[len(matches)-1]
		if v, err := strconv.ParseFloat(last[1], 64); err == nil {
			covPct = v
		}
	}
	passed := len(rxTestPass.FindAllStringIndex(output, -1))
	failed := len(rxTestFail.FindAllStringIndex(output, -1))
	if passed+failed > 0 {
		testPassed = passed
		testTotal = passed + failed
	}
	return covPct, testPassed, testTotal
}

func computeDurationSec(startedAtUTC string, now time.Time) float64 {
	if strings.TrimSpace(startedAtUTC) == "" {
		return 0
	}
	t, err := time.Parse(time.RFC3339, startedAtUTC)
	if err != nil {
		return 0
	}
	d := now.Sub(t).Seconds()
	if d < 0 {
		return 0
	}
	return float64(int(d*10+0.5)) / 10.0
}

func parseLessonFlags(raw []string) []godev.VMResultLesson {
	var out []godev.VMResultLesson
	for _, item := range raw {
		t := strings.TrimSpace(item)
		if t == "" {
			continue
		}
		parts := strings.SplitN(t, "|", 3)
		switch len(parts) {
		case 1:
			out = append(out, godev.VMResultLesson{Lesson: strings.TrimSpace(parts[0])})
		case 2:
			out = append(out, godev.VMResultLesson{
				Cue:    strings.TrimSpace(parts[0]),
				Lesson: strings.TrimSpace(parts[1]),
			})
		default:
			out = append(out, godev.VMResultLesson{
				Cue:      strings.TrimSpace(parts[0]),
				Lesson:   strings.TrimSpace(parts[1]),
				Evidence: strings.TrimSpace(parts[2]),
			})
		}
	}
	return out
}
