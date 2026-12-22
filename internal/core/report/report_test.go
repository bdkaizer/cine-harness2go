package report_test

import (
	"strings"
	"testing"

	"github.com/bdkaizer/cine-harness2go/internal/core/judge"
	"github.com/bdkaizer/cine-harness2go/internal/core/report"
)

func intPtr(n int) *int { return &n }

func TestReportSummariseNoiseFloorAndWarnings(t *testing.T) {
	t.Parallel()

	rows := []judge.Scored{
		{TaskID: "t1", Mode: "agg", K: 1, Label: "agg1", NPassed: intPtr(1), NCriteria: intPtr(1), AllPass: true, Raw: map[string]any{"metric": "points"}},
		{TaskID: "t2", Mode: "agg", K: 1, Label: "agg1", NPassed: intPtr(0), NCriteria: intPtr(2), AllPass: false, Raw: map[string]any{"metric": "criteria"}},
		{TaskID: "t3", Mode: "agg", K: 1, Label: "agg1", Error: "judge down"}, // Ungraded: excluded from denominator!
		{TaskID: "t1", Mode: "seq", K: 1, Label: "base1", ChosenIsBase: true, NPassed: intPtr(2), NCriteria: intPtr(2), AllPass: true},
	}
	fb := map[report.ModeKey]int{{Mode: "agg", K: 1}: 1}
	usd := map[report.ModeKey]float64{{Mode: "agg", K: 1}: 1.25}

	sums := report.Summarise(rows, fb, usd)
	if len(sums) != 2 {
		t.Fatalf("expected 2 summaries, got %d", len(sums))
	}
	if sums[0].N != 2 || sums[0].NUngraded != 1 || *sums[0].Score != 50.0 {
		t.Fatalf("unexpected agg summary (ungraded row must not enter denominator): %+v", sums[0])
	}

	out := report.Render(sums, "demo-agy modes=parallel,sequential", "lab")
	for _, want := range []string{
		"demo-agy modes=parallel,sequential",
		"parallel k=1: n=  2 | partial  50.00% | pass  50.0%",
		"ungraded 1",
		"fell back 1",
		"NOTE  at k=1 the parallel and sequential modes are the same procedure",
		"50.00 pt between them is therefore a NOISE FLOOR",
		"MIXED scoring units (criteria, points)",
		"selection chose a reference output on 1/1 tasks",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in rendered report:\n%s", want, out)
		}
	}
}
