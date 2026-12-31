package vmworker_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/bench/godev"
	"github.com/bdkaizer/cine-harness2go/internal/mcpcine"
	"github.com/bdkaizer/cine-harness2go/internal/procx"
	"github.com/bdkaizer/cine-harness2go/internal/v3drive"
	"github.com/bdkaizer/cine-harness2go/internal/vmworker"
)

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	res, err := procx.Run(context.Background(), procx.Spec{
		Bin:     "git",
		Args:    args,
		Dir:     dir,
		Timeout: 15 * time.Second,
	})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("git %v in %s failed: exit=%d err=%v stderr=%q", args, dir, res.ExitCode, err, res.Stderr)
	}
	return strings.TrimSpace(res.Stdout)
}

type fixtureRepo struct {
	repoName   string
	srcDir     string
	bundlesDir string
	reposRoot  string
	headSHA    string
	prevSHA    string
}

func setupFixtureBundle(t *testing.T, repoName string) fixtureRepo {
	t.Helper()
	tmp := t.TempDir()
	reposRoot := filepath.Join(tmp, "repos")
	srcDir := filepath.Join(reposRoot, repoName)
	bundlesDir := filepath.Join(tmp, "bundles")
	if err := os.MkdirAll(filepath.Join(srcDir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(srcDir, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(srcDir, ".agents", "rules"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(srcDir, "internal", "oracle"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bundlesDir, 0o755); err != nil {
		t.Fatal(err)
	}

	runGit(t, srcDir, "init", "-q", "-b", "main")
	runGit(t, srcDir, "config", "user.name", "Test")
	runGit(t, srcDir, "config", "user.email", "test@example.com")

	write := func(rel, content string, mode os.FileMode) {
		p := filepath.Join(srcDir, filepath.FromSlash(rel))
		if err := os.WriteFile(p, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}

	write("go.mod", "module github.com/bdkaizer/"+repoName+"\n\ngo 1.24\n", 0o644)
	write("AGENTS.md", "# AGENTS\n", 0o644)
	write(".agents/rules/workflow-v3.md", "# Workflow v3\n", 0o644)
	write("PLAN.md", "# Plan\n\n## Milestone 1: Active Goal\n", 0o644)
	write("docs/REVIEW_BACKLOG.md", "# Backlog\n\n## Deferred\n\n### `ITEM-1` · Minor · First deferred item\n\nBody.\n\n### `ITEM-2` · Minor · Second deferred item\n\nBody.\n\n## Resolved\n\n_None._\n", 0o644)
	write("math.go", "package demo\n\nfunc Add(a, b int) int { return a + b }\n", 0o644)
	write("math_test.go", "package demo\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) { if Add(1, 2) != 3 { t.Fatal(\"bad\") } }\n", 0o644)
	// Deliberately unformatted generated oracle file that must never be touched by gofmt.
	write("internal/oracle/gen.go", "package oracle\nfunc   Gen( )int{return 1}\n", 0o644)
	write("scripts/ci.sh", "#!/usr/bin/env bash\nset -euo pipefail\necho '--- PASS: TestAdd (0.00s)'\necho '--- PASS: TestSub (0.00s)'\necho 'total:\t(statements)\t87.5%'\n", 0o755)

	runGit(t, srcDir, "add", "-A")
	runGit(t, srcDir, "commit", "-q", "-m", "initial commit")
	prevSHA := runGit(t, srcDir, "rev-parse", "HEAD")

	// Second commit so we can test exact base_sha checkout vs main.
	write("README.md", "# "+repoName+"\n", 0o644)
	runGit(t, srcDir, "add", "README.md")
	runGit(t, srcDir, "commit", "-q", "-m", "docs: add README")
	runGit(t, srcDir, "tag", "v0.1.0")
	headSHA := runGit(t, srcDir, "rev-parse", "HEAD")

	bundlePath := filepath.Join(bundlesDir, repoName+".bundle")
	runGit(t, srcDir, "bundle", "create", bundlePath, "--all")

	manifest := godev.WorkspaceManifest{
		Version:      1,
		GeneratedUTC: "2026-12-31T08:00:00Z",
		Repos: []godev.WorkspaceManifestRepo{
			{
				Name:          repoName,
				BundleFile:    repoName + ".bundle",
				HeadSHA:       headSHA,
				DefaultBranch: "main",
				Tags:          []string{"v0.1.0"},
			},
		},
	}
	mRaw, _ := json.MarshalIndent(manifest, "", "  ")
	if err := os.WriteFile(filepath.Join(bundlesDir, "manifest.json"), mRaw, 0o644); err != nil {
		t.Fatal(err)
	}

	return fixtureRepo{
		repoName:   repoName,
		srcDir:     srcDir,
		bundlesDir: bundlesDir,
		reposRoot:  reposRoot,
		headSHA:    headSHA,
		prevSHA:    prevSHA,
	}
}

func TestParseBriefMarkdownUnquotesPRTitle(t *testing.T) {
	t.Parallel()
	md := "---\ndispatch_id: vm-20261231-001\nrepo: cine-fx\nbranch: feat/quoted-title\nbase_sha: ABCDEF1\npr_title: \"feat: handle \\\"quoted\\\" titles\"\nspannercg: true\n---\n\n# Body\n"
	fm, err := vmworker.ParseBriefMarkdown(md)
	if err != nil {
		t.Fatalf("ParseBriefMarkdown: %v", err)
	}
	if fm.DispatchID != "vm-20261231-001" || fm.Repo != "cine-fx" || fm.Branch != "feat/quoted-title" {
		t.Fatalf("unexpected frontmatter: %+v", fm)
	}
	if fm.BaseSHA != "abcdef1" {
		t.Fatalf("BaseSHA = %q, want lowercase abcdef1", fm.BaseSHA)
	}
	if fm.PRTitle != `feat: handle "quoted" titles` {
		t.Fatalf("PRTitle = %q, want unquoted", fm.PRTitle)
	}
}

func TestStatusManifestBacklogPendingBriefsAndStages(t *testing.T) {
	t.Parallel()
	fx := setupFixtureBundle(t, "demo-repo")
	tmp := t.TempDir()
	inDir := filepath.Join(tmp, "in")
	stateDir := filepath.Join(tmp, "state")
	if err := os.MkdirAll(inDir, 0o755); err != nil {
		t.Fatal(err)
	}
	brief1 := "---\ndispatch_id: vm-20261231-001\nrepo: demo-repo\nbranch: feat/one\nbase_sha: " + fx.headSHA[:7] + "\npr_title: \"feat: one\"\n---\n"
	brief2 := "---\ndispatch_id: vm-20261231-002\nrepo: demo-repo\nbranch: feat/two\nbase_sha: " + fx.headSHA[:7] + "\npr_title: \"feat: two\"\n---\n"
	_ = os.WriteFile(filepath.Join(inDir, "vm-20261231-001.md"), []byte(brief1), 0o644)
	_ = os.WriteFile(filepath.Join(inDir, "vm-20261231-002.md"), []byte(brief2), 0o644)

	if err := vmworker.SaveStageState(stateDir, vmworker.StageState{
		StageID:      "demo-repo-20261231-080000Z-abcd",
		StageDir:     "/tmp/work/demo-repo-20261231-080000Z-abcd",
		Repo:         "demo-repo",
		Branch:       "fix/live",
		BaseSHA:      fx.headSHA,
		Status:       vmworker.StageStatusActive,
		StartedAtUTC: "2026-12-31T08:00:00Z",
		UpdatedAtUTC: "2026-12-31T08:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	// Exported stage state for vm-20261231-001 should filter it out of pending briefs.
	if err := vmworker.SaveStageState(stateDir, vmworker.StageState{
		StageID:       "vm-20261231-001",
		StageDir:      "/tmp/work/vm-20261231-001",
		Repo:          "demo-repo",
		Branch:        "feat/one",
		BaseSHA:       fx.headSHA,
		DispatchID:    "vm-20261231-001",
		Status:        vmworker.StageStatusExported,
		StartedAtUTC:  "2026-12-31T08:01:00Z",
		UpdatedAtUTC:  "2026-12-31T08:05:00Z",
		ExportedFiles: []string{"/tmp/gem-out/vm-20261231-001/demo-repo__20261231-080500Z__abcdef1__feat-one.patch"},
	}); err != nil {
		t.Fatal(err)
	}
	// 1-level stage subdirectory in OutDir with realistic 4-part .meta.json should filter vm-20261231-002.
	outRoot := filepath.Join(tmp, "out")
	stageOut := filepath.Join(outRoot, "vm-20261231-002")
	if err := os.MkdirAll(stageOut, 0o755); err != nil {
		t.Fatal(err)
	}
	metaJSON := `{"version":1,"repo":"demo-repo","branch":"feat/two","base_sha":"` + fx.headSHA[:7] + `","dispatch_id":"vm-20261231-002","origin":"gemvm"}`
	if err := os.WriteFile(filepath.Join(stageOut, "demo-repo__20261231-080600Z__"+fx.headSHA[:7]+"__feat-two.meta.json"), []byte(metaJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := vmworker.Status(context.Background(), vmworker.StatusOptions{
		BundlesDir: fx.bundlesDir,
		ReposRoot:  fx.reposRoot,
		StateDir:   stateDir,
		InDir:      inDir,
		InNames:    []string{"vm-20261231-001.md", "vm-20261231-002.md", "vm-20261231-003.md"},
		OutDir:     outRoot,
	})
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if len(res.Repos) != 1 || res.Repos[0].OpenDeferred != 2 || res.Repos[0].LatestTag != "v0.1.0" || !res.Repos[0].BundlePresent {
		t.Fatalf("unexpected repo status: %+v", res.Repos)
	}
	if len(res.PendingBriefs) != 1 || res.PendingBriefs[0].DispatchID != "vm-20261231-003" {
		t.Fatalf("expected vm-001 and vm-002 filtered out, got pending: %+v", res.PendingBriefs)
	}
	if len(res.ActiveStages) != 1 || len(res.ExportedStages) != 1 {
		t.Fatalf("expected 1 active + 1 exported stage, got active=%+v exported=%+v", res.ActiveStages, res.ExportedStages)
	}
	formatted := vmworker.FormatStatus(res)
	if !strings.Contains(formatted, "deferred=2") || !strings.Contains(formatted, "vm-20261231-003") || !strings.Contains(formatted, "Local VM Stages") {
		t.Fatalf("unexpected formatted status:\n%s", formatted)
	}
}

func TestCase1StartBriefAndSingleCommandExport(t *testing.T) {
	t.Parallel()
	fx := setupFixtureBundle(t, "demo-repo")
	tmp := t.TempDir()
	workRoot := filepath.Join(tmp, "work")
	stateDir := filepath.Join(tmp, "state")
	outDir := filepath.Join(tmp, "out", "vm-20261231-001")
	briefPath := filepath.Join(tmp, "vm-20261231-001.md")

	// Pin base_sha to prevSHA (1 commit behind main) to verify exact base_sha checkout + warning.
	briefContent := "---\ndispatch_id: vm-20261231-001\nrepo: demo-repo\nbranch: feat/sub\nbase_sha: " + fx.prevSHA[:7] + "\npr_title: \"feat: add Sub helper\"\n---\n\n# Task\nAdd Sub.\n"
	if err := os.WriteFile(briefPath, []byte(briefContent), 0o644); err != nil {
		t.Fatal(err)
	}

	t0 := time.Date(2026, 12, 31, 8, 10, 0, 0, time.UTC)
	started, err := vmworker.Start(context.Background(), vmworker.StartOptions{
		BriefPath:  briefPath,
		BundlesDir: fx.bundlesDir,
		WorkRoot:   workRoot,
		StateDir:   stateDir,
		Now:        t0,
	})
	if err != nil {
		t.Fatalf("Start Case 1: %v", err)
	}
	if started.BaseSHA != fx.prevSHA {
		t.Fatalf("expected exact base_sha %s, got %s", fx.prevSHA, started.BaseSHA)
	}
	if len(started.Warnings) == 0 || !strings.Contains(started.Warnings[0], "differs from bundle main") {
		t.Fatalf("expected base_sha mismatch warning, got %v", started.Warnings)
	}
	if started.OpenDeferredCount != 2 {
		t.Fatalf("OpenDeferredCount = %d, want 2", started.OpenDeferredCount)
	}

	// Refuse overwriting existing stage dir.
	if _, err := vmworker.Start(context.Background(), vmworker.StartOptions{
		BriefPath:  briefPath,
		BundlesDir: fx.bundlesDir,
		WorkRoot:   workRoot,
		StateDir:   stateDir,
		Now:        t0,
	}); err == nil {
		t.Fatalf("expected second Start on existing stage dir to fail")
	}

	// Create unformatted Go file + stray .convergence-queue.json checkpoint.
	if err := os.WriteFile(filepath.Join(started.StageDir, "sub.go"), []byte("package demo\nfunc   Sub(a,b int)int{return a-b}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(started.StageDir, ".convergence-queue.json"), []byte(`{"state":"tmp"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(started.StageDir, ".convergence-queue.json.bak"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Export with ZERO repeated branch/title/dispatch-id flags!
	t1 := t0.Add(95 * time.Second)
	exp, err := vmworker.Export(context.Background(), vmworker.ExportOptions{
		StageDir: started.StageDir,
		OutDir:   outDir,
		StateDir: stateDir,
		Notes:    "added Sub helper",
		Lessons:  []string{"when exporting|use h2go-vm export|verified in test"},
		Now:      t1,
	})
	if err != nil {
		t.Fatalf("Export Case 1: %v", err)
	}
	if exp.Repo != "demo-repo" || exp.Branch != "feat/sub" || exp.DispatchID != "vm-20261231-001" {
		t.Fatalf("unexpected inherited metadata: %+v", exp)
	}
	if !exp.CIPassed || exp.CIReceipt == "" {
		t.Fatalf("expected CIPassed + CIReceipt, got %+v", exp)
	}
	if exp.CoveragePct != 87.5 || exp.TestPassed != 2 || exp.TestTotal != 2 {
		t.Fatalf("unexpected parsed CI metrics: cov=%.1f passed=%d total=%d", exp.CoveragePct, exp.TestPassed, exp.TestTotal)
	}
	if exp.DurationSec != 95.0 {
		t.Fatalf("DurationSec = %.1f, want 95.0", exp.DurationSec)
	}
	if len(exp.CleanedFiles) != 2 {
		t.Fatalf("expected 2 cleaned convergence-queue files, got %v", exp.CleanedFiles)
	}
	// Verify internal/oracle/gen.go was NOT reformatted.
	oracleRaw, _ := os.ReadFile(filepath.Join(started.StageDir, "internal", "oracle", "gen.go"))
	if !strings.Contains(string(oracleRaw), "func   Gen( )int") {
		t.Fatalf("internal/oracle/gen.go was unexpectedly modified: %q", string(oracleRaw))
	}
	// Verify sub.go WAS formatted.
	subRaw, _ := os.ReadFile(filepath.Join(started.StageDir, "sub.go"))
	if !strings.Contains(string(subRaw), "func Sub(a, b int) int") {
		t.Fatalf("expected sub.go to be gofmt'd, got %q", string(subRaw))
	}

	// Verify .patch, .meta.json, and .result.json all exist with matching stems and valid schemas.
	if len(exp.OutputFiles) != 3 {
		t.Fatalf("expected 3 output files, got %v", exp.OutputFiles)
	}
	pkg, err := v3drive.ParseFilename(exp.PatchPath)
	if err != nil {
		t.Fatalf("ParseFilename(%s): %v", exp.PatchPath, err)
	}
	if pkg.Repo != "demo-repo" || pkg.BaseSHA != fx.prevSHA[:7] {
		t.Fatalf("unexpected parsed patch package: %+v", pkg)
	}
	meta, err := v3drive.LoadMetadata(exp.MetaPath)
	if err != nil || meta == nil {
		t.Fatalf("LoadMetadata: %v", err)
	}
	if !meta.CIPassed || meta.Origin != "gemvm" || meta.DispatchID != "vm-20261231-001" || meta.PRTitle != "feat: add Sub helper" {
		t.Fatalf("unexpected meta: %+v", meta)
	}
	resRaw, err := os.ReadFile(exp.ResultPath)
	if err != nil {
		t.Fatal(err)
	}
	var vmRep godev.VMResultReport
	if err := json.Unmarshal(resRaw, &vmRep); err != nil {
		t.Fatal(err)
	}
	if !vmRep.CIPassed || vmRep.CoveragePct != 87.5 || len(vmRep.Lessons) != 1 || vmRep.Lessons[0].Cue != "when exporting" {
		t.Fatalf("unexpected result.json: %+v", vmRep)
	}

	// Verify ci_receipt validates against vault and stage state transitioned to exported.
	vault, err := mcpcine.OpenApprovalVault(stateDir, func() time.Time { return t1 })
	if err != nil {
		t.Fatal(err)
	}
	headSHA, treeHash := mcpcine.GitTreeFingerprint(context.Background(), started.StageDir)
	if _, ok := vault.VerifyCIReceipt(exp.CIReceipt, "demo-repo", headSHA, treeHash); !ok {
		t.Fatalf("ci_receipt did not verify against vault")
	}
	st, ok, err := vmworker.LoadStageState(stateDir, started.StageID)
	if err != nil || !ok || st.Status != vmworker.StageStatusExported || len(st.ExportedFiles) != 3 {
		t.Fatalf("unexpected final stage state: ok=%v err=%v st=%+v", ok, err, st)
	}
}

func TestCase2InteractiveAutoBranchAndGuards(t *testing.T) {
	t.Parallel()
	fx := setupFixtureBundle(t, "demo-repo")
	tmp := t.TempDir()
	workRoot := filepath.Join(tmp, "work")
	stateDir := filepath.Join(tmp, "state")

	// Start Case 2 without --branch (lands cleanly on main with unique generated stage ID).
	started, err := vmworker.Start(context.Background(), vmworker.StartOptions{
		Repo:       "demo-repo",
		BundlesDir: fx.bundlesDir,
		WorkRoot:   workRoot,
		StateDir:   stateDir,
		Now:        time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("Start Case 2: %v", err)
	}
	if !strings.HasPrefix(started.StageID, "demo-repo-20261231-090000Z-") {
		t.Fatalf("expected YYYYMMDD-HHMMSSZ stage ID, got %q", started.StageID)
	}

	// 1. Untracked binary file must be rejected before committing.
	binPath := filepath.Join(started.StageDir, "stray-bin")
	if err := os.WriteFile(binPath, []byte{0x7f, 'E', 'L', 'F', 0x00, 0x01}, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := vmworker.Export(context.Background(), vmworker.ExportOptions{
		StageDir: started.StageDir,
		Branch:   "fix/interactive",
		Title:    "fix: interactive edit",
		OutDir:   filepath.Join(tmp, "out1"),
		StateDir: stateDir,
	}); err == nil || !strings.Contains(err.Error(), "binary file") {
		t.Fatalf("expected untracked binary rejection, got %v", err)
	}
	_ = os.Remove(binPath)

	// 2. AST AP-01 anti-pattern (select/default/close) must be blocked BEFORE CI runs.
	ciCalled := false
	badGo := "package demo\n\nfunc CloseBad(ch chan struct{}) {\n\tselect {\n\tcase <-ch:\n\tdefault:\n\t\tclose(ch)\n\t}\n}\n"
	if err := os.WriteFile(filepath.Join(started.StageDir, "bad.go"), []byte(badGo), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := vmworker.Export(context.Background(), vmworker.ExportOptions{
		StageDir: started.StageDir,
		Branch:   "fix/interactive",
		Title:    "fix: interactive edit",
		OutDir:   filepath.Join(tmp, "out2"),
		StateDir: stateDir,
		CIRunner: func(_ context.Context, _ string, _ []string, _ time.Duration) (int, string, error) {
			ciCalled = true
			return 0, "", nil
		},
	}); err == nil || !strings.Contains(err.Error(), "AST static anti-pattern") {
		t.Fatalf("expected AST anti-pattern block, got %v", err)
	}
	if ciCalled {
		t.Fatalf("CI should not run when AST diff audit blocks")
	}

	// 3. Replace with clean Go file and export — auto-branches from main onto fix/interactive!
	_ = os.Remove(filepath.Join(started.StageDir, "bad.go"))
	if err := os.WriteFile(filepath.Join(started.StageDir, "mul.go"), []byte("package demo\n\nfunc Mul(a, b int) int { return a * b }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outDir := filepath.Join(tmp, "out3")
	exp, err := vmworker.Export(context.Background(), vmworker.ExportOptions{
		StageDir: started.StageDir,
		Branch:   "fix/interactive",
		Title:    "fix: interactive edit",
		OutDir:   outDir,
		StateDir: stateDir,
		NoResult: true,
	})
	if err != nil {
		t.Fatalf("Export Case 2: %v", err)
	}
	if exp.Branch != "fix/interactive" || exp.ResultPath != "" || len(exp.OutputFiles) != 2 {
		t.Fatalf("unexpected Case 2 export result: %+v", exp)
	}
	curBranch := runGit(t, started.StageDir, "rev-parse", "--abbrev-ref", "HEAD")
	if curBranch != "fix/interactive" {
		t.Fatalf("expected stage checked out on fix/interactive, got %q", curBranch)
	}
}

func TestSecurityValidationSymlinkGofmtAndBasenameAudit(t *testing.T) {
	t.Parallel()
	fx := setupFixtureBundle(t, "demo-repo")
	tmp := t.TempDir()
	workRoot := filepath.Join(tmp, "work")
	stateDir := filepath.Join(tmp, "state")

	// 1. Reject invalid base_sha (flag injection) and invalid dispatch_id in Start.
	badBrief := filepath.Join(tmp, "bad-sha.md")
	_ = os.WriteFile(badBrief, []byte("---\ndispatch_id: vm-20261231-999\nrepo: demo-repo\nbranch: feat/x\nbase_sha: --all\npr_title: \"x\"\n---\n"), 0o644)
	if _, err := vmworker.Start(context.Background(), vmworker.StartOptions{
		BriefPath: badBrief, BundlesDir: fx.bundlesDir, WorkRoot: workRoot, StateDir: stateDir,
	}); err == nil || !strings.Contains(err.Error(), "invalid brief base_sha") {
		t.Fatalf("expected base_sha validation error, got %v", err)
	}

	badDispatch := filepath.Join(tmp, "bad-dispatch.md")
	_ = os.WriteFile(badDispatch, []byte("---\ndispatch_id: ../escape\nrepo: demo-repo\nbranch: feat/x\nbase_sha: "+fx.headSHA[:7]+"\npr_title: \"x\"\n---\n"), 0o644)
	if _, err := vmworker.Start(context.Background(), vmworker.StartOptions{
		BriefPath: badDispatch, BundlesDir: fx.bundlesDir, WorkRoot: workRoot, StateDir: stateDir,
	}); err == nil || !strings.Contains(err.Error(), "invalid dispatch_id") {
		t.Fatalf("expected dispatch_id validation error, got %v", err)
	}

	// 2. Reject --branch main in Start.
	if _, err := vmworker.Start(context.Background(), vmworker.StartOptions{
		Repo: "demo-repo", Branch: "main", BundlesDir: fx.bundlesDir, WorkRoot: workRoot, StateDir: stateDir,
	}); err == nil || !strings.Contains(err.Error(), "must not be \"main\"") {
		t.Fatalf("expected --branch main rejection, got %v", err)
	}

	// 3. Start valid stage, then verify:
	//    (a) Export rejects flag-like BaseRef and invalid DispatchID;
	//    (b) Symlinked .go file outside stageDir is NEVER overwritten by gofmt;
	//    (c) Untracked .go file sharing basename with a modified tracked file is still audited!
	started, err := vmworker.Start(context.Background(), vmworker.StartOptions{
		Repo: "demo-repo", StageID: "sec-stage", BundlesDir: fx.bundlesDir, WorkRoot: workRoot, StateDir: stateDir,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	if _, err := vmworker.Export(context.Background(), vmworker.ExportOptions{
		StageDir: started.StageDir, Branch: "fix/a", Title: "fix: a", BaseRef: "--verify", StateDir: stateDir,
	}); err == nil || !strings.Contains(err.Error(), "invalid base ref") {
		t.Fatalf("expected invalid base ref error, got %v", err)
	}
	if _, err := vmworker.Export(context.Background(), vmworker.ExportOptions{
		StageDir: started.StageDir, Branch: "fix/a", Title: "fix: a", DispatchID: "../bad", StateDir: stateDir,
	}); err == nil || !strings.Contains(err.Error(), "invalid dispatch_id") {
		t.Fatalf("expected invalid dispatch_id error, got %v", err)
	}

	// Outside unformatted Go file linked into stageDir must remain untouched by gofmt.
	outsideGo := filepath.Join(tmp, "outside.go")
	const rawOutside = "package ext\nfunc   Untouched( )int{return 7}\n"
	if err := os.WriteFile(outsideGo, []byte(rawOutside), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideGo, filepath.Join(started.StageDir, "link.go")); err != nil {
		t.Fatal(err)
	}
	// Modify tracked internal/oracle/gen.go AND add untracked top-level gen.go containing AP-01.
	// "gen.go" is a substring of "internal/oracle/gen.go", so exact line matching is required!
	if err := os.WriteFile(filepath.Join(started.StageDir, "internal", "oracle", "gen.go"), []byte("package oracle\nfunc   Gen( )int{return 2}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ap01 := "package demo\n\nfunc BadClose(ch chan struct{}) {\n\tselect {\n\tcase <-ch:\n\tdefault:\n\t\tclose(ch)\n\t}\n}\n"
	if err := os.WriteFile(filepath.Join(started.StageDir, "gen.go"), []byte(ap01), 0o644); err != nil {
		t.Fatal(err)
	}

	_, expErr := vmworker.Export(context.Background(), vmworker.ExportOptions{
		StageDir: started.StageDir, Branch: "fix/sec", Title: "fix: sec", OutDir: filepath.Join(tmp, "out"), StateDir: stateDir,
	})
	if expErr == nil || !strings.Contains(expErr.Error(), "AST static anti-pattern") {
		t.Fatalf("expected untracked top-level gen.go AP-01 to be caught even when internal/oracle/gen.go is modified, got %v", expErr)
	}
	gotOutside, _ := os.ReadFile(outsideGo)
	if string(gotOutside) != rawOutside {
		t.Fatalf("symlink target outside stageDir was modified by gofmt! got %q", string(gotOutside))
	}
}
