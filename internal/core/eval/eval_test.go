package eval_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bdkaizer/cine-harness2go/internal/core/eval"
	"github.com/bdkaizer/cine-harness2go/internal/core/judge"
	"github.com/bdkaizer/cine-harness2go/internal/core/store"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
)

func TestParseExperienceMDAndDiffTrees(t *testing.T) {
	t.Parallel()

	sample := `# fx1-coords

- adopted: ` + "`agg1`" + `  (run ` + "`cine-fx-agy-agg1-helium/fx1-coords/agg1`" + `)
- components: 6 skills, 3 sub_agents, 4 scripts, 1 hooks; 4,781 always-on bytes

## Why this was chosen
trivial pool: single final at k=1

## What each edit did
component: skills/go-diff-audit/SKILL.md
candidates: inv1, agg1
change: Documented scripts__diff_summary -uall behavior.
observed: Clean 2-vs-2 separation.
verdict: helped

component: agents/README.md
candidates: dom1, inv1, agg1
change: Placeholder file.
observed: Never read.
verdict: no observed effect

## Transferable lesson
- **cue**: Adding a GoDoc punctuation rule in a gofmt-checked repo.
- **lesson**: Verify prescribed GoDoc syntax is a gofmt fixed point.
- **evidence**: Reproduced in 3/3 rollouts without the warning.
- **confidence**: medium — deterministically proven by gofmt -s -d.
`
	p := eval.ParseExperienceMD(sample)
	if p.TaskID != "fx1-coords" || p.AdoptedLabel != "agg1" || p.RunID != "cine-fx-agy-agg1-helium/fx1-coords/agg1" {
		t.Fatalf("unexpected header parse: %+v", p)
	}
	if len(p.Edits) != 2 || p.Edits[0].Verdict != "helped" || p.Edits[1].Verdict != "no observed effect" {
		t.Fatalf("unexpected edits: %+v", p.Edits)
	}
	if p.Cue == "" || p.Lesson == "" || p.Evidence == "" || !strings.HasPrefix(p.Confidence, "medium") {
		t.Fatalf("unexpected lesson fields: %+v", p)
	}

	base := tree.Tree{
		"system.md": "line 1\nline 2\n",
		"old.md":    "drop me\n",
	}
	cand := tree.Tree{
		"system.md":           "line 1\nline 2 updated\n",
		"skills/new/SKILL.md": "# New skill\n",
		"agents/README.md":    "ignored stub\n",
	}
	diffs := eval.DiffHarnessTrees(base, cand, []string{"*/README.md"})
	if len(diffs) != 3 {
		t.Fatalf("expected 3 diffs (excluding README.md), got %d: %+v", len(diffs), diffs)
	}
	for _, d := range diffs {
		if strings.HasSuffix(d.Path, "README.md") {
			t.Fatalf("README.md should have been excluded: %+v", d)
		}
		if d.UnifiedDiff == "" {
			t.Fatalf("expected non-empty diff for %s", d.Path)
		}
	}
}

func TestCompareRunsAndSaveReport(t *testing.T) {
	t.Parallel()

	s100 := 100.0
	s90 := 90.0
	c95 := 95.0
	c80 := 80.0
	tTrue := true
	tFalse := false

	r1 := eval.RunSnapshot{
		ID:        "work-v1",
		Label:     "work-v1",
		Kind:      "work",
		Mode:      "fast",
		TaskOrder: []string{"t1", "t2"},
		Tasks: map[string]eval.TaskMetric{
			"t1": {TaskID: "t1", Domain: "math", Graded: true, NPassed: 10, NCriteria: 10, ScorePct: &s100, AllPass: true, CIOK: &tTrue, CoveragePct: &c95, DurationSec: 100},
			"t2": {TaskID: "t2", Domain: "cli", Graded: true, NPassed: 10, NCriteria: 10, ScorePct: &s100, AllPass: true, CIOK: &tTrue, CoveragePct: &c95, DurationSec: 120},
		},
	}
	r2 := eval.RunSnapshot{
		ID:        "work-v2",
		Label:     "work-v2",
		Kind:      "work",
		Mode:      "fast",
		TaskOrder: []string{"t1", "t2"},
		Tasks: map[string]eval.TaskMetric{
			"t1": {TaskID: "t1", Domain: "math", Graded: true, NPassed: 10, NCriteria: 10, ScorePct: &s100, AllPass: true, CIOK: &tTrue, CoveragePct: &c95, DurationSec: 80},
			"t2": {TaskID: "t2", Domain: "cli", Graded: true, NPassed: 9, NCriteria: 10, ScorePct: &s90, AllPass: false, CIOK: &tFalse, CoveragePct: &c80, DurationSec: 110},
		},
	}

	rep := eval.CompareRuns([]eval.RunSnapshot{r1, r2}, eval.CompareOptions{
		MinCoveragePct:        85,
		MaxScoreRegressionPct: 1,
	})
	if len(rep.Rows) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(rep.Rows))
	}
	if rep.Rows[0].BestLabel != "work-v2" {
		t.Fatalf("faster equal-score t1 should pick work-v2, got %q", rep.Rows[0].BestLabel)
	}
	if rep.Rows[1].BestLabel != "work-v1" {
		t.Fatalf("higher-score t2 should pick work-v1, got %q", rep.Rows[1].BestLabel)
	}
	if len(rep.Regressions) != 3 {
		t.Fatalf("expected 3 regressions (low_coverage, ci_regression, score_regression), got %+v", rep.Regressions)
	}

	outDir := filepath.Join(t.TempDir(), "evals")
	jp, mp, err := eval.SaveReport(outDir, rep)
	if err != nil {
		t.Fatalf("SaveReport: %v", err)
	}
	mdBytes, err := os.ReadFile(mp)
	if err != nil || !strings.Contains(string(mdBytes), "Eval Comparison Report") {
		t.Fatalf("markdown missing: err=%v", err)
	}
	if _, err := eval.LoadSavedReport(jp); err != nil {
		t.Fatalf("LoadSavedReport: %v", err)
	}
	items, err := eval.DiscoverEvals(outDir)
	if err != nil || len(items) != 1 {
		t.Fatalf("DiscoverEvals: items=%+v err=%v", items, err)
	}
}

func TestEvalAgainstExistingRepoRunsIfPresent(t *testing.T) {
	t.Parallel()

	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	runsDir := filepath.Join(repoRoot, "runs")
	if _, err := os.Stat(runsDir); err != nil {
		t.Skip("no local runs/ directory")
	}

	runs, err := eval.DiscoverRuns(runsDir)
	if err != nil {
		t.Fatalf("DiscoverRuns: %v", err)
	}
	if len(runs) == 0 {
		t.Skip("no runs discovered")
	}

	libs, err := eval.DiscoverLibraries(runsDir)
	if err != nil {
		t.Fatalf("DiscoverLibraries: %v", err)
	}
	if len(libs) > 0 {
		lessons, err := eval.ExtractLessons(eval.ExtractLessonsOptions{
			LibraryRoot:  libs[0].Path,
			BaseHarness:  filepath.Join(repoRoot, "harnesses", "cine-base"),
			ExcludePaths: []string{"*/README.md"},
		})
		if err != nil {
			t.Fatalf("ExtractLessons(%s): %v", libs[0].Path, err)
		}
		if len(lessons) == 0 {
			t.Fatalf("expected non-empty lessons from %s", libs[0].Path)
		}
	}
}

func TestCompareRunsLayeredJudgeRegressionsAndTieBreak(t *testing.T) {
	t.Parallel()
	score100 := 100.0
	cov90 := 90.0
	ciOK := true

	runA := eval.RunSnapshot{
		ID:        "run-a",
		Label:     "with-defect",
		Kind:      "work",
		TaskOrder: []string{"t1"},
		Tasks: map[string]eval.TaskMetric{
			"t1": {
				TaskID:          "t1",
				Domain:          "runtime",
				Graded:          true,
				NPassed:         10,
				NCriteria:       10,
				ScorePct:        &score100,
				AllPass:         true,
				CIOK:            &ciOK,
				CoveragePct:     &cov90,
				StaticBlocking:  1,
				LLMJudgeVerdict: "fail",
				LLMBlocking:     1,
				FailFirstRepros: 1,
			},
		},
	}
	runB := eval.RunSnapshot{
		ID:        "run-b",
		Label:     "clean",
		Kind:      "work",
		TaskOrder: []string{"t1"},
		Tasks: map[string]eval.TaskMetric{
			"t1": {
				TaskID:          "t1",
				Domain:          "runtime",
				Graded:          true,
				NPassed:         10,
				NCriteria:       10,
				ScorePct:        &score100,
				AllPass:         true,
				CIOK:            &ciOK,
				CoveragePct:     &cov90,
				LLMJudgeVerdict: "pass",
			},
		},
	}

	rep := eval.CompareRuns([]eval.RunSnapshot{runA, runB}, eval.CompareOptions{})
	if len(rep.Rows) != 1 || rep.Rows[0].BestLabel != "clean" {
		t.Fatalf("expected clean run to win tiebreak over run with fail-first defect, got %+v", rep.Rows)
	}
	kinds := make(map[string]bool)
	for _, r := range rep.Regressions {
		kinds[r.Kind] = true
	}
	if !kinds["static_antipattern"] || !kinds["fail_first_defect"] {
		t.Fatalf("expected static_antipattern and fail_first_defect regressions, got %+v", rep.Regressions)
	}
}

func TestDiagnoseRunCategories(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	rows := []judge.Scored{
		{
			TaskID: "t-gap",
			Raw: map[string]any{
				"build_failed": true,
				"vet_output":   "NOTE: info\n./foo.go:12:4: undefined: MissingSymbol\n",
			},
		},
		{
			TaskID: "t-build",
			Raw: map[string]any{
				"build_failed": true,
				"test_output":  "==> running\nsyntax error: unexpected EOF\n",
			},
		},
		{
			TaskID: "t-ci",
			Raw: map[string]any{
				"ci_output": "==> gofmt\nfile.go is not formatted\n",
			},
		},
		{
			TaskID: "t-test",
			Raw: map[string]any{
				"failed_tests": []any{"TestBeta", "TestAlpha"},
			},
		},
		{
			TaskID: "t-partial",
			Raw:    map[string]any{},
		},
	}
	rawJSON, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "judged.json"), rawJSON, 0o644); err != nil {
		t.Fatal(err)
	}

	s100 := 100.0
	s50 := 50.0
	s0 := 0.0
	tTrue := true
	tFalse := false

	snap := eval.RunSnapshot{
		ID:        "diag-run",
		Path:      dir,
		TaskOrder: []string{"t-pass", "t-ungraded", "t-gap", "t-build", "t-ci", "t-test", "t-partial"},
		Tasks: map[string]eval.TaskMetric{
			"t-pass":     {TaskID: "t-pass", Graded: true, AllPass: true, ScorePct: &s100, CIOK: &tTrue},
			"t-ungraded": {TaskID: "t-ungraded", Graded: false, Error: "timeout"},
			"t-gap":      {TaskID: "t-gap", Domain: "core", Graded: true, AllPass: false, ScorePct: &s0},
			"t-build":    {TaskID: "t-build", Graded: true, AllPass: false, ScorePct: &s0},
			"t-ci":       {TaskID: "t-ci", Graded: true, AllPass: true, ScorePct: &s100, CIOK: &tFalse},
			"t-test":     {TaskID: "t-test", Graded: true, AllPass: false, NPassed: 1, NCriteria: 2, ScorePct: &s50},
			"t-partial":  {TaskID: "t-partial", Graded: true, AllPass: false, NPassed: 1, NCriteria: 2, ScorePct: &s50},
		},
	}

	diags := eval.DiagnoseRun(snap)
	if len(diags) != 6 {
		t.Fatalf("expected 6 diagnostics (excluding t-pass), got %d: %+v", len(diags), diags)
	}
	byTask := make(map[string]eval.TaskDiagnosis, len(diags))
	for _, d := range diags {
		byTask[d.TaskID] = d
	}
	if byTask["t-ungraded"].Category != "ungraded" || byTask["t-ungraded"].Detail != "timeout" {
		t.Fatalf("unexpected ungraded diag: %+v", byTask["t-ungraded"])
	}
	if byTask["t-gap"].Category != "prompt_contract_gap" || !strings.Contains(byTask["t-gap"].Detail, "undefined: MissingSymbol") {
		t.Fatalf("unexpected prompt_contract_gap diag: %+v", byTask["t-gap"])
	}
	if byTask["t-build"].Category != "build_failure" || !strings.Contains(byTask["t-build"].Detail, "syntax error") {
		t.Fatalf("unexpected build_failure diag: %+v", byTask["t-build"])
	}
	if byTask["t-ci"].Category != "ci_failure" || !strings.Contains(byTask["t-ci"].Detail, "file.go is not formatted") {
		t.Fatalf("unexpected ci_failure diag: %+v", byTask["t-ci"])
	}
	if byTask["t-test"].Category != "test_failure" || byTask["t-test"].Detail != "failed: TestAlpha, TestBeta" {
		t.Fatalf("unexpected test_failure diag: %+v", byTask["t-test"])
	}
	if byTask["t-partial"].Category != "test_failure" || byTask["t-partial"].Detail != "partial test pass" {
		t.Fatalf("unexpected partial test diag: %+v", byTask["t-partial"])
	}
}

func TestDiscoverAndLoadRunSnapshotFromStore(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// Nil store handling.
	if items, err := eval.DiscoverRunsFromStore(ctx, nil); err != nil || items != nil {
		t.Fatalf("expected nil,nil for nil store, got (%+v, %v)", items, err)
	}
	if _, err := eval.LoadRunSnapshotFromStore(ctx, nil, "r1", ""); err == nil {
		t.Fatalf("expected error for nil store in LoadRunSnapshotFromStore")
	}

	st, err := store.Open(filepath.Join(t.TempDir(), "eval.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	mean := 95.0
	score100 := 100.0
	cov88 := 88.5
	ciOK := true
	if err := st.UpsertRun(ctx, store.RunRecord{
		RunID:        "run-store-1",
		Kind:         "work",
		Origin:       "local-work",
		Label:        "stored-label",
		Suite:        "cine-replay",
		Mode:         "fast",
		SolverModel:  "gemini-4-neon-low",
		TasksTotal:   1,
		TasksGraded:  1,
		MeanScorePct: &mean,
		DurationSec:  42,
		UpdatedAt:    "2026-12-28T10:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	// Insert both non-chosen and chosen rows for t1 to verify chosen precedence.
	if err := st.UpsertTaskResult(ctx, store.TaskResultRecord{
		RunID:       "run-store-1",
		TaskID:      "t1",
		Label:       "cand1",
		Domain:      "core",
		Chosen:      false,
		Graded:      true,
		ScorePct:    &mean,
		AllPass:     false,
		DurationSec: 20,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertTaskResult(ctx, store.TaskResultRecord{
		RunID:           "run-store-1",
		TaskID:          "t1",
		Label:           "agg1",
		Domain:          "core",
		Chosen:          true,
		Graded:          true,
		NPassed:         5,
		NCriteria:       5,
		ScorePct:        &score100,
		AllPass:         true,
		CIOK:            &ciOK,
		CoveragePct:     &cov88,
		LLMJudgeVerdict: "pass",
		DurationSec:     30,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceTaskFindings(ctx, "run-store-1", "t1", "agg1", []store.JudgeFindingRecord{
		{
			Layer:    "static",
			Axis:     "static",
			RuleID:   "AP-01",
			Severity: "advisory",
			FilePath: "pkg/a.go",
			LineNum:  12,
			Title:    "minor static note",
		},
	}); err != nil {
		t.Fatal(err)
	}

	items, err := eval.DiscoverRunsFromStore(ctx, st)
	if err != nil || len(items) != 1 || items[0].ID != "run-store-1" || items[0].MeanScore != 95.0 {
		t.Fatalf("DiscoverRunsFromStore unexpected: items=%+v err=%v", items, err)
	}

	snap, err := eval.LoadRunSnapshotFromStore(ctx, st, "run-store-1", "")
	if err != nil {
		t.Fatalf("LoadRunSnapshotFromStore: %v", err)
	}
	if snap.Label != "stored-label" || len(snap.TaskOrder) != 1 || snap.TaskOrder[0] != "t1" {
		t.Fatalf("unexpected snapshot metadata: %+v", snap)
	}
	tm := snap.Tasks["t1"]
	if tm.Label != "agg1" || !tm.AllPass || len(tm.Findings) != 1 || tm.Findings[0].RuleID != "AP-01" {
		t.Fatalf("expected chosen row + finding, got %+v", tm)
	}

	// Explicit label override and missing run error.
	snap2, err := eval.LoadRunSnapshotFromStore(ctx, st, "run-store-1", "override-lbl")
	if err != nil || snap2.Label != "override-lbl" {
		t.Fatalf("expected override label, got (%q, %v)", snap2.Label, err)
	}
	if _, err := eval.LoadRunSnapshotFromStore(ctx, st, "does-not-exist", ""); err == nil {
		t.Fatalf("expected error for missing run")
	}
}

func TestExtractFindingsFromRawScore(t *testing.T) {
	t.Parallel()

	if got := eval.ExtractFindingsFromRawScore(nil); got != nil {
		t.Fatalf("expected nil for empty raw, got %+v", got)
	}

	raw := map[string]any{
		"static_audit": map[string]any{
			"findings": []any{
				map[string]any{
					"rule_id":       "AP-02",
					"severity":      "blocking",
					"file":          "pkg/x.go",
					"line":          42,
					"title":         "ignored error",
					"detail":        "err discarded",
					"suggested_fix": "check err",
				},
			},
		},
		"llm_judge": map[string]any{
			"findings": []any{
				map[string]any{
					"id":            "JF-01",
					"axis":          "security_input_bounds",
					"severity":      "minor",
					"file":          "pkg/y.go",
					"line":          19,
					"req_ref":       "R3",
					"title":         "missing cap",
					"detail":        "unbounded read",
					"suggested_fix": "use LimitReader",
				},
			},
			"fail_first": []any{
				map[string]any{
					"finding_id":  "JF-01",
					"package_dir": "pkg",
					"filename":    "y_test.go",
					"test_name":   "TestReproCap",
					"status":      "failed_repro",
					"code":        "package pkg",
					"output":      "FAIL",
				},
				map[string]any{
					"finding_id":  "JF-02",
					"package_dir": "pkg",
					"filename":    "z_test.go",
					"test_name":   "TestNoRepro",
					"status":      "passed_no_repro",
				},
			},
		},
	}

	got := eval.ExtractFindingsFromRawScore(raw)
	if len(got) != 4 {
		t.Fatalf("expected 4 extracted findings, got %d: %+v", len(got), got)
	}
	if got[0].Layer != "static" || got[0].RuleID != "AP-02" || got[0].TestStatus != "not_run" {
		t.Fatalf("unexpected static finding: %+v", got[0])
	}
	if got[1].Layer != "llm_rubric" || got[1].RuleID != "JF-01" || got[1].ReqRef != "R3" {
		t.Fatalf("unexpected llm_rubric finding: %+v", got[1])
	}
	if got[2].Layer != "fail_first" || got[2].Severity != "blocking" || got[2].File != "pkg/y_test.go" {
		t.Fatalf("unexpected fail_first blocking finding: %+v", got[2])
	}
	if got[3].Layer != "fail_first" || got[3].Severity != "advisory" {
		t.Fatalf("unexpected fail_first advisory finding: %+v", got[3])
	}
}
