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
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/bench/godev"
	"github.com/bdkaizer/cine-harness2go/internal/config"
	"github.com/bdkaizer/cine-harness2go/internal/core/proposer"
	"github.com/bdkaizer/cine-harness2go/internal/core/spec"
	"github.com/bdkaizer/cine-harness2go/internal/ledgerdoc"
	"github.com/bdkaizer/cine-harness2go/internal/mainline"
	"github.com/bdkaizer/cine-harness2go/internal/preflight"
	"github.com/bdkaizer/cine-harness2go/internal/quota"
	"github.com/bdkaizer/cine-harness2go/internal/substrate/agy"
	"github.com/bdkaizer/cine-harness2go/internal/syncx"
)

const mainlineUsage = "Usage: h2go mainline <candidates|run|reconcile> [flags]"

func runMainlineCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if handled, code := isSubcommandHelp("mainline", args, ctx, stdout, stderr); handled {
		return code
	}
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		_, _ = fmt.Fprintln(stdout, mainlineUsage)
		return 0
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "candidates":
		return runMainlineCandidatesCmd(ctx, rest, stdout, stderr)
	case "run":
		return runMainlineRunCmd(ctx, rest, stdout, stderr)
	case "reconcile":
		return runMainlineReconcileCmd(ctx, rest, stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "h2go mainline: unknown subcommand %q\n%s\n", sub, mainlineUsage)
		return 2
	}
}

func resolveMainlineGraph(graphPath, binHint string) preflight.Graph {
	gp := config.ResolveHomeOrConfigPath("", graphPath)
	if strings.TrimSpace(gp) == "" {
		return nil
	}
	bin := strings.TrimSpace(binHint)
	if resolved, err := agy.ResolveSpannerCGBin(bin); err == nil && resolved != "" {
		bin = resolved
	}
	return preflight.CLIGraph{Bin: bin, ProjectPath: gp}
}

func runMainlineCandidatesCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("h2go mainline candidates", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repo := fs.String("repo", "cine-tools", "Target repository (pilot allows only cine-tools)")
	reposRoot := fs.String("repos-root", defaultReposRoot, "Parent directory of the cine-family checkouts")
	domain := fs.String("domain", "", "Optional domain override (defaults to --repo)")
	taskFilter := fs.String("task", "", "Optional task ID or backlog ID filter")
	maxTasks := fs.Int("max-tasks", 0, "Maximum candidate tasks to select (0 = all)")
	issuesFile := fs.String("issues", "", "Optional JSON file with explicit candidate TaskSpec items")
	graphPath := fs.String("graph", defaultGraphPath, "SQLite SpannerCG project path for pre-flight")
	depth := fs.Int("depth", preflight.DefaultDepth, "Pre-flight impact depth (1-4)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if err := mainline.ValidateRepo(*repo); err != nil {
		_, _ = fmt.Fprintf(stderr, "h2go mainline candidates: %v\n", err)
		return 2
	}
	reg, err := ledgerdoc.NewRegistry(config.ResolveHomeOrConfigPath("", *reposRoot), nil)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "h2go mainline candidates: %v\n", err)
		return 1
	}
	tasks, err := mainline.DiscoverTasks(reg, mainline.DiscoverOptions{
		Repo:       *repo,
		Domain:     *domain,
		TaskFilter: *taskFilter,
		MaxTasks:   *maxTasks,
		IssuesFile: *issuesFile,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "h2go mainline candidates: %v\n", err)
		return 1
	}
	g := resolveMainlineGraph(*graphPath, "")
	reports := make([]preflight.Report, len(tasks))
	for i := range tasks {
		if len(tasks[i].Seeds) > 0 {
			rep, aErr := preflight.Analyze(ctx, g, preflight.Task{
				ID:    tasks[i].ID,
				Repo:  *repo,
				Seeds: tasks[i].Seeds,
			}, *depth)
			if aErr != nil {
				_, _ = fmt.Fprintf(stderr, "h2go mainline candidates: %v\n", aErr)
				return 1
			}
			tasks[i].Preflight = &rep
			reports[i] = rep
		} else {
			rep := preflight.Report{TaskID: tasks[i].ID, Size: "unknown", Degraded: true, Warning: "no seed symbols"}
			tasks[i].Preflight = &rep
			reports[i] = rep
		}
	}
	lanes := preflight.Plan(reports)
	if lanes == nil {
		lanes = []preflight.Lane{}
	}
	raw, err := json.MarshalIndent(map[string]any{
		"repo":       *repo,
		"count":      len(tasks),
		"candidates": tasks,
		"lanes":      lanes,
	}, "", "  ")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "h2go mainline candidates: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprintln(stdout, string(raw))
	return 0
}

func runMainlineRunCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	cwd, _ := os.Getwd()
	rt, _ := config.FromEnv(cwd)
	fs := flag.NewFlagSet("h2go mainline run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "Path to charness.json")
	dbFlag := fs.String("db", "", "SQLite database path override")
	repo := fs.String("repo", "", "Target repository (required; pilot allows only cine-tools)")
	reposRoot := fs.String("repos-root", defaultReposRoot, "Parent directory of the cine-family checkouts")
	domain := fs.String("domain", "", "Optional domain override (defaults to --repo)")
	taskFilter := fs.String("task", "", "Optional task ID or backlog ID filter")
	maxTasks := fs.Int("max-tasks", 0, "Maximum tasks to dispatch (0 = all)")
	issuesFile := fs.String("issues", "", "Optional JSON file with explicit candidate TaskSpec items")
	mailboxDir := fs.String("mailbox", "", "When set, post pre-flighted tasks to this mailbox directory instead of running local workers")
	leaseSec := fs.Int("lease-sec", 1800, "Mailbox lease window in seconds when --mailbox is used")
	runDir := fs.String("run-dir", "", "Destination mainline run directory (defaults to <runs-dir>/mainline-<ts>)")
	outDir := fs.String("out-dir", "", "Destination directory for exported .patch + .meta.json (defaults to ~/gdrive/gem/git/out)")
	libraryRoot := fs.String("library-root", "", "Read-only shared domain library root (never mutated before reconcile)")
	baseHarness := fs.String("base-harness", "harnesses/cine-base", "Base harness directory")
	workspaceTar := fs.String("workspace-tar", "", "Optional cine-workspace.tar.gz bundle archive")
	mode := fs.String("mode", "fast", "Worker rollout mode: fast | refine")
	k := fs.Int("k", 1, "Refinement budget k when --mode=refine")
	recMode := fs.String("recursion-mode", "agg", "Refinement mode when --mode=refine: agg | seq")
	workers := fs.Int("workers", 2, "Maximum parallel dispatch lanes")
	graphPath := fs.String("graph", defaultGraphPath, "SQLite SpannerCG project path for pre-flight and judge impact")
	depth := fs.Int("depth", preflight.DefaultDepth, "Pre-flight impact depth (1-4)")
	allowCrossRepo := fs.Bool("allow-cross-repo", false, "Allow tasks whose blast radius crosses repositories")
	agyBin := fs.String("agy-bin", rt.AgyBin, "Path to Antigravity CLI binary")
	agySandbox := fs.Bool("agy-sandbox", rt.AgySandbox, "Enable --sandbox on agy rollouts")
	spannerCG := fs.Bool("spannercg", true, "Inject warm SpannerCG MCP server into mainline worker rollouts")
	goplsEnabled := fs.Bool("gopls", rt.GoplsEnabled, "Inject workspace-scoped gopls MCP server into mainline worker rollouts")
	cineMCP := fs.Bool("cine-mcp", true, "Inject worker-role cine-mcp server (read-only ledgers + workspace ci.run) into mainline worker rollouts")
	solverModel := fs.String("solver-model", rt.SolverModel, "Model ID for worker rollouts")
	proposerModel := fs.String("proposer-model", rt.ProposerModel, "Model ID for refine proposer sessions")
	selectorModel := fs.String("selector-model", rt.SelectorModel, "Model ID for refine selector sessions")
	judgeModel := fs.String("judge-model", rt.JudgeModel, "Model ID for Layer 3 fail-first LLM judge")
	llmJudge := fs.Bool("llm-judge", true, "Enable Layer 3 adversarial 4-axis LLM judge")
	failFirstJudge := fs.Bool("fail-first-judge", true, "Enable Layer 3 fail-first adversarial -race test judge")
	llmJudgeGate := fs.String("llm-judge-gate", "", "Layer 3 gate mode: advisory | fail_first_blocking | all_blocking")
	staticAuditMode := fs.String("static-audit-mode", godev.StaticAuditModeBlocking, "Layer 2 AST static audit mode: advisory | blocking")
	goProxyOff := fs.Bool("goproxy-off", true, "Set GOPROXY=off inside worker rollouts")
	offline := fs.Bool("offline", false, "Skip live agy preflight and OAuth checks")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if strings.TrimSpace(*repo) == "" {
		_, _ = fmt.Fprintln(stderr, "h2go mainline run: --repo is required")
		return 2
	}
	if err := mainline.ValidateRepo(*repo); err != nil {
		_, _ = fmt.Fprintf(stderr, "h2go mainline run: %v\n", err)
		return 2
	}

	visited := visitedFlags(fs)
	projCfg, baseDir, _, cfgErr := loadCLIProjectConfig(*configPathFlagOrEmpty(*cfgPath))
	if cfgErr != nil {
		_, _ = fmt.Fprintf(stderr, "h2go mainline run: %v\n", cfgErr)
		return 1
	}
	rt = projCfg.ToRuntime(baseDir)
	if !visited["base-harness"] && projCfg.Runtime.BaseHarness != "" {
		*baseHarness = config.ResolveConfigPath(baseDir, projCfg.Runtime.BaseHarness)
	}
	if !visited["library-root"] {
		if projCfg.Work.LibraryRoot != "" {
			*libraryRoot = config.ResolveConfigPath(baseDir, projCfg.Work.LibraryRoot)
		} else if rt.RunsDir != "" {
			*libraryRoot = filepath.Join(rt.RunsDir, "shared-library")
		}
	}
	if !visited["workspace-tar"] && projCfg.Work.WorkspaceTar != "" {
		*workspaceTar = config.ResolveConfigPath(baseDir, projCfg.Work.WorkspaceTar)
	}
	if !visited["run-dir"] {
		root := rt.RunsDir
		if root == "" {
			root = "runs"
		}
		*runDir = filepath.Join(root, "mainline", time.Now().UTC().Format("20060102-150405Z"))
	}
	if !visited["out-dir"] {
		if projCfg.GemVM.OutDir != "" {
			*outDir = config.ResolveHomeOrConfigPath(baseDir, projCfg.GemVM.OutDir)
		} else {
			*outDir = config.ResolveHomeOrConfigPath("", "~/gdrive/gem/git/out")
		}
	}
	if !visited["graph"] && rt.SpannerCGProjectPath != "" {
		*graphPath = rt.SpannerCGProjectPath
	}
	if !visited["agy-bin"] && rt.AgyBin != "" {
		*agyBin = rt.AgyBin
	}
	if !visited["agy-sandbox"] {
		*agySandbox = rt.AgySandbox
	}
	if !visited["gopls"] {
		*goplsEnabled = rt.GoplsEnabled
	}
	if !visited["solver-model"] && rt.SolverModel != "" {
		*solverModel = rt.SolverModel
	}
	if !visited["proposer-model"] && rt.ProposerModel != "" {
		*proposerModel = rt.ProposerModel
	}
	if !visited["selector-model"] && rt.SelectorModel != "" {
		*selectorModel = rt.SelectorModel
	}
	if !visited["judge-model"] && rt.JudgeModel != "" {
		*judgeModel = rt.JudgeModel
	}
	if !visited["goproxy-off"] {
		*goProxyOff = projCfg.Runtime.GoProxyOff
	}

	resolvedReposRoot := config.ResolveHomeOrConfigPath(baseDir, *reposRoot)
	g := resolveMainlineGraph(*graphPath, rt.SpannerCGBin)

	// Mailbox posting mode requires no live agy substrate or SQLite write lock.
	if strings.TrimSpace(*mailboxDir) != "" {
		sum, err := mainline.Run(ctx, mainline.Options{
			Repo:           *repo,
			ReposRoot:      resolvedReposRoot,
			Domain:         *domain,
			TaskFilter:     *taskFilter,
			MaxTasks:       *maxTasks,
			IssuesFile:     *issuesFile,
			MailboxDir:     config.ResolveHomeOrConfigPath(baseDir, *mailboxDir),
			LeaseSeconds:   *leaseSec,
			PreflightDepth: *depth,
			AllowCrossRepo: *allowCrossRepo,
			Graph:          g,
		})
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "h2go mainline run: %v\n", err)
			return 1
		}
		raw, _ := json.MarshalIndent(sum, "", "  ")
		_, _ = fmt.Fprintln(stdout, string(raw))
		if sum.Failed > 0 {
			return 1
		}
		return 0
	}

	st, _, _, stErr := openCLIStore(*cfgPath, *dbFlag, "")
	if stErr != nil {
		_, _ = fmt.Fprintf(stderr, "h2go mainline run: %v\n", stErr)
		return 1
	}
	defer func() { _ = st.Close() }()

	if *failFirstJudge {
		*llmJudge = true
	}
	effJudgeModel := strings.TrimSpace(*judgeModel)
	if effJudgeModel == "" {
		effJudgeModel = config.DefaultJudgeModel
	}
	effLLMGate := strings.TrimSpace(*llmJudgeGate)
	if effLLMGate == "" {
		effLLMGate = projCfg.Verify.LLMJudgeGate
	}
	if effLLMGate == "" {
		effLLMGate = godev.LLMJudgeGateFailFirstBlocking
	}

	sem := syncx.NewWeighted(int64(max(1, rt.MaxConcurrency)))
	oauthPath := defaultOAuthTokenPath()
	requireOAuth := !*offline
	var onSession func(context.Context) error
	if requireOAuth {
		models := []string{*solverModel, *proposerModel, *selectorModel}
		if *llmJudge {
			models = append(models, effJudgeModel)
		}
		qMon := quota.NewMonitor(quota.MonitorOptions{AgyBin: *agyBin, Models: models})
		onSession = qMon.OnSession
	}

	sub := agy.New(agy.Options{
		AgyBin:            *agyBin,
		SolverModel:       *solverModel,
		RequiredModels:    []string{*proposerModel, *selectorModel},
		OAuthTokenPath:    oauthPath,
		RequireOAuth:      requireOAuth,
		Sandbox:           *agySandbox,
		EnforceModelMatch: !*offline,
		SpannerCG: agy.SpannerCGOptions{
			Enabled:     *spannerCG,
			Backend:     "sqlite",
			ProjectPath: config.ResolveHomeOrConfigPath("", *graphPath),
			Bin:         rt.SpannerCGBin,
			MaxFiles:    max(2, rt.SpannerCGMaxFiles),
		},
		Gopls: agy.GoplsOptions{
			Enabled:  *goplsEnabled,
			Optional: *offline && !visited["gopls"],
			Bin:      rt.GoplsBin,
		},
		CineMCP: agy.CineMCPOptions{
			Enabled:      *cineMCP,
			ReposRoot:    resolvedReposRoot,
			OverrideRepo: *repo,
		},
		Sem:       sem,
		OnSession: onSession,
	})
	if !*offline {
		if err := sub.Preflight(ctx); err != nil {
			_, _ = fmt.Fprintf(stderr, "h2go mainline run: %v\n", err)
			return 1
		}
	}

	var propCh, selCh proposer.Channel
	if *mode == "refine" {
		var pErr error
		propCh, pErr = proposer.NewAgyChannel(proposer.AgyOptions{
			Spec:              spec.ChannelSpec{Kind: "agy", Model: *proposerModel, Effort: "high", Timeout: 3600},
			AuditDir:          filepath.Join(*runDir, "_audit"),
			AgyBin:            *agyBin,
			OAuthTokenPath:    oauthPath,
			RequireOAuth:      requireOAuth,
			Sandbox:           *agySandbox,
			EnforceModelMatch: !*offline,
			Sem:               sem,
			OnSession:         onSession,
		})
		if pErr != nil {
			_, _ = fmt.Fprintf(stderr, "h2go mainline run: %v\n", pErr)
			return 1
		}
		selCh = propCh
		if *selectorModel != "" && *selectorModel != *proposerModel {
			selCh, pErr = proposer.NewAgyChannel(proposer.AgyOptions{
				Spec:              spec.ChannelSpec{Kind: "agy", Model: *selectorModel, Effort: "high", Timeout: 3600},
				AuditDir:          filepath.Join(*runDir, "_audit", "selector"),
				AgyBin:            *agyBin,
				OAuthTokenPath:    oauthPath,
				RequireOAuth:      requireOAuth,
				Sandbox:           *agySandbox,
				EnforceModelMatch: !*offline,
				Sem:               sem,
				OnSession:         onSession,
			})
			if pErr != nil {
				_, _ = fmt.Fprintf(stderr, "h2go mainline run: %v\n", pErr)
				return 1
			}
		}
	}

	var judgeOpts *godev.LLMJudgeOptions
	if *llmJudge {
		jCh, jErr := proposer.NewAgyChannel(proposer.AgyOptions{
			Spec:              spec.ChannelSpec{Kind: "agy", Model: effJudgeModel, Effort: "medium", Timeout: max(120, projCfg.Verify.LLMJudgeTimeoutSec)},
			AuditDir:          filepath.Join(*runDir, "_judge_audit"),
			AgyBin:            *agyBin,
			OAuthTokenPath:    oauthPath,
			RequireOAuth:      requireOAuth,
			Sandbox:           *agySandbox,
			EnforceModelMatch: !*offline,
			Sem:               sem,
			OnSession:         onSession,
		})
		if jErr != nil {
			_, _ = fmt.Fprintf(stderr, "h2go mainline run: %v\n", jErr)
			return 1
		}
		judgeOpts = &godev.LLMJudgeOptions{
			Channel:             jCh,
			Model:               effJudgeModel,
			FailFirst:           *failFirstJudge,
			MaxAdversarialTests: projCfg.Verify.MaxAdversarialTest,
			TimeoutSec:          projCfg.Verify.LLMJudgeTimeoutSec,
			GoProxyOff:          *goProxyOff,
			Gate:                effLLMGate,
		}
	}

	sum, err := mainline.Run(ctx, mainline.Options{
		Repo:            *repo,
		ReposRoot:       resolvedReposRoot,
		Domain:          *domain,
		TaskFilter:      *taskFilter,
		MaxTasks:        *maxTasks,
		IssuesFile:      *issuesFile,
		RunDir:          *runDir,
		OutDir:          *outDir,
		Workers:         *workers,
		PreflightDepth:  *depth,
		AllowCrossRepo:  *allowCrossRepo,
		Graph:           g,
		Store:           st,
		LibraryRoot:     *libraryRoot,
		Mode:            *mode,
		K:               *k,
		RecursionMode:   *recMode,
		BaseHarness:     *baseHarness,
		WorkspaceTar:    *workspaceTar,
		AgySubstrate:    sub,
		Proposer:        propCh,
		Selector:        selCh,
		LLMJudge:        judgeOpts,
		StaticAuditMode: *staticAuditMode,
		GoProxyOff:      *goProxyOff,
		UseJSONSchema:   projCfg.Work.UseJSONSchema,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "h2go mainline run: %v\n", err)
		return 1
	}
	raw, _ := json.MarshalIndent(sum, "", "  ")
	_, _ = fmt.Fprintln(stdout, string(raw))
	if sum.Failed > 0 {
		return 1
	}
	return 0
}

func configPathFlagOrEmpty(s string) *string { return &s }

func runMainlineReconcileCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("h2go mainline reconcile", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "Path to charness.json")
	dbFlag := fs.String("db", "", "SQLite database path override")
	runDir := fs.String("run-dir", "", "Mainline run directory containing pending_promotions/ (required)")
	reposRoot := fs.String("repos-root", defaultReposRoot, "Parent directory of the cine-family checkouts")
	targetBranch := fs.String("target-branch", "main", "Target branch checked for human merges")
	libraryRoot := fs.String("library-root", "", "Live shared domain library root for merged harness promotions")
	recMode := fs.String("recursion-mode", "agg", "Lesson recursion mode recorded in SQLite (agg | seq)")
	resolveBacklog := fs.Bool("resolve-backlog", false, "Also move merged backlog items from ## Deferred to ## Resolved")
	rejectCSV := fs.String("reject", "", "Comma-separated task IDs explicitly rejected by human review")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if strings.TrimSpace(*runDir) == "" {
		_, _ = fmt.Fprintln(stderr, "h2go mainline reconcile: --run-dir is required")
		return 2
	}
	st, projCfg, baseDir, err := openCLIStore(*cfgPath, *dbFlag, "")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "h2go mainline reconcile: %v\n", err)
		return 1
	}
	defer func() { _ = st.Close() }()

	effLibRoot := strings.TrimSpace(*libraryRoot)
	if effLibRoot == "" {
		rt := projCfg.ToRuntime(baseDir)
		if projCfg.Work.LibraryRoot != "" {
			effLibRoot = config.ResolveConfigPath(baseDir, projCfg.Work.LibraryRoot)
		} else if rt.RunsDir != "" {
			effLibRoot = filepath.Join(rt.RunsDir, "shared-library")
		}
	}

	sum, err := mainline.Reconcile(ctx, mainline.ReconcileOptions{
		RunDir:         config.ResolveHomeOrConfigPath(baseDir, *runDir),
		ReposRoot:      config.ResolveHomeOrConfigPath(baseDir, *reposRoot),
		TargetBranch:   *targetBranch,
		LibraryRoot:    effLibRoot,
		RecursionMode:  *recMode,
		Store:          st,
		ResolveBacklog: *resolveBacklog,
		RejectIDs:      splitList(*rejectCSV),
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "h2go mainline reconcile: %v\n", err)
		return 1
	}
	raw, _ := json.MarshalIndent(sum, "", "  ")
	_, _ = fmt.Fprintln(stdout, string(raw))
	return 0
}
