package godev

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bdkaizer/cine-harness2go/internal/core/proposer"
	"github.com/bdkaizer/cine-harness2go/internal/substrate/agy"
)

type mockJudgeChannel struct {
	response string
	calls    []proposer.Reply
}

func (m *mockJudgeChannel) Call(_ context.Context, req proposer.CallRequest) (proposer.Reply, error) {
	r := proposer.Reply{
		Label: req.Label,
		Text:  m.response,
		OK:    true,
		WallS: 0.2,
	}
	m.calls = append(m.calls, r)
	return r, nil
}

func (m *mockJudgeChannel) Calls() []proposer.Reply { return m.calls }

func makeMathBundleForJudgeTest(t *testing.T) (bundlePath string, patchBytes []byte) {
	t.Helper()
	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmdDir := repo
		if err := runGitInDir(cmdDir, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.com/calc\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "calc.go"), []byte("package calc\n\nfunc Clamp(v, hi int) int { return v }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("init", "-b", "main")
	runGit("config", "user.name", "Test")
	runGit("config", "user.email", "test@example.com")
	runGit("add", ".")
	runGit("commit", "-m", "init")

	bundlePath = filepath.Join(t.TempDir(), "calc.bundle")
	if _, err := agy.PackBundle(context.Background(), agy.PackBundleOptions{RepoDir: repo, BaseRef: "HEAD"}, bundlePath); err != nil {
		t.Fatalf("PackBundle: %v", err)
	}

	// Candidate patch implements Clamp with a subtle negative-bound bug (ignores v < 0).
	patch := `diff --git a/calc.go b/calc.go
--- a/calc.go
+++ b/calc.go
@@ -1,3 +1,8 @@
 package calc
 
-func Clamp(v, hi int) int { return v }
+func Clamp(v, hi int) int {
+	if v > hi {
+		return hi
+	}
+	return v
+}
`
	return bundlePath, []byte(patch)
}

func runGitInDir(dir string, args ...string) error {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		return os.NewSyscallError("git "+strings.Join(args, " ")+": "+string(out), err)
	}
	return nil
}

func TestJudgePatchWithLLMFailFirstClassification(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	bundlePath, patchBytes := makeMathBundleForJudgeTest(t)

	// Return 3 adversarial tests:
	// 1) failed_repro (real negative-clamp bug)
	// 2) passed_no_repro (false-positive hypothesis -> auto-downgraded from blocking to minor!)
	// 3) compile_error (broken judge test -> discarded, NOT counted as a patch defect!)
	payload := map[string]any{
		"verdict": "fail",
		"axes": map[string]any{
			"spec_completeness":     map[string]any{"status": "blocking", "summary": "missing negative clamp"},
			"concurrency_shutdown":  map[string]any{"status": "pass", "summary": "pure function"},
			"security_input_bounds": map[string]any{"status": "pass", "summary": "ok"},
			"test_edge_coverage":    map[string]any{"status": "minor", "summary": "add negative case"},
		},
		"findings": []map[string]any{
			{
				"id":       "JF-01",
				"axis":     "spec_completeness",
				"severity": "blocking",
				"file":     "calc.go",
				"line":     4,
				"req_ref":  "REQ-1: Clamp must return 0 when v < 0",
				"title":    "Negative input is not clamped to 0",
				"detail":   "Clamp(-5, 10) returns -5 instead of 0",
			},
			{
				"id":       "JF-02",
				"axis":     "spec_completeness",
				"severity": "blocking",
				"file":     "calc.go",
				"line":     5,
				"req_ref":  "REQ-2: Clamp must cap at hi",
				"title":    "Suspected hi off-by-one",
				"detail":   "False suspicion about upper cap",
			},
		},
		"adversarial_tests": []map[string]any{
			{
				"finding_id":  "JF-01",
				"package_dir": ".",
				"filename":    "adversarial_judge_neg_test.go",
				"test_name":   "TestJudgeAdversarialNegativeClamp",
				"code":        "package calc\nimport \"testing\"\nfunc TestJudgeAdversarialNegativeClamp(t *testing.T) { if got := Clamp(-5, 10); got != 0 { t.Fatalf(\"got %d, want 0\", got) } }\n",
			},
			{
				"finding_id":  "JF-02",
				"package_dir": ".",
				"filename":    "adversarial_judge_hi_test.go",
				"test_name":   "TestJudgeAdversarialUpperCap",
				"code":        "package calc\nimport \"testing\"\nfunc TestJudgeAdversarialUpperCap(t *testing.T) { if got := Clamp(25, 10); got != 10 { t.Fatalf(\"got %d, want 10\", got) } }\n",
			},
			{
				"finding_id":  "JF-01",
				"package_dir": ".",
				"filename":    "adversarial_judge_bad_test.go",
				"test_name":   "TestJudgeAdversarialBrokenCompile",
				"code":        "package calc\nimport \"testing\"\nfunc TestJudgeAdversarialBrokenCompile(t *testing.T) { _ = NonExistentSymbol() }\n",
			},
		},
	}
	rawJSON, _ := json.Marshal(payload)
	ch := &mockJudgeChannel{response: string(rawJSON)}

	rep, err := JudgePatchWithLLM(ctx, ResolvedTask{
		TaskSpec:     TaskSpec{ID: "calc-clamp", Domain: "fx-math"},
		AbsBundle:    bundlePath,
		ResolvedText: "Implement Clamp(v, hi int) int clamping to [0, hi].",
	}, patchBytes, nil, LLMJudgeOptions{
		Channel:    ch,
		Model:      "gemini-4-neon-medium",
		FailFirst:  true,
		GoProxyOff: true,
	})
	if err != nil {
		t.Fatalf("JudgePatchWithLLM: %v", err)
	}
	if rep.FailFirstRepros != 1 {
		t.Errorf("FailFirstRepros = %d, want 1 (fail_first: %+v)", rep.FailFirstRepros, rep.FailFirst)
	}
	if rep.PassedNoRepro != 1 {
		t.Errorf("PassedNoRepro = %d, want 1", rep.PassedNoRepro)
	}
	if rep.CompileErrors != 1 {
		t.Errorf("CompileErrors = %d, want 1", rep.CompileErrors)
	}
	// JF-02 must be downgraded from blocking -> minor because its adversarial test passed!
	if rep.BlockingCount != 1 || rep.MinorCount != 1 {
		t.Errorf("BlockingCount=%d MinorCount=%d, want 1 and 1 (findings: %+v)", rep.BlockingCount, rep.MinorCount, rep.Findings)
	}
	if rep.Verdict != "fail" {
		t.Errorf("Verdict = %q, want fail", rep.Verdict)
	}
	if !strings.Contains(rep.Findings[1].Detail, "downgraded") {
		t.Errorf("expected JF-02 detail to note downgrade, got %q", rep.Findings[1].Detail)
	}

	// Verify gating helper behavior across all three gate modes.
	score := map[string]any{"n_passed": 5, "n_criteria": 5, "ci_ok": true}
	AttachLLMJudgeToScore(score, rep, LLMJudgeGateFailFirstBlocking)
	if IsVerifyGatePassing(score, StaticAuditModeAdvisory, LLMJudgeGateFailFirstBlocking) {
		t.Error("fail_first_blocking gate should fail when FailFirstRepros == 1")
	}
	if !IsVerifyGatePassing(score, StaticAuditModeAdvisory, LLMJudgeGateAdvisory) {
		t.Error("advisory gate should pass even when FailFirstRepros == 1")
	}

	errScore := map[string]any{"n_passed": 5, "n_criteria": 5, "ci_ok": true}
	AttachLLMJudgeToScore(errScore, LLMJudgeReport{Verdict: "error", Error: "timeout"}, LLMJudgeGateFailFirstBlocking)
	if IsVerifyGatePassing(errScore, StaticAuditModeAdvisory, LLMJudgeGateFailFirstBlocking) {
		t.Error("fail_first_blocking gate should fail when llm_judge verdict is error")
	}
	if IsVerifyGatePassing(errScore, StaticAuditModeAdvisory, LLMJudgeGateAllBlocking) {
		t.Error("all_blocking gate should fail when llm_judge verdict is error")
	}
	if !IsVerifyGatePassing(errScore, StaticAuditModeAdvisory, LLMJudgeGateAdvisory) {
		t.Error("advisory gate should pass even when llm_judge verdict is error")
	}
}

type sequenceMockJudgeChannel struct {
	responses []string
	calls     []proposer.Reply
}

func (m *sequenceMockJudgeChannel) Call(_ context.Context, req proposer.CallRequest) (proposer.Reply, error) {
	idx := len(m.calls)
	if idx >= len(m.responses) {
		idx = len(m.responses) - 1
	}
	r := proposer.Reply{Label: req.Label, Text: m.responses[idx], OK: true, WallS: 0.1}
	m.calls = append(m.calls, r)
	return r, nil
}

func (m *sequenceMockJudgeChannel) Calls() []proposer.Reply { return m.calls }

func TestRunWorkBatchBoundedFixPassOnFailFirstDefect(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// Create a live local git repo for RunWorkBatch.
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.com/calc\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "calc.go"), []byte("package calc\n\nfunc Clamp(v, hi int) int { return v }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "calc_test.go"), []byte("package calc\n\nimport \"testing\"\n\nfunc TestClampBasic(t *testing.T) { if Clamp(15, 10) != 10 { t.Fatal(\"upper\") } }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"config", "user.name", "Test"},
		{"config", "user.email", "test@example.com"},
		{"add", "."},
		{"commit", "-m", "init"},
	} {
		if err := runGitInDir(repo, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}

	buggyPatch := `diff --git a/calc.go b/calc.go
--- a/calc.go
+++ b/calc.go
@@ -1,3 +1,8 @@
 package calc
 
-func Clamp(v, hi int) int { return v }
+func Clamp(v, hi int) int {
+	if v > hi {
+		return hi
+	}
+	return v
+}
`
	fixedPatch := `diff --git a/calc.go b/calc.go
--- a/calc.go
+++ b/calc.go
@@ -1,3 +1,11 @@
 package calc
 
-func Clamp(v, hi int) int { return v }
+func Clamp(v, hi int) int {
+	if v < 0 {
+		return 0
+	}
+	if v > hi {
+		return hi
+	}
+	return v
+}
`

	// First judge call finds negative-clamp bug and reproduces it fail-first.
	// Second judge call (after bounded fix pass) verifies pass!
	resp1, _ := json.Marshal(map[string]any{
		"verdict": "fail",
		"axes": map[string]any{
			"spec_completeness":     map[string]any{"status": "blocking", "summary": "missing < 0 clamp"},
			"concurrency_shutdown":  map[string]any{"status": "pass", "summary": "ok"},
			"security_input_bounds": map[string]any{"status": "pass", "summary": "ok"},
			"test_edge_coverage":    map[string]any{"status": "minor", "summary": "ok"},
		},
		"findings": []map[string]any{
			{"id": "JF-01", "axis": "spec_completeness", "severity": "blocking", "file": "calc.go", "line": 4, "title": "Negative not clamped", "detail": "Clamp(-5,10)==-5"},
		},
		"adversarial_tests": []map[string]any{
			{
				"finding_id":  "JF-01",
				"package_dir": ".",
				"filename":    "adversarial_judge_neg_test.go",
				"test_name":   "TestJudgeAdversarialNeg",
				"code":        "package calc\nimport \"testing\"\nfunc TestJudgeAdversarialNeg(t *testing.T) { if Clamp(-5, 10) != 0 { t.Fatal(\"want 0\") } }\n",
			},
		},
	})
	resp2, _ := json.Marshal(map[string]any{
		"verdict": "pass",
		"axes": map[string]any{
			"spec_completeness":     map[string]any{"status": "pass", "summary": "fixed"},
			"concurrency_shutdown":  map[string]any{"status": "pass", "summary": "ok"},
			"security_input_bounds": map[string]any{"status": "pass", "summary": "ok"},
			"test_edge_coverage":    map[string]any{"status": "pass", "summary": "ok"},
		},
		"findings": []map[string]any{},
	})

	judgeCh := &sequenceMockJudgeChannel{responses: []string{string(resp1), string(resp2)}}
	rolloutCalls := 0
	baseHarness, _ := filepath.Abs(filepath.Join("..", "..", "..", "harnesses", "cine-base"))

	results, err := RunWorkBatch(ctx, []WorkIssue{
		{
			ID:        "fix-clamp",
			Domain:    "fx-math",
			Repo:      repo,
			Prompt:    "Clamp v into [0, hi].",
			RunVerify: true,
		},
	}, WorkOptions{
		Mode:            "fast",
		Workers:         1,
		RunsRoot:        filepath.Join(t.TempDir(), "work"),
		BaseHarness:     baseHarness,
		GoProxyOff:      true,
		RequireVerified: true,
		MaxFixPasses:    1,
		LLMJudge: &LLMJudgeOptions{
			Channel:   judgeCh,
			Model:     "gemini-4-neon-medium",
			FailFirst: true,
			Gate:      LLMJudgeGateFailFirstBlocking,
		},
		RolloutHook: func(_ context.Context, iss WorkIssue, _, _, runDir string) (agy.RolloutResult, error) {
			rolloutCalls++
			if err := os.MkdirAll(runDir, 0o755); err != nil {
				return agy.RolloutResult{}, err
			}
			pPath := filepath.Join(runDir, "patch.diff")
			body := buggyPatch
			if rolloutCalls >= 2 {
				if !strings.Contains(iss.Prompt, "TestJudgeAdversarialNeg") {
					t.Errorf("expected fix prompt to contain failing adversarial test, got:\n%s", iss.Prompt)
				}
				body = fixedPatch
			}
			if err := os.WriteFile(pPath, []byte(body), 0o644); err != nil {
				return agy.RolloutResult{}, err
			}
			return agy.RolloutResult{OK: true, PatchPath: pPath, HasChanges: true}, nil
		},
	})
	if err != nil {
		t.Fatalf("RunWorkBatch: %v", err)
	}
	if len(results) != 1 || !results[0].OK || results[0].Verified == nil || !*results[0].Verified {
		t.Fatalf("expected verified OK after bounded fix pass, got %+v", results)
	}
	if results[0].FixPasses != 1 || rolloutCalls != 2 || len(judgeCh.Calls()) != 2 {
		t.Fatalf("FixPasses=%d rolloutCalls=%d judgeCalls=%d, want 1, 2, 2", results[0].FixPasses, rolloutCalls, len(judgeCh.Calls()))
	}
}
func TestJudgeMissionMentionsImpactContext(t *testing.T) {
	m := buildLLMJudgeMission("t1", "d", false, 3)
	if !strings.Contains(m, "context/impact.md") {
		t.Fatal("judge mission must reference context/impact.md")
	}
}

type inspectCtxJudgeChannel struct {
	response   string
	sawImpact  bool
	impactText string
}

func (m *inspectCtxJudgeChannel) Call(_ context.Context, req proposer.CallRequest) (proposer.Reply, error) {
	raw, err := os.ReadFile(filepath.Join(req.ContextDir, "impact.md"))
	if err == nil {
		m.sawImpact = true
		m.impactText = string(raw)
	}
	return proposer.Reply{Label: req.Label, Text: m.response, OK: true, WallS: 0.05}, nil
}

func (m *inspectCtxJudgeChannel) Calls() []proposer.Reply { return nil }

func TestJudgePatchWithLLMStagesImpactFileWhenPresent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	bundlePath, patchBytes := makeMathBundleForJudgeTest(t)
	passJSON, _ := json.Marshal(map[string]any{
		"verdict": "pass",
		"axes": map[string]any{
			"spec_completeness":     map[string]any{"status": "pass", "summary": "ok"},
			"concurrency_shutdown":  map[string]any{"status": "pass", "summary": "ok"},
			"security_input_bounds": map[string]any{"status": "pass", "summary": "ok"},
			"test_edge_coverage":    map[string]any{"status": "pass", "summary": "ok"},
		},
		"findings": []any{},
	})

	chWith := &inspectCtxJudgeChannel{response: string(passJSON)}
	if _, err := JudgePatchWithLLM(ctx, ResolvedTask{
		TaskSpec:  TaskSpec{ID: "calc-1", Domain: "math"},
		AbsBundle: bundlePath,
	}, patchBytes, nil, LLMJudgeOptions{
		Channel:    chWith,
		GoProxyOff: true,
		Impact: func(ictx context.Context, _ []byte) string {
			if _, ok := ictx.Deadline(); !ok {
				t.Error("expected bounded deadline on Impact context")
			}
			return "# Dependents\n- `Clamp` ← Caller (calc_user.go:10)"
		},
	}); err != nil {
		t.Fatalf("JudgePatchWithLLM with impact: %v", err)
	}
	if !chWith.sawImpact || !strings.Contains(chWith.impactText, "Caller (calc_user.go:10)") {
		t.Fatalf("expected staged impact.md, saw=%v text=%q", chWith.sawImpact, chWith.impactText)
	}

	chEmpty := &inspectCtxJudgeChannel{response: string(passJSON)}
	if _, err := JudgePatchWithLLM(ctx, ResolvedTask{
		TaskSpec:  TaskSpec{ID: "calc-2", Domain: "math"},
		AbsBundle: bundlePath,
	}, patchBytes, nil, LLMJudgeOptions{
		Channel:    chEmpty,
		GoProxyOff: true,
		Impact:     func(context.Context, []byte) string { return "   " },
	}); err != nil {
		t.Fatalf("JudgePatchWithLLM empty impact: %v", err)
	}
	if chEmpty.sawImpact {
		t.Fatal("impact.md must not be staged when Impact returns empty text")
	}
}
