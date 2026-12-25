package eval

import (
	"context"
	"fmt"
	"slices"

	"github.com/bdkaizer/cine-harness2go/internal/core/store"
)

// DiscoverRunsFromStore lists runs from SQLite ordered newest-first.
func DiscoverRunsFromStore(ctx context.Context, st *store.Store) ([]RunSummaryItem, error) {
	if st == nil {
		return nil, nil
	}
	recs, err := st.ListRuns(ctx, store.RunFilter{})
	if err != nil {
		return nil, err
	}
	items := make([]RunSummaryItem, 0, len(recs))
	for _, r := range recs {
		mean := 0.0
		if r.MeanScorePct != nil {
			mean = *r.MeanScorePct
		}
		items = append(items, RunSummaryItem{
			ID:          r.RunID,
			Kind:        r.Kind,
			Path:        r.Path,
			Suite:       r.Suite,
			Mode:        r.Mode,
			SolverModel: r.SolverModel,
			Tasks:       r.TasksTotal,
			Graded:      r.TasksGraded,
			MeanScore:   mean,
			DurationSec: r.DurationSec,
			UpdatedAt:   r.UpdatedAt,
		})
	}
	return items, nil
}

// LoadRunSnapshotFromStore reconstructs a RunSnapshot from SQLite by run_id.
func LoadRunSnapshotFromStore(ctx context.Context, st *store.Store, runID, label string) (RunSnapshot, error) {
	if st == nil {
		return RunSnapshot{}, fmt.Errorf("eval: store is nil")
	}
	rec, err := st.GetRun(ctx, runID)
	if err != nil {
		return RunSnapshot{}, fmt.Errorf("eval: load run %q from sqlite: %w", runID, err)
	}
	rows, err := st.ListTaskResults(ctx, runID)
	if err != nil {
		return RunSnapshot{}, fmt.Errorf("eval: load tasks for %q from sqlite: %w", runID, err)
	}
	lbl := label
	if lbl == "" {
		lbl = rec.Label
	}
	if lbl == "" {
		lbl = rec.RunID
	}
	snap := RunSnapshot{
		ID:            rec.RunID,
		Label:         lbl,
		Kind:          rec.Kind,
		Path:          rec.Path,
		Suite:         rec.Suite,
		Mode:          rec.Mode,
		K:             rec.K,
		Tag:           rec.Tag,
		SolverModel:   rec.SolverModel,
		ProposerModel: rec.ProposerModel,
		SelectorModel: rec.SelectorModel,
		LibraryRoot:   rec.LibraryRoot,
		StartedAt:     rec.StartedAt,
		FinishedAt:    rec.FinishedAt,
		DurationSec:   rec.DurationSec,
		TotalSpendUSD: rec.SpendUSD,
		Tasks:         make(map[string]TaskMetric, len(rows)),
	}
	findingsByTask := make(map[string][]TaskJudgeFinding)
	if allF, fErr := st.ListFindings(ctx, store.FindingFilter{RunID: runID}); fErr == nil {
		for _, f := range allF {
			findingsByTask[f.TaskID] = append(findingsByTask[f.TaskID], TaskJudgeFinding{
				Layer:        f.Layer,
				Axis:         f.Axis,
				RuleID:       f.RuleID,
				Severity:     f.Severity,
				File:         f.FilePath,
				Line:         f.LineNum,
				ReqRef:       f.ReqRef,
				Title:        f.Title,
				Detail:       f.Detail,
				SuggestedFix: f.SuggestedFix,
				TestName:     f.TestName,
				TestStatus:   f.TestStatus,
				TestCode:     f.TestCode,
				TestOutput:   f.TestOutput,
			})
		}
	}
	for _, tr := range rows {
		if !tr.Chosen {
			if _, exists := snap.Tasks[tr.TaskID]; exists {
				continue
			}
		}
		snap.Tasks[tr.TaskID] = TaskMetric{
			TaskID:          tr.TaskID,
			Domain:          tr.Domain,
			Label:           tr.Label,
			RunDir:          tr.RunDir,
			PatchPath:       tr.PatchPath,
			Branch:          tr.Branch,
			Graded:          tr.Graded,
			NPassed:         tr.NPassed,
			NCriteria:       tr.NCriteria,
			ScorePct:        tr.ScorePct,
			AllPass:         tr.AllPass,
			ChosenIsBase:    tr.ChosenIsBase,
			TestPassed:      tr.TestPassed,
			TestTotal:       tr.TestTotal,
			VetOK:           tr.VetOK,
			LintOK:          tr.LintOK,
			CIOK:            tr.CIOK,
			CoveragePct:     tr.CoveragePct,
			ProdLOC:         tr.ProdLOC,
			TestLOC:         tr.TestLOC,
			ChangedFiles:    tr.ChangedFiles,
			DurationSec:     tr.DurationSec,
			StaticBlocking:  tr.StaticBlocking,
			StaticAdvisory:  tr.StaticAdvisory,
			LLMJudgeModel:   tr.LLMJudgeModel,
			LLMJudgeVerdict: tr.LLMJudgeVerdict,
			LLMBlocking:     tr.LLMBlocking,
			LLMMinor:        tr.LLMMinor,
			FailFirstRepros: tr.FailFirstRepros,
			Findings:        findingsByTask[tr.TaskID],
			Error:           tr.Error,
		}
	}
	snap.TaskOrder = make([]string, 0, len(snap.Tasks))
	for tid := range snap.Tasks {
		snap.TaskOrder = append(snap.TaskOrder, tid)
	}
	slices.Sort(snap.TaskOrder)
	snap.Aggregate = computeAggregate(snap.Tasks, 0)
	return snap, nil
}
