package vmworker_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/bench/godev"
	"github.com/bdkaizer/cine-harness2go/internal/mcpcine"
	"github.com/bdkaizer/cine-harness2go/internal/preflight"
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

	// Verify .patch, .meta.json, .result.json, and .audit.log all exist with matching stems and valid schemas.
	if len(exp.OutputFiles) != 4 || exp.AuditLogPath == "" {
		t.Fatalf("expected 4 output files (incl .audit.log), got %v", exp.OutputFiles)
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
	if err != nil || !ok || st.Status != vmworker.StageStatusExported || len(st.ExportedFiles) != 4 {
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
	if exp.Branch != "fix/interactive" || exp.ResultPath != "" || len(exp.OutputFiles) != 3 || exp.AuditLogPath == "" {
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

type fakePreflightGraph struct{}

func (fakePreflightGraph) Impact(_ context.Context, symbol string, _ int) (preflight.Impact, error) {
	return preflight.Impact{
		Symbol: symbol,
		Affected: []preflight.Node{
			{Name: symbol, FilePath: "cine-fx/pkg/spot/spot.go"},
			{Name: "Test" + symbol, FilePath: "cine-fx/pkg/spot/spot_test.go"},
		},
	}, nil
}

func TestAuditLogHeartbeatAndEscaping(t *testing.T) {
	line := vmworker.FormatAuditLine(vmworker.AuditEvent{
		Timestamp: time.Date(2026, 12, 31, 15, 0, 1, 0, time.UTC),
		Host:      "gemvm",
		Stage:     "vm-20261231-001",
		Repo:      "cine-fx",
		Branch:    "feat/test",
		Event:     "FAIL",
		Fields: []vmworker.AuditKV{
			{Key: "error", Value: "line one\nline two\twith=eq"},
		},
	})
	if strings.Contains(line, "\n") || strings.Contains(line, "\r") {
		t.Fatalf("audit line must be strictly single-line: %q", line)
	}
	for _, want := range []string{"2026-12-31T15:00:01Z", "host=gemvm", "stage=vm-20261231-001", "event=FAIL", `error="line one line two with=eq"`} {
		if !strings.Contains(line, want) {
			t.Fatalf("audit line missing %q: %s", want, line)
		}
	}

	var ticks atomic.Int32
	stop := vmworker.StartHeartbeat(context.Background(), 15*time.Millisecond, func(elapsedSec int) {
		if elapsedSec >= 1 {
			ticks.Add(1)
		}
	})
	time.Sleep(60 * time.Millisecond)
	stop()
	stop() // idempotent
	if ticks.Load() == 0 {
		t.Fatalf("expected at least 1 heartbeat tick")
	}
}

func TestPureGoIntelCommands(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	reposRoot := filepath.Join(tmp, "repos")

	// Seed cine-domain with GLOSSARY.md and a schema.
	domainDir := filepath.Join(reposRoot, "cine-domain")
	if err := os.MkdirAll(filepath.Join(domainDir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(domainDir, "schemas"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(domainDir, "docs", "GLOSSARY.md"), []byte("# Glossary\n\n## StageSpot\nCanonical 3D point in meters.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(domainDir, "schemas", "stage_spot.schema.json"), []byte(`{"title":"StageSpot"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	vocabOut, err := vmworker.Vocab(ctx, vmworker.VocabOptions{Term: "StageSpot", ReposRoot: reposRoot})
	if err != nil || !strings.Contains(vocabOut, "Canonical 3D point in meters") || !strings.Contains(vocabOut, "stage_spot.schema.json") {
		t.Fatalf("Vocab = (%q, %v)", vocabOut, err)
	}

	// Seed cine-fx with PLAN.md, docs/REVIEW_BACKLOG.md, and a git repo for Audit.
	fxDir := filepath.Join(reposRoot, "cine-fx")
	if err := os.MkdirAll(filepath.Join(fxDir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, fxDir, "init", "-q", "-b", "main")
	runGit(t, fxDir, "config", "user.name", "Test")
	runGit(t, fxDir, "config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(fxDir, "go.mod"), []byte("module github.com/bdkaizer/cine-fx\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fxDir, "PLAN.md"), []byte("# Plan\n\n## Milestone 1\nBuild StageSpot.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fxDir, "docs", "REVIEW_BACKLOG.md"), []byte("# Backlog\n\n## Deferred\n\n### FX-1 · P2 · Check bounds\nDetails.\n\n## Resolved\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fxDir, "spot.go"), []byte("package spot\n\nfunc Meters() int { return 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, fxDir, "add", "-A")
	runGit(t, fxDir, "commit", "-q", "-m", "init")
	if err := os.WriteFile(filepath.Join(fxDir, "spot.go"), []byte("package spot\n\nfunc Meters() int { return 2 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	planOut, err := vmworker.Plan(ctx, vmworker.PlanOptions{Target: fxDir, Section: "Milestone 1"})
	if err != nil || !strings.Contains(planOut, "Build StageSpot") {
		t.Fatalf("Plan = (%q, %v)", planOut, err)
	}
	backlogOut, err := vmworker.Backlog(ctx, vmworker.BacklogOptions{Target: fxDir, Status: "deferred", IncludeBodies: true})
	if err != nil || !strings.Contains(backlogOut, "FX-1") || !strings.Contains(backlogOut, "Details.") {
		t.Fatalf("Backlog = (%q, %v)", backlogOut, err)
	}
	impactOut, err := vmworker.Impact(ctx, vmworker.ImpactOptions{
		Target:  fxDir,
		Symbols: []string{"Meters"},
		Graph:   fakePreflightGraph{},
	})
	if err != nil || !strings.Contains(impactOut, "spot.go") || !strings.Contains(impactOut, "spot_test.go") {
		t.Fatalf("Impact = (%q, %v)", impactOut, err)
	}
	auditRes, auditOut, err := vmworker.Audit(ctx, vmworker.AuditOptions{Target: fxDir, BaseRef: "main"})
	if err != nil || auditRes.BlockingCount != 0 || !auditRes.VerdictClean || !strings.Contains(auditOut, "blocking=0") {
		t.Fatalf("Audit = (%+v, %q, %v)", auditRes, auditOut, err)
	}
}

func TestNextQueueDrainAndOnlyPinning(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	// Create a minimal cine-fx bundle.
	srcRepo := filepath.Join(tmp, "src-cine-fx")
	if err := os.MkdirAll(filepath.Join(srcRepo, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, srcRepo, "init", "-q", "-b", "main")
	runGit(t, srcRepo, "config", "user.name", "Test")
	runGit(t, srcRepo, "config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(srcRepo, "go.mod"), []byte("module github.com/bdkaizer/cine-fx\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcRepo, "spot.go"), []byte("package spot\n\nfunc Val() int { return 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, srcRepo, "add", "-A")
	runGit(t, srcRepo, "commit", "-q", "-m", "base")
	baseSHA := runGit(t, srcRepo, "rev-parse", "HEAD")

	bundlesDir := filepath.Join(tmp, "bundles")
	if err := os.MkdirAll(bundlesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, srcRepo, "bundle", "create", filepath.Join(bundlesDir, "cine-fx.bundle"), "--all")

	inDir := filepath.Join(tmp, "in")
	if err := os.MkdirAll(inDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeBrief := func(id, branch, title string) {
		body := "---\ndispatch_id: " + id + "\nrepo: cine-fx\nbranch: " + branch + "\nbase_sha: " + baseSHA + "\npr_title: " + title + "\n---\n\nDo " + id + ".\n"
		if err := os.WriteFile(filepath.Join(inDir, id+".md"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeBrief("vm-20261231-001", "feat/one", "feat: one")
	writeBrief("vm-20261231-002", "feat/two", "feat: two")

	workRoot := filepath.Join(tmp, "work")
	stateDir := filepath.Join(tmp, "state")
	outRoot := filepath.Join(tmp, "out")
	var events bytes.Buffer

	// 1. Multi-tab lane pinning (--only vm-20261231-002) selects ONLY brief 002.
	n1, err := vmworker.Next(ctx, vmworker.NextOptions{
		InDir:      inDir,
		Only:       []string{"vm-20261231-002"},
		BundlesDir: bundlesDir,
		WorkRoot:   workRoot,
		StateDir:   stateDir,
		Out:        &events,
	})
	if err != nil {
		t.Fatalf("Next(--only 002): %v", err)
	}
	if n1.Started == nil || n1.Started.DispatchID != "vm-20261231-002" || n1.QueueIndex != 1 || n1.QueueTotal != 1 {
		t.Fatalf("unexpected Next(--only 002): %+v", n1)
	}
	if !strings.Contains(n1.BriefBody, "Do vm-20261231-002.") {
		t.Fatalf("BriefBody missing content: %q", n1.BriefBody)
	}

	// Edit stage 002 and export with fast heartbeat hook -> emits .audit.log and enriched .result.json.
	if err := os.WriteFile(filepath.Join(n1.Started.StageDir, "spot.go"), []byte("package spot\n\nfunc Val() int { return 2 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	exp, err := vmworker.Export(ctx, vmworker.ExportOptions{
		StageDir:          n1.Started.StageDir,
		OutDir:            filepath.Join(outRoot, "vm-20261231-002"),
		StateDir:          stateDir,
		HeartbeatInterval: 20 * time.Millisecond,
		EventOut:          &events,
		CIRunner: func(_ context.Context, _ string, _ []string, _ time.Duration) (int, string, error) {
			time.Sleep(55 * time.Millisecond)
			return 0, "ok  example 0.1s coverage: 82.5% of statements\n", nil
		},
	})
	if err != nil {
		t.Fatalf("Export(002): %v", err)
	}
	if exp.AuditLogPath == "" {
		t.Fatalf("expected AuditLogPath to be populated")
	}
	auditRaw, err := os.ReadFile(exp.AuditLogPath)
	if err != nil {
		t.Fatalf("read audit log: %v", err)
	}
	for _, want := range []string{"event=START", "event=AUDIT", "event=HEARTBEAT", "event=CI", "event=EXPORT"} {
		if !strings.Contains(string(auditRaw), want) {
			t.Fatalf("audit log missing %q:\n%s", want, string(auditRaw))
		}
	}

	// 2. Calling Next(--only 002) again emits QUEUE_COMPLETE with combined OutputFiles.
	n2, err := vmworker.Next(ctx, vmworker.NextOptions{
		InDir:      inDir,
		Only:       []string{"vm-20261231-002"},
		BundlesDir: bundlesDir,
		WorkRoot:   workRoot,
		StateDir:   stateDir,
		Out:        &events,
	})
	if err != nil || !n2.QueueComplete || n2.CompletedCount != 1 || len(n2.OutputFiles) < 4 {
		t.Fatalf("Next(QUEUE_COMPLETE) = (%+v, %v)", n2, err)
	}
	if !strings.Contains(vmworker.FormatNext(n2), "ALL DONE — on Gram run h2go land") {
		t.Fatalf("FormatNext missing ALL DONE footer")
	}
}

func TestExportCheckAllInjectsPinnedZ3(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	// Create a fake cached pinned Z3 4.16.0 binary under GOSMT_Z3_DIR.
	z3Dir := filepath.Join(tmp, "z3-cache")
	z3Bin := filepath.Join(z3Dir, "z3-4.16.0-x64-glibc-2.39", "bin", "z3")
	if err := os.MkdirAll(filepath.Dir(z3Bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(z3Bin, []byte("#!/usr/bin/env bash\necho 'Z3 version 4.16.0'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOSMT_Z3_DIR", z3Dir)
	t.Setenv("GOSMT_Z3", "")
	t.Setenv("GOSMT_REQUIRE_Z3", "")

	// Build a minimal gosmt-cmplt-like repo with scripts/check-all.sh (no scripts/ci.sh).
	stageDir := filepath.Join(tmp, "work", "gosmt-cmplt-z3test")
	if err := os.MkdirAll(filepath.Join(stageDir, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, stageDir, "init", "-q", "-b", "main")
	runGit(t, stageDir, "config", "user.name", "Test")
	runGit(t, stageDir, "config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(stageDir, "go.mod"), []byte("module goforge.dev/gosmt\n\ngo 1.26.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stageDir, "scripts", "check-all.sh"), []byte("#!/usr/bin/env bash\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, stageDir, "add", "-A")
	runGit(t, stageDir, "commit", "-q", "-m", "initial")

	// Add a small change to export.
	if err := os.WriteFile(filepath.Join(stageDir, "note.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var gotEnv []string
	_, err := vmworker.Export(ctx, vmworker.ExportOptions{
		StageDir:          stageDir,
		Repo:              "gosmt-cmplt",
		Branch:            "feat/z3-env-test",
		Title:             "feat: verify z3 env injection",
		OutDir:            filepath.Join(tmp, "out"),
		StateDir:          filepath.Join(tmp, "state"),
		HeartbeatInterval: -1,
		CIRunner: func(_ context.Context, _ string, env []string, _ time.Duration) (int, string, error) {
			gotEnv = append([]string(nil), env...)
			return 0, "ok\n", nil
		},
	})
	if err != nil {
		t.Fatalf("Export: %v", err)
	}

	wantZ3 := "GOSMT_Z3=" + z3Bin
	foundZ3 := false
	foundReq := false
	for _, kv := range gotEnv {
		if kv == wantZ3 {
			foundZ3 = true
		}
		if kv == "GOSMT_REQUIRE_Z3=1" {
			foundReq = true
		}
		if strings.HasPrefix(kv, "GOWORK=off") {
			t.Fatalf("expected GOWORK=off to be stripped for scripts/check-all.sh, got %q", kv)
		}
	}
	if !foundZ3 || !foundReq {
		t.Fatalf("expected %q and GOSMT_REQUIRE_Z3=1 in CI env, got foundZ3=%t foundReq=%t", wantZ3, foundZ3, foundReq)
	}
}

func TestBootEventsLoggedOnStartFailAndIncludedInAuditLog(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := t.TempDir()

	stateDir := filepath.Join(tmp, "h2go", "state")
	bundlesDir := filepath.Join(tmp, "bundles")
	if err := os.MkdirAll(bundlesDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Missing goforge bundle should fail with goforge hint AND record START_FAIL in boot.events.log.
	_, err := vmworker.Start(ctx, vmworker.StartOptions{
		Repo:       "gosmt-cmplt",
		BundlesDir: bundlesDir,
		WorkRoot:   filepath.Join(tmp, "work"),
		StateDir:   stateDir,
	})
	if err == nil || !strings.Contains(err.Error(), "goforge-workspace.tar.gz") {
		t.Fatalf("expected goforge-workspace.tar.gz hint error, got: %v", err)
	}
	bootRaw := vmworker.ReadCappedBootEvents(stateDir, 64<<10)
	if !strings.Contains(string(bootRaw), "event=START_FAIL") || !strings.Contains(string(bootRaw), "reason=bundle_missing") {
		t.Fatalf("boot.events.log missing START_FAIL entry:\n%s", string(bootRaw))
	}

	// 2. Subsequent Export should prepend boot.events.log into <stem>.audit.log automatically.
	stageDir := filepath.Join(tmp, "work", "gosmt-cmplt-bootlog")
	if err := os.MkdirAll(filepath.Join(stageDir, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, stageDir, "init", "-q", "-b", "main")
	runGit(t, stageDir, "config", "user.name", "Test")
	runGit(t, stageDir, "config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(stageDir, "go.mod"), []byte("module goforge.dev/gosmt\n\ngo 1.26.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stageDir, "scripts", "check-all.sh"), []byte("#!/usr/bin/env bash\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, stageDir, "add", "-A")
	runGit(t, stageDir, "commit", "-q", "-m", "initial")
	if err := os.WriteFile(filepath.Join(stageDir, "change.txt"), []byte("ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	exp, err := vmworker.Export(ctx, vmworker.ExportOptions{
		StageDir:          stageDir,
		Repo:              "gosmt-cmplt",
		Branch:            "feat/bootlog-test",
		Title:             "feat: bootlog test",
		OutDir:            filepath.Join(tmp, "out"),
		StateDir:          stateDir,
		HeartbeatInterval: -1,
		CIRunner: func(_ context.Context, _ string, _ []string, _ time.Duration) (int, string, error) {
			return 0, "ok\n", nil
		},
	})
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	auditBytes, err := os.ReadFile(exp.AuditLogPath)
	if err != nil {
		t.Fatalf("read audit log: %v", err)
	}
	auditStr := string(auditBytes)
	if !strings.Contains(auditStr, "event=START_FAIL") || !strings.Contains(auditStr, "event=EXPORT") {
		t.Fatalf("exported audit.log missing combined boot + stage events:\n%s", auditStr)
	}
}

func TestStatusMergesMultiBundleManifestsAndExtraBundles(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := t.TempDir()

	bundlesDir := filepath.Join(tmp, "bundles")
	reposRoot := filepath.Join(tmp, "repos")
	if err := os.MkdirAll(bundlesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(reposRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Primary manifest has cine-fx; secondary manifest.*.json has gosmt-cmplt & goplus-cmplt;
	// staged.bundle exists on disk without any manifest entry.
	write(filepath.Join(bundlesDir, "manifest.json"), `{
  "version": 1,
  "generated_utc": "2027-01-01T10:00:00Z",
  "repos": [{"name": "cine-fx", "bundle_file": "cine-fx.bundle", "head_sha": "1111111aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}]
}`)
	write(filepath.Join(bundlesDir, "manifest.goforge-workspace.json"), `{
  "version": 1,
  "generated_utc": "2027-01-01T11:00:00Z",
  "repos": [
    {"name": "goplus-cmplt", "bundle_file": "goplus-cmplt.bundle", "head_sha": "2222222bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"},
    {"name": "gosmt-cmplt", "bundle_file": "gosmt-cmplt.bundle", "head_sha": "3333333ccccccccccccccccccccccccccccccccc"}
  ]
}`)
	for _, b := range []string{"cine-fx.bundle", "goplus-cmplt.bundle", "gosmt-cmplt.bundle", "staged.bundle"} {
		write(filepath.Join(bundlesDir, b), "bundle")
	}

	st, err := vmworker.Status(ctx, vmworker.StatusOptions{
		BundlesDir: bundlesDir,
		ReposRoot:  reposRoot,
		StateDir:   filepath.Join(tmp, "state"),
	})
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.ManifestGeneratedUTC != "2027-01-01T11:00:00Z" {
		t.Fatalf("ManifestGeneratedUTC = %q, want newest 2027-01-01T11:00:00Z", st.ManifestGeneratedUTC)
	}
	wantNames := []string{"cine-fx", "goplus-cmplt", "gosmt-cmplt", "staged"}
	if len(st.Repos) != len(wantNames) {
		t.Fatalf("len(Repos) = %d (%+v), want %d", len(st.Repos), st.Repos, len(wantNames))
	}
	for i, w := range wantNames {
		if st.Repos[i].Name != w || !st.Repos[i].BundlePresent {
			t.Fatalf("Repos[%d] = %+v, want name=%q BundlePresent=true", i, st.Repos[i], w)
		}
	}
}

func TestExportCheckAllPrefersActiveGoPlusStageAndOverride(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	// Create a gosmt-cmplt stage with scripts/check-all.sh (no adjacent ../goplus-cmplt/std).
	makeGoSMTStage := func(name string) string {
		stageDir := filepath.Join(tmp, "work", name)
		if err := os.MkdirAll(filepath.Join(stageDir, "scripts"), 0o755); err != nil {
			t.Fatal(err)
		}
		runGit(t, stageDir, "init", "-q", "-b", "main")
		runGit(t, stageDir, "config", "user.name", "Test")
		runGit(t, stageDir, "config", "user.email", "test@example.com")
		if err := os.WriteFile(filepath.Join(stageDir, "go.mod"), []byte("module goforge.dev/gosmt\n\ngo 1.26.0\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(stageDir, "scripts", "check-all.sh"), []byte("#!/usr/bin/env bash\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(stageDir, "solver.go"), []byte("package gosmt\n\nfunc Solve() int { return 1 }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit(t, stageDir, "add", "-A")
		runGit(t, stageDir, "commit", "-q", "-m", "base")
		if err := os.WriteFile(filepath.Join(stageDir, "solver.go"), []byte("package gosmt\n\nfunc Solve() int { return 2 }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return stageDir
	}

	// Create two goplus-cmplt stages in stateDir (older active, newer exported).
	stateDir := filepath.Join(tmp, "state")
	olderStd := filepath.Join(tmp, "work", "goplus-old", "std")
	newerStd := filepath.Join(tmp, "work", "goplus-new", "std")
	overrideStd := filepath.Join(tmp, "custom-goplus", "std")
	for _, d := range []string{olderStd, newerStd, overrideStd} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "go.mod"), []byte("module goforge.dev/goplus/std\n\ngo 1.26.0\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := vmworker.SaveStageState(stateDir, vmworker.StageState{
		StageID:      "goplus-old",
		StageDir:     filepath.Dir(olderStd),
		Repo:         "goplus-cmplt",
		Status:       vmworker.StageStatusActive,
		StartedAtUTC: "2027-01-01T10:00:00Z",
		UpdatedAtUTC: "2027-01-01T10:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	if err := vmworker.SaveStageState(stateDir, vmworker.StageState{
		StageID:      "goplus-new",
		StageDir:     filepath.Dir(newerStd),
		Repo:         "goplus-cmplt",
		Status:       vmworker.StageStatusExported,
		StartedAtUTC: "2027-01-01T11:00:00Z",
		UpdatedAtUTC: "2027-01-01T12:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}

	t.Setenv("GOWORK", "")
	t.Setenv("GOTOOLCHAIN", "local")

	// 1. Without --goplus-std, Export picks newest active/exported goplus-cmplt stage & sets GOTOOLCHAIN=auto.
	stage1 := makeGoSMTStage("gosmt-stage-1")
	var capturedWorkContent string
	var capturedGoToolchain string
	var capturedBaseRef string
	_, err := vmworker.Export(ctx, vmworker.ExportOptions{
		StageDir: stage1,
		Repo:     "gosmt-cmplt",
		Branch:   "perf/stage-b-test",
		Title:    "perf: test stage gowork",
		OutDir:   filepath.Join(tmp, "out1"),
		StateDir: stateDir,
		CIRunner: func(_ context.Context, _ string, env []string, _ time.Duration) (int, string, error) {
			for _, kv := range env {
				if strings.HasPrefix(kv, "GOWORK=") {
					raw, rErr := os.ReadFile(strings.TrimPrefix(kv, "GOWORK="))
					if rErr == nil {
						capturedWorkContent = string(raw)
					}
				}
				if strings.HasPrefix(kv, "GOTOOLCHAIN=") {
					capturedGoToolchain = strings.TrimPrefix(kv, "GOTOOLCHAIN=")
				}
				if strings.HasPrefix(kv, "H2GO_CI_BASE_REF=") {
					capturedBaseRef = strings.TrimPrefix(kv, "H2GO_CI_BASE_REF=")
				}
			}
			return 0, "ok\n", nil
		},
	})
	if err != nil {
		t.Fatalf("Export(stage1): %v", err)
	}
	if !strings.Contains(capturedWorkContent, newerStd) {
		t.Fatalf("expected synthesized GOWORK to reference newest goplus stage %q, got:\n%s", newerStd, capturedWorkContent)
	}
	if capturedGoToolchain != "auto" {
		t.Fatalf("expected GOTOOLCHAIN=auto (overriding local), got %q", capturedGoToolchain)
	}
	if capturedBaseRef == "" {
		t.Fatalf("expected H2GO_CI_BASE_REF to be set in CI env")
	}

	// 2. Explicit GoPlusStdDir overrides stage state.
	stage2 := makeGoSMTStage("gosmt-stage-2")
	capturedWorkContent = ""
	_, err = vmworker.Export(ctx, vmworker.ExportOptions{
		StageDir:     stage2,
		Repo:         "gosmt-cmplt",
		Branch:       "perf/stage-b-override",
		Title:        "perf: test explicit goplus-std",
		GoPlusStdDir: overrideStd,
		OutDir:       filepath.Join(tmp, "out2"),
		StateDir:     stateDir,
		CIRunner: func(_ context.Context, _ string, env []string, _ time.Duration) (int, string, error) {
			for _, kv := range env {
				if strings.HasPrefix(kv, "GOWORK=") {
					raw, rErr := os.ReadFile(strings.TrimPrefix(kv, "GOWORK="))
					if rErr == nil {
						capturedWorkContent = string(raw)
					}
				}
			}
			return 0, "ok\n", nil
		},
	})
	if err != nil {
		t.Fatalf("Export(stage2): %v", err)
	}
	if !strings.Contains(capturedWorkContent, overrideStd) {
		t.Fatalf("expected synthesized GOWORK to use explicit GoPlusStdDir %q, got:\n%s", overrideStd, capturedWorkContent)
	}
}
