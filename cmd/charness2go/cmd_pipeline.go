package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/bench/godev"
	"github.com/bdkaizer/cine-harness2go/internal/config"
	"github.com/bdkaizer/cine-harness2go/internal/core/eval"
	"github.com/bdkaizer/cine-harness2go/internal/core/promote"
	"github.com/bdkaizer/cine-harness2go/internal/core/proposer"
	"github.com/bdkaizer/cine-harness2go/internal/core/spec"
	"github.com/bdkaizer/cine-harness2go/internal/fsx"
	"github.com/bdkaizer/cine-harness2go/internal/quota"
	"github.com/bdkaizer/cine-harness2go/internal/syncx"
)

// PipelineRecord captures the end-to-end execution of `charness2go pipeline`.
type PipelineRecord struct {
	ID             string            `json:"id"`
	Suite          string            `json:"suite"`
	ConfigPath     string            `json:"config_path,omitempty"`
	Stages         []string          `json:"stages"`
	AutoApply      bool              `json:"auto_apply"`
	StartedAt      string            `json:"started_at"`
	FinishedAt     string            `json:"finished_at"`
	DurationSec    float64           `json:"duration_sec"`
	OK             bool              `json:"ok"`
	Error          string            `json:"error,omitempty"`
	TotalResources PhaseResources    `json:"total_resources"`
	Steps          []PipelineStep    `json:"steps"`
	Artifacts      map[string]string `json:"artifacts,omitempty"`
}

// PipelineStep logs the outcome, timing, and resource usage of one pipeline stage.
type PipelineStep struct {
	Stage       string         `json:"stage"`
	StartedAt   string         `json:"started_at"`
	FinishedAt  string         `json:"finished_at"`
	DurationSec float64        `json:"duration_sec"`
	OK          bool           `json:"ok"`
	Summary     string         `json:"summary,omitempty"`
	Error       string         `json:"error,omitempty"`
	Resources   PhaseResources `json:"resources"`
}

func runPipelineCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("charness2go pipeline", flag.ContinueOnError)
	fs.SetOutput(stderr)

	cfgPath := fs.String("config", "", "Path to charness.json")
	suiteName := fs.String("suite", "", "Suite name from charness.json (required)")
	stagesCSV := fs.String("stages", "check,run,judge,eval,promote", "Comma-separated stages: check,run,work,judge,eval,diagnose,promote,promote-curate,integrate,verify-fast,pack-workspace,install")
	onlyTasks := fs.String("only-tasks", "", "Optional comma-separated task IDs restricting run stage (for targeted fix reruns)")
	baselineRun := fs.String("baseline", "", "Optional baseline run/work directory for eval compare")
	workDirFlag := fs.String("work-dir", "", "Optional explicit work directory for work/integrate stages")
	integrateBranch := fs.String("integrate-branch", "", "Target git branch name for integrate stage (defaults to feat/integrated-<suite>-<stamp>)")
	integrateBase := fs.String("integrate-base", "HEAD", "Base git ref for integrate stage")
	promoteMode := fs.String("promote-mode", "", "Override promote staging mode (direct|curator)")
	autoApply := fs.Bool("auto-apply", false, "Automatically apply a valid staged promotion proposal (default: stage only)")
	offline := fs.Bool("offline", false, "Pass --offline where supported (dry/local tests)")
	spannerCG := fs.Bool("spannercg", false, "Inject warm SpannerCG MCP server into run/work/verify-fast rollouts")
	llmJudge := fs.Bool("llm-judge", false, "Enable Layer 3 adversarial LLM judge during work/judge stages")
	failFirstJudge := fs.Bool("fail-first-judge", false, "Enable Layer 3 fail-first adversarial -race judge during work/judge stages")
	tag := fs.String("tag", "", "Optional tag override for run/judge")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if strings.TrimSpace(*suiteName) == "" {
		_, _ = fmt.Fprintln(stderr, "error: --suite <name> is required")
		return 2
	}

	projCfg, baseDir, loadedPath, err := loadCLIProjectConfig(*cfgPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	suiteCfg, err := projCfg.ResolveSuite(*suiteName, baseDir)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if strings.TrimSpace(*tag) != "" {
		suiteCfg.Tag = strings.TrimSpace(*tag)
	}

	stages := parseCSV(*stagesCSV)
	if len(stages) == 0 {
		_, _ = fmt.Fprintln(stderr, "error: --stages named no stages")
		return 2
	}

	rt := projCfg.ToRuntime(baseDir)
	now := time.Now().UTC()
	pipeID := fmt.Sprintf("pipe-%s-%s", *suiteName, now.Format("20060102T150405Z"))
	rec := PipelineRecord{
		ID:         pipeID,
		Suite:      *suiteName,
		ConfigPath: loadedPath,
		Stages:     stages,
		AutoApply:  *autoApply,
		StartedAt:  now.Format(time.RFC3339),
		Artifacts:  make(map[string]string),
	}

	var commonCfgArgs []string
	if loadedPath != "" {
		commonCfgArgs = append(commonCfgArgs, "--config", loadedPath)
	}
	commonCfgArgs = append(commonCfgArgs, "--suite", *suiteName)

	runTagArgs := slices.Clone(commonCfgArgs)
	if suiteCfg.Tag != "" {
		runTagArgs = append(runTagArgs, "--tag", suiteCfg.Tag)
	}

	// Infer run namespace directory & library directory for downstream eval/promote.
	runNS := fmt.Sprintf("%s-agy-agg%d", *suiteName, max(1, suiteCfg.K))
	if suiteCfg.Tag != "" {
		runNS += "-" + suiteCfg.Tag
	}
	runNSDir := filepath.Join(rt.RunsDir, "adapt", runNS)
	variant := "agy"
	if suiteCfg.Tag != "" {
		variant += "-" + suiteCfg.Tag
	}
	libDir := filepath.Join(rt.RunsDir, "library", *suiteName, fmt.Sprintf("k%d-%s", max(1, suiteCfg.K), variant))
	workDir := strings.TrimSpace(*workDirFlag)
	if workDir == "" {
		workDir = filepath.Join(rt.RunsDir, "work-"+*suiteName+"-"+now.Format("20060102T150405Z"))
	}

	var primaryRunRef string
	var stagedPromoID string

	finishRec := func(ok bool, errMsg string) int {
		end := time.Now().UTC()
		rec.FinishedAt = end.Format(time.RFC3339)
		rec.DurationSec = end.Sub(now).Seconds()
		rec.OK = ok
		rec.Error = errMsg
		var totals PhaseResources
		for _, st := range rec.Steps {
			totals.add(st.Resources)
		}
		rec.TotalResources = totals

		pipeDir := filepath.Join(rt.RunsDir, "pipelines", pipeID)
		summaryMD := RenderPipelineSummary(rec)
		summaryPath := filepath.Join(pipeDir, "pipeline_summary.md")
		if err := fsx.AtomicWrite(summaryPath, []byte(summaryMD), 0o644); err == nil {
			rec.Artifacts["summary_md"] = summaryPath
		}
		outPath := filepath.Join(pipeDir, "pipeline_run.json")
		if enc, mErr := json.MarshalIndent(rec, "", "  "); mErr == nil {
			_ = fsx.AtomicWrite(outPath, append(enc, '\n'), 0o644)
		}
		_, _ = fmt.Fprint(stdout, summaryMD)
		_, _ = fmt.Fprintf(stderr, "[pipeline] %s DONE ok=%v elapsed=%s record=%s summary=%s\n",
			pipeID, ok, end.Sub(now).Round(time.Second), outPath, summaryPath)
		if !ok {
			return 1
		}
		return 0
	}

	for _, stage := range stages {
		stStart := time.Now().UTC()
		ruBefore := captureRusage()
		_, _ = fmt.Fprintf(stderr, "[pipeline] STAGE START: %s (suite=%s)\n", stage, *suiteName)
		step := PipelineStep{
			Stage:     stage,
			StartedAt: stStart.Format(time.RFC3339),
		}

		var stageErr error
		var extraRes PhaseResources
		switch strings.ToLower(stage) {
		case "check":
			cArgs := slices.Clone(commonCfgArgs)
			if *offline {
				cArgs = append(cArgs, "--offline")
			}
			if code := runCheckCmd(ctx, cArgs, stdout, stderr); code != 0 {
				stageErr = fmt.Errorf("check exited with code %d", code)
			} else {
				step.Summary = "check passed"
			}

		case "run":
			rArgs := slices.Clone(runTagArgs)
			if strings.TrimSpace(*onlyTasks) != "" {
				rArgs = append(rArgs, "--only-tasks", strings.TrimSpace(*onlyTasks))
			}
			if *offline {
				rArgs = append(rArgs, "--offline")
			}
			if *spannerCG {
				rArgs = append(rArgs, "--spannercg")
			}
			if code := runSweepCmd(ctx, rArgs, stdout, stderr); code != 0 {
				stageErr = fmt.Errorf("run exited with code %d", code)
			} else {
				primaryRunRef = runNSDir
				rec.Artifacts["run_dir"] = runNSDir
				rec.Artifacts["library_dir"] = libDir
				step.Summary = "sweep completed: " + runNS
				extraRes = collectRunPhaseUsage(rt.RunsDir, runNSDir)
				extraRes.ArtifactsBytes += dirSizeBytes(libDir)
			}

		case "work":
			wArgs := []string{"--runs-dir", workDir}
			if loadedPath != "" {
				wArgs = append(wArgs, "--config", loadedPath)
			}
			wArgs = append(wArgs, "--suite", *suiteName)
			if *offline {
				wArgs = append(wArgs, "--offline")
			}
			if *spannerCG {
				wArgs = append(wArgs, "--spannercg")
			}
			if *llmJudge {
				wArgs = append(wArgs, "--llm-judge")
			}
			if *failFirstJudge {
				wArgs = append(wArgs, "--fail-first-judge")
			}
			if code := runWorkCmd(ctx, wArgs, stdout, stderr); code != 0 {
				stageErr = fmt.Errorf("work exited with code %d", code)
			} else {
				primaryRunRef = workDir
				rec.Artifacts["work_dir"] = workDir
				step.Summary = "work batch completed: " + workDir
				extraRes = collectWorkPhaseUsage(workDir)
			}

		case "judge":
			jArgs := slices.Clone(runTagArgs)
			if primaryRunRef == workDir {
				jArgs = append(jArgs, "--work-dir", workDir)
			}
			if *llmJudge {
				jArgs = append(jArgs, "--llm-judge")
			}
			if *failFirstJudge {
				jArgs = append(jArgs, "--fail-first-judge")
			}
			if *offline {
				jArgs = append(jArgs, "--offline")
			}
			if code := runJudgeCmd(ctx, jArgs, stdout, stderr); code != 0 {
				stageErr = fmt.Errorf("judge exited with code %d", code)
			} else {
				target := runNSDir
				if primaryRunRef == workDir {
					target = workDir
				}
				judgedPath := filepath.Join(target, "judged.json")
				rec.Artifacts["judged_json"] = judgedPath
				step.Summary = "judged: " + judgedPath
				extraRes.ArtifactsBytes = fileSizeBytes(judgedPath)
			}

		case "eval":
			targetRef := primaryRunRef
			if targetRef == "" {
				targetRef = runNSDir
			}
			snap, lErr := eval.LoadRunSnapshot(targetRef, "")
			if lErr != nil {
				stageErr = fmt.Errorf("eval load %s: %w", targetRef, lErr)
				break
			}
			snaps := []eval.RunSnapshot{snap}
			if strings.TrimSpace(*baselineRun) != "" {
				baseSnap, bErr := eval.LoadRunSnapshot(*baselineRun, "baseline")
				if bErr != nil {
					stageErr = fmt.Errorf("eval load baseline %s: %w", *baselineRun, bErr)
					break
				}
				snaps = []eval.RunSnapshot{baseSnap, snap}
			}
			rep := eval.CompareRuns(snaps, eval.CompareOptions{
				MinCoveragePct:        projCfg.Eval.MinCoveragePct,
				MaxScoreRegressionPct: projCfg.Eval.MaxScoreRegressionPct,
			})
			evalOut := config.ResolveConfigPath(baseDir, projCfg.Eval.OutputDir)
			if evalOut == "" {
				evalOut = filepath.Join(rt.RunsDir, "evals")
			}
			jp, mp, sErr := eval.SaveReport(evalOut, rep)
			if sErr != nil {
				stageErr = sErr
				break
			}
			rec.Artifacts["eval_json"] = jp
			rec.Artifacts["eval_md"] = mp
			step.Summary = fmt.Sprintf("eval saved (%d task(s), %d regression(s)): %s", len(rep.TaskOrder), len(rep.Regressions), mp)
			extraRes.ArtifactsBytes = fileSizeBytes(jp) + fileSizeBytes(mp)

		case "diagnose":
			targetRef := primaryRunRef
			if targetRef == "" {
				targetRef = runNSDir
			}
			snap, lErr := eval.LoadRunSnapshot(targetRef, "")
			if lErr != nil {
				stageErr = fmt.Errorf("diagnose load %s: %w", targetRef, lErr)
				break
			}
			diags := eval.DiagnoseRun(snap)
			for _, d := range diags {
				_, _ = fmt.Fprintf(stdout, "[diagnose] [%s] %s (%s): %s -> %s\n",
					d.Category, d.TaskID, d.ScoreSummary, d.Detail, d.SuggestedAction)
			}
			step.Summary = fmt.Sprintf("diagnosed %d issue(s) across %d task(s)", len(diags), len(snap.TaskOrder))

		case "promote", "promote-curate":
			effPromoteMode := strings.TrimSpace(*promoteMode)
			if strings.EqualFold(stage, "promote-curate") {
				effPromoteMode = "curator"
			}
			pol := policyFromConfig(projCfg, baseDir, "", effPromoteMode, false, nil, nil)
			judged := filepath.Join(runNSDir, "judged.json")
			cands, cErr := collectLessonsForPromote(projCfg, baseDir, libDir, judged, pol)
			if cErr != nil {
				stageErr = cErr
				break
			}
			filtered := promote.FilterCandidates(cands, pol)
			if len(filtered.Eligible) == 0 {
				step.Summary = fmt.Sprintf("no eligible lessons to promote (%d skipped)", len(filtered.Skipped))
				break
			}
			promoRoot := filepath.Join(rt.RunsDir, "promotions")
			var curatorCh proposer.Channel
			if pol.Mode == "curator" {
				curatorModel := projCfg.Promote.CuratorModel
				if curatorModel == "" {
					curatorModel = rt.ProposerModel
				}
				sem := syncx.NewWeighted(int64(max(1, rt.MaxConcurrency)))
				var onSession func(context.Context) error
				if !*offline {
					qMon := quota.NewMonitor(quota.MonitorOptions{AgyBin: rt.AgyBin, Models: []string{curatorModel}})
					onSession = qMon.OnSession
				}
				ch, chErr := proposer.NewAgyChannel(proposer.AgyOptions{
					Spec:              spec.ChannelSpec{Kind: "agy", Model: curatorModel, Effort: "high", Timeout: 1800},
					AuditDir:          filepath.Join(promoRoot, "_audit"),
					AgyBin:            rt.AgyBin,
					OAuthTokenPath:    defaultOAuthTokenPath(),
					RequireOAuth:      !*offline,
					Sandbox:           rt.AgySandbox,
					EnforceModelMatch: !*offline,
					Sem:               sem,
					OnSession:         onSession,
				})
				if chErr != nil {
					stageErr = chErr
					break
				}
				curatorCh = ch
			}
			prop, sErr := promote.StageProposal(ctx, promote.StageOptions{
				PromotionsRoot: promoRoot,
				Policy:         pol,
				Candidates:     filtered.Eligible,
				Curator:        curatorCh,
			})
			if sErr != nil {
				stageErr = sErr
				break
			}
			stagedPromoID = prop.ID
			rec.Artifacts["promotion_id"] = prop.ID
			rec.Artifacts["promotion_diff"] = prop.DiffPath
			step.Summary = fmt.Sprintf("staged %s (mode=%s, %d files, valid=%v)", prop.ID, prop.Mode, len(prop.Diffs), prop.Validation.Valid)
			if pol.Mode == "curator" {
				extraRes = collectCuratorAuditUsage(filepath.Join(promoRoot, "_audit"), stStart)
			}
			extraRes.ArtifactsBytes += dirSizeBytes(filepath.Join(promoRoot, prop.ID))
			if *autoApply {
				if !prop.Validation.Valid {
					stageErr = fmt.Errorf("auto-apply blocked: validation failed: %s", strings.Join(prop.Validation.Errors, "; "))
					break
				}
				applied, aErr := promote.ApplyProposal(ctx, promoRoot, prop.ID)
				if aErr != nil {
					stageErr = aErr
					break
				}
				step.Summary = fmt.Sprintf("applied %s to %s", applied.ID, applied.TargetHarness)
			}

		case "integrate":
			targetBranch := strings.TrimSpace(*integrateBranch)
			if targetBranch == "" {
				targetBranch = fmt.Sprintf("feat/integrated-%s-%s", *suiteName, now.Format("20060102T150405Z"))
			}
			iRes, iErr := godev.IntegrateWorkBatch(ctx, godev.IntegrateOptions{
				WorkDir:    workDir,
				RepoDir:    suiteCfg.Repo,
				BaseRef:    strings.TrimSpace(*integrateBase),
				Branch:     targetBranch,
				GoProxyOff: projCfg.Runtime.GoProxyOff,
			})
			if iErr != nil {
				stageErr = iErr
				break
			}
			rec.Artifacts["integrated_branch"] = iRes.Branch
			rec.Artifacts["integrated_sha"] = iRes.HeadSHA
			step.Summary = fmt.Sprintf("integrated %d branch(es) onto %s (ci_passed=%v)", len(iRes.Merged), iRes.Branch, iRes.CIPassed)

		case "pack-workspace":
			deliv := projCfg.Work.Delivery
			reposRoot := config.ResolveConfigPath(baseDir, deliv.ReposRoot)
			outTar := config.ResolveConfigPath(baseDir, deliv.GemPackOut)
			scipTar := config.ResolveConfigPath(baseDir, deliv.GemPackScipOut)
			pOut, pErr := godev.RunGemPack(ctx, godev.GemPackOptions{
				Bin:         deliv.GemPackBin,
				ReposRoot:   reposRoot,
				OutPath:     outTar,
				ScipOutPath: scipTar,
				ReposList:   deliv.GemPackReposList,
				NoFetch:     deliv.GemPackNoFetch || *offline,
			})
			if pErr != nil {
				stageErr = pErr
				break
			}
			if pOut != "" {
				_, _ = fmt.Fprintln(stdout, pOut)
			}
			if outTar != "" {
				rec.Artifacts["workspace_tar_gz"] = outTar
				extraRes.ArtifactsBytes += fileSizeBytes(outTar)
			}
			if scipTar != "" {
				rec.Artifacts["scip_tar_xz"] = scipTar
				extraRes.ArtifactsBytes += fileSizeBytes(scipTar)
			}
			syncedGraph := false
			if strings.TrimSpace(deliv.GraphSyncBin) != "" || rt.SpannerCGProjectPath != "" {
				gOut, gErr := godev.RunGraphSync(ctx, godev.GraphSyncOptions{
					Bin:       deliv.GraphSyncBin,
					ReposRoot: reposRoot,
					ScipTar:   scipTar,
					ReposList: deliv.GemPackReposList,
					GraphDir:  rt.SpannerCGProjectPath,
				})
				if gErr != nil {
					stageErr = gErr
					break
				}
				if gOut != "" {
					_, _ = fmt.Fprintln(stdout, gOut)
				}
				if rt.SpannerCGProjectPath != "" {
					rec.Artifacts["sqlite_graph_dir"] = rt.SpannerCGProjectPath
				}
				syncedGraph = true
			}
			switch {
			case scipTar != "" && syncedGraph:
				step.Summary = "gem-pack synced cine-workspace.tar.gz + cine-scip.tar.xz and refreshed local SQLite graph"
			case scipTar != "":
				step.Summary = "gem-pack synced cine-workspace.tar.gz + cine-scip.tar.xz"
			default:
				step.Summary = "gem-pack synced cine-workspace.tar.gz"
			}

		case "install":
			iArgs := []string{"install"}
			if loadedPath != "" {
				iArgs = append(iArgs, "--src", loadedPath)
			}
			if code := runConfigCmd(ctx, iArgs, stdout, stderr); code != 0 {
				stageErr = fmt.Errorf("config install exited with code %d", code)
			} else {
				rec.Artifacts["installed_config"] = config.DefaultCentralConfigPath()
				step.Summary = "installed charness.json to " + config.DefaultCentralConfigPath()
			}

		case "verify-fast":
			vWorkDir := filepath.Join(rt.RunsDir, "work-"+*suiteName+"-verify-"+now.Format("20060102T150405Z"))
			wArgs := []string{"--mode", "fast", "--runs-dir", vWorkDir}
			if loadedPath != "" {
				wArgs = append(wArgs, "--config", loadedPath)
			}
			wArgs = append(wArgs, "--suite", *suiteName)
			if *offline {
				wArgs = append(wArgs, "--offline")
			}
			if *spannerCG {
				wArgs = append(wArgs, "--spannercg")
			}
			if *llmJudge {
				wArgs = append(wArgs, "--llm-judge")
			}
			if *failFirstJudge {
				wArgs = append(wArgs, "--fail-first-judge")
			}
			if code := runWorkCmd(ctx, wArgs, stdout, stderr); code != 0 {
				stageErr = fmt.Errorf("verify-fast work exited with code %d", code)
			} else {
				rec.Artifacts["verify_work_dir"] = vWorkDir
				step.Summary = fmt.Sprintf("post-promotion fast verification passed (%s, promo=%s)", vWorkDir, stagedPromoID)
				extraRes = collectWorkPhaseUsage(vWorkDir)
			}

		default:
			stageErr = fmt.Errorf("unknown pipeline stage %q", stage)
		}

		stEnd := time.Now().UTC()
		ruAfter := captureRusage()
		stepRes := diffRusage(ruBefore, ruAfter)
		stepRes.add(extraRes)
		step.Resources = stepRes
		step.FinishedAt = stEnd.Format(time.RFC3339)
		step.DurationSec = stEnd.Sub(stStart).Seconds()
		if stageErr != nil {
			step.OK = false
			step.Error = stageErr.Error()
			rec.Steps = append(rec.Steps, step)
			_, _ = fmt.Fprintf(stderr, "[pipeline] STAGE FAIL:  %s (%v)\n", stage, stageErr)
			return finishRec(false, fmt.Sprintf("stage %s failed: %v", stage, stageErr))
		}
		step.OK = true
		rec.Steps = append(rec.Steps, step)
		_, _ = fmt.Fprintf(stderr, "[pipeline] STAGE DONE:  %s (%s, elapsed=%s, cpu=%.1fs)\n",
			stage, step.Summary, stEnd.Sub(stStart).Round(time.Second), step.Resources.CPUTotalSec)
	}

	return finishRec(true, "")
}
