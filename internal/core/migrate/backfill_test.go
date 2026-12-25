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
