package promote_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bdkaizer/cine-harness2go/internal/core/eval"
	"github.com/bdkaizer/cine-harness2go/internal/core/promote"
	"github.com/bdkaizer/cine-harness2go/internal/core/proposer"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
)

func TestFilterStageApplyAndRollbackDirect(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	tmp := t.TempDir()
	surf := tree.AgySurface()

	// Create a minimal valid base harness.
	targetHarness := filepath.Join(tmp, "base-harness")
	baseTree := tree.Tree{
		"system.md":        "# Base System\nFollow Go conventions.\n",
		"guardrails.md":    "# Guardrails\n- Keep diffs small.\n",
		"memory.md":        "# Memory\n",
		"tool_guidance.md": "# Tools\n",
	}
	if err := tree.WriteTree(surf, baseTree, targetHarness, false); err != nil {
		t.Fatal(err)
	}

	// Create a learned library harness that adds a validated skill.
	candHarness := filepath.Join(tmp, "lib-harness")
	candTree := tree.Tree{
		"system.md":               baseTree["system.md"],
		"guardrails.md":           baseTree["guardrails.md"],
		"memory.md":               baseTree["memory.md"],
		"tool_guidance.md":        baseTree["tool_guidance.md"],
		"skills/go-math/SKILL.md": "---\nname: go-math\ndescription: Numeric invariants for Go math packages\n---\n\nCheck NaN/Inf inputs.\n",
	}
	if err := tree.WriteTree(surf, candTree, candHarness, true); err != nil {
		t.Fatal(err)
	}

	ciTrue := true
	ciFalse := false
	cands := []eval.LessonCandidate{
		{
			ID:              "lib/agg/math/t1",
			Domain:          "math",
			TaskID:          "t1",
			TaskSlug:        "t1",
			HarnessDir:      candHarness,
			Cue:             "Writing Go numeric transforms.",
			Lesson:          "Validate finite inputs and test singular boundaries.",
			Evidence:        "2/2 separation.",
			Confidence:      "high",
			ConfidenceLevel: "high",
			Edits: []eval.ComponentEdit{
				{Component: "skills/go-math/SKILL.md", Verdict: "helped", Change: "Added go-math skill"},
			},
			JudgeScore:    &eval.LessonJudgeScore{NPassed: 10, NCriteria: 10, Frac: 1.0, AllPass: true, CIOK: &ciTrue},
			ModifiedFiles: eval.DiffHarnessTrees(baseTree, candTree, []string{"*/README.md"}),
		},
		{
			ID:              "lib/agg/math/t2-bad",
			Domain:          "math",
			TaskID:          "t2",
			TaskSlug:        "t2",
			HarnessDir:      candHarness,
			ConfidenceLevel: "high",
			Edits:           []eval.ComponentEdit{{Component: "system.md", Verdict: "helped"}},
			JudgeScore:      &eval.LessonJudgeScore{NPassed: 5, NCriteria: 10, Frac: 0.5, AllPass: false, CIOK: &ciFalse},
		},
	}

	pol := promote.Policy{
		TargetHarness:       targetHarness,
		Mode:                "direct",
		MinScoreFrac:        0.95,
		RequireCIPass:       true,
		AllowedVerdicts:     []string{"helped"},
		MinConfidence:       "medium",
		AlwaysOnBudgetBytes: 22000,
		ExcludePaths:        []string{"*/README.md"},
	}

	filtered := promote.FilterCandidates(cands, pol)
	if len(filtered.Eligible) != 1 || len(filtered.Skipped) != 1 {
		t.Fatalf("unexpected filter result: %+v", filtered)
	}

	promoRoot := filepath.Join(tmp, "promotions")
	prop, err := promote.StageProposal(ctx, promote.StageOptions{
		PromotionsRoot: promoRoot,
		Policy:         pol,
		Candidates:     filtered.Eligible,
	})
	if err != nil {
		t.Fatalf("StageProposal: %v", err)
	}
	if !prop.Validation.Valid {
		t.Fatalf("expected valid staged proposal, errors=%v", prop.Validation.Errors)
	}
	if prop.Status != "staged" || len(prop.Diffs) < 1 {
		t.Fatalf("unexpected staged proposal: %+v", prop)
	}

	// Apply proposal atomically.
	applied, err := promote.ApplyProposal(ctx, promoRoot, prop.ID)
	if err != nil {
		t.Fatalf("ApplyProposal: %v", err)
	}
	if applied.Status != "applied" {
		t.Fatalf("status=%q want applied", applied.Status)
	}
	if _, err := os.Stat(filepath.Join(targetHarness, "skills", "go-math", "SKILL.md")); err != nil {
		t.Fatalf("expected promoted skill in targetHarness: %v", err)
	}
	// Guardrails should have autotrigger line added.
	grBytes, err := os.ReadFile(filepath.Join(targetHarness, "guardrails.md"))
	if err != nil || !strings.Contains(string(grBytes), "go-math") {
		t.Fatalf("expected autotrigger for go-math in guardrails.md, got %q", string(grBytes))
	}

	// Rollback restores original targetHarness cleanly.
	rolled, err := promote.RollbackProposal(promoRoot, prop.ID)
	if err != nil {
		t.Fatalf("RollbackProposal: %v", err)
	}
	if rolled.Status != "rolled_back" {
		t.Fatalf("status=%q want rolled_back", rolled.Status)
	}
	if _, err := os.Stat(filepath.Join(targetHarness, "skills", "go-math", "SKILL.md")); !os.IsNotExist(err) {
		t.Fatalf("expected promoted skill removed after rollback, err=%v", err)
	}

	ledger, err := promote.LoadLedger(promoRoot)
	if err != nil || len(ledger) != 2 || ledger[0].Action != "apply" || ledger[1].Action != "rollback" {
		t.Fatalf("unexpected ledger: %+v err=%v", ledger, err)
	}
}

type mockCurator struct {
	editFn func(ctxDir string) (string, error)
}

func (m *mockCurator) Call(_ context.Context, req proposer.CallRequest) (proposer.Reply, error) {
	if req.Harvest != "context/harness" {
		return proposer.Reply{OK: false, Error: "unexpected harvest path: " + req.Harvest}, nil
	}
	ws, err := m.editFn(req.ContextDir)
	if err != nil {
		return proposer.Reply{OK: false, Error: err.Error()}, err
	}
	return proposer.Reply{
		Label:         req.Label,
		OK:            true,
		Text:          "Distilled general Go numeric rule into guardrails.md.",
		WorkspacePath: ws,
	}, nil
}

func (m *mockCurator) Calls() []proposer.Reply { return nil }

func TestStageCuratorModeAndValidationGate(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	tmp := t.TempDir()
	surf := tree.AgySurface()

	targetHarness := filepath.Join(tmp, "base")
	baseTree := tree.Tree{
		"system.md":        "# System\n",
		"guardrails.md":    "# Guardrails\n",
		"memory.md":        "# Memory\n",
		"tool_guidance.md": "# Tools\n",
	}
	if err := tree.WriteTree(surf, baseTree, targetHarness, false); err != nil {
		t.Fatal(err)
	}

	// Curator writes an oversized always-on file -> must fail validation & block apply.
	badCurator := &mockCurator{
		editFn: func(ctxDir string) (string, error) {
			hDir := filepath.Join(ctxDir, "harness")
			if err := os.WriteFile(filepath.Join(hDir, "guardrails.md"), []byte(strings.Repeat("x", 500)), 0o644); err != nil {
				return "", err
			}
			// Copy out because stageCurator defers removing ctxDir.
			// Proposer Harvest="context/harness" returns the harvested harness root directly.
			outWS := filepath.Join(tmp, "curator-out")
			if err := os.MkdirAll(outWS, 0o755); err != nil {
				return "", err
			}
			tr, _, err := tree.ReadTree(surf, hDir)
			if err != nil {
				return "", err
			}
			if err := tree.WriteTree(surf, tr, outWS, false); err != nil {
				return "", err
			}
			return outWS, nil
		},
	}

	promoRoot := filepath.Join(tmp, "promotions")
	prop, err := promote.StageProposal(ctx, promote.StageOptions{
		PromotionsRoot: promoRoot,
		Policy: promote.Policy{
			TargetHarness:       targetHarness,
			Mode:                "curator",
			AlwaysOnBudgetBytes: 100, // Tight budget triggers validation failure.
		},
		Candidates: []eval.LessonCandidate{
			{ID: "c1", Lesson: "Keep code clean", ConfidenceLevel: "high"},
		},
		Curator: badCurator,
	})
	if err != nil {
		t.Fatalf("StageProposal curator: %v", err)
	}
	if prop.Validation.Valid {
		t.Fatalf("expected validation failure for over-budget always-on files")
	}
	if _, err := promote.ApplyProposal(ctx, promoRoot, prop.ID); err == nil {
		t.Fatalf("expected ApplyProposal to block invalid proposal")
	}
}

func TestStagePruneApplyRollbackAndDismiss(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	tmp := t.TempDir()
	surf := tree.AgySurface()

	targetHarness := filepath.Join(tmp, "base")
	baseTree := tree.Tree{
		"system.md":                 "# System\n",
		"guardrails.md":             "# Guardrails\n- Keep rule A.\n- Remove obsolete rule B.\n- When checking math, activate the `old-skill` skill.\n",
		"memory.md":                 "# Memory\n",
		"tool_guidance.md":          "# Tools\n",
		"skills/old-skill/SKILL.md": "---\nname: old-skill\ndescription: Old skill\n---\n\nOld rule.\n",
	}
	if err := tree.WriteTree(surf, baseTree, targetHarness, false); err != nil {
		t.Fatal(err)
	}

	promoRoot := filepath.Join(tmp, "promotions")
	prop, err := promote.StagePruneProposal(ctx, promote.StagePruneOptions{
		PromotionsRoot: promoRoot,
		TargetHarness:  targetHarness,
		DeleteFiles:    []string{"skills/old-skill/SKILL.md"},
		RemoveLines:    map[string][]int{"guardrails.md": {3, 4}},
		Rationale:      "Drop obsolete rule B and old-skill",
	})
	if err != nil {
		t.Fatalf("StagePruneProposal: %v", err)
	}
	if prop.Mode != "prune" || !prop.Validation.Valid || prop.Validation.AlwaysOnBytesAfter >= prop.Validation.AlwaysOnBytesBefore {
		t.Fatalf("unexpected prune proposal: %+v", prop)
	}

	applied, err := promote.ApplyProposal(ctx, promoRoot, prop.ID)
	if err != nil || applied.Status != "applied" {
		t.Fatalf("ApplyProposal prune failed: %+v err=%v", applied, err)
	}
	if _, err := os.Stat(filepath.Join(targetHarness, "skills", "old-skill", "SKILL.md")); !os.IsNotExist(err) {
		t.Fatalf("expected old-skill deleted after apply")
	}
	grAfter, _ := os.ReadFile(filepath.Join(targetHarness, "guardrails.md"))
	if strings.Contains(string(grAfter), "Remove obsolete rule B") {
		t.Fatalf("expected pruned rule removed from guardrails.md, got %q", string(grAfter))
	}

	rolled, err := promote.RollbackProposal(promoRoot, prop.ID)
	if err != nil || rolled.Status != "rolled_back" {
		t.Fatalf("RollbackProposal prune failed: %+v err=%v", rolled, err)
	}
	if _, err := os.Stat(filepath.Join(targetHarness, "skills", "old-skill", "SKILL.md")); err != nil {
		t.Fatalf("expected old-skill restored after rollback: %v", err)
	}

	// Dismiss / restore lessons.
	ids, err := promote.SetLessonDismissed(promoRoot, "lib/agg/math/t1", true)
	if err != nil || len(ids) != 1 || ids[0] != "lib/agg/math/t1" {
		t.Fatalf("dismiss failed: ids=%v err=%v", ids, err)
	}
	ids, err = promote.SetLessonDismissed(promoRoot, "lib/agg/math/t1", false)
	if err != nil || len(ids) != 0 {
		t.Fatalf("restore failed: ids=%v err=%v", ids, err)
	}
}

func TestFilterCandidatesEnforcesLayeredJudgeGates(t *testing.T) {
	t.Parallel()
	ciOK := true
	maxZero := 0
	cands := []eval.LessonCandidate{
		{
			ID: "clean-1", ConfidenceLevel: "high", Lesson: "Clean lesson",
			JudgeScore: &eval.LessonJudgeScore{NPassed: 10, NCriteria: 10, Frac: 1.0, AllPass: true, CIOK: &ciOK, LLMJudgeVerdict: "pass"},
		},
		{
			ID: "ff-defect", ConfidenceLevel: "high", Lesson: "Had fail-first defect",
			JudgeScore: &eval.LessonJudgeScore{NPassed: 10, NCriteria: 10, Frac: 1.0, AllPass: true, CIOK: &ciOK, FailFirstRepros: 1, LLMJudgeVerdict: "fail"},
		},
		{
			ID: "static-block", ConfidenceLevel: "high", Lesson: "Had AP-01",
			JudgeScore: &eval.LessonJudgeScore{NPassed: 10, NCriteria: 10, Frac: 1.0, AllPass: true, CIOK: &ciOK, StaticBlocking: 1},
		},
	}

	got := promote.FilterCandidates(cands, promote.Policy{
		MinScoreFrac:        0.95,
		RequireCIPass:       true,
		RequireCleanStatic:  true,
		RequireLLMJudgePass: true,
		MaxBlockingFindings: &maxZero,
		MinConfidence:       "medium",
	})
	if len(got.Eligible) != 1 || got.Eligible[0].ID != "clean-1" {
		t.Fatalf("Eligible = %+v, want only clean-1 (skipped=%+v)", got.Eligible, got.Skipped)
	}
	if len(got.Skipped) != 2 {
		t.Fatalf("Skipped = %+v, want 2", got.Skipped)
	}
}
