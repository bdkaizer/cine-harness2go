package eval_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bdkaizer/cine-harness2go/internal/core/eval"
	"github.com/bdkaizer/cine-harness2go/internal/core/store"
)

func TestComputeUtilityReportMetricsAndPruneCandidates(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := t.TempDir()

	// Create a minimal target harness with one used skill and one unused skill.
	harnessDir := filepath.Join(tmp, "harness")
	writeFile := func(rel, body string) {
		t.Helper()
		full := filepath.Join(harnessDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("system.md", "# System\n")
	writeFile("guardrails.md", "- When editing options, activate the `used-skill` skill.\n- When editing legacy, activate the `dead-skill` skill.\n")
	writeFile("memory.md", "# Memory\n")
	writeFile("tool_guidance.md", "# Tools\n")
	writeFile("skills/used-skill/SKILL.md", "---\nname: used-skill\ndescription: Used skill\n---\nBody\n")
	writeFile("skills/dead-skill/SKILL.md", "---\nname: dead-skill\ndescription: Dead skill\n---\nUnused body\n")

	st, err := store.Open(filepath.Join(tmp, "charness.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	// Seed 1 applied promotion for used-skill and dead-skill.
	if err := st.UpsertPromotionLedger(ctx, store.PromotionLedgerRecord{
		Timestamp:     "2026-12-20T00:00:00Z",
		Action:        "apply",
		ProposalID:    "promo-1",
		Mode:          "direct",
		LessonIDs:     []string{"lesson-used", "lesson-dead"},
		ChangedFiles:  []string{"skills/used-skill/SKILL.md", "skills/dead-skill/SKILL.md"},
		AlwaysOnBytes: 400,
	}); err != nil {
		t.Fatal(err)
	}
	_ = st.UpsertLesson(ctx, store.LessonRecord{LessonID: "lesson-used", Domain: "runtime", Lesson: "Use option chaining", PromotedProposalID: "promo-1"})
	_ = st.UpsertLesson(ctx, store.LessonRecord{LessonID: "lesson-dead", Domain: "runtime", Lesson: "Legacy dead rule", PromotedProposalID: "promo-1"})

	// Seed 1 pre-promotion failing task and 4 post-promotion tasks (3 activating used-skill, 0 activating dead-skill).
	score100 := 100.0
	score50 := 50.0
	cov90 := 90.0
	cov70 := 70.0
	_ = st.UpsertRun(ctx, store.RunRecord{RunID: "run-pre", Kind: "work", Origin: "local-work", UpdatedAt: "2026-12-19T00:00:00Z"})
	_ = st.UpsertTaskResult(ctx, store.TaskResultRecord{
		RunID: "run-pre", TaskID: "t-pre", Label: "fast", Domain: "runtime",
		Chosen: true, Graded: true, AllPass: false, ScorePct: &score50, CoveragePct: &cov70, UpdatedAt: "2026-12-19T00:00:00Z",
	})
	_ = st.UpsertRun(ctx, store.RunRecord{RunID: "run-post", Kind: "work", Origin: "local-work", UpdatedAt: "2026-12-25T00:00:00Z"})
	for i, tid := range []string{"t1", "t2", "t3", "t4"} {
		pass := i < 3
		sc := &score100
		if !pass {
			sc = &score50
		}
		_ = st.UpsertTaskResult(ctx, store.TaskResultRecord{
			RunID: "run-post", TaskID: tid, Label: "fast", Domain: "runtime",
			Chosen: true, Graded: true, AllPass: pass, ScorePct: sc, CoveragePct: &cov90, UpdatedAt: "2026-12-25T00:00:00Z",
		})
		if i < 3 {
			_ = st.ReplaceTaskComponentUsage(ctx, "run-post", tid, "fast", []store.ComponentUsageRecord{
				{ComponentPath: "skills/used-skill/SKILL.md", Kind: "skill", CallCount: 2, FirstStep: 3, RecordedAt: "2026-12-25T00:00:00Z"},
			})
			_ = st.ReplaceTaskLessonUsage(ctx, "run-post", tid, "fast", "activated_component", []store.LessonUsageRecord{
				{LessonID: "lesson-used", ProposalID: "promo-1", ComponentPath: "skills/used-skill/SKILL.md", UsageKind: "activated_component", CallCount: 2, RecordedAt: "2026-12-25T00:00:00Z"},
			})
		}
	}

	rep, err := eval.ComputeUtilityReport(ctx, st, eval.UtilityOptions{
		TargetHarness:    harnessDir,
		MinEligibleTasks: 4,
	})
	if err != nil {
		t.Fatalf("ComputeUtilityReport: %v", err)
	}
	if rep.TotalTasks != 5 || rep.TotalPromotedLessons != 2 {
		t.Fatalf("unexpected totals: %+v", rep)
	}

	byComp := make(map[string]eval.ComponentUtility)
	for _, c := range rep.Components {
		byComp[c.ComponentPath] = c
	}
	used := byComp["skills/used-skill/SKILL.md"]
	if used.Tag != "high_value" || used.ActivatedTasks != 3 || used.TotalCalls != 6 || used.TriggerLineNum != 1 {
		t.Fatalf("unexpected used-skill utility: %+v", used)
	}
	dead := byComp["skills/dead-skill/SKILL.md"]
	if dead.Tag != "unused_prune_candidate" || dead.ActivatedTasks != 0 || dead.TriggerLineNum != 2 || dead.TriggerLineBytes == 0 {
		t.Fatalf("unexpected dead-skill utility: %+v", dead)
	}
	if len(rep.PruneCandidates) != 1 || rep.PruneCandidates[0].ComponentPath != "skills/dead-skill/SKILL.md" {
		t.Fatalf("PruneCandidates = %+v", rep.PruneCandidates)
	}
	if len(rep.Promotions) != 1 || rep.Promotions[0].PreTasks != 1 || rep.Promotions[0].PostTasks != 4 || rep.Promotions[0].DeltaAllPassPct == nil || *rep.Promotions[0].DeltaAllPassPct <= 0 {
		t.Fatalf("unexpected promotion cohort impact: %+v", rep.Promotions)
	}

	md := eval.RenderUtilityMarkdown(rep)
	if !strings.Contains(md, "used-skill") || !strings.Contains(md, "Unused Prune Candidates") || !strings.Contains(md, "promo-1") {
		t.Fatalf("unexpected rendered markdown:\n%s", md)
	}
}
