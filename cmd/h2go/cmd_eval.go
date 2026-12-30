package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/bench/godev"
	"github.com/bdkaizer/cine-harness2go/internal/config"
	"github.com/bdkaizer/cine-harness2go/internal/core/eval"
	"github.com/bdkaizer/cine-harness2go/internal/core/judge"
	"github.com/bdkaizer/cine-harness2go/internal/syncx"
)

type multiStringFlag []string

func (m *multiStringFlag) String() string {
	return strings.Join(*m, ",")
}

func (m *multiStringFlag) Set(val string) error {
	for _, part := range strings.Split(val, ",") {
		p := strings.TrimSpace(part)
		if p != "" {
			*m = append(*m, p)
		}
	}
	return nil
}

func runEvalCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if handled, code := isSubcommandHelp("eval", args, ctx, stdout, stderr); handled {
		return code
	}
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		_, _ = fmt.Fprintln(stdout, "Usage: h2go eval <inspect|compare|lessons|diagnose|utility|list> [flags]")
		return 0
	}
	sub := args[0]
	rest := args[1:]

	switch sub {
	case "list":
		fs := flag.NewFlagSet("h2go eval list", flag.ContinueOnError)
		fs.SetOutput(stderr)
		cfgPath := fs.String("config", "", "Path to charness.json")
		dbFlag := fs.String("db", "", "SQLite database path override")
		runsDir := fs.String("runs-dir", "", "Override runs directory")
		asJSON := fs.Bool("json", false, "Emit JSON output")
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			return 2
		}
		projCfg, baseDir, _, err := loadCLIProjectConfig(*cfgPath)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		rd := projCfg.ToRuntime(baseDir).RunsDir
		if strings.TrimSpace(*runsDir) != "" {
			rd = *runsDir
		}
		byID := make(map[string]eval.RunSummaryItem)
		if diskItems, dErr := eval.DiscoverRuns(rd); dErr == nil {
			for _, it := range diskItems {
				byID[it.ID] = it
			}
		}
		if st, _, _, sErr := openCLIStore(*cfgPath, *dbFlag, *runsDir); sErr == nil {
			if dbItems, qErr := eval.DiscoverRunsFromStore(ctx, st); qErr == nil {
				for _, it := range dbItems {
					byID[it.ID] = it
				}
			}
			_ = st.Close()
		}
		items := make([]eval.RunSummaryItem, 0, len(byID))
		for _, it := range byID {
			items = append(items, it)
		}
		slices.SortFunc(items, func(a, b eval.RunSummaryItem) int {
			if c := cmp.Compare(b.UpdatedAt, a.UpdatedAt); c != 0 {
				return c
			}
			return cmp.Compare(a.ID, b.ID)
		})
		if *asJSON {
			enc, _ := json.MarshalIndent(items, "", "  ")
			_, _ = fmt.Fprintln(stdout, string(enc))
			return 0
		}
		for _, it := range items {
			_, _ = fmt.Fprintf(stdout, "%-5s %-34s tasks=%d graded=%d mean=%.2f%% dur=%.0fs  (%s)\n",
				it.Kind, it.ID, it.Tasks, it.Graded, it.MeanScore, it.DurationSec, it.Path)
		}
		return 0

	case "inspect":
		fs := flag.NewFlagSet("h2go eval inspect", flag.ContinueOnError)
		fs.SetOutput(stderr)
		cfgPath := fs.String("config", "", "Path to charness.json")
		dbFlag := fs.String("db", "", "SQLite database path override")
		runPath := fs.String("run", "", "Path to run namespace, work batch, or SQLite run_id")
		label := fs.String("label", "", "Optional display label")
		asJSON := fs.Bool("json", false, "Emit JSON output")
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			return 2
		}
		if strings.TrimSpace(*runPath) == "" {
			_, _ = fmt.Fprintln(stderr, "error: --run <dir|run-id> is required")
			return 2
		}
		snap, err := loadRunSnapshotDiskOrStore(ctx, *cfgPath, *dbFlag, *runPath, *label)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		if *asJSON {
			enc, _ := json.MarshalIndent(snap, "", "  ")
			_, _ = fmt.Fprintln(stdout, string(enc))
			return 0
		}
		rep := eval.CompareRuns([]eval.RunSnapshot{snap}, eval.CompareOptions{})
		_, _ = fmt.Fprint(stdout, eval.RenderMarkdown(rep))
		return 0

	case "compare":
		fs := flag.NewFlagSet("h2go eval compare", flag.ContinueOnError)
		fs.SetOutput(stderr)
		cfgPath := fs.String("config", "", "Path to charness.json")
		dbFlag := fs.String("db", "", "SQLite database path override")
		var runPaths multiStringFlag
		var labels multiStringFlag
		fs.Var(&runPaths, "run", "Run directory path or SQLite run_id (repeatable or comma-separated)")
		fs.Var(&labels, "label", "Optional labels corresponding to --run entries")
		outDir := fs.String("out-dir", "", "Directory to persist eval_report.{json,md} (defaults to config eval.output_dir)")
		noSave := fs.Bool("no-save", false, "Print Markdown without writing eval_report files")
		asJSON := fs.Bool("json", false, "Print JSON instead of Markdown")
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			return 2
		}
		if len(runPaths) < 2 {
			_, _ = fmt.Fprintln(stderr, "error: provide at least two --run <dir|run-id> arguments to compare")
			return 2
		}
		projCfg, baseDir, _, err := loadCLIProjectConfig(*cfgPath)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		snaps := make([]eval.RunSnapshot, 0, len(runPaths))
		for i, rp := range runPaths {
			lbl := ""
			if i < len(labels) {
				lbl = labels[i]
			}
			snap, lErr := loadRunSnapshotDiskOrStore(ctx, *cfgPath, *dbFlag, rp, lbl)
			if lErr != nil {
				_, _ = fmt.Fprintf(stderr, "error: load %s: %v\n", rp, lErr)
				return 1
			}
			snaps = append(snaps, snap)
		}
		rep := eval.CompareRuns(snaps, eval.CompareOptions{
			MinCoveragePct:        projCfg.Eval.MinCoveragePct,
			MaxScoreRegressionPct: projCfg.Eval.MaxScoreRegressionPct,
		})
		if !*noSave {
			dest := strings.TrimSpace(*outDir)
			if dest == "" {
				dest = config.ResolveConfigPath(baseDir, projCfg.Eval.OutputDir)
			}
			if dest == "" {
				dest = filepath.Join(projCfg.ToRuntime(baseDir).RunsDir, "evals")
			}
			jp, mp, sErr := eval.SaveReport(dest, rep)
			if sErr != nil {
				_, _ = fmt.Fprintf(stderr, "error: save report: %v\n", sErr)
				return 1
			}
			_, _ = fmt.Fprintf(stderr, "saved eval report: %s\n                   %s\n", jp, mp)
		}
		if *asJSON {
			enc, _ := json.MarshalIndent(rep, "", "  ")
			_, _ = fmt.Fprintln(stdout, string(enc))
			return 0
		}
		_, _ = fmt.Fprint(stdout, eval.RenderMarkdown(rep))
		return 0

	case "lessons":
		fs := flag.NewFlagSet("h2go eval lessons", flag.ContinueOnError)
		fs.SetOutput(stderr)
		cfgPath := fs.String("config", "", "Path to charness.json")
		libRoot := fs.String("library", "", "Experience library root directory")
		judgedPath := fs.String("judged", "", "Optional judged.json to join scores onto lessons")
		baseHarness := fs.String("base-harness", "", "Base harness directory for diffing learned harnesses")
		asJSON := fs.Bool("json", false, "Emit JSON output")
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			return 2
		}
		projCfg, baseDir, _, err := loadCLIProjectConfig(*cfgPath)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		bh := strings.TrimSpace(*baseHarness)
		if bh == "" {
			bh = config.ResolveConfigPath(baseDir, projCfg.Promote.TargetHarness)
		}
		if strings.TrimSpace(*libRoot) == "" {
			libs, dErr := eval.DiscoverLibraries(projCfg.ToRuntime(baseDir).RunsDir)
			if dErr != nil {
				_, _ = fmt.Fprintf(stderr, "error: %v\n", dErr)
				return 1
			}
			if len(libs) == 0 {
				_, _ = fmt.Fprintln(stderr, "error: no libraries found; pass --library <dir>")
				return 1
			}
			var all []eval.LessonCandidate
			for _, lb := range libs {
				got, eErr := eval.ExtractLessons(eval.ExtractLessonsOptions{
					LibraryRoot:  lb.Path,
					JudgedPath:   *judgedPath,
					BaseHarness:  bh,
					Suite:        lb.Suite,
					ExcludePaths: projCfg.Promote.ExcludePaths,
				})
				if eErr == nil {
					all = append(all, got...)
				}
			}
			return printLessonCandidates(stdout, all, *asJSON)
		}
		got, err := eval.ExtractLessons(eval.ExtractLessonsOptions{
			LibraryRoot:  *libRoot,
			JudgedPath:   *judgedPath,
			BaseHarness:  bh,
			ExcludePaths: projCfg.Promote.ExcludePaths,
		})
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		return printLessonCandidates(stdout, got, *asJSON)

	case "diagnose":
		fs := flag.NewFlagSet("h2go eval diagnose", flag.ContinueOnError)
		fs.SetOutput(stderr)
		runPath := fs.String("run", "", "Path to run namespace (runs/adapt/<ns>) or work batch (runs/work-*)")
		asJSON := fs.Bool("json", false, "Emit JSON output")
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			return 2
		}
		if strings.TrimSpace(*runPath) == "" {
			_, _ = fmt.Fprintln(stderr, "error: --run <dir> is required")
			return 2
		}
		snap, err := eval.LoadRunSnapshot(*runPath, "")
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		diags := eval.DiagnoseRun(snap)
		if *asJSON {
			enc, _ := json.MarshalIndent(diags, "", "  ")
			_, _ = fmt.Fprintln(stdout, string(enc))
			return 0
		}
		if len(diags) == 0 {
			_, _ = fmt.Fprintf(stdout, "No failures or prompt gaps detected in %s (%d/%d all pass).\n",
				snap.ID, snap.Aggregate.NAllPass, snap.Aggregate.NTasks)
			return 0
		}
		var rerunIDs []string
		for _, d := range diags {
			_, _ = fmt.Fprintf(stdout, "[%s] %s (%s)\n  detail: %s\n  action: %s\n\n",
				strings.ToUpper(d.Category), d.TaskID, d.ScoreSummary, d.Detail, d.SuggestedAction)
			if d.RerunRecommended {
				rerunIDs = append(rerunIDs, d.TaskID)
			}
		}
		if len(rerunIDs) > 0 && snap.Suite != "" {
			_, _ = fmt.Fprintf(stdout, "Targeted rerun command:\n  h2go pipeline --suite %s --only-tasks %s --stages run,judge,eval,diagnose\n",
				snap.Suite, strings.Join(rerunIDs, ","))
		}
		return 0

	case "utility":
		fs := flag.NewFlagSet("h2go eval utility", flag.ContinueOnError)
		fs.SetOutput(stderr)
		cfgPath := fs.String("config", "", "Path to charness.json")
		dbFlag := fs.String("db", "", "SQLite database path override")
		targetHarness := fs.String("target-harness", "", "Target harness directory for inventory & trigger-line bytes (defaults to config promote.target_harness)")
		domain := fs.String("domain", "", "Optional domain filter")
		kind := fs.String("kind", "", "Optional kind filter: skill | script | subagent | hook | lesson | promo")
		since := fs.String("since", "", "Optional ISO date/RFC3339 lower bound")
		minEligible := fs.Int("min-eligible", 10, "Minimum eligible post-promotion tasks to flag 0-activation prune candidates")
		pruneOnly := fs.Bool("prune-candidates", false, "Show only unused_prune_candidate components")
		asJSON := fs.Bool("json", false, "Emit JSON output")
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			return 2
		}
		st, projCfg, baseDir, err := openCLIStore(*cfgPath, *dbFlag, "")
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		defer func() { _ = st.Close() }()

		th := strings.TrimSpace(*targetHarness)
		if th == "" {
			th = config.ResolveConfigPath(baseDir, projCfg.Promote.TargetHarness)
		}
		rep, err := eval.ComputeUtilityReport(ctx, st, eval.UtilityOptions{
			TargetHarness:       th,
			Domain:              *domain,
			Kind:                *kind,
			Since:               *since,
			MinEligibleTasks:    *minEligible,
			PruneCandidatesOnly: *pruneOnly,
		})
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		if *asJSON {
			enc, _ := json.MarshalIndent(rep, "", "  ")
			_, _ = fmt.Fprintln(stdout, string(enc))
			return 0
		}
		_, _ = fmt.Fprint(stdout, eval.RenderUtilityMarkdown(rep))
		return 0

	default:
		_, _ = fmt.Fprintf(stderr, "h2go eval: unknown action %q (expected list|inspect|compare|lessons|diagnose|utility)\n", sub)
		return 2
	}
}

func printLessonCandidates(stdout io.Writer, cands []eval.LessonCandidate, asJSON bool) int {
	if asJSON {
		enc, _ := json.MarshalIndent(cands, "", "  ")
		_, _ = fmt.Fprintln(stdout, string(enc))
		return 0
	}
	for _, c := range cands {
		helped := 0
		for _, e := range c.Edits {
			if e.Verdict == "helped" {
				helped++
			}
		}
		scoreStr := "n/a"
		if c.JudgeScore != nil {
			scoreStr = fmt.Sprintf("%d/%d (%.1f%%)", c.JudgeScore.NPassed, c.JudgeScore.NCriteria, c.JudgeScore.Frac*100)
		}
		_, _ = fmt.Fprintf(stdout, "%-48s conf=%-6s helped=%d/%d files=%d score=%s\n  cue:    %s\n  lesson: %s\n\n",
			c.ID, c.ConfidenceLevel, helped, len(c.Edits), len(c.ModifiedFiles), scoreStr, c.Cue, c.Lesson)
	}
	return 0
}

// judgeWorkBatchDir scores every completed issue under a `h2go work` output
// directory (using manifest tasks if `--manifest`/`--suite` is provided, or each
// issue's own `base.bundle` + `rollout/patch.diff` otherwise) and writes `judged.json`.
func judgeWorkBatchDir(
	ctx context.Context,
	workDir string,
	cf *cellFlags,
	projCfg config.ProjectConfig,
	rt config.Runtime,
	staticAudit bool,
	staticAuditMode string,
	llmOpts *godev.LLMJudgeOptions,
	stdout, stderr io.Writer,
) int {
	absWork, err := filepath.Abs(workDir)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	var results []godev.WorkResult
	if raw, rErr := os.ReadFile(filepath.Join(absWork, "work_summary.json")); rErr == nil {
		var ws godev.WorkBatchSummary
		if json.Unmarshal(raw, &ws) == nil {
			results = ws.Results
		}
	}
	if len(results) == 0 {
		matches, _ := filepath.Glob(filepath.Join(absWork, "*", "work_result.json"))
		slices.Sort(matches)
		for _, mp := range matches {
			if raw, rErr := os.ReadFile(mp); rErr == nil {
				var wr godev.WorkResult
				if json.Unmarshal(raw, &wr) == nil && wr.ID != "" {
					results = append(results, wr)
				}
			}
		}
	}
	if len(results) == 0 {
		_, _ = fmt.Fprintf(stderr, "nothing to judge: no work results found under %s\n", absWork)
		return 1
	}

	// Optional manifest adapter when judging work rollouts against hidden suite tests.
	var ad *godev.Adapter
	if strings.TrimSpace(cf.manifest) != "" {
		cell, cErr := openGoDevCell(cf, rt, false)
		if cErr != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", cErr)
			return 1
		}
		cell.adapter.SetStaticAuditPolicy(staticAudit, staticAuditMode)
		if llmOpts != nil {
			cell.adapter.SetLLMJudge(llmOpts)
		}
		ad = cell.adapter
	}

	_, _ = fmt.Fprintf(stdout, "judging %d work result(s) under %s ...\n", len(results), absWork)
	scored := make([]judge.Scored, len(results))
	var g syncx.Group
	g.SetLimit(judge.DefaultParallel)

	for i, wr := range results {
		idx, item := i, wr
		g.Go(func() error {
			runDir := item.RunDir
			if runDir == "" {
				runDir = filepath.Join(absWork, item.ID, "rollout")
			}
			nowStr := time.Now().UTC().Format(time.RFC3339)
			if ad != nil {
				if _, ok := ad.Task(item.ID); ok {
					scored[idx] = judge.One(ctx, ad, item.ID, "work-"+item.Mode, 1, item.Mode, item.ID, runDir, false, nowStr)
					return nil
				}
			}
			// Self-contained verification using the issue's base.bundle + patch.diff.
			bundlePath := filepath.Join(absWork, item.ID, "base.bundle")
			patchPath := item.PatchPath
			if patchPath == "" {
				patchPath = filepath.Join(runDir, "patch.diff")
			}
			s := judge.Scored{
				TaskID:     item.ID,
				Mode:       "work-" + item.Mode,
				K:          1,
				Label:      item.Mode,
				RunID:      item.ID,
				SelectedAt: nowStr,
				Raw:        make(map[string]any),
			}
			patchBytes, pErr := os.ReadFile(patchPath)
			if pErr != nil {
				s.Error = fmt.Sprintf("read patch.diff: %v", pErr)
				scored[idx] = s
				return nil
			}
			raceOn := projCfg.Verify.Race
			covOn := projCfg.Verify.CollectCoverage
			staticOn := staticAudit
			rtTask := godev.ResolvedTask{
				TaskSpec: godev.TaskSpec{
					ID:     item.ID,
					Domain: item.Domain,
					Bundle: bundlePath,
					Verify: godev.VerifySpec{
						Race:            &raceOn,
						CollectCoverage: &covOn,
						RunVet:          projCfg.Verify.Vet,
						RunLint:         projCfg.Verify.Lint,
						RunCIScript:     projCfg.Verify.CIScript,
						StaticAudit:     &staticOn,
						StaticAuditMode: staticAuditMode,
						TimeoutSec:      projCfg.Verify.TimeoutSec,
					},
				},
				AbsBundle:       bundlePath,
				RaceEnabled:     raceOn,
				CollectCoverage: covOn,
				StaticAudit:     staticOn,
				StaticAuditMode: staticAuditMode,
				TestPackages:    []string{"./..."},
				VerifyTimeout:   projCfg.Verify.TimeoutSec,
			}
			got, vErr := godev.VerifyPatch(ctx, rtTask, patchBytes, projCfg.Runtime.GoProxyOff)
			if vErr != nil {
				s.Error = vErr.Error()
				scored[idx] = s
				return nil
			}
			if llmOpts != nil && llmOpts.Channel != nil && godev.IsVerifyGatePassing(got, godev.StaticAuditModeAdvisory, godev.LLMJudgeGateAdvisory) {
				var staticRep *godev.StaticAuditReport
				if sr, ok := got["static_audit"].(godev.StaticAuditReport); ok {
					staticRep = &sr
				}
				jOpts := *llmOpts
				jOpts.GoProxyOff = projCfg.Runtime.GoProxyOff
				rep, jErr := godev.JudgePatchWithLLM(ctx, rtTask, patchBytes, staticRep, jOpts)
				if jErr != nil && rep.Error == "" {
					rep.Error = jErr.Error()
					rep.Verdict = "error"
				}
				godev.AttachLLMJudgeToScore(got, rep, jOpts.Gate)
			}
			s.Raw = got
			if np, ok := got["n_passed"].(int); ok {
				s.NPassed = &np
			}
			if nc, ok := got["n_criteria"].(int); ok {
				s.NCriteria = &nc
			}
			judge.PopulateLayeredSummary(&s, got)
			s.AllPass = s.Graded() && *s.NPassed == *s.NCriteria
			scored[idx] = s
			return nil
		})
	}
	_ = g.Wait()

	outPath := filepath.Join(absWork, "judged.json")
	oldRows, _ := judge.LoadRows(outPath)
	merged := judge.Merge(oldRows, scored)
	if err := judge.Write(merged, outPath); err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	graded := 0
	for _, r := range merged {
		if r.Graded() {
			graded++
		}
	}
	_, _ = fmt.Fprintf(stdout, "judged.json: %d row(s), %d graded, %d ungraded\nwrote %s\n",
		len(merged), graded, len(merged)-graded, outPath)
	syncRunDirToStore(ctx, absWork, filepath.Base(absWork))
	if graded == len(scored) {
		return 0
	}
	return 2
}

func loadRunSnapshotDiskOrStore(ctx context.Context, cfgPath, dbFlag, runArg, label string) (eval.RunSnapshot, error) {
	if stInfo, err := os.Stat(runArg); err == nil && stInfo.IsDir() {
		return eval.LoadRunSnapshot(runArg, label)
	}
	st, _, _, err := openCLIStore(cfgPath, dbFlag, "")
	if err == nil {
		defer func() { _ = st.Close() }()
		if snap, sErr := eval.LoadRunSnapshotFromStore(ctx, st, runArg, label); sErr == nil {
			return snap, nil
		}
	}
	return eval.LoadRunSnapshot(runArg, label)
}
