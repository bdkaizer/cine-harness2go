package godev

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/core/library"
	"github.com/bdkaizer/cine-harness2go/internal/core/proposer"
	"github.com/bdkaizer/cine-harness2go/internal/core/runmark"
	"github.com/bdkaizer/cine-harness2go/internal/core/schedule"
	"github.com/bdkaizer/cine-harness2go/internal/core/spec"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
	"github.com/bdkaizer/cine-harness2go/internal/fsx"
	"github.com/bdkaizer/cine-harness2go/internal/substrate/agy"
	"github.com/bdkaizer/cine-harness2go/internal/syncx"
)

// WorkIssue describes one live code-development issue to dispatch to a worker.
type WorkIssue struct {
	ID           string     `json:"id"`
	Domain       string     `json:"domain"`
	Repo         string     `json:"repo"`
	RepoName     string     `json:"repo_name,omitempty"` // defaults to filepath.Base(Repo)
	WorkspaceTar string     `json:"workspace_tar,omitempty"`
	BaseRef      string     `json:"base_ref,omitempty"`
	IncludeDirty bool       `json:"include_dirty,omitempty"`
	Branch       string     `json:"branch,omitempty"`
	PRTitle      string     `json:"pr_title,omitempty"`
	Prompt       string     `json:"prompt,omitempty"`
	PromptFile   string     `json:"prompt_file,omitempty"`
	TimeoutSec   int        `json:"timeout_sec,omitempty"`
	Verify       VerifySpec `json:"verify,omitempty"`
	RunVerify    bool       `json:"run_verify,omitempty"`
}

// WorkOptions configures single or parallel daily-driver issue workers.
type WorkOptions struct {
	Mode            string // "fast" (1 rollout with latest domain harness) or "refine" (Harness² k-step refinement)
	K               int    // Budget k when Mode == "refine" (default 1)
	RecursionMode   string // "agg" or "seq" when Mode == "refine" (default "agg")
	Workers         int    // Parallel issue workers (default 1)
	RunsRoot        string
	LibraryRoot     string
	BaseHarness     string
	HarnessOverride string // Optional explicit harness directory overriding library lookup
	WorkspaceTar    string // Optional `gem-pack` cine-workspace.tar.gz archive used as bundle input
	HistoryLogPath  string // Append-only TSV worker history log (defaults to `<RunsRoot>/history.log`)
	ExportGemOutDir string // Optional directory for `gem-apply`-compatible `.patch` + `.meta.json` export
	RunGemApply     bool   // When true, invoke `gem-apply` after exporting `.patch` + `.meta.json`
	GemApplyBin     string // Optional path to `gem-apply` (defaults to PATH or `~/cine/.bin/gem-apply`)
	GemApplyRepos   string // Optional `--repos` root passed to `gem-apply` (defaults to filepath.Dir(issue.Repo))
	GemApplyLogPath string // Optional `--log` override passed to `gem-apply`
	GemApplyNoPush  bool
	GemApplyMerge   bool
	GemApplyPack    bool
	GemApplyKeep    bool
	GemApplySkipCI  bool
	GemApplyRunCI   bool
	AgySubstrate    *agy.Substrate
	Proposer        proposer.Channel
	Selector        proposer.Channel
	GoProxyOff      bool
	RequireVerified bool // Gate library promotion, branch fetch, and gem-apply export on verification passing
	UseJSONSchema   bool
	Progress        io.Writer // Optional major-milestone progress sink (nil disables progress output)
	// RolloutHook optionally overrides fast-mode rollout execution in tests.
	RolloutHook func(ctx context.Context, issue WorkIssue, bundlePath, harnessDir, runDir string) (agy.RolloutResult, error)
}

// WorkResult summarizes one finished issue worker run.
type WorkResult struct {
	ID                string         `json:"id"`
	Domain            string         `json:"domain"`
	Mode              string         `json:"mode"`
	HarnessSource     string         `json:"harness_source"`
	RunDir            string         `json:"run_dir"`
	BaseSHA           string         `json:"base_sha,omitempty"`
	PatchPath         string         `json:"patch_path,omitempty"`
	FormatPatchPath   string         `json:"format_patch_path,omitempty"`
	ExportedPatchPath string         `json:"exported_patch_path,omitempty"`
	ExportedMetaPath  string         `json:"exported_meta_path,omitempty"`
	GemApplied        bool           `json:"gem_applied"`
	Branch            string         `json:"branch,omitempty"`
	BranchFetched     bool           `json:"branch_fetched"`
	HasChanges        bool           `json:"has_changes"`
	Verified          *bool          `json:"verified,omitempty"`
	VerifyScore       map[string]any `json:"verify_score,omitempty"`
	PromotedToLib     bool           `json:"promoted_to_library"`
	StartedAt         string         `json:"started_at,omitempty"`
	FinishedAt        string         `json:"finished_at,omitempty"`
	DurationSec       float64        `json:"duration_sec"`
	OK                bool           `json:"ok"`
	Error             string         `json:"error,omitempty"`
}

// WorkBatchSummary is persisted to `<runs-dir>/work_summary.json` after `RunWorkBatch`.
type WorkBatchSummary struct {
	Mode        string       `json:"mode"`
	Workers     int          `json:"workers"`
	StartedAt   string       `json:"started_at"`
	FinishedAt  string       `json:"finished_at"`
	DurationSec float64      `json:"duration_sec"`
	Total       int          `json:"total"`
	OK          int          `json:"ok"`
	Failed      int          `json:"failed"`
	Results     []WorkResult `json:"results"`
}

// LoadIssuesFile loads a JSON array (or `{"issues":[...]}`) of WorkIssue specs.
func LoadIssuesFile(path string) ([]WorkIssue, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(absPath)
	if err != nil {
		return nil, err
	}
	baseDir := filepath.Dir(absPath)
	var list []WorkIssue
	if err := json.Unmarshal(raw, &list); err != nil {
		var wrapped struct {
			Issues []WorkIssue `json:"issues"`
		}
		if wErr := json.Unmarshal(raw, &wrapped); wErr != nil {
			return nil, fmt.Errorf("godev: parse issues file %s: %w", path, err)
		}
		list = wrapped.Issues
	}
	for i := range list {
		if list[i].Repo != "" && !filepath.IsAbs(list[i].Repo) {
			list[i].Repo = resolvePath(baseDir, list[i].Repo)
		}
		if list[i].Prompt == "" && list[i].PromptFile != "" {
			pf := resolvePath(baseDir, list[i].PromptFile)
			pb, rErr := os.ReadFile(pf)
			if rErr != nil {
				return nil, fmt.Errorf("godev: issue %q read prompt_file: %w", list[i].ID, rErr)
			}
			list[i].Prompt = strings.TrimSpace(string(pb))
		}
		if list[i].Domain == "" {
			list[i].Domain = "general"
		}
	}
	return list, nil
}

// LoadIssuesFromManifest synthesizes WorkIssue items from a godev tasks.json manifest
// paired with a target local repo and optional branch prefix (e.g. "feat/"), allowing
// one unified suite manifest to drive both `run` and `work`.
func LoadIssuesFromManifest(manifestPath, repoDir, branchPrefix string) ([]WorkIssue, error) {
	_, tasks, _, err := LoadManifest(manifestPath)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(repoDir) == "" {
		return nil, errors.New("godev: repo is required when driving work directly from a tasks manifest")
	}
	absRepo, err := filepath.Abs(repoDir)
	if err != nil {
		return nil, err
	}
	issues := make([]WorkIssue, 0, len(tasks))
	for _, rt := range tasks {
		branch := ""
		if strings.TrimSpace(branchPrefix) != "" {
			branch = strings.TrimRight(branchPrefix, "/") + "/" + library.Slug(rt.ID)
		}
		v := rt.Verify
		v.TestPatch = rt.AbsTestPatch
		v.TestFiles = rt.AbsTestFiles
		issues = append(issues, WorkIssue{
			ID:         rt.ID,
			Domain:     rt.Domain,
			Repo:       absRepo,
			Branch:     branch,
			Prompt:     rt.ResolvedText,
			TimeoutSec: rt.TimeoutSec,
			Verify:     v,
			RunVerify:  true,
		})
	}
	return issues, nil
}

// RunWorkBatch dispatches one or more issues across up to `opts.Workers` parallel
// isolated workers sharing the same domain `Library` safely via snapshot reads
// and flock-serialized atomic updates.
func RunWorkBatch(ctx context.Context, issues []WorkIssue, opts WorkOptions) ([]WorkResult, error) {
	if len(issues) == 0 {
		return nil, errors.New("godev work: at least one issue is required")
	}
	mode := strings.ToLower(strings.TrimSpace(opts.Mode))
	if mode == "" {
		mode = "fast"
	}
	if mode != "fast" && mode != "refine" {
		return nil, fmt.Errorf("godev work: unknown mode %q (expected fast or refine)", mode)
	}
	workers := opts.Workers
	if workers < 1 {
		workers = 1
	}
	runsRoot := opts.RunsRoot
	if runsRoot == "" {
		runsRoot = filepath.Join(".", "runs", "work")
	}
	absRuns, err := filepath.Abs(runsRoot)
	if err != nil {
		return nil, err
	}
	libRoot := opts.LibraryRoot
	if libRoot == "" {
		libRoot = filepath.Join(absRuns, "library")
	}
	absLib, err := filepath.Abs(libRoot)
	if err != nil {
		return nil, err
	}
	baseHarness := opts.BaseHarness
	if baseHarness == "" {
		baseHarness = defaultBaseHarnessPath()
	}
	absBase, err := filepath.Abs(baseHarness)
	if err != nil {
		return nil, err
	}

	// Per-repo mutex serializes `git fetch` branch imports back into a shared live repo.
	var repoLocks sync.Map
	getRepoMu := func(repo string) *sync.Mutex {
		clean, _ := filepath.Abs(repo)
		mu, _ := repoLocks.LoadOrStore(clean, &sync.Mutex{})
		return mu.(*sync.Mutex)
	}

	var progMu sync.Mutex
	emitProgress := func(format string, args ...any) {
		if opts.Progress == nil {
			return
		}
		progMu.Lock()
		_, _ = fmt.Fprintf(opts.Progress, format+"\n", args...)
		progMu.Unlock()
	}

	batchStart := time.Now().UTC()
	results := make([]WorkResult, len(issues))
	g, gctx := syncx.WithContext(ctx)
	g.SetLimit(workers)

	for i, iss := range issues {
		idx, issue := i, iss
		g.Go(func() error {
			res := runOneWorkIssue(gctx, issue, opts, mode, absRuns, absLib, absBase, getRepoMu, emitProgress)
			results[idx] = res
			return nil
		})
	}
	waitErr := g.Wait()

	batchEnd := time.Now().UTC()
	okCount := 0
	for _, r := range results {
		if r.OK {
			okCount++
		}
	}
	summary := WorkBatchSummary{
		Mode:        mode,
		Workers:     workers,
		StartedAt:   batchStart.Format(time.RFC3339Nano),
		FinishedAt:  batchEnd.Format(time.RFC3339Nano),
		DurationSec: batchEnd.Sub(batchStart).Seconds(),
		Total:       len(results),
		OK:          okCount,
		Failed:      len(results) - okCount,
		Results:     results,
	}
	if enc, mErr := json.MarshalIndent(summary, "", "  "); mErr == nil {
		_ = fsx.AtomicWrite(filepath.Join(absRuns, "work_summary.json"), append(enc, '\n'), 0o644)
	}
	emitProgress("[work] BATCH DONE (%d/%d ok, elapsed=%s)", okCount, len(results), batchEnd.Sub(batchStart).Round(time.Second))
	if waitErr != nil {
		return results, waitErr
	}
	return results, nil
}

func runOneWorkIssue(
	ctx context.Context,
	issue WorkIssue,
	opts WorkOptions,
	mode, absRuns, absLib, absBase string,
	getRepoMu func(string) *sync.Mutex,
	emitProgress func(string, ...any),
) (res WorkResult) {
	started := time.Now().UTC()
	res = WorkResult{
		ID:        issue.ID,
		Domain:    issue.Domain,
		Mode:      mode,
		Branch:    issue.Branch,
		StartedAt: started.Format(time.RFC3339Nano),
	}
	wsTar := strings.TrimSpace(issue.WorkspaceTar)
	if wsTar == "" {
		wsTar = strings.TrimSpace(opts.WorkspaceTar)
	}
	repoName := strings.TrimSpace(issue.RepoName)
	if repoName == "" && strings.TrimSpace(issue.Repo) != "" {
		repoName = filepath.Base(filepath.Clean(issue.Repo))
	}
	if strings.TrimSpace(issue.ID) == "" || strings.TrimSpace(issue.Prompt) == "" || (strings.TrimSpace(issue.Repo) == "" && (wsTar == "" || repoName == "")) {
		res.Error = "issue requires non-empty id, prompt, and repo (or workspace_tar + repo_name)"
		return res
	}
	if issue.Domain == "" {
		issue.Domain = "general"
		res.Domain = issue.Domain
	}

	issueWorkRoot := filepath.Join(absRuns, library.Slug(issue.ID))
	if err := os.MkdirAll(issueWorkRoot, 0o755); err != nil {
		res.Error = err.Error()
		return res
	}

	historyLogPath := strings.TrimSpace(opts.HistoryLogPath)
	if historyLogPath == "" {
		historyLogPath = filepath.Join(absRuns, "history.log")
	}
	emitProgress("[work] START %s (domain=%s, mode=%s)", issue.ID, res.Domain, mode)
	defer func() {
		finished := time.Now().UTC()
		res.FinishedAt = finished.Format(time.RFC3339Nano)
		res.DurationSec = finished.Sub(started).Seconds()
		if enc, mErr := json.MarshalIndent(res, "", "  "); mErr == nil {
			_ = fsx.AtomicWrite(filepath.Join(issueWorkRoot, "work_result.json"), append(enc, '\n'), 0o644)
		}
		verStr := "n/a"
		if res.Verified != nil {
			verStr = fmt.Sprintf("%v", *res.Verified)
		}
		scoreSuffix := ""
		if res.VerifyScore != nil {
			if np, ok := res.VerifyScore["n_passed"]; ok {
				if nc, ok2 := res.VerifyScore["n_criteria"]; ok2 {
					scoreSuffix = fmt.Sprintf(", score=%v/%v", np, nc)
				}
			}
			if ci, ok := res.VerifyScore["ci_ok"]; ok {
				scoreSuffix += fmt.Sprintf(", ci=%v", ci)
			}
		}
		emitProgress("[work] DONE  %s (ok=%v, verified=%s%s, elapsed=%s)",
			issue.ID, res.OK, verStr, scoreSuffix, finished.Sub(started).Round(time.Second))

		status := "fail"
		if res.OK {
			status = "ok"
		}
		artifact := res.ExportedPatchPath
		if artifact == "" {
			artifact = res.PatchPath
		}
		if artifact == "" {
			artifact = res.RunDir
		}
		_ = AppendHistoryLog(historyLogPath, HistoryEntry{
			Repo:     repoName,
			IssueID:  issue.ID,
			Domain:   res.Domain,
			Mode:     mode,
			Branch:   res.Branch,
			BaseSHA:  res.BaseSHA,
			Status:   status,
			Artifact: artifact,
		})
	}()

	// 1. Acquire a verified standalone input bundle from either `gem-pack` tar.gz or the live repo.
	bundlePath := filepath.Join(issueWorkRoot, "base.bundle")
	var baseSHA string
	repoKey := issue.Repo
	if repoKey == "" {
		repoKey = repoName
	}
	repoMu := getRepoMu(repoKey)
	if wsTar != "" {
		sha, eErr := ExtractBundleFromWorkspaceTar(wsTar, repoName, bundlePath)
		if eErr != nil {
			res.Error = fmt.Sprintf("extract workspace bundle: %v", eErr)
			return res
		}
		baseSHA = sha
	} else {
		repoMu.Lock()
		sha, packErr := agy.PackBundle(ctx, agy.PackBundleOptions{
			RepoDir:      issue.Repo,
			BaseRef:      issue.BaseRef,
			IncludeDirty: issue.IncludeDirty,
		}, bundlePath)
		repoMu.Unlock()
		if packErr != nil {
			res.Error = fmt.Sprintf("pack input bundle: %v", packErr)
			return res
		}
		baseSHA = sha
	}
	res.BaseSHA = baseSHA

	sharedLib := library.New(absLib, issue.Domain, tree.AgySurface())
	sub := opts.AgySubstrate
	if sub == nil {
		sub = agy.New(agy.Options{})
	}

	var (
		chosenRunDir string
		resultBundle string
		patchPath    string
		adoptedTree  tree.Tree
		adoptedExp   *library.Experience
		adoptedWhy   string
		adoptedLabel string
	)

	switch mode {
	case "fast":
		// Resolve harness: explicit override -> latest adopted from shared domain library -> base harness.
		harnessDir := absBase
		res.HarnessSource = "base:" + absBase
		if strings.TrimSpace(opts.HarnessOverride) != "" {
			harnessDir = opts.HarnessOverride
			res.HarnessSource = "override:" + opts.HarnessOverride
		} else if latestTree, slug, lErr := sharedLib.LatestHarness(ctx); lErr == nil && len(latestTree) > 0 {
			stagedH := filepath.Join(issueWorkRoot, "domain_harness")
			if wErr := tree.WriteTree(tree.AgySurface(), latestTree, stagedH, false); wErr == nil {
				harnessDir = stagedH
				res.HarnessSource = "library:" + issue.Domain + "/" + slug
			}
		}

		runDir := filepath.Join(issueWorkRoot, "rollout")
		var rr agy.RolloutResult
		var runErr error
		if opts.RolloutHook != nil {
			rr, runErr = opts.RolloutHook(ctx, issue, bundlePath, harnessDir, runDir)
		} else {
			bs := spec.BenchSpec{
				Name:            "work",
				RunsRoot:        issueWorkRoot,
				InstallMode:     spec.InstallAgyWorkspace,
				Prompts:         DefaultBenchPrompts(),
				AllowSubagents:  true,
				ReservedScripts: []string{"ci.sh"},
			}.WithDefaults()
			inst, mErr := sub.Materialise(harnessDir, bs, nil)
			if mErr != nil {
				res.Error = fmt.Sprintf("materialise harness: %v", mErr)
				return res
			}
			defer func() {
				_ = os.RemoveAll(inst.StagingDir)
			}()
			tSec := issue.TimeoutSec
			if tSec <= 0 {
				tSec = 900
			}
			inputsFP, _ := runmark.BundleInputsFingerprint(issue.Prompt, bundlePath)
			rr, runErr = sub.RunRollout(ctx, agy.RolloutSpec{
				RunID:          "work/" + issue.ID + "/fast",
				Prompt:         issue.Prompt,
				BundlePath:     bundlePath,
				Install:        inst,
				RunDir:         runDir,
				TimeoutSec:     tSec,
				AllowSubagents: true,
				HarvestGit:     true,
				GoProxyOff:     opts.GoProxyOff,
				MarkOnSuccess:  true,
				InputsFP:       inputsFP,
			})
		}
		if runErr != nil || !rr.OK {
			if runErr != nil {
				res.Error = runErr.Error()
			} else {
				res.Error = rr.Error
			}
			res.RunDir = runDir
			return res
		}
		chosenRunDir = runDir
		patchPath = rr.PatchPath
		if patchPath == "" {
			patchPath = filepath.Join(runDir, "patch.diff")
		}
		resultBundle = rr.ResultBundlePath
		if resultBundle == "" {
			if _, stErr := os.Stat(filepath.Join(runDir, "result.bundle")); stErr == nil {
				resultBundle = filepath.Join(runDir, "result.bundle")
			}
		}
		res.HasChanges = rr.HasChanges

	case "refine":
		if opts.Proposer == nil {
			res.Error = "refine mode requires a configured Proposer channel"
			return res
		}
		k := max(1, opts.K)
		recMode := opts.RecursionMode
		if recMode == "" {
			recMode = "agg"
		}
		// Snapshot the shared domain library so parallel refine workers never see torn writes!
		snapLibRoot := filepath.Join(issueWorkRoot, "lib_snapshot")
		snapDomainDir := filepath.Join(snapLibRoot, recMode, library.DomainDir(issue.Domain))
		_, _ = sharedLib.SnapshotTo(ctx, snapDomainDir)

		rt := buildResolvedTaskForWork(issue, bundlePath)
		ad, aErr := NewAdapter(AdapterOptions{
			Name:         "work",
			RunsRoot:     filepath.Join(issueWorkRoot, "refine_runs"),
			BaseHarness:  absBase,
			Tasks:        []ResolvedTask{rt},
			AgySubstrate: sub,
			GoProxyOff:   opts.GoProxyOff,
			ExecuteHook: func(ectx context.Context, taskID, hDir, runID string, timeoutSec int) (string, error) {
				if opts.RolloutHook == nil {
					return "", errors.New("unreachable")
				}
				rd := filepath.Join(issueWorkRoot, "refine_runs", "executions", filepath.FromSlash(runID))
				h := hDir
				if h == "" {
					h = absBase
				}
				rr, rErr := opts.RolloutHook(ectx, issue, bundlePath, h, rd)
				if rErr != nil {
					return "", rErr
				}
				if !rr.OK {
					return "", errors.New(rr.Error)
				}
				return rd, nil
			},
		})
		if aErr != nil {
			res.Error = aErr.Error()
			return res
		}
		if opts.RolloutHook == nil {
			ad.executeHook = nil
		}

		res.HarnessSource = fmt.Sprintf("refine:%s-k%d", recMode, k)
		snapLib := library.New(filepath.Join(snapLibRoot, recMode), issue.Domain, tree.AgySurface())
		tRep, tErr := schedule.RunTask(ctx, issue.ID, k, schedule.TaskOptions{
			Adapter:       ad,
			Prop:          opts.Proposer,
			SelectorProp:  opts.Selector,
			RunsRoot:      filepath.Join(issueWorkRoot, "refine_runs"),
			Modes:         []string{recMode},
			Libraries:     map[string]*library.Library{recMode: snapLib},
			PoolPolicy:    "finals",
			UseJSONSchema: opts.UseJSONSchema,
		})
		if tErr != nil || tRep == nil || tRep.Status != "ok" {
			if tErr != nil {
				res.Error = tErr.Error()
			} else if tRep != nil && len(tRep.Errors) > 0 {
				res.Error = strings.Join(tRep.Errors, "; ")
			} else {
				res.Error = "refine run did not succeed"
			}
			return res
		}
		sel, ok := tRep.Selections[recMode]
		if !ok || !sel.OK || sel.ChosenRunDir == "" {
			res.Error = "refine selection did not pick a valid rollout"
			return res
		}
		chosenRunDir = sel.ChosenRunDir
		patchPath = filepath.Join(chosenRunDir, "patch.diff")
		if _, stErr := os.Stat(filepath.Join(chosenRunDir, "result.bundle")); stErr == nil {
			resultBundle = filepath.Join(chosenRunDir, "result.bundle")
		}
		res.HasChanges = ad.Delivered(chosenRunDir)
		adoptedLabel = sel.ChosenLabel
		adoptedWhy = sel.Why
		// Read back the adopted harness tree and experience entry written by RunTask into snapLib.
		if t, rErr := snapLib.TreeOf(issue.ID); rErr == nil && len(t) > 0 {
			adoptedTree = t
		}
		if expText, rErr := os.ReadFile(filepath.Join(snapLib.EntryDir(issue.ID), "EXPERIENCE.md")); rErr == nil {
			adoptedExp = parseExperienceSummary(string(expText))
		}
	}

	res.RunDir = chosenRunDir
	res.PatchPath = patchPath
	formatPatchPath := filepath.Join(chosenRunDir, "format.patch")
	if st, stErr := os.Stat(formatPatchPath); stErr == nil && st.Mode().IsRegular() {
		res.FormatPatchPath = formatPatchPath
	}
	if res.BaseSHA == "" {
		if rawMeta, mErr := os.ReadFile(filepath.Join(chosenRunDir, "changed_files.json")); mErr == nil {
			var h agy.GitHarvest
			if json.Unmarshal(rawMeta, &h) == nil && h.BaseSHA != "" {
				res.BaseSHA = h.BaseSHA
			}
		}
	}

	// 2. Optional local verification (against clean bundle + harvested patch.diff).
	verifiedOK := true
	if issue.RunVerify || len(issue.Verify.Cmd) > 0 || issue.Verify.TestPatch != "" || len(issue.Verify.TestFiles) > 0 || issue.Verify.RunVet || issue.Verify.RunLint || issue.Verify.RunCIScript {
		patchBytes, rErr := os.ReadFile(patchPath)
		if rErr != nil {
			vFalse := false
			res.Verified = &vFalse
			res.Error = fmt.Sprintf("read patch.diff for verify: %v", rErr)
			return res
		}
		rt := buildResolvedTaskForWork(issue, bundlePath)
		score, vErr := VerifyPatch(ctx, rt, patchBytes, opts.GoProxyOff)
		if vErr != nil {
			vFalse := false
			res.Verified = &vFalse
			res.Error = fmt.Sprintf("verify patch: %v", vErr)
			return res
		}
		res.VerifyScore = score
		nPass, _ := score["n_passed"].(int)
		nCrit, _ := score["n_criteria"].(int)
		verifiedOK = nCrit > 0 && nPass == nCrit
		res.Verified = &verifiedOK
	}

	// 3. In refine mode, promote adopted harness + experience back to the shared domain library (flock-protected).
	if mode == "refine" && len(adoptedTree) > 0 && library.HasExperience(adoptedExp) {
		addedDir, aErr := sharedLib.AddCtx(ctx, issue.ID, adoptedTree, library.AddOptions{
			Why:             adoptedWhy,
			Label:           adoptedLabel,
			Experience:      adoptedExp,
			RequireVerified: opts.RequireVerified,
			Verified:        verifiedOK,
		})
		if aErr == nil && addedDir != "" {
			res.PromotedToLib = true
		}
	}

	// 4. Optional `gem-apply`-compatible `.patch` + `.meta.json` export (and optional `gem-apply` invocation).
	gatePassed := !opts.RequireVerified || verifiedOK
	exportDir := strings.TrimSpace(opts.ExportGemOutDir)
	if exportDir == "" && opts.RunGemApply {
		exportDir = filepath.Join(issueWorkRoot, "gem-out")
	}
	if exportDir != "" && res.FormatPatchPath != "" && gatePassed {
		branchName := strings.TrimSpace(issue.Branch)
		if branchName == "" {
			branchName = "worker/" + library.Slug(issue.ID)
		}
		prTitle := strings.TrimSpace(issue.PRTitle)
		if prTitle == "" {
			firstLine, _, _ := strings.Cut(strings.TrimSpace(issue.Prompt), "\n")
			if len(firstLine) > 72 {
				firstLine = firstLine[:72]
			}
			prTitle = firstLine
		}
		expPatch, expMeta, expErr := ExportGemPatch(GemExportOptions{
			OutDir:          exportDir,
			RepoName:        repoName,
			Branch:          branchName,
			BaseSHA:         res.BaseSHA,
			FormatPatchPath: res.FormatPatchPath,
			PRTitle:         prTitle,
			CIPassed:        res.Verified != nil && *res.Verified,
		})
		if expErr != nil {
			res.Error = fmt.Sprintf("export gem-apply patch: %v", expErr)
			return res
		}
		res.ExportedPatchPath = expPatch
		res.ExportedMetaPath = expMeta

		if opts.RunGemApply {
			reposRoot := strings.TrimSpace(opts.GemApplyRepos)
			if reposRoot == "" && strings.TrimSpace(issue.Repo) != "" {
				if absRepo, aErr := filepath.Abs(issue.Repo); aErr == nil {
					reposRoot = filepath.Dir(absRepo)
				}
			}
			repoMu.Lock()
			_, gaErr := RunGemApply(ctx, GemApplyOptions{
				Bin:       opts.GemApplyBin,
				OutDir:    exportDir,
				ReposRoot: reposRoot,
				RepoName:  repoName,
				LogPath:   opts.GemApplyLogPath,
				NoPush:    opts.GemApplyNoPush,
				KeepPatch: opts.GemApplyKeep,
				Merge:     opts.GemApplyMerge,
				Pack:      opts.GemApplyPack,
				SkipCI:    opts.GemApplySkipCI,
				RunCI:     opts.GemApplyRunCI,
			})
			repoMu.Unlock()
			if gaErr != nil {
				res.Error = gaErr.Error()
				return res
			}
			res.GemApplied = true
		}
	}

	// 5. Fetch result.bundle into the live repo as `refs/heads/<branch>` if requested and not already applied via gem-apply.
	if strings.TrimSpace(issue.Branch) != "" && strings.TrimSpace(issue.Repo) != "" && resultBundle != "" && gatePassed && !res.GemApplied {
		repoMu.Lock()
		fErr := agy.FetchResultBundle(ctx, issue.Repo, resultBundle, issue.Branch)
		repoMu.Unlock()
		if fErr != nil {
			res.Error = fmt.Sprintf("fetch branch %s: %v", issue.Branch, fErr)
			return res
		}
		res.BranchFetched = true
	}

	res.OK = gatePassed
	if !res.OK && res.Error == "" {
		res.Error = "verification failed"
	}
	return res
}

func buildResolvedTaskForWork(issue WorkIssue, bundlePath string) ResolvedTask {
	raceOn := true
	if issue.Verify.Race != nil {
		raceOn = *issue.Verify.Race
	}
	collectCov := true
	if issue.Verify.CollectCoverage != nil {
		collectCov = *issue.Verify.CollectCoverage
	}
	pkgs := issue.Verify.GoTestPackages
	if len(pkgs) == 0 {
		pkgs = []string{"./..."}
	}
	vTimeout := issue.Verify.TimeoutSec
	if vTimeout <= 0 {
		vTimeout = 300
	}
	return ResolvedTask{
		TaskSpec: TaskSpec{
			ID:         issue.ID,
			Domain:     issue.Domain,
			Bundle:     bundlePath,
			Prompt:     issue.Prompt,
			TimeoutSec: issue.TimeoutSec,
			Verify:     issue.Verify,
		},
		AbsBundle:       bundlePath,
		ResolvedText:    issue.Prompt,
		AbsTestPatch:    issue.Verify.TestPatch,
		AbsTestFiles:    issue.Verify.TestFiles,
		RaceEnabled:     raceOn,
		CollectCoverage: collectCov,
		TestPackages:    pkgs,
		VerifyTimeout:   vTimeout,
	}
}

func parseExperienceSummary(md string) *library.Experience {
	exp := &library.Experience{}
	for _, line := range strings.Split(md, "\n") {
		trim := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trim, "- **cue**:"):
			exp.Cue = strings.TrimSpace(strings.TrimPrefix(trim, "- **cue**:"))
		case strings.HasPrefix(trim, "- **lesson**:"):
			exp.Lesson = strings.TrimSpace(strings.TrimPrefix(trim, "- **lesson**:"))
		case strings.HasPrefix(trim, "- **evidence**:"):
			exp.Evidence = strings.TrimSpace(strings.TrimPrefix(trim, "- **evidence**:"))
		case strings.HasPrefix(trim, "- **confidence**:"):
			exp.Confidence = strings.TrimSpace(strings.TrimPrefix(trim, "- **confidence**:"))
		}
	}
	return exp
}
