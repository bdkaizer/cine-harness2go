// Command h2go is the pure-Go Harness² CLI for Go software engineering:
//   - `pack`:   create verified standalone git bundles (and optional task manifest entries)
//   - `run`:    run recursive harness refinement (`Propose–Probe–Compose`) over bundled Go tasks
//   - `judge`:  score selected patches post-hoc via `go test -json [-race]` / `go vet` / `golangci-lint`
//   - `report`: render score and pick-provenance summaries from `judged.json`
//   - `work`:   run single or parallel daily-driver Go issue workers sharing a domain library
//   - `check`:  verify `agy`, `git`, `go`, base harness, and manifest bundles
//   - `_fence`: internal pure-Go PreToolUse tool-fence handler
//   - `_mcp-cine`: internal cine-mcp stdio server (plan/backlog ledgers, summarised CI, domain glossary)
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/bench"
	"github.com/bdkaizer/cine-harness2go/internal/bench/godev"
	"github.com/bdkaizer/cine-harness2go/internal/config"
	"github.com/bdkaizer/cine-harness2go/internal/core/judge"
	"github.com/bdkaizer/cine-harness2go/internal/core/library"
	"github.com/bdkaizer/cine-harness2go/internal/core/proposer"
	"github.com/bdkaizer/cine-harness2go/internal/core/report"
	"github.com/bdkaizer/cine-harness2go/internal/core/schedule"
	"github.com/bdkaizer/cine-harness2go/internal/core/spec"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
	"github.com/bdkaizer/cine-harness2go/internal/fence"
	"github.com/bdkaizer/cine-harness2go/internal/fsx"
	"github.com/bdkaizer/cine-harness2go/internal/quota"
	"github.com/bdkaizer/cine-harness2go/internal/substrate/agy"
	"github.com/bdkaizer/cine-harness2go/internal/syncx"
)

func main() {
	// Fast path for internal PreToolUse tool-fence handler (avoid .env/signal overhead).
	if len(os.Args) >= 3 && os.Args[1] == "_fence" {
		os.Exit(fence.RunFenceCLI(os.Args[2], os.Stdin, os.Stdout))
	}

	_ = config.LoadDotEnv(".env")

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	code := dispatch(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	os.Exit(code)
}

func dispatch(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		printUsage(stdout)
		return 0
	}
	if args[0] == "help" {
		return runHelpCmd(ctx, args[1:], stdin, stdout, stderr)
	}

	switch args[0] {
	case "_fence":
		if len(args) < 2 {
			_, _ = fmt.Fprintln(stderr, "h2go _fence: policy path required")
			return 2
		}
		return fence.RunFenceCLI(args[1], stdin, stdout)
	case "_mcp-cine":
		return runMCPCineCmd(ctx, args[1:], stdin, stdout, stderr)
	case "_mcp-spannercg":
		if len(args) < 3 {
			_, _ = fmt.Fprintln(stderr, "h2go _mcp-spannercg: <maxFiles> <spannercgBin> [sqliteProjectPath] required")
			return 2
		}
		maxFiles, pErr := strconv.Atoi(args[1])
		if pErr != nil {
			maxFiles = 2
		}
		sqliteProjectPath := ""
		if len(args) >= 4 {
			sqliteProjectPath = args[3]
		}
		return agy.RunSpannerCGMCPProxy(maxFiles, args[2], sqliteProjectPath, stdin, stdout, stderr)
	case "pack":
		return runPackCmd(ctx, args[1:], stdout, stderr)
	case "run", "run-sweep":
		return runSweepCmd(ctx, args[1:], stdout, stderr)
	case "judge":
		return runJudgeCmd(ctx, args[1:], stdout, stderr)
	case "report":
		return runReportCmd(ctx, args[1:], stdout, stderr)
	case "work":
		return runWorkCmd(ctx, args[1:], stdout, stderr)
	case "check":
		return runCheckCmd(ctx, args[1:], stdout, stderr)
	case "config":
		return runConfigCmd(ctx, args[1:], stdout, stderr)
	case "eval":
		return runEvalCmd(ctx, args[1:], stdout, stderr)
	case "promote":
		return runPromoteCmd(ctx, args[1:], stdout, stderr)
	case "pipeline":
		return runPipelineCmd(ctx, args[1:], stdout, stderr)
	case "integrate":
		return runIntegrateCmd(ctx, args[1:], stdout, stderr)
	case "pack-workspace":
		return runPackWorkspaceCmd(ctx, args[1:], stdout, stderr)
	case "db":
		return runDBCmd(ctx, args[1:], stdout, stderr)
	case "gemvm":
		return runGemVMCmd(ctx, args[1:], stdout, stderr)
	case "vm":
		return runVMCmd(ctx, args[1:], stdout, stderr)
	case "gdrive", "drive":
		return runGDriveCmd(ctx, args[1:], stdout, stderr)
	case "land":
		return runLandCmd(ctx, args[1:], stdout, stderr)
	case "node":
		return runNodeCmd(ctx, args[1:], stdout, stderr)
	case "approve":
		return runApproveCmd(args[1:], stdout, stderr)
	case "mainline":
		return runMainlineCmd(ctx, args[1:], stdout, stderr)
	case "crosscheck":
		return runCrossCheckCmd(ctx, args[1:], stdout, stderr)
	case "web":
		return runWebCmd(ctx, args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "h2go: unknown subcommand %q\n\n", args[0])
		printUsage(stderr)
		return 2
	}
}

func printUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: h2go <command> [flags]")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Commands:")
	_, _ = fmt.Fprintln(w, "  pack      Create a verified standalone git bundle (and optional manifest task)")
	_, _ = fmt.Fprintln(w, "  run       Run a recursive harness refinement sweep over bundled Go tasks")
	_, _ = fmt.Fprintln(w, "  judge     Score selected patches (or --bases) post-hoc into judged.json")
	_, _ = fmt.Fprintln(w, "  report    Render score and pick-provenance report from judged.json")
	_, _ = fmt.Fprintln(w, "  work      Run single or parallel Go coding workers sharing a domain library")
	_, _ = fmt.Fprintln(w, "  check     Verify agy CLI, base harness, and manifest bundle readiness")
	_, _ = fmt.Fprintln(w, "  config    Initialize, install, validate, inspect, or emit schema for charness.json")
	_, _ = fmt.Fprintln(w, "  eval      Inspect runs, compare runs/batches, and extract library lessons")
	_, _ = fmt.Fprintln(w, "  promote   Filter, stage, validate, apply, or rollback lesson promotions")
	_, _ = fmt.Fprintln(w, "  pipeline        Run end-to-end check -> run/work -> judge -> eval -> promote -> integrate -> pack-workspace")
	_, _ = fmt.Fprintln(w, "  integrate       Merge verified work-batch branches onto one integration branch and run scripts/ci.sh")
	_, _ = fmt.Fprintln(w, "  pack-workspace  Run gem-pack (bundles + SCIP) and refresh local SQLite SpannerCG graph")
	_, _ = fmt.Fprintln(w, "  db              Manage SQLite source-of-truth DB (migrate, status, backup, restore, lessons)")
	_, _ = fmt.Fprintln(w, "  gemvm           Gram-side host orchestration: pack briefs, ingest/verify, land, status, integrate Gemini VM runs")
	_, _ = fmt.Fprintln(w, "  vm              Inside-GemVM worker lifecycle (`h2go-vm`): status, start isolated stage, single-command export (alias: pack)")
	_, _ = fmt.Fprintln(w, "  gdrive          Own & sync Workflow v3 Google Drive assets, bundles, SCIP, patches, and SQLite graph (land|status|sync|pack|export|apply|graph-sync)")
	_, _ = fmt.Fprintln(w, "  land            Smart Workflow v3 land (routes GemVM dispatches to `gemvm land` and Gram patches to `gdrive land`)")
	_, _ = fmt.Fprintln(w, "  node            Remote work sessions: post/plan/run/cancel tasks via a mailbox, ingest ATIF journals")
	_, _ = fmt.Fprintln(w, "  approve         Grant, list, or reject out-of-band Tier 2 human approvals for cine-mcp")
	_, _ = fmt.Fprintln(w, "  mainline        Mainline pilot (cine-tools): discover ledger tasks, pre-flight, broker dispatch, and merge-gated lesson reconcile")
	_, _ = fmt.Fprintln(w, "  crosscheck      Track multi-pass review cross-checks (token/time ROI & h2go verification gap telemetry)")
	_, _ = fmt.Fprintln(w, "  web             Launch local web UI for config, jobs, eval comparison, and promotion")
	_, _ = fmt.Fprintln(w, "  help            Show command list (`h2go help`) or parameter details (`h2go help <command> [subcommand]`)")
}

// cellFlags holds shared manifest/substrate/model flags across `run`, `judge`, `report`, and `check`.
type cellFlags struct {
	configPath    string
	suite         string
	manifest      string
	baseHarness   string
	runsDir       string
	agyBin        string
	agySandbox    bool
	spannerCG     bool
	gopls         bool
	proposerModel string
	selectorModel string
	solverModel   string
	judgeModel    string
}

func bindCellFlags(fs *flag.FlagSet, rt config.Runtime) *cellFlags {
	cf := &cellFlags{}
	fs.StringVar(&cf.configPath, "config", "", "Path to charness.json project/run config (auto-discovers ./charness.json or ~/cine/.config/charness.json)")
	fs.StringVar(&cf.suite, "suite", "", "Named suite from charness.json (populates manifest, base-harness, defaults)")
	fs.StringVar(&cf.manifest, "manifest", "", "Path to godev tasks JSON manifest")
	fs.StringVar(&cf.baseHarness, "base-harness", "", "Optional override path to starting AGY harness tree")
	fs.StringVar(&cf.runsDir, "runs-dir", rt.RunsDir, "Root directory for runs, audit, and libraries")
	fs.StringVar(&cf.agyBin, "agy-bin", rt.AgyBin, "Path to Antigravity CLI binary")
	fs.BoolVar(&cf.agySandbox, "agy-sandbox", rt.AgySandbox, "Enable Linux mount-namespace --sandbox on agy rollouts")
	fs.BoolVar(&cf.spannerCG, "spannercg", rt.SpannerCGEnabled, "Inject warm SpannerCG MCP server into solver rollouts (off by default to prevent replay leakage)")
	fs.BoolVar(&cf.gopls, "gopls", rt.GoplsEnabled, "Inject workspace-scoped local gopls MCP server into solver rollouts")
	fs.StringVar(&cf.proposerModel, "proposer-model", rt.ProposerModel, "Model ID for harness proposer sessions")
	fs.StringVar(&cf.selectorModel, "selector-model", rt.SelectorModel, "Model ID for blind selector and reflection sessions")
	fs.StringVar(&cf.solverModel, "solver-model", rt.SolverModel, "Model ID for agy solver rollouts")
	fs.StringVar(&cf.judgeModel, "judge-model", rt.JudgeModel, "Judge label recorded in namespace config.json")
	return cf
}

type openedCell struct {
	adapter *godev.Adapter
	agySub  *agy.Substrate
	quota   *quota.Monitor
	sem     *syncx.Weighted
}

func bindModesFlag(fs *flag.FlagSet, usage string) *string {
	val := "parallel"
	fs.StringVar(&val, "modes", "parallel", usage)
	fs.StringVar(&val, "mode", "parallel", "Alias for --modes")
	return &val
}

func openGoDevCell(cf *cellFlags, rt config.Runtime, requireLiveAuth bool) (*openedCell, error) {
	if strings.TrimSpace(cf.manifest) == "" {
		return nil, errors.New("--manifest is required (path to godev tasks.json)")
	}
	sem := syncx.NewWeighted(int64(max(1, rt.MaxConcurrency)))
	oauthPath := defaultOAuthTokenPath()

	var qMon *quota.Monitor
	var onSession func(context.Context) error
	if requireLiveAuth {
		qMon = quota.NewMonitor(quota.MonitorOptions{
			AgyBin: cf.agyBin,
			Models: []string{cf.solverModel, cf.proposerModel, cf.selectorModel},
		})
		onSession = qMon.OnSession
	}

	agySub := agy.New(agy.Options{
		AgyBin:            cf.agyBin,
		SolverModel:       cf.solverModel,
		RequiredModels:    []string{cf.proposerModel, cf.selectorModel},
		OAuthTokenPath:    oauthPath,
		RequireOAuth:      requireLiveAuth,
		Sandbox:           cf.agySandbox,
		EnforceModelMatch: requireLiveAuth,
		SpannerCG: agy.SpannerCGOptions{
			Enabled:     cf.spannerCG,
			Backend:     rt.SpannerCGBackend,
			Endpoint:    rt.SpannerCGEndpoint,
			ProjectPath: rt.SpannerCGProjectPath,
			Bin:         rt.SpannerCGBin,
			MaxFiles:    rt.SpannerCGMaxFiles,
		},
		Gopls: agy.GoplsOptions{
			Enabled:  cf.gopls,
			Optional: !requireLiveAuth,
			Bin:      rt.GoplsBin,
		},
		Sem:       sem,
		OnSession: onSession,
	})

	ad, err := godev.NewAdapterFromManifest(cf.manifest, cf.runsDir, cf.baseHarness, agySub)
	if err != nil {
		return nil, err
	}
	return &openedCell{
		adapter: ad,
		agySub:  agySub,
		quota:   qMon,
		sem:     sem,
	}, nil
}

func runPackCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("h2go pack", flag.ContinueOnError)
	fs.SetOutput(stderr)

	repoDir := fs.String("repo", ".", "Path to local git repository")
	baseRef := fs.String("ref", "HEAD", "Git commit/branch/tag to bundle")
	includeDirty := fs.Bool("dirty", false, "Include uncommitted local changes via git stash create")
	outBundle := fs.String("out", "", "Output standalone .bundle file path (required)")
	manifestPath := fs.String("manifest", "", "Optional tasks.json manifest to create or append to")
	taskID := fs.String("id", "", "Task ID when updating --manifest")
	domain := fs.String("domain", "general", "Task domain when updating --manifest")
	prompt := fs.String("prompt", "", "Task prompt text when updating --manifest")
	promptFile := fs.String("prompt-file", "", "Task prompt file path when updating --manifest")
	testPatch := fs.String("test-patch", "", "Optional judge-only hidden test patch path")
	testFiles := fs.String("test-files", "", "Optional comma-separated judge-only hidden *_test.go files")
	runVet := fs.Bool("vet", true, "Run go vet during post-hoc judging")
	runLint := fs.Bool("lint", false, "Run golangci-lint during post-hoc judging")
	runCI := fs.Bool("ci", true, "Run GOWORK=off BASH_ENV= bash scripts/ci.sh during judging when present")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if strings.TrimSpace(*outBundle) == "" {
		_, _ = fmt.Fprintln(stderr, "error: --out <path.bundle> is required")
		return 2
	}

	sha, err := agy.PackBundle(ctx, agy.PackBundleOptions{
		RepoDir:      *repoDir,
		BaseRef:      *baseRef,
		IncludeDirty: *includeDirty,
	}, *outBundle)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	absOut, _ := filepath.Abs(*outBundle)
	_, _ = fmt.Fprintf(stdout, "Packed standalone bundle: %s (commit %s)\n", absOut, sha)

	if strings.TrimSpace(*manifestPath) != "" {
		if strings.TrimSpace(*taskID) == "" {
			_, _ = fmt.Fprintln(stderr, "error: --id is required when --manifest is provided")
			return 2
		}
		if strings.TrimSpace(*prompt) == "" && strings.TrimSpace(*promptFile) == "" {
			_, _ = fmt.Fprintln(stderr, "error: --prompt or --prompt-file is required when --manifest is provided")
			return 2
		}
		var m godev.Manifest
		if raw, rErr := os.ReadFile(*manifestPath); rErr == nil {
			if uErr := json.Unmarshal(raw, &m); uErr != nil {
				_, _ = fmt.Fprintf(stderr, "error: parse existing manifest %s: %v\n", *manifestPath, uErr)
				return 1
			}
		}
		if m.Name == "" {
			m.Name = "godev"
		}
		raceTrue := true
		newTask := godev.TaskSpec{
			ID:         strings.TrimSpace(*taskID),
			Domain:     strings.TrimSpace(*domain),
			Bundle:     absOut,
			Prompt:     strings.TrimSpace(*prompt),
			PromptFile: strings.TrimSpace(*promptFile),
			Verify: godev.VerifySpec{
				TestPatch:   strings.TrimSpace(*testPatch),
				TestFiles:   parseCSV(*testFiles),
				Race:        &raceTrue,
				RunVet:      *runVet,
				RunLint:     *runLint,
				RunCIScript: *runCI,
			},
		}
		replaced := false
		for i := range m.Tasks {
			if m.Tasks[i].ID == newTask.ID {
				m.Tasks[i] = newTask
				replaced = true
				break
			}
		}
		if !replaced {
			m.Tasks = append(m.Tasks, newTask)
		}
		if err := godev.SaveManifest(*manifestPath, m); err != nil {
			_, _ = fmt.Fprintf(stderr, "error: save manifest %s: %v\n", *manifestPath, err)
			return 1
		}
		_, _ = fmt.Fprintf(stdout, "Updated manifest: %s (task %s, domain %s)\n", *manifestPath, newTask.ID, newTask.Domain)
	}
	return 0
}

func runSweepCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	cwd, _ := os.Getwd()
	rt, err := config.FromEnv(cwd)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	fs := flag.NewFlagSet("h2go run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cf := bindCellFlags(fs, rt)

	k := fs.Int("k", 1, "Scale k: R=4k rollouts, P=3k improver sessions per task")
	seedStr := fs.String("seed", "", "Optional integer stream-order seed")
	tag := fs.String("tag", "", "Optional namespace tag")
	modesRaw := bindModesFlag(fs, "Comma-separated modes: parallel, sequential, or both")
	split := fs.String("split", "all", "Dataset split: all | train | test")
	workers := fs.Int("workers", 1, "Domains to run concurrently")
	onlyDomains := fs.String("only-domains", "", "Comma list restricting the sweep to these domains")
	onlyTasks := fs.String("only-tasks", "", "Comma list restricting the sweep to these task IDs")
	maxTasks := fs.Int("max-tasks", 0, "Per-domain cap on the stream (0 = all)")
	dryRun := fs.Bool("dry-run", false, "Print stream order, namespaces, and token estimate, then exit")
	offline := fs.Bool("offline", false, "Skip live agy preflight checks (for mock/local testing)")
	useSchema := fs.Bool("json-schema", false, "Enforce --json-schema on agy selection calls")

	if pErr := fs.Parse(args); pErr != nil {
		if errors.Is(pErr, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	visited := visitedFlags(fs)
	projCfg, baseDir, _, cfgErr := loadCLIProjectConfig(cf.configPath)
	if cfgErr != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", cfgErr)
		return 1
	}
	var suiteCfg *config.SuiteConfig
	rt, suiteCfg, err = applyCellConfig(cf, visited, projCfg, baseDir)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if suiteCfg != nil {
		if !visited["k"] && suiteCfg.K > 0 {
			*k = suiteCfg.K
		}
		if !visited["modes"] && !visited["mode"] && len(suiteCfg.Modes) > 0 {
			*modesRaw = strings.Join(suiteCfg.Modes, ",")
		}
		if !visited["workers"] && suiteCfg.Workers > 0 {
			*workers = suiteCfg.Workers
		}
		if !visited["tag"] && suiteCfg.Tag != "" {
			*tag = suiteCfg.Tag
		}
		if !visited["split"] && suiteCfg.Split != "" {
			*split = suiteCfg.Split
		}
		if !visited["only-domains"] && len(suiteCfg.OnlyDomains) > 0 {
			*onlyDomains = strings.Join(suiteCfg.OnlyDomains, ",")
		}
		if !visited["only-tasks"] && len(suiteCfg.OnlyTasks) > 0 {
			*onlyTasks = strings.Join(suiteCfg.OnlyTasks, ",")
		}
		if !visited["max-tasks"] && suiteCfg.MaxTasks > 0 {
			*maxTasks = suiteCfg.MaxTasks
		}
	}
	if *k < 1 || *workers < 1 {
		_, _ = fmt.Fprintln(stderr, "error: --k and --workers must be positive")
		return 2
	}
	seedPtr, err := parseOptionalInt(*seedStr)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: --seed: %v\n", err)
		return 2
	}
	modes, err := parseModesFlag(*modesRaw)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}
	if err := schedule.ValidateTag(*tag); err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}

	cell, err := openGoDevCell(cf, rt, !*offline && !*dryRun)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	domFilter := parseCSV(*onlyDomains)
	taskFilter := parseCSV(*onlyTasks)
	stream, err := schedule.TaskStream(cell.adapter, schedule.StreamOptions{
		Split:       *split,
		Seed:        seedPtr,
		OnlyDomains: domFilter,
		OnlyTasks:   taskFilter,
		MaxTasks:    *maxTasks,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	runsRoot := runsRootFor(cell.adapter, cf)
	libRoot := libraryRootFor(cell.adapter, cf, *k, seedPtr, *tag)
	sumNS, err := summaryNamespace(cell.adapter, *k, seedPtr, *tag)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	auditRoot := filepath.Join(runsRoot, "_audit", sumNS)

	if *dryRun {
		return printDryRun(stdout, cell.adapter, stream, modes, *split, *k, *workers, *maxTasks, seedPtr, *tag, runsRoot, libRoot, sumNS, auditRoot)
	}

	if !*offline {
		if err := cell.agySub.Preflight(ctx); err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
	}

	if err := checkOrWriteIdentity(filepath.Join(runsRoot, sumNS), cf, *split, stream, *maxTasks, domFilter, seedPtr); err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	oauthPath := defaultOAuthTokenPath()
	requireOAuth := !*offline
	var onSession func(context.Context) error
	if cell.quota != nil {
		onSession = cell.quota.OnSession
	}
	propCh, err := proposer.NewAgyChannel(proposer.AgyOptions{
		Spec:              spec.ChannelSpec{Kind: "agy", Model: cf.proposerModel, Effort: "high", Timeout: 3600},
		AuditDir:          auditRoot,
		AgyBin:            cf.agyBin,
		OAuthTokenPath:    oauthPath,
		RequireOAuth:      requireOAuth,
		Sandbox:           cf.agySandbox,
		EnforceModelMatch: !*offline,
		Sem:               cell.sem,
		OnSession:         onSession,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	var selCh proposer.Channel = propCh
	if cf.selectorModel != "" && cf.selectorModel != cf.proposerModel {
		selCh, err = proposer.NewAgyChannel(proposer.AgyOptions{
			Spec:              spec.ChannelSpec{Kind: "agy", Model: cf.selectorModel, Effort: "high", Timeout: 3600},
			AuditDir:          filepath.Join(auditRoot, "selector"),
			AgyBin:            cf.agyBin,
			OAuthTokenPath:    oauthPath,
			RequireOAuth:      requireOAuth,
			Sandbox:           cf.agySandbox,
			EnforceModelMatch: !*offline,
			Sem:               cell.sem,
			OnSession:         onSession,
		})
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
	}

	var quotaCheck func(context.Context) error
	if cell.quota != nil {
		quotaCheck = cell.quota.Check
	}

	_, _ = fmt.Fprintf(stdout, "sweep %s: %d domain(s) in parallel, tasks within a domain in stream order\n", sumNS, *workers)
	rep, err := schedule.RunSweep(ctx, *k, schedule.SweepOptions{
		Adapter:        cell.adapter,
		Prop:           propCh,
		SelectorProp:   selCh,
		RunsRoot:       runsRoot,
		LibraryRoot:    libRoot,
		Split:          *split,
		Modes:          modes,
		Seed:           seedPtr,
		Tag:            *tag,
		DomainParallel: *workers,
		OnlyDomains:    domFilter,
		OnlyTasks:      taskFilter,
		MaxTasks:       *maxTasks,
		PoolPolicy:     "finals",
		UseJSONSchema:  *useSchema,
		QuotaCheck:     quotaCheck,
		Progress:       stderr,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	stamp := time.Now().UTC().Format("20060102T150405Z")
	recPath := filepath.Join(runsRoot, "_sweeps", fmt.Sprintf("%s-%s.json", sumNS, stamp))
	if enc, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = fsx.AtomicWrite(recPath, append(enc, '\n'), 0o644)
	}

	if len(rep.Domains) == 0 {
		_, _ = fmt.Fprintf(stdout, "\nsweep %s: zero tasks scheduled; refusing to report success\nrecord: %s\n", sumNS, recPath)
		return 1
	}
	var done, failed int
	var deadDomainErr string
	quotaStopped := false
	for _, d := range rep.Domains {
		done += d.Done
		failed += d.Failed
		if d.QuotaStopped {
			quotaStopped = true
		} else if d.Error != "" && deadDomainErr == "" {
			deadDomainErr = fmt.Sprintf("domain %s failed: %s", d.Domain, d.Error)
		}
	}
	if quotaStopped {
		_, _ = fmt.Fprintf(stdout, "\nsweep %s: partial stop on weekly quota guardrail (%d tasks ok, %d failed)\nrecord: %s\n", sumNS, done, failed, recPath)
		return 2
	}
	_, _ = fmt.Fprintf(stdout, "\nsweep %s: %d tasks ok, %d failed\nrecord: %s\n", sumNS, done, failed, recPath)
	syncRunDirToStore(ctx, filepath.Join(rt.RunsDir, "adapt", sumNS), sumNS)
	if deadDomainErr != "" {
		_, _ = fmt.Fprintf(stderr, "error: %s\n", deadDomainErr)
		return 1
	}
	if failed > 0 {
		return 2
	}
	return 0
}

func runJudgeCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	cwd, _ := os.Getwd()
	rt, err := config.FromEnv(cwd)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	fs := flag.NewFlagSet("h2go judge", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cf := bindCellFlags(fs, rt)
	k := fs.Int("k", 1, "Scale k of the sweep to judge")
	seedStr := fs.String("seed", "", "Optional stream-order seed of the sweep")
	tag := fs.String("tag", "", "Optional namespace tag of the sweep")
	modesRaw := bindModesFlag(fs, "Modes to judge: parallel, sequential, or both")
	bases := fs.Bool("bases", false, "Score reference base executions into base_judged.json")
	workDirFlag := fs.String("work-dir", "", "Optional work batch directory (runs/work-*) to re-judge post-hoc into judged.json")
	staticAudit := fs.Bool("static-audit", true, "Run Layer 2 deterministic Go AST anti-pattern checks")
	staticAuditMode := fs.String("static-audit-mode", "", "Layer 2 static audit mode: advisory | blocking (defaults to config verify.static_audit_mode)")
	llmJudge := fs.Bool("llm-judge", false, "Enable Layer 3 adversarial 4-axis LLM rubric judge using --judge-model")
	failFirstJudge := fs.Bool("fail-first-judge", false, "Enable Layer 3 fail-first adversarial -race test judge (implies --llm-judge)")
	llmJudgeGate := fs.String("llm-judge-gate", "", "Layer 3 gate mode: advisory | fail_first_blocking | all_blocking")
	offline := fs.Bool("offline", false, "Skip live OAuth check for LLM judge (testing)")

	if pErr := fs.Parse(args); pErr != nil {
		if errors.Is(pErr, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	visited := visitedFlags(fs)
	projCfg, baseDir, _, cfgErr := loadCLIProjectConfig(cf.configPath)
	if cfgErr != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", cfgErr)
		return 1
	}
	var suiteCfg *config.SuiteConfig
	rt, suiteCfg, err = applyCellConfig(cf, visited, projCfg, baseDir)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if suiteCfg != nil {
		if !visited["k"] && suiteCfg.K > 0 {
			*k = suiteCfg.K
		}
		if !visited["modes"] && !visited["mode"] && len(suiteCfg.Modes) > 0 {
			*modesRaw = strings.Join(suiteCfg.Modes, ",")
		}
		if !visited["tag"] && suiteCfg.Tag != "" {
			*tag = suiteCfg.Tag
		}
		if !visited["llm-judge"] && suiteCfg.LLMJudge != nil {
			*llmJudge = *suiteCfg.LLMJudge
		}
		if !visited["fail-first-judge"] && suiteCfg.FailFirstJudge != nil {
			*failFirstJudge = *suiteCfg.FailFirstJudge
		}
	}
	if !visited["static-audit"] {
		*staticAudit = projCfg.Verify.StaticAuditEnabled()
	}
	effStaticMode := strings.TrimSpace(*staticAuditMode)
	if effStaticMode == "" {
		effStaticMode = projCfg.Verify.StaticAuditMode
	}
	if effStaticMode == "" {
		effStaticMode = godev.StaticAuditModeAdvisory
	}
	if !visited["llm-judge"] && !*llmJudge && projCfg.Verify.LLMJudge {
		*llmJudge = true
	}
	if !visited["fail-first-judge"] && !*failFirstJudge && projCfg.Verify.FailFirstJudge {
		*failFirstJudge = true
	}
	if *failFirstJudge {
		*llmJudge = true
	}
	effLLMGate := strings.TrimSpace(*llmJudgeGate)
	if effLLMGate == "" {
		effLLMGate = projCfg.Verify.LLMJudgeGate
	}
	if effLLMGate == "" {
		effLLMGate = godev.LLMJudgeGateFailFirstBlocking
	}
	judgeModel := strings.TrimSpace(cf.judgeModel)
	if judgeModel == "" {
		judgeModel = config.DefaultJudgeModel
	}

	buildLLMOpts := func(auditRoot string) (*godev.LLMJudgeOptions, error) {
		if !*llmJudge {
			return nil, nil
		}
		sem := syncx.NewWeighted(int64(max(1, rt.MaxConcurrency)))
		var onSession func(context.Context) error
		if !*offline {
			qMon := quota.NewMonitor(quota.MonitorOptions{AgyBin: cf.agyBin, Models: []string{judgeModel}})
			onSession = qMon.OnSession
		}
		ch, cErr := proposer.NewAgyChannel(proposer.AgyOptions{
			Spec:              spec.ChannelSpec{Kind: "agy", Model: judgeModel, Effort: "medium", Timeout: max(120, projCfg.Verify.LLMJudgeTimeoutSec)},
			AuditDir:          filepath.Join(auditRoot, "_judge_audit"),
			AgyBin:            cf.agyBin,
			OAuthTokenPath:    defaultOAuthTokenPath(),
			RequireOAuth:      !*offline,
			Sandbox:           cf.agySandbox,
			EnforceModelMatch: !*offline,
			Sem:               sem,
			OnSession:         onSession,
		})
		if cErr != nil {
			return nil, cErr
		}
		return &godev.LLMJudgeOptions{
			Channel:             ch,
			Model:               judgeModel,
			FailFirst:           *failFirstJudge,
			MaxAdversarialTests: projCfg.Verify.MaxAdversarialTest,
			TimeoutSec:          projCfg.Verify.LLMJudgeTimeoutSec,
			GoProxyOff:          projCfg.Runtime.GoProxyOff,
			Gate:                effLLMGate,
		}, nil
	}

	if strings.TrimSpace(*workDirFlag) != "" {
		llmOpts, lErr := buildLLMOpts(*workDirFlag)
		if lErr != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", lErr)
			return 1
		}
		return judgeWorkBatchDir(ctx, *workDirFlag, cf, projCfg, rt, *staticAudit, effStaticMode, llmOpts, stdout, stderr)
	}
	seedPtr, err := parseOptionalInt(*seedStr)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: --seed: %v\n", err)
		return 2
	}
	modes, err := parseModesFlag(*modesRaw)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}

	cell, err := openGoDevCell(cf, rt, false)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	runsRoot := runsRootFor(cell.adapter, cf)
	sumNS, err := summaryNamespace(cell.adapter, *k, seedPtr, *tag)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	nsDir := filepath.Join(runsRoot, sumNS)

	if idBytes, rErr := os.ReadFile(filepath.Join(nsDir, "config.json")); rErr == nil {
		var idDoc map[string]any
		if json.Unmarshal(idBytes, &idDoc) == nil {
			recJudge, _ := idDoc["judge"].(string)
			if !*llmJudge && recJudge != "" && cf.judgeModel != "" && recJudge != cf.judgeModel {
				_, _ = fmt.Fprintln(stderr, "Judge configuration changed for this experiment; choose a new HARNESS2_RUNS_DIR")
				return 1
			}
		}
	}
	cell.adapter.SetStaticAuditPolicy(*staticAudit, effStaticMode)
	if llmOpts, lErr := buildLLMOpts(nsDir); lErr != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", lErr)
		return 1
	} else if llmOpts != nil {
		cell.adapter.SetLLMJudge(llmOpts)
	}
	if info, stErr := os.Stat(nsDir); stErr != nil || !info.IsDir() {
		_, _ = fmt.Fprintf(stderr, "nothing to judge: %s does not exist\n", nsDir)
		return 1
	}

	if *bases {
		code, bErr := judge.Bases(ctx, cell.adapter, nsDir, stdout)
		if bErr != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", bErr)
			return 1
		}
		return code
	}

	sels, err := judge.CollectSelections(nsDir, modes)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if len(sels) == 0 {
		_, _ = fmt.Fprintf(stderr, "nothing to judge: no selections for modes %v under %s\n", modes, nsDir)
		return 1
	}

	_, _ = fmt.Fprintf(stdout, "judging %d selection(s) under %s ...\n", len(sels), sumNS)
	rows := judge.Selections(ctx, cell.adapter, sels, judge.DefaultParallel)

	outPath := filepath.Join(nsDir, "judged.json")
	oldRows, err := judge.LoadRows(outPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	merged := judge.Merge(oldRows, rows)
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
	_, _ = fmt.Fprintf(stdout, "judged.json: %d row(s), %d graded, %d ungraded (judge failure or no pick — NOT zeros)\nwrote %s\n",
		len(merged), graded, len(merged)-graded, outPath)
	syncRunDirToStore(ctx, nsDir, sumNS)

	allNewGraded := len(rows) > 0
	for _, r := range rows {
		if !r.Graded() {
			allNewGraded = false
			break
		}
	}
	if allNewGraded {
		return 0
	}
	return 2
}

func runReportCmd(_ context.Context, args []string, stdout, stderr io.Writer) int {
	cwd, _ := os.Getwd()
	rt, err := config.FromEnv(cwd)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	fs := flag.NewFlagSet("h2go report", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cf := bindCellFlags(fs, rt)
	kList := fs.String("k", "1", "Comma list of scales to report, e.g. 1,2,3")
	seedStr := fs.String("seed", "", "Optional stream-order seed of the sweep")
	tag := fs.String("tag", "", "Optional namespace tag")
	modesRaw := bindModesFlag(fs, "Modes to report: parallel, sequential, or both")

	if pErr := fs.Parse(args); pErr != nil {
		if errors.Is(pErr, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	visited := visitedFlags(fs)
	projCfg, baseDir, _, cfgErr := loadCLIProjectConfig(cf.configPath)
	if cfgErr != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", cfgErr)
		return 1
	}
	var suiteCfg *config.SuiteConfig
	rt, suiteCfg, err = applyCellConfig(cf, visited, projCfg, baseDir)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if suiteCfg != nil {
		if !visited["k"] && suiteCfg.K > 0 {
			*kList = strconv.Itoa(suiteCfg.K)
		}
		if !visited["modes"] && !visited["mode"] && len(suiteCfg.Modes) > 0 {
			*modesRaw = strings.Join(suiteCfg.Modes, ",")
		}
		if !visited["tag"] && suiteCfg.Tag != "" {
			*tag = suiteCfg.Tag
		}
	}
	ks, err := parseIntCSV(*kList)
	if err != nil || len(ks) == 0 {
		_, _ = fmt.Fprintf(stderr, "error: --k takes a comma list of positive ints, got %q\n", *kList)
		return 2
	}
	seedPtr, err := parseOptionalInt(*seedStr)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: --seed: %v\n", err)
		return 2
	}
	modes, err := parseModesFlag(*modesRaw)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}

	cell, err := openGoDevCell(cf, rt, false)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	runsRoot := runsRootFor(cell.adapter, cf)
	modeSet := make(map[string]struct{}, len(modes))
	for _, m := range modes {
		modeSet[m] = struct{}{}
	}

	var allRows []judge.Scored
	fellBack := make(map[report.ModeKey]int)
	usd := make(map[report.ModeKey]float64)

	for _, k := range ks {
		sumNS, nsErr := summaryNamespace(cell.adapter, k, seedPtr, *tag)
		if nsErr != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", nsErr)
			return 1
		}
		nsDir := filepath.Join(runsRoot, sumNS)
		judgedPath := filepath.Join(nsDir, "judged.json")
		got, lErr := judge.LoadRows(judgedPath)
		if lErr != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", lErr)
			return 1
		}
		if len(got) == 0 {
			_, _ = fmt.Fprintf(stdout, "  ! no judged rows at %s — run `h2go judge` for k=%d first\n", judgedPath, k)
			continue
		}
		for _, r := range got {
			if _, ok := modeSet[r.Mode]; ok {
				allRows = append(allRows, r)
			}
		}
		fb, sp := report.SpendAndFallbacks(nsDir, modes, k)
		for key, v := range fb {
			fellBack[key] = v
		}
		for key, v := range sp {
			usd[key] = v
		}
	}

	if len(allRows) == 0 {
		_, _ = fmt.Fprintln(stderr, "nothing to report")
		return 1
	}

	modeLabels := make([]string, len(modes))
	for i, m := range modes {
		modeLabels[i] = report.ModeLabel(m)
	}
	title := fmt.Sprintf("%s-%s", cell.adapter.Spec().Name, cell.adapter.Substrate().Name())
	if seedPtr != nil {
		title += fmt.Sprintf(" seed=%d", *seedPtr)
	}
	title += fmt.Sprintf(" modes=%s", strings.Join(modeLabels, ","))

	summaries := report.Summarise(allRows, fellBack, usd)
	_, _ = fmt.Fprintln(stdout, report.Render(summaries, title, cell.adapter.Spec().Name))

	var totalSpend float64
	for _, s := range summaries {
		totalSpend += s.USD
	}
	if totalSpend > 0 {
		_, _ = fmt.Fprintf(stdout, "\n  improver spend across reported modes: $%.2f\n", totalSpend)
	}
	return 0
}

func runWorkCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	cwd, _ := os.Getwd()
	rt, err := config.FromEnv(cwd)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	fs := flag.NewFlagSet("h2go work", flag.ContinueOnError)
	fs.SetOutput(stderr)

	configPath := fs.String("config", "", "Path to charness.json project/run config")
	suiteName := fs.String("suite", "", "Named suite from charness.json (uses suite issues or manifest+repo)")
	issuesFile := fs.String("issues", "", "JSON file describing a batch of parallel work issues")
	issueID := fs.String("id", "issue-1", "Issue ID (single-issue mode)")
	repoDir := fs.String("repo", ".", "Path to local git repository (single-issue mode)")
	repoName := fs.String("repo-name", "", "Optional repository name override (used with --workspace-tar or gem-apply)")
	workspaceTar := fs.String("workspace-tar", "", "Optional gem-pack cine-workspace.tar.gz archive used as bundle input")
	baseRef := fs.String("ref", "HEAD", "Base git ref (single-issue mode)")
	includeDirty := fs.Bool("dirty", false, "Include uncommitted changes via git stash create")
	domain := fs.String("domain", "general", "Domain name for shared library lookup/promotion")
	branch := fs.String("branch", "", "Target git branch name to fetch result.bundle or export to gem-apply")
	prTitle := fs.String("pr-title", "", "Optional PR title written into gem-apply .meta.json sidecar")
	prompt := fs.String("prompt", "", "Issue prompt text (single-issue mode)")
	promptFile := fs.String("prompt-file", "", "Issue prompt file path (single-issue mode)")
	mode := fs.String("mode", "fast", "Worker mode: fast (1 rollout with domain harness) | refine (Harness² k-step)")
	recMode := fs.String("recursion-mode", "parallel", "Recursion mode when --mode refine: parallel | sequential")
	k := fs.Int("k", 1, "Refinement budget k when --mode refine")
	workers := fs.Int("workers", 1, "Number of parallel issue workers")
	runsDir := fs.String("runs-dir", filepath.Join(rt.RunsDir, "work"), "Directory for worker runs")
	historyLog := fs.String("history-log", "", "Append-only TSV worker history log (default <runs-dir>/history.log)")
	libraryRoot := fs.String("library-root", filepath.Join(rt.RunsDir, "shared-library"), "Shared domain library directory")
	baseHarness := fs.String("base-harness", "", "Starting AGY harness tree")
	harnessOverride := fs.String("harness", "", "Explicit harness tree overriding domain library lookup (fast mode)")
	runVerify := fs.Bool("verify", false, "Run go test -race post-run verification")
	runVet := fs.Bool("vet", false, "Include go vet in verification")
	runLint := fs.Bool("lint", false, "Include golangci-lint in verification")
	runCI := fs.Bool("ci", false, "Run GOWORK=off BASH_ENV= bash scripts/ci.sh during verification when present")
	requireVerified := fs.Bool("require-verified", true, "Gate library promotion, branch fetch, and gem-apply export on verification passing")
	exportGemOut := fs.String("export-gem-out", "", "Export verified commit as gem-apply .patch + .meta.json into this directory")
	useGemApply := fs.Bool("gem-apply", false, "Invoke cine-tools gem-apply after exporting .patch + .meta.json")
	gemApplyBin := fs.String("gem-apply-bin", "", "Path to gem-apply binary (default PATH or ~/cine/.bin/gem-apply)")
	gemApplyRepos := fs.String("gem-apply-repos", "", "Parent --repos root passed to gem-apply (default parent of --repo)")
	gemApplyNoPush := fs.Bool("gem-apply-no-push", false, "Pass --no-push to gem-apply")
	gemApplyMerge := fs.Bool("gem-apply-merge", false, "Pass --merge to gem-apply")
	gemApplyPack := fs.Bool("gem-apply-pack", false, "Pass --pack to gem-apply")
	gemApplyKeep := fs.Bool("gem-apply-keep", false, "Pass --keep to gem-apply")
	gemApplySkipCI := fs.Bool("gem-apply-skip-ci", false, "Pass --skip-ci to gem-apply")
	gemApplyRunCI := fs.Bool("gem-apply-run-ci", false, "Pass --run-ci to gem-apply")
	goProxyOff := fs.Bool("goproxy-off", false, "Set GOPROXY=off inside worker rollouts")
	offline := fs.Bool("offline", false, "Skip live agy preflight and OAuth checks")
	useSchema := fs.Bool("json-schema", false, "Enforce --json-schema on agy selection calls in refine mode")
	agyBin := fs.String("agy-bin", rt.AgyBin, "Path to Antigravity CLI binary")
	agySandbox := fs.Bool("agy-sandbox", rt.AgySandbox, "Enable --sandbox on agy rollouts")
	spannerCG := fs.Bool("spannercg", rt.SpannerCGEnabled, "Inject warm SpannerCG MCP server into worker rollouts")
	goplsEnabled := fs.Bool("gopls", rt.GoplsEnabled, "Inject workspace-scoped local gopls MCP server into worker rollouts")
	solverModel := fs.String("solver-model", rt.SolverModel, "Model ID for solver rollouts")
	proposerModel := fs.String("proposer-model", rt.ProposerModel, "Model ID for refine proposer sessions")
	selectorModel := fs.String("selector-model", rt.SelectorModel, "Model ID for refine selector/reflection sessions")
	judgeModel := fs.String("judge-model", rt.JudgeModel, "Model ID for opt-in Layer 3 adversarial LLM judge")
	llmJudge := fs.Bool("llm-judge", false, "Enable Layer 3 adversarial 4-axis LLM rubric judge after verification")
	failFirstJudge := fs.Bool("fail-first-judge", false, "Enable Layer 3 fail-first adversarial -race test judge (implies --llm-judge)")
	llmJudgeGate := fs.String("llm-judge-gate", "", "Layer 3 gate mode: advisory | fail_first_blocking | all_blocking")
	staticAuditMode := fs.String("static-audit-mode", "", "Layer 2 static audit mode: advisory | blocking")
	maxFixPasses := fs.Int("max-fix-passes", 0, "Bounded fix passes triggered on confirmed Layer 3 defects (0..2, default 0)")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	visited := visitedFlags(fs)
	projCfg, baseDir, _, cfgErr := loadCLIProjectConfig(*configPath)
	if cfgErr != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", cfgErr)
		return 1
	}
	rt = projCfg.ToRuntime(baseDir)
	if !visited["mode"] && projCfg.Work.Mode != "" {
		*mode = projCfg.Work.Mode
	}
	if !visited["k"] && projCfg.Work.K > 0 {
		*k = projCfg.Work.K
	}
	if !visited["recursion-mode"] && projCfg.Work.RecursionMode != "" {
		*recMode = projCfg.Work.RecursionMode
	}
	if !visited["workers"] && projCfg.Work.Workers > 0 {
		*workers = projCfg.Work.Workers
	}
	if !visited["runs-dir"] {
		if projCfg.Work.RunsDir != "" {
			*runsDir = config.ResolveConfigPath(baseDir, projCfg.Work.RunsDir)
		} else if rt.RunsDir != "" {
			*runsDir = filepath.Join(rt.RunsDir, "work")
		}
	}
	if !visited["library-root"] {
		if projCfg.Work.LibraryRoot != "" {
			*libraryRoot = config.ResolveConfigPath(baseDir, projCfg.Work.LibraryRoot)
		} else if rt.RunsDir != "" {
			*libraryRoot = filepath.Join(rt.RunsDir, "shared-library")
		}
	}
	if !visited["history-log"] && projCfg.Work.HistoryLog != "" {
		*historyLog = config.ResolveConfigPath(baseDir, projCfg.Work.HistoryLog)
	}
	if !visited["workspace-tar"] && projCfg.Work.WorkspaceTar != "" {
		*workspaceTar = config.ResolveConfigPath(baseDir, projCfg.Work.WorkspaceTar)
	}
	if !visited["base-harness"] && projCfg.Runtime.BaseHarness != "" {
		*baseHarness = config.ResolveConfigPath(baseDir, projCfg.Runtime.BaseHarness)
	}
	if !visited["require-verified"] {
		*requireVerified = projCfg.Work.RequireVerified
	}
	if !visited["json-schema"] {
		*useSchema = projCfg.Work.UseJSONSchema
	}
	if !visited["goproxy-off"] {
		*goProxyOff = projCfg.Runtime.GoProxyOff
	}
	if !visited["agy-bin"] && rt.AgyBin != "" {
		*agyBin = rt.AgyBin
	}
	if !visited["agy-sandbox"] {
		*agySandbox = rt.AgySandbox
	}
	if !visited["spannercg"] {
		*spannerCG = rt.SpannerCGEnabled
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
	if !visited["llm-judge"] {
		*llmJudge = projCfg.Work.LLMJudge || projCfg.Verify.LLMJudge
	}
	if !visited["fail-first-judge"] {
		*failFirstJudge = projCfg.Work.FailFirstJudge || projCfg.Verify.FailFirstJudge
	}
	if !visited["max-fix-passes"] {
		*maxFixPasses = projCfg.Work.MaxFixPasses
	}
	if !visited["export-gem-out"] && projCfg.Work.Delivery.ExportGemOut != "" {
		*exportGemOut = config.ResolveConfigPath(baseDir, projCfg.Work.Delivery.ExportGemOut)
	}
	if !visited["gem-apply"] {
		*useGemApply = projCfg.Work.Delivery.GemApply
	}
	if !visited["gem-apply-bin"] && projCfg.Work.Delivery.GemApplyBin != "" {
		*gemApplyBin = projCfg.Work.Delivery.GemApplyBin
	}
	if !visited["gem-apply-repos"] && projCfg.Work.Delivery.ReposRoot != "" {
		*gemApplyRepos = config.ResolveConfigPath(baseDir, projCfg.Work.Delivery.ReposRoot)
	}
	if !visited["gem-apply-no-push"] {
		*gemApplyNoPush = projCfg.Work.Delivery.NoPush
	}
	if !visited["gem-apply-merge"] {
		*gemApplyMerge = projCfg.Work.Delivery.Merge
	}
	if !visited["gem-apply-pack"] {
		*gemApplyPack = projCfg.Work.Delivery.Pack
	}
	if !visited["gem-apply-keep"] {
		*gemApplyKeep = projCfg.Work.Delivery.Keep
	}
	if !visited["gem-apply-skip-ci"] {
		*gemApplySkipCI = projCfg.Work.Delivery.SkipCI
	}
	if !visited["gem-apply-run-ci"] {
		*gemApplyRunCI = projCfg.Work.Delivery.RunCI
	}

	var suiteCfg *config.SuiteConfig
	if strings.TrimSpace(*suiteName) != "" {
		sc, sErr := projCfg.ResolveSuite(strings.TrimSpace(*suiteName), baseDir)
		if sErr != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", sErr)
			return 1
		}
		suiteCfg = &sc
		if !visited["issues"] && sc.Issues != "" {
			*issuesFile = sc.Issues
		}
		if !visited["base-harness"] && sc.BaseHarness != "" {
			*baseHarness = sc.BaseHarness
		}
		if !visited["spannercg"] && sc.SpannerCG != nil {
			*spannerCG = *sc.SpannerCG
		}
		if !visited["gopls"] && sc.Gopls != nil {
			*goplsEnabled = *sc.Gopls
		}
		if !visited["workers"] && sc.Workers > 0 {
			*workers = sc.Workers
		}
		if !visited["repo"] && sc.Repo != "" {
			*repoDir = sc.Repo
		}
		if !visited["goproxy-off"] && sc.GoProxyOff != nil {
			*goProxyOff = *sc.GoProxyOff
		}
		if !visited["llm-judge"] && sc.LLMJudge != nil {
			*llmJudge = *sc.LLMJudge
		}
		if !visited["fail-first-judge"] && sc.FailFirstJudge != nil {
			*failFirstJudge = *sc.FailFirstJudge
		}
	}
	if *failFirstJudge {
		*llmJudge = true
	}
	if !visited["max-fix-passes"] && *mode == "refine" && *llmJudge && *failFirstJudge && *maxFixPasses == 0 {
		*maxFixPasses = 1
	}
	effJudgeModel := strings.TrimSpace(*judgeModel)
	if effJudgeModel == "" {
		effJudgeModel = config.DefaultJudgeModel
	}
	effStaticMode := strings.TrimSpace(*staticAuditMode)
	if effStaticMode == "" {
		effStaticMode = projCfg.Verify.StaticAuditMode
	}
	if effStaticMode == "" {
		effStaticMode = godev.StaticAuditModeAdvisory
	}
	effLLMGate := strings.TrimSpace(*llmJudgeGate)
	if effLLMGate == "" {
		effLLMGate = projCfg.Verify.LLMJudgeGate
	}
	if effLLMGate == "" {
		effLLMGate = godev.LLMJudgeGateFailFirstBlocking
	}

	var issues []godev.WorkIssue
	if strings.TrimSpace(*issuesFile) != "" {
		loaded, lErr := godev.LoadIssuesFile(*issuesFile)
		if lErr != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", lErr)
			return 1
		}
		issues = loaded
	} else if suiteCfg != nil && suiteCfg.Manifest != "" {
		loaded, lErr := godev.LoadIssuesFromManifest(suiteCfg.Manifest, *repoDir, suiteCfg.BranchPrefix)
		if lErr != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", lErr)
			return 1
		}
		issues = loaded
	} else {
		pText := strings.TrimSpace(*prompt)
		if pText == "" && strings.TrimSpace(*promptFile) != "" {
			pb, rErr := os.ReadFile(*promptFile)
			if rErr != nil {
				_, _ = fmt.Fprintf(stderr, "error: read prompt-file: %v\n", rErr)
				return 1
			}
			pText = strings.TrimSpace(string(pb))
		}
		if pText == "" {
			_, _ = fmt.Fprintln(stderr, "error: provide --issues <file> or --prompt/--prompt-file")
			return 2
		}
		raceTrue := true
		issues = []godev.WorkIssue{
			{
				ID:           strings.TrimSpace(*issueID),
				Domain:       strings.TrimSpace(*domain),
				Repo:         *repoDir,
				RepoName:     strings.TrimSpace(*repoName),
				WorkspaceTar: strings.TrimSpace(*workspaceTar),
				BaseRef:      *baseRef,
				IncludeDirty: *includeDirty,
				Branch:       strings.TrimSpace(*branch),
				PRTitle:      strings.TrimSpace(*prTitle),
				Prompt:       pText,
				RunVerify:    *runVerify || *runVet || *runLint || *runCI,
				Verify: godev.VerifySpec{
					Race:        &raceTrue,
					RunVet:      *runVet,
					RunLint:     *runLint,
					RunCIScript: *runCI,
				},
			},
		}
	}

	recTok, err := schedule.ModeToken(*recMode)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: --recursion-mode: %v\n", err)
		return 2
	}

	sem := syncx.NewWeighted(int64(max(1, rt.MaxConcurrency)))
	oauthPath := defaultOAuthTokenPath()
	requireOAuth := !*offline

	var onSession func(context.Context) error
	if requireOAuth {
		monModels := []string{*solverModel, *proposerModel, *selectorModel}
		if *llmJudge {
			monModels = append(monModels, effJudgeModel)
		}
		qMon := quota.NewMonitor(quota.MonitorOptions{
			AgyBin: *agyBin,
			Models: monModels,
		})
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
			Backend:     rt.SpannerCGBackend,
			Endpoint:    rt.SpannerCGEndpoint,
			ProjectPath: rt.SpannerCGProjectPath,
			Bin:         rt.SpannerCGBin,
			MaxFiles:    rt.SpannerCGMaxFiles,
		},
		Gopls: agy.GoplsOptions{
			Enabled:  *goplsEnabled,
			Optional: *offline && !visited["gopls"],
			Bin:      rt.GoplsBin,
		},
		Sem:       sem,
		OnSession: onSession,
	})
	if !*offline {
		if err := sub.Preflight(ctx); err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
	}

	var propCh, selCh proposer.Channel
	if *mode == "refine" {
		propCh, err = proposer.NewAgyChannel(proposer.AgyOptions{
			Spec:              spec.ChannelSpec{Kind: "agy", Model: *proposerModel, Effort: "high", Timeout: 3600},
			AuditDir:          filepath.Join(*runsDir, "_audit"),
			AgyBin:            *agyBin,
			OAuthTokenPath:    oauthPath,
			RequireOAuth:      requireOAuth,
			Sandbox:           *agySandbox,
			EnforceModelMatch: !*offline,
			Sem:               sem,
			OnSession:         onSession,
		})
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		selCh = propCh
		if *selectorModel != "" && *selectorModel != *proposerModel {
			selCh, err = proposer.NewAgyChannel(proposer.AgyOptions{
				Spec:              spec.ChannelSpec{Kind: "agy", Model: *selectorModel, Effort: "high", Timeout: 3600},
				AuditDir:          filepath.Join(*runsDir, "_audit", "selector"),
				AgyBin:            *agyBin,
				OAuthTokenPath:    oauthPath,
				RequireOAuth:      requireOAuth,
				Sandbox:           *agySandbox,
				EnforceModelMatch: !*offline,
				Sem:               sem,
				OnSession:         onSession,
			})
			if err != nil {
				_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
				return 1
			}
		}
	}

	var llmJudgeOpts *godev.LLMJudgeOptions
	if *llmJudge {
		judgeCh, jErr := proposer.NewAgyChannel(proposer.AgyOptions{
			Spec:              spec.ChannelSpec{Kind: "agy", Model: effJudgeModel, Effort: "medium", Timeout: max(120, projCfg.Verify.LLMJudgeTimeoutSec)},
			AuditDir:          filepath.Join(*runsDir, "_judge_audit"),
			AgyBin:            *agyBin,
			OAuthTokenPath:    oauthPath,
			RequireOAuth:      requireOAuth,
			Sandbox:           *agySandbox,
			EnforceModelMatch: !*offline,
			Sem:               sem,
			OnSession:         onSession,
		})
		if jErr != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", jErr)
			return 1
		}
		llmJudgeOpts = &godev.LLMJudgeOptions{
			Channel:             judgeCh,
			Model:               effJudgeModel,
			FailFirst:           *failFirstJudge,
			MaxAdversarialTests: projCfg.Verify.MaxAdversarialTest,
			TimeoutSec:          projCfg.Verify.LLMJudgeTimeoutSec,
			GoProxyOff:          *goProxyOff,
			Gate:                effLLMGate,
		}
	}

	results, err := godev.RunWorkBatch(ctx, issues, godev.WorkOptions{
		Mode:            *mode,
		K:               *k,
		RecursionMode:   recTok,
		Workers:         *workers,
		RunsRoot:        *runsDir,
		LibraryRoot:     *libraryRoot,
		BaseHarness:     *baseHarness,
		HarnessOverride: *harnessOverride,
		WorkspaceTar:    strings.TrimSpace(*workspaceTar),
		HistoryLogPath:  strings.TrimSpace(*historyLog),
		ExportGemOutDir: strings.TrimSpace(*exportGemOut),
		RunGemApply:     *useGemApply,
		GemApplyBin:     strings.TrimSpace(*gemApplyBin),
		GemApplyRepos:   strings.TrimSpace(*gemApplyRepos),
		GemApplyNoPush:  *gemApplyNoPush,
		GemApplyMerge:   *gemApplyMerge,
		GemApplyPack:    *gemApplyPack,
		GemApplyKeep:    *gemApplyKeep,
		GemApplySkipCI:  *gemApplySkipCI,
		GemApplyRunCI:   *gemApplyRunCI,
		AgySubstrate:    sub,
		Proposer:        propCh,
		Selector:        selCh,
		LLMJudge:        llmJudgeOpts,
		StaticAuditMode: effStaticMode,
		MaxFixPasses:    *maxFixPasses,
		GoProxyOff:      *goProxyOff,
		RequireVerified: *requireVerified,
		UseJSONSchema:   *useSchema,
		Progress:        stderr,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	syncRunDirToStore(ctx, *runsDir, filepath.Base(*runsDir))

	okCount := 0
	for _, r := range results {
		status := "FAIL"
		if r.OK {
			status = "OK"
			okCount++
		}
		_, _ = fmt.Fprintf(stdout, "[%s] %s (domain=%s, harness=%s, elapsed=%.1fs, branch_fetched=%v, gem_applied=%v, promoted=%v)\n",
			status, r.ID, r.Domain, r.HarnessSource, r.DurationSec, r.BranchFetched, r.GemApplied, r.PromotedToLib)
		if r.Error != "" {
			_, _ = fmt.Fprintf(stdout, "      error: %s\n", r.Error)
		}
		if r.ExportedPatchPath != "" {
			_, _ = fmt.Fprintf(stdout, "      gem-patch: %s\n", r.ExportedPatchPath)
		} else if r.PatchPath != "" {
			_, _ = fmt.Fprintf(stdout, "      patch: %s\n", r.PatchPath)
		}
	}
	if okCount != len(results) {
		return 2
	}
	return 0
}

func runCheckCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	cwd, _ := os.Getwd()
	rt, err := config.FromEnv(cwd)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	fs := flag.NewFlagSet("h2go check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cf := bindCellFlags(fs, rt)
	offline := fs.Bool("offline", false, "Skip live agy CLI version/models/usage probes")

	if pErr := fs.Parse(args); pErr != nil {
		if errors.Is(pErr, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	visited := visitedFlags(fs)
	projCfg, baseDir, _, cfgErr := loadCLIProjectConfig(cf.configPath)
	if cfgErr != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", cfgErr)
		return 1
	}
	rt, _, err = applyCellConfig(cf, visited, projCfg, baseDir)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	var checkErrs []string
	cell, err := openGoDevCell(cf, rt, !*offline)
	if err != nil {
		checkErrs = append(checkErrs, err.Error())
	} else {
		if !*offline {
			if pErr := cell.agySub.Preflight(ctx); pErr != nil {
				checkErrs = append(checkErrs, pErr.Error())
			}
		}
		// Validate base harness tree & Go/shell script compilation.
		surf := tree.AgySurface()
		tr, rejected, rErr := tree.ReadTree(surf, cell.adapter.BaseHarness())
		if rErr != nil {
			checkErrs = append(checkErrs, fmt.Sprintf("read base harness: %v", rErr))
		} else if len(rejected) > 0 {
			checkErrs = append(checkErrs, fmt.Sprintf("base harness has off-surface files: %v", rejected))
		} else if _, vErr := tree.Validate(ctx, surf, tr, tree.ValidateOptions{
			AllowSubagents:  true,
			ReservedScripts: cell.adapter.Spec().ReservedScripts,
		}); vErr != nil {
			checkErrs = append(checkErrs, fmt.Sprintf("base harness invalid: %v", vErr))
		}

		// Verify every task bundle is a valid standalone git bundle.
		tasks, tErr := cell.adapter.Tasks("all")
		if tErr != nil {
			checkErrs = append(checkErrs, tErr.Error())
		} else {
			for _, tid := range tasks {
				ts, _ := cell.adapter.Task(tid)
				if bErr := agy.VerifyStandaloneBundle(ctx, ts.AbsBundle); bErr != nil {
					checkErrs = append(checkErrs, fmt.Sprintf("task %s bundle invalid: %v", tid, bErr))
				}
			}
		}
	}

	for _, e := range checkErrs {
		_, _ = fmt.Fprintf(stdout, "FAIL: %s\n", e)
	}
	if len(checkErrs) > 0 {
		_, _ = fmt.Fprintf(stdout, "Setup incomplete: %d issue(s).\n", len(checkErrs))
		return 1
	}

	tasks, _ := cell.adapter.Tasks("all")
	_, _ = fmt.Fprintf(stdout, "Ready: %s/%s; %d bundled Go task(s).\n", cell.adapter.Spec().Name, cell.adapter.Substrate().Name(), len(tasks))
	return 0
}

func printDryRun(
	stdout io.Writer,
	adapter bench.BenchmarkAdapter,
	stream schedule.OrderedStream,
	modes []string,
	split string,
	k, workers, maxTasks int,
	seed *int,
	tag, runsRoot, libRoot, sumNS, auditRoot string,
) int {
	modeLabels := make([]string, len(modes))
	for i, m := range modes {
		modeLabels[i] = report.ModeLabel(m)
	}
	seedShown := "None"
	if seed != nil {
		seedShown = strconv.Itoa(*seed)
	}
	_, _ = fmt.Fprintf(stdout, "# %s-%s split=%s seed=%s k=%d modes=%s\n",
		adapter.Spec().Name, adapter.Substrate().Name(), split, seedShown, k, strings.Join(modeLabels, ","))

	for _, m := range modes {
		ns, _ := schedule.NS(adapter.Spec().Name, adapter.Substrate().Name(), m, k, seed, tag)
		_, _ = fmt.Fprintf(stdout, "#   namespace[%s]: %s\n", report.ModeLabel(m), ns)
	}
	_, _ = fmt.Fprintf(stdout, "#   summaries under: %s/%s\n", runsRoot, sumNS)
	_, _ = fmt.Fprintf(stdout, "#   library root:    %s\n", libRoot)
	_, _ = fmt.Fprintf(stdout, "#   domains parallel: %d\n", workers)

	var flat []schedule.DomainTask
	for _, d := range stream.DomainOrder {
		for _, t := range stream.ByDomain[d] {
			flat = append(flat, schedule.DomainTask{Domain: d, TaskID: t})
		}
	}
	for i, dt := range flat {
		_, _ = fmt.Fprintf(stdout, "%4d  %-40s %s\n", i+1, dt.Domain, dt.TaskID)
	}
	_, _ = fmt.Fprintln(stdout, "# domains of this split, with task counts (the legal --only-domains names):")
	for _, d := range stream.DomainOrder {
		_, _ = fmt.Fprintf(stdout, "%4d  %s\n", len(stream.ByDomain[d]), d)
	}

	capNote := ""
	if maxTasks > 0 {
		capNote = fmt.Sprintf(", max %d per domain", maxTasks)
	}
	_, _ = fmt.Fprintf(stdout, "# %d tasks over %d domains (domains parallel, tasks within a domain sequential%s)\n",
		len(flat), len(stream.DomainOrder), capNote)

	est := quota.EstimateDryRun(auditRoot, len(flat), len(modes), k)
	_, _ = fmt.Fprintf(stdout, "# budget: %d solver rollouts, %d improver/selector/reflection sessions\n",
		est.PlannedRollouts, est.PlannedSessions)
	if est.MeasuredAuditSessions > 0 {
		_, _ = fmt.Fprintf(stdout, "# projected session tokens (from %d audited sessions @ %d mean tokens): ~%d tokens\n",
			est.MeasuredAuditSessions, est.MeanTokensPerSession, est.ProjectedSessionToks)
	}
	if len(flat) == 0 {
		return 1
	}
	return 0
}

func checkOrWriteIdentity(
	nsDir string,
	cf *cellFlags,
	split string,
	stream schedule.OrderedStream,
	maxTasks int,
	onlyDomains []string,
	seed *int,
) error {
	var tasks [][]string
	for _, d := range stream.DomainOrder {
		for _, t := range stream.ByDomain[d] {
			tasks = append(tasks, []string{d, t})
		}
	}
	doms := slices.Clone(onlyDomains)
	slices.Sort(doms)
	if doms == nil {
		doms = make([]string, 0)
	}
	var maxVal any
	if maxTasks > 0 {
		maxVal = maxTasks
	}
	var seedVal any
	if seed != nil {
		seedVal = *seed
	}

	identity := map[string]any{
		"method_version": config.MethodVersion,
		"solver":         cf.solverModel,
		"proposer":       cf.proposerModel,
		"selector":       cf.selectorModel,
		"judge":          cf.judgeModel,
		"split":          split,
		"tasks":          tasks,
		"max_tasks":      maxVal,
		"domains":        doms,
		"seed":           seedVal,
	}

	if err := os.MkdirAll(nsDir, 0o755); err != nil {
		return err
	}
	idPath := filepath.Join(nsDir, "config.json")
	normBytes, err := json.MarshalIndent(identity, "", "  ")
	if err != nil {
		return err
	}
	var wantMap map[string]any
	_ = json.Unmarshal(normBytes, &wantMap)

	if existingBytes, rErr := os.ReadFile(idPath); rErr == nil {
		var gotMap map[string]any
		if json.Unmarshal(existingBytes, &gotMap) != nil || !reflect.DeepEqual(gotMap, wantMap) {
			return errors.New("this run directory belongs to different models or tasks; choose a new HARNESS2_RUNS_DIR for a new experiment")
		}
		return nil
	}
	return fsx.AtomicWrite(idPath, append(normBytes, '\n'), 0o644)
}

func runsRootFor(adapter bench.BenchmarkAdapter, cf *cellFlags) string {
	base := adapter.Spec().RunsRoot
	if base == "" {
		base = cf.runsDir
	}
	return filepath.Join(base, "adapt")
}

func libraryRootFor(adapter bench.BenchmarkAdapter, cf *cellFlags, k int, seed *int, tag string) string {
	base := adapter.Spec().RunsRoot
	if base == "" {
		base = cf.runsDir
	}
	variant := adapter.Substrate().Name()
	if seed != nil {
		variant += fmt.Sprintf("-s%d", *seed)
	}
	if tag != "" {
		variant += "-" + tag
	}
	return library.RootFor(filepath.Join(base, "library"), adapter.Spec().Name, k, variant, "")
}

func summaryNamespace(adapter bench.BenchmarkAdapter, k int, seed *int, tag string) (string, error) {
	return schedule.NS(adapter.Spec().Name, adapter.Substrate().Name(), "agg", k, seed, tag)
}

func defaultOAuthTokenPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".gemini", "antigravity-cli", "antigravity-oauth-token")
}

func parseModesFlag(raw string) ([]string, error) {
	trimmed := strings.TrimSpace(strings.ToLower(raw))
	if trimmed == "both" {
		return []string{"agg", "seq"}, nil
	}
	var out []string
	seen := make(map[string]struct{})
	for _, part := range strings.Split(raw, ",") {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		tok, err := schedule.ModeToken(p)
		if err != nil {
			return nil, err
		}
		if _, dup := seen[tok]; !dup {
			seen[tok] = struct{}{}
			out = append(out, tok)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("--modes named no recursion mode")
	}
	return out, nil
}

func parseOptionalInt(raw string) (*int, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return nil, err
	}
	return &n, nil
}

func parseIntCSV(raw string) ([]int, error) {
	seen := make(map[int]struct{})
	var out []int
	for _, part := range strings.Split(raw, ",") {
		s := strings.TrimSpace(part)
		if s == "" {
			continue
		}
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 {
			return nil, fmt.Errorf("invalid scale %q", s)
		}
		if _, dup := seen[n]; !dup {
			seen[n] = struct{}{}
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out, nil
}

func parseCSV(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		s := strings.TrimSpace(part)
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}
