package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPipelineStatsParsingAndRender(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	rolloutDir := filepath.Join(tmp, "t1", "rollout")
	if err := os.MkdirAll(rolloutDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stream := `{"event":"step_update","step_update":{"step_index":1}}
{"event":"result","result":{"status":"SUCCESS","usage":{"input_tokens":12000,"output_tokens":3500,"thinking_tokens":800,"cache_read_tokens":95000}}}
`
	if err := os.WriteFile(filepath.Join(rolloutDir, "trajectory.stream.jsonl"), []byte(stream), 0o644); err != nil {
		t.Fatal(err)
	}

	got := collectWorkPhaseUsage(tmp)
	if got.Rollouts != 1 || got.InputTokens != 12000 || got.OutputTokens != 3500 || got.ThinkingTokens != 800 || got.CacheReadTokens != 95000 {
		t.Fatalf("unexpected collectWorkPhaseUsage: %+v", got)
	}
	if got.TotalTokens != 16300 || got.ArtifactsBytes <= 0 {
		t.Fatalf("unexpected totals/bytes: %+v", got)
	}

	rec := PipelineRecord{
		ID:          "pipe-demo-20261222T120000Z",
		Suite:       "demo",
		DurationSec: 120,
		OK:          true,
		Steps: []PipelineStep{
			{Stage: "check", DurationSec: 2, OK: true, Summary: "check passed", Resources: PhaseResources{CPUTotalSec: 0.4, SelfPeakRSSMB: 24}},
			{Stage: "work", DurationSec: 118, OK: true, Summary: "work done", Resources: got},
		},
	}
	for _, st := range rec.Steps {
		rec.TotalResources.add(st.Resources)
	}

	rendered := RenderPipelineSummary(rec)
	for _, want := range []string{
		"Workflow Ending Stat Summary",
		"| `check` | ok |",
		"| `work` | ok |",
		"12.0K / 3.5K / 800 / 95.0K",
		"| **TOTAL** |",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("rendered summary missing %q:\n%s", want, rendered)
		}
	}
}

func TestCollectRunPhaseUsageNoDoubleCount(t *testing.T) {
	t.Parallel()

	runsDir := t.TempDir()
	ns := "demo-agy-agg1"
	runNSDir := filepath.Join(runsDir, "adapt", ns)

	// Task 1 has both summary.json ledger AND execution stream; must count ledger once.
	t1Adapt := filepath.Join(runNSDir, "task1")
	t1Exec := filepath.Join(runsDir, "executions", ns, "task1", "base1")
	if err := os.MkdirAll(t1Adapt, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(t1Exec, 0o755); err != nil {
		t.Fatal(err)
	}
	summaryJSON := `{"modes":{"agg":{"ledger":{"R":4,"P":3,"input_tokens":30000,"output_tokens":8000,"thinking_tokens":2000,"cache_read_tokens":150000,"usd":1.25}}},"selections":{"agg":{"usd":0.10}}}`
	if err := os.WriteFile(filepath.Join(t1Adapt, "summary.json"), []byte(summaryJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	stream1 := `{"event":"result","result":{"usage":{"input_tokens":20000,"output_tokens":5000,"thinking_tokens":1000,"cache_read_tokens":100000}}}` + "\n"
	if err := os.WriteFile(filepath.Join(t1Exec, "trajectory.stream.jsonl"), []byte(stream1), 0o644); err != nil {
		t.Fatal(err)
	}

	// Task 2 has only an execution stream (fallback path).
	t2Exec := filepath.Join(runsDir, "executions", ns, "task2", "base1")
	if err := os.MkdirAll(t2Exec, 0o755); err != nil {
		t.Fatal(err)
	}
	stream2 := `{"event":"result","result":{"usage":{"input_tokens":5000,"output_tokens":1500,"thinking_tokens":500,"cache_read_tokens":25000}}}` + "\n"
	if err := os.WriteFile(filepath.Join(t2Exec, "trajectory.stream.jsonl"), []byte(stream2), 0o644); err != nil {
		t.Fatal(err)
	}

	got := collectRunPhaseUsage(runsDir, runNSDir)
	if got.Rollouts != 5 || got.Sessions != 3 {
		t.Fatalf("unexpected rollouts/sessions: %+v", got)
	}
	if got.InputTokens != 35000 || got.OutputTokens != 9500 || got.ThinkingTokens != 2500 || got.CacheReadTokens != 175000 {
		t.Fatalf("unexpected tokens (possible double-count): %+v", got)
	}
	if got.SpendUSD != 1.35 {
		t.Fatalf("expected spend 1.35, got %.2f", got.SpendUSD)
	}
}
