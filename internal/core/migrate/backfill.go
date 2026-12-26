// Package migrate implements idempotent disk-to-SQLite backfill from legacy
// runs/ directories (adapt namespaces, work batches, domain libraries,
// promotions, web jobs, and gdrive/gem/git/out patches) into store.Store.
package migrate

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/core/eval"
	"github.com/bdkaizer/cine-harness2go/internal/core/promote"
	"github.com/bdkaizer/cine-harness2go/internal/core/runmark"
	"github.com/bdkaizer/cine-harness2go/internal/core/store"
	"github.com/bdkaizer/cine-harness2go/internal/substrate/agy"
)

const maxEmbeddedPatchBytes = 512 * 1024

// BackfillOptions configures a disk-to-SQLite migration pass.
type BackfillOptions struct {
	RunsDir        string
	BaseHarness    string
	PromotionsRoot string // defaults to <RunsDir>/promotions
	WebJobsDir     string // defaults to <RunsDir>/_web_jobs
	GemOutDir      string // optional gdrive/gem/git/out directory to index
}

// BackfillFromDisk idempotently scans existing on-disk runs, libraries,
// promotions, web jobs, and optional gem/git/out patches, upserting all
// structured records into st while leaving disk files untouched.
func BackfillFromDisk(ctx context.Context, st *store.Store, opts BackfillOptions) (store.BackfillSummary, error) {
	sum := store.BackfillSummary{
		SourcePath: opts.RunsDir,
		RanAt:      time.Now().UTC().Format(time.RFC3339),
	}

	absRuns := ""
	if strings.TrimSpace(opts.RunsDir) != "" {
		var err error
		absRuns, err = filepath.Abs(opts.RunsDir)
		if err != nil {
			return sum, err
		}
		sum.SourcePath = absRuns
	}

	// 1. Backfill all `runs/adapt/*` and `runs/work*` runs & task metrics.
	if absRuns != "" {
		items, err := eval.DiscoverRuns(absRuns)
		if err != nil {
			return sum, err
		}
		for _, it := range items {
			snap, sErr := eval.LoadRunSnapshot(it.Path, it.ID)
			if sErr != nil {
				continue
			}
			if err := UpsertRunSnapshot(ctx, st, snap); err != nil {
				return sum, err
			}
			sum.RunsUpserted++
			sum.TasksUpserted += len(snap.Tasks)
		}

		// 2. Backfill all experience libraries into lessons + FTS5.
		libs, err := eval.DiscoverLibraries(absRuns)
		if err != nil {
			return sum, err
		}
		for _, lib := range libs {
			judgedPath := findJudgedForLibrary(absRuns, lib)
			cands, lErr := eval.ExtractLessons(eval.ExtractLessonsOptions{
				LibraryRoot: lib.Path,
				JudgedPath:  judgedPath,
				BaseHarness: opts.BaseHarness,
				Suite:       lib.Suite,
			})
			if lErr != nil {
				continue
			}
			for _, c := range cands {
				rec := LessonCandidateToRecord(c)
				if strings.TrimSpace(rec.Lesson) == "" {
					continue
				}
				if err := st.UpsertLesson(ctx, rec); err != nil {
					return sum, err
				}
				sum.LessonsUpserted++
			}
		}

		// 3. Backfill promotion proposals and ledger.
		promoRoot := strings.TrimSpace(opts.PromotionsRoot)
		if promoRoot == "" {
			promoRoot = filepath.Join(absRuns, "promotions")
		}
		if props, pErr := promote.ListProposals(promoRoot); pErr == nil {
			for _, p := range props {
				if err := UpsertPromotion(ctx, st, p); err != nil {
					return sum, err
				}
				sum.PromosUpserted++
				if p.Status == "applied" {
					for _, lid := range p.LessonIDs {
						_ = st.MarkLessonPromoted(ctx, lid, p.ID)
					}
				}
			}
		}
		if ledger, lErr := promote.LoadLedger(promoRoot); lErr == nil {
			for _, e := range ledger {
				if err := st.UpsertPromotionLedger(ctx, store.PromotionLedgerRecord{
					Timestamp:     e.Timestamp,
					Action:        e.Action,
					ProposalID:    e.ProposalID,
					TargetHarness: e.TargetHarness,
					Mode:          e.Mode,
					LessonIDs:     e.LessonIDs,
					ChangedFiles:  e.ChangedFiles,
					AlwaysOnBytes: e.AlwaysOnBytes,
				}); err != nil {
					return sum, err
				}
			}
		}

		// 4. Backfill persisted web jobs.
		jobsDir := strings.TrimSpace(opts.WebJobsDir)
		if jobsDir == "" {
			jobsDir = filepath.Join(absRuns, "_web_jobs")
		}
		if matches, gErr := filepath.Glob(filepath.Join(jobsDir, "*.json")); gErr == nil {
			for _, mp := range matches {
				raw, rErr := os.ReadFile(mp)
				if rErr != nil {
					continue
				}
				var j struct {
					ID          string   `json:"id"`
					Kind        string   `json:"kind"`
					Args        []string `json:"args"`
					Status      string   `json:"status"`
					ExitCode    int      `json:"exit_code"`
					StartedAt   string   `json:"started_at"`
					FinishedAt  string   `json:"finished_at"`
					DurationSec float64  `json:"duration_sec"`
					Error       string   `json:"error"`
					Logs        []string `json:"logs"`
				}
				if json.Unmarshal(raw, &j) != nil || j.ID == "" {
					continue
				}
				if err := st.UpsertWebJob(ctx, store.WebJobRecord{
					JobID:       j.ID,
					Kind:        j.Kind,
					Args:        j.Args,
					Status:      j.Status,
					ExitCode:    j.ExitCode,
					StartedAt:   j.StartedAt,
					FinishedAt:  j.FinishedAt,
					DurationSec: j.DurationSec,
					Error:       j.Error,
					Logs:        j.Logs,
				}); err != nil {
					return sum, err
				}
				sum.JobsUpserted++
			}
		}
	}

	// 5. Optional read-only index of existing patches in gdrive/gem/git/out.
	if outDir := strings.TrimSpace(opts.GemOutDir); outDir != "" {
		entries, rErr := os.ReadDir(outDir)
		if rErr == nil {
			for _, e := range entries {
				if e.IsDir() {
					continue
				}
				name := e.Name()
				superseded := false
				stem := ""
				switch {
				case strings.HasSuffix(name, ".patch"):
					stem = strings.TrimSuffix(name, ".patch")
				case strings.HasSuffix(name, ".patch.superseded"):
					stem = strings.TrimSuffix(name, ".patch.superseded")
					superseded = true
				default:
					continue
				}
				parts := strings.Split(stem, "__")
				if len(parts) < 4 {
					continue
				}
				repo, tsStr, baseSHA, slug := parts[0], parts[1], parts[2], strings.Join(parts[3:], "__")
				patchPath := filepath.Join(outDir, name)
				rawPatch, pErr := os.ReadFile(patchPath)
				if pErr != nil {
					continue
				}
				patchSHA := store.SHA256Hex(rawPatch)
				dispatchID := "vm-legacy-" + patchSHA[:12]

				metaPath := filepath.Join(outDir, stem+".meta.json")
				if superseded {
					if _, err := os.Stat(metaPath + ".superseded"); err == nil {
						metaPath += ".superseded"
					}
				}
				var metaRaw string
				branch := slug
				prTitle := ""
				if mBytes, mErr := os.ReadFile(metaPath); mErr == nil {
					metaRaw = string(mBytes)
					var m struct {
						DispatchID string `json:"dispatch_id"`
						Branch     string `json:"branch"`
						PRTitle    string `json:"pr_title"`
					}
					if json.Unmarshal(mBytes, &m) == nil {
						if strings.TrimSpace(m.DispatchID) != "" {
							dispatchID = strings.TrimSpace(m.DispatchID)
						}
						if strings.TrimSpace(m.Branch) != "" {
							branch = strings.TrimSpace(m.Branch)
						}
						prTitle = strings.TrimSpace(m.PRTitle)
					}
				}
				status := "ingested"
				if superseded {
					status = "superseded"
				}
				createdAt := time.Now().UTC().Format(time.RFC3339)
				if parsed, tErr := time.Parse("20060102-150405Z", tsStr); tErr == nil {
					createdAt = parsed.UTC().Format(time.RFC3339)
				}
				if err := st.UpsertDispatch(ctx, store.VMDispatchRecord{
					DispatchID:          dispatchID,
					Repo:                repo,
					Domain:              "general",
					Branch:              branch,
					BaseSHA:             baseSHA,
					PRTitle:             prTitle,
					Status:              status,
					IngestedPatchPath:   patchPath,
					IngestedPatchSHA256: patchSHA,
					IngestedMetaJSON:    metaRaw,
					CreatedAt:           createdAt,
				}); err != nil {
					return sum, err
				}
				sum.VMUpserted++
			}
		}
	}

	// 6. Attribute component activations and embedded VM brief lessons to lesson_usage.
	_ = AttributeAllLessonUsage(ctx, st)

	if err := st.RecordBackfill(ctx, sum); err != nil {
		return sum, err
	}
	return sum, nil
}

// UpsertRunSnapshot writes a normalized eval.RunSnapshot and all its tasks into st.
func UpsertRunSnapshot(ctx context.Context, st *store.Store, snap eval.RunSnapshot) error {
	origin := "local-adapt"
	switch snap.Kind {
	case "work":
		origin = "local-work"
	case "gemvm":
		origin = "gemvm"
	}
	updatedAt := snap.FinishedAt
	if updatedAt == "" {
		updatedAt = snap.StartedAt
	}
	if updatedAt == "" {
		updatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	// Pre-extract component usage and harness fingerprints for all tasks so runs.base_harness_fp is populated.
	type taskUsageInfo struct {
		usage  agy.RolloutComponentUsage
		txPath string
	}
	usageByTask := make(map[string]taskUsageInfo, len(snap.TaskOrder))
	baseHarnessFP := ""
	for _, tid := range snap.TaskOrder {
		tm, ok := snap.Tasks[tid]
		if !ok || tm.RunDir == "" {
			continue
		}
		doc, txPath := agy.LoadOrExtractComponentUsage(tm.RunDir)
		usageByTask[tid] = taskUsageInfo{usage: doc, txPath: txPath}
		if baseHarnessFP == "" && doc.HarnessFP != "" {
			baseHarnessFP = doc.HarnessFP
		}
	}

	r := store.RunRecord{
		RunID:                snap.ID,
		Kind:                 snap.Kind,
		Origin:               origin,
		Label:                snap.Label,
		Path:                 snap.Path,
		Suite:                snap.Suite,
		Mode:                 snap.Mode,
		K:                    snap.K,
		Tag:                  snap.Tag,
		SolverModel:          snap.SolverModel,
		ProposerModel:        snap.ProposerModel,
		SelectorModel:        snap.SelectorModel,
		LibraryRoot:          snap.LibraryRoot,
		BaseHarnessFP:        baseHarnessFP,
		Status:               "ok",
		TasksTotal:           snap.Aggregate.NTasks,
		TasksGraded:          snap.Aggregate.NGraded,
		MeanScorePct:         snap.Aggregate.MeanScorePct,
		AllPassPct:           snap.Aggregate.AllPassPct,
		MeanCovPct:           snap.Aggregate.MeanCoveragePct,
		CIPassCount:          snap.Aggregate.CIPassCount,
		CITotalCount:         snap.Aggregate.CITotalCount,
		TotalTests:           snap.Aggregate.TotalTests,
		TotalProdLOC:         snap.Aggregate.TotalProdLOC,
		TotalTestLOC:         snap.Aggregate.TotalTestLOC,
		TotalStaticBlocking:  snap.Aggregate.TotalStaticBlocking,
		TotalLLMBlocking:     snap.Aggregate.TotalLLMBlocking,
		TotalFailFirstRepros: snap.Aggregate.TotalFailFirstRepros,
		DurationSec:          snap.DurationSec,
		SpendUSD:             snap.TotalSpendUSD,
		StartedAt:            snap.StartedAt,
		FinishedAt:           snap.FinishedAt,
		UpdatedAt:            updatedAt,
	}
	for _, tm := range snap.Tasks {
		if tm.LLMJudgeModel != "" {
			r.JudgeModel = tm.LLMJudgeModel
			break
		}
	}
	if err := st.UpsertRun(ctx, r); err != nil {
		return err
	}
	for _, tid := range snap.TaskOrder {
		tm, ok := snap.Tasks[tid]
		if !ok {
			continue
		}
		patchText := ""
		patchSHA := ""
		if tm.PatchPath != "" {
			if raw, pErr := os.ReadFile(tm.PatchPath); pErr == nil && len(raw) <= maxEmbeddedPatchBytes {
				patchText = string(raw)
				patchSHA = store.SHA256Hex(raw)
			}
		}
		uInfo := usageByTask[tid]
		transcriptPath := uInfo.txPath
		tr := store.TaskResultRecord{
			RunID:           snap.ID,
			TaskID:          tm.TaskID,
			Label:           tm.Label,
			Domain:          tm.Domain,
			Branch:          tm.Branch,
			RunDir:          tm.RunDir,
			PatchPath:       tm.PatchPath,
			PatchSHA256:     patchSHA,
			PatchText:       patchText,
			Chosen:          true,
			ChosenIsBase:    tm.ChosenIsBase,
			OK:              tm.Error == "",
			Graded:          tm.Graded,
			AllPass:         tm.AllPass,
			NPassed:         tm.NPassed,
			NCriteria:       tm.NCriteria,
			ScorePct:        tm.ScorePct,
			TestPassed:      tm.TestPassed,
			TestTotal:       tm.TestTotal,
			VetOK:           tm.VetOK,
			LintOK:          tm.LintOK,
			CIOK:            tm.CIOK,
			CoveragePct:     tm.CoveragePct,
			ProdLOC:         tm.ProdLOC,
			TestLOC:         tm.TestLOC,
			ChangedFiles:    tm.ChangedFiles,
			DurationSec:     tm.DurationSec,
			TranscriptPath:  transcriptPath,
			HarnessFP:       uInfo.usage.HarnessFP,
			StaticBlocking:  tm.StaticBlocking,
			StaticAdvisory:  tm.StaticAdvisory,
			LLMJudgeModel:   tm.LLMJudgeModel,
			LLMJudgeVerdict: tm.LLMJudgeVerdict,
			LLMBlocking:     tm.LLMBlocking,
			LLMMinor:        tm.LLMMinor,
			FailFirstRepros: tm.FailFirstRepros,
			Error:           tm.Error,
			UpdatedAt:       updatedAt,
		}
		if err := st.UpsertTaskResult(ctx, tr); err != nil {
			return err
		}
		if len(uInfo.usage.Activations) > 0 {
			cuRecs := make([]store.ComponentUsageRecord, 0, len(uInfo.usage.Activations))
			for _, a := range uInfo.usage.Activations {
				cuRecs = append(cuRecs, store.ComponentUsageRecord{
					RunID:         snap.ID,
					TaskID:        tm.TaskID,
					Label:         tm.Label,
					ComponentPath: a.ComponentPath,
					Kind:          a.Kind,
					CallCount:     a.CallCount,
					FirstStep:     a.FirstStep,
					HarnessFP:     uInfo.usage.HarnessFP,
					Source:        uInfo.usage.Source,
					RecordedAt:    updatedAt,
				})
			}
			if err := st.ReplaceTaskComponentUsage(ctx, snap.ID, tm.TaskID, tm.Label, cuRecs); err != nil {
				return err
			}
		}
		if len(tm.Findings) > 0 {
			recs := make([]store.JudgeFindingRecord, 0, len(tm.Findings))
			for _, f := range tm.Findings {
				recs = append(recs, store.JudgeFindingRecord{
					RunID:        snap.ID,
					TaskID:       tm.TaskID,
					Label:        tm.Label,
					Layer:        f.Layer,
					Axis:         f.Axis,
					RuleID:       f.RuleID,
					Severity:     f.Severity,
					FilePath:     f.File,
					LineNum:      f.Line,
					ReqRef:       f.ReqRef,
					Title:        f.Title,
					Detail:       f.Detail,
					SuggestedFix: f.SuggestedFix,
					TestName:     f.TestName,
					TestStatus:   f.TestStatus,
					TestCode:     f.TestCode,
					TestOutput:   f.TestOutput,
					CreatedAt:    updatedAt,
				})
			}
			if err := st.ReplaceTaskFindings(ctx, snap.ID, tm.TaskID, tm.Label, recs); err != nil {
				return err
			}
		}
	}
	_ = AttributeRunLessonUsage(ctx, st, snap.ID)
	return nil
}

// AttributeAllLessonUsage rebuilds lesson_usage attributions across all stored
// component_usage rows (joining active promotion_ledger entries) and vm_dispatches
// embedded lessons_json rows.
func AttributeAllLessonUsage(ctx context.Context, st *store.Store) error {
	if st == nil {
		return nil
	}
	runs, err := st.ListRuns(ctx, store.RunFilter{})
	if err == nil {
		for _, r := range runs {
			_ = AttributeRunLessonUsage(ctx, st, r.RunID)
		}
	}
	dispatches, err := st.ListDispatches(ctx, "", "", 0)
	if err == nil {
		for _, d := range dispatches {
			if d.RunID == "" || d.LessonsJSON == "" || d.LessonsJSON == "[]" {
				continue
			}
			var embedded []struct {
				LessonID string `json:"lesson_id"`
			}
			if json.Unmarshal([]byte(d.LessonsJSON), &embedded) != nil || len(embedded) == 0 {
				continue
			}
			recs := make([]store.LessonUsageRecord, 0, len(embedded))
			for _, e := range embedded {
				if strings.TrimSpace(e.LessonID) == "" {
					continue
				}
				recs = append(recs, store.LessonUsageRecord{
					RunID:      d.RunID,
					TaskID:     d.DispatchID,
					Label:      "gemvm",
					LessonID:   strings.TrimSpace(e.LessonID),
					UsageKind:  "gemvm_brief",
					CallCount:  1,
					RecordedAt: d.UpdatedAt,
				})
			}
			if len(recs) > 0 {
				_ = st.ReplaceTaskLessonUsage(ctx, d.RunID, d.DispatchID, "gemvm", "gemvm_brief", recs)
			}
		}
	}
	return nil
}

// AttributeRunLessonUsage attributes component_usage rows for runID to promoted lessons
// via active promotion_ledger entries whose timestamp precedes the usage record.
func AttributeRunLessonUsage(ctx context.Context, st *store.Store, runID string) error {
	if st == nil || strings.TrimSpace(runID) == "" {
		return nil
	}
	usages, err := st.ListComponentUsage(ctx, store.UsageFilter{RunID: runID})
	if err != nil || len(usages) == 0 {
		return err
	}
	ledger, err := st.ListPromotionLedger(ctx)
	if err != nil || len(ledger) == 0 {
		return err
	}
	lessons, _ := st.ListAllLessons(ctx)
	lessonFiles := make(map[string]map[string]bool, len(lessons))
	lessonMeta := make(map[string]store.LessonRecord, len(lessons))
	for _, l := range lessons {
		lessonMeta[l.LessonID] = l
		fset := make(map[string]bool)
		for _, part := range strings.Split(l.Component, ",") {
			if p := filepath.ToSlash(strings.TrimSpace(part)); p != "" {
				fset[p] = true
			}
		}
		if l.ModifiedFilesJSON != "" && l.ModifiedFilesJSON != "[]" {
			var diffs []struct {
				Path string `json:"path"`
			}
			if json.Unmarshal([]byte(l.ModifiedFilesJSON), &diffs) == nil {
				for _, d := range diffs {
					if p := filepath.ToSlash(strings.TrimSpace(d.Path)); p != "" {
						fset[p] = true
					}
				}
			}
		}
		lessonFiles[l.LessonID] = fset
	}

	// Compute active applied ledger entries (excluding rolled-back proposals).
	rolledBack := make(map[string]bool)
	for _, e := range ledger {
		if e.Action == "rollback" {
			rolledBack[e.ProposalID] = true
		}
	}
	var active []store.PromotionLedgerRecord
	for _, e := range ledger {
		if e.Action == "apply" && !rolledBack[e.ProposalID] && len(e.LessonIDs) > 0 {
			active = append(active, e)
		}
	}
	if len(active) == 0 {
		return nil
	}

	type taskKey struct {
		taskID string
		label  string
	}
	byTask := make(map[taskKey][]store.LessonUsageRecord)
	for _, u := range usages {
		comp := filepath.ToSlash(strings.TrimSpace(u.ComponentPath))
		// Skip always-invoked universal workflow components (already tracked in ComponentUtility)
		// so domain-specific promoted lessons reflect true domain-skill activation rather than
		// inheriting 100% of unrelated tasks via diff-reviewer / go-diff-audit.
		if isUniversalWorkflowComponent(comp) {
			continue
		}
		tk := taskKey{taskID: u.TaskID, label: u.Label}
		seenLesson := make(map[string]bool)
		for _, p := range active {
			if p.Timestamp != "" && u.RecordedAt != "" && p.Timestamp > u.RecordedAt {
				continue
			}
			touchesComp := false
			for _, cf := range p.ChangedFiles {
				if filepath.ToSlash(strings.TrimSpace(cf)) == comp {
					touchesComp = true
					break
				}
			}
			if !touchesComp {
				continue
			}
			// 1. Exact match against lesson Component / ModifiedFilesJSON.
			var matched []string
			for _, lid := range p.LessonIDs {
				if fset := lessonFiles[lid]; fset[comp] {
					matched = append(matched, lid)
				}
			}
			// 2. Domain/slug token overlap for curator-synthesized/renamed components.
			if len(matched) == 0 {
				compTokens := attributionTokens(comp)
				for _, lid := range p.LessonIDs {
					l := lessonMeta[lid]
					lTokens := attributionTokens(l.Domain + " " + l.SourceTask + " " + l.Component + " " + l.Cue)
					if hasTokenOverlap(compTokens, lTokens) {
						matched = append(matched, lid)
					}
				}
			}
			// 3. Fallback to all proposal lessons when a newly synthesized domain component
			// shares no lexical token with its source lessons.
			if len(matched) == 0 {
				matched = p.LessonIDs
			}
			for _, lid := range matched {
				if seenLesson[lid] {
					continue
				}
				seenLesson[lid] = true
				byTask[tk] = append(byTask[tk], store.LessonUsageRecord{
					RunID:         runID,
					TaskID:        u.TaskID,
					Label:         u.Label,
					LessonID:      lid,
					ProposalID:    p.ProposalID,
					ComponentPath: comp,
					UsageKind:     "activated_component",
					CallCount:     u.CallCount,
					RecordedAt:    u.RecordedAt,
				})
			}
		}
	}
	for tk, recs := range byTask {
		if err := st.ReplaceTaskLessonUsage(ctx, runID, tk.taskID, tk.label, "activated_component", recs); err != nil {
			return err
		}
	}
	return nil
}

func isUniversalWorkflowComponent(comp string) bool {
	switch filepath.ToSlash(strings.TrimSpace(comp)) {
	case "agents/diff-reviewer.md",
		"agents/test-runner.md",
		"agents/repo-explorer.md",
		"skills/go-diff-audit/SKILL.md",
		"skills/reproduce-first/SKILL.md",
		"scripts/diff_summary.go",
		"scripts/cover_changed.go",
		"scripts/guard_git.go",
		"scripts/guard_oracle_fence.go":
		return true
	default:
		return false
	}
}

func attributionTokens(s string) map[string]bool {
	out := make(map[string]bool)
	stop := map[string]bool{
		"skill": true, "skills": true, "script": true, "scripts": true,
		"agent": true, "agents": true, "cine": true, "staged": true,
		"tools": true, "harness": true, "the": true, "and": true, "for": true,
		"with": true, "from": true, "that": true, "this": true,
	}
	var cur strings.Builder
	flush := func() {
		tok := cur.String()
		cur.Reset()
		if len(tok) >= 3 && !stop[tok] {
			out[tok] = true
		}
	}
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

func hasTokenOverlap(a, b map[string]bool) bool {
	for tok := range a {
		if b[tok] {
			return true
		}
	}
	return false
}

// LessonCandidateToRecord converts an eval.LessonCandidate to a store.LessonRecord.
func LessonCandidateToRecord(c eval.LessonCandidate) store.LessonRecord {
	verdict := "unknown"
	var comps []string
	for _, e := range c.Edits {
		if e.Component != "" {
			comps = append(comps, e.Component)
		}
		v := strings.ToLower(strings.TrimSpace(e.Verdict))
		if v == "helped" {
			verdict = "helped"
		} else if verdict == "unknown" && v != "" {
			verdict = v
		}
	}
	editsJSON := "[]"
	if len(c.Edits) > 0 {
		if b, err := json.Marshal(c.Edits); err == nil {
			editsJSON = string(b)
		}
	}
	judgeJSON := ""
	if c.JudgeScore != nil {
		if b, err := json.Marshal(c.JudgeScore); err == nil {
			judgeJSON = string(b)
		}
	}
	modJSON := "[]"
	if len(c.ModifiedFiles) > 0 {
		if b, err := json.Marshal(c.ModifiedFiles); err == nil {
			modJSON = string(b)
		}
	}
	return store.LessonRecord{
		LessonID:          c.ID,
		Suite:             c.Suite,
		LibraryRoot:       c.LibraryRoot,
		Mode:              c.Mode,
		Domain:            c.Domain,
		SourceRun:         c.RunID,
		SourceTask:        c.TaskID,
		TaskSlug:          c.TaskSlug,
		AdoptedLabel:      c.AdoptedLabel,
		Component:         strings.Join(comps, ", "),
		Verdict:           verdict,
		Confidence:        c.Confidence,
		ConfidenceLevel:   c.ConfidenceLevel,
		Cue:               c.Cue,
		Lesson:            c.Lesson,
		Evidence:          c.Evidence,
		EditsJSON:         editsJSON,
		JudgeScoreJSON:    judgeJSON,
		ModifiedFilesJSON: modJSON,
		HarnessDir:        c.HarnessDir,
		ExperiencePath:    c.ExperiencePath,
		Why:               c.Why,
		ComponentsSummary: c.ComponentsSummary,
	}
}

// UpsertPromotion persists a promote.Proposal into st.
func UpsertPromotion(ctx context.Context, st *store.Store, p promote.Proposal) error {
	afterFP := strings.TrimSpace(p.AfterHarnessFP)
	if afterFP == "" && strings.TrimSpace(p.StagedHarnessDir) != "" {
		if stInfo, sErr := os.Stat(p.StagedHarnessDir); sErr == nil && stInfo.IsDir() {
			afterFP, _ = runmark.Fingerprint(p.StagedHarnessDir)
		}
	}
	raw, _ := json.Marshal(p)
	return st.UpsertPromotion(ctx, store.PromotionRecord{
		ProposalID:       p.ID,
		Status:           p.Status,
		Mode:             p.Mode,
		TargetHarness:    p.TargetHarness,
		PromotionsRoot:   p.PromotionsRoot,
		StagedHarnessDir: p.StagedHarnessDir,
		BackupHarnessDir: p.BackupHarnessDir,
		DiffPath:         p.DiffPath,
		AlwaysOnBefore:   p.Validation.AlwaysOnBytesBefore,
		AlwaysOnAfter:    p.Validation.AlwaysOnBytesAfter,
		AfterHarnessFP:   afterFP,
		Valid:            p.Validation.Valid,
		ProposalJSON:     string(raw),
		CreatedAt:        p.CreatedAt,
		UpdatedAt:        p.UpdatedAt,
	})
}

func findJudgedForLibrary(absRuns string, lib eval.LibrarySummary) string {
	// Best-effort match: runs/adapt/<suite>-*/judged.json
	matches, _ := filepath.Glob(filepath.Join(absRuns, "adapt", lib.Suite+"-*", "judged.json"))
	if len(matches) == 1 {
		return matches[0]
	}
	// Try matching variant suffix (e.g., k1-agy-helium -> *-helium).
	parts := strings.Split(lib.Variant, "-")
	suffix := parts[len(parts)-1]
	for _, m := range matches {
		if strings.Contains(filepath.Base(filepath.Dir(m)), suffix) {
			return m
		}
	}
	if len(matches) > 0 {
		return matches[0]
	}
	return ""
}
