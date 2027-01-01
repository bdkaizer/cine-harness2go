package godev

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/core/store"
	"github.com/bdkaizer/cine-harness2go/internal/procx"
)

func TestGemVMPackAndIngestEndToEnd(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := t.TempDir()

	// Create a tiny real Go git repo under reposRoot/demo-repo.
	reposRoot := filepath.Join(tmp, "repos")
	repoDir := filepath.Join(reposRoot, "demo-repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) string {
		t.Helper()
		res, err := procx.Run(ctx, procx.Spec{Bin: "git", Args: args, Dir: repoDir, Timeout: 15 * time.Second})
		if err != nil || res.ExitCode != 0 {
			t.Fatalf("git %v failed: %v %s", args, err, res.Stderr)
		}
		return strings.TrimSpace(res.Stdout)
	}
	runGit("init", "-b", "main")
	runGit("config", "user.name", "Test")
	runGit("config", "user.email", "test@example.com")
	_ = os.WriteFile(filepath.Join(repoDir, "go.mod"), []byte("module example.com/demorepo\n\ngo 1.24\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repoDir, "add.go"), []byte("package demorepo\n\nfunc Add(a, b int) int { return a + b }\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repoDir, "add_test.go"), []byte("package demorepo\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) { if Add(2, 3) != 5 { t.Fatal(\"bad\") } }\n"), 0o644)
	runGit("add", ".")
	runGit("commit", "-m", "initial")
	baseSHA := runGit("rev-parse", "HEAD")

	// Open SQLite store and seed one domain lesson.
	st, err := store.Open(filepath.Join(tmp, "charness.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	if err := st.UpsertLesson(ctx, store.LessonRecord{
		LessonID:        "l-math-1",
		Domain:          "fx-math",
		Verdict:         "helped",
		ConfidenceLevel: "high",
		Cue:             "Add Multiply pure math overflow",
		Lesson:          "Always add table-driven edge-case tests for math functions.",
		Evidence:        "100% coverage",
	}); err != nil {
		t.Fatal(err)
	}

	inDir := filepath.Join(tmp, "in")
	outDir := filepath.Join(tmp, "out")
	_ = os.MkdirAll(outDir, 0o755)

	// 1. Pack VM dispatch brief.
	packed, err := PackVMDispatch(ctx, st, PackVMOptions{
		Repo:         "demo-repo",
		Domain:       "fx-math",
		Branch:       "feat/mul",
		PRTitle:      "feat: add Mul helper",
		Prompt:       "Add Mul(a, b int) int and tests.",
		ReposRoot:    reposRoot,
		InDir:        inDir,
		UseSpannerCG: true,
		MaxLessons:   3,
		Now:          time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("PackVMDispatch: %v", err)
	}
	if packed.Dispatch.DispatchID != "vm-20261225-001" {
		t.Fatalf("dispatch_id = %q, want vm-20261225-001", packed.Dispatch.DispatchID)
	}
	if packed.LessonsIncluded != 1 {
		t.Fatalf("LessonsIncluded = %d, want 1", packed.LessonsIncluded)
	}
	if !strings.Contains(packed.BriefMarkdown, "Always add table-driven edge-case tests") {
		t.Fatalf("brief missing curated lesson")
	}
	if !strings.Contains(packed.BriefMarkdown, "REQUIRE_LINT=1 GOWORK=off BASH_ENV= bash scripts/ci.sh") {
		t.Fatalf("brief missing REQUIRE_LINT=1 verification command")
	}
	if !strings.Contains(packed.ConnectCommand, "connect brief vm-20261225-001") {
		t.Fatalf("unexpected connect command: %q", packed.ConnectCommand)
	}
	if _, err := os.Stat(packed.BriefPath); err != nil {
		t.Fatalf("brief file not written: %v", err)
	}

	// 2. Simulate VM branch commit + format-patch export into outDir.
	runGit("checkout", "-b", "feat/mul")
	_ = os.WriteFile(filepath.Join(repoDir, "mul.go"), []byte("package demorepo\n\nfunc Mul(a, b int) int { return a * b }\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repoDir, "mul_test.go"), []byte("package demorepo\n\nimport \"testing\"\n\nfunc TestMul(t *testing.T) { if Mul(3, 4) != 12 { t.Fatal(\"bad\") } }\n"), 0o644)
	runGit("add", "mul.go", "mul_test.go")
	runGit("commit", "-m", "feat: add Mul helper")
	patchText := runGit("format-patch", "--stdout", baseSHA+"..HEAD")
	runGit("checkout", "main")
	runGit("branch", "-D", "feat/mul")

	stem := fmt.Sprintf("demo-repo__20261225-120500Z__%s__feat-mul", shortSHA(baseSHA))
	_ = os.WriteFile(filepath.Join(outDir, stem+".patch"), []byte(patchText+"\n"), 0o644)
	metaBytes, _ := json.Marshal(map[string]any{
		"version":     1,
		"repo":        "demo-repo",
		"branch":      "feat/mul",
		"base_sha":    shortSHA(baseSHA),
		"pr_title":    "feat: add Mul helper",
		"ci_passed":   true,
		"dispatch_id": packed.Dispatch.DispatchID,
		"origin":      "gemvm",
	})
	_ = os.WriteFile(filepath.Join(outDir, stem+".meta.json"), metaBytes, 0o644)
	resBytes, _ := json.Marshal(VMResultReport{
		DispatchID:  packed.Dispatch.DispatchID,
		CIPassed:    true,
		TestPassed:  2,
		TestTotal:   2,
		CoveragePct: 100.0,
		Lessons: []VMResultLesson{{
			Cue:      "pure Go multiplication helper",
			Lesson:   "Keep helper functions side-effect free and unit tested.",
			Evidence: "2/2 tests pass",
		}},
	})
	_ = os.WriteFile(filepath.Join(outDir, stem+".result.json"), resBytes, 0o644)

	// 3. Ingest and locally verify returning VM patch.
	raceFalse := false
	covTrue := true
	items, err := IngestVMOutputs(ctx, st, IngestVMOptions{
		OutDir:    outDir,
		ReposRoot: reposRoot,
		Verify: VerifySpec{
			Race:            &raceFalse,
			RunVet:          true,
			RunCIScript:     false,
			CollectCoverage: &covTrue,
		},
		GoProxyOff: true,
	})
	if err != nil {
		t.Fatalf("IngestVMOutputs: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("got %d ingested items, want 1", len(items))
	}
	if items[0].Status != "verified" || !items[0].BriefRemoved {
		t.Fatalf("unexpected ingest item: %+v", items[0])
	}
	if _, err := os.Stat(packed.BriefPath); !os.IsNotExist(err) {
		t.Fatalf("expected brief %s to be removed after verification", packed.BriefPath)
	}

	// Verify unified run + task_results + VM lesson were stored in SQLite.
	runRec, err := st.GetRun(ctx, "gemvm-"+packed.Dispatch.DispatchID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if runRec.Kind != "gemvm" || runRec.MeanScorePct == nil || *runRec.MeanScorePct != 100.0 {
		t.Fatalf("unexpected runRec: %+v", runRec)
	}

	// Re-running ingest must deduplicate (Skipped == true).
	items2, err := IngestVMOutputs(ctx, st, IngestVMOptions{
		OutDir:    outDir,
		ReposRoot: reposRoot,
	})
	if err != nil {
		t.Fatalf("IngestVMOutputs 2: %v", err)
	}
	if len(items2) != 1 || !items2[0].Skipped {
		t.Fatalf("expected deduplicated skip on second ingest, got %+v", items2)
	}
}

func TestVMResultReportPlainStringLessonsAndBriefRFC3339(t *testing.T) {
	t.Parallel()

	raw := `{
  "brief_id": "vm-b5-demo",
  "ci_passed": true,
  "test_passed": 12,
  "test_total": 12,
  "coverage_pct": 88.3,
  "lessons": [
    "errorlint requires %w for wrapped error arguments.",
    {"cue": "Windows rename", "lesson": "Close open file handles before os.Rename.", "evidence": "3-OS CI"}
  ]
}`
	var rep VMResultReport
	if err := json.Unmarshal([]byte(raw), &rep); err != nil {
		t.Fatalf("unmarshal VMResultReport with mixed lessons: %v", err)
	}
	if rep.BriefID != "vm-b5-demo" || len(rep.Lessons) != 2 {
		t.Fatalf("unexpected report: %+v", rep)
	}
	if rep.Lessons[0].Lesson != "errorlint requires %w for wrapped error arguments." || rep.Lessons[0].Cue != "" {
		t.Fatalf("plain string lesson mismatch: %+v", rep.Lessons[0])
	}
	if rep.Lessons[1].Cue != "Windows rename" || rep.Lessons[1].Evidence != "3-OS CI" {
		t.Fatalf("structured lesson mismatch: %+v", rep.Lessons[1])
	}

	brief := renderVMBriefMarkdown("vm-20261225-001", "cine-fx", "general", "feat/demo", "d413af3b97be210576f4c81ceb5af2566e7052e1", "feat: demo", "greenfield", "", true, "Do work", nil, "")
	if !strings.Contains(brief, "h2go-vm start --brief downloads/vm-20261225-001.md") || !strings.Contains(brief, "h2go-vm export /tmp/work/vm-20261225-001") {
		t.Fatalf("expected brief template to use h2go-vm start/export, got:\n%s", brief)
	}
	if !strings.Contains(brief, "Required 4-Phase Greenfield Execution Workflow") {
		t.Fatalf("expected greenfield brief to contain 4-phase workflow section, got:\n%s", brief)
	}
	if !strings.Contains(brief, "/tmp/work/vm-20261225-001") || !strings.Contains(brief, "/tmp/gem-out/") {
		t.Fatalf("expected brief template to specify isolated /tmp/work clone and /tmp/gem-out/ batch staging, got:\n%s", brief)
	}
}

func TestLandVMOutputsEndToEnd(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := t.TempDir()

	reposRoot := filepath.Join(tmp, "repos")
	repoDir := filepath.Join(reposRoot, "demo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) string {
		t.Helper()
		res, err := procx.Run(ctx, procx.Spec{Bin: "git", Args: args, Dir: repoDir})
		if err != nil || res.ExitCode != 0 {
			t.Fatalf("git %v failed: err=%v out=%s errOut=%s", args, err, res.Stdout, res.Stderr)
		}
		return strings.TrimSpace(res.Stdout)
	}
	runGit("init", "-b", "main")
	runGit("config", "user.name", "Test")
	runGit("config", "user.email", "test@example.com")
	_ = os.WriteFile(filepath.Join(repoDir, "go.mod"), []byte("module example.com/demo\n\ngo 1.22\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repoDir, "calc.go"), []byte("package demo\n\nfunc Inc(n int) int { return n }\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repoDir, "calc_test.go"), []byte("package demo\n\nimport \"testing\"\n\nfunc TestInc(t *testing.T) { if Inc(2) != 3 { t.Fatal(\"want 3\") } }\n"), 0o644)
	runGit("add", ".")
	runGit("commit", "-m", "initial")
	baseSHA := runGit("rev-parse", "HEAD")

	st, err := store.Open(filepath.Join(tmp, "charness.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	inDir := filepath.Join(tmp, "in")
	outDir := filepath.Join(tmp, "out")
	_ = os.MkdirAll(outDir, 0o755)
	packed, err := PackVMDispatch(ctx, st, PackVMOptions{
		DispatchID: "vm-land-001",
		Repo:       "demo",
		Domain:     "math",
		Branch:     "feat/fix-inc",
		ReposRoot:  reposRoot,
		InDir:      inDir,
		Prompt:     "Fix Inc.",
	})
	if err != nil {
		t.Fatalf("PackVMDispatch: %v", err)
	}

	runGit("checkout", "-b", "feat/fix-inc")
	_ = os.WriteFile(filepath.Join(repoDir, "calc.go"), []byte("package demo\n\nfunc Inc(n int) int { return n + 1 }\n"), 0o644)
	runGit("add", "calc.go")
	runGit("commit", "-m", "fix Inc")
	patchOut := runGit("format-patch", "--binary", "--stdout", baseSHA+"..HEAD")
	runGit("checkout", "main")

	stem := fmt.Sprintf("demo__20261225-170000Z__%s__feat-fix-inc", baseSHA[:7])
	_ = os.WriteFile(filepath.Join(outDir, stem+".patch"), []byte(patchOut), 0o644)
	_ = os.WriteFile(filepath.Join(outDir, stem+".meta.json"), []byte(`{"version":1,"repo":"demo","branch":"feat/fix-inc","dispatch_id":"vm-land-001","ci_passed":true}`), 0o644)
	resPath := filepath.Join(outDir, stem+".result.json")
	_ = os.WriteFile(resPath, []byte(`{"dispatch_id":"vm-land-001","ci_passed":true,"lessons":["Always increment by 1."]}`), 0o644)

	fakeGemApply := filepath.Join(tmp, "gem-apply")
	stub := "#!/bin/sh\nprintf 'STUB_GEM_APPLY %s\\n' \"$*\"\n"
	if err := os.WriteFile(fakeGemApply, []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}

	raceFalse := false
	covTrue := true
	landed, err := LandVMOutputs(ctx, st, LandVMOptions{
		Ingest: IngestVMOptions{
			OutDir:    outDir,
			ReposRoot: reposRoot,
			Verify: VerifySpec{
				Race:            &raceFalse,
				RunVet:          true,
				RunCIScript:     false,
				CollectCoverage: &covTrue,
			},
			GoProxyOff: true,
		},
		GemApply: GemApplyOptions{
			Bin:   fakeGemApply,
			Merge: true,
			Pack:  true,
		},
	})
	if err != nil {
		t.Fatalf("LandVMOutputs: %v", err)
	}
	if landed.LandedCount != 1 || landed.ResultsCleaned != 1 {
		t.Fatalf("unexpected LandVMResult: %+v", landed)
	}
	if !strings.Contains(landed.GemApplyOutput, "--merge") || !strings.Contains(landed.GemApplyOutput, "--pack") {
		t.Fatalf("expected --merge and --pack in gem-apply args, got %q", landed.GemApplyOutput)
	}
	if _, err := os.Stat(resPath); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be cleaned up after landing", resPath)
	}
	if _, err := os.Stat(packed.BriefPath); !os.IsNotExist(err) {
		t.Fatalf("expected brief %s to be removed after landing", packed.BriefPath)
	}
	disp, err := st.GetDispatch(ctx, "vm-land-001")
	if err != nil || disp.Status != "integrated" {
		t.Fatalf("expected dispatch status=integrated, got %+v err=%v", disp, err)
	}
	lessons, err := st.SearchLessons(ctx, store.LessonSearchOptions{Domain: "math", Query: "increment"})
	if err != nil || len(lessons) != 1 {
		t.Fatalf("expected plain-string lesson indexed in FTS5, got %+v err=%v", lessons, err)
	}
}

func TestParseGoTestJSONAllowSkippedAndPackageFailure(t *testing.T) {
	t.Parallel()

	stream := strings.Join([]string{
		`{"Action":"pass","Package":"example.com/p","Test":"TestOK"}`,
		`{"Action":"skip","Package":"example.com/p","Test":"TestEnvGated"}`,
		`{"Action":"pass","Package":"example.com/p"}`,
		`{"Action":"skip","Package":"example.com/bad","Test":"TestSkippedBeforeCrash"}`,
		`{"Action":"fail","Package":"example.com/bad"}`,
	}, "\n")

	// Strict mode (benchmark/hidden test grading): skips fail.
	p, tot, failed, bf := parseGoTestJSON(stream)
	if p != 1 || tot != 3 || len(failed) != 2 || len(bf) != 0 {
		t.Fatalf("strict parse mismatch: passed=%d total=%d failed=%v bf=%v", p, tot, failed, bf)
	}

	// AllowSkipped mode (gemvm full-repo verification): skips excluded from passed/total,
	// while package-level fail in example.com/bad is STILL reported as package_fail.
	p2, tot2, skipped2, failed2, bf2 := parseGoTestJSONWithOptions(stream, true)
	if p2 != 1 || tot2 != 2 || len(skipped2) != 2 || len(bf2) != 0 {
		t.Fatalf("allowSkipped parse mismatch: passed=%d total=%d skipped=%v failed=%v bf=%v", p2, tot2, skipped2, failed2, bf2)
	}
	if len(failed2) != 1 || failed2[0] != "example.com/bad::(package_fail)" {
		t.Fatalf("expected package_fail after skipped test, got %v", failed2)
	}
}

func TestGemVMIngestAllowsEnvGatedSkippedTests(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := t.TempDir()

	reposRoot := filepath.Join(tmp, "repos")
	repoDir := filepath.Join(reposRoot, "skipdemo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) string {
		t.Helper()
		res, err := procx.Run(ctx, procx.Spec{Bin: "git", Args: args, Dir: repoDir, Timeout: 15 * time.Second})
		if err != nil || res.ExitCode != 0 {
			t.Fatalf("git %v failed: %v %s", args, err, res.Stderr)
		}
		return strings.TrimSpace(res.Stdout)
	}
	runGit("init", "-b", "main")
	runGit("config", "user.name", "Test")
	runGit("config", "user.email", "test@example.com")
	_ = os.WriteFile(filepath.Join(repoDir, "go.mod"), []byte("module example.com/skipdemo\n\ngo 1.24\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repoDir, "demo.go"), []byte("package skipdemo\n\nfunc Val() int { return 1 }\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repoDir, "demo_test.go"), []byte(`package skipdemo

import (
	"os"
	"testing"
)

func TestVal(t *testing.T) {
	if Val() != 1 {
		t.Fatal("bad")
	}
}

func TestOptionalOracle(t *testing.T) {
	if os.Getenv("RUN_OPTIONAL") != "1" {
		t.Skip("optional oracle disabled")
	}
}
`), 0o644)
	runGit("add", ".")
	runGit("commit", "-m", "initial")
	baseSHA := runGit("rev-parse", "HEAD")

	runGit("checkout", "-b", "docs/readme")
	_ = os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# skipdemo\n"), 0o644)
	runGit("add", "README.md")
	runGit("commit", "-m", "docs: add readme")
	patchOut := runGit("format-patch", "--stdout", baseSHA+"..HEAD")
	runGit("checkout", "main")

	outDir := filepath.Join(tmp, "out")
	_ = os.MkdirAll(outDir, 0o755)
	stem := fmt.Sprintf("skipdemo__20261226-120000Z__%s__docs-readme", baseSHA[:7])
	_ = os.WriteFile(filepath.Join(outDir, stem+".patch"), []byte(patchOut+"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(outDir, stem+".meta.json"), []byte(`{"version":1,"repo":"skipdemo","branch":"docs/readme","base_sha":"`+baseSHA[:7]+`","ci_passed":true}`), 0o644)

	st, err := store.Open(filepath.Join(tmp, "charness.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	raceFalse := false
	covFalse := false
	items, err := IngestVMOutputs(ctx, st, IngestVMOptions{
		OutDir:    outDir,
		ReposRoot: reposRoot,
		Verify: VerifySpec{
			Race:            &raceFalse,
			RunVet:          true,
			RunCIScript:     false,
			CollectCoverage: &covFalse,
		},
		GoProxyOff: true,
	})
	if err != nil {
		t.Fatalf("IngestVMOutputs: %v", err)
	}
	if len(items) != 1 || items[0].Status != "verified" {
		t.Fatalf("expected verified status with env-gated skip, got %+v", items)
	}
	if gotSkip, _ := items[0].VerifyScore["test_skipped"].(int); gotSkip != 1 {
		t.Fatalf("expected test_skipped=1, got %+v", items[0].VerifyScore)
	}
}

func TestSummarizeFailureOutputPreservesEarlyFailures(t *testing.T) {
	t.Parallel()

	var b strings.Builder
	b.WriteString("=== RUN TestFlaky\n--- FAIL: TestFlaky (0.01s)\n    flaky_test.go:42: got 0, want 180\nFAIL\texample.com/pkg/foo\t0.15s\n")
	for i := range 200 {
		fmt.Fprintf(&b, "=== PASS: TestOther%03d (0.00s) padding padding padding padding padding\n", i)
	}
	b.WriteString("ok\texample.com/pkg/last\t1.20s\nFAIL\n")

	got := summarizeFailureOutput(b.String(), 4000)
	if len(got) > 4000+len("...(truncated)...\n") {
		t.Fatalf("expected bounded output, got %d bytes", len(got))
	}
	if !strings.Contains(got, "--- FAIL: TestFlaky (0.01s)") || !strings.Contains(got, "flaky_test.go:42: got 0, want 180") {
		t.Fatalf("early failure lines were lost:\n%s", got)
	}
	if !strings.Contains(got, "example.com/pkg/last") {
		t.Fatalf("expected tail to be preserved too:\n%s", got)
	}
}

func TestIngestVMOutputsAcceptsISOTimestampAndWarnsMalformed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := t.TempDir()
	outDir := filepath.Join(tmp, "out")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Non-canonical compact ISO-8601 timestamp (T instead of -) should be accepted with a warning.
	isoName := "demo__20261228T115313Z__0a24fcd__fix-demo.patch"
	if err := os.WriteFile(filepath.Join(outDir, isoName), []byte("diff --git a/x b/x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Truly malformed filenames should be skipped with explicit warnings (never silently dropped).
	badNames := []string{
		"not-enough-parts.patch",
		"demo__20261228-115313Z__nothex__fix-demo.patch",
		"demo__not-a-timestamp__0a24fcd__fix-demo.patch",
	}
	for _, n := range badNames {
		if err := os.WriteFile(filepath.Join(outDir, n), []byte("diff --git a/x b/x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	st, err := store.Open(filepath.Join(tmp, "charness.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	var warnBuf strings.Builder
	items, err := IngestVMOutputs(ctx, st, IngestVMOptions{
		OutDir:     outDir,
		SkipVerify: true,
		WarnWriter: &warnBuf,
	})
	if err != nil {
		t.Fatalf("IngestVMOutputs: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("expected 1 accepted item (ISO timestamp), got %d: %+v", len(items), items)
	}
	if items[0].Repo != "demo" || items[0].Branch != "fix/demo" || items[0].BaseSHA != "0a24fcd" {
		t.Fatalf("unexpected item: %+v", items[0])
	}
	warns := warnBuf.String()
	if !strings.Contains(warns, "non-canonical ISO-8601 timestamp") || !strings.Contains(warns, isoName) {
		t.Fatalf("expected non-canonical timestamp warning, got:\n%s", warns)
	}
	for _, n := range badNames {
		if !strings.Contains(warns, n) {
			t.Fatalf("expected malformed filename warning for %q, got:\n%s", n, warns)
		}
	}
}

func TestLandVMOutputsAppendsAuditLogAndCleansSidecar(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	outDir := filepath.Join(tmp, "out")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stem := "demo__20261231-150000Z__0a24fcd__fix-demo"
	patchPath := filepath.Join(outDir, stem+".patch")
	metaPath := filepath.Join(outDir, stem+".meta.json")
	resPath := filepath.Join(outDir, stem+".result.json")
	auditPath := filepath.Join(outDir, stem+".audit.log")

	if err := os.WriteFile(patchPath, []byte("diff --git a/x b/x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(metaPath, []byte(`{"repo":"demo","branch":"fix/demo","base_sha":"0a24fcd","dispatch_id":"vm-20261231-001","ci_passed":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(resPath, []byte(`{"dispatch_id":"vm-20261231-001","ci_passed":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(auditPath, []byte("2026-12-31T15:00:01Z host=gemvm stage=vm-20261231-001 repo=demo branch=fix/demo event=EXPORT status=OK\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	fakeGemApply := filepath.Join(tmp, "fake-gem-apply.sh")
	if err := os.WriteFile(fakeGemApply, []byte("#!/usr/bin/env bash\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(filepath.Join(tmp, "h2go.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	eventsLog := filepath.Join(tmp, "logs", "events.log")
	res, err := LandVMOutputs(ctx, st, LandVMOptions{
		Ingest: IngestVMOptions{
			OutDir:     outDir,
			SkipVerify: true,
		},
		GemApply: GemApplyOptions{
			Bin:    fakeGemApply,
			OutDir: outDir,
		},
		EventsLogPath: eventsLog,
	})
	if err != nil {
		t.Fatalf("LandVMOutputs: %v", err)
	}
	if res.LandedCount != 1 || res.ResultsCleaned != 1 {
		t.Fatalf("LandVMOutputs counts = (%d, %d), want (1, 1)", res.LandedCount, res.ResultsCleaned)
	}
	if _, err := os.Stat(auditPath); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be removed after landing", auditPath)
	}
	rawEvents, err := os.ReadFile(eventsLog)
	if err != nil {
		t.Fatalf("read events.log: %v", err)
	}
	for _, want := range []string{"host=gemvm", "event=EXPORT", "host=gram", "event=LAND status=OK"} {
		if !strings.Contains(string(rawEvents), want) {
			t.Fatalf("events.log missing %q:\n%s", want, string(rawEvents))
		}
	}
}

func TestVerifyPatchResolvesSiblingGoForgeStdOffline(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := t.TempDir()

	reposRoot := filepath.Join(tmp, "repos")
	stdDir := filepath.Join(reposRoot, "goplus-cmplt", "std")
	if err := os.MkdirAll(filepath.Join(stdDir, "smt"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stdDir, "go.mod"), []byte("module goforge.dev/goplus/std\n\ngo 1.26.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stdDir, "smt", "smt.go"), []byte("package smt\n\nfunc Answer() int { return 42 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	gosmtDir := filepath.Join(reposRoot, "gosmt-cmplt")
	if err := os.MkdirAll(filepath.Join(gosmtDir, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) {
		t.Helper()
		res, err := procx.Run(ctx, procx.Spec{Bin: "git", Args: args, Dir: gosmtDir, Timeout: 15 * time.Second})
		if err != nil || res.ExitCode != 0 {
			t.Fatalf("git %v failed: %v (%s)", args, err, res.Stderr)
		}
	}
	runGit("init", "-q", "-b", "main")
	runGit("config", "user.name", "Test")
	runGit("config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(gosmtDir, "go.mod"), []byte("module goforge.dev/gosmt\n\ngo 1.26.0\n\nrequire goforge.dev/goplus/std v0.207.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gosmtDir, "gosmt.go"), []byte("package gosmt\n\nimport \"goforge.dev/goplus/std/smt\"\n\nfunc Value() int { return smt.Answer() }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gosmtDir, "gosmt_test.go"), []byte("package gosmt\n\nimport \"testing\"\n\nfunc TestValue(t *testing.T) {\n\tif got := Value(); got != 42 {\n\t\tt.Fatalf(\"got %d, want 42\", got)\n\t}\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Verify scripts/check-all.sh is executed and receives the synthesized GOWORK file.
	checkAll := "#!/usr/bin/env bash\nset -euo pipefail\ntest -n \"${GOWORK:-}\"\ntest -f \"${GOWORK}\"\ngo test -count=1 ./...\n"
	if err := os.WriteFile(filepath.Join(gosmtDir, "scripts", "check-all.sh"), []byte(checkAll), 0o755); err != nil {
		t.Fatal(err)
	}
	runGit("add", "-A")
	runGit("commit", "-q", "-m", "initial")

	bundlePath := filepath.Join(tmp, "gosmt-cmplt.bundle")
	runGit("bundle", "create", bundlePath, "HEAD")

	patchBytes := []byte(`diff --git a/gosmt_test.go b/gosmt_test.go
--- a/gosmt_test.go
+++ b/gosmt_test.go
@@ -6,3 +6,9 @@ func TestValue(t *testing.T) {
 		t.Fatalf("got %d, want 42", got)
 	}
 }
+
+func TestValueAgain(t *testing.T) {
+	if got := Value(); got != 42 {
+		t.Fatalf("got %d, want 42", got)
+	}
+}
`)

	score, err := VerifyPatch(ctx, ResolvedTask{
		TaskSpec: TaskSpec{
			ID:        "vm-gosmt-sibling",
			BundleRef: "HEAD",
			Verify: VerifySpec{
				RunVet:      true,
				RunCIScript: true,
			},
		},
		AbsBundle:    bundlePath,
		ReposRoot:    reposRoot,
		TestPackages: []string{"./..."},
	}, patchBytes, true)
	if err != nil {
		t.Fatalf("VerifyPatch offline with sibling goplus-cmplt/std: %v", err)
	}
	if !isVerifyScorePassing(score) {
		t.Fatalf("expected VerifyPatch to pass offline, got %+v", score)
	}
	if ciOK, _ := score["ci_ok"].(bool); !ciOK {
		t.Fatalf("expected scripts/check-all.sh ci_ok=true, got %+v", score)
	}
}
