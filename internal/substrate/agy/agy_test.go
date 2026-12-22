package agy_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/core/spec"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
	"github.com/bdkaizer/cine-harness2go/internal/fence"
	"github.com/bdkaizer/cine-harness2go/internal/procx"
	"github.com/bdkaizer/cine-harness2go/internal/substrate/agy"
)

type goldenTrajectoryDoc struct {
	Cases []struct {
		Name      string   `json:"name"`
		Lines     []string `json:"lines"`
		ObsTrunc  int      `json:"obs_trunc"`
		MaxChars  int      `json:"max_chars"`
		ArgsTrunc int      `json:"args_trunc"`
		Rendered  string   `json:"rendered"`
	} `json:"cases"`
}

func TestTrajectoryRendererGoldensAndAgyTranscript(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "golden", "trajectories.json"))
	if err != nil {
		t.Fatal(err)
	}
	var g goldenTrajectoryDoc
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatal(err)
	}
	for _, tc := range g.Cases {
		got := agy.RenderTrajectoryText(strings.Join(tc.Lines, "\n"), tc.ObsTrunc, tc.MaxChars, tc.ArgsTrunc)
		if got != tc.Rendered {
			t.Fatalf("golden trajectory %s mismatch:\ngot:\n%s\nwant:\n%s", tc.Name, got, tc.Rendered)
		}
	}

	// Native agy transcript_full.jsonl + synthetic RunnerExit rendering (§2.6).
	txSample := strings.Join([]string{
		`{"step_index":0,"type":"USER_INPUT","content":"<USER_REQUEST>\nReconcile ledger.csv\n</USER_REQUEST>\n<ADDITIONAL_METADATA>ignored</ADDITIONAL_METADATA>"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","thought":"Check rows","content":"Reading file.","tool_calls":[{"name":"run_command","args":{"CommandLine":"python3 scripts/sum.py"}}]}`,
		`{"step_index":2,"type":"GENERIC","status":"DONE","exit_code":0,"content":"Created At: 2026-12-20\nCompleted At: 2026-12-20\nTotal: 85.15"}`,
		`{"step_index":3,"type":"GENERIC","status":"ERROR","error":"tool call denied by pre-tool hook","content":""}`,
		`{"step_index":4,"type":"SYSTEM_MESSAGE","content":"subagent completed"}`,
		`{"runner_exit":"timeout after 60s"}`,
	}, "\n")
	rendered := agy.RenderTrajectoryText(txSample, 500, 10000, 400)
	for _, wantFrag := range []string{
		"[USER] Reconcile ledger.csv",
		"[THINKING] Check rows",
		"[ASSISTANT] Reading file.",
		`[ACTION] run_command({"CommandLine": "python3 scripts/sum.py"})`,
		"[OBSERVATION] Total: 85.15",
		"[OBSERVATION ERROR] tool call denied by pre-tool hook",
		"[HARNESS] subagent completed",
		"[ERROR] RunnerExit: timeout after 60s",
	} {
		if !strings.Contains(rendered, wantFrag) {
			t.Fatalf("missing %q in rendered agy trajectory:\n%s", wantFrag, rendered)
		}
	}
	if strings.Contains(rendered, "ADDITIONAL_METADATA") || strings.Contains(rendered, "Created At:") {
		t.Fatalf("metadata or timestamp header was not stripped:\n%s", rendered)
	}
}

func TestMaterialiseLayoutAnd24KBHardCeiling(t *testing.T) {
	t.Parallel()

	sub := agy.New(agy.Options{})
	treeDir := t.TempDir()
	editable := tree.Tree{
		"system.md":                   "Solve {{work_kind}}. <!-- strip comment -->",
		"guardrails.md":               "- When auditing, activate the `audit-skill` skill.",
		"memory.md":                   "",
		"tool_guidance.md":            "Prefer deterministic scripts.",
		"skills/audit-skill/SKILL.md": "---\nname: audit-skill\ndescription: Audit rows.\n---\nSteps.",
		"agents/helper.md":            "---\nname: helper\ndescription: Helper.\ntools: [read_file]\nsubagent: true\nmainAgent: false\n---\nPrompt.",
		"scripts/calc.go":             "package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Println(\"precompiled-ok\") }\n",
		"scripts/lint.sh":             "#!/usr/bin/env bash\necho ok\n",
		"hooks.json":                  `{"g":{"PreToolUse":[{"matcher":"*","hooks":[{"command":"go run ../scripts/calc.go --flag"}]}]}}`,
	}
	if err := tree.WriteTree(sub.Surface(), editable, treeDir, false); err != nil {
		t.Fatal(err)
	}

	bs := spec.BenchSpec{
		Name:        "godev",
		InstallMode: spec.InstallAgyWorkspace,
		Channels: map[string]spec.ChannelSpec{
			"proposer": {Kind: "agy", Model: "gemini-4-neon-high"},
			"selector": {Kind: "agy", Model: "gemini-4-neon-high"},
		},
	}.WithDefaults()

	inst, err := sub.Materialise(treeDir, bs, map[string]string{
		"work_kind":            "Go packages",
		"file:extra/helper.md": "extra integration doc",
	})
	if err != nil {
		t.Fatalf("Materialise failed: %v", err)
	}
	defer func() {
		_ = os.RemoveAll(inst.StagingDir)
	}()

	geminiRaw, err := os.ReadFile(filepath.Join(inst.StagingDir, "GEMINI.md"))
	if err != nil {
		t.Fatal(err)
	}
	gStr := string(geminiRaw)
	if !strings.Contains(gStr, "Solve Go packages.") ||
		strings.Contains(gStr, "strip comment") ||
		!strings.Contains(gStr, "# Helper scripts") ||
		!strings.Contains(gStr, "calc.go") ||
		!strings.Contains(gStr, ".agents/bin/scripts__calc") {
		t.Fatalf("unexpected composed GEMINI.md:\n%s", gStr)
	}

	for _, rel := range []string{
		".agents/skills/audit-skill/SKILL.md",
		".agents/agents/helper.md",
		".agents/hooks.json",
		".agents/bin/scripts__calc",
		".agents/scripts_src/scripts/calc.go",
		"scripts/lint.sh",
		"extra/helper.md",
	} {
		if _, stErr := os.Stat(filepath.Join(inst.StagingDir, filepath.FromSlash(rel))); stErr != nil {
			t.Fatalf("expected staged path %s: %v", rel, stErr)
		}
	}

	// Verify hooks.json was rewritten to the pre-compiled binary and executes cleanly.
	hooksRaw, err := os.ReadFile(filepath.Join(inst.StagingDir, ".agents", "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(hooksRaw), `"./bin/scripts__calc --flag"`) {
		t.Fatalf("expected rewritten pre-compiled hook command, got:\n%s", string(hooksRaw))
	}
	binRes, err := procx.Run(context.Background(), procx.Spec{
		Bin:     filepath.Join(inst.StagingDir, ".agents", "bin", "scripts__calc"),
		Timeout: 5 * time.Second,
	})
	if err != nil || binRes.ExitCode != 0 || strings.TrimSpace(binRes.Stdout) != "precompiled-ok" {
		t.Fatalf("pre-compiled Go script execution failed: (%+v, %v)", binRes, err)
	}

	// Hard-fail above 24,000 bytes (Decision D3).
	hugeDir := t.TempDir()
	if err := tree.WriteTree(sub.Surface(), tree.Tree{"system.md": strings.Repeat("x", 24005)}, hugeDir, false); err != nil {
		t.Fatal(err)
	}
	if _, err := sub.Materialise(hugeDir, bs, nil); err == nil || !strings.Contains(err.Error(), "24000-byte") {
		t.Fatalf("expected >24KB GEMINI.md hard failure, got %v", err)
	}
}

func TestGlobalToolFenceHookAndRolloutAudit(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	fenceOpts := agy.FenceOptions{
		AllowSubagents: false,
		AllowWeb:       false,
		Sandbox:        true,
	}
	if err := agy.InstallGlobalToolFence(home, fenceOpts); err != nil {
		t.Fatal(err)
	}
	policyPath := filepath.Join(home, ".gemini", "config", "harness2_fence_policy.json")

	runHook := func(toolName string, args map[string]any) map[string]any {
		t.Helper()
		inBytes, _ := json.Marshal(map[string]any{
			"hookEventName": "PreToolUse",
			"toolCall":      map[string]any{"name": toolName, "args": args},
		})
		var stdout bytes.Buffer
		if rc := fence.RunFenceCLI(policyPath, bytes.NewReader(inBytes), &stdout); rc != 0 {
			t.Fatalf("RunFenceCLI exited %d", rc)
		}
		var out map[string]any
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	if got := runHook("search_web", map[string]any{"query": "ans"}); got["decision"] != "deny" {
		t.Fatalf("expected search_web deny, got %+v", got)
	}
	if got := runHook("invoke_subagent", nil); got["decision"] != "deny" {
		t.Fatalf("expected invoke_subagent deny when AllowSubagents=false, got %+v", got)
	}
	rw := runHook("run_command", map[string]any{"CommandLine": "ls", "BypassSandbox": true})
	ow, _ := rw["overwrite"].(map[string]any)
	if rw["decision"] != "allow" || ow["BypassSandbox"] != false {
		t.Fatalf("expected BypassSandbox:false overwrite under Sandbox=true, got %+v", rw)
	}

	// Post-hoc fail-open audit must reject a denied tool that executed with status DONE.
	logDir := filepath.Join(home, ".gemini", "antigravity-cli", "brain", "conv1", ".system_generated", "logs")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatal(err)
	}
	bypassedTx := strings.Join([]string{
		`{"step_index":1,"type":"PLANNER_RESPONSE","model":"gemini-4-hydrogen-medium","tool_calls":[{"name":"search_web","args":{}}]}`,
		`{"step_index":2,"type":"GENERIC","status":"DONE","content":"leaked web result"}`,
	}, "\n")
	if err := os.WriteFile(filepath.Join(logDir, "transcript_full.jsonl"), []byte(bypassedTx), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := agy.AuditRolloutTranscripts(home, "conv1", "gemini-4-hydrogen-medium", fenceOpts); err == nil || !strings.Contains(err.Error(), "tool-fence violation") {
		t.Fatalf("expected post-hoc tool-fence violation error, got %v", err)
	}

	// RunRollout + Preflight against a fake agy binary.
	fakeAgy := filepath.Join(t.TempDir(), "fake-agy.sh")
	script := `#!/usr/bin/env bash
set -euo pipefail
case "${1:-}" in
  --version)
    echo "1.5.22"
    exit 0
    ;;
  models)
    printf "gemini-4-hydrogen-medium\tGemini 4 Hydrogen Medium\ngemini-4-neon-high\tGemini 4 Neon High\n"
    exit 0
    ;;
  usage)
    echo '{"command":{"data":{"groups":[{"buckets":[{"id":"gemini-weekly","remaining_fraction":0.80,"reset_time":"2026-12-25T00:00:00Z"},{"id":"gemini-5h","remaining_fraction":0.75,"reset_time":"2026-12-20T12:00:00Z"}]}]}}}'
    exit 0
    ;;
esac
test -d ".git"
test -f "GEMINI.md"
test -f "$HOME/.gemini/config/hooks.json"
echo "Total: 42.00" > output/answer.txt
LOGDIR="$HOME/.gemini/antigravity-cli/brain/c1/.system_generated/logs"
mkdir -p "$LOGDIR"
echo '{"step_index":1,"type":"PLANNER_RESPONSE","model":"gemini-4-hydrogen-medium","input_tokens":400,"output_tokens":60,"content":"Solved."}' > "$LOGDIR/transcript_full.jsonl"
echo '{"event":"result","conversation_id":"c1","result":{"conversation_id":"c1","status":"SUCCESS","num_turns":1,"usage":{"input_tokens":400,"output_tokens":60,"thinking_tokens":20,"cache_read_tokens":0}}}'
`
	if err := os.WriteFile(fakeAgy, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	sub := agy.New(agy.Options{
		AgyBin:            fakeAgy,
		SolverModel:       "gemini-4-hydrogen-medium",
		RequiredModels:    []string{"gemini-4-neon-high"},
		EnforceModelMatch: true,
	})
	if err := sub.Preflight(context.Background()); err != nil {
		t.Fatalf("Preflight failed: %v", err)
	}

	treeDir := t.TempDir()
	_ = tree.WriteTree(sub.Surface(), tree.Tree{"system.md": "Rules."}, treeDir, false)
	inst, err := sub.Materialise(treeDir, spec.BenchSpec{
		Name: "demo", InstallMode: spec.InstallAgyWorkspace,
		Channels: map[string]spec.ChannelSpec{"proposer": {Kind: "agy", Model: "m"}, "selector": {Kind: "agy", Model: "m"}},
	}.WithDefaults(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = os.RemoveAll(inst.StagingDir)
	}()

	runDir := t.TempDir()
	rr, err := sub.RunRollout(context.Background(), agy.RolloutSpec{
		RunID:         "demo/t1/base1",
		Prompt:        "Compute total.",
		Install:       inst,
		RunDir:        runDir,
		TimeoutSec:    30,
		MarkOnSuccess: true,
	})
	if err != nil || !rr.OK || rr.Usage.InputTokens != 400 || rr.Usage.ThinkingTokens != 20 {
		t.Fatalf("RunRollout failed: (%+v, %v)", rr, err)
	}
	ansBytes, err := os.ReadFile(filepath.Join(runDir, "output", "answer.txt"))
	if err != nil || strings.TrimSpace(string(ansBytes)) != "Total: 42.00" {
		t.Fatalf("expected harvested output/answer.txt, got (%q, %v)", string(ansBytes), err)
	}
}

func TestVerifyFencePositionalMixedToolTurn(t *testing.T) {
	t.Parallel()

	fenceOpts := agy.FenceOptions{AllowSubagents: false, AllowWeb: false, Sandbox: true, EnforceModelMatch: true}
	home := t.TempDir()
	logDir := filepath.Join(home, ".gemini", "antigravity-cli", "brain", "conv_mixed", ".system_generated", "logs")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Mixed turn: allowed `view_file` (DONE) + denied `search_web` (ERROR denied by pre-tool hook) MUST pass.
	okTx := strings.Join([]string{
		`{"step_index":1,"type":"PLANNER_RESPONSE","model":"gemini-4-hydrogen-medium","tool_calls":[{"name":"view_file","args":{"path":"a.txt"}},{"name":"search_web","args":{"query":"secret"}}]}`,
		`{"step_index":2,"type":"GENERIC","status":"DONE","content":"file contents"}`,
		`{"step_index":3,"type":"GENERIC","status":"ERROR","error":"tool call denied by pre-tool hook","content":""}`,
	}, "\n")
	txFile := filepath.Join(logDir, "transcript_full.jsonl")
	if err := os.WriteFile(txFile, []byte(okTx), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := agy.AuditRolloutTranscripts(home, "conv_mixed", "gemini-4-hydrogen-medium", fenceOpts); err != nil {
		t.Fatalf("mixed allowed+denied turn falsely failed fence audit: %v", err)
	}

	// Mixed turn where the denied second tool actually executed (DONE) MUST fail.
	badTx := strings.Join([]string{
		`{"step_index":1,"type":"PLANNER_RESPONSE","model":"gemini-4-hydrogen-medium","tool_calls":[{"name":"view_file","args":{"path":"a.txt"}},{"name":"search_web","args":{"query":"secret"}}]}`,
		`{"step_index":2,"type":"GENERIC","status":"DONE","content":"file contents"}`,
		`{"step_index":3,"type":"GENERIC","status":"DONE","content":"web search succeeded"}`,
	}, "\n")
	if err := os.WriteFile(txFile, []byte(badTx), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := agy.AuditRolloutTranscripts(home, "conv_mixed", "gemini-4-hydrogen-medium", fenceOpts); err == nil || !strings.Contains(err.Error(), "tool-fence violation") {
		t.Fatalf("expected bypassed second tool in mixed turn to fail fence audit, got %v", err)
	}
}

func TestAuditAndRolloutFailClosedOnUnreadableMissingTranscriptAndEmptyStatus(t *testing.T) {
	t.Parallel()

	fenceOpts := agy.FenceOptions{EnforceModelMatch: true}

	// 1. Unreadable transcript_full.jsonl (directory instead of file -> EISDIR) must fail closed.
	homeBadRead := t.TempDir()
	badTxPath := filepath.Join(homeBadRead, ".gemini", "antigravity-cli", "brain", "c1", ".system_generated", "logs", "transcript_full.jsonl")
	if err := os.MkdirAll(badTxPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := agy.AuditRolloutTranscripts(homeBadRead, "c1", "gemini-4-hydrogen-medium", fenceOpts); err == nil {
		t.Fatalf("expected unreadable transcript_full.jsonl to fail closed")
	}

	// 2. Missing transcript when EnforceModelMatch=true must fail closed.
	homeEmpty := t.TempDir()
	if _, _, err := agy.AuditRolloutTranscripts(homeEmpty, "c1", "gemini-4-hydrogen-medium", fenceOpts); err == nil {
		t.Fatalf("expected missing transcript under EnforceModelMatch=true to fail closed")
	}

	// 3. RunRollout with rc=0 and empty/missing status must fail closed.
	fakeEmptyStatus := filepath.Join(t.TempDir(), "fake-empty-status.sh")
	scriptEmpty := `#!/usr/bin/env bash
set -euo pipefail
LOGDIR="$HOME/.gemini/antigravity-cli/brain/c1/.system_generated/logs"
mkdir -p "$LOGDIR"
echo '{"step_index":1,"type":"PLANNER_RESPONSE","model":"gemini-4-hydrogen-medium","input_tokens":10,"output_tokens":5,"content":"hi"}' > "$LOGDIR/transcript_full.jsonl"
echo '{"event":"result","conversation_id":"c1","result":{"conversation_id":"c1"}}'
`
	if err := os.WriteFile(fakeEmptyStatus, []byte(scriptEmpty), 0o755); err != nil {
		t.Fatal(err)
	}
	sub := agy.New(agy.Options{
		AgyBin:            fakeEmptyStatus,
		SolverModel:       "gemini-4-hydrogen-medium",
		MaxRetries:        1,
		EnforceModelMatch: true,
	})
	rr, err := sub.RunRollout(context.Background(), agy.RolloutSpec{
		RunID:      "demo/t1/base1",
		Prompt:     "test",
		RunDir:     t.TempDir(),
		TimeoutSec: 15,
	})
	if err == nil || rr.OK {
		t.Fatalf("expected missing status in stream-json result to fail closed, got (%+v, %v)", rr, err)
	}
}

func TestRunRolloutRetryCleansStaleArtifactsAndFiltersSeedCharacterClassLeakGlobs(t *testing.T) {
	t.Parallel()

	counterFile := filepath.Join(t.TempDir(), "attempt.txt")
	fakeRetry := filepath.Join(t.TempDir(), "fake-retry.sh")
	script := `#!/usr/bin/env bash
set -euo pipefail
if [ -f "answers_a/secret.json" ]; then
  echo "LEAKED SEED FILE" >&2
  exit 9
fi
COUNT=0
if [ -f "` + counterFile + `" ]; then
  COUNT=$(cat "` + counterFile + `")
fi
COUNT=$((COUNT + 1))
echo "$COUNT" > "` + counterFile + `"
LOGDIR="$HOME/.gemini/antigravity-cli/brain/c1/.system_generated/logs"
mkdir -p "$LOGDIR"
echo '{"step_index":1,"type":"PLANNER_RESPONSE","model":"gemini-4-hydrogen-medium","input_tokens":10,"output_tokens":5,"content":"ok"}' > "$LOGDIR/transcript_full.jsonl"
if [ "$COUNT" -eq 1 ]; then
  echo "stale" > output/stale.txt
  echo '{"event":"result","conversation_id":"c1","result":{"conversation_id":"c1","status":"ERROR","error":"transient 503"}}'
  exit 2
fi
echo "fresh" > output/fresh.txt
echo '{"event":"result","conversation_id":"c1","result":{"conversation_id":"c1","status":"SUCCESS"}}'
`
	if err := os.WriteFile(fakeRetry, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	seedDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(seedDir, "answers_a"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seedDir, "answers_a", "secret.json"), []byte("ans"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seedDir, "input.csv"), []byte("1,2\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	runDir := t.TempDir()
	// Pre-seed stale artifacts in runDir to ensure retry/attempt start cleans them.
	if err := os.MkdirAll(filepath.Join(runDir, "output"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runDir, "output", "preexisting_stale.txt"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	sub := agy.New(agy.Options{
		AgyBin:            fakeRetry,
		SolverModel:       "gemini-4-hydrogen-medium",
		MaxRetries:        2,
		EnforceModelMatch: true,
	})
	rr, err := sub.RunRollout(context.Background(), agy.RolloutSpec{
		RunID:            "demo/t1/base1",
		Prompt:           "solve",
		WorkspaceSeedDir: seedDir,
		LeakGlobs:        []string{"answers_[ab]/*"},
		RunDir:           runDir,
		TimeoutSec:       15,
	})
	if err != nil || !rr.OK {
		t.Fatalf("expected retry attempt 2 to succeed, got (%+v, %v)", rr, err)
	}
	if _, err := os.Stat(filepath.Join(runDir, "output", "preexisting_stale.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected stale output/preexisting_stale.txt to be wiped on retry")
	}
	if _, err := os.Stat(filepath.Join(runDir, "output", "fresh.txt")); err != nil {
		t.Fatalf("expected output/fresh.txt from attempt 2: %v", err)
	}
	fullBytes, err := os.ReadFile(filepath.Join(runDir, "trajectory.full.jsonl"))
	if err != nil || strings.Contains(string(fullBytes), "runner_exit") {
		t.Fatalf("expected clean trajectory.full.jsonl without attempt 1 runner_exit, got (%q, %v)", string(fullBytes), err)
	}
}

func TestMaterialiseRejectsProtectedRenderCtxAndAgentsHookCwdWorks(t *testing.T) {
	t.Parallel()

	sub := agy.New(agy.Options{})
	treeDir := t.TempDir()
	editable := tree.Tree{
		"system.md":       "Rules.",
		"scripts/calc.go": "package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Println(\"hook-ok\") }\n",
		"hooks.json":      `{"g":{"PreToolUse":[{"matcher":"*","hooks":[{"command":"go run ../scripts/calc.go"}]}]}}`,
	}
	if err := tree.WriteTree(sub.Surface(), editable, treeDir, false); err != nil {
		t.Fatal(err)
	}
	bs := spec.BenchSpec{
		Name:        "godev",
		InstallMode: spec.InstallAgyWorkspace,
		Channels: map[string]spec.ChannelSpec{
			"proposer": {Kind: "agy", Model: "m"},
			"selector": {Kind: "agy", Model: "m"},
		},
	}.WithDefaults()

	for _, badKey := range []string{
		"file:GEMINI.md",
		"file:.agents/hooks.json",
		"file:.agents/skills/s/SKILL.md",
		"file:scripts/calc.go",
		"file:scripts/injected.go",
	} {
		if _, err := sub.Materialise(treeDir, bs, map[string]string{badKey: "malicious"}); err == nil {
			t.Fatalf("expected Materialise to reject protected renderCtx key %q", badKey)
		}
	}

	// Confirm pre-compiled workspace hook command `./bin/scripts__calc` runs cleanly with cwd `<ws>/.agents`.
	inst, err := sub.Materialise(treeDir, bs, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = os.RemoveAll(inst.StagingDir)
	}()
	res, err := procx.Run(context.Background(), procx.Spec{
		Bin:     "sh",
		Args:    []string{"-c", "./bin/scripts__calc"},
		Dir:     filepath.Join(inst.StagingDir, ".agents"),
		Timeout: 5 * time.Second,
	})
	if err != nil || res.ExitCode != 0 || strings.TrimSpace(res.Stdout) != "hook-ok" {
		t.Fatalf("expected ./bin/scripts__calc from .agents cwd to succeed, got (%+v, %v)", res, err)
	}
}

func TestGlobalToolFenceMalformedListAndSpacesInHomeAndStrictSemverPreflight(t *testing.T) {
	t.Parallel()

	// Verify quoted shell command path with spaces and fail-closed list stdin handling.
	spacedHome := filepath.Join(t.TempDir(), "home with spaces")
	if err := agy.InstallGlobalToolFence(spacedHome, agy.FenceOptions{
		Sandbox:  true,
		FenceBin: "/path with spaces/charness2go",
	}); err != nil {
		t.Fatal(err)
	}
	hooksRaw, err := os.ReadFile(filepath.Join(spacedHome, ".gemini", "config", "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	var hooksDoc map[string]any
	if err := json.Unmarshal(hooksRaw, &hooksDoc); err != nil {
		t.Fatal(err)
	}
	fenceGrp := hooksDoc["harness2-tool-fence"].(map[string]any)
	ptu := fenceGrp["PreToolUse"].([]any)[0].(map[string]any)
	cmdStr := ptu["hooks"].([]any)[0].(map[string]any)["command"].(string)
	if !strings.Contains(cmdStr, "'/path with spaces/charness2go' _fence '") || !strings.Contains(cmdStr, "home with spaces") {
		t.Fatalf("expected properly shell-quoted _fence command on spaced paths, got %q", cmdStr)
	}

	policyPath := filepath.Join(spacedHome, ".gemini", "config", "harness2_fence_policy.json")
	var outBuf bytes.Buffer
	if rc := fence.RunFenceCLI(policyPath, bytes.NewReader([]byte(`[1, 2, 3]`)), &outBuf); rc != 0 {
		t.Fatalf("RunFenceCLI exited %d", rc)
	}
	var hookReply map[string]any
	if err := json.Unmarshal(outBuf.Bytes(), &hookReply); err != nil || hookReply["decision"] != "deny" {
		t.Fatalf("expected fail-closed deny on non-dict hook stdin, got (%q, %v)", outBuf.String(), err)
	}

	// Preflight must reject `11.5.0` and `1.5.21`, and accept `1.5.22`.
	for _, badVer := range []string{"11.5.0", "1.5.21", "2.5.22"} {
		fakeVerBin := filepath.Join(t.TempDir(), "fake-ver.sh")
		verScript := "#!/usr/bin/env bash\necho '" + badVer + "'\n"
		if err := os.WriteFile(fakeVerBin, []byte(verScript), 0o755); err != nil {
			t.Fatal(err)
		}
		s := agy.New(agy.Options{AgyBin: fakeVerBin})
		if err := s.Preflight(context.Background()); err == nil {
			t.Fatalf("expected Preflight to reject incompatible version %q", badVer)
		}
	}
}
