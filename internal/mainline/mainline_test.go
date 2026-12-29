package mainline

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/atif"
	"github.com/bdkaizer/cine-harness2go/internal/bench/godev"
	"github.com/bdkaizer/cine-harness2go/internal/broker"
	"github.com/bdkaizer/cine-harness2go/internal/core/library"
	"github.com/bdkaizer/cine-harness2go/internal/core/proposer"
	"github.com/bdkaizer/cine-harness2go/internal/core/store"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
	"github.com/bdkaizer/cine-harness2go/internal/ledgerdoc"
	"github.com/bdkaizer/cine-harness2go/internal/mailbox"
	"github.com/bdkaizer/cine-harness2go/internal/preflight"
	"github.com/bdkaizer/cine-harness2go/internal/substrate/agy"
)

type stubGraph struct {
	bySymbol map[string][]string
}

func (g stubGraph) Impact(_ context.Context, symbol string, depth int) (preflight.Impact, error) {
	files := g.bySymbol[symbol]
	nodes := make([]preflight.Node, 0, len(files))
	for i, f := range files {
		name := symbol
		if i > 0 {
			name = "CallerOf" + strings.ReplaceAll(symbol, ".", "")
		}
		nodes = append(nodes, preflight.Node{Name: name, Kind: "function", FilePath: f, StartLine: 10})
	}
	return preflight.Impact{Symbol: symbol, Depth: depth, Affected: nodes}, nil
}

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func setupCineToolsRepo(t *testing.T) (reposRoot, repoDir, baseSHA string) {
	t.Helper()
	reposRoot = t.TempDir()
	repoDir = filepath.Join(reposRoot, "cine-tools")
	if err := os.MkdirAll(filepath.Join(repoDir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "go.mod"), []byte("module github.com/bdkaizer/cine-tools\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "a.go"), []byte("package tools\n\nfunc Alpha() int { return 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "b.go"), []byte("package tools\n\nfunc Beta() int { return 2 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	backlog := `# cine-tools Review Backlog

## Deferred

### ` + "`CT-1`" + ` · Actionable Minor · Harden ` + "`Alpha()`" + ` input check

Ensure ` + "`Alpha`" + ` validates bounds in ` + "`a.go`" + `.

### ` + "`CT-2`" + ` · Actionable Minor · Add ` + "`Applier.Beta`" + ` coverage

Cover ` + "`Applier.Beta`" + ` edge cases.

---

## Resolved
`
	if err := os.WriteFile(filepath.Join(repoDir, "docs", "REVIEW_BACKLOG.md"), []byte(backlog), 0o644); err != nil {
		t.Fatal(err)
	}
	plan := "# Plan\n\n## Roadmap\n\n- [x] Done item\n- [ ] Add `Gamma` helper\n```md\n- [ ] Ignored fenced item\n```\n"
	if err := os.WriteFile(filepath.Join(repoDir, "PLAN.md"), []byte(plan), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repoDir, "init", "-b", "main")
	gitRun(t, repoDir, "config", "user.name", "Test")
	gitRun(t, repoDir, "config", "user.email", "test@example.com")
	gitRun(t, repoDir, "add", ".")
	gitRun(t, repoDir, "commit", "-m", "initial")
	baseSHA = gitRun(t, repoDir, "rev-parse", "HEAD")
	return reposRoot, repoDir, baseSHA
}

func makeFormatPatch(t *testing.T, srcRepo, branch, relFile, content, subject string) string {
	t.Helper()
	clone := filepath.Join(t.TempDir(), "clone")
	gitRun(t, srcRepo, "clone", "--quiet", srcRepo, clone)
	gitRun(t, clone, "checkout", "-b", branch)
	gitRun(t, clone, "config", "user.name", "Worker")
	gitRun(t, clone, "config", "user.email", "worker@local")
	if err := os.WriteFile(filepath.Join(clone, relFile), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, clone, "add", relFile)
	gitRun(t, clone, "commit", "-m", subject)
	outPatch := filepath.Join(t.TempDir(), Slug(branch)+".patch")
	raw := gitRun(t, clone, "format-patch", "--binary", "--stdout", "HEAD~1..HEAD")
	if err := os.WriteFile(outPatch, []byte(raw+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return outPatch
}

func TestPilotRepoRestriction(t *testing.T) {
	for _, r := range []string{"", "cine-fx", "cine-domain", "staged", "../cine-tools"} {
		if err := ValidateRepo(r); !errors.Is(err, ErrRepoNotAllowed) {
			t.Errorf("repo %q: want ErrRepoNotAllowed, got %v", r, err)
		}
	}
	if err := ValidateRepo("cine-tools"); err != nil {
		t.Fatalf("cine-tools must be allowed: %v", err)
	}
}

func TestDiscoverTasksAndExtractSeeds(t *testing.T) {
	reposRoot, _, _ := setupCineToolsRepo(t)
	reg, err := ledgerdoc.NewRegistry(reposRoot, nil)
	if err != nil {
		t.Fatal(err)
	}
	tasks, err := DiscoverTasks(reg, DiscoverOptions{Repo: "cine-tools"})
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 3 {
		t.Fatalf("want 3 tasks (2 backlog + 1 plan), got %d: %+v", len(tasks), tasks)
	}
	if tasks[0].BacklogID != "CT-1" || !reflect.DeepEqual(tasks[0].Seeds, []string{"Alpha"}) {
		t.Fatalf("task 0 wrong: %+v", tasks[0])
	}
	if tasks[1].BacklogID != "CT-2" || !reflect.DeepEqual(tasks[1].Seeds, []string{"Applier.Beta"}) {
		t.Fatalf("task 1 wrong: %+v", tasks[1])
	}
	if tasks[2].Source != "plan" || !reflect.DeepEqual(tasks[2].Seeds, []string{"Gamma"}) {
		t.Fatalf("task 2 wrong: %+v", tasks[2])
	}

	filtered, err := DiscoverTasks(reg, DiscoverOptions{Repo: "cine-tools", TaskFilter: "CT-2"})
	if err != nil || len(filtered) != 1 || filtered[0].ID != "ct-2" {
		t.Fatalf("filter CT-2 failed: %+v %v", filtered, err)
	}
}

func TestMainlineRunBrokerGateExportAndMergeGatedReconcile(t *testing.T) {
	ctx := context.Background()
	reposRoot, repoDir, baseSHA := setupCineToolsRepo(t)
	st, err := store.Open(filepath.Join(t.TempDir(), "charness.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	runDir := filepath.Join(t.TempDir(), "ml-run")
	outDir := filepath.Join(t.TempDir(), "gem-out")
	libRoot := filepath.Join(t.TempDir(), "live-lib")
	fixedNow := func() time.Time { return time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC) }

	// Disjoint blast radii -> 2 parallel lanes (CT-1 on a.go, CT-2 on b.go).
	g := stubGraph{bySymbol: map[string][]string{
		"Alpha":        {"cine-tools/a.go"},
		"Applier.Beta": {"cine-tools/b.go"},
	}}

	patchA := makeFormatPatch(t, repoDir, "fix/ct-1", "a.go", "package tools\n\nfunc Alpha() int { return 10 }\n", "harness2: rollout changes")
	patchB := makeFormatPatch(t, repoDir, "fix/ct-2", "b.go", "package tools\n\nfunc Beta() int { return 20 }\n", "fix(cine-tools): Add `Applier.Beta` coverage (CT-2)")

	sum, err := Run(ctx, Options{
		Repo:        "cine-tools",
		ReposRoot:   reposRoot,
		MaxTasks:    2,
		RunDir:      runDir,
		OutDir:      outDir,
		Workers:     2,
		Graph:       g,
		Store:       st,
		LibraryRoot: libRoot,
		Now:         fixedNow,
		Worker: func(_ context.Context, task TaskSpec, _ string) (WorkerOutput, error) {
			fp := patchA
			cue := "validating Alpha bounds"
			if task.ID == "ct-2" {
				fp = patchB
				cue = "testing Applier.Beta edge cases"
			}
			return WorkerOutput{
				BaseSHA:         baseSHA,
				PatchPath:       fp,
				FormatPatchPath: fp,
				HasChanges:      true,
				Experience: &library.Experience{
					Cue:        cue,
					Lesson:     "Keep pure-stdlib error sentinels wrapped with %w.",
					Evidence:   "unit test green",
					Confidence: "high",
				},
				HarnessTree: tree.Tree{
					"memory.md": "# Mainline memory\n- lesson for " + task.ID + "\n",
				},
				AdoptedLabel: "c1",
				AdoptedWhy:   "cleanest fix",
			}, nil
		},
		Gate: func(_ context.Context, _ TaskSpec, _ WorkerOutput) (GateResult, error) {
			return GateResult{Passed: true, Summary: "ci+ast+judge green"}, nil
		},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if sum.Total != 2 || sum.Exported != 2 || sum.Failed != 0 || len(sum.Lanes) != 2 {
		t.Fatalf("unexpected RunSummary: %+v", sum)
	}
	expRawA, err := os.ReadFile(sum.Outcomes[0].ExportedPatchPath)
	if err != nil || strings.Contains(string(expRawA), "harness2: rollout changes") || !strings.Contains(string(expRawA), "Subject: [PATCH] fix(cine-tools):") {
		t.Fatalf("expected auto-harvested Subject header normalized to task title, err=%v", err)
	}

	// Verify broker persisted messages to SQLite AND consolidated ATIF trajectories.
	msgs, err := st.ListMessages(ctx, sum.SessionID, 100)
	if err != nil || len(msgs) < 8 {
		t.Fatalf("expected >=8 broker messages (task/heartbeat/patch/verdict x2), got %d (%v)", len(msgs), err)
	}
	for _, m := range msgs {
		if m.Kind == string(broker.KindVerdict) && m.RecipientRole != string(broker.RoleOrchestrator) {
			t.Fatalf("verdict routed to non-orchestrator role: %+v", m)
		}
	}
	trDoc, err := atif.ReadDocumentFile(sum.TrajectoryPath)
	if err != nil || trDoc.Meta.DocumentType != atif.DocTrajectories {
		t.Fatalf("consolidated trajectories missing/invalid: %v", err)
	}

	// CRITICAL INVARIANT: Before human merge onto main, ZERO lessons exist in SQLite or live LibraryRoot!
	preLessons, err := st.SearchLessons(ctx, store.LessonSearchOptions{Domain: "cine-tools"})
	if err != nil || len(preLessons) != 0 {
		t.Fatalf("lessons leaked before human merge: %+v %v", preLessons, err)
	}
	if _, err := os.Stat(libRoot); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("live library root must remain untouched before human merge")
	}

	// Running Reconcile BEFORE any patch lands on main promotes 0 lessons (2 pending).
	rec0, err := Reconcile(ctx, ReconcileOptions{
		RunDir:      runDir,
		ReposRoot:   reposRoot,
		LibraryRoot: libRoot,
		Store:       st,
		Now:         fixedNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec0.Promoted != 0 || rec0.Pending != 2 {
		t.Fatalf("pre-merge reconcile must keep all pending: %+v", rec0)
	}

	// Simulate human merging ONLY CT-1 onto main (via git am) and rejecting CT-2!
	gitRun(t, repoDir, "am", sum.Outcomes[0].ExportedPatchPath)

	rec1, err := Reconcile(ctx, ReconcileOptions{
		RunDir:         runDir,
		ReposRoot:      reposRoot,
		LibraryRoot:    libRoot,
		Store:          st,
		ResolveBacklog: true,
		RejectIDs:      []string{"ct-2"},
		Now:            fixedNow,
	})
	if err != nil {
		t.Fatalf("Reconcile after merge: %v", err)
	}
	if rec1.Promoted != 1 || rec1.Rejected != 1 || rec1.Pending != 0 {
		t.Fatalf("unexpected reconcile counts: %+v", rec1)
	}

	// Verify ONLY CT-1's lesson entered SQLite and live LibraryRoot, and CT-1 moved to ## Resolved!
	postLessons, err := st.SearchLessons(ctx, store.LessonSearchOptions{Domain: "cine-tools"})
	if err != nil || len(postLessons) != 1 || postLessons[0].SourceTask != "ct-1" {
		t.Fatalf("expected exactly ct-1 lesson promoted, got %+v (%v)", postLessons, err)
	}
	liveLib := library.New(libRoot, "cine-tools", tree.AgySurface())
	entries, err := liveLib.Entries()
	if err != nil || !reflect.DeepEqual(entries, []string{"ct-1"}) {
		t.Fatalf("library promotion mismatch: entries=%v err=%v", entries, err)
	}
	if tr, src, lErr := liveLib.LatestHarness(ctx); lErr != nil || src != "ct-1" || len(tr) == 0 {
		t.Fatalf("LatestHarness mismatch: src=%q tr=%v err=%v", src, tr, lErr)
	}
	reg, _ := ledgerdoc.NewRegistry(reposRoot, nil)
	bl, err := reg.ReadBacklog("cine-tools")
	if err != nil {
		t.Fatal(err)
	}
	def := bl.Items(ledgerdoc.SectionDeferred)
	res := bl.Items(ledgerdoc.SectionResolved)
	if len(def) != 1 || def[0].ID != "CT-2" || len(res) != 1 || res[0].ID != "CT-1" {
		t.Fatalf("backlog resolution mismatch: deferred=%+v resolved=%+v", def, res)
	}

	// Re-running Reconcile is idempotent.
	rec2, err := Reconcile(ctx, ReconcileOptions{
		RunDir:      runDir,
		ReposRoot:   reposRoot,
		LibraryRoot: libRoot,
		Store:       st,
		Now:         fixedNow,
	})
	if err != nil || rec2.Promoted != 1 || rec2.Rejected != 1 {
		t.Fatalf("idempotent reconcile failed: %+v %v", rec2, err)
	}
}

func TestMainlineBlocksCrossRepoAndTaintedLessonsAndSupportsMailbox(t *testing.T) {
	ctx := context.Background()
	reposRoot, repoDir, baseSHA := setupCineToolsRepo(t)

	// 1. Cross-repo blast radius blocked fail-closed in single-repo pilot.
	crossGraph := stubGraph{bySymbol: map[string][]string{
		"Alpha": {"cine-tools/a.go", "cine-harness2go/cmd/main.go"},
	}}
	_, err := Run(ctx, Options{
		Repo:       "cine-tools",
		ReposRoot:  reposRoot,
		TaskFilter: "CT-1",
		RunDir:     t.TempDir(),
		OutDir:     t.TempDir(),
		Graph:      crossGraph,
	})
	if !errors.Is(err, ErrCrossRepo) {
		t.Fatalf("expected ErrCrossRepo, got %v", err)
	}

	// 2. Mailbox posting mode posts pre-flighted tasks for remote GemVM nodes.
	mbDir := filepath.Join(t.TempDir(), "mb")
	sum, err := Run(ctx, Options{
		Repo:       "cine-tools",
		ReposRoot:  reposRoot,
		MaxTasks:   2,
		MailboxDir: mbDir,
		Graph: stubGraph{bySymbol: map[string][]string{
			"Alpha":        {"cine-tools/a.go"},
			"Applier.Beta": {"cine-tools/b.go"},
		}},
	})
	if err != nil || sum.Posted != 2 || sum.Failed != 0 {
		t.Fatalf("mailbox post mode failed: %+v %v", sum, err)
	}
	mb, err := mailbox.Open(mbDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	tk, err := mb.Task("ct-1")
	if err != nil || tk.Preflight == nil || tk.Preflight.Size != "S" {
		t.Fatalf("posted mailbox task missing preflight: %+v %v", tk, err)
	}

	// 3. Tainted candidate lesson (containing grader verdict marker) is rejected fail-closed.
	patchA := makeFormatPatch(t, repoDir, "fix/ct-1", "a.go", "package tools\n\nfunc Alpha() int { return 99 }\n", "fix")
	taintedSum, err := Run(ctx, Options{
		Repo:       "cine-tools",
		ReposRoot:  reposRoot,
		TaskFilter: "CT-1",
		RunDir:     t.TempDir(),
		OutDir:     t.TempDir(),
		Worker: func(_ context.Context, _ TaskSpec, _ string) (WorkerOutput, error) {
			return WorkerOutput{
				BaseSHA:         baseSHA,
				PatchPath:       patchA,
				FormatPatchPath: patchA,
				HasChanges:      true,
				Experience: &library.Experience{
					Cue:    "c",
					Lesson: `leaked "test_pass_rate": 1.0 marker`,
				},
			}, nil
		},
		Gate: func(_ context.Context, _ TaskSpec, _ WorkerOutput) (GateResult, error) {
			return GateResult{Passed: true}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if taintedSum.Failed != 1 || !strings.Contains(taintedSum.Outcomes[0].Error, "tainted") {
		t.Fatalf("tainted lesson must fail staging: %+v", taintedSum)
	}
}

type fakeJudgeChan struct {
	sawImpact bool
}

func (f *fakeJudgeChan) Call(_ context.Context, req proposer.CallRequest) (proposer.Reply, error) {
	if _, err := os.Stat(filepath.Join(req.ContextDir, "impact.md")); err == nil {
		f.sawImpact = true
	}
	const okJSON = `{"verdict":"pass","axes":{"spec_completeness":{"status":"pass","summary":"ok"},"concurrency_shutdown":{"status":"pass","summary":"ok"},"security_input_bounds":{"status":"pass","summary":"ok"},"test_edge_coverage":{"status":"pass","summary":"ok"}},"findings":[]}`
	return proposer.Reply{Label: req.Label, Text: okJSON, OK: true}, nil
}

func (f *fakeJudgeChan) Calls() []proposer.Reply { return nil }

func TestDefaultGateVerifiesBundleCIScriptAndJudgeImpact(t *testing.T) {
	ctx := context.Background()
	_, repoDir, _ := setupCineToolsRepo(t)
	if err := os.MkdirAll(filepath.Join(repoDir, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "scripts", "ci.sh"), []byte("#!/bin/sh\nset -e\ngo test ./...\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "a_test.go"), []byte("package tools\nimport \"testing\"\nfunc TestAlpha(t *testing.T) { if Alpha() == 0 { t.Fatal(\"zero\") } }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repoDir, "add", ".")
	gitRun(t, repoDir, "commit", "-m", "add ci and test")

	bundlePath := filepath.Join(t.TempDir(), "base.bundle")
	if _, err := agy.PackBundle(ctx, agy.PackBundleOptions{RepoDir: repoDir, BaseRef: "HEAD"}, bundlePath); err != nil {
		t.Fatal(err)
	}
	fp := makeFormatPatch(t, repoDir, "fix/alpha", "a.go", "package tools\n\nfunc Alpha() int { return 42 }\n", "fix alpha")

	jch := &fakeJudgeChan{}
	gate := defaultGate(Options{
		GoProxyOff: true,
		Graph: stubGraph{bySymbol: map[string][]string{
			"Alpha": {"cine-tools/a.go", "cine-tools/caller.go"},
		}},
		LLMJudge: &godev.LLMJudgeOptions{
			Channel: jch,
			Gate:    godev.LLMJudgeGateFailFirstBlocking,
		},
	})
	res, err := gate(ctx, TaskSpec{ID: "ct-1", Domain: "cine-tools", Prompt: "fix Alpha"}, WorkerOutput{
		BundlePath:      bundlePath,
		PatchPath:       fp,
		FormatPatchPath: fp,
		HasChanges:      true,
	})
	if err != nil || !res.Passed || !jch.sawImpact {
		t.Fatalf("defaultGate failed: res=%+v sawImpact=%v err=%v", res, jch.sawImpact, err)
	}
}

func TestPass2HardeningGuards(t *testing.T) {
	ctx := context.Background()
	reposRoot, repoDir, baseSHA := setupCineToolsRepo(t)

	// 1. DetectMergedCommit must NEVER match pre-BaseSHA commits or non-ancestor/empty BaseSHAs (B1).
	gitRun(t, repoDir, "commit", "--allow-empty", "-m", "fix(cine-tools): recurring title")
	afterRecurringSHA := gitRun(t, repoDir, "rev-parse", "HEAD")

	// Pre-BaseSHA commit has the exact PRTitle, but zero commits exist in afterRecurringSHA..main!
	if sha, err := DetectMergedCommit(ctx, repoDir, "main", PendingPromotion{
		BaseSHA: afterRecurringSHA,
		PRTitle: "fix(cine-tools): recurring title",
	}); err != nil || sha != "" {
		t.Fatalf("pre-BaseSHA commit falsely matched: sha=%q err=%v", sha, err)
	}
	// Non-ancestor BaseSHA and empty BaseSHA must fail closed ("").
	for _, badSHA := range []string{"", "not-hex", "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"} {
		if sha, err := DetectMergedCommit(ctx, repoDir, "main", PendingPromotion{
			BaseSHA: badSHA,
			PRTitle: "initial",
		}); err != nil || sha != "" {
			t.Fatalf("bad BaseSHA %q falsely matched: sha=%q err=%v", badSHA, sha, err)
		}
	}
	_ = baseSHA

	// 2. Staged library layout parity (B2) & full EXPERIENCE.md harvesting + Why/Edits taint check (M3, M-P3-1).
	stagedLib := t.TempDir()
	snapLib := t.TempDir()
	sharedStyleLib := library.New(stagedLib, "cine-tools", tree.AgySurface())
	if _, err := sharedStyleLib.AddCtx(ctx, "ct-refine", tree.Tree{"memory.md": "# Refined\n"}, library.AddOptions{
		Label: "agg1",
		Why:   "tightened error sentinels",
		Experience: &library.Experience{
			Cue:        "wrapping git errors",
			Lesson:     "Use %w so callers can errors.Is.",
			Evidence:   "TestGitWrap passed",
			Confidence: "high",
		},
	}); err != nil {
		t.Fatalf("AddCtx: %v", err)
	}
	if _, err := library.New(snapLib, "cine-tools", tree.AgySurface()).AddCtx(ctx, "ct-refine", tree.Tree{"memory.md": "# Refined\n"}, library.AddOptions{
		Label: "agg1",
		Why:   "tightened error sentinels",
		Experience: &library.Experience{
			Cue:        "wrapping git errors",
			Lesson:     "Use %w so callers can errors.Is.",
			Evidence:   "TestGitWrap passed",
			Confidence: "high",
			Edits:      "- `memory.md`: added %w guidance",
		},
	}); err != nil {
		t.Fatalf("AddCtx snapLib: %v", err)
	}
	var wOut WorkerOutput
	harvestStagedLibraryEntry(stagedLib, snapLib, "cine-tools", "ct-refine", &wOut)
	if wOut.HarnessTree["memory.md"] == "" || wOut.AdoptedLabel != "agg1" || wOut.AdoptedWhy != "tightened error sentinels" ||
		wOut.Experience == nil || !strings.Contains(wOut.Experience.Edits, "memory.md") {
		t.Fatalf("harvestStagedLibraryEntry lost fields: %+v exp=%+v", wOut, wOut.Experience)
	}
	if err := assertPromotionUntainted(ctx, wOut.Experience, wOut.HarnessTree, wOut.AdoptedLabel, `leaked "pass_rate": 1.0`); err == nil {
		t.Fatal("expected verdict marker in AdoptedWhy to be rejected")
	}
	if err := assertPromotionUntainted(ctx, &library.Experience{
		Cue: "c", Lesson: "l", Evidence: "e", Edits: `leaked "passed_count": 4`,
	}, nil, "", ""); err == nil {
		t.Fatal("expected verdict marker in Experience.Edits to be rejected")
	}

	// 3. Direct Options.Tasks validation (M1): duplicate IDs, flag-like branch, invalid seed.
	for i, badTasks := range [][]TaskSpec{
		{{ID: "dup", Title: "t1", Prompt: "p1"}, {ID: "DUP", Title: "t2", Prompt: "p2"}},
		{{ID: "t1", Title: "t1", Prompt: "p1", Branch: "-flag"}},
		{{ID: "t1", Title: "t1", Prompt: "p1", Seeds: []string{"bad..seed"}}},
	} {
		if _, err := Run(ctx, Options{
			Repo:      "cine-tools",
			ReposRoot: reposRoot,
			Tasks:     badTasks,
			RunDir:    t.TempDir(),
			OutDir:    t.TempDir(),
		}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("case %d: expected ErrInvalid, got %v", i, err)
		}
	}

	// 4. Symlinked --issues file rejected (M4).
	realIssues := filepath.Join(t.TempDir(), "real.json")
	if err := os.WriteFile(realIssues, []byte(`[]`), 0o600); err != nil {
		t.Fatal(err)
	}
	symIssues := filepath.Join(t.TempDir(), "sym.json")
	if err := os.Symlink(realIssues, symIssues); err == nil {
		reg, _ := ledgerdoc.NewRegistry(reposRoot, nil)
		if _, err := DiscoverTasks(reg, DiscoverOptions{Repo: "cine-tools", IssuesFile: symIssues}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("symlinked issues file must fail with ErrInvalid, got %v", err)
		}
	}

	// 5. Multi-commit `[PATCH 2/2]` and CRLF Subject normalization (M5).
	rawMulti := "From 111\r\nSubject: [PATCH 1/2] worker helper\r\n\r\n---\r\nFrom 222\r\nSubject: [PATCH 2/2] harness2: rollout changes\r\n\r\n---\r\n"
	norm, changed := normalizeFormatPatchSubject([]byte(rawMulti), "feat(cine-tools): clean subject")
	if !changed || strings.Contains(string(norm), "harness2: rollout changes") || !strings.Contains(string(norm), "Subject: [PATCH] feat(cine-tools): clean subject") {
		t.Fatalf("multi-commit CRLF subject normalization failed: changed=%v norm=%q", changed, string(norm))
	}
}
