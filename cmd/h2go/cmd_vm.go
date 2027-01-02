package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/vmworker"
)

func runVMCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if handled, code := isSubcommandHelp("vm", args, ctx, stdout, stderr); handled {
		return code
	}
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		_, _ = fmt.Fprintln(stdout, "Usage: h2go vm <boot|status|next|start|export|vocab|impact|plan|backlog|audit|cg-explore|gopls-mcp> [flags]")
		_, _ = fmt.Fprintln(stdout, "")
		_, _ = fmt.Fprintln(stdout, "Inside-GemVM worker lifecycle & code/ledger intelligence (aliased as `h2go-vm` in /tmp/h2go/bin):")
		_, _ = fmt.Fprintln(stdout, "  boot        Bootstrap GemVM toolchain, bundles, SpannerCG graph, gopls, linter, Z3, and /tmp/h2go/bin shims")
		_, _ = fmt.Fprintln(stdout, "  status      Inspect bundle manifest, repo backlogs, pending Gram briefs, and local VM stages")
		_, _ = fmt.Fprintln(stdout, "  next        Case 1 queue driver: start next pending vm-*.md brief (supports --only lane pinning)")
		_, _ = fmt.Fprintln(stdout, "  start       Clone an isolated /tmp/work/<stage-id> checkout (Case 1 --brief or Case 2 --repo)")
		_, _ = fmt.Fprintln(stdout, "  export      Format, audit, commit, run CI + heartbeat + receipt, and populate /tmp/gem-out/<stage-id>/ (alias: pack)")
		_, _ = fmt.Fprintln(stdout, "  vocab       Search cine-domain GLOSSARY.md and schemas/*.schema.json")
		_, _ = fmt.Fprintln(stdout, "  impact      Run SpannerCG blast-radius analysis for one or more symbols")
		_, _ = fmt.Fprintln(stdout, "  plan        Read a repository's PLAN.md (optionally filtered by section heading)")
		_, _ = fmt.Fprintln(stdout, "  backlog     Read a repository's docs/REVIEW_BACKLOG.md (deferred|resolved|all)")
		_, _ = fmt.Fprintln(stdout, "  audit       Run AP-01..05 AST + answer-free taint + ledger diff audit")
		_, _ = fmt.Fprintln(stdout, "  cg-explore  One-shot pure-Go SpannerCG MCP query (`cg-explore <dir> <query> [--raw]`)")
		_, _ = fmt.Fprintln(stdout, "  gopls-mcp   One-shot pure-Go gopls MCP wrapper (`gopls-mcp <subcmd> <dir> [args...]`)")
		return 0
	}

	sub := args[0]
	rest := args[1:]
	switch sub {
	case "boot":
		return runVMBootCmd(ctx, rest, stdout, stderr)
	case "status":
		return runVMStatusCmd(ctx, rest, stdout, stderr)
	case "next":
		return runVMNextCmd(ctx, rest, stdout, stderr)
	case "start":
		return runVMStartCmd(ctx, rest, stdout, stderr)
	case "export", "pack":
		return runVMExportCmd(ctx, rest, stdout, stderr)
	case "vocab":
		return runVMVocabCmd(ctx, rest, stdout, stderr)
	case "impact":
		return runVMImpactCmd(ctx, rest, stdout, stderr)
	case "plan":
		return runVMPlanCmd(ctx, rest, stdout, stderr)
	case "backlog":
		return runVMBacklogCmd(ctx, rest, stdout, stderr)
	case "audit":
		return runVMAuditCmd(ctx, rest, stdout, stderr)
	case "cg-explore":
		return vmworker.RunCGExplore(ctx, rest, stdout, stderr)
	case "gopls-mcp":
		return vmworker.RunGoplsMCP(ctx, rest, stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "h2go vm: unknown subcommand %q (expected boot, status, next, start, export, vocab, impact, plan, backlog, audit, cg-explore, gopls-mcp)\n", sub)
		return 2
	}
}

func runVMBootCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("h2go vm boot", flag.ContinueOnError)
	fs.SetOutput(stderr)
	reposDir := fs.String("repos-dir", "", "Directory containing hydrated repo folders")
	var bundles multiStringFlag
	fs.Var(&bundles, "bundle", "Repeatable path to workspace bundle archive (e.g. downloads/cine-workspace.tar.gz)")
	scipDir := fs.String("scip-dir", "", "Directory containing pre-built <repo>.scip files")
	var scipTars multiStringFlag
	fs.Var(&scipTars, "scip-tar", "Repeatable path to SCIP archive (e.g. downloads/cine-scip.tar.xz)")
	reposCSV := fs.String("repos", "", "Optional comma-separated subset of repos to include (default: all)")
	binDir := fs.String("bin-dir", vmworker.DefaultBinDir, "Unified GemVM CLI bin dir")
	runtimeDir := fs.String("runtime-dir", vmworker.DefaultRuntimeDir, "Node/SpannerCG runtime install dir")
	runtimeTar := fs.String("runtime-tar", "", "Optional pre-built runtime tarball to extract instead of npm")
	graphDir := fs.String("graph-dir", vmworker.DefaultGraphDir, "Unified shadow workspace dir")
	bundlesDir := fs.String("bundles-dir", vmworker.DefaultBundlesDir, "Staging dir for extracted *.bundle + manifest.json")
	stagingReposDir := fs.String("staging-repos-dir", vmworker.DefaultReposRoot, "Staging dir for cloned repos")
	perRepo := fs.Bool("per-repo", false, "Index each repo in-place instead of unified shadow workspace")
	refresh := fs.Bool("refresh", false, "Sync edited files from --repos-dir into shadow graph and re-index")
	force := fs.Bool("force", false, "Bypass warm-boot SHA-256 stamp and re-run all bootstrap steps")
	nodeVer := fs.String("node-version", "", "Pin Node 22 version (default: auto-select latest v22.x)")
	glVer := fs.String("golangci-lint-version", vmworker.DefaultGolangciLintVersion, "Pin golangci-lint v2 version")
	goplsVer := fs.String("gopls-version", vmworker.DefaultGoplsVersion, "Pin gopls version")
	z3Dir := fs.String("z3-dir", vmworker.DefaultZ3Dir, "Install directory for pinned Z3 4.16.0 (gosmt-cmplt)")
	skipGL := fs.Bool("skip-golangci-lint", false, "Skip installing golangci-lint")
	skipGopls := fs.Bool("skip-gopls", false, "Skip installing gopls + gopls-mcp shim")
	skipZ3 := fs.Bool("skip-z3", false, "Skip provisioning pinned Z3 4.16.0")
	skipNode := fs.Bool("skip-node", false, "Skip Node/SpannerCG installation and graph indexing")
	_ = fs.Bool("skip-h2go", false, "Deprecated no-op retained for compatibility with legacy boot.sh flags")
	_ = fs.String("h2go-bin", "", "Deprecated no-op retained for compatibility with boot.sh shim")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	out := stdout
	if *asJSON {
		out = stderr
	}
	res, err := vmworker.Boot(ctx, vmworker.BootOptions{
		ReposDir:            *reposDir,
		Bundles:             bundles,
		SCIPDir:             *scipDir,
		SCIPTars:            scipTars,
		ReposFilter:         splitCSV(*reposCSV),
		BinDir:              *binDir,
		RuntimeDir:          *runtimeDir,
		RuntimeTar:          *runtimeTar,
		GraphDir:            *graphDir,
		BundlesDir:          *bundlesDir,
		StagingReposDir:     *stagingReposDir,
		PerRepo:             *perRepo,
		Refresh:             *refresh,
		Force:               *force,
		NodeVersion:         *nodeVer,
		GolangciLintVersion: *glVer,
		GoplsVersion:        *goplsVer,
		Z3Dir:               *z3Dir,
		SkipGolangciLint:    *skipGL,
		SkipGopls:           *skipGopls,
		SkipZ3:              *skipZ3,
		SkipNode:            *skipNode,
		Out:                 out,
		ErrOut:              stderr,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if *asJSON {
		enc, _ := json.MarshalIndent(res, "", "  ")
		_, _ = fmt.Fprintln(stdout, string(enc))
	}
	return 0
}

func runVMStatusCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("h2go vm status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	bundlesDir := fs.String("bundles-dir", vmworker.DefaultBundlesDir, "Directory containing manifest.json and *.bundle")
	reposRoot := fs.String("repos-root", vmworker.DefaultReposRoot, "Directory containing hydrated repository checkouts")
	stateDir := fs.String("state-dir", vmworker.DefaultStateDir, "State directory containing stages/*.json")
	inDir := fs.String("in-dir", "", "Optional local directory containing downloaded vm-*.md briefs")
	inNames := fs.String("in-names", "", "Optional comma-separated filenames from gdrive/gem/git/in/ listing")
	outDir := fs.String("out-dir", "", "Optional local outbox directory to filter already-answered briefs")
	outNames := fs.String("out-names", "", "Optional comma-separated filenames from gdrive/gem/git/out/ listing")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	res, err := vmworker.Status(ctx, vmworker.StatusOptions{
		BundlesDir: *bundlesDir,
		ReposRoot:  *reposRoot,
		StateDir:   *stateDir,
		InDir:      *inDir,
		InNames:    splitCSV(*inNames),
		OutDir:     *outDir,
		OutNames:   splitCSV(*outNames),
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if *asJSON {
		enc, _ := json.MarshalIndent(res, "", "  ")
		_, _ = fmt.Fprintln(stdout, string(enc))
		return 0
	}
	_, _ = fmt.Fprint(stdout, vmworker.FormatStatus(res))
	return 0
}

func runVMStartCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("h2go vm start", flag.ContinueOnError)
	fs.SetOutput(stderr)
	briefPath := fs.String("brief", "", "Case 1: path to downloaded vm-<id>.md brief")
	repo := fs.String("repo", "", "Case 2: target repository name (e.g. cine-fx)")
	branch := fs.String("branch", "", "Optional target git branch name (Case 1 inherits from brief; Case 2 optional)")
	stageID := fs.String("stage", "", "Optional explicit stage directory ID under --work-root")
	bundlesDir := fs.String("bundles-dir", vmworker.DefaultBundlesDir, "Directory containing <repo>.bundle")
	workRoot := fs.String("work-root", vmworker.DefaultWorkRoot, "Parent directory for isolated stage clones")
	stateDir := fs.String("state-dir", vmworker.DefaultStateDir, "State directory for stage bookkeeping")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	res, err := vmworker.Start(ctx, vmworker.StartOptions{
		BriefPath:  *briefPath,
		Repo:       *repo,
		Branch:     *branch,
		StageID:    *stageID,
		BundlesDir: *bundlesDir,
		WorkRoot:   *workRoot,
		StateDir:   *stateDir,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if *asJSON {
		enc, _ := json.MarshalIndent(res, "", "  ")
		_, _ = fmt.Fprintln(stdout, string(enc))
		return 0
	}
	_, _ = fmt.Fprint(stdout, vmworker.FormatStart(res))
	return 0
}

func runVMExportCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	// Support both `h2go vm export <stage-dir> [flags]` and `h2go vm export [flags] <stage-dir>`.
	var leadingStageDir string
	parseArgs := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		leadingStageDir = args[0]
		parseArgs = args[1:]
	}

	fs := flag.NewFlagSet("h2go vm export", flag.ContinueOnError)
	fs.SetOutput(stderr)
	stageDirFlag := fs.String("stage-dir", "", "Stage working directory (alternative to positional <stage-dir>)")
	repo := fs.String("repo", "", "Optional repository name override")
	branch := fs.String("branch", "", "Target git branch name (required if still on main without saved branch)")
	title := fs.String("title", "", "Conventional PR / commit title (inherited from brief/stage state when present)")
	body := fs.String("body", "", "Optional PR body text")
	briefPath := fs.String("brief", "", "Optional vm-<id>.md brief path override")
	dispatchID := fs.String("dispatch-id", "", "Optional dispatch ID override (e.g. vm-20261231-001)")
	notes := fs.String("notes", "", "Optional concise summary notes for .result.json")
	var lessons multiStringFlag
	fs.Var(&lessons, "lesson", "Repeatable lesson (`cue|lesson|evidence` or plain takeaway) recorded in .result.json")
	outDir := fs.String("out-dir", "", "Output directory for .patch/.meta.json/.result.json (default /tmp/gem-out/<stage-id>)")
	stateDir := fs.String("state-dir", vmworker.DefaultStateDir, "State directory for stage bookkeeping and ci_receipt vault")
	baseRef := fs.String("base", "", "Optional base git ref override (default saved base_sha or main)")
	goplusStd := fs.String("goplus-std", "", "Optional goplus-cmplt/std directory override for gosmt-cmplt GOWORK verification")
	strictLedger := fs.Bool("strict-ledger-fence", false, "Fail export if PLAN.md, docs/REVIEW_BACKLOG.md, or docs/REVIEW_LEDGER.md were modified")
	skipCommit := fs.Bool("skip-commit", false, "Do not auto-commit; require changes to already be committed")
	allowBinary := fs.Bool("allow-binary", false, "Allow staging untracked binary or >2 MiB files")
	noResult := fs.Bool("no-result", false, "Skip writing <stem>.result.json sidecar")
	timeoutSec := fs.Int("ci-timeout-sec", 0, "Optional CI timeout in seconds (default 1800)")
	heartbeatSec := fs.Int("heartbeat-sec", 300, "CI proof-of-life heartbeat interval in seconds (<=0 disables)")
	nextFlag := fs.Bool("next", false, "After export succeeds, automatically start the next pending Case 1 brief")
	onlyFlag := fs.String("only", "", "Optional comma-separated dispatch IDs for multi-tab lane pinning (with --next)")
	inDir := fs.String("in-dir", "", "Optional local directory containing downloaded vm-*.md briefs (with --next)")
	inNames := fs.String("in-names", "", "Optional comma-separated filenames from gdrive/gem/git/in/ (with --next)")
	outNames := fs.String("out-names", "", "Optional comma-separated filenames from gdrive/gem/git/out/ (with --next)")
	bundlesDir := fs.String("bundles-dir", vmworker.DefaultBundlesDir, "Directory containing <repo>.bundle (with --next)")
	reposRoot := fs.String("repos-root", vmworker.DefaultReposRoot, "Directory containing hydrated repo checkouts (with --next)")
	workRoot := fs.String("work-root", vmworker.DefaultWorkRoot, "Parent directory for isolated stage clones (with --next)")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(parseArgs); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	stageDir := strings.TrimSpace(*stageDirFlag)
	if stageDir == "" {
		stageDir = strings.TrimSpace(leadingStageDir)
	}
	if stageDir == "" && fs.NArg() > 0 {
		stageDir = strings.TrimSpace(fs.Arg(0))
	}
	if stageDir == "" {
		_, _ = fmt.Fprintln(stderr, "error: provide <stage-dir> (e.g. `h2go vm export /tmp/work/<stage-id> --title \"...\"`)")
		return 2
	}

	var ciTimeout time.Duration
	if *timeoutSec > 0 {
		ciTimeout = time.Duration(*timeoutSec) * time.Second
	}
	hbInterval := time.Duration(*heartbeatSec) * time.Second
	if *heartbeatSec <= 0 {
		hbInterval = -1
	}

	var eventOut io.Writer
	if !*asJSON {
		eventOut = stdout
	}

	res, err := vmworker.Export(ctx, vmworker.ExportOptions{
		StageDir:          stageDir,
		Repo:              *repo,
		Branch:            *branch,
		Title:             *title,
		Body:              *body,
		BriefPath:         *briefPath,
		DispatchID:        *dispatchID,
		Notes:             *notes,
		Lessons:           lessons,
		OutDir:            *outDir,
		StateDir:          *stateDir,
		BaseRef:           *baseRef,
		GoPlusStdDir:      *goplusStd,
		StrictLedgerFence: *strictLedger,
		SkipCommit:        *skipCommit,
		AllowBinary:       *allowBinary,
		NoResult:          *noResult,
		CITimeout:         ciTimeout,
		HeartbeatInterval: hbInterval,
		EventOut:          eventOut,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if *nextFlag {
		nextRes, nErr := vmworker.Next(ctx, vmworker.NextOptions{
			InDir:      *inDir,
			InNames:    splitCSV(*inNames),
			OutDir:     *outDir,
			OutNames:   splitCSV(*outNames),
			Only:       splitCSV(*onlyFlag),
			BundlesDir: *bundlesDir,
			ReposRoot:  *reposRoot,
			WorkRoot:   *workRoot,
			StateDir:   *stateDir,
			Out:        eventOut,
		})
		if nErr != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", nErr)
			return 1
		}
		if *asJSON {
			enc, _ := json.MarshalIndent(map[string]any{"export": res, "next": nextRes}, "", "  ")
			_, _ = fmt.Fprintln(stdout, string(enc))
			return 0
		}
		_, _ = fmt.Fprint(stdout, vmworker.FormatExport(res))
		_, _ = fmt.Fprintln(stdout, "")
		_, _ = fmt.Fprint(stdout, vmworker.FormatNext(nextRes))
		return 0
	}
	if *asJSON {
		enc, _ := json.MarshalIndent(res, "", "  ")
		_, _ = fmt.Fprintln(stdout, string(enc))
		return 0
	}
	_, _ = fmt.Fprint(stdout, vmworker.FormatExport(res))
	return 0
}

func runVMNextCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("h2go vm next", flag.ContinueOnError)
	fs.SetOutput(stderr)
	inDir := fs.String("in-dir", "", "Local directory containing downloaded vm-*.md briefs")
	inNames := fs.String("in-names", "", "Optional comma-separated filenames from gdrive/gem/git/in/")
	outDir := fs.String("out-dir", "", "Optional local outbox directory")
	outNames := fs.String("out-names", "", "Optional comma-separated filenames from gdrive/gem/git/out/")
	only := fs.String("only", "", "Optional comma-separated dispatch IDs for multi-tab lane pinning")
	bundlesDir := fs.String("bundles-dir", vmworker.DefaultBundlesDir, "Directory containing <repo>.bundle")
	reposRoot := fs.String("repos-root", vmworker.DefaultReposRoot, "Directory containing hydrated repo checkouts")
	workRoot := fs.String("work-root", vmworker.DefaultWorkRoot, "Parent directory for isolated stage clones")
	stateDir := fs.String("state-dir", vmworker.DefaultStateDir, "State directory for stage bookkeeping")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	var eventOut io.Writer
	if !*asJSON {
		eventOut = stdout
	}
	res, err := vmworker.Next(ctx, vmworker.NextOptions{
		InDir:      *inDir,
		InNames:    splitCSV(*inNames),
		OutDir:     *outDir,
		OutNames:   splitCSV(*outNames),
		Only:       splitCSV(*only),
		BundlesDir: *bundlesDir,
		ReposRoot:  *reposRoot,
		WorkRoot:   *workRoot,
		StateDir:   *stateDir,
		Out:        eventOut,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if *asJSON {
		enc, _ := json.MarshalIndent(res, "", "  ")
		_, _ = fmt.Fprintln(stdout, string(enc))
		return 0
	}
	_, _ = fmt.Fprint(stdout, vmworker.FormatNext(res))
	return 0
}

func runVMVocabCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("h2go vm vocab", flag.ContinueOnError)
	fs.SetOutput(stderr)
	reposRoot := fs.String("repos-root", vmworker.DefaultReposRoot, "Directory containing hydrated cine-domain checkout")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	term := strings.Join(fs.Args(), " ")
	out, err := vmworker.Vocab(ctx, vmworker.VocabOptions{
		Term:      term,
		ReposRoot: *reposRoot,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprint(stdout, out)
	return 0
}

func runVMImpactCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	var leadingTarget string
	parseArgs := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		leadingTarget = args[0]
		parseArgs = args[1:]
	}
	fs := flag.NewFlagSet("h2go vm impact", flag.ContinueOnError)
	fs.SetOutput(stderr)
	depth := fs.Int("depth", 2, "SpannerCG traversal depth (1..4)")
	reposRoot := fs.String("repos-root", vmworker.DefaultReposRoot, "Directory containing hydrated repo checkouts")
	graphDir := fs.String("graph-dir", vmworker.DefaultGraphDir, "Unified SQLite SpannerCG workspace directory")
	if err := fs.Parse(parseArgs); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	target := leadingTarget
	symbols := fs.Args()
	if target == "" && len(symbols) > 0 {
		target = symbols[0]
		symbols = symbols[1:]
	}
	out, err := vmworker.Impact(ctx, vmworker.ImpactOptions{
		Target:    target,
		Symbols:   symbols,
		Depth:     *depth,
		ReposRoot: *reposRoot,
		GraphDir:  *graphDir,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprint(stdout, out)
	return 0
}

func runVMPlanCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	var leadingTarget string
	parseArgs := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		leadingTarget = args[0]
		parseArgs = args[1:]
	}
	fs := flag.NewFlagSet("h2go vm plan", flag.ContinueOnError)
	fs.SetOutput(stderr)
	reposRoot := fs.String("repos-root", vmworker.DefaultReposRoot, "Directory containing hydrated repo checkouts")
	if err := fs.Parse(parseArgs); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	target := leadingTarget
	rest := fs.Args()
	if target == "" && len(rest) > 0 {
		target = rest[0]
		rest = rest[1:]
	}
	out, err := vmworker.Plan(ctx, vmworker.PlanOptions{
		Target:    target,
		Section:   strings.Join(rest, " "),
		ReposRoot: *reposRoot,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprint(stdout, out)
	return 0
}

func runVMBacklogCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	var leadingTarget string
	parseArgs := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		leadingTarget = args[0]
		parseArgs = args[1:]
	}
	fs := flag.NewFlagSet("h2go vm backlog", flag.ContinueOnError)
	fs.SetOutput(stderr)
	bodies := fs.Bool("bodies", false, "Include full item bodies")
	reposRoot := fs.String("repos-root", vmworker.DefaultReposRoot, "Directory containing hydrated repo checkouts")
	if err := fs.Parse(parseArgs); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	target := leadingTarget
	rest := fs.Args()
	if target == "" && len(rest) > 0 {
		target = rest[0]
		rest = rest[1:]
	}
	status := "deferred"
	if len(rest) > 0 {
		status = rest[0]
	}
	out, err := vmworker.Backlog(ctx, vmworker.BacklogOptions{
		Target:        target,
		Status:        status,
		IncludeBodies: *bodies,
		ReposRoot:     *reposRoot,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprint(stdout, out)
	return 0
}

func runVMAuditCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	var leadingTarget string
	parseArgs := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		leadingTarget = args[0]
		parseArgs = args[1:]
	}
	fs := flag.NewFlagSet("h2go vm audit", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseRef := fs.String("base", "main", "Base git ref to diff against")
	mode := fs.String("mode", "blocking", "Static audit mode: blocking or advisory")
	reposRoot := fs.String("repos-root", vmworker.DefaultReposRoot, "Directory containing hydrated repo checkouts")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(parseArgs); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	target := leadingTarget
	if target == "" && fs.NArg() > 0 {
		target = fs.Arg(0)
	}
	res, summary, err := vmworker.Audit(ctx, vmworker.AuditOptions{
		Target:    target,
		BaseRef:   *baseRef,
		Mode:      *mode,
		ReposRoot: *reposRoot,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if *asJSON {
		enc, _ := json.MarshalIndent(res, "", "  ")
		_, _ = fmt.Fprintln(stdout, string(enc))
		return 0
	}
	_, _ = fmt.Fprint(stdout, summary)
	return 0
}

func splitCSV(raw string) []string {
	var out []string
	for part := range strings.SplitSeq(raw, ",") {
		if t := strings.TrimSpace(part); t != "" {
			out = append(out, t)
		}
	}
	return out
}
