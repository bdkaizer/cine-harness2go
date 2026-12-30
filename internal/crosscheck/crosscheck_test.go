package crosscheck_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bdkaizer/cine-harness2go/internal/crosscheck"
)

func writeTranscript(t *testing.T, brainRoot, convID, body string) {
	t.Helper()
	p := filepath.Join(brainRoot, convID, ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestInspectSubagentsAndScanParentTranscript(t *testing.T) {
	t.Parallel()
	brain := t.TempDir()
	parentID := "11111111-1111-1111-1111-111111111111"
	subP2 := "22222222-2222-2222-2222-222222222222"
	subP3 := "33333333-3333-3333-3333-333333333333"

	writeTranscript(t, brain, subP2, strings.Join([]string{
		`{"step_index":0,"type":"SYSTEM_MESSAGE","created_at":"2026-12-30T16:00:00Z","content":"prompt"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-30T16:00:10Z","model":"gemini-4-carbon-low","input_tokens":20000,"cache_read_tokens":5000,"output_tokens":600,"tool_calls":[{"name":"read_file"},{"name":"run_command"}]}`,
		`{"step_index":2,"type":"PLANNER_RESPONSE","created_at":"2026-12-30T16:01:00Z","model":"gemini-4-carbon-low","input_tokens":10000,"cache_read_tokens":20000,"output_tokens":900}`,
	}, "\n")+"\n")

	writeTranscript(t, brain, subP3, strings.Join([]string{
		`{"step_index":0,"type":"SYSTEM_MESSAGE","created_at":"2026-12-30T16:05:00Z","content":"verify"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-30T16:05:30Z","model":"gemini-4-carbon-low","input_tokens":15000,"cache_read_tokens":0,"output_tokens":400,"tool_calls":[{"name":"run_command"}]}`,
	}, "\n")+"\n")

	writeTranscript(t, brain, parentID, strings.Join([]string{
		`{"step_index":9,"type":"PLANNER_RESPONSE","created_at":"2026-12-30T15:59:50Z","model":"gemini-4-neon-high","tool_calls":[{"name":"read_file"},{"name":"invoke_subagent","args":{"TypeName":"\"research\"","Role":"\"Pass 2 Diff Reviewer\"","Prompt":"\"Audit git diff main\""}}]}`,
		// Regression (M4): A read_file GENERIC result containing the literal text "conversationId" + UUID must NOT steal pending[0]!
		`{"step_index":10,"type":"GENERIC","created_at":"2026-12-30T15:59:55Z","content":"Showing lines 1-10\nconst sample = \"{\\\"conversationId\\\": \\\"99999999-9999-9999-9999-999999999999\\\"}\""}`,
		`{"step_index":11,"type":"GENERIC","created_at":"2026-12-30T16:00:00Z","content":"Created At: 2026-12-30T12:00:00-04:00\nCompleted At: 2026-12-30T12:00:01-04:00\nCreated the following subagent:\n{\n  \"conversationId\":  \"` + subP2 + `\"\n}"}`,
		`{"step_index":20,"type":"PLANNER_RESPONSE","created_at":"2026-12-30T16:04:59Z","model":"gemini-4-neon-high","tool_calls":[{"name":"invoke_subagent","args":{"TypeName":"\"research\"","Role":"\"Pass 3 Verifier\"","Prompt":"\"Perform Pass 3 check\""}}]}`,
		`{"step_index":21,"type":"GENERIC","created_at":"2026-12-30T16:05:00Z","content":"Created the following subagent:\n{\n  \"conversationId\":  \"` + subP3 + `\"\n}"}`,
	}, "\n")+"\n")

	// Reject traversal and escaping symlinks in conversation ID / transcript file.
	if _, err := crosscheck.InspectSubagentTranscript(brain, "../escape"); err == nil {
		t.Fatal("expected traversal conversation ID to fail")
	}
	outsideFile := filepath.Join(t.TempDir(), "outside.jsonl")
	if err := os.WriteFile(outsideFile, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	symLogsDir := filepath.Join(brain, "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", ".system_generated", "logs")
	if err := os.MkdirAll(symLogsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(symLogsDir, "transcript.jsonl")); err != nil {
		t.Fatal(err)
	}
	if _, err := crosscheck.InspectSubagentTranscript(brain, "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"); err == nil {
		t.Fatal("expected symlink escaping brainRoot to fail")
	}

	agg, err := crosscheck.InspectSubagents(brain, []string{subP2, subP3, subP2})
	if err != nil {
		t.Fatalf("InspectSubagents: %v", err)
	}
	if len(agg.SubagentIDs) != 2 || agg.InputTokens != 45000 || agg.OutputTokens != 1900 || agg.CacheReadTokens != 25000 || agg.ToolCalls != 3 {
		t.Fatalf("unexpected aggregated telemetry: %+v", agg)
	}
	if agg.DurationSec != 90.0 || agg.EstCostUSD <= 0 {
		t.Fatalf("unexpected duration/cost: %+v", agg)
	}

	subs, err := crosscheck.ScanParentSubagents(brain, parentID)
	if err != nil {
		t.Fatalf("ScanParentSubagents: %v", err)
	}
	if len(subs) != 2 || subs[0].PassNum != 2 || subs[1].PassNum != 3 {
		t.Fatalf("unexpected discovered subagents: %+v", subs)
	}

	sev, axis, gap, fp, ln, title, disp, err := crosscheck.ParseFindingSpec(
		"blocking|env_hermeticity|gap_harness_skill|cmd/h2go/main_test.go:139|Tests fail without gopls", 2,
	)
	if err != nil || sev != "blocking" || axis != "env_hermeticity" || gap != "gap_harness_skill" || fp != "cmd/h2go/main_test.go" || ln != 139 || title == "" || disp != "fixed" {
		t.Fatalf("ParseFindingSpec failed: (%s %s %s %s:%d %q %s err=%v)", sev, axis, gap, fp, ln, title, disp, err)
	}
}
