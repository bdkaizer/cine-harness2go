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

	"github.com/bdkaizer/cine-harness2go/internal/config"
	"github.com/bdkaizer/cine-harness2go/internal/core/eval"
	"github.com/bdkaizer/cine-harness2go/internal/core/promote"
	"github.com/bdkaizer/cine-harness2go/internal/fsx"
)

// PipelineRecord captures the end-to-end execution of `charness2go pipeline`.
type PipelineRecord struct {
	ID          string            `json:"id"`
	Suite       string            `json:"suite"`
	ConfigPath  string            `json:"config_path,omitempty"`
	Stages      []string          `json:"stages"`
	AutoApply   bool              `json:"auto_apply"`
	StartedAt   string            `json:"started_at"`
	FinishedAt  string            `json:"finished_at"`
	DurationSec float64           `json:"duration_sec"`
	OK          bool              `json:"ok"`
	Error       string            `json:"error,omitempty"`
	Steps       []PipelineStep    `json:"steps"`
	Artifacts   map[string]string `json:"artifacts,omitempty"`
}

// PipelineStep logs the outcome and timing of one pipeline stage.
type PipelineStep struct {
	Stage       string  `json:"stage"`
	StartedAt   string  `json:"started_at"`
	FinishedAt  string  `json:"finished_at"`
	DurationSec float64 `json:"duration_sec"`
	OK          bool    `json:"ok"`
	Summary     string  `json:"summary,omitempty"`
	Error       string  `json:"error,omitempty"`
}

func runPipelineCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("charness2go pipeline", flag.ContinueOnError)
	fs.SetOutput(stderr)

	cfgPath := fs.String("config", "", "Path to charness.json")
	suiteName := fs.String("suite", "", "Suite name from charness.json (required)")
	stagesCSV := fs.String("stages", "check,run,judge,eval,promote", "Comma-separated stages: check,run,work,judge,eval,promote,verify-fast")
	baselineRun := fs.String("baseline", "", "Optional baseline run/work directory for eval compare")
	promoteMode := fs.String("promote-mode", "", "Override promote staging mode (direct|curator)")
	autoApply := fs.Bool("auto-apply", false, "Automatically apply a valid staged promotion proposal (default: stage only)")
	offline := fs.Bool("offline", false, "Pass --offline where supported (dry/local tests)")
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
	if suiteCfg.Tag != "" {
		commonCfgArgs = append(commonCfgArgs, "--tag", suiteCfg.Tag)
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
	workDir := filepath.Join(rt.RunsDir, "work-"+*suiteName+"-"+now.Format("20060102T150405Z"))

	var primaryRunRef string
	var stagedPromoID string

	finishRec := func(ok bool, errMsg string) int {
		end := time.Now().UTC()
		rec.FinishedAt = end.Format(time.RFC3339)
		rec.DurationSec = end.Sub(now).Seconds()
		rec.OK = ok
		rec.Error = errMsg
		outPath := filepath.Join(rt.RunsDir, "pipelines", pipeID, "pipeline_run.json")
		if enc, mErr := json.MarshalIndent(rec, "", "  "); mErr == nil {
			_ = fsx.AtomicWrite(outPath, append(enc, '\n'), 0o644)
		}
		_, _ = fmt.Fprintf(stderr, "[pipeline] %s DONE ok=%v elapsed=%s record=%s\n",
			pipeID, ok, end.Sub(now).Round(time.Second), outPath)
		if !ok {
			return 1
		}
		return 0
	}

	for _, stage := range stages {
		stStart := time.Now().UTC()
		_, _ = fmt.Fprintf(stderr, "[pipeline] STAGE START: %s (suite=%s)\n", stage, *suiteName)
		step := PipelineStep{
			Stage:     stage,
			StartedAt: stStart.Format(time.RFC3339),
		}

		var stageErr error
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
			rArgs := slices.Clone(commonCfgArgs)
			if *offline {
				rArgs = append(rArgs, "--offline")
			}
			if code := runSweepCmd(ctx, rArgs, stdout, stderr); code != 0 {
				stageErr = fmt.Errorf("run exited with code %d", code)
			} else {
				primaryRunRef = runNSDir
				rec.Artifacts["run_dir"] = runNSDir
				rec.Artifacts["library_dir"] = libDir
				step.Summary = "sweep completed: " + runNS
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
			if code := runWorkCmd(ctx, wArgs, stdout, stderr); code != 0 {
				stageErr = fmt.Errorf("work exited with code %d", code)
			} else {
				primaryRunRef = workDir
				rec.Artifacts["work_dir"] = workDir
				step.Summary = "work batch completed: " + workDir
			}

		case "judge":
			jArgs := slices.Clone(commonCfgArgs)
			if primaryRunRef == workDir {
				jArgs = append(jArgs, "--work-dir", workDir)
			}
			if code := runJudgeCmd(ctx, jArgs, stdout, stderr); code != 0 {
				stageErr = fmt.Errorf("judge exited with code %d", code)
			} else {
				target := runNSDir
				if primaryRunRef == workDir {
					target = workDir
				}
				rec.Artifacts["judged_json"] = filepath.Join(target, "judged.json")
				step.Summary = "judged: " + filepath.Join(target, "judged.json")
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

		case "promote":
			pol := policyFromConfig(projCfg, baseDir, "", *promoteMode, false, nil, nil)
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
			prop, sErr := promote.StageProposal(ctx, promote.StageOptions{
				PromotionsRoot: promoRoot,
				Policy:         pol,
				Candidates:     filtered.Eligible,
			})
			if sErr != nil {
				stageErr = sErr
				break
			}
			stagedPromoID = prop.ID
			rec.Artifacts["promotion_id"] = prop.ID
			rec.Artifacts["promotion_diff"] = prop.DiffPath
			step.Summary = fmt.Sprintf("staged %s (%d files, valid=%v)", prop.ID, len(prop.Diffs), prop.Validation.Valid)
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
			if code := runWorkCmd(ctx, wArgs, stdout, stderr); code != 0 {
				stageErr = fmt.Errorf("verify-fast work exited with code %d", code)
			} else {
				rec.Artifacts["verify_work_dir"] = vWorkDir
				step.Summary = fmt.Sprintf("post-promotion fast verification passed (%s, promo=%s)", vWorkDir, stagedPromoID)
			}

		default:
			stageErr = fmt.Errorf("unknown pipeline stage %q", stage)
		}

		stEnd := time.Now().UTC()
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
		_, _ = fmt.Fprintf(stderr, "[pipeline] STAGE DONE:  %s (%s, elapsed=%s)\n",
			stage, step.Summary, stEnd.Sub(stStart).Round(time.Second))
	}

	return finishRec(true, "")
}
