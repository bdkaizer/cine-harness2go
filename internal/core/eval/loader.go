package eval

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/bench/godev"
	"github.com/bdkaizer/cine-harness2go/internal/core/judge"
	"github.com/bdkaizer/cine-harness2go/internal/core/report"
)

// DiscoverRuns scans runsDir for all Harness² `adapt/<ns>` namespaces and `work*` batches.
func DiscoverRuns(runsDir string) ([]RunSummaryItem, error) {
	absRuns, err := filepath.Abs(runsDir)
	if err != nil {
		return nil, err
	}
	var items []RunSummaryItem

	// 1. Discover `runs/adapt/<namespace>` directories.
	adaptDir := filepath.Join(absRuns, "adapt")
	if entries, rErr := os.ReadDir(adaptDir); rErr == nil {
		for _, ent := range entries {
			if !ent.IsDir() || strings.HasPrefix(ent.Name(), "_") {
				continue
			}
			nsPath := filepath.Join(adaptDir, ent.Name())
			if !fileExists(filepath.Join(nsPath, "config.json")) && !fileExists(filepath.Join(nsPath, "judged.json")) {
				continue
			}
			snap, lErr := LoadRunSnapshot(nsPath, ent.Name())
			if lErr != nil {
				continue
			}
			mean := 0.0
			if snap.Aggregate.MeanScorePct != nil {
				mean = *snap.Aggregate.MeanScorePct
			}
			items = append(items, RunSummaryItem{
				ID:          snap.ID,
				Kind:        "run",
				Path:        snap.Path,
				Suite:       snap.Suite,
				Mode:        snap.Mode,
				SolverModel: snap.SolverModel,
				Tasks:       snap.Aggregate.NTasks,
				Graded:      snap.Aggregate.NGraded,
				MeanScore:   mean,
				DurationSec: snap.DurationSec,
				UpdatedAt:   modTimeRFC3339(nsPath),
			})
		}
	}

	// 2. Discover `runs/work*` directories (including `runs/work`, `runs/work-cine-fx`, etc.).
	if entries, rErr := os.ReadDir(absRuns); rErr == nil {
		for _, ent := range entries {
			if !ent.IsDir() || !strings.HasPrefix(ent.Name(), "work") {
				continue
			}
			wPath := filepath.Join(absRuns, ent.Name())
			if !fileExists(filepath.Join(wPath, "work_summary.json")) && !hasWorkResultSubdir(wPath) {
				continue
			}
			snap, lErr := LoadRunSnapshot(wPath, ent.Name())
			if lErr != nil {
				continue
			}
			mean := 0.0
			if snap.Aggregate.MeanScorePct != nil {
				mean = *snap.Aggregate.MeanScorePct
			}
			items = append(items, RunSummaryItem{
				ID:          snap.ID,
				Kind:        "work",
				Path:        snap.Path,
				Suite:       snap.Suite,
				Mode:        snap.Mode,
				SolverModel: snap.SolverModel,
				Tasks:       snap.Aggregate.NTasks,
				Graded:      snap.Aggregate.NGraded,
				MeanScore:   mean,
				DurationSec: snap.DurationSec,
				UpdatedAt:   modTimeRFC3339(wPath),
			})
		}
	}

	slices.SortFunc(items, func(a, b RunSummaryItem) int {
		if c := cmp.Compare(b.UpdatedAt, a.UpdatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return items, nil
}

// LoadRunSnapshot auto-detects whether dir is a Harness² `run` namespace or a
// `work` batch directory and builds a normalized RunSnapshot.
func LoadRunSnapshot(dir, label string) (RunSnapshot, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return RunSnapshot{}, err
	}
	st, err := os.Stat(absDir)
	if err != nil || !st.IsDir() {
		return RunSnapshot{}, fmt.Errorf("eval: run path %s is not a directory", dir)
	}
	if fileExists(filepath.Join(absDir, "work_summary.json")) || hasWorkResultSubdir(absDir) {
		return loadWorkSnapshot(absDir, label)
	}
	return loadAdaptSnapshot(absDir, label)
}

func loadWorkSnapshot(absDir, label string) (RunSnapshot, error) {
	id := filepath.Base(absDir)
	if strings.TrimSpace(label) == "" {
		label = id
	}
	snap := RunSnapshot{
		ID:    id,
		Label: label,
		Kind:  "work",
		Path:  absDir,
		Tasks: make(map[string]TaskMetric),
	}

	var results []godev.WorkResult
	if raw, err := os.ReadFile(filepath.Join(absDir, "work_summary.json")); err == nil {
		var ws godev.WorkBatchSummary
		if uErr := json.Unmarshal(raw, &ws); uErr == nil {
			snap.Mode = ws.Mode
			snap.StartedAt = ws.StartedAt
			snap.FinishedAt = ws.FinishedAt
			snap.DurationSec = ws.DurationSec
			results = ws.Results
		}
	}
	if len(results) == 0 {
		matches, _ := filepath.Glob(filepath.Join(absDir, "*", "work_result.json"))
		slices.Sort(matches)
		for _, mp := range matches {
			raw, err := os.ReadFile(mp)
			if err != nil {
				continue
			}
			var wr godev.WorkResult
			if json.Unmarshal(raw, &wr) == nil && wr.ID != "" {
				results = append(results, wr)
			}
		}
	}

	// Overlay post-hoc judged.json if present alongside work_summary.json.
	judgedByTask := make(map[string]judge.Scored)
	if rows, err := judge.LoadRows(filepath.Join(absDir, "judged.json")); err == nil {
		for _, r := range rows {
			judgedByTask[r.TaskID] = r
		}
	}

	for _, wr := range results {
		tm := TaskMetric{
			TaskID:      wr.ID,
			Domain:      wr.Domain,
			Label:       wr.Mode,
			RunDir:      wr.RunDir,
			PatchPath:   wr.PatchPath,
			Branch:      wr.Branch,
			DurationSec: wr.DurationSec,
			Error:       wr.Error,
		}
		if tm.RunDir == "" && tm.PatchPath != "" {
			if cand := filepath.Dir(tm.PatchPath); cand != "" && cand != "." {
				if st, sErr := os.Stat(cand); sErr == nil && st.IsDir() {
					tm.RunDir = cand
				}
			}
		}
		if tm.RunDir == "" && wr.ID != "" {
			cand := filepath.Join(absDir, wr.ID, "rollout")
			if st, sErr := os.Stat(cand); sErr == nil && st.IsDir() {
				tm.RunDir = cand
			}
		}
		if scoreMap := wr.VerifyScore; len(scoreMap) > 0 {
			applyRawScoreMap(&tm, scoreMap)
		}
		if jr, ok := judgedByTask[wr.ID]; ok {
			applyJudgeRow(&tm, jr)
		}
		if tm.ProdLOC == 0 && tm.TestLOC == 0 && tm.PatchPath != "" {
			if pb, rErr := os.ReadFile(tm.PatchPath); rErr == nil {
				ps := godev.ComputePatchStats(pb)
				tm.ProdLOC = ps.ProdLOCAdded
				tm.TestLOC = ps.TestLOCAdded
				tm.ChangedFiles = ps.ChangedFiles
			}
		}
		snap.Tasks[wr.ID] = tm
		snap.TaskOrder = append(snap.TaskOrder, wr.ID)
	}
	if snap.DurationSec == 0 {
		for _, tm := range snap.Tasks {
			snap.DurationSec += tm.DurationSec
		}
	}
	slices.Sort(snap.TaskOrder)
	snap.Aggregate = computeAggregate(snap.Tasks, 0)
	return snap, nil
}

func loadAdaptSnapshot(absDir, label string) (RunSnapshot, error) {
	id := filepath.Base(absDir)
	if strings.TrimSpace(label) == "" {
		label = id
	}
	snap := RunSnapshot{
		ID:    id,
		Label: label,
		Kind:  "run",
		Path:  absDir,
		Mode:  "parallel",
		K:     1,
		Tasks: make(map[string]TaskMetric),
	}

	// 1. Read config.json for model & task-domain inventory.
	domainByTask := make(map[string]string)
	if raw, err := os.ReadFile(filepath.Join(absDir, "config.json")); err == nil {
		var cfgDoc struct {
			Solver   string     `json:"solver"`
			Proposer string     `json:"proposer"`
			Selector string     `json:"selector"`
			Tasks    [][]string `json:"tasks"`
		}
		if json.Unmarshal(raw, &cfgDoc) == nil {
			snap.SolverModel = cfgDoc.Solver
			snap.ProposerModel = cfgDoc.Proposer
			snap.SelectorModel = cfgDoc.Selector
			for _, pair := range cfgDoc.Tasks {
				if len(pair) >= 2 {
					domainByTask[pair[1]] = pair[0]
					snap.TaskOrder = append(snap.TaskOrder, pair[1])
				}
			}
		}
	}

	// 2. Match latest `_sweeps/<id>-*.json` record for wall-clock timing & per-task duration.
	adaptParent := filepath.Dir(absDir)
	sweepMatches, _ := filepath.Glob(filepath.Join(adaptParent, "_sweeps", id+"-*.json"))
	slices.Sort(sweepMatches)
	taskDuration := make(map[string]float64)
	if len(sweepMatches) > 0 {
		latestSweep := sweepMatches[len(sweepMatches)-1]
		if raw, err := os.ReadFile(latestSweep); err == nil {
			var sw struct {
				Benchmark   string   `json:"benchmark"`
				Tag         string   `json:"tag"`
				K           int      `json:"k"`
				Modes       []string `json:"modes"`
				StartedAt   string   `json:"started_at"`
				FinishedAt  string   `json:"finished_at"`
				DurationSec float64  `json:"duration_sec"`
				Domains     []struct {
					Domain string `json:"domain"`
					Tasks  []struct {
						TaskID      string  `json:"task_id"`
						DurationSec float64 `json:"duration_sec"`
					} `json:"tasks"`
				} `json:"domains"`
			}
			if json.Unmarshal(raw, &sw) == nil {
				snap.Suite = sw.Benchmark
				snap.Tag = sw.Tag
				if sw.K > 0 {
					snap.K = sw.K
				}
				if len(sw.Modes) > 0 {
					snap.Mode = report.ModeLabel(sw.Modes[0])
				}
				snap.StartedAt = sw.StartedAt
				snap.FinishedAt = sw.FinishedAt
				snap.DurationSec = sw.DurationSec
				for _, d := range sw.Domains {
					for _, t := range d.Tasks {
						taskDuration[t.TaskID] = t.DurationSec
						if _, ok := domainByTask[t.TaskID]; !ok {
							domainByTask[t.TaskID] = d.Domain
						}
					}
				}
			}
		}
	}

	// 3. Scan `<nsDir>/*/summary.json` for chosen run_dir, patch path, spend, fallbacks.
	runDirByTask := make(map[string]string)
	summaryMatches, _ := filepath.Glob(filepath.Join(absDir, "*", "summary.json"))
	slices.Sort(summaryMatches)
	for _, sp := range summaryMatches {
		raw, err := os.ReadFile(sp)
		if err != nil {
			continue
		}
		var doc struct {
			TaskID     string `json:"task_id"`
			Selections map[string]struct {
				ChosenLabel  string `json:"chosen_label"`
				ChosenRunDir string `json:"chosen_run_dir"`
				ChosenIsBase bool   `json:"chosen_is_base"`
			} `json:"selections"`
		}
		if json.Unmarshal(raw, &doc) == nil && doc.TaskID != "" {
			for _, sel := range doc.Selections {
				if sel.ChosenRunDir != "" {
					runDirByTask[doc.TaskID] = sel.ChosenRunDir
					break
				}
			}
			if !slices.Contains(snap.TaskOrder, doc.TaskID) {
				snap.TaskOrder = append(snap.TaskOrder, doc.TaskID)
			}
		}
	}

	// 4. Load `judged.json` rows.
	rows, err := judge.LoadRows(filepath.Join(absDir, "judged.json"))
	if err != nil {
		return RunSnapshot{}, err
	}
	for _, r := range rows {
		if !slices.Contains(snap.TaskOrder, r.TaskID) {
			snap.TaskOrder = append(snap.TaskOrder, r.TaskID)
		}
		tm := snap.Tasks[r.TaskID]
		tm.TaskID = r.TaskID
		tm.Domain = domainByTask[r.TaskID]
		tm.DurationSec = taskDuration[r.TaskID]
		if rd := runDirByTask[r.TaskID]; rd != "" {
			tm.RunDir = rd
			tm.PatchPath = filepath.Join(rd, "patch.diff")
		}
		applyJudgeRow(&tm, r)
		if tm.ProdLOC == 0 && tm.TestLOC == 0 && tm.PatchPath != "" {
			if pb, rErr := os.ReadFile(tm.PatchPath); rErr == nil {
				ps := godev.ComputePatchStats(pb)
				tm.ProdLOC = ps.ProdLOCAdded
				tm.TestLOC = ps.TestLOCAdded
				tm.ChangedFiles = ps.ChangedFiles
			}
		}
		snap.Tasks[r.TaskID] = tm
	}

	// Ensure unjudged tasks still appear in Tasks map.
	for _, tid := range snap.TaskOrder {
		if _, ok := snap.Tasks[tid]; !ok {
			rd := runDirByTask[tid]
			pp := ""
			if rd != "" {
				pp = filepath.Join(rd, "patch.diff")
			}
			snap.Tasks[tid] = TaskMetric{
				TaskID:      tid,
				Domain:      domainByTask[tid],
				RunDir:      rd,
				PatchPath:   pp,
				DurationSec: taskDuration[tid],
			}
		}
	}

	// Compute spend and fallbacks.
	fbMap, usdMap := report.SpendAndFallbacks(absDir, []string{"agg", "seq"}, snap.K)
	totalFB := 0
	for _, v := range fbMap {
		totalFB += v
	}
	for _, v := range usdMap {
		snap.TotalSpendUSD += v
	}
	snap.TotalSpendUSD = round2(snap.TotalSpendUSD)

	// Infer matching library directory if present under `<runsDir>/library/<suite>/k<k>-agy[-<tag>]`.
	runsParent := filepath.Dir(adaptParent)
	if snap.Suite != "" {
		variant := "agy"
		if snap.Tag != "" {
			variant += "-" + snap.Tag
		}
		candLib := filepath.Join(runsParent, "library", snap.Suite, fmt.Sprintf("k%d-%s", snap.K, variant))
		if st, stErr := os.Stat(candLib); stErr == nil && st.IsDir() {
			snap.LibraryRoot = candLib
		}
	}

	slices.Sort(snap.TaskOrder)
	snap.Aggregate = computeAggregate(snap.Tasks, totalFB)
	return snap, nil
}

func applyJudgeRow(tm *TaskMetric, r judge.Scored) {
	tm.Label = r.Label
	tm.ChosenIsBase = r.ChosenIsBase
	tm.Graded = r.Graded()
	tm.AllPass = r.AllPass
	if r.Error != "" {
		tm.Error = r.Error
	}
	if r.NPassed != nil {
		tm.NPassed = *r.NPassed
	}
	if r.NCriteria != nil {
		tm.NCriteria = *r.NCriteria
	}
	if f := r.Frac(); f != nil {
		pct := round2(*f * 100.0)
		tm.ScorePct = &pct
	}
	tm.StaticBlocking = r.StaticBlocking
	tm.StaticAdvisory = r.StaticAdvisory
	tm.LLMJudgeModel = r.LLMJudgeModel
	tm.LLMJudgeVerdict = r.LLMJudgeVerdict
	tm.LLMBlocking = r.LLMBlocking
	tm.LLMMinor = r.LLMMinor
	tm.FailFirstRepros = r.FailFirstRepros
	if len(r.Raw) > 0 {
		applyRawScoreMap(tm, r.Raw)
	}
}

func applyRawScoreMap(tm *TaskMetric, raw map[string]any) {
	if np, ok := toInt(raw["n_passed"]); ok {
		if nc, ok2 := toInt(raw["n_criteria"]); ok2 && nc > 0 {
			tm.Graded = true
			tm.NPassed = np
			tm.NCriteria = nc
			pct := round2(100.0 * float64(np) / float64(nc))
			tm.ScorePct = &pct
			tm.AllPass = np == nc
		}
	}
	if tp, ok := toInt(raw["test_passed"]); ok {
		tm.TestPassed = tp
	}
	if tt, ok := toInt(raw["test_total"]); ok {
		tm.TestTotal = tt
	}
	if v, ok := raw["vet_ok"].(bool); ok {
		tm.VetOK = &v
	}
	if v, ok := raw["lint_ok"].(bool); ok {
		tm.LintOK = &v
	}
	if v, ok := raw["ci_ok"].(bool); ok {
		tm.CIOK = &v
	}
	if cov, ok := toFloat(raw["coverage_pct"]); ok {
		c := round2(cov)
		tm.CoveragePct = &c
	}
	if pl, ok := toInt(raw["prod_loc_added"]); ok {
		tm.ProdLOC = pl
	}
	if tl, ok := toInt(raw["test_loc_added"]); ok {
		tm.TestLOC = tl
	}
	if cf, ok := raw["changed_files"].([]any); ok && len(cf) > 0 {
		files := make([]string, 0, len(cf))
		for _, item := range cf {
			if s, okS := item.(string); okS {
				files = append(files, s)
			}
		}
		tm.ChangedFiles = files
	} else if cfStr, ok := raw["changed_files"].([]string); ok && len(cfStr) > 0 {
		tm.ChangedFiles = cfStr
	}
	if sb, ok := toInt(raw["static_blocking"]); ok {
		tm.StaticBlocking = sb
	}
	if sa, ok := toInt(raw["static_advisory"]); ok {
		tm.StaticAdvisory = sa
	}
	if m, ok := raw["llm_judge_model"].(string); ok && m != "" {
		tm.LLMJudgeModel = m
	}
	if v, ok := raw["llm_judge_verdict"].(string); ok && v != "" {
		tm.LLMJudgeVerdict = v
	}
	if lb, ok := toInt(raw["llm_blocking"]); ok {
		tm.LLMBlocking = lb
	}
	if lm, ok := toInt(raw["llm_minor"]); ok {
		tm.LLMMinor = lm
	}
	if ff, ok := toInt(raw["fail_first_repros"]); ok {
		tm.FailFirstRepros = ff
	}
	if extracted := ExtractFindingsFromRawScore(raw); len(extracted) > 0 {
		tm.Findings = extracted
	}
}

// ExtractFindingsFromRawScore extracts normalized Layer 2 (static) and Layer 3
// (LLM rubric + fail-first) findings from a VerifyPatch / judged.json Raw map.
func ExtractFindingsFromRawScore(raw map[string]any) []TaskJudgeFinding {
	if len(raw) == 0 {
		return nil
	}
	var out []TaskJudgeFinding
	if sa, ok := raw["static_audit"]; ok && sa != nil {
		if b, err := json.Marshal(sa); err == nil {
			var sRep godev.StaticAuditReport
			if json.Unmarshal(b, &sRep) == nil {
				for _, f := range sRep.Findings {
					out = append(out, TaskJudgeFinding{
						Layer:        "static",
						Axis:         "static",
						RuleID:       f.RuleID,
						Severity:     f.Severity,
						File:         f.File,
						Line:         f.Line,
						Title:        f.Title,
						Detail:       f.Detail,
						SuggestedFix: f.SuggestedFix,
						TestStatus:   "not_run",
					})
				}
			}
		}
	}
	if lj, ok := raw["llm_judge"]; ok && lj != nil {
		if b, err := json.Marshal(lj); err == nil {
			var lRep godev.LLMJudgeReport
			if json.Unmarshal(b, &lRep) == nil {
				for _, f := range lRep.Findings {
					out = append(out, TaskJudgeFinding{
						Layer:        "llm_rubric",
						Axis:         f.Axis,
						RuleID:       f.ID,
						Severity:     f.Severity,
						File:         f.File,
						Line:         f.Line,
						ReqRef:       f.ReqRef,
						Title:        f.Title,
						Detail:       f.Detail,
						SuggestedFix: f.SuggestedFix,
						TestStatus:   "not_run",
					})
				}
				for _, ff := range lRep.FailFirst {
					sev := "advisory"
					if ff.Status == "failed_repro" {
						sev = "blocking"
					}
					out = append(out, TaskJudgeFinding{
						Layer:      "fail_first",
						Axis:       "fail_first",
						RuleID:     ff.FindingID,
						Severity:   sev,
						File:       filepath.ToSlash(filepath.Join(ff.PackageDir, ff.Filename)),
						Title:      fmt.Sprintf("%s (%s)", ff.TestName, ff.Status),
						TestName:   ff.TestName,
						TestStatus: ff.Status,
						TestCode:   ff.Code,
						TestOutput: ff.Output,
					})
				}
			}
		}
	}
	return out
}

func computeAggregate(tasks map[string]TaskMetric, fellBack int) AggregateMetric {
	agg := AggregateMetric{
		NTasks:   len(tasks),
		FellBack: fellBack,
	}
	var scoreSum, covSum float64
	var covN int
	for _, tm := range tasks {
		agg.TotalTests += tm.TestTotal
		agg.TotalProdLOC += tm.ProdLOC
		agg.TotalTestLOC += tm.TestLOC
		agg.TotalStaticBlocking += tm.StaticBlocking
		agg.TotalLLMBlocking += tm.LLMBlocking
		agg.TotalFailFirstRepros += tm.FailFirstRepros
		if tm.CIOK != nil {
			agg.CITotalCount++
			if *tm.CIOK {
				agg.CIPassCount++
			}
		}
		if tm.CoveragePct != nil {
			covSum += *tm.CoveragePct
			covN++
		}
		if !tm.Graded {
			agg.NUngraded++
			continue
		}
		agg.NGraded++
		if tm.ScorePct != nil {
			scoreSum += *tm.ScorePct
		}
		if tm.AllPass {
			agg.NAllPass++
		}
		if tm.ChosenIsBase || strings.HasPrefix(tm.Label, "base") {
			agg.KeptBase++
		} else if strings.HasPrefix(tm.Label, "agg") || strings.HasPrefix(tm.Label, "c") {
			agg.ChoseFinal++
		} else if tm.Label != "" && tm.Label != "fast" {
			agg.ChoseCandidate++
		}
	}
	if agg.NGraded > 0 {
		ms := round2(scoreSum / float64(agg.NGraded))
		ap := round2(100.0 * float64(agg.NAllPass) / float64(agg.NGraded))
		agg.MeanScorePct = &ms
		agg.AllPassPct = &ap
	}
	if covN > 0 {
		mc := round2(covSum / float64(covN))
		agg.MeanCoveragePct = &mc
	}
	return agg
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

func hasWorkResultSubdir(dir string) bool {
	matches, _ := filepath.Glob(filepath.Join(dir, "*", "work_result.json"))
	return len(matches) > 0
}

func modTimeRFC3339(p string) string {
	st, err := os.Stat(p)
	if err != nil {
		return ""
	}
	return st.ModTime().UTC().Format(time.RFC3339)
}

func toInt(v any) (int, bool) {
	switch x := v.(type) {
	case int:
		return x, true
	case int64:
		return int(x), true
	case float64:
		return int(x), true
	default:
		return 0, false
	}
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	default:
		return 0, false
	}
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
