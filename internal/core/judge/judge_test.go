package judge_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/bdkaizer/cine-harness2go/internal/bench/testfixture"
	"github.com/bdkaizer/cine-harness2go/internal/core/judge"
	"github.com/bdkaizer/cine-harness2go/internal/core/proposer"
	"github.com/bdkaizer/cine-harness2go/internal/core/schedule"
)

func TestFailedSelectionNeverJudgedAndRejudgeMergeSemantics(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	ad, err := testfixture.NewAdapter(root)
	if err != nil {
		t.Fatal(err)
	}
	tasks, _ := ad.Tasks("all")

	// 1. Failed selection is never judged (`test_failed_selection_is_never_judged`).
	failSelProp := testfixture.NewProposer()
	defer failSelProp.Cleanup()
	failSelProp.Interceptor = func(ctx context.Context, req proposer.CallRequest, next func(context.Context, proposer.CallRequest) (proposer.Reply, error)) (proposer.Reply, error) {
		if len(req.Label) >= 7 && req.Label[:7] == "select." {
			return proposer.Reply{}, &proposer.Error{Message: "selector down", Attempts: 2, CostUSD: 3.0}
		}
		return next(ctx, req)
	}
	// Note: in finals pool, selector failure falls back to agg1/c1 with sel.Fallback=true and sel.OK=false!
	if _, err := schedule.RunDomain(context.Background(), "accounting", tasks, 2, schedule.DomainOptions{
		Adapter:     ad,
		Prop:        failSelProp,
		RunsRoot:    ad.Spec().RunsRoot,
		LibraryRoot: filepath.Join(root, "library", "k2"),
	}); err != nil {
		t.Fatal(err)
	}

	scoreCalls := 0
	ad.ScoreHook = func(context.Context, string, string) (map[string]any, error) {
		scoreCalls++
		return map[string]any{"n_passed": 1, "n_criteria": 1}, nil
	}
	nsDir2 := filepath.Join(ad.Spec().RunsRoot, "demo-agy-agg2")
	sels2, err := judge.CollectSelections(nsDir2, []string{"agg", "seq"})
	if err != nil {
		t.Fatal(err)
	}
	rows2 := judge.Selections(context.Background(), ad, sels2, 4)
	if scoreCalls != 0 {
		t.Fatalf("expected 0 Score calls on non-OK selections, got %d", scoreCalls)
	}
	for _, r := range rows2 {
		if r.Graded() || r.NPassed != nil {
			t.Fatalf("expected ungraded row for failed selection, got %+v", r)
		}
	}

	// 2. Failed re-judge keeps grade ONLY for the exact same selection (`test_failed_rejudge_keeps_grade_only_for_same_selection` #45).
	goodProp := testfixture.NewProposer()
	defer goodProp.Cleanup()
	if _, err := schedule.RunDomain(context.Background(), "accounting", tasks, 1, schedule.DomainOptions{
		Adapter:     ad,
		Prop:        goodProp,
		RunsRoot:    ad.Spec().RunsRoot,
		LibraryRoot: filepath.Join(root, "library", "k1"),
	}); err != nil {
		t.Fatal(err)
	}
	nsDir1 := filepath.Join(ad.Spec().RunsRoot, "demo-agy-agg1")
	firstSels, err := judge.CollectSelections(nsDir1, []string{"agg"})
	if err != nil || len(firstSels) != 2 {
		t.Fatalf("CollectSelections failed: (%+v, %v)", firstSels, err)
	}

	ad.ScoreHook = func(context.Context, string, string) (map[string]any, error) {
		return map[string]any{"n_passed": 1, "n_criteria": 1}, nil
	}
	graded := judge.Selections(context.Background(), ad, firstSels, 2)

	// Re-judge while judge endpoint is down -> Merge keeps existing grades for identical (RunID, SelectedAt)!
	ad.ScoreHook = func(context.Context, string, string) (map[string]any, error) {
		return nil, errors.New("judge endpoint unavailable")
	}
	failed := judge.Selections(context.Background(), ad, firstSels, 2)
	mergedSame := judge.Merge(graded, failed)
	for _, r := range mergedSame {
		if !r.Graded() {
			t.Fatalf("expected Merge to preserve grade for unchanged selection, got %+v", r)
		}
	}

	// Re-run ledger-1 (unlinking answer.txt creates a fresh SelectedAt under the same RunID!) -> failed re-judge MUST invalidate ledger-1's stale grade while keeping ledger-2's grade!
	if err := os.Remove(filepath.Join(firstSels[0].ChosenRunDir, "answer.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := schedule.RunDomain(context.Background(), "accounting", tasks, 1, schedule.DomainOptions{
		Adapter:     ad,
		Prop:        goodProp,
		RunsRoot:    ad.Spec().RunsRoot,
		LibraryRoot: filepath.Join(root, "library", "k1"),
	}); err != nil {
		t.Fatal(err)
	}
	againSels, err := judge.CollectSelections(nsDir1, []string{"agg"})
	if err != nil {
		t.Fatal(err)
	}
	if againSels[0].ChosenRunID != firstSels[0].ChosenRunID || againSels[0].SelectedAt == firstSels[0].SelectedAt {
		t.Fatalf("expected same RunID and updated SelectedAt on re-run ledger-1: %+v vs %+v", againSels[0], firstSels[0])
	}
	failedAgain := judge.Selections(context.Background(), ad, againSels, 2)
	mergedAfterRerun := judge.Merge(graded, failedAgain)
	if mergedAfterRerun[0].Graded() || !mergedAfterRerun[1].Graded() {
		t.Fatalf("expected ledger-1 ungraded and ledger-2 graded, got %+v", mergedAfterRerun)
	}

	// Round-trip Write + LoadRows + JudgeBases.
	judgedPath := filepath.Join(nsDir1, "judged.json")
	if err := judge.Write(graded, judgedPath); err != nil {
		t.Fatal(err)
	}
	loaded, err := judge.LoadRows(judgedPath)
	if err != nil || len(loaded) != 2 || !loaded[0].Graded() {
		t.Fatalf("LoadRows round-trip failed: (%+v, %v)", loaded, err)
	}
	ad.ScoreHook = nil
	var buf bytes.Buffer
	code, err := judge.Bases(context.Background(), ad, nsDir1, &buf)
	if err != nil || code != 0 {
		t.Fatalf("JudgeBases failed: (code=%d, err=%v)", code, err)
	}
}
