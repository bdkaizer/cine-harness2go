package godev

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/core/proposer"
	"github.com/bdkaizer/cine-harness2go/internal/procx"
	"github.com/bdkaizer/cine-harness2go/internal/substrate/agy"
)

// LLMJudgeGate modes control when Layer 3 findings fail delivery/landing gates.
const (
	LLMJudgeGateAdvisory          = "advisory"
	LLMJudgeGateFailFirstBlocking = "fail_first_blocking"
	LLMJudgeGateAllBlocking       = "all_blocking"
)

// DefaultLLMJudgeContextBytes caps staged changed-file context sent to Layer 3 judge.
const DefaultLLMJudgeContextBytes = 120 * 1024

var (
	rxAdvTestName = regexp.MustCompile(`^TestJudgeAdversarial[A-Za-z0-9_]{1,80}$`)
	rxAdvSlug     = regexp.MustCompile(`[^a-zA-Z0-9_]+`)
)

// AxisAssessment captures one rubric axis verdict and rationale.
type AxisAssessment struct {
	Status  string `json:"status"` // "pass" | "minor" | "blocking"
	Summary string `json:"summary"`
}

// RubricFinding captures one structured, file:line-grounded defect from Layer 3.
type RubricFinding struct {
	ID           string `json:"id"`
	Axis         string `json:"axis"`     // "spec_completeness" | "concurrency_shutdown" | "security_input_bounds" | "test_edge_coverage"
	Severity     string `json:"severity"` // "blocking" | "minor"
	File         string `json:"file"`
	Line         int    `json:"line"`
	ReqRef       string `json:"req_ref,omitempty"`
	Title        string `json:"title"`
	Detail       string `json:"detail"`
	SuggestedFix string `json:"suggested_fix,omitempty"`
}

// AdversarialTestSpec is a targeted -race test proposed by the Layer 3 judge.
type AdversarialTestSpec struct {
	FindingID  string `json:"finding_id"`
	PackageDir string `json:"package_dir"`
	Filename   string `json:"filename"`
	TestName   string `json:"test_name"`
	Code       string `json:"code"`
}

// FailFirstTestResult records the objective isolated execution result of one judge test.
type FailFirstTestResult struct {
	FindingID   string  `json:"finding_id"`
	PackageDir  string  `json:"package_dir"`
	Filename    string  `json:"filename"`
	TestName    string  `json:"test_name"`
	Status      string  `json:"status"` // "failed_repro" | "passed_no_repro" | "compile_error" | "timeout"
	DurationSec float64 `json:"duration_sec"`
	Code        string  `json:"code,omitempty"`
	Output      string  `json:"output,omitempty"`
}

// LLMJudgeReport captures the complete Layer 3 rubric + optional fail-first verdict.
type LLMJudgeReport struct {
	Model           string                    `json:"model,omitempty"`
	Mode            string                    `json:"mode"` // "rubric" | "fail_first"
	Verdict         string                    `json:"verdict"`
	Axes            map[string]AxisAssessment `json:"axes,omitempty"`
	Findings        []RubricFinding           `json:"findings,omitempty"`
	FailFirst       []FailFirstTestResult     `json:"fail_first,omitempty"`
	BlockingCount   int                       `json:"blocking_count"`
	MinorCount      int                       `json:"minor_count"`
	FailFirstRepros int                       `json:"fail_first_repros"`
	PassedNoRepro   int                       `json:"passed_no_repro"`
	CompileErrors   int                       `json:"compile_errors"`
	Cached          bool                      `json:"cached,omitempty"`
	CostUSD         float64                   `json:"cost_usd,omitempty"`
	WallSec         float64                   `json:"wall_sec,omitempty"`
	Error           string                    `json:"error,omitempty"`
}

// LLMJudgeOptions configures Layer 3 adversarial judging for one candidate patch.
type LLMJudgeOptions struct {
	Channel             proposer.Channel
	Model               string
	FailFirst           bool
	MaxAdversarialTests int
	TimeoutSec          int
	GoProxyOff          bool
	MaxContextBytes     int
	Gate                string
	// Impact, when set, returns a compact Markdown list of dependents of the
	// patch's changed symbols (see internal/preflight.JudgeContext); it is
	// staged as context/impact.md under a bounded 30s timeout. Answer-free: it
	// describes code structure only, never grades. Callers must only wire
	// Impact against a live HEAD graph for mainline/GemVM work — never for
	// historical replay benchmarks where HEAD may already contain the reference
	// solution.
	Impact func(ctx context.Context, patch []byte) string
}

type rawLLMJudgePayload struct {
	Verdict          string                    `json:"verdict"`
	Axes             map[string]AxisAssessment `json:"axes"`
	Findings         []RubricFinding           `json:"findings"`
	AdversarialTests []AdversarialTestSpec     `json:"adversarial_tests,omitempty"`
}

// JudgePatchWithLLM evaluates a candidate patch against the task prompt in a fresh
// isolated proposer.Channel session using a strict 4-axis JSON Schema rubric and
// (when opts.FailFirst is true) executes 1..N judge-authored -race tests against a
// clean patched checkout to confirm defects objectively.
func JudgePatchWithLLM(
	ctx context.Context,
	task ResolvedTask,
	patchBytes []byte,
	staticRep *StaticAuditReport,
	opts LLMJudgeOptions,
) (LLMJudgeReport, error) {
	mode := "rubric"
	if opts.FailFirst {
		mode = "fail_first"
	}
	rep := LLMJudgeReport{
		Model: opts.Model,
		Mode:  mode,
		Axes:  make(map[string]AxisAssessment),
	}
	if opts.Channel == nil {
		rep.Verdict = "error"
		rep.Error = "llm judge channel is nil"
		return rep, errors.New("godev llm judge: channel is required")
	}

	maxTests := opts.MaxAdversarialTests
	if maxTests <= 0 {
		maxTests = 3
	}
	if maxTests > 10 {
		maxTests = 10
	}
	timeoutSec := opts.TimeoutSec
	if timeoutSec <= 0 {
		if opts.FailFirst {
			timeoutSec = 600
		} else {
			timeoutSec = 420
		}
	}
	maxCtxBytes := opts.MaxContextBytes
	if maxCtxBytes <= 0 {
		maxCtxBytes = DefaultLLMJudgeContextBytes
	}

	// Unpack clean bundle and apply candidate patch so we can stage changed files and run fail-first tests.
	workDir, err := os.MkdirTemp("", "harness2-llmjudge-work-")
	if err != nil {
		return rep, err
	}
	defer func() { _ = os.RemoveAll(workDir) }()

	if _, err := agy.UnpackBundle(ctx, task.AbsBundle, task.BundleRef, workDir); err != nil {
		rep.Verdict = "error"
		rep.Error = fmt.Sprintf("unpack bundle: %v", err)
		return rep, err
	}
	if len(strings.TrimSpace(string(patchBytes))) > 0 {
		applyPath := filepath.Join(workDir, ".harness2_judge.patch")
		if err := os.WriteFile(applyPath, patchBytes, 0o600); err != nil {
			return rep, err
		}
		res, aErr := procx.Run(ctx, procx.Spec{
			Bin:     "git",
			Args:    []string{"apply", "--whitespace=nowarn", applyPath},
			Dir:     workDir,
			Timeout: 30 * time.Second,
		})
		_ = os.Remove(applyPath)
		if aErr != nil || res.ExitCode != 0 {
			rep.Verdict = "error"
			rep.Error = fmt.Sprintf("git apply failed: %s", strings.TrimSpace(res.Stderr))
			return rep, errors.New(rep.Error)
		}
	}

	// Stage bounded read-only context/ directory for the fresh judge session.
	ctxDir, err := os.MkdirTemp("", "harness2-llmjudge-ctx-")
	if err != nil {
		return rep, err
	}
	defer func() { _ = os.RemoveAll(ctxDir) }()

	promptText := strings.TrimSpace(task.ResolvedText)
	if promptText == "" {
		promptText = strings.TrimSpace(task.Prompt)
	}
	if promptText == "" {
		promptText = fmt.Sprintf("Audit patch for task %s (domain %s) for Go correctness, concurrency, security, and edge-case defects.", task.ID, task.Domain)
	}
	_ = os.WriteFile(filepath.Join(ctxDir, "task_prompt.md"), []byte(promptText+"\n"), 0o644)

	clippedPatch := patchBytes
	if len(clippedPatch) > maxCtxBytes/2 {
		clippedPatch = append(slices.Clone(clippedPatch[:maxCtxBytes/2]), []byte("\n... (patch truncated for judge context budget)\n")...)
	}
	_ = os.WriteFile(filepath.Join(ctxDir, "patch.diff"), clippedPatch, 0o644)
	if opts.Impact != nil {
		ictx, icancel := context.WithTimeout(ctx, 30*time.Second)
		impact := strings.TrimSpace(opts.Impact(ictx, patchBytes))
		icancel()
		if impact != "" {
			if len(impact) > 8<<10 {
				cut := 8 << 10
				for cut > 0 && impact[cut]&0xC0 == 0x80 {
					cut--
				}
				impact = impact[:cut]
			}
			_ = os.WriteFile(filepath.Join(ctxDir, "impact.md"), []byte(impact+"\n"), 0o644)
		}
	}

	if staticRep != nil {
		if sb, mErr := json.MarshalIndent(staticRep, "", "  "); mErr == nil {
			_ = os.WriteFile(filepath.Join(ctxDir, "static_audit.json"), append(sb, '\n'), 0o644)
		}
	}

	stageChangedFilesForJudge(workDir, patchBytes, filepath.Join(ctxDir, "changed"), maxCtxBytes)

	label := fmt.Sprintf("judge-%s-%s", sanitizeLabelToken(task.ID), mode)
	reply, callErr := opts.Channel.Call(ctx, proposer.CallRequest{
		Label:      label,
		Mission:    buildLLMJudgeMission(task.ID, task.Domain, opts.FailFirst, maxTests),
		ContextDir: ctxDir,
		TimeoutSec: timeoutSec,
		JSONSchema: llmJudgeJSONSchema(opts.FailFirst, maxTests),
	})
	rep.Cached = reply.Cached
	rep.CostUSD = reply.CostUSD
	rep.WallSec = reply.WallS
	if callErr != nil || !reply.OK {
		rep.Verdict = "error"
		if callErr != nil {
			rep.Error = callErr.Error()
		} else {
			rep.Error = reply.Error
		}
		return rep, fmt.Errorf("godev llm judge %s: %s", task.ID, rep.Error)
	}

	payload, parseErr := parseLLMJudgeResponse(reply.Text)
	if parseErr != nil {
		rep.Verdict = "error"
		rep.Error = parseErr.Error()
		return rep, parseErr
	}

	rep.Axes = payload.Axes
	rep.Findings = normalizeRubricFindings(payload.Findings)

	// Fail-first execution of judge-written adversarial -race tests.
	if opts.FailFirst && len(payload.AdversarialTests) > 0 {
		tests := payload.AdversarialTests
		if len(tests) > maxTests {
			tests = tests[:maxTests]
		}
		auxDir, mkErr := os.MkdirTemp("", "harness2-llmjudge-aux-")
		if mkErr != nil {
			return rep, mkErr
		}
		defer func() { _ = os.RemoveAll(auxDir) }()

		ffResults := RunFailFirstTests(ctx, workDir, auxDir, tests, opts.GoProxyOff)
		rep.FailFirst = ffResults

		// Reconcile rubric findings against objective fail-first outcomes:
		// if a finding's adversarial test compiled and PASSED (no defect reproduced),
		// downgrade that finding from blocking -> minor unless another test reproduced it.
		reproByID := make(map[string]bool)
		passedByID := make(map[string]bool)
		for _, r := range ffResults {
			switch r.Status {
			case "failed_repro":
				rep.FailFirstRepros++
				if r.FindingID != "" {
					reproByID[r.FindingID] = true
				}
			case "passed_no_repro":
				rep.PassedNoRepro++
				if r.FindingID != "" {
					passedByID[r.FindingID] = true
				}
			case "compile_error", "timeout":
				rep.CompileErrors++
			}
		}
		for i := range rep.Findings {
			fid := rep.Findings[i].ID
			if rep.Findings[i].Severity == "blocking" && passedByID[fid] && !reproByID[fid] {
				rep.Findings[i].Severity = "minor"
				rep.Findings[i].Detail += " [fail-first test passed without reproducing defect; downgraded from blocking]"
			}
		}
	}

	for _, f := range rep.Findings {
		if f.Severity == "blocking" {
			rep.BlockingCount++
		} else {
			rep.MinorCount++
		}
	}
	rep.Verdict = computeLLMJudgeVerdict(payload.Verdict, rep.BlockingCount, rep.MinorCount, rep.FailFirstRepros)
	return rep, nil
}

// RunFailFirstTests executes judge-authored adversarial Go tests against a patched
// checkout in workDir using `go test -json -race -count=1 -timeout 60s`.
// Compile errors in judge-authored tests are recorded as `compile_error` (never defects).
func RunFailFirstTests(
	ctx context.Context,
	workDir, auxDir string,
	specs []AdversarialTestSpec,
	goProxyOff bool,
) []FailFirstTestResult {
	env := verifyEnv(goProxyOff, auxDir)
	env = append(env, "GOWORK=off", "BASH_ENV=")
	results := make([]FailFirstTestResult, 0, len(specs))

	for idx, sp := range specs {
		t0 := time.Now()
		res := FailFirstTestResult{
			FindingID:  strings.TrimSpace(sp.FindingID),
			PackageDir: filepath.ToSlash(filepath.Clean(strings.TrimSpace(sp.PackageDir))),
			Filename:   strings.TrimSpace(sp.Filename),
			TestName:   strings.TrimSpace(sp.TestName),
			Code:       sp.Code,
		}
		if res.PackageDir == "" {
			res.PackageDir = "."
		}

		// Validate package path stays strictly inside workDir.
		if filepath.IsAbs(res.PackageDir) || res.PackageDir == ".." || strings.HasPrefix(res.PackageDir, "../") {
			res.Status = "compile_error"
			res.Output = fmt.Sprintf("invalid package_dir %q (must be relative inside repo)", sp.PackageDir)
			res.DurationSec = time.Since(t0).Seconds()
			results = append(results, res)
			continue
		}
		pkgAbs := filepath.Join(workDir, filepath.FromSlash(res.PackageDir))
		if st, err := os.Stat(pkgAbs); err != nil || !st.IsDir() {
			res.Status = "compile_error"
			res.Output = fmt.Sprintf("package_dir %q does not exist in patched repo", res.PackageDir)
			res.DurationSec = time.Since(t0).Seconds()
			results = append(results, res)
			continue
		}
		if !rxAdvTestName.MatchString(res.TestName) {
			res.Status = "compile_error"
			res.Output = fmt.Sprintf("invalid test_name %q (must match ^TestJudgeAdversarial[A-Za-z0-9_]+$)", res.TestName)
			res.DurationSec = time.Since(t0).Seconds()
			results = append(results, res)
			continue
		}
		if !strings.Contains(sp.Code, "func "+res.TestName+"(") {
			res.Status = "compile_error"
			res.Output = fmt.Sprintf("test code does not declare func %s(", res.TestName)
			res.DurationSec = time.Since(t0).Seconds()
			results = append(results, res)
			continue
		}

		// Safe unique filename that never collides with existing repo files.
		slug := rxAdvSlug.ReplaceAllString(strings.ToLower(res.TestName), "_")
		safeName := fmt.Sprintf("adversarial_judge_%02d_%s_test.go", idx+1, slug)
		res.Filename = safeName
		testPath := filepath.Join(pkgAbs, safeName)
		if _, exists := os.Stat(testPath); exists == nil {
			res.Status = "compile_error"
			res.Output = fmt.Sprintf("refusing to overwrite existing test file %s", safeName)
			res.DurationSec = time.Since(t0).Seconds()
			results = append(results, res)
			continue
		}

		if err := os.WriteFile(testPath, []byte(sp.Code), 0o644); err != nil {
			res.Status = "compile_error"
			res.Output = fmt.Sprintf("write test file: %v", err)
			res.DurationSec = time.Since(t0).Seconds()
			results = append(results, res)
			continue
		}

		pkgArg := "./" + res.PackageDir
		if res.PackageDir == "." {
			pkgArg = "."
		}
		runRes, _ := procx.Run(ctx, procx.Spec{
			Bin:     "go",
			Args:    []string{"test", "-json", "-race", "-count=1", "-timeout", "60s", "-run", "^" + res.TestName + "$", pkgArg},
			Dir:     workDir,
			Env:     env,
			Timeout: 75 * time.Second,
		})
		_ = os.Remove(testPath)

		res.DurationSec = time.Since(t0).Seconds()
		passed, total, failedNames, buildFailures := parseGoTestJSON(runRes.Stdout)
		combinedOut := tailText(strings.TrimSpace(runRes.Stdout+"\n"+runRes.Stderr), 3000)

		switch {
		case runRes.TimedOut:
			res.Status = "timeout"
			res.Output = combinedOut
		case len(buildFailures) > 0 || (total == 0 && runRes.ExitCode != 0 && !strings.Contains(combinedOut, "DATA RACE") && !strings.Contains(combinedOut, "panic:")):
			// Judge-authored test failed to compile -> discard cleanly, never count as patch defect.
			res.Status = "compile_error"
			res.Output = combinedOut
		case len(failedNames) > 0 || runRes.ExitCode != 0:
			res.Status = "failed_repro"
			res.Output = extractFailFirstSummary(runRes.Stdout, runRes.Stderr)
		case passed > 0 && runRes.ExitCode == 0:
			res.Status = "passed_no_repro"
			res.Output = fmt.Sprintf("%s passed (%d/%d); hypothesis not reproduced", res.TestName, passed, total)
		default:
			res.Status = "compile_error"
			res.Output = "no test executed: " + combinedOut
		}
		results = append(results, res)
	}
	return results
}

// AttachLLMJudgeToScore merges Layer 3 LLMJudgeReport fields into a VerifyPatch score map.
func AttachLLMJudgeToScore(score map[string]any, rep LLMJudgeReport, gate string) {
	if score == nil {
		return
	}
	normGate := strings.ToLower(strings.TrimSpace(gate))
	if normGate == "" {
		normGate = LLMJudgeGateFailFirstBlocking
	}
	score["llm_judge"] = rep
	score["llm_judge_model"] = rep.Model
	score["llm_judge_mode"] = rep.Mode
	score["llm_judge_verdict"] = rep.Verdict
	score["llm_blocking"] = rep.BlockingCount
	score["llm_minor"] = rep.MinorCount
	score["fail_first_repros"] = rep.FailFirstRepros
	score["llm_judge_gate"] = normGate
	score["llm_judge_ok"] = llmJudgeReportPassesGate(rep, normGate)
}

// IsVerifyGatePassing evaluates whether a combined Layer 1 + Layer 2 + Layer 3 score map
// passes all configured verification gates.
func IsVerifyGatePassing(score map[string]any, staticMode, llmGate string) bool {
	if !isVerifyScorePassing(score) {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(staticMode), StaticAuditModeBlocking) {
		if sb, ok := intFromScoreAny(score["static_blocking"]); ok && sb > 0 {
			return false
		}
	}
	if _, hasLLM := score["llm_judge_verdict"]; hasLLM {
		gate := strings.ToLower(strings.TrimSpace(llmGate))
		if gate == "" {
			if g, ok := score["llm_judge_gate"].(string); ok && g != "" {
				gate = strings.ToLower(strings.TrimSpace(g))
			} else {
				gate = LLMJudgeGateFailFirstBlocking
			}
		}
		verdict, _ := score["llm_judge_verdict"].(string)
		switch gate {
		case LLMJudgeGateAdvisory:
			// Never blocks.
		case LLMJudgeGateAllBlocking:
			if strings.EqualFold(strings.TrimSpace(verdict), "error") {
				return false
			}
			if ff, ok := intFromScoreAny(score["fail_first_repros"]); ok && ff > 0 {
				return false
			}
			if lb, ok := intFromScoreAny(score["llm_blocking"]); ok && lb > 0 {
				return false
			}
		default: // fail_first_blocking
			if strings.EqualFold(strings.TrimSpace(verdict), "error") {
				return false
			}
			if ff, ok := intFromScoreAny(score["fail_first_repros"]); ok && ff > 0 {
				return false
			}
		}
	}
	return true
}

func llmJudgeReportPassesGate(rep LLMJudgeReport, gate string) bool {
	switch gate {
	case LLMJudgeGateAdvisory:
		return true
	case LLMJudgeGateAllBlocking:
		return rep.Verdict != "error" && rep.FailFirstRepros == 0 && rep.BlockingCount == 0
	default: // fail_first_blocking
		return rep.Verdict != "error" && rep.FailFirstRepros == 0
	}
}

func intFromScoreAny(v any) (int, bool) {
	switch x := v.(type) {
	case int:
		return x, true
	case int64:
		return int(x), true
	case float64:
		return int(x), true
	default:
		return 0, false
	}
}

func stageChangedFilesForJudge(workDir string, patchBytes []byte, outDir string, budget int) {
	stats := ComputePatchStats(patchBytes)
	if len(stats.ChangedFiles) == 0 {
		return
	}
	// Prioritize non-test Go production files first, then test files, then other text files.
	var prod, tests, other []string
	for _, rel := range stats.ChangedFiles {
		switch {
		case strings.HasSuffix(rel, "_test.go"):
			tests = append(tests, rel)
		case strings.HasSuffix(rel, ".go"):
			prod = append(prod, rel)
		default:
			other = append(other, rel)
		}
	}
	ordered := append(append(prod, tests...), other...)
	remaining := budget
	for _, rel := range ordered {
		if remaining <= 0 {
			break
		}
		clean := filepath.ToSlash(filepath.Clean(rel))
		if strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(workDir, filepath.FromSlash(clean)))
		if err != nil {
			continue
		}
		if len(raw) > remaining {
			raw = append(slices.Clone(raw[:remaining]), []byte("\n// ... truncated to judge context budget\n")...)
		}
		dst := filepath.Join(outDir, filepath.FromSlash(clean))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			continue
		}
		_ = os.WriteFile(dst, raw, 0o644)
		remaining -= len(raw)
	}
}

func buildLLMJudgeMission(taskID, domain string, failFirst bool, maxTests int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are an independent adversarial Go code reviewer judging candidate patch for task `%s` (domain `%s`).\n\n", taskID, domain)
	b.WriteString("Inspect:\n")
	b.WriteString("- `context/task_prompt.md` (authoritative requirements)\n")
	b.WriteString("- `context/patch.diff` (candidate diff)\n")
	b.WriteString("- `context/changed/` (full post-patch file contents)\n")
	b.WriteString("- `context/static_audit.json` (deterministic Layer 2 AST advisories, if present)\n")
	b.WriteString("- `context/impact.md` (callers/dependents of changed symbols from the code graph, if present; verify each still honours the changed contract)\n\n")
	b.WriteString("Evaluate STRICTLY along 4 axes (do NOT invent unrequested features or nitpick style):\n")
	b.WriteString("1. `spec_completeness`: Every explicit requirement, exported API signature, error sentinel, state transition, and edge case in `task_prompt.md`.\n")
	b.WriteString("2. `concurrency_shutdown`: Data races, lock ordering, channel close/leak hazards, shutdown joins, asymmetric debounce/recovery state machines, dual-source cache freshness.\n")
	b.WriteString("3. `security_input_bounds`: Integer narrowing overflows (`int -> int32/uint*`), Unicode C0+DEL+C1 control-char sanitization, path/URL/header/body bounds, deep-clone mutation isolation, functional option callback overwrites.\n")
	b.WriteString("4. `test_edge_coverage`: Whether tests actually assert computed values, error sentinels, negative/boundary cases, and concurrency races rather than trivial smoke checks.\n\n")
	b.WriteString("Strict Grounding Rules:\n")
	b.WriteString("- Every `blocking` finding MUST cite an exact `file` and 1-based `line` from `context/changed/` and quote the violated requirement or Go safety invariant.\n")
	b.WriteString("- Verify upstream validation and design intent before flagging a defect; do NOT report unreachable branches or deliberate fire-and-forget contracts.\n")
	b.WriteString("- If the patch is clean, return `verdict: \"pass\"` and empty `findings: []`.\n")
	if failFirst {
		fmt.Fprintf(&b, "\nFail-First Adversarial Tests (`adversarial_tests`, max %d):\n", maxTests)
		b.WriteString("- For each `blocking` finding you are confident is a real defect, write ONE self-contained Go `-race` test that FAILS on the current patched code and would PASS once fixed.\n")
		b.WriteString("- Each test MUST use `package <exact_pkg>` (matching the target package), declare `func TestJudgeAdversarial<Name>(t *testing.T)`, use only Go stdlib + imports already present in the package/module, and never access network or live hardware.\n")
		b.WriteString("- Keep each test focused, deterministic, and fast (<2s).\n")
	}
	b.WriteString("\nReturn ONLY a single JSON object matching the required JSON Schema.\n")
	return b.String()
}

func llmJudgeJSONSchema(failFirst bool, maxTests int) map[string]any {
	axisSchema := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"status", "summary"},
		"properties": map[string]any{
			"status":  map[string]any{"type": "string", "enum": []string{"pass", "minor", "blocking"}},
			"summary": map[string]any{"type": "string"},
		},
	}
	findingSchema := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"id", "axis", "severity", "file", "line", "title", "detail"},
		"properties": map[string]any{
			"id":            map[string]any{"type": "string"},
			"axis":          map[string]any{"type": "string", "enum": []string{"spec_completeness", "concurrency_shutdown", "security_input_bounds", "test_edge_coverage"}},
			"severity":      map[string]any{"type": "string", "enum": []string{"blocking", "minor"}},
			"file":          map[string]any{"type": "string"},
			"line":          map[string]any{"type": "integer", "minimum": 0},
			"req_ref":       map[string]any{"type": "string"},
			"title":         map[string]any{"type": "string"},
			"detail":        map[string]any{"type": "string"},
			"suggested_fix": map[string]any{"type": "string"},
		},
	}
	props := map[string]any{
		"verdict": map[string]any{"type": "string", "enum": []string{"pass", "minor_issues", "fail"}},
		"axes": map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"required":             []string{"spec_completeness", "concurrency_shutdown", "security_input_bounds", "test_edge_coverage"},
			"properties": map[string]any{
				"spec_completeness":     axisSchema,
				"concurrency_shutdown":  axisSchema,
				"security_input_bounds": axisSchema,
				"test_edge_coverage":    axisSchema,
			},
		},
		"findings": map[string]any{
			"type":  "array",
			"items": findingSchema,
		},
	}
	required := []string{"verdict", "axes", "findings"}
	if failFirst {
		props["adversarial_tests"] = map[string]any{
			"type":     "array",
			"maxItems": maxTests,
			"items": map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"required":             []string{"finding_id", "package_dir", "filename", "test_name", "code"},
				"properties": map[string]any{
					"finding_id":  map[string]any{"type": "string"},
					"package_dir": map[string]any{"type": "string"},
					"filename":    map[string]any{"type": "string"},
					"test_name":   map[string]any{"type": "string"},
					"code":        map[string]any{"type": "string"},
				},
			},
		}
	}
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             required,
		"properties":           props,
	}
}

func parseLLMJudgeResponse(text string) (rawLLMJudgePayload, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return rawLLMJudgePayload{}, errors.New("empty llm judge response")
	}
	var p rawLLMJudgePayload
	if err := json.Unmarshal([]byte(trimmed), &p); err == nil {
		return p, nil
	}
	// Fallback: extract first fenced ```json ... ``` or outermost `{ ... }`.
	if start := strings.Index(trimmed, "{"); start >= 0 {
		if end := strings.LastIndex(trimmed, "}"); end > start {
			if err := json.Unmarshal([]byte(trimmed[start:end+1]), &p); err == nil {
				return p, nil
			}
		}
	}
	return rawLLMJudgePayload{}, fmt.Errorf("failed to decode llm judge JSON payload: %s", tailText(trimmed, 300))
}

func normalizeRubricFindings(in []RubricFinding) []RubricFinding {
	out := make([]RubricFinding, 0, len(in))
	for i, f := range in {
		if strings.TrimSpace(f.ID) == "" {
			f.ID = fmt.Sprintf("JF-%02d", i+1)
		}
		sev := strings.ToLower(strings.TrimSpace(f.Severity))
		if sev != "blocking" {
			sev = "minor"
		}
		f.Severity = sev
		f.File = filepath.ToSlash(strings.TrimSpace(f.File))
		out = append(out, f)
	}
	return out
}

func computeLLMJudgeVerdict(rawVerdict string, blocking, minor, failFirstRepros int) string {
	if failFirstRepros > 0 || blocking > 0 {
		return "fail"
	}
	if minor > 0 {
		return "minor_issues"
	}
	switch strings.ToLower(strings.TrimSpace(rawVerdict)) {
	case "pass", "minor_issues", "fail":
		return strings.ToLower(strings.TrimSpace(rawVerdict))
	default:
		return "pass"
	}
}

func extractFailFirstSummary(stdout, stderr string) string {
	var lines []string
	for _, raw := range strings.Split(stdout, "\n") {
		ln := strings.TrimSpace(raw)
		if ln == "" || ln[0] != '{' {
			continue
		}
		var ev struct {
			Action string `json:"Action"`
			Output string `json:"Output"`
		}
		if json.Unmarshal([]byte(ln), &ev) == nil && ev.Action == "output" && strings.TrimSpace(ev.Output) != "" {
			lines = append(lines, strings.TrimRight(ev.Output, "\r\n"))
		}
	}
	if len(lines) == 0 {
		return tailText(strings.TrimSpace(stdout+"\n"+stderr), 2500)
	}
	return tailText(strings.Join(lines, "\n"), 2500)
}

func sanitizeLabelToken(s string) string {
	t := rxAdvSlug.ReplaceAllString(strings.TrimSpace(s), "-")
	t = strings.Trim(t, "-")
	if t == "" {
		return "task"
	}
	if len(t) > 40 {
		t = t[:40]
	}
	return t
}
