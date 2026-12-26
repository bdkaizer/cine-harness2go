package eval

import (
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/fsx"
)

// CompareRuns aligns two or more RunSnapshots across all tasks, picks per-task
// best runs, and checks regression thresholds against the first run (baseline).
func CompareRuns(runs []RunSnapshot, opts CompareOptions) ComparisonReport {
	now := time.Now().UTC()
	rep := ComparisonReport{
		ID:        "eval-" + now.Format("20060102T150405Z"),
		CreatedAt: now.Format(time.RFC3339),
		Runs:      make([]RunSnapshot, len(runs)),
	}
	copy(rep.Runs, runs)

	// Deduplicate labels if two runs have the same default label.
	seenLabel := make(map[string]int, len(rep.Runs))
	for i := range rep.Runs {
		lbl := strings.TrimSpace(rep.Runs[i].Label)
		if lbl == "" {
			lbl = rep.Runs[i].ID
		}
		seenLabel[lbl]++
		if seenLabel[lbl] > 1 {
			lbl = fmt.Sprintf("%s#%d", lbl, seenLabel[lbl])
		}
		rep.Runs[i].Label = lbl
	}

	taskSet := make(map[string]string) // taskID -> domain
	for _, r := range rep.Runs {
		for _, tid := range r.TaskOrder {
			if _, ok := taskSet[tid]; !ok || taskSet[tid] == "" {
				taskSet[tid] = r.Tasks[tid].Domain
			}
		}
		for tid, tm := range r.Tasks {
			if _, ok := taskSet[tid]; !ok || taskSet[tid] == "" {
				taskSet[tid] = tm.Domain
			}
		}
	}
	for tid := range taskSet {
		rep.TaskOrder = append(rep.TaskOrder, tid)
	}
	slices.Sort(rep.TaskOrder)

	for _, tid := range rep.TaskOrder {
		row := ComparisonRow{
			TaskID: tid,
			Domain: taskSet[tid],
			Cells:  make(map[string]TaskMetric, len(rep.Runs)),
		}
		bestLabel := ""
		var bestMetric TaskMetric
		hasBest := false

		for _, r := range rep.Runs {
			tm, ok := r.Tasks[tid]
			if !ok {
				continue
			}
			row.Cells[r.Label] = tm
			if !hasBest || isBetterTaskMetric(tm, bestMetric) {
				bestMetric = tm
				bestLabel = r.Label
				hasBest = true
			}
		}
		row.BestLabel = bestLabel

		// Regression checks against baseline (rep.Runs[0]) and policy thresholds.
		if len(rep.Runs) > 0 {
			baseRun := rep.Runs[0]
			baseCell, hasBase := row.Cells[baseRun.Label]
			for i := 0; i < len(rep.Runs); i++ {
				curRun := rep.Runs[i]
				curCell, hasCur := row.Cells[curRun.Label]
				if !hasCur {
					continue
				}
				if opts.MinCoveragePct > 0 && curCell.CoveragePct != nil && *curCell.CoveragePct < opts.MinCoveragePct {
					rep.Regressions = append(rep.Regressions, RegressionFinding{
						TaskID:   tid,
						RunLabel: curRun.Label,
						Kind:     "low_coverage",
						Detail:   fmt.Sprintf("coverage %.1f%% < threshold %.1f%%", *curCell.CoveragePct, opts.MinCoveragePct),
					})
				}
				if curCell.StaticBlocking > 0 {
					rep.Regressions = append(rep.Regressions, RegressionFinding{
						TaskID:   tid,
						RunLabel: curRun.Label,
						Kind:     "static_antipattern",
						Detail:   fmt.Sprintf("%d blocking Layer 2 static anti-pattern finding(s)", curCell.StaticBlocking),
					})
				}
				if curCell.FailFirstRepros > 0 {
					rep.Regressions = append(rep.Regressions, RegressionFinding{
						TaskID:   tid,
						RunLabel: curRun.Label,
						Kind:     "fail_first_defect",
						Detail:   fmt.Sprintf("%d confirmed fail-first adversarial -race defect(s)", curCell.FailFirstRepros),
					})
				} else if curCell.LLMBlocking > 0 {
					rep.Regressions = append(rep.Regressions, RegressionFinding{
						TaskID:   tid,
						RunLabel: curRun.Label,
						Kind:     "llm_blocking_finding",
						Detail:   fmt.Sprintf("%d Layer 3 rubric blocking finding(s) (verdict=%s)", curCell.LLMBlocking, curCell.LLMJudgeVerdict),
					})
				}
				if i == 0 || !hasBase {
					continue
				}
				if baseCell.CIOK != nil && *baseCell.CIOK && curCell.CIOK != nil && !*curCell.CIOK {
					rep.Regressions = append(rep.Regressions, RegressionFinding{
						TaskID:   tid,
						RunLabel: curRun.Label,
						Kind:     "ci_regression",
						Detail:   fmt.Sprintf("CI regressed from pass (%s) to fail (%s)", baseRun.Label, curRun.Label),
					})
				}
				if baseCell.ScorePct != nil && curCell.ScorePct != nil {
					drop := *baseCell.ScorePct - *curCell.ScorePct
					if drop > opts.MaxScoreRegressionPct {
						rep.Regressions = append(rep.Regressions, RegressionFinding{
							TaskID:   tid,
							RunLabel: curRun.Label,
							Kind:     "score_regression",
							Detail:   fmt.Sprintf("score dropped %.2f%% (%.2f%% -> %.2f%% vs %s)", drop, *baseCell.ScorePct, *curCell.ScorePct, baseRun.Label),
						})
					}
				}
			}
		}
		rep.Rows = append(rep.Rows, row)
	}
	return rep
}

func isBetterTaskMetric(a, b TaskMetric) bool {
	// 1. Graded beats ungraded.
	if a.Graded != b.Graded {
		return a.Graded
	}
	// 2. Higher score beats lower score.
	sa, sb := 0.0, 0.0
	if a.ScorePct != nil {
		sa = *a.ScorePct
	}
	if b.ScorePct != nil {
		sb = *b.ScorePct
	}
	if sa != sb {
		return sa > sb
	}
	// 3. Passing CI beats failing CI.
	ca := a.CIOK != nil && *a.CIOK
	cb := b.CIOK != nil && *b.CIOK
	if ca != cb {
		return ca
	}
	// 4. Fewer confirmed fail-first defects beats more.
	if a.FailFirstRepros != b.FailFirstRepros {
		return a.FailFirstRepros < b.FailFirstRepros
	}
	// 5. Fewer blocking static + LLM findings beats more.
	ab := a.StaticBlocking + a.LLMBlocking
	bb := b.StaticBlocking + b.LLMBlocking
	if ab != bb {
		return ab < bb
	}
	// 6. Higher coverage beats lower coverage.
	if a.CoveragePct != nil && b.CoveragePct != nil && *a.CoveragePct != *b.CoveragePct {
		return *a.CoveragePct > *b.CoveragePct
	}
	// 7. Faster positive duration wins tiebreak.
	if a.DurationSec > 0 && b.DurationSec > 0 && a.DurationSec != b.DurationSec {
		return a.DurationSec < b.DurationSec
	}
	return false
}

// RenderMarkdown renders a ComparisonReport into a readable GitHub-flavored Markdown report.
func RenderMarkdown(rep ComparisonReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Eval Comparison Report (`%s`)\n\n", rep.ID)
	fmt.Fprintf(&b, "- **Generated:** %s\n", rep.CreatedAt)
	fmt.Fprintf(&b, "- **Runs compared:** %d\n\n", len(rep.Runs))

	// Run overview table.
	b.WriteString("## 1. Run Summary\n\n")
	b.WriteString("| Run | Kind | Mode | Model | Graded | Mean Score | CI Pass | Mean Cov | Total Tests | Prod LOC | Wall Clock |\n")
	b.WriteString("| :--- | :--- | :--- | :--- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |\n")
	for _, r := range rep.Runs {
		ms := "n/a"
		if r.Aggregate.MeanScorePct != nil {
			ms = fmt.Sprintf("%.2f%%", *r.Aggregate.MeanScorePct)
		}
		mc := "n/a"
		if r.Aggregate.MeanCoveragePct != nil {
			mc = fmt.Sprintf("%.1f%%", *r.Aggregate.MeanCoveragePct)
		}
		ci := "n/a"
		if r.Aggregate.CITotalCount > 0 {
			ci = fmt.Sprintf("%d/%d", r.Aggregate.CIPassCount, r.Aggregate.CITotalCount)
		}
		dur := formatDuration(r.DurationSec)
		fmt.Fprintf(&b, "| `%s` | %s | %s | `%s` | %d/%d | %s | %s | %s | %d | %d | %s |\n",
			r.Label, r.Kind, r.Mode, r.SolverModel,
			r.Aggregate.NGraded, r.Aggregate.NTasks,
			ms, ci, mc, r.Aggregate.TotalTests, r.Aggregate.TotalProdLOC, dur)
	}

	// Task-by-task matrix.
	b.WriteString("\n## 2. Per-Task Comparison\n\n")
	b.WriteString("| Task | Domain |")
	for _, r := range rep.Runs {
		fmt.Fprintf(&b, " `%s` |", r.Label)
	}
	b.WriteString(" Best |\n| :--- | :--- |")
	for range rep.Runs {
		b.WriteString(" :--- |")
	}
	b.WriteString(" :--- |\n")

	for _, row := range rep.Rows {
		fmt.Fprintf(&b, "| `%s` | %s |", row.TaskID, row.Domain)
		for _, r := range rep.Runs {
			cell, ok := row.Cells[r.Label]
			if !ok {
				b.WriteString(" — |")
				continue
			}
			b.WriteString(" " + formatCellBrief(cell) + " |")
		}
		best := "—"
		if row.BestLabel != "" {
			best = "`" + row.BestLabel + "`"
		}
		fmt.Fprintf(&b, " %s |\n", best)
	}

	if len(rep.Regressions) > 0 {
		b.WriteString("\n## 3. Threshold & Regression Findings\n\n")
		for _, f := range rep.Regressions {
			fmt.Fprintf(&b, "- **[%s]** `%s` (`%s`): %s\n", f.Kind, f.TaskID, f.RunLabel, f.Detail)
		}
	}
	return b.String()
}

func formatCellBrief(c TaskMetric) string {
	var parts []string
	if c.Graded && c.ScorePct != nil {
		parts = append(parts, fmt.Sprintf("**%.1f%%** (%d/%d)", *c.ScorePct, c.NPassed, c.NCriteria))
	} else if c.Error != "" {
		parts = append(parts, "ERR")
	} else {
		parts = append(parts, "ungraded")
	}
	if c.CIOK != nil {
		if *c.CIOK {
			parts = append(parts, "CI:ok")
		} else {
			parts = append(parts, "CI:FAIL")
		}
	}
	if c.CoveragePct != nil {
		parts = append(parts, fmt.Sprintf("cov:%.1f%%", *c.CoveragePct))
	}
	if c.StaticBlocking > 0 {
		parts = append(parts, fmt.Sprintf("L2:%d!", c.StaticBlocking))
	}
	if c.LLMJudgeVerdict != "" {
		if c.FailFirstRepros > 0 {
			parts = append(parts, fmt.Sprintf("FF:%d!", c.FailFirstRepros))
		} else {
			parts = append(parts, "L3:"+c.LLMJudgeVerdict)
		}
	}
	if c.ProdLOC > 0 {
		parts = append(parts, fmt.Sprintf("%d LOC", c.ProdLOC))
	}
	if c.DurationSec > 0 {
		parts = append(parts, formatDuration(c.DurationSec))
	}
	return strings.Join(parts, " · ")
}

func formatDuration(sec float64) string {
	if sec <= 0 {
		return "—"
	}
	d := time.Duration(sec * float64(time.Second)).Round(time.Second)
	return d.String()
}

// SaveReport persists eval_report.json and eval_report.md under `<outDir>/<rep.ID>/`.
func SaveReport(outDir string, rep ComparisonReport) (jsonPath, mdPath string, err error) {
	dir := filepath.Join(outDir, rep.ID)
	jsonPath = filepath.Join(dir, "eval_report.json")
	mdPath = filepath.Join(dir, "eval_report.md")

	enc, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return "", "", err
	}
	if err := fsx.AtomicWrite(jsonPath, append(enc, '\n'), 0o644); err != nil {
		return "", "", err
	}
	md := RenderMarkdown(rep)
	if err := fsx.AtomicWrite(mdPath, []byte(md), 0o644); err != nil {
		return "", "", err
	}
	return jsonPath, mdPath, nil
}

// LoadSavedReport reads a previously written eval_report.json.
func LoadSavedReport(path string) (ComparisonReport, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ComparisonReport{}, err
	}
	var rep ComparisonReport
	if err := json.Unmarshal(raw, &rep); err != nil {
		return ComparisonReport{}, err
	}
	return rep, nil
}

// DiscoverEvals lists all saved comparison reports under `<evalOutDir>/*/eval_report.json`.
func DiscoverEvals(evalOutDir string) ([]SummaryItem, error) {
	matches, err := filepath.Glob(filepath.Join(evalOutDir, "*", "eval_report.json"))
	if err != nil {
		return nil, err
	}
	var out []SummaryItem
	for _, jp := range matches {
		rep, lErr := LoadSavedReport(jp)
		if lErr != nil {
			continue
		}
		labels := make([]string, 0, len(rep.Runs))
		for _, r := range rep.Runs {
			labels = append(labels, r.Label)
		}
		out = append(out, SummaryItem{
			ID:          rep.ID,
			CreatedAt:   rep.CreatedAt,
			RunLabels:   labels,
			Tasks:       len(rep.TaskOrder),
			Regressions: len(rep.Regressions),
			JSONPath:    jp,
			MDPath:      filepath.Join(filepath.Dir(jp), "eval_report.md"),
		})
	}
	slices.SortFunc(out, func(a, b SummaryItem) int {
		return cmp.Compare(b.CreatedAt, a.CreatedAt)
	})
	return out, nil
}
