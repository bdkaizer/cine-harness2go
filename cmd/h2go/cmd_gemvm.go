package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/bdkaizer/cine-harness2go/internal/bench/godev"
	"github.com/bdkaizer/cine-harness2go/internal/config"
	"github.com/bdkaizer/cine-harness2go/internal/core/proposer"
	"github.com/bdkaizer/cine-harness2go/internal/core/spec"
	"github.com/bdkaizer/cine-harness2go/internal/preflight"
	"github.com/bdkaizer/cine-harness2go/internal/quota"
	"github.com/bdkaizer/cine-harness2go/internal/substrate/agy"
	"github.com/bdkaizer/cine-harness2go/internal/syncx"
)

func runGemVMCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if handled, code := isSubcommandHelp("gemvm", args, ctx, stdout, stderr); handled {
		return code
	}
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		_, _ = fmt.Fprintln(stdout, "Usage: h2go gemvm <pack|ingest|land|status|integrate> [flags]")
		return 0
	}
	sub := args[0]
	rest := args[1:]

	switch sub {
	case "pack":
		return runGemVMPackCmd(ctx, rest, stdout, stderr)
	case "ingest":
		return runGemVMIngestCmd(ctx, rest, stdout, stderr)
	case "land":
		return runGemVMLandCmd(ctx, rest, stdout, stderr)
	case "status":
		return runGemVMStatusCmd(ctx, rest, stdout, stderr)
	case "integrate":
		return runGemVMIntegrateCmd(ctx, rest, stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "h2go gemvm: unknown subcommand %q (expected pack, ingest, land, status, integrate)\n", sub)
		return 2
	}
}

func runGemVMPackCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("h2go gemvm pack", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "Path to charness.json")
	dbFlag := fs.String("db", "", "SQLite database path override")
	dispatchID := fs.String("id", "", "Optional explicit dispatch ID (default vm-YYYYMMDD-NNN)")
	repo := fs.String("repo", "", "Target repository name (e.g., cine-fx, staged-tools)")
	domain := fs.String("domain", "general", "Domain name for SQLite FTS5 lesson lookup")
	branch := fs.String("branch", "", "Target git branch name (e.g., feat/my-change)")
	workflow := fs.String("workflow", "", "Brief workflow template: greenfield | standard (defaults to greenfield for feat/*)")
	baseSHA := fs.String("base-sha", "", "Optional explicit base SHA override")
	prTitle := fs.String("pr-title", "", "Optional PR title")
	prompt := fs.String("prompt", "", "Task prompt text")
	promptFile := fs.String("prompt-file", "", "Path to task prompt Markdown file")
	inDir := fs.String("in-dir", "", "Google Drive inbound directory (defaults to gemvm.in_dir)")
	workspaceTar := fs.String("workspace-tar", "", "Path to cine-workspace.tar.gz")
	reposRoot := fs.String("repos-root", "", "Parent directory of local git repos")
	baseHarness := fs.String("base-harness", "", "Base harness directory for guardrails")
	spannercg := fs.Bool("spannercg", true, "Include SpannerCG/gopls-mcp/h2go-mcp guidance in brief")
	maxLessons := fs.Int("max-lessons", 0, "Maximum FTS5 domain lessons to embed (default from config or 5)")
	dryRun := fs.Bool("dry-run", false, "Render brief without writing to disk or SQLite")
	noBackup := fs.Bool("no-backup", false, "Skip automatic VACUUM INTO backup to Drive state/")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	promptText := strings.TrimSpace(*prompt)
	if promptText == "" && strings.TrimSpace(*promptFile) != "" {
		raw, err := os.ReadFile(*promptFile)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: read prompt-file: %v\n", err)
			return 1
		}
		promptText = strings.TrimSpace(string(raw))
	}
	if strings.TrimSpace(*repo) == "" || promptText == "" {
		_, _ = fmt.Fprintln(stderr, "error: --repo and (--prompt or --prompt-file) are required")
		return 2
	}

	st, projCfg, baseDir, err := openCLIStore(*cfgPath, *dbFlag, "")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	defer func() { _ = st.Close() }()

	rt := projCfg.ToRuntime(baseDir)
	effInDir := config.ResolveHomeOrConfigPath(baseDir, projCfg.GemVM.InDir)
	if strings.TrimSpace(*inDir) != "" {
		effInDir = config.ResolveHomeOrConfigPath("", *inDir)
	}
	effWS := config.ResolveHomeOrConfigPath(baseDir, projCfg.Work.Delivery.GemPackOut)
	if strings.TrimSpace(*workspaceTar) != "" {
		effWS = config.ResolveHomeOrConfigPath("", *workspaceTar)
	}
	effReposRoot := config.ResolveHomeOrConfigPath(baseDir, projCfg.Work.Delivery.ReposRoot)
	if strings.TrimSpace(*reposRoot) != "" {
		effReposRoot = config.ResolveHomeOrConfigPath("", *reposRoot)
	}
	effHarness := config.ResolveConfigPath(baseDir, projCfg.Runtime.BaseHarness)
	if strings.TrimSpace(*baseHarness) != "" {
		effHarness = config.ResolveHomeOrConfigPath("", *baseHarness)
	}
	effMaxLessons := projCfg.GemVM.MaxLessons
	if *maxLessons > 0 {
		effMaxLessons = *maxLessons
	}
	useSpanner := *spannercg

	res, err := godev.PackVMDispatch(ctx, st, godev.PackVMOptions{
		DispatchID:   *dispatchID,
		Repo:         *repo,
		Domain:       *domain,
		Branch:       *branch,
		Workflow:     *workflow,
		BaseSHA:      *baseSHA,
		PRTitle:      *prTitle,
		Prompt:       promptText,
		WorkspaceTar: effWS,
		ReposRoot:    effReposRoot,
		InDir:        effInDir,
		BaseHarness:  effHarness,
		UseSpannerCG: useSpanner,
		MaxLessons:   effMaxLessons,
		DryRun:       *dryRun,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	if !*dryRun && !*noBackup && shouldAutoBackup(projCfg) && rt.DBBackupDir != "" {
		if _, bErr := st.BackupTo(ctx, rt.DBBackupDir, rt.DBBackupKeep); bErr != nil {
			_, _ = fmt.Fprintf(stderr, "WARN: auto-backup failed: %v\n", bErr)
		}
	}

	if *asJSON {
		enc, _ := json.MarshalIndent(res, "", "  ")
		_, _ = fmt.Fprintln(stdout, string(enc))
		return 0
	}
	if res.StaleWorkspaceWarning != "" {
		_, _ = fmt.Fprintf(stderr, "WARN: %s\n", res.StaleWorkspaceWarning)
	}
	if *dryRun {
		_, _ = fmt.Fprintf(stdout, "[dry-run] dispatch=%s repo=%s branch=%s base=%s lessons=%d\n\n%s\n",
			res.Dispatch.DispatchID, res.Dispatch.Repo, res.Dispatch.Branch, res.Dispatch.BaseSHA, res.LessonsIncluded, res.BriefMarkdown)
		return 0
	}
	_, _ = fmt.Fprintf(stdout, "Packed VM dispatch: %s\n", res.Dispatch.DispatchID)
	_, _ = fmt.Fprintf(stdout, "  brief:   %s (%d lesson(s) embedded)\n", res.BriefPath, res.LessonsIncluded)
	_, _ = fmt.Fprintf(stdout, "  repo:    %s @ %s -> %s\n", res.Dispatch.Repo, res.Dispatch.BaseSHA, res.Dispatch.Branch)
	_, _ = fmt.Fprintf(stdout, "\nGemini VM prompt (or just `connect` if this is the only vm-*.md in in/):\n  %s\n", res.ConnectCommand)
	return 0
}

func runGemVMIngestCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("h2go gemvm ingest", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "Path to charness.json")
	dbFlag := fs.String("db", "", "SQLite database path override")
	outDir := fs.String("out-dir", "", "Google Drive outbound patch directory (defaults to gemvm.out_dir)")
	workspaceTar := fs.String("workspace-tar", "", "Path to cine-workspace.tar.gz")
	reposRoot := fs.String("repos-root", "", "Parent directory of local git repos")
	repoFilter := fs.String("repo", "", "Optional repository filter")
	skipVerify := fs.Bool("skip-verify", false, "Ingest without running local VerifyPatch")
	reverify := fs.Bool("reverify", false, "Re-verify patches even if already verified in SQLite")
	keepBrief := fs.Bool("keep-brief", false, "Keep in/vm-<id>.md after verified ingest")
	staticAuditMode := fs.String("static-audit-mode", "", "Layer 2 static audit mode: advisory | blocking")
	llmJudge := fs.Bool("llm-judge", false, "Run Layer 3 adversarial 4-axis LLM rubric judge on verified patches")
	failFirstJudge := fs.Bool("fail-first-judge", false, "Run Layer 3 fail-first adversarial -race tests (implies --llm-judge)")
	judgeModel := fs.String("judge-model", "", "Override Layer 3 judge model ID (defaults to runtime.models.judge)")
	llmJudgeGate := fs.String("llm-judge-gate", "", "Layer 3 gate mode: advisory | fail_first_blocking | all_blocking")
	offline := fs.Bool("offline", false, "Skip live OAuth check for LLM judge (testing)")
	noBackup := fs.Bool("no-backup", false, "Skip automatic VACUUM INTO backup")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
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

	rt := projCfg.ToRuntime(baseDir)
	effOutDir := config.ResolveHomeOrConfigPath(baseDir, projCfg.GemVM.OutDir)
	if strings.TrimSpace(*outDir) != "" {
		effOutDir = config.ResolveHomeOrConfigPath("", *outDir)
	}
	effWS := config.ResolveHomeOrConfigPath(baseDir, projCfg.Work.Delivery.GemPackOut)
	if strings.TrimSpace(*workspaceTar) != "" {
		effWS = config.ResolveHomeOrConfigPath("", *workspaceTar)
	}
	effReposRoot := config.ResolveHomeOrConfigPath(baseDir, projCfg.Work.Delivery.ReposRoot)
	if strings.TrimSpace(*reposRoot) != "" {
		effReposRoot = config.ResolveHomeOrConfigPath("", *reposRoot)
	}

	raceFlag := projCfg.Verify.Race
	covFlag := projCfg.Verify.CollectCoverage
	staticFlag := projCfg.Verify.StaticAuditEnabled()
	effStaticMode := strings.TrimSpace(*staticAuditMode)
	if effStaticMode == "" {
		effStaticMode = projCfg.Verify.StaticAuditMode
	}
	if effStaticMode == "" {
		effStaticMode = godev.StaticAuditModeAdvisory
	}
	llmOpts, jErr := buildGemVMLLMJudgeOptions(projCfg, rt, *llmJudge, *failFirstJudge, *judgeModel, *llmJudgeGate, *offline)
	if jErr != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", jErr)
		return 1
	}
	items, err := godev.IngestVMOutputs(ctx, st, godev.IngestVMOptions{
		OutDir:          effOutDir,
		WorkspaceTar:    effWS,
		ReposRoot:       effReposRoot,
		RepoFilter:      strings.TrimSpace(*repoFilter),
		StaticAuditMode: effStaticMode,
		LLMJudge:        llmOpts,
		Verify: godev.VerifySpec{
			Race:            &raceFlag,
			RunVet:          projCfg.Verify.Vet,
			RunLint:         projCfg.Verify.Lint,
			RunCIScript:     projCfg.Verify.CIScript,
			CollectCoverage: &covFlag,
			StaticAudit:     &staticFlag,
			StaticAuditMode: effStaticMode,
			TimeoutSec:      projCfg.Verify.TimeoutSec,
		},
		GoProxyOff: projCfg.Runtime.GoProxyOff,
		SkipVerify: *skipVerify,
		Reverify:   *reverify,
		KeepBrief:  *keepBrief || projCfg.GemVM.KeepBrief,
		WarnWriter: stderr,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	if len(items) > 0 && !*noBackup && shouldAutoBackup(projCfg) && rt.DBBackupDir != "" {
		if _, bErr := st.BackupTo(ctx, rt.DBBackupDir, rt.DBBackupKeep); bErr != nil {
			_, _ = fmt.Fprintf(stderr, "WARN: auto-backup failed: %v\n", bErr)
		}
	}

	if *asJSON {
		enc, _ := json.MarshalIndent(items, "", "  ")
		_, _ = fmt.Fprintln(stdout, string(enc))
		return 0
	}
	if len(items) == 0 {
		_, _ = fmt.Fprintf(stdout, "No pending .patch packages found in %s.\n", effOutDir)
		return 0
	}
	failed := 0
	for _, it := range items {
		if it.Status == "failed" {
			failed++
		}
		note := ""
		if it.Skipped {
			note = " (already verified)"
		} else if it.BriefRemoved {
			note = " (removed in/ brief)"
		}
		if it.StaleBase {
			note += " [STALE BASE]"
		}
		_, _ = fmt.Fprintf(stdout, "[%-10s] %-16s %s %s (%s)%s\n",
			it.Status, it.DispatchID, it.Repo, it.Branch, it.BaseSHA, note)
		if it.Error != "" {
			_, _ = fmt.Fprintf(stdout, "             error: %s\n", it.Error)
		}
		printVerifyFailures(stdout, it.VerifyScore)
	}
	if failed > 0 {
		return 2
	}
	return 0
}

func runGemVMStatusCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("h2go gemvm status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "Path to charness.json")
	dbFlag := fs.String("db", "", "SQLite database path override")
	status := fs.String("status", "", "Filter by status (packed|ingested|verified|integrated|superseded|failed)")
	repo := fs.String("repo", "", "Filter by repo")
	limit := fs.Int("limit", 30, "Maximum rows")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	st, _, _, err := openCLIStore(*cfgPath, *dbFlag, "")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	defer func() { _ = st.Close() }()

	list, err := st.ListDispatches(ctx, *status, *repo, *limit)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if *asJSON {
		enc, _ := json.MarshalIndent(list, "", "  ")
		_, _ = fmt.Fprintln(stdout, string(enc))
		return 0
	}
	if len(list) == 0 {
		_, _ = fmt.Fprintln(stdout, "No Gemini VM dispatches recorded.")
		return 0
	}
	for _, d := range list {
		stale := ""
		if d.StaleBase {
			stale = " [STALE]"
		}
		base := d.BaseSHA
		if len(base) > 7 {
			base = base[:7]
		}
		_, _ = fmt.Fprintf(stdout, "%-16s  %-10s  %-15s  %-24s  base=%-7s  %s%s\n",
			d.DispatchID, d.Status, d.Repo, d.Branch, base, d.UpdatedAt, stale)
	}
	return 0
}

func runGemVMIntegrateCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("h2go gemvm integrate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "Path to charness.json")
	dbFlag := fs.String("db", "", "SQLite database path override")
	outDir := fs.String("out-dir", "", "Google Drive outbound patch directory override")
	reposRoot := fs.String("repos-root", "", "Parent directory of local git repos")
	gemApplyBin := fs.String("gem-apply-bin", "", "Path to gem-apply binary")
	merge := fs.Bool("merge", false, "Pass --merge to gem-apply")
	pack := fs.Bool("pack", false, "Pass --pack to gem-apply")
	noPush := fs.Bool("no-push", false, "Pass --no-push to gem-apply")
	keep := fs.Bool("keep", false, "Pass --keep to gem-apply")
	dryRun := fs.Bool("dry-run", false, "Pass --dry-run to gem-apply")
	force := fs.Bool("force", false, "Allow integrating a non-verified dispatch")
	keepBrief := fs.Bool("keep-brief", false, "Do not remove in/vm-<id>.md")
	noBackup := fs.Bool("no-backup", false, "Skip automatic VACUUM INTO backup")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() < 1 {
		_, _ = fmt.Fprintln(stderr, "error: provide <dispatch-id>")
		return 2
	}
	dispatchID := fs.Arg(0)

	st, projCfg, baseDir, err := openCLIStore(*cfgPath, *dbFlag, "")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	defer func() { _ = st.Close() }()

	rt := projCfg.ToRuntime(baseDir)
	effOutDir := config.ResolveHomeOrConfigPath(baseDir, projCfg.GemVM.OutDir)
	if strings.TrimSpace(*outDir) != "" {
		effOutDir = config.ResolveHomeOrConfigPath("", *outDir)
	}
	effReposRoot := config.ResolveHomeOrConfigPath(baseDir, projCfg.Work.Delivery.ReposRoot)
	if strings.TrimSpace(*reposRoot) != "" {
		effReposRoot = config.ResolveHomeOrConfigPath("", *reposRoot)
	}

	out, rec, err := godev.IntegrateVMDispatch(ctx, st, godev.IntegrateVMOptions{
		DispatchID: dispatchID,
		OutDir:     effOutDir,
		ReposRoot:  effReposRoot,
		Force:      *force,
		KeepBrief:  *keepBrief || projCfg.GemVM.KeepBrief,
		GemApply: godev.GemApplyOptions{
			Bin:       strings.TrimSpace(*gemApplyBin),
			OutDir:    effOutDir,
			ReposRoot: effReposRoot,
			Merge:     *merge,
			Pack:      *pack,
			NoPush:    *noPush,
			KeepPatch: *keep,
			DryRun:    *dryRun,
		},
	})
	if out != "" {
		_, _ = fmt.Fprintln(stdout, out)
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if *merge && !*dryRun && !*noPush && rec.Status == "integrated" {
		_, _ = st.StampCrossCheckLanded(ctx, "", rec.Repo, rec.Branch, "integrated", "")
	}
	if !*dryRun && !*noBackup && shouldAutoBackup(projCfg) && rt.DBBackupDir != "" {
		if _, bErr := st.BackupTo(ctx, rt.DBBackupDir, rt.DBBackupKeep); bErr != nil {
			_, _ = fmt.Fprintf(stderr, "WARN: auto-backup failed: %v\n", bErr)
		}
	}
	_, _ = fmt.Fprintf(stdout, "Integrated %s (%s %s) -> status=%s\n", rec.DispatchID, rec.Repo, rec.Branch, rec.Status)
	return 0
}

func runGemVMLandCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("h2go gemvm land", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "Path to charness.json")
	dbFlag := fs.String("db", "", "SQLite database path override")
	outDir := fs.String("out-dir", "", "Google Drive outbound patch directory override")
	inboxAlias := fs.String("inbox", "", "Alias for --out-dir (Google Drive outbound patch directory)")
	workspaceTar := fs.String("workspace-tar", "", "Path to cine-workspace.tar.gz")
	reposRoot := fs.String("repos-root", "", "Parent directory of local git repos")
	reposAlias := fs.String("repos", "", "Alias for --repos-root (parent directory of local git repos)")
	repoFilter := fs.String("repo", "", "Only ingest and land patches for this repository")
	gemApplyBin := fs.String("gem-apply-bin", "", "Path to gem-apply binary")
	merge := fs.Bool("merge", true, "Pass --merge to gem-apply (default true)")
	pack := fs.Bool("pack", true, "Pass --pack to gem-apply (default true)")
	noPush := fs.Bool("no-push", false, "Pass --no-push to gem-apply (disables --merge and --pack)")
	keep := fs.Bool("keep", false, "Pass --keep to gem-apply (retain patch files)")
	dryRun := fs.Bool("dry-run", false, "Verify and preview gem-apply --dry-run without mutating repos")
	skipVerify := fs.Bool("skip-verify", false, "Skip local VerifyPatch during ingest")
	reverify := fs.Bool("reverify", false, "Re-verify patches even if SHA-256 was already verified")
	staticAuditMode := fs.String("static-audit-mode", "", "Layer 2 static audit mode: advisory | blocking")
	llmJudge := fs.Bool("llm-judge", false, "Run Layer 3 adversarial 4-axis LLM rubric judge before landing")
	failFirstJudge := fs.Bool("fail-first-judge", false, "Run Layer 3 fail-first adversarial -race tests before landing (implies --llm-judge)")
	judgeModel := fs.String("judge-model", "", "Override Layer 3 judge model ID (defaults to runtime.models.judge)")
	llmJudgeGate := fs.String("llm-judge-gate", "", "Layer 3 gate mode: advisory | fail_first_blocking | all_blocking")
	offline := fs.Bool("offline", false, "Skip live OAuth check for LLM judge (testing)")
	force := fs.Bool("force", false, "Proceed with gem-apply even if a patch failed local verification")
	keepBrief := fs.Bool("keep-brief", false, "Do not remove in/vm-<id>.md after landing")
	keepResults := fs.Bool("keep-results", false, "Do not remove out/<stem>.result.json after landing")
	noBackup := fs.Bool("no-backup", false, "Skip automatic VACUUM INTO backup to Drive state/")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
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

	rt := projCfg.ToRuntime(baseDir)
	effOutDir := config.ResolveHomeOrConfigPath(baseDir, projCfg.GemVM.OutDir)
	if strings.TrimSpace(*outDir) != "" {
		effOutDir = config.ResolveHomeOrConfigPath("", *outDir)
	} else if strings.TrimSpace(*inboxAlias) != "" {
		effOutDir = config.ResolveHomeOrConfigPath("", *inboxAlias)
	}
	effWorkspaceTar := config.ResolveHomeOrConfigPath(baseDir, projCfg.Work.Delivery.GemPackOut)
	if strings.TrimSpace(*workspaceTar) != "" {
		effWorkspaceTar = config.ResolveHomeOrConfigPath("", *workspaceTar)
	}
	effReposRoot := config.ResolveHomeOrConfigPath(baseDir, projCfg.Work.Delivery.ReposRoot)
	if strings.TrimSpace(*reposRoot) != "" {
		effReposRoot = config.ResolveHomeOrConfigPath("", *reposRoot)
	} else if strings.TrimSpace(*reposAlias) != "" {
		effReposRoot = config.ResolveHomeOrConfigPath("", *reposAlias)
	}

	effMerge := *merge
	effPack := *pack
	if *noPush {
		effMerge = false
		effPack = false
	}
	if !effMerge {
		effPack = false
	}

	raceFlag := projCfg.Verify.Race
	covFlag := projCfg.Verify.CollectCoverage
	staticFlag := projCfg.Verify.StaticAuditEnabled()
	effStaticMode := strings.TrimSpace(*staticAuditMode)
	if effStaticMode == "" {
		effStaticMode = projCfg.Verify.StaticAuditMode
	}
	if effStaticMode == "" {
		effStaticMode = godev.StaticAuditModeAdvisory
	}
	llmOpts, jErr := buildGemVMLLMJudgeOptions(projCfg, rt, *llmJudge, *failFirstJudge, *judgeModel, *llmJudgeGate, *offline)
	if jErr != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", jErr)
		return 1
	}
	res, err := godev.LandVMOutputs(ctx, st, godev.LandVMOptions{
		Ingest: godev.IngestVMOptions{
			OutDir:          effOutDir,
			WorkspaceTar:    effWorkspaceTar,
			ReposRoot:       effReposRoot,
			RepoFilter:      strings.TrimSpace(*repoFilter),
			StaticAuditMode: effStaticMode,
			LLMJudge:        llmOpts,
			Verify: godev.VerifySpec{
				Race:            &raceFlag,
				RunVet:          projCfg.Verify.Vet,
				RunLint:         projCfg.Verify.Lint,
				RunCIScript:     projCfg.Verify.CIScript,
				CollectCoverage: &covFlag,
				StaticAudit:     &staticFlag,
				StaticAuditMode: effStaticMode,
				TimeoutSec:      projCfg.Verify.TimeoutSec,
			},
			GoProxyOff: projCfg.Runtime.GoProxyOff,
			SkipVerify: *skipVerify,
			Reverify:   *reverify,
			KeepBrief:  *keepBrief || projCfg.GemVM.KeepBrief,
			WarnWriter: stderr,
		},
		GemApply: godev.GemApplyOptions{
			Bin:       strings.TrimSpace(*gemApplyBin),
			OutDir:    effOutDir,
			ReposRoot: effReposRoot,
			RepoName:  strings.TrimSpace(*repoFilter),
			Merge:     effMerge,
			Pack:      effPack,
			NoPush:    *noPush,
			KeepPatch: *keep,
			DryRun:    *dryRun,
		},
		Force:              *force,
		KeepResultSidecars: *keepResults,
	})
	if err == nil && effMerge && !*dryRun && !*noPush && res.LandedCount > 0 {
		for _, it := range res.Items {
			if it.Status == "verified" || it.Status == "integrated" || it.Status == "landed" {
				_, _ = st.StampCrossCheckLanded(ctx, "", it.Repo, it.Branch, "landed", "")
			}
		}
	}
	if len(res.Items) > 0 && !*dryRun && !*noBackup && shouldAutoBackup(projCfg) && rt.DBBackupDir != "" {
		if _, bErr := st.BackupTo(ctx, rt.DBBackupDir, rt.DBBackupKeep); bErr != nil {
			_, _ = fmt.Fprintf(stderr, "WARN: auto-backup failed: %v\n", bErr)
		}
	}
	if *asJSON {
		enc, _ := json.MarshalIndent(res, "", "  ")
		_, _ = fmt.Fprintln(stdout, string(enc))
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		return 0
	}
	if len(res.Items) == 0 && err == nil {
		_, _ = fmt.Fprintf(stdout, "No pending .patch packages found in %s.\n", effOutDir)
		return 0
	}
	for _, it := range res.Items {
		_, _ = fmt.Fprintf(stdout, "[%-10s] %-22s %s %s (%s)\n", it.Status, it.DispatchID, it.Repo, it.Branch, it.BaseSHA)
		if it.Error != "" {
			_, _ = fmt.Fprintf(stdout, "             error: %s\n", it.Error)
		}
		if it.Status == "failed" {
			printVerifyFailures(stdout, it.VerifyScore)
		}
	}
	if res.GemApplyOutput != "" {
		_, _ = fmt.Fprintln(stdout, res.GemApplyOutput)
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if *dryRun {
		_, _ = fmt.Fprintf(stdout, "Dry-run complete (%d patch(es) verified).\n", len(res.Items))
		return 0
	}
	_, _ = fmt.Fprintf(stdout, "Landed %d VM dispatch(es) (results_cleaned=%d).\n", res.LandedCount, res.ResultsCleaned)
	return 0
}

func buildGemVMLLMJudgeOptions(
	projCfg config.ProjectConfig,
	rt config.Runtime,
	llmJudge, failFirst bool,
	judgeModelOverride, gateOverride string,
	offline bool,
) (*godev.LLMJudgeOptions, error) {
	if !llmJudge && !failFirst && !projCfg.Verify.LLMJudge && !projCfg.Verify.FailFirstJudge {
		return nil, nil
	}
	effFailFirst := failFirst || projCfg.Verify.FailFirstJudge
	model := strings.TrimSpace(judgeModelOverride)
	if model == "" {
		model = strings.TrimSpace(rt.JudgeModel)
	}
	if model == "" {
		model = config.DefaultJudgeModel
	}
	gate := strings.TrimSpace(gateOverride)
	if gate == "" {
		gate = projCfg.Verify.LLMJudgeGate
	}
	if gate == "" {
		gate = godev.LLMJudgeGateFailFirstBlocking
	}
	sem := syncx.NewWeighted(int64(max(1, rt.MaxConcurrency)))
	var onSession func(context.Context) error
	if !offline {
		qMon := quota.NewMonitor(quota.MonitorOptions{AgyBin: rt.AgyBin, Models: []string{model}})
		onSession = qMon.OnSession
	}
	ch, err := proposer.NewAgyChannel(proposer.AgyOptions{
		Spec:              spec.ChannelSpec{Kind: "agy", Model: model, Effort: "medium", Timeout: max(120, projCfg.Verify.LLMJudgeTimeoutSec)},
		AuditDir:          filepath.Join(rt.RunsDir, "_gemvm_judge_audit"),
		AgyBin:            rt.AgyBin,
		OAuthTokenPath:    defaultOAuthTokenPath(),
		RequireOAuth:      !offline,
		Sandbox:           rt.AgySandbox,
		EnforceModelMatch: !offline,
		Sem:               sem,
		OnSession:         onSession,
	})
	if err != nil {
		return nil, err
	}
	opts := &godev.LLMJudgeOptions{
		Channel:             ch,
		Model:               model,
		FailFirst:           effFailFirst,
		MaxAdversarialTests: projCfg.Verify.MaxAdversarialTest,
		TimeoutSec:          projCfg.Verify.LLMJudgeTimeoutSec,
		GoProxyOff:          projCfg.Runtime.GoProxyOff,
		Gate:                gate,
	}
	if g := judgeImpactGraph(rt); g != nil {
		opts.Impact = func(ctx context.Context, patch []byte) string { return preflight.JudgeContext(ctx, g, patch) }
	}
	return opts, nil
}

// judgeImpactGraph returns the local SQLite SpannerCG graph used to give the
// LLM judge caller context, or nil when SpannerCG is disabled or not on the
// sqlite backend.
func judgeImpactGraph(rt config.Runtime) preflight.Graph {
	if !rt.SpannerCGEnabled || rt.SpannerCGBackend != "sqlite" || strings.TrimSpace(rt.SpannerCGProjectPath) == "" {
		return nil
	}
	bin := strings.TrimSpace(rt.SpannerCGBin)
	if resolved, err := agy.ResolveSpannerCGBin(bin); err == nil && resolved != "" {
		bin = resolved
	}
	return preflight.CLIGraph{Bin: bin, ProjectPath: rt.SpannerCGProjectPath}
}

func shouldAutoBackup(cfg config.ProjectConfig) bool {
	if cfg.GemVM.AutoBackup == nil {
		return true
	}
	return *cfg.GemVM.AutoBackup
}

func printVerifyFailures(w io.Writer, score map[string]any) {
	if score == nil {
		return
	}
	if np, okP := score["n_passed"].(int); okP {
		if nc, okC := score["n_criteria"].(int); okC && nc > 0 && np != nc {
			_, _ = fmt.Fprintf(w, "             score: %d/%d\n", np, nc)
		}
	}
	switch ft := score["failed_tests"].(type) {
	case []string:
		if len(ft) > 0 {
			_, _ = fmt.Fprintf(w, "             failed_tests: %s\n", strings.Join(ft, ", "))
		}
	case []any:
		if len(ft) > 0 {
			parts := make([]string, 0, len(ft))
			for _, v := range ft {
				parts = append(parts, fmt.Sprint(v))
			}
			_, _ = fmt.Fprintf(w, "             failed_tests: %s\n", strings.Join(parts, ", "))
		}
	}
	for _, check := range []struct {
		okKey  string
		outKey string
		label  string
	}{
		{"vet_ok", "vet_output", "vet_failed"},
		{"lint_ok", "lint_output", "lint_failed"},
		{"ci_ok", "ci_output", "ci_failed"},
	} {
		if okVal, exists := score[check.okKey].(bool); exists && !okVal {
			excerpt := extractFailureExcerpt(score[check.outKey])
			if excerpt != "" {
				_, _ = fmt.Fprintf(w, "             %s: %s\n", check.label, excerpt)
			} else {
				_, _ = fmt.Fprintf(w, "             %s: true\n", check.label)
			}
		}
	}
}

func extractFailureExcerpt(raw any) string {
	s, ok := raw.(string)
	if !ok {
		return ""
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	var picked []string
	lines := strings.Split(s, "\n")
	for _, ln := range lines {
		t := strings.TrimSpace(ln)
		if t == "" || t == "Key failure lines:" || t == "Tail:" || t == "...(truncated)..." {
			continue
		}
		if strings.HasPrefix(t, "--- FAIL:") ||
			strings.HasPrefix(t, "FAIL\t") ||
			strings.HasPrefix(t, "ERROR:") ||
			strings.Contains(t, "Error:") ||
			strings.HasPrefix(t, "panic:") ||
			strings.Contains(t, "WARNING: DATA RACE") {
			picked = append(picked, t)
			if len(picked) >= 4 {
				break
			}
		}
	}
	if len(picked) == 0 {
		for i := len(lines) - 1; i >= 0 && len(picked) < 3; i-- {
			t := strings.TrimSpace(lines[i])
			if t != "" {
				picked = append([]string{t}, picked...)
			}
		}
	}
	out := strings.Join(picked, " | ")
	if len(out) > 400 {
		return out[:400] + "..."
	}
	return out
}
