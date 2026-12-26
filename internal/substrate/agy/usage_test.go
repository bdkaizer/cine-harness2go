package agy

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExtractComponentUsageFromTranscript(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	tx := filepath.Join(dir, "trajectory.full.jsonl")
	lines := `{"step_index":2,"type":"PLANNER_RESPONSE","tool_calls":[{"name":"read_file","args":{"Path":"/tmp/ws/.agents/skills/go-diff-audit/SKILL.md"}},{"name":"read_file","args":{"Path":"/tmp/ws/.agents/skills/go-api-options-cloning/SKILL.md"}}]}
{"step_index":5,"type":"PLANNER_RESPONSE","tool_calls":[{"name":"run_command","args":{"CommandLine":".agents/bin/scripts__diff_summary"}}]}
{"step_index":8,"type":"PLANNER_RESPONSE","tool_calls":[{"name":"invoke_subagent","args":{"TypeName":"diff-reviewer","Prompt":"audit"}},{"name":"invoke_subagent","args":{"TypeName":"research","Prompt":"builtin ignored"}}]}
{"step_index":11,"type":"PLANNER_RESPONSE","tool_calls":[{"name":"run_command","args":{"CommandLine":"GOWORK=off gofmt -s -w . && .agents/bin/scripts__diff_summary"}}]}
{"step_index":12,"type":"GENERIC","content":"PreToolUse hook guard_oracle_fence denied write to spec/lean/Foo.lean"}
`
	if err := os.WriteFile(tx, []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".adapt_complete"), []byte(`{"version":1,"harness":"0eae9a20c60bdf3f"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	doc, foundPath := LoadOrExtractComponentUsage(dir)
	if foundPath != tx {
		t.Fatalf("foundPath = %q, want %q", foundPath, tx)
	}
	if doc.HarnessFP != "0eae9a20c60bdf3f" {
		t.Fatalf("HarnessFP = %q, want 0eae9a20c60bdf3f", doc.HarnessFP)
	}
	byPath := make(map[string]ComponentActivation)
	for _, a := range doc.Activations {
		byPath[a.ComponentPath] = a
	}
	if len(byPath) != 5 {
		t.Fatalf("got %d activations, want 5: %+v", len(byPath), doc.Activations)
	}
	if a := byPath["skills/go-diff-audit/SKILL.md"]; a.Kind != "skill" || a.CallCount != 1 || a.FirstStep != 2 {
		t.Errorf("go-diff-audit activation = %+v", a)
	}
	if a := byPath["skills/go-api-options-cloning/SKILL.md"]; a.Kind != "skill" || a.CallCount != 1 {
		t.Errorf("go-api-options-cloning activation = %+v", a)
	}
	if a := byPath["scripts/diff_summary.go"]; a.Kind != "script" || a.CallCount != 2 || a.FirstStep != 5 {
		t.Errorf("diff_summary activation = %+v", a)
	}
	if a := byPath["agents/diff-reviewer.md"]; a.Kind != "subagent" || a.CallCount != 1 || a.FirstStep != 8 {
		t.Errorf("diff-reviewer activation = %+v", a)
	}
	if a := byPath["scripts/guard_oracle_fence.go"]; a.Kind != "hook" || a.CallCount != 1 {
		t.Errorf("guard_oracle_fence activation = %+v", a)
	}
	if _, builtIn := byPath["agents/research.md"]; builtIn {
		t.Errorf("built-in subagent research should not be tracked as custom harness agent")
	}
}
