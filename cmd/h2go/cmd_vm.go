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
		_, _ = fmt.Fprintln(stdout, "Usage: h2go vm <status|start|export> [flags]")
		_, _ = fmt.Fprintln(stdout, "")
		_, _ = fmt.Fprintln(stdout, "Inside-GemVM worker lifecycle (aliased as `h2go-vm` in /tmp/h2go/bin):")
		_, _ = fmt.Fprintln(stdout, "  status  Inspect bundle manifest, repo backlogs, pending Gram briefs, and local VM stages")
		_, _ = fmt.Fprintln(stdout, "  start   Clone an isolated /tmp/work/<stage-id> checkout (Case 1 --brief or Case 2 --repo)")
		_, _ = fmt.Fprintln(stdout, "  export  Format, audit, commit, run CI + receipt, and populate /tmp/gem-out/<stage-id>/ (alias: pack)")
		return 0
	}

	sub := args[0]
	rest := args[1:]
	switch sub {
	case "status":
		return runVMStatusCmd(ctx, rest, stdout, stderr)
	case "start":
		return runVMStartCmd(ctx, rest, stdout, stderr)
	case "export", "pack":
		return runVMExportCmd(ctx, rest, stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "h2go vm: unknown subcommand %q (expected status, start, export)\n", sub)
		return 2
	}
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
	strictLedger := fs.Bool("strict-ledger-fence", false, "Fail export if PLAN.md, docs/REVIEW_BACKLOG.md, or docs/REVIEW_LEDGER.md were modified")
	skipCommit := fs.Bool("skip-commit", false, "Do not auto-commit; require changes to already be committed")
	allowBinary := fs.Bool("allow-binary", false, "Allow staging untracked binary or >2 MiB files")
	noResult := fs.Bool("no-result", false, "Skip writing <stem>.result.json sidecar")
	timeoutSec := fs.Int("ci-timeout-sec", 0, "Optional CI timeout in seconds (default 1800)")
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
		StrictLedgerFence: *strictLedger,
		SkipCommit:        *skipCommit,
		AllowBinary:       *allowBinary,
		NoResult:          *noResult,
		CITimeout:         ciTimeout,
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
	_, _ = fmt.Fprint(stdout, vmworker.FormatExport(res))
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
