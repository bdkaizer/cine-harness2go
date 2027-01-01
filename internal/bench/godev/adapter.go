package godev

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/bench"
	"github.com/bdkaizer/cine-harness2go/internal/config"
	"github.com/bdkaizer/cine-harness2go/internal/core/runmark"
	"github.com/bdkaizer/cine-harness2go/internal/core/spec"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
	"github.com/bdkaizer/cine-harness2go/internal/procx"
	"github.com/bdkaizer/cine-harness2go/internal/substrate/agy"
	"github.com/bdkaizer/cine-harness2go/internal/v3drive"
)

// DefaultBenchPrompts returns the answer-free Go software-engineering prompts
// injected into Harness² proposer, composer, selector, and reflection stages.
func DefaultBenchPrompts() spec.BenchPrompts {
	return spec.BenchPrompts{
		Work:            "implement, debug, refactor, and verify Go code changes in an isolated git repository",
		DomainWord:      "domain",
		DeliverableWord: "patch",
		InvLevers: strings.Join([]string{
			"- Read relevant Go packages and existing tests before editing; prefer targeted search over dumping entire files.",
			"- Reproduce bugs with a failing unit test first, then make minimal idiomatic Go changes.",
			"- Verify changes with `go test -race -count=1` and `go vet` before finishing.",
			"- Use delegated subagents (`agents/<name>.md`) for large read-only exploration, noisy test diagnosis, or final diff review.",
			"- Use pre-compiled Go scripts (`scripts/<name>.go`) or shell scripts (`scripts/<name>.sh`) and `hooks.json` guards for repeatable checks.",
		}, "\n"),
		DomLevers: strings.Join([]string{
			"- Preserve exported Go APIs, error wrapping (`%w`), context cancellation, and concurrency invariants.",
			"- Write focused table-driven regression tests covering edge cases and race conditions.",
			"- Keep diffs clean, formatted with `gofmt`, and free of unrelated edits or temporary files.",
		}, "\n"),
		Yardstick:       "a minimal, idiomatic, `gofmt`-clean Go patch that satisfies every requirement and passes race-enabled tests and `go vet`",
		DomainGuidance:  "This work targets Go codebases. Prioritize correctness, concurrency safety, idiomatic error handling, clean diffs, and verifiable regression tests.",
		SelectionChecks: "Inspect `patch.diff` and the execution trajectory carefully. Reject patches with skipped/weakened tests, broken builds, unrequested churn, or missing edge-case coverage.",
		PromptPack:      "adapt",
	}.WithDefaults()
}

// AdapterOptions configures a native Go coding `Adapter`.
type AdapterOptions struct {
	Name          string
	RunsRoot      string
	BaseHarness   string
	Tasks         []ResolvedTask
	AgySubstrate  *agy.Substrate
	GoProxyOff    bool
	GoCacheDir    string
	GoModCacheDir string
	LLMJudge      *LLMJudgeOptions
	// ExecuteHook optionally overrides rollout execution in unit tests.
	ExecuteHook func(ctx context.Context, taskID, harnessDir, runID string, timeoutSec int) (string, error)
}

// Adapter implements `bench.BenchmarkAdapter`, `bench.DeliverableFilesProvider`,
// and `bench.ArtifactsIntactProvider` for bundled Go coding tasks.
type Adapter struct {
	benchSpec     spec.BenchSpec
	baseHarness   string
	sub           *agy.Substrate
	tasksOrder    []string
	tasksByID     map[string]ResolvedTask
	goProxyOff    bool
	goCacheDir    string
	goModCacheDir string
	llmJudge      *LLMJudgeOptions
	executeHook   func(ctx context.Context, taskID, harnessDir, runID string, timeoutSec int) (string, error)
}

// NewAdapter constructs a `godev.Adapter` from validated options.
func NewAdapter(opts AdapterOptions) (*Adapter, error) {
	if len(opts.Tasks) == 0 {
		return nil, errors.New("godev: at least one task is required")
	}
	name := strings.TrimSpace(opts.Name)
	if name == "" {
		name = "godev"
	}
	runsRoot := strings.TrimSpace(opts.RunsRoot)
	if runsRoot == "" {
		runsRoot = filepath.Join(".", "runs", name)
	}
	absRuns, err := filepath.Abs(runsRoot)
	if err != nil {
		return nil, err
	}
	baseHarness := strings.TrimSpace(opts.BaseHarness)
	if baseHarness == "" {
		baseHarness = defaultBaseHarnessPath()
	}
	absBase, err := filepath.Abs(baseHarness)
	if err != nil {
		return nil, err
	}
	if !tree.IsTree(tree.AgySurface(), absBase) {
		return nil, fmt.Errorf("godev: base harness %s is not a valid AGY harness tree", absBase)
	}

	sub := opts.AgySubstrate
	if sub == nil {
		sub = agy.New(agy.Options{})
	}

	ch := spec.ChannelSpec{
		Kind:    "agy",
		Model:   "gemini-4-neon-high",
		Effort:  "high",
		Steps:   120,
		Timeout: 3600,
	}
	bs := spec.BenchSpec{
		Name:             name,
		RunsRoot:         absRuns,
		InstallMode:      spec.InstallAgyWorkspace,
		Prompts:          DefaultBenchPrompts(),
		Channels:         map[string]spec.ChannelSpec{"proposer": ch, "selector": ch},
		AllowSubagents:   true,
		StateDeliverable: true,
		ReservedScripts:  []string{"ci.sh"},
		ObsTrunc:         spec.DefaultObsTrunc,
	}.WithDefaults()
	if err := bs.Validate(); err != nil {
		return nil, err
	}

	order := make([]string, 0, len(opts.Tasks))
	byID := make(map[string]ResolvedTask, len(opts.Tasks))
	for _, t := range opts.Tasks {
		order = append(order, t.ID)
		byID[t.ID] = t
	}
	return &Adapter{
		benchSpec:     bs,
		baseHarness:   absBase,
		sub:           sub,
		tasksOrder:    order,
		tasksByID:     byID,
		goProxyOff:    opts.GoProxyOff,
		goCacheDir:    opts.GoCacheDir,
		goModCacheDir: opts.GoModCacheDir,
		llmJudge:      opts.LLMJudge,
		executeHook:   opts.ExecuteHook,
	}, nil
}

// SetLLMJudge attaches or clears optional Layer 3 adversarial LLM judging on this adapter.
func (a *Adapter) SetLLMJudge(opts *LLMJudgeOptions) {
	a.llmJudge = opts
}

// SetStaticAuditPolicy updates Layer 2 static anti-pattern scanning settings across all tasks in a.
func (a *Adapter) SetStaticAuditPolicy(enabled bool, mode string) {
	normMode := strings.ToLower(strings.TrimSpace(mode))
	if normMode == "" {
		normMode = StaticAuditModeAdvisory
	}
	for id, t := range a.tasksByID {
		e := enabled
		t.StaticAudit = e
		t.StaticAuditMode = normMode
		t.Verify.StaticAudit = &e
		t.Verify.StaticAuditMode = normMode
		a.tasksByID[id] = t
	}
}

// NewAdapterFromManifest loads manifestPath and builds a ready `Adapter`.
func NewAdapterFromManifest(manifestPath, runsRoot, baseHarnessOverride string, sub *agy.Substrate) (*Adapter, error) {
	m, tasks, manifestBase, err := LoadManifest(manifestPath)
	if err != nil {
		return nil, err
	}
	baseH := strings.TrimSpace(baseHarnessOverride)
	if baseH == "" {
		baseH = manifestBase
	}
	goProxyOff := true
	if m.GoProxyOff != nil {
		goProxyOff = *m.GoProxyOff
	}
	return NewAdapter(AdapterOptions{
		Name:         m.Name,
		RunsRoot:     runsRoot,
		BaseHarness:  baseH,
		Tasks:        tasks,
		AgySubstrate: sub,
		GoProxyOff:   goProxyOff,
	})
}

func defaultBaseHarnessPath() string {
	for _, cand := range []string{
		filepath.Join("harnesses", "godev-base"),
		filepath.Join("..", "..", "..", "harnesses", "godev-base"),
	} {
		if tree.IsTree(tree.AgySurface(), cand) {
			return cand
		}
	}
	return filepath.Join("harnesses", "godev-base")
}

// Spec returns the Go coding BenchSpec.
func (a *Adapter) Spec() spec.BenchSpec { return a.benchSpec }

// Substrate returns the AGY substrate descriptor.
func (a *Adapter) Substrate() bench.SubstrateLike { return a.sub }

// BaseHarness returns the unmodified starting Go coding harness directory.
func (a *Adapter) BaseHarness() string { return a.baseHarness }

// Tasks returns task IDs in stable manifest order.
func (a *Adapter) Tasks(string) ([]string, error) {
	return slices.Clone(a.tasksOrder), nil
}

// Task returns the resolved task specification for taskID.
func (a *Adapter) Task(taskID string) (ResolvedTask, bool) {
	t, ok := a.tasksByID[taskID]
	return t, ok
}

// DomainOf returns the domain name for taskID.
func (a *Adapter) DomainOf(taskID string) string {
	if t, ok := a.tasksByID[taskID]; ok {
		return t.Domain
	}
	return "general"
}

// TaskPrompt returns the answer-free task prompt for taskID.
func (a *Adapter) TaskPrompt(taskID string) string {
	if t, ok := a.tasksByID[taskID]; ok {
		return t.ResolvedText
	}
	return ""
}

// ValidateTree enforces any Go-adapter-specific invariants on an edited harness tree.
func (a *Adapter) ValidateTree(t tree.Tree) error {
	if strings.TrimSpace(t["system.md"]) == "" {
		return errors.New("godev: system.md must not be empty")
	}
	return nil
}

// Execute runs one isolated bundle-backed solver rollout idempotently by runID.
func (a *Adapter) Execute(ctx context.Context, taskID, harnessDir, runID string, timeoutSec int) (string, error) {
	if a.executeHook != nil {
		return a.executeHook(ctx, taskID, harnessDir, runID, timeoutSec)
	}
	task, ok := a.tasksByID[taskID]
	if !ok {
		return "", fmt.Errorf("godev: unknown task %q", taskID)
	}
	treeSrc := harnessDir
	if treeSrc == "" {
		treeSrc = a.baseHarness
	}
	runDir := filepath.Join(a.benchSpec.RunsRoot, "executions", filepath.FromSlash(runID))

	inputsFP, err := runmark.BundleInputsFingerprint(task.ResolvedText, task.AbsBundle)
	if err != nil {
		return "", err
	}
	if runmark.IsComplete(runDir, runmark.Options{
		HarnessDir:   treeSrc,
		MatchHarness: true,
		HasInputs:    true,
		Inputs:       inputsFP,
	}) && a.ArtifactsIntact(runDir) {
		return runDir, nil
	}

	inst, err := a.sub.Materialise(treeSrc, a.benchSpec, nil)
	if err != nil {
		return "", err
	}
	defer func() {
		_ = os.RemoveAll(inst.StagingDir)
	}()

	tSec := timeoutSec
	if tSec <= 0 {
		tSec = task.TimeoutSec
	}
	if tSec <= 0 {
		tSec = 900
	}

	rr, err := a.sub.RunRollout(ctx, agy.RolloutSpec{
		RunID:          runID,
		Prompt:         task.ResolvedText,
		BundlePath:     task.AbsBundle,
		BundleRef:      task.BundleRef,
		LeakGlobs:      task.LeakGlobs,
		Install:        inst,
		RunDir:         runDir,
		TimeoutSec:     tSec,
		AllowSubagents: a.benchSpec.AllowSubagents,
		HarvestGit:     true,
		GoCacheDir:     a.goCacheDir,
		GoModCacheDir:  a.goModCacheDir,
		GoProxyOff:     a.goProxyOff,
		MarkOnSuccess:  true,
		InputsFP:       inputsFP,
	})
	if err != nil {
		return "", err
	}
	if !rr.OK {
		return "", fmt.Errorf("godev: rollout %s failed: %s", runID, rr.Error)
	}
	return runDir, nil
}

// Delivered reports whether runDir produced a non-empty patch or commit delta.
func (a *Adapter) Delivered(runDir string) bool {
	if raw, err := os.ReadFile(filepath.Join(runDir, "changed_files.json")); err == nil {
		var h agy.GitHarvest
		if json.Unmarshal(raw, &h) == nil {
			return h.HasChanges
		}
	}
	raw, err := os.ReadFile(filepath.Join(runDir, "patch.diff"))
	return err == nil && len(strings.TrimSpace(string(raw))) > 0
}

// ArtifactsIntact checks that cached rollout artifacts remain present on disk.
func (a *Adapter) ArtifactsIntact(runDir string) bool {
	if _, err := os.Stat(filepath.Join(runDir, "patch.diff")); err != nil {
		return false
	}
	for _, tx := range []string{"trajectory.full.jsonl", "trajectory.stream.jsonl", "trajectory.md"} {
		if st, err := os.Stat(filepath.Join(runDir, tx)); err == nil && st.Mode().IsRegular() {
			return true
		}
	}
	return false
}

// Trajectory renders the rollout execution log in the shared grammar.
func (a *Adapter) Trajectory(runDir string, obsTrunc int) (string, error) {
	for _, name := range []string{"trajectory.full.jsonl", "trajectory.stream.jsonl"} {
		p := filepath.Join(runDir, name)
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			return agy.ReadTrajectory(p, obsTrunc, 0, 400)
		}
	}
	if raw, err := os.ReadFile(filepath.Join(runDir, "trajectory.md")); err == nil {
		return string(raw), nil
	}
	return "", fmt.Errorf("godev: no trajectory found in %s", runDir)
}

// DeliverableText renders the changed-file summary and unified `patch.diff`.
func (a *Adapter) DeliverableText(runDir string) (string, error) {
	patchBytes, err := os.ReadFile(filepath.Join(runDir, "patch.diff"))
	if err != nil {
		return "", err
	}
	var b strings.Builder
	if metaBytes, mErr := os.ReadFile(filepath.Join(runDir, "changed_files.json")); mErr == nil {
		var h agy.GitHarvest
		if json.Unmarshal(metaBytes, &h) == nil && h.Stat != "" {
			b.WriteString("## Diffstat\n\n```\n")
			b.WriteString(h.Stat)
			b.WriteString("\n```\n\n")
		}
	}
	b.WriteString("## Patch\n\n```diff\n")
	b.Write(patchBytes)
	if !strings.HasSuffix(string(patchBytes), "\n") {
		b.WriteByte('\n')
	}
	b.WriteString("```\n")
	return b.String(), nil
}

// DeliverableFiles returns `patch.diff` and snapshots of modified text files under `changed/`.
func (a *Adapter) DeliverableFiles(runDir string) (map[string]string, error) {
	out := make(map[string]string)
	if patchBytes, err := os.ReadFile(filepath.Join(runDir, "patch.diff")); err == nil {
		out["patch.diff"] = string(patchBytes)
	}
	changedDir := filepath.Join(runDir, "changed")
	_ = filepath.WalkDir(changedDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, rErr := filepath.Rel(changedDir, p)
		if rErr != nil {
			return nil
		}
		raw, rdErr := os.ReadFile(p)
		if rdErr == nil {
			out["changed/"+filepath.ToSlash(rel)] = string(raw)
		}
		return nil
	})
	return out, nil
}

// Score verifies a finished rollout post-hoc by unpacking a clean checkout of
// the task's standalone bundle, applying `patch.diff`, overlaying any hidden
// verification tests, and running `go test -json` (plus optional `go vet`,
// `golangci-lint`, or custom command).
func (a *Adapter) Score(ctx context.Context, runDir, taskID string) (map[string]any, error) {
	task, ok := a.tasksByID[taskID]
	if !ok {
		return nil, fmt.Errorf("godev: score unknown task %q", taskID)
	}
	patchPath := filepath.Join(runDir, "patch.diff")
	patchBytes, err := os.ReadFile(patchPath)
	if err != nil {
		return map[string]any{
			"n_passed":   0,
			"n_criteria": 1,
			"error":      "missing patch.diff",
		}, nil
	}
	score, err := VerifyPatch(ctx, task, patchBytes, a.goProxyOff)
	if err != nil {
		return nil, err
	}
	// Short-circuit Layer 3 if Layer 1 failed compilation or tests.
	if a.llmJudge != nil && a.llmJudge.Channel != nil && isVerifyScorePassing(score) {
		var staticRep *StaticAuditReport
		if sr, ok := score["static_audit"].(StaticAuditReport); ok {
			staticRep = &sr
		}
		jOpts := *a.llmJudge
		jOpts.GoProxyOff = a.goProxyOff
		rep, jErr := JudgePatchWithLLM(ctx, task, patchBytes, staticRep, jOpts)
		if jErr != nil && rep.Error == "" {
			rep.Error = jErr.Error()
			rep.Verdict = "error"
		}
		AttachLLMJudgeToScore(score, rep, jOpts.Gate)
	}
	return score, nil
}

// VerifyPatch applies patchBytes to a fresh checkout of task.AbsBundle, overlays
// hidden verification tests, and runs the configured Go test/vet/lint checks.
func VerifyPatch(ctx context.Context, task ResolvedTask, patchBytes []byte, goProxyOff bool) (map[string]any, error) {
	verifyStart := time.Now()
	workDir, err := os.MkdirTemp("", "harness2-godev-verify-")
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = os.RemoveAll(workDir)
	}()
	auxDir, err := os.MkdirTemp("", "harness2-godev-aux-")
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = os.RemoveAll(auxDir)
	}()

	if _, err := agy.UnpackBundle(ctx, task.AbsBundle, task.BundleRef, workDir); err != nil {
		return nil, fmt.Errorf("godev verify unpack: %w", err)
	}

	if len(strings.TrimSpace(string(patchBytes))) > 0 {
		applyPath := filepath.Join(workDir, ".harness2_candidate.patch")
		if err := os.WriteFile(applyPath, patchBytes, 0o600); err != nil {
			return nil, err
		}
		applyArgs := []string{"apply", "--whitespace=nowarn"}
		if task.AbsTestPatch != "" || len(task.AbsTestFiles) > 0 {
			// When judging against authoritative hidden tests, exclude candidate
			// *_test.go edits so same-package helper/test names cannot redeclare hidden
			// test symbols and candidate tests cannot alter the authoritative test count.
			applyArgs = append(applyArgs, "--exclude=*_test.go")
		}
		applyArgs = append(applyArgs, applyPath)
		res, aErr := procx.Run(ctx, procx.Spec{
			Bin:     "git",
			Args:    applyArgs,
			Dir:     workDir,
			Timeout: 30 * time.Second,
		})
		_ = os.Remove(applyPath)
		if aErr != nil || res.ExitCode != 0 {
			return map[string]any{
				"n_passed":   0,
				"n_criteria": 1,
				"error":      fmt.Sprintf("git apply failed: %s", strings.TrimSpace(res.Stderr)),
			}, nil
		}
	}

	// Overlay hidden verification test patch / files (judge-only).
	// Reset any paths targeted by AbsTestPatch back to HEAD first so candidate
	// edits to canonical *_test.go files never collide with authoritative tests.
	if task.AbsTestPatch != "" {
		if rErr := resetPatchTargetsToHEAD(ctx, workDir, task.AbsTestPatch); rErr != nil {
			return nil, fmt.Errorf("godev verify reset hidden test_patch targets %s: %w", task.AbsTestPatch, rErr)
		}
		res, aErr := procx.Run(ctx, procx.Spec{
			Bin:     "git",
			Args:    []string{"apply", "--whitespace=nowarn", task.AbsTestPatch},
			Dir:     workDir,
			Timeout: 30 * time.Second,
		})
		if aErr != nil || res.ExitCode != 0 {
			return nil, fmt.Errorf("godev verify apply hidden test_patch %s failed: %s", task.AbsTestPatch, strings.TrimSpace(res.Stderr))
		}
	}
	for _, tf := range task.AbsTestFiles {
		raw, rErr := os.ReadFile(tf)
		if rErr != nil {
			return nil, fmt.Errorf("godev verify read hidden test_file %s: %w", tf, rErr)
		}
		dst := filepath.Join(workDir, filepath.Base(tf))
		if wErr := os.WriteFile(dst, raw, 0o644); wErr != nil {
			return nil, wErr
		}
	}

	env := verifyEnv(goProxyOff, auxDir)
	env = attachGoForgeSiblingWork(env, workDir, auxDir, task.ReposRoot)
	timeout := time.Duration(task.VerifyTimeout) * time.Second
	if timeout <= 0 {
		timeout = 300 * time.Second
	}
	pStats := ComputePatchStats(patchBytes)

	// Custom verification command overrides default go test scoring when specified.
	if len(task.Verify.Cmd) > 0 {
		res, rErr := procx.Run(ctx, procx.Spec{
			Bin:     task.Verify.Cmd[0],
			Args:    task.Verify.Cmd[1:],
			Dir:     workDir,
			Env:     env,
			Timeout: timeout,
		})
		if rErr != nil {
			return nil, rErr
		}
		passed := 0
		if res.ExitCode == 0 {
			passed = 1
		}
		return map[string]any{
			"n_passed":   passed,
			"n_criteria": 1,
			"exit_code":  res.ExitCode,
			"output":     strings.TrimSpace(res.Stdout + "\n" + res.Stderr),
		}, nil
	}

	// Run `go test -json [-race] [-coverprofile=...] -count=1 <pkgs...>`.
	coverPath := ""
	testArgs := []string{"test", "-json", "-count=1"}
	if task.RaceEnabled {
		testArgs = append(testArgs, "-race")
	}
	if task.CollectCoverage {
		coverPath = filepath.Join(auxDir, "cover.out")
		testArgs = append(testArgs, "-coverprofile="+coverPath)
	}
	if strings.TrimSpace(task.Verify.TestSkip) != "" {
		testArgs = append(testArgs, "-skip="+strings.TrimSpace(task.Verify.TestSkip))
	}
	testArgs = append(testArgs, task.TestPackages...)
	testRes, tErr := procx.Run(ctx, procx.Spec{
		Bin:     "go",
		Args:    testArgs,
		Dir:     workDir,
		Env:     env,
		Timeout: timeout,
	})
	if tErr != nil && testRes.ExitCode == 0 {
		return nil, tErr
	}

	allowSkipped := task.Verify.AllowSkippedTests && task.AbsTestPatch == "" && len(task.AbsTestFiles) == 0
	passedTests, totalTests, skippedNames, failedNames, buildFailures := parseGoTestJSONWithOptions(testRes.Stdout, allowSkipped)
	if len(buildFailures) > 0 {
		for _, bf := range buildFailures {
			failedNames = append(failedNames, "build_fail:"+bf)
		}
	}
	if totalTests == 0 {
		// Build failure or zero tests matched.
		totalTests = 1
		if testRes.ExitCode == 0 && len(buildFailures) == 0 {
			passedTests = 1
		} else if len(failedNames) == 0 {
			failedNames = append(failedNames, "build_or_package_error")
		}
	} else if testRes.ExitCode != 0 && len(failedNames) == 0 {
		// Guard against non-zero `go test` exit without named test failures (e.g. init panic / package race).
		totalTests++
		failedNames = append(failedNames, "go_test_nonzero_exit")
	}

	totalCriteria := totalTests
	passedCriteria := passedTests

	out := map[string]any{
		"test_passed":      passedTests,
		"test_total":       totalTests,
		"failed_tests":     failedNames,
		"prod_loc_added":   pStats.ProdLOCAdded,
		"prod_loc_deleted": pStats.ProdLOCDeleted,
		"test_loc_added":   pStats.TestLOCAdded,
		"test_loc_deleted": pStats.TestLOCDeleted,
		"changed_files":    pStats.ChangedFiles,
	}
	if len(skippedNames) > 0 {
		out["test_skipped"] = len(skippedNames)
		out["skipped_tests"] = skippedNames
	}
	if coverPath != "" && len(buildFailures) == 0 {
		if st, stErr := os.Stat(coverPath); stErr == nil && st.Size() > 0 {
			covRes, cErr := procx.Run(ctx, procx.Spec{
				Bin:     "go",
				Args:    []string{"tool", "cover", "-func=" + coverPath},
				Dir:     workDir,
				Env:     env,
				Timeout: 30 * time.Second,
			})
			if cErr == nil && covRes.ExitCode == 0 {
				if totalCov, pkgCov, ok := parseGoCoverFunc(covRes.Stdout); ok {
					out["coverage_pct"] = totalCov
					if len(pkgCov) > 0 {
						out["package_coverage"] = pkgCov
					}
				}
			}
		}
	}
	if len(buildFailures) > 0 {
		out["build_failed"] = true
		out["build_failed_packages"] = buildFailures
		out["test_output"] = tailText(strings.TrimSpace(testRes.Stdout+"\n"+testRes.Stderr), 4000)
	}

	if task.Verify.RunVet {
		totalCriteria++
		vetRes, _ := procx.Run(ctx, procx.Spec{
			Bin:     "go",
			Args:    append([]string{"vet"}, task.TestPackages...),
			Dir:     workDir,
			Env:     env,
			Timeout: 60 * time.Second,
		})
		vetOK := vetRes.ExitCode == 0
		out["vet_ok"] = vetOK
		if vetOK {
			passedCriteria++
		} else {
			out["vet_output"] = tailText(strings.TrimSpace(vetRes.Stdout+"\n"+vetRes.Stderr), 4000)
		}
	}

	if task.Verify.RunLint {
		totalCriteria++
		lintRes, _ := procx.Run(ctx, procx.Spec{
			Bin:     "golangci-lint",
			Args:    []string{"run"},
			Dir:     workDir,
			Env:     env,
			Timeout: 120 * time.Second,
		})
		lintOK := lintRes.ExitCode == 0
		out["lint_ok"] = lintOK
		if lintOK {
			passedCriteria++
		} else {
			out["lint_output"] = tailText(strings.TrimSpace(lintRes.Stdout+"\n"+lintRes.Stderr), 4000)
		}
	}

	if task.Verify.RunCIScript {
		if ciSpec, ok := v3drive.ResolveRepoCI(workDir); ok {
			totalCriteria++
			ciEnv := v3drive.BuildRepoCIEnv(env, ciSpec)
			ciRes, _ := procx.Run(ctx, procx.Spec{
				Bin:     ciSpec.Bin,
				Args:    ciSpec.Args,
				Dir:     workDir,
				Env:     ciEnv,
				Timeout: timeout,
			})
			ciOK := ciRes.ExitCode == 0
			out["ci_ok"] = ciOK
			if ciOK {
				passedCriteria++
			} else {
				out["ci_output"] = summarizeFailureOutput(strings.TrimSpace(ciRes.Stdout+"\n"+ciRes.Stderr), 4000)
			}
		}
	}

	// Layer 2: fast deterministic Go AST static anti-pattern scan over diff-touched files.
	runStaticAudit := task.StaticAudit || task.Verify.StaticAudit == nil
	if task.Verify.StaticAudit != nil {
		runStaticAudit = *task.Verify.StaticAudit
	}
	if runStaticAudit && len(buildFailures) == 0 {
		staticMode := strings.ToLower(strings.TrimSpace(task.StaticAuditMode))
		if staticMode == "" {
			staticMode = strings.ToLower(strings.TrimSpace(task.Verify.StaticAuditMode))
		}
		if staticMode == "" {
			staticMode = StaticAuditModeAdvisory
		}
		if sRep, sErr := AnalyzeStaticAntiPatterns(workDir, patchBytes, staticMode); sErr == nil {
			out["static_audit"] = sRep
			out["static_blocking"] = sRep.BlockingCount
			out["static_advisory"] = sRep.AdvisoryCount
			staticOK := sRep.BlockingCount == 0
			out["static_audit_ok"] = staticOK
			if staticMode == StaticAuditModeBlocking {
				totalCriteria++
				if staticOK {
					passedCriteria++
				}
			}
		}
	}

	// If any package failed to compile/build against the verification test suite,
	// do not let sibling packages inflate the score: a non-compiling patch scores 0.
	if len(buildFailures) > 0 {
		passedCriteria = 0
	}

	out["n_passed"] = passedCriteria
	out["n_criteria"] = totalCriteria
	out["verify_duration_sec"] = time.Since(verifyStart).Seconds()
	return out, nil
}

// PatchDiffStats summarizes production and test line counts extracted from a unified diff.
type PatchDiffStats struct {
	ProdLOCAdded   int      `json:"prod_loc_added"`
	ProdLOCDeleted int      `json:"prod_loc_deleted"`
	TestLOCAdded   int      `json:"test_loc_added"`
	TestLOCDeleted int      `json:"test_loc_deleted"`
	ChangedFiles   []string `json:"changed_files"`
}

// ComputePatchStats parses unified diff text in pure Go and counts added/deleted
// lines split across production Go files vs `*_test.go` files.
func ComputePatchStats(patchBytes []byte) PatchDiffStats {
	var st PatchDiffStats
	seen := make(map[string]struct{})
	curFile := ""
	sc := bufio.NewScanner(strings.NewReader(string(patchBytes)))
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		ln := sc.Text()
		if strings.HasPrefix(ln, "+++ ") {
			target := strings.TrimSpace(strings.TrimPrefix(ln, "+++ "))
			target = strings.TrimPrefix(target, "b/")
			if target == "/dev/null" {
				curFile = ""
				continue
			}
			curFile = target
			if _, ok := seen[curFile]; !ok {
				seen[curFile] = struct{}{}
				st.ChangedFiles = append(st.ChangedFiles, curFile)
			}
			continue
		}
		if curFile == "" || !strings.HasSuffix(curFile, ".go") {
			continue
		}
		if strings.HasPrefix(ln, "+") && !strings.HasPrefix(ln, "+++") {
			if strings.HasSuffix(curFile, "_test.go") {
				st.TestLOCAdded++
			} else {
				st.ProdLOCAdded++
			}
		} else if strings.HasPrefix(ln, "-") && !strings.HasPrefix(ln, "---") {
			if strings.HasSuffix(curFile, "_test.go") {
				st.TestLOCDeleted++
			} else {
				st.ProdLOCDeleted++
			}
		}
	}
	slices.Sort(st.ChangedFiles)
	return st
}

// parseGoCoverFunc parses `go tool cover -func` output into total statement coverage %
// and per-file/package average coverage.
func parseGoCoverFunc(stdout string) (float64, map[string]float64, bool) {
	var total float64
	foundTotal := false
	pkgSum := make(map[string]float64)
	pkgCount := make(map[string]int)

	for _, raw := range strings.Split(stdout, "\n") {
		ln := strings.TrimSpace(raw)
		if ln == "" {
			continue
		}
		fields := strings.Fields(ln)
		if len(fields) < 3 {
			continue
		}
		pctStr := strings.TrimSuffix(fields[len(fields)-1], "%")
		pct, err := strconv.ParseFloat(pctStr, 64)
		if err != nil {
			continue
		}
		if strings.HasPrefix(fields[0], "total:") {
			total = pct
			foundTotal = true
			continue
		}
		filePart, _, _ := strings.Cut(fields[0], ":")
		if filePart != "" {
			pkgDir := filepath.ToSlash(filepath.Dir(filePart))
			pkgSum[pkgDir] += pct
			pkgCount[pkgDir]++
		}
	}
	pkgAvg := make(map[string]float64, len(pkgSum))
	for k, s := range pkgSum {
		if n := pkgCount[k]; n > 0 {
			pkgAvg[k] = float64(int(s/float64(n)*10+0.5)) / 10
		}
	}
	return total, pkgAvg, foundTotal
}

func verifyEnv(goProxyOff bool, workDir string) []string {
	rawEnv := config.ScrubEnv(nil)
	var extraPaths []string
	if goPath, err := exec.LookPath("go"); err == nil {
		if resolved, rErr := filepath.EvalSymlinks(goPath); rErr == nil {
			goPath = resolved
		}
		gb := filepath.Dir(goPath)
		if st, sErr := os.Stat(gb); sErr == nil && st.IsDir() {
			extraPaths = append(extraPaths, gb)
		}
	}
	var dotnetRoot string
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		for _, sub := range []string{
			filepath.Join(home, ".local", "bin"),
			filepath.Join(home, ".dotnet"),
			filepath.Join(home, ".dotnet", "tools"),
			filepath.Join(home, ".elan", "bin"),
		} {
			if st, err := os.Stat(sub); err == nil && st.IsDir() {
				extraPaths = append(extraPaths, sub)
				if sub == filepath.Join(home, ".dotnet") {
					dotnetRoot = sub
				}
			}
		}
	}

	env := make([]string, 0, len(rawEnv)+4)
	sawPath := false
	sawDotnetRoot := false
	for _, kv := range rawEnv {
		if strings.HasPrefix(kv, "GOLANGCI_LINT_CACHE=") || strings.HasPrefix(kv, "TMPDIR=") || (goProxyOff && strings.HasPrefix(kv, "GOPROXY=")) {
			continue
		}
		if strings.HasPrefix(kv, "DOTNET_ROOT=") {
			sawDotnetRoot = true
		}
		if strings.HasPrefix(kv, "PATH=") {
			sawPath = true
			cur := strings.TrimPrefix(kv, "PATH=")
			parts := filepath.SplitList(cur)
			for _, ep := range extraPaths {
				if !slices.Contains(parts, ep) {
					parts = append(parts, ep)
				}
			}
			env = append(env, "PATH="+strings.Join(parts, string(os.PathListSeparator)))
			continue
		}
		env = append(env, kv)
	}
	if !sawPath && len(extraPaths) > 0 {
		env = append(env, "PATH="+strings.Join(extraPaths, string(os.PathListSeparator)))
	}
	if !sawDotnetRoot && dotnetRoot != "" {
		env = append(env, "DOTNET_ROOT="+dotnetRoot)
	}
	if workDir != "" {
		tmpSub := filepath.Join(workDir, ".tmp")
		_ = os.MkdirAll(tmpSub, 0o755)
		env = append(env,
			"TMPDIR="+tmpSub,
			"GOLANGCI_LINT_CACHE="+filepath.Join(workDir, ".golangci-lint-cache"),
		)
	}
	if goProxyOff {
		env = append(env, "GOPROXY=off")
	}
	return env
}

// attachGoForgeSiblingWork synthesizes a temporary go.work inside auxDir when
// workDir's go.mod requires goforge.dev/goplus/std and a local sibling
// <reposRoot>/goplus-cmplt/std checkout exists. This lets offline VerifyPatch
// (GOPROXY=off) test gosmt-cmplt patches without requiring goforge.dev/goplus/std
// in GOMODCACHE or passing --skip-verify.
func attachGoForgeSiblingWork(env []string, workDir, auxDir, reposRoot string) []string {
	raw, err := os.ReadFile(filepath.Join(workDir, "go.mod"))
	if err != nil || !strings.Contains(string(raw), "goforge.dev/goplus/std") {
		return env
	}
	root := strings.TrimSpace(reposRoot)
	if root == "" {
		root = v3drive.DefaultReposRoot()
	}
	stdDir := filepath.Join(root, "goplus-cmplt", "std")
	if st, sErr := os.Stat(filepath.Join(stdDir, "go.mod")); sErr != nil || st.IsDir() {
		return env
	}
	absStd, err := filepath.Abs(stdDir)
	if err != nil {
		return env
	}
	absWork, err := filepath.Abs(workDir)
	if err != nil {
		return env
	}
	goWorkPath := filepath.Join(auxDir, "verify.work")
	goWorkBody := fmt.Sprintf("go 1.26.0\n\nuse (\n\t%s\n\t%s\n)\n", absWork, absStd)
	if err := os.WriteFile(goWorkPath, []byte(goWorkBody), 0o644); err != nil {
		return env
	}
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if strings.HasPrefix(kv, "GOWORK=") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "GOWORK="+goWorkPath)
}

func resetPatchTargetsToHEAD(ctx context.Context, workDir, patchPath string) error {
	numRes, nErr := procx.Run(ctx, procx.Spec{
		Bin:     "git",
		Args:    []string{"apply", "--numstat", "-z", patchPath},
		Dir:     workDir,
		Timeout: 15 * time.Second,
	})
	if nErr != nil || numRes.ExitCode != 0 {
		return fmt.Errorf("git apply --numstat -z %s failed: %s (err=%v)", patchPath, strings.TrimSpace(numRes.Stderr), nErr)
	}
	seen := make(map[string]struct{})
	var targets []string
	addTarget := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" || p == "/dev/null" {
			return
		}
		if _, ok := seen[p]; !ok {
			seen[p] = struct{}{}
			targets = append(targets, p)
		}
	}
	parts := strings.Split(numRes.Stdout, "\x00")
	for i := 0; i < len(parts); i++ {
		rec := parts[i]
		if rec == "" {
			continue
		}
		cols := strings.SplitN(rec, "\t", 3)
		if len(cols) < 3 {
			continue
		}
		if cols[2] == "" {
			// Rename/copy record in -z mode: next two NUL-delimited fields are old and new paths.
			if i+2 < len(parts) {
				addTarget(parts[i+1])
				addTarget(parts[i+2])
				i += 2
			}
			continue
		}
		addTarget(cols[2])
	}
	for _, rel := range targets {
		checkRes, checkErr := procx.Run(ctx, procx.Spec{
			Bin:     "git",
			Args:    []string{"cat-file", "-e", "HEAD:" + rel},
			Dir:     workDir,
			Timeout: 10 * time.Second,
		})
		if checkErr != nil {
			return fmt.Errorf("git cat-file -e HEAD:%s failed: %w", rel, checkErr)
		}
		if checkRes.ExitCode == 0 {
			res, rErr := procx.Run(ctx, procx.Spec{
				Bin:     "git",
				Args:    []string{"checkout", "HEAD", "--", rel},
				Dir:     workDir,
				Timeout: 15 * time.Second,
			})
			if rErr != nil || res.ExitCode != 0 {
				return fmt.Errorf("git checkout HEAD -- %s failed: %s", rel, strings.TrimSpace(res.Stderr))
			}
		} else {
			_ = os.Remove(filepath.Join(workDir, filepath.FromSlash(rel)))
		}
	}
	return nil
}

func tailText(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	return "...(truncated)...\n" + s[len(s)-maxBytes:]
}

// summarizeFailureOutput bounds failure logs to maxBytes while preserving
// salient failure lines (`--- FAIL:`, `FAIL\t`, `ERROR:`, `Error:`, `panic:`,
// `WARNING: DATA RACE`) that occurred earlier in verbose output (e.g. `go test -v`).
func summarizeFailureOutput(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	lines := strings.Split(s, "\n")
	var highlights []string
	const maxHighlightBytes = 1800
	highlightBytes := 0
	keepContext := 0
	for _, ln := range lines {
		trimmed := strings.TrimSpace(ln)
		isKey := strings.HasPrefix(trimmed, "--- FAIL:") ||
			strings.HasPrefix(trimmed, "FAIL\t") ||
			strings.HasPrefix(trimmed, "ERROR:") ||
			strings.Contains(trimmed, "Error:") ||
			strings.HasPrefix(trimmed, "panic:") ||
			strings.Contains(trimmed, "WARNING: DATA RACE")
		if isKey {
			keepContext = 3
		}
		if keepContext > 0 && trimmed != "" {
			if highlightBytes+len(ln)+1 > maxHighlightBytes {
				break
			}
			highlights = append(highlights, ln)
			highlightBytes += len(ln) + 1
			keepContext--
		}
	}
	if len(highlights) == 0 {
		return tailText(s, maxBytes)
	}
	header := "Key failure lines:\n" + strings.Join(highlights, "\n") + "\n\nTail:\n"
	rem := maxBytes - len(header)
	if rem < 400 {
		return header[:min(len(header), maxBytes)]
	}
	return header + tailText(s, rem)
}

type goTestEvent struct {
	Action      string `json:"Action"`
	Package     string `json:"Package"`
	ImportPath  string `json:"ImportPath"`
	FailedBuild string `json:"FailedBuild"`
	Test        string `json:"Test"`
}

func parseGoTestJSON(stdout string) (passed, total int, failed, buildFailures []string) {
	passed, total, _, failed, buildFailures = parseGoTestJSONWithOptions(stdout, false)
	return passed, total, failed, buildFailures
}

func parseGoTestJSONWithOptions(stdout string, allowSkipped bool) (passed, total int, skipped, failed, buildFailures []string) {
	seen := make(map[string]string) // pkg::test -> final action
	pkgHasFailedTest := make(map[string]bool)
	pkgFailed := make(map[string]bool)
	buildFailSet := make(map[string]struct{})

	sc := bufio.NewScanner(strings.NewReader(stdout))
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		ln := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(ln, "{") {
			continue
		}
		var ev goTestEvent
		if json.Unmarshal([]byte(ln), &ev) != nil {
			continue
		}
		if ev.Test == "" {
			switch ev.Action {
			case "build-fail":
				target := ev.ImportPath
				if target == "" {
					target = ev.Package
				}
				if target == "" {
					target = "unknown"
				}
				buildFailSet[target] = struct{}{}
			case "fail":
				if ev.FailedBuild != "" {
					buildFailSet[ev.FailedBuild] = struct{}{}
				} else if ev.Package != "" {
					pkgFailed[ev.Package] = true
				}
			}
			continue
		}
		if ev.Action == "pass" || ev.Action == "fail" || ev.Action == "skip" {
			key := ev.Package + "::" + ev.Test
			seen[key] = ev.Action
			if ev.Action == "fail" || (ev.Action == "skip" && !allowSkipped) {
				pkgHasFailedTest[ev.Package] = true
			}
		}
	}
	keys := make([]string, 0, len(seen))
	for k := range seen {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		switch seen[k] {
		case "pass":
			total++
			passed++
		case "fail":
			total++
			failed = append(failed, k)
		case "skip":
			if allowSkipped {
				skipped = append(skipped, k)
			} else {
				// Skipped tests intentionally do NOT count as passed to prevent t.Skip gaming.
				total++
				failed = append(failed, k+" (skipped)")
			}
		}
	}
	// Any package-level failure without a recorded failing test (e.g., compile failure,
	// init panic, or TestMain failure) counts as a failed criterion.
	pkgFailNames := make([]string, 0, len(pkgFailed))
	for p := range pkgFailed {
		if !pkgHasFailedTest[p] {
			pkgFailNames = append(pkgFailNames, p)
		}
	}
	slices.Sort(pkgFailNames)
	for _, p := range pkgFailNames {
		total++
		failed = append(failed, p+"::(package_fail)")
	}
	for bf := range buildFailSet {
		buildFailures = append(buildFailures, bf)
	}
	slices.Sort(buildFailures)
	return passed, total, skipped, failed, buildFailures
}
