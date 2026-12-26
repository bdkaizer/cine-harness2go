package migrate

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/bdkaizer/cine-harness2go/internal/core/store"
)

func TestBackfillFromDiskIdempotent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := t.TempDir()
	runsDir := filepath.Join(tmp, "runs")
	outDir := filepath.Join(tmp, "gem-out")

	// Seed a minimal work batch, library entry, promotion, web job, and gem-out patch.
	workDir := filepath.Join(runsDir, "work-demo")
	if err := os.MkdirAll(filepath.Join(workDir, "t1", "rollout"), 0o755); err != nil {
		t.Fatal(err)
	}
	patchFile := filepath.Join(workDir, "t1", "rollout", "patch.diff")
	_ = os.WriteFile(patchFile, []byte("diff --git a/x.go b/x.go\n+ok\n"), 0o644)
	ws := map[string]any{
		"mode":         "fast",
		"workers":      1,
		"duration_sec": 12.5,
		"total":        1,
		"ok":           1,
		"results": []map[string]any{{
			"id":         "t1",
			"domain":     "fx-math",
			"mode":       "fast",
			"patch_path": patchFile,
			"branch":     "feat/t1",
			"verified":   true,
			"ok":         true,
			"verify_score": map[string]any{
				"n_passed":     10,
				"n_criteria":   10,
				"test_passed":  8,
				"test_total":   8,
				"ci_ok":        true,
				"vet_ok":       true,
				"coverage_pct": 95.0,
			},
		}},
	}
	wsBytes, _ := json.Marshal(ws)
	_ = os.WriteFile(filepath.Join(workDir, "work_summary.json"), wsBytes, 0o644)

	expDir := filepath.Join(runsDir, "library", "demo", "k1-agy", "agg", "fx-math", "harnesses", "t1")
	_ = os.MkdirAll(filepath.Join(expDir, "harness"), 0o755)
	_ = os.WriteFile(filepath.Join(expDir, "EXPERIENCE.md"), []byte(`# t1

## Transferable lesson
- **cue**: Coordinate transform singular pole
- **lesson**: Test exact polar inputs directly in inverse domain.
- **evidence**: 100% coverage on pass 1.
- **confidence**: high

## What each edit did
component: skills/go-numeric-transforms/SKILL.md
change: added pole tests
observed: hit 100%
verdict: helped
`), 0o644)

	jobsDir := filepath.Join(runsDir, "_web_jobs")
	_ = os.MkdirAll(jobsDir, 0o755)
	_ = os.WriteFile(filepath.Join(jobsDir, "job-1.json"), []byte(`{"id":"job-1","kind":"eval","status":"ok","logs":["hello"]}`), 0o644)

	_ = os.MkdirAll(outDir, 0o755)
	_ = os.WriteFile(filepath.Join(outDir, "cine-fx__20261225-090000Z__ce1555c__feat-demo.patch"), []byte("diff --git a/a.go b/a.go\n"), 0o644)
	_ = os.WriteFile(filepath.Join(outDir, "cine-fx__20261225-090000Z__ce1555c__feat-demo.meta.json"), []byte(`{"version":1,"repo":"cine-fx","branch":"feat/demo","dispatch_id":"vm-20261225-001"}`), 0o644)

	st, err := store.Open(filepath.Join(tmp, "charness.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	opts := BackfillOptions{RunsDir: runsDir, GemOutDir: outDir}
	sum1, err := BackfillFromDisk(ctx, st, opts)
	if err != nil {
		t.Fatalf("BackfillFromDisk 1: %v", err)
	}
	if sum1.RunsUpserted != 1 || sum1.TasksUpserted != 1 || sum1.LessonsUpserted != 1 || sum1.JobsUpserted != 1 || sum1.VMUpserted != 1 {
		t.Fatalf("unexpected first backfill summary: %+v", sum1)
	}

	// Second pass must be idempotent (no duplicate rows).
	if _, err := BackfillFromDisk(ctx, st, opts); err != nil {
		t.Fatalf("BackfillFromDisk 2: %v", err)
	}
	stats, err := st.Stats(ctx)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if stats.Runs != 1 || stats.TaskResults != 1 || stats.Lessons != 1 || stats.WebJobs != 1 || stats.VMDispatches != 1 {
		t.Fatalf("expected idempotent counts after re-run, got %+v", stats)
	}
}

func TestBackfillComponentAndLessonUsage(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := t.TempDir()
	runsDir := filepath.Join(tmp, "runs")

	// Seed a work rollout with trajectory.full.jsonl + .adapt_complete.
	workDir := filepath.Join(runsDir, "work-usage")
	rollDir := filepath.Join(workDir, "t1", "rollout")
	if err := os.MkdirAll(rollDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(rollDir, ".adapt_complete"), []byte(`{"harness":"abcdef0123456789"}`), 0o644)
	traj := "{\"event\":\"tool_use\",\"tool_name\":\"read_file\",\"arguments\":{\"Path\":\"/repo/.agents/skills/go-numeric-transforms/SKILL.md\"}}\n" +
		"{\"event\":\"tool_use\",\"tool_name\":\"run_command\",\"arguments\":{\"CommandLine\":\"go run .agents/scripts/check_bounds.go\"}}\n"
	_ = os.WriteFile(filepath.Join(rollDir, "trajectory.full.jsonl"), []byte(traj), 0o644)
	patchFile := filepath.Join(rollDir, "patch.diff")
	_ = os.WriteFile(patchFile, []byte("diff --git a/x.go b/x.go\n+ok\n"), 0o644)

	wsBytes, _ := json.Marshal(map[string]any{
		"mode": "fast", "workers": 1, "duration_sec": 10.0, "total": 1, "ok": 1,
		"results": []map[string]any{{
			"id": "t1", "domain": "fx-math", "mode": "fast", "patch_path": patchFile,
			"verified": true, "ok": true,
			"verify_score": map[string]any{"n_passed": 5, "n_criteria": 5, "ci_ok": true, "vet_ok": true},
		}},
	})
	_ = os.WriteFile(filepath.Join(workDir, "work_summary.json"), wsBytes, 0o644)

	// Seed a promotion ledger entry linking skills/go-numeric-transforms/SKILL.md to a promoted lesson.
	promoDir := filepath.Join(runsDir, "promotions")
	_ = os.MkdirAll(promoDir, 0o755)
	ledgerJSON := `[{"timestamp":"2026-01-01T00:00:00Z","action":"apply","proposal_id":"prop-1","mode":"direct","lesson_ids":["k1-agy/agg/fx-math/t1"],"changed_files":["skills/go-numeric-transforms/SKILL.md"],"always_on_bytes":2500}]`
	_ = os.WriteFile(filepath.Join(promoDir, "ledger.json"), []byte(ledgerJSON), 0o644)

	st, err := store.Open(filepath.Join(tmp, "charness.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	if _, err := BackfillFromDisk(ctx, st, BackfillOptions{RunsDir: runsDir}); err != nil {
		t.Fatalf("BackfillFromDisk: %v", err)
	}

	compRows, err := st.ListComponentUsage(ctx, store.UsageFilter{})
	if err != nil {
		t.Fatalf("ListComponentUsage: %v", err)
	}
	if len(compRows) != 2 {
		t.Fatalf("expected 2 component_usage rows (skill + script), got %d: %+v", len(compRows), compRows)
	}
	lessonRows, err := st.ListLessonUsage(ctx, store.UsageFilter{})
	if err != nil {
		t.Fatalf("ListLessonUsage: %v", err)
	}
	if len(lessonRows) != 1 || lessonRows[0].LessonID != "k1-agy/agg/fx-math/t1" {
		t.Fatalf("expected 1 attributed lesson_usage row, got %+v", lessonRows)
	}

	// Idempotent re-run must keep counts unchanged.
	if _, err := BackfillFromDisk(ctx, st, BackfillOptions{RunsDir: runsDir}); err != nil {
		t.Fatalf("BackfillFromDisk 2: %v", err)
	}
	stats, err := st.Stats(ctx)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if stats.ComponentUsage != 2 || stats.LessonUsage != 1 {
		t.Fatalf("expected idempotent usage counts (2, 1), got %+v", stats)
	}
}
