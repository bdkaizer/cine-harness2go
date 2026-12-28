package eval

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/core/store"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
)

// UtilityOptions configures post-promotion component and lesson utility analytics.
type UtilityOptions struct {
	TargetHarness       string
	Domain              string
	Kind                string // "" | "skill" | "script" | "subagent" | "hook" | "lesson" | "promo"
	Since               string // optional ISO date/RFC3339 lower bound
	MinEligibleTasks    int    // default 10 for unused_prune_candidate
	PruneCandidatesOnly bool
	Now                 time.Time
}

// ComponentUtility summarizes activation frequency and downstream outcome utility
// for one harness component (skill, script, subagent, or hook).
type ComponentUtility struct {
	ComponentPath          string   `json:"component_path"`
	Kind                   string   `json:"kind"` // "skill" | "script" | "subagent" | "hook"
	InCurrentHarness       bool     `json:"in_current_harness"`
	FileBytes              int      `json:"file_bytes,omitempty"`
	TriggerLineNum         int      `json:"trigger_line_num,omitempty"`
	TriggerLineBytes       int      `json:"trigger_line_bytes,omitempty"`
	PromotedAt             string   `json:"promoted_at,omitempty"`
	ProposalIDs            []string `json:"proposal_ids,omitempty"`
	LessonIDs              []string `json:"lesson_ids,omitempty"`
	EligibleTasks          int      `json:"eligible_tasks"`
	ActivatedTasks         int      `json:"activated_tasks"`
	ActivationRatePct      float64  `json:"activation_rate_pct"`
	TotalCalls             int      `json:"total_calls"`
	LastUsedAt             string   `json:"last_used_at,omitempty"`
	DaysSinceLastUse       *int     `json:"days_since_last_use,omitempty"`
	DomainsUsed            []string `json:"domains_used,omitempty"`
	ActivatedAllPassPct    *float64 `json:"activated_all_pass_pct,omitempty"`
	BaselineAllPassPct     *float64 `json:"baseline_all_pass_pct,omitempty"`
	PassRateDeltaPct       *float64 `json:"pass_rate_delta_pct,omitempty"`
	ActivatedMeanScorePct  *float64 `json:"activated_mean_score_pct,omitempty"`
	ActivatedMeanCovPct    *float64 `json:"activated_mean_cov_pct,omitempty"`
	ActivatedDefectRatePct *float64 `json:"activated_defect_rate_pct,omitempty"`
	ActivatedMeanTokens    int      `json:"activated_mean_tokens,omitempty"`
	ActivatedMeanDurSec    float64  `json:"activated_mean_dur_sec,omitempty"`
	Tag                    string   `json:"tag"` // "high_value" | "active" | "unused_prune_candidate" | "review_regression" | "insufficient_data"
}

// LessonUtility summarizes downstream usage and outcomes for one stored lesson.
type LessonUtility struct {
	LessonID             string   `json:"lesson_id"`
	Domain               string   `json:"domain"`
	Status               string   `json:"status"` // "promoted" | "vm_only" | "unpromoted"
	ProposalID           string   `json:"proposal_id,omitempty"`
	Components           []string `json:"components,omitempty"`
	Lesson               string   `json:"lesson"`
	ActivatedTasks       int      `json:"activated_tasks"`
	VMEmbeddedTasks      int      `json:"vm_embedded_tasks"`
	TotalUses            int      `json:"total_uses"`
	OutcomePassRatePct   *float64 `json:"outcome_pass_rate_pct,omitempty"`
	OutcomeDefectRatePct *float64 `json:"outcome_defect_rate_pct,omitempty"`
	LastUsedAt           string   `json:"last_used_at,omitempty"`
	Tag                  string   `json:"tag"`
}

// PromotionImpact summarizes before-vs-after cohort performance for an applied promotion.
type PromotionImpact struct {
	ProposalID               string   `json:"proposal_id"`
	AppliedAt                string   `json:"applied_at"`
	Mode                     string   `json:"mode"`
	ChangedFilesCount        int      `json:"changed_files_count"`
	LessonCount              int      `json:"lesson_count"`
	AlwaysOnBytes            int      `json:"always_on_bytes"`
	PreTasks                 int      `json:"pre_tasks"`
	PreAllPassPct            *float64 `json:"pre_all_pass_pct,omitempty"`
	PreMeanCovPct            *float64 `json:"pre_mean_cov_pct,omitempty"`
	PostTasks                int      `json:"post_tasks"`
	PostAllPassPct           *float64 `json:"post_all_pass_pct,omitempty"`
	PostMeanCovPct           *float64 `json:"post_mean_cov_pct,omitempty"`
	PostDefectRatePct        *float64 `json:"post_defect_rate_pct,omitempty"`
	DeltaAllPassPct          *float64 `json:"delta_all_pass_pct,omitempty"`
	DeltaCovPct              *float64 `json:"delta_cov_pct,omitempty"`
	ComponentActivationsPost int      `json:"component_activations_post"`
}

// UtilityReport aggregates component usage, lesson utility, promotion cohort impacts,
// and prune candidates across SQLite history and the current target harness.
type UtilityReport struct {
	GeneratedAt          string             `json:"generated_at"`
	TargetHarness        string             `json:"target_harness,omitempty"`
	TotalTasks           int                `json:"total_tasks"`
	TotalComponents      int                `json:"total_components"`
	TotalPromotedLessons int                `json:"total_promoted_lessons"`
	MinEligibleTasks     int                `json:"min_eligible_tasks"`
	Components           []ComponentUtility `json:"components"`
	Lessons              []LessonUtility    `json:"lessons"`
	Promotions           []PromotionImpact  `json:"promotions"`
	PruneCandidates      []ComponentUtility `json:"prune_candidates"`
}

// ComputeUtilityReport calculates post-promotion usage frequency, outcome correlation,
// promotion cohort deltas, and unused prune candidates from SQLite and target_harness.
func ComputeUtilityReport(ctx context.Context, st *store.Store, opts UtilityOptions) (UtilityReport, error) {
	if st == nil {
		return UtilityReport{}, fmt.Errorf("eval utility: store is nil")
	}
	now := opts.Now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	minElig := opts.MinEligibleTasks
	if minElig <= 0 {
		minElig = 10
	}

	rep := UtilityReport{
		GeneratedAt:      now.Format(time.RFC3339),
		TargetHarness:    opts.TargetHarness,
		MinEligibleTasks: minElig,
		Components:       []ComponentUtility{},
		Lessons:          []LessonUtility{},
		Promotions:       []PromotionImpact{},
		PruneCandidates:  []ComponentUtility{},
	}

	allTasks, err := st.ListAllTaskResults(ctx, opts.Since)
	if err != nil {
		return rep, err
	}
	domainFilter := strings.ToLower(strings.TrimSpace(opts.Domain))
	type taskKey struct {
		runID  string
		taskID string
		label  string
	}
	taskMap := make(map[taskKey]store.TaskResultRecord, len(allTasks))
	var tasks []store.TaskResultRecord
	for _, t := range allTasks {
		if !t.Chosen {
			continue
		}
		if domainFilter != "" && strings.ToLower(strings.TrimSpace(t.Domain)) != domainFilter {
			continue
		}
		tasks = append(tasks, t)
		taskMap[taskKey{t.RunID, t.TaskID, t.Label}] = t
	}
	rep.TotalTasks = len(tasks)

	compUsages, err := st.ListComponentUsage(ctx, store.UsageFilter{Since: opts.Since})
	if err != nil {
		return rep, err
	}
	lessonUsages, err := st.ListLessonUsage(ctx, store.UsageFilter{Since: opts.Since})
	if err != nil {
		return rep, err
	}
	ledger, _ := st.ListPromotionLedger(ctx)
	allLessons, _ := st.ListAllLessons(ctx)

	// Build active (non-rolled-back) promotions map.
	rolledBack := make(map[string]bool)
	for _, e := range ledger {
		if e.Action == "rollback" {
			rolledBack[e.ProposalID] = true
		}
	}
	var activePromos []store.PromotionLedgerRecord
	compPromotedAt := make(map[string]string)
	compProposals := make(map[string][]string)
	compLessons := make(map[string][]string)
	for _, e := range ledger {
		if e.Action != "apply" || rolledBack[e.ProposalID] {
			continue
		}
		activePromos = append(activePromos, e)
		for _, cf := range e.ChangedFiles {
			norm := filepath.ToSlash(strings.TrimSpace(cf))
			if norm == "" {
				continue
			}
			if prev, ok := compPromotedAt[norm]; !ok || (e.Timestamp != "" && e.Timestamp < prev) {
				compPromotedAt[norm] = e.Timestamp
			}
			if !slices.Contains(compProposals[norm], e.ProposalID) {
				compProposals[norm] = append(compProposals[norm], e.ProposalID)
			}
			for _, lid := range e.LessonIDs {
				if !slices.Contains(compLessons[norm], lid) {
					compLessons[norm] = append(compLessons[norm], lid)
				}
			}
		}
	}

	// Inspect current target_harness on disk so 0-activation components & guardrails trigger lines are inventoried.
	type diskCompInfo struct {
		kind             string
		fileBytes        int
		triggerLineNum   int
		triggerLineBytes int
	}
	diskComps := make(map[string]diskCompInfo)
	if strings.TrimSpace(opts.TargetHarness) != "" {
		if tr, _, rErr := tree.ReadTree(tree.AgySurface(), opts.TargetHarness); rErr == nil {
			guardrailsLines := strings.Split(strings.ReplaceAll(tr["guardrails.md"], "\r\n", "\n"), "\n")
			for rel, body := range tr {
				kind := classifyHarnessComponentKind(rel)
				if kind == "" {
					continue
				}
				info := diskCompInfo{
					kind:      kind,
					fileBytes: len(body),
				}
				if kind == "skill" {
					// Add any sibling reference/resource files under skills/<name>/.
					skillPrefix := strings.TrimSuffix(rel, "SKILL.md")
					skillName := strings.Trim(strings.TrimPrefix(skillPrefix, "skills/"), "/")
					for otherRel, otherBody := range tr {
						if otherRel != rel && strings.HasPrefix(otherRel, skillPrefix) {
							info.fileBytes += len(otherBody)
						}
					}
					if skillName != "" {
						for idx, gl := range guardrailsLines {
							if strings.Contains(gl, "`"+skillName+"`") {
								info.triggerLineNum = idx + 1
								info.triggerLineBytes = len(gl) + 1
								break
							}
						}
					}
				}
				diskComps[rel] = info
			}
		}
	}

	// Aggregate component_usage rows per component_path.
	type compAgg struct {
		kind        string
		totalCalls  int
		lastUsedAt  string
		tasks       map[taskKey]store.TaskResultRecord
		domainsSeen map[string]bool
	}
	aggByComp := make(map[string]*compAgg)
	for rel, info := range diskComps {
		aggByComp[rel] = &compAgg{
			kind:        info.kind,
			tasks:       make(map[taskKey]store.TaskResultRecord),
			domainsSeen: make(map[string]bool),
		}
	}
	for _, u := range compUsages {
		tk := taskKey{u.RunID, u.TaskID, u.Label}
		tr, hasTask := taskMap[tk]
		if !hasTask {
			// Match ignoring label deterministically when backfill labels differ slightly.
			var bestKey taskKey
			for k := range taskMap {
				if k.runID == u.RunID && k.taskID == u.TaskID {
					if !hasTask || k.label < bestKey.label {
						bestKey = k
						hasTask = true
					}
				}
			}
			if hasTask {
				tk = bestKey
				tr = taskMap[bestKey]
			}
		}
		if domainFilter != "" && !hasTask {
			continue
		}
		comp := filepath.ToSlash(strings.TrimSpace(u.ComponentPath))
		if comp == "" {
			continue
		}
		ag, ok := aggByComp[comp]
		if !ok {
			ag = &compAgg{
				kind:        u.Kind,
				tasks:       make(map[taskKey]store.TaskResultRecord),
				domainsSeen: make(map[string]bool),
			}
			aggByComp[comp] = ag
		}
		if ag.kind == "" {
			ag.kind = u.Kind
		}
		ag.totalCalls += max(1, u.CallCount)
		if u.RecordedAt > ag.lastUsedAt {
			ag.lastUsedAt = u.RecordedAt
		}
		if hasTask {
			ag.tasks[tk] = tr
			if tr.Domain != "" {
				ag.domainsSeen[tr.Domain] = true
			}
		}
	}

	kindFilter := strings.ToLower(strings.TrimSpace(opts.Kind))
	for comp, ag := range aggByComp {
		if kindFilter != "" && kindFilter != "lesson" && kindFilter != "promo" && ag.kind != kindFilter {
			continue
		}
		dInfo, inCurrent := diskComps[comp]
		promotedAt := compPromotedAt[comp]

		// Align eligible and activated windows so ActivatedTasks <= EligibleTasks always:
		// if a promoted component was already activated before promotedAt (a baseline component
		// later modified by a promotion), measure over the full history window; otherwise measure
		// strictly over tasks at or after promotedAt.
		windowStart := promotedAt
		if windowStart != "" {
			for _, tr := range ag.tasks {
				if tr.UpdatedAt != "" && tr.UpdatedAt < windowStart {
					windowStart = ""
					break
				}
			}
		}

		eligible := 0
		var baseTasks []store.TaskResultRecord
		activatedList := make([]store.TaskResultRecord, 0, len(ag.tasks))
		for tk, tr := range taskMap {
			if windowStart != "" && tr.UpdatedAt != "" && tr.UpdatedAt < windowStart {
				continue
			}
			eligible++
			if _, activated := ag.tasks[tk]; activated {
				activatedList = append(activatedList, tr)
			} else if len(ag.domainsSeen) == 0 || ag.domainsSeen[tr.Domain] {
				baseTasks = append(baseTasks, tr)
			}
		}

		cu := ComponentUtility{
			ComponentPath:    comp,
			Kind:             ag.kind,
			InCurrentHarness: inCurrent,
			FileBytes:        dInfo.fileBytes,
			TriggerLineNum:   dInfo.triggerLineNum,
			TriggerLineBytes: dInfo.triggerLineBytes,
			PromotedAt:       promotedAt,
			ProposalIDs:      compProposals[comp],
			LessonIDs:        compLessons[comp],
			EligibleTasks:    eligible,
			ActivatedTasks:   len(activatedList),
			TotalCalls:       ag.totalCalls,
			LastUsedAt:       ag.lastUsedAt,
		}
		if eligible > 0 {
			cu.ActivationRatePct = round2(100.0 * float64(cu.ActivatedTasks) / float64(eligible))
		}
		for dom := range ag.domainsSeen {
			cu.DomainsUsed = append(cu.DomainsUsed, dom)
		}
		slices.Sort(cu.DomainsUsed)

		if ag.lastUsedAt != "" {
			if ts, err := time.Parse(time.RFC3339, ag.lastUsedAt); err == nil {
				days := max(0, int(now.Sub(ts).Hours()/24))
				cu.DaysSinceLastUse = &days
			}
		}

		actStats := summarizeTaskCohort(activatedList)
		baseStats := summarizeTaskCohort(baseTasks)
		cu.ActivatedAllPassPct = actStats.allPassPct
		cu.BaselineAllPassPct = baseStats.allPassPct
		if actStats.allPassPct != nil && baseStats.allPassPct != nil {
			d := round2(*actStats.allPassPct - *baseStats.allPassPct)
			cu.PassRateDeltaPct = &d
		}
		cu.ActivatedMeanScorePct = actStats.meanScorePct
		cu.ActivatedMeanCovPct = actStats.meanCovPct
		cu.ActivatedDefectRatePct = actStats.defectRatePct
		cu.ActivatedMeanTokens = actStats.meanTokens
		cu.ActivatedMeanDurSec = actStats.meanDurSec

		cu.Tag = classifyComponentTag(cu, minElig, now)
		if opts.PruneCandidatesOnly && cu.Tag != "unused_prune_candidate" {
			continue
		}
		rep.Components = append(rep.Components, cu)
		if cu.Tag == "unused_prune_candidate" {
			rep.PruneCandidates = append(rep.PruneCandidates, cu)
		}
	}
	slices.SortFunc(rep.Components, func(a, b ComponentUtility) int {
		if a.ActivatedTasks != b.ActivatedTasks {
			return cmp.Compare(b.ActivatedTasks, a.ActivatedTasks)
		}
		return cmp.Compare(a.ComponentPath, b.ComponentPath)
	})
	slices.SortFunc(rep.PruneCandidates, func(a, b ComponentUtility) int {
		reclaimA := a.FileBytes + a.TriggerLineBytes
		reclaimB := b.FileBytes + b.TriggerLineBytes
		if reclaimA != reclaimB {
			return cmp.Compare(reclaimB, reclaimA)
		}
		return cmp.Compare(a.ComponentPath, b.ComponentPath)
	})
	rep.TotalComponents = len(rep.Components)

	// Aggregate LessonUtility across promoted & VM-used lessons.
	usageByLesson := make(map[string][]store.LessonUsageRecord)
	for _, lu := range lessonUsages {
		usageByLesson[lu.LessonID] = append(usageByLesson[lu.LessonID], lu)
	}
	for _, l := range allLessons {
		if domainFilter != "" && strings.ToLower(strings.TrimSpace(l.Domain)) != domainFilter {
			continue
		}
		lus := usageByLesson[l.LessonID]
		status := "unpromoted"
		if l.PromotedProposalID != "" && !rolledBack[l.PromotedProposalID] {
			status = "promoted"
			rep.TotalPromotedLessons++
		} else if len(lus) > 0 {
			status = "vm_only"
		}
		if status == "unpromoted" && len(lus) == 0 {
			continue
		}
		luOut := LessonUtility{
			LessonID:   l.LessonID,
			Domain:     l.Domain,
			Status:     status,
			ProposalID: l.PromotedProposalID,
			Lesson:     l.Lesson,
		}
		compSet := make(map[string]bool)
		actTaskSet := make(map[taskKey]store.TaskResultRecord)
		vmTaskSet := make(map[taskKey]store.TaskResultRecord)
		allOutTasks := make(map[taskKey]store.TaskResultRecord)
		for _, u := range lus {
			if u.ComponentPath != "" {
				compSet[u.ComponentPath] = true
			}
			if u.RecordedAt > luOut.LastUsedAt {
				luOut.LastUsedAt = u.RecordedAt
			}
			tk := taskKey{u.RunID, u.TaskID, u.Label}
			tr, hasTask := taskMap[tk]
			if !hasTask {
				for k, cand := range taskMap {
					if k.runID == u.RunID && k.taskID == u.TaskID {
						tk = k
						tr = cand
						hasTask = true
						break
					}
				}
			}
			if u.UsageKind == "gemvm_brief" {
				vmTaskSet[tk] = tr
			} else {
				actTaskSet[tk] = tr
			}
			if hasTask {
				allOutTasks[tk] = tr
			}
		}
		for c := range compSet {
			luOut.Components = append(luOut.Components, c)
		}
		slices.Sort(luOut.Components)
		luOut.ActivatedTasks = len(actTaskSet)
		luOut.VMEmbeddedTasks = len(vmTaskSet)
		luOut.TotalUses = luOut.ActivatedTasks + luOut.VMEmbeddedTasks
		outList := make([]store.TaskResultRecord, 0, len(allOutTasks))
		for _, tr := range allOutTasks {
			outList = append(outList, tr)
		}
		cs := summarizeTaskCohort(outList)
		luOut.OutcomePassRatePct = cs.allPassPct
		luOut.OutcomeDefectRatePct = cs.defectRatePct
		switch {
		case luOut.TotalUses == 0:
			luOut.Tag = "unused"
		case luOut.TotalUses >= 3 && cs.allPassPct != nil && *cs.allPassPct >= 90.0:
			luOut.Tag = "high_value"
		case luOut.TotalUses >= 3 && cs.defectRatePct != nil && *cs.defectRatePct >= 25.0:
			luOut.Tag = "review_regression"
		default:
			luOut.Tag = "active"
		}
		rep.Lessons = append(rep.Lessons, luOut)
	}
	slices.SortFunc(rep.Lessons, func(a, b LessonUtility) int {
		if a.TotalUses != b.TotalUses {
			return cmp.Compare(b.TotalUses, a.TotalUses)
		}
		return cmp.Compare(a.LessonID, b.LessonID)
	})

	// Compute PromotionImpact before/after cohorts for every active applied promotion.
	for _, p := range activePromos {
		var pre, post []store.TaskResultRecord
		for _, tr := range tasks {
			if tr.UpdatedAt == "" || p.Timestamp == "" {
				continue
			}
			if tr.UpdatedAt < p.Timestamp {
				pre = append(pre, tr)
			} else {
				post = append(post, tr)
			}
		}
		preStats := summarizeTaskCohort(pre)
		postStats := summarizeTaskCohort(post)

		changedSet := make(map[string]bool, len(p.ChangedFiles))
		for _, cf := range p.ChangedFiles {
			changedSet[filepath.ToSlash(strings.TrimSpace(cf))] = true
		}
		postActs := 0
		for _, u := range compUsages {
			if changedSet[filepath.ToSlash(strings.TrimSpace(u.ComponentPath))] &&
				(p.Timestamp == "" || u.RecordedAt == "" || u.RecordedAt >= p.Timestamp) {
				postActs += max(1, u.CallCount)
			}
		}

		imp := PromotionImpact{
			ProposalID:               p.ProposalID,
			AppliedAt:                p.Timestamp,
			Mode:                     p.Mode,
			ChangedFilesCount:        len(p.ChangedFiles),
			LessonCount:              len(p.LessonIDs),
			AlwaysOnBytes:            p.AlwaysOnBytes,
			PreTasks:                 len(pre),
			PreAllPassPct:            preStats.allPassPct,
			PreMeanCovPct:            preStats.meanCovPct,
			PostTasks:                len(post),
			PostAllPassPct:           postStats.allPassPct,
			PostMeanCovPct:           postStats.meanCovPct,
			PostDefectRatePct:        postStats.defectRatePct,
			ComponentActivationsPost: postActs,
		}
		if preStats.allPassPct != nil && postStats.allPassPct != nil {
			d := round2(*postStats.allPassPct - *preStats.allPassPct)
			imp.DeltaAllPassPct = &d
		}
		if preStats.meanCovPct != nil && postStats.meanCovPct != nil {
			d := round2(*postStats.meanCovPct - *preStats.meanCovPct)
			imp.DeltaCovPct = &d
		}
		rep.Promotions = append(rep.Promotions, imp)
	}
	slices.SortFunc(rep.Promotions, func(a, b PromotionImpact) int {
		return cmp.Compare(b.AppliedAt, a.AppliedAt)
	})
	return rep, nil
}

type cohortStats struct {
	allPassPct    *float64
	meanScorePct  *float64
	meanCovPct    *float64
	defectRatePct *float64
	meanTokens    int
	meanDurSec    float64
}

func summarizeTaskCohort(tasks []store.TaskResultRecord) cohortStats {
	var out cohortStats
	if len(tasks) == 0 {
		return out
	}
	var graded, allPass, covN, defects, tokN, durN int
	var scoreSum, covSum, durSum float64
	var tokSum int64
	for _, t := range tasks {
		if t.Graded {
			graded++
			if t.AllPass {
				allPass++
			}
			if t.ScorePct != nil {
				scoreSum += *t.ScorePct
			}
		}
		if t.CoveragePct != nil {
			covSum += *t.CoveragePct
			covN++
		}
		if t.StaticBlocking > 0 || t.FailFirstRepros > 0 || t.LLMBlocking > 0 {
			defects++
		}
		if tot := t.InputTokens + t.OutputTokens; tot > 0 {
			tokSum += int64(tot)
			tokN++
		}
		if t.DurationSec > 0 {
			durSum += t.DurationSec
			durN++
		}
	}
	if graded > 0 {
		ap := round2(100.0 * float64(allPass) / float64(graded))
		ms := round2(scoreSum / float64(graded))
		out.allPassPct = &ap
		out.meanScorePct = &ms
	}
	if covN > 0 {
		mc := round2(covSum / float64(covN))
		out.meanCovPct = &mc
	}
	dr := round2(100.0 * float64(defects) / float64(len(tasks)))
	out.defectRatePct = &dr
	if tokN > 0 {
		out.meanTokens = int(math.Round(float64(tokSum) / float64(tokN)))
	}
	if durN > 0 {
		out.meanDurSec = round2(durSum / float64(durN))
	}
	return out
}

func classifyComponentTag(cu ComponentUtility, minElig int, now time.Time) string {
	if cu.ActivatedTasks == 0 {
		if !cu.InCurrentHarness {
			return "insufficient_data"
		}
		if cu.EligibleTasks >= minElig {
			return "unused_prune_candidate"
		}
		if cu.PromotedAt != "" && cu.EligibleTasks >= 5 {
			if ts, err := time.Parse(time.RFC3339, cu.PromotedAt); err == nil && now.Sub(ts).Hours() >= 14*24 {
				return "unused_prune_candidate"
			}
		}
		return "insufficient_data"
	}
	if cu.ActivatedTasks >= 3 {
		if (cu.PassRateDeltaPct != nil && *cu.PassRateDeltaPct <= -10.0) ||
			(cu.ActivatedDefectRatePct != nil && *cu.ActivatedDefectRatePct >= 25.0) {
			return "review_regression"
		}
		if (cu.ActivatedAllPassPct != nil && *cu.ActivatedAllPassPct >= 90.0) ||
			(cu.PassRateDeltaPct != nil && *cu.PassRateDeltaPct >= 0) {
			return "high_value"
		}
	}
	return "active"
}

func classifyHarnessComponentKind(rel string) string {
	norm := filepath.ToSlash(strings.TrimSpace(rel))
	switch {
	case strings.HasPrefix(norm, "skills/") && strings.HasSuffix(norm, "/SKILL.md"):
		return "skill"
	case strings.HasPrefix(norm, "agents/") && strings.HasSuffix(norm, ".md"):
		return "subagent"
	case strings.HasPrefix(norm, "scripts/") && (strings.HasSuffix(norm, ".go") || strings.HasSuffix(norm, ".sh")):
		if strings.Contains(norm, "guard_") {
			return "hook"
		}
		return "script"
	default:
		return ""
	}
}

// RenderUtilityMarkdown formats a UtilityReport as concise GitHub-flavored Markdown.
func RenderUtilityMarkdown(rep UtilityReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Harness Component & Lesson Utility Report\n\n")
	fmt.Fprintf(&b, "- **Generated:** %s\n", rep.GeneratedAt)
	fmt.Fprintf(&b, "- **Tasks analyzed:** %d | **Components:** %d | **Promoted lessons:** %d | **Prune candidates:** %d\n\n",
		rep.TotalTasks, rep.TotalComponents, rep.TotalPromotedLessons, len(rep.PruneCandidates))

	b.WriteString("## 1. Harness Component Usage & Usefulness\n\n")
	if len(rep.Components) == 0 {
		b.WriteString("_No component usage records found. Run `charness2go db migrate` to backfill existing trajectories._\n\n")
	} else {
		b.WriteString("| Component | Kind | Tag | Activated / Eligible | Rate | Calls | Pass % | Delta vs Base | Defect % | Bytes |\n")
		b.WriteString("| :--- | :--- | :--- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |\n")
		for _, c := range rep.Components {
			passStr := "—"
			if c.ActivatedAllPassPct != nil {
				passStr = fmt.Sprintf("%.1f%%", *c.ActivatedAllPassPct)
			}
			deltaStr := "—"
			if c.PassRateDeltaPct != nil {
				deltaStr = fmt.Sprintf("%+.1f%%", *c.PassRateDeltaPct)
			}
			defStr := "—"
			if c.ActivatedDefectRatePct != nil {
				defStr = fmt.Sprintf("%.1f%%", *c.ActivatedDefectRatePct)
			}
			bytesStr := fmt.Sprintf("%dB", c.FileBytes)
			if c.TriggerLineBytes > 0 {
				bytesStr += fmt.Sprintf(" (+%dB trig)", c.TriggerLineBytes)
			}
			fmt.Fprintf(&b, "| `%s` | %s | `%s` | %d / %d | %.1f%% | %d | %s | %s | %s | %s |\n",
				c.ComponentPath, c.Kind, c.Tag, c.ActivatedTasks, c.EligibleTasks, c.ActivationRatePct,
				c.TotalCalls, passStr, deltaStr, defStr, bytesStr)
		}
		b.WriteString("\n")
	}

	if len(rep.PruneCandidates) > 0 {
		b.WriteString("## 2. Unused Prune Candidates\n\n")
		for _, p := range rep.PruneCandidates {
			extra := ""
			if p.TriggerLineNum > 0 {
				extra = fmt.Sprintf(" + `guardrails.md:%d` (%d B)", p.TriggerLineNum, p.TriggerLineBytes)
			}
			fmt.Fprintf(&b, "- **`%s`** — 0 activations across %d eligible task(s), reclaimable: %d B%s\n",
				p.ComponentPath, p.EligibleTasks, p.FileBytes, extra)
		}
		b.WriteString("\n")
	}

	if len(rep.Promotions) > 0 {
		b.WriteString("## 3. Promotion Cohort Before/After Impact\n\n")
		b.WriteString("| Proposal | Applied | Mode | Files | Pre Tasks (Pass%) | Post Tasks (Pass%) | Pass Delta | Cov Delta | Post Activations |\n")
		b.WriteString("| :--- | :--- | :--- | ---: | ---: | ---: | ---: | ---: | ---: |\n")
		for _, p := range rep.Promotions {
			preStr := fmt.Sprintf("%d", p.PreTasks)
			if p.PreAllPassPct != nil {
				preStr = fmt.Sprintf("%d (%.1f%%)", p.PreTasks, *p.PreAllPassPct)
			}
			postStr := fmt.Sprintf("%d", p.PostTasks)
			if p.PostAllPassPct != nil {
				postStr = fmt.Sprintf("%d (%.1f%%)", p.PostTasks, *p.PostAllPassPct)
			}
			dPass := "—"
			if p.DeltaAllPassPct != nil {
				dPass = fmt.Sprintf("%+.1f%%", *p.DeltaAllPassPct)
			}
			dCov := "—"
			if p.DeltaCovPct != nil {
				dCov = fmt.Sprintf("%+.1f%%", *p.DeltaCovPct)
			}
			fmt.Fprintf(&b, "| `%s` | %s | %s | %d | %s | %s | %s | %s | %d |\n",
				p.ProposalID, p.AppliedAt, p.Mode, p.ChangedFilesCount, preStr, postStr, dPass, dCov, p.ComponentActivationsPost)
		}
		b.WriteString("\n")
	}

	if len(rep.Lessons) > 0 {
		b.WriteString("## 4. Promoted & Embedded Lesson Utility\n\n")
		b.WriteString("| Lesson ID | Domain | Status | Tag | Activated | VM Briefs | Outcome Pass % |\n")
		b.WriteString("| :--- | :--- | :--- | :--- | ---: | ---: | ---: |\n")
		limit := min(len(rep.Lessons), 30)
		for _, l := range rep.Lessons[:limit] {
			pStr := "—"
			if l.OutcomePassRatePct != nil {
				pStr = fmt.Sprintf("%.1f%%", *l.OutcomePassRatePct)
			}
			fmt.Fprintf(&b, "| `%s` | %s | %s | `%s` | %d | %d | %s |\n",
				l.LessonID, l.Domain, l.Status, l.Tag, l.ActivatedTasks, l.VMEmbeddedTasks, pStr)
		}
		if len(rep.Lessons) > limit {
			fmt.Fprintf(&b, "\n_... (%d more lesson rows omitted; pass `--json` for full output)_\n", len(rep.Lessons)-limit)
		}
	}
	return b.String()
}
