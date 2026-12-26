package eval_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bdkaizer/cine-harness2go/internal/core/eval"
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
