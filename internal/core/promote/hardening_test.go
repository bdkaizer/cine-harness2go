package promote

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/bdkaizer/cine-harness2go/internal/core/eval"
)

func TestFilterCandidatesFailsClosed(t *testing.T) {
	boolFalse := false
	boolTrue := true
	zero := 0

	cands := []eval.LessonCandidate{
		{ID: "ungraded", TaskID: "t1", JudgeScore: nil},
		{ID: "ci-nil", TaskID: "t2", JudgeScore: &eval.LessonJudgeScore{Frac: 1.0, CIOK: nil, LLMJudgeVerdict: "pass"}},
		{ID: "ci-fail", TaskID: "t3", JudgeScore: &eval.LessonJudgeScore{Frac: 1.0, CIOK: &boolFalse, LLMJudgeVerdict: "pass"}},
		{ID: "llm-empty", TaskID: "t4", JudgeScore: &eval.LessonJudgeScore{Frac: 1.0, CIOK: &boolTrue, LLMJudgeVerdict: ""}},
		{ID: "good", TaskID: "t5", Lesson: "Keep checks strict.", ConfidenceLevel: "high", Edits: []eval.ComponentEdit{{Component: "guardrails.md", Verdict: "helped"}}, JudgeScore: &eval.LessonJudgeScore{Frac: 1.0, CIOK: &boolTrue, LLMJudgeVerdict: "pass"}},
	}
	pol := Policy{
		MinScoreFrac:        0.8,
		RequireCIPass:       true,
		RequireLLMJudgePass: true,
		MaxBlockingFindings: &zero,
		SelectedIDs:         []string{"ungraded", "ci-nil", "ci-fail", "llm-empty", "good"},
	}
	res := FilterCandidates(cands, pol)
	if len(res.Eligible) != 1 || res.Eligible[0].ID != "good" {
		t.Fatalf("eligible = %+v, want only [good]", res.Eligible)
	}
	if len(res.Skipped) != 4 {
		t.Fatalf("skipped = %d, want 4", len(res.Skipped))
	}
}

func TestApplyProposalRejectsTamperedAndNonStaged(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	target := filepath.Join(tmp, "target")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "system.md"), []byte("# Base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	promoRoot := filepath.Join(tmp, "promotions")
	prop, err := StagePruneProposal(ctx, StagePruneOptions{
		PromotionsRoot: promoRoot,
		TargetHarness:  target,
		RemoveLines:    map[string][]int{"system.md": {1}},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Tamper staged harness after staging; ApplyProposal must detect AfterHarnessFP mismatch.
	if err := os.WriteFile(filepath.Join(prop.StagedHarnessDir, "system.md"), []byte("# Tampered\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyProposal(ctx, promoRoot, prop.ID); err == nil {
		t.Fatalf("expected fingerprint mismatch error on tampered staged harness")
	}

	// Stage a clean proposal, apply, rollback, then ensure re-apply of rolled_back fails.
	prop2, err := StagePruneProposal(ctx, StagePruneOptions{
		PromotionsRoot: promoRoot,
		TargetHarness:  target,
		RemoveLines:    map[string][]int{"system.md": {1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyProposal(ctx, promoRoot, prop2.ID); err != nil {
		t.Fatalf("ApplyProposal failed: %v", err)
	}
	if _, err := RollbackProposal(promoRoot, prop2.ID); err != nil {
		t.Fatalf("RollbackProposal failed: %v", err)
	}
	if _, err := ApplyProposal(ctx, promoRoot, prop2.ID); err == nil {
		t.Fatalf("expected error re-applying rolled_back proposal")
	}
}
