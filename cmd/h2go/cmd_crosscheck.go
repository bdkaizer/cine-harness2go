package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/bdkaizer/cine-harness2go/internal/config"
	"github.com/bdkaizer/cine-harness2go/internal/core/store"
	"github.com/bdkaizer/cine-harness2go/internal/crosscheck"
	"github.com/bdkaizer/cine-harness2go/internal/v3drive"
)

func runCrossCheckCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if handled, code := isSubcommandHelp("crosscheck", args, ctx, stdout, stderr); handled {
		return code
	}
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		printCrossCheckUsage(stdout)
		return 0
	}
	sub := args[0]
	rest := args[1:]

	switch sub {
	case "record":
		return runCrossCheckRecordCmd(ctx, rest, stdout, stderr)
	case "stats":
		return runCrossCheckStatsCmd(ctx, rest, stdout, stderr)
	case "gaps":
		return runCrossCheckGapsCmd(ctx, rest, stdout, stderr)
	case "list":
		return runCrossCheckListCmd(ctx, rest, stdout, stderr)
	case "link":
		return runCrossCheckLinkCmd(ctx, rest, stdout, stderr)
	case "resolve":
		return runCrossCheckResolveCmd(ctx, rest, stdout, stderr)
	case "inspect-conv":
		return runCrossCheckInspectConvCmd(rest, stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "h2go crosscheck: unknown subcommand %q (expected record, stats, gaps, list, link, resolve, inspect-conv)\n", sub)
		return 2
	}
}

func printCrossCheckUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: h2go crosscheck <record|stats|gaps|list|link|resolve|inspect-conv> [flags]")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Subcommands:")
	_, _ = fmt.Fprintln(w, "  record        Record a Pass 2/3 review cross-check (auto-extracting token/cost/duration from subagent transcripts)")
	_, _ = fmt.Fprintln(w, "  stats         Summarize multi-pass review ROI, early-termination rate, precision, and token cost per catch")
	_, _ = fmt.Fprintln(w, "  gaps          Group post-CI catches by `h2go_gap` (`gap_layer2_ast`, `gap_layer3_rubric`, `gap_harness_skill`, `gap_ci_env`)")
	_, _ = fmt.Fprintln(w, "  list          List recorded review cross-checks from SQLite")
	_, _ = fmt.Fprintln(w, "  link          Stamp `landed_sha` and/or `pr_url` onto a recorded cross-check")
	_, _ = fmt.Fprintln(w, "  resolve       Mark an open `h2go_gap` finding remediated (`--finding-id <id> --ref <AP-06|#pr>`)")
	_, _ = fmt.Fprintln(w, "  inspect-conv  Scan a parent Antigravity conversation's transcript for Pass 2/3 `invoke_subagent` runs")
}

func runCrossCheckRecordCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("h2go crosscheck record", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "Path to charness.json")
	dbFlag := fs.String("db", "", "SQLite database path override")
	brainRoot := fs.String("brain-root", crosscheck.DefaultBrainRoot(), "Antigravity brain root directory containing subagent transcripts")
	checkID := fs.String("id", "", "Optional explicit check_id (defaults to deterministic xc-<sha16> from repo|branch|base-sha)")
	repo := fs.String("repo", "", "Target repository name (e.g. cine-harness2go, cine-fx); auto-inferred from cwd when empty")
	branch := fs.String("branch", "", "Reviewed branch name (required)")
	baseSHA := fs.String("base-sha", "", "Base commit SHA audited against")
	landedSHA := fs.String("landed-sha", "", "Optional landed commit SHA if already merged")
	prURL := fs.String("pr-url", "", "Optional pull request URL or #number")
	workflow := fs.String("workflow", "interactive_build", "Workflow kind: interactive_build | fast_flow_review | gemvm_review | h2go_ab_audit")
	linkedRun := fs.String("linked-run", "", "Optional h2go runs.run_id being cross-checked")
	ciPassed := fs.Bool("ci-passed", true, "Whether scripts/ci.sh passed before Pass 2 ran")
	passes := fs.Int("passes", 0, "Total passes executed (auto-inferred from findings/subagents when 0)")
	p2Blocking := fs.Int("p2-blocking", 0, "Blocking findings caught in Pass 2")
	p2Minor := fs.Int("p2-minor", 0, "Actionable minor findings caught in Pass 2")
	p3Blocking := fs.Int("p3-blocking", 0, "Residual blocking findings reported in Pass 3")
	p3Minor := fs.Int("p3-minor", 0, "Residual minor findings reported in Pass 3")
	falsePos := fs.Int("false-positives", 0, "Reported items dismissed as false positives")
	fixed := fs.Int("fixed", -1, "Count of findings fixed in-branch (defaults to blocking + minor catches)")
	deferred := fs.Int("deferred", 0, "Count of findings deferred to REVIEW_BACKLOG.md")
	subagentsCSV := fs.String("subagents", "", "Comma-separated subagent conversation IDs to auto-extract tokens/models/duration")
	parentConv := fs.String("parent-conv", "", "Optional parent Antigravity conversation ID")
	modelsOverride := fs.String("models", "", "Optional reviewer model label override when --subagents is omitted")
	durationOverride := fs.Float64("duration-sec", 0, "Optional wall-clock duration override in seconds")
	outcome := fs.String("outcome", "", "Optional outcome override: clean_pass2 | caught_and_fixed | escalated | post_merge_escape")
	notes := fs.String("notes", "", "Short human-readable summary")
	asJSON := fs.Bool("json", false, "Emit JSON output")

	var p2Findings, p3Findings multiStringFlag
	fs.Var(&p2Findings, "finding", "Repeatable Pass 2 finding: severity|axis|h2go_gap|file[:line]|title[|disposition]")
	fs.Var(&p3Findings, "p3-finding", "Repeatable Pass 3 finding: severity|axis|h2go_gap|file[:line]|title[|disposition]")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "h2go crosscheck record: unexpected positional arguments: %v\n", fs.Args())
		return 2
	}
	if *passes < 0 || *p2Blocking < 0 || *p2Minor < 0 || *p3Blocking < 0 || *p3Minor < 0 || *falsePos < 0 || *deferred < 0 || *fixed < -1 {
		_, _ = fmt.Fprintln(stderr, "h2go crosscheck record: pass and finding counts must be non-negative")
		return 2
	}
	if math.IsNaN(*durationOverride) || math.IsInf(*durationOverride, 0) || *durationOverride < 0 {
		_, _ = fmt.Fprintln(stderr, "h2go crosscheck record: --duration-sec must be a finite non-negative number")
		return 2
	}

	effRepo := strings.TrimSpace(*repo)
	if effRepo == "" {
		if cwd, err := os.Getwd(); err == nil && cwd != "" {
			effRepo = filepath.Base(cwd)
		}
	}
	if effRepo == "" || strings.TrimSpace(*branch) == "" {
		_, _ = fmt.Fprintln(stderr, "h2go crosscheck record: --repo and --branch are required")
		return 2
	}

	var findings []store.CrossCheckFindingRecord
	autoP2Block, autoP2Minor := 0, 0
	autoFalsePos, autoDeferred := 0, 0
	for _, spec := range p2Findings {
		sev, axis, gap, fp, ln, title, disp, pErr := crosscheck.ParseFindingSpec(spec, 2)
		if pErr != nil {
			_, _ = fmt.Fprintf(stderr, "h2go crosscheck record: %v\n", pErr)
			return 2
		}
		switch disp {
		case "false_positive":
			autoFalsePos++
		case "deferred":
			autoDeferred++
			switch sev {
			case "blocking":
				autoP2Block++
			case "minor":
				autoP2Minor++
			}
		default:
			switch sev {
			case "blocking":
				autoP2Block++
			case "minor":
				autoP2Minor++
			}
		}
		findings = append(findings, store.CrossCheckFindingRecord{
			PassNum:     2,
			Severity:    sev,
			Disposition: disp,
			Axis:        axis,
			FilePath:    fp,
			LineNum:     ln,
			Title:       title,
			H2GoGap:     gap,
		})
	}
	autoP3Block, autoP3Minor := 0, 0
	for _, spec := range p3Findings {
		sev, axis, gap, fp, ln, title, disp, pErr := crosscheck.ParseFindingSpec(spec, 3)
		if pErr != nil {
			_, _ = fmt.Fprintf(stderr, "h2go crosscheck record: %v\n", pErr)
			return 2
		}
		switch disp {
		case "false_positive":
			autoFalsePos++
		case "deferred":
			autoDeferred++
			switch sev {
			case "blocking":
				autoP3Block++
			case "minor":
				autoP3Minor++
			}
		default:
			switch sev {
			case "blocking":
				autoP3Block++
			case "minor":
				autoP3Minor++
			}
		}
		findings = append(findings, store.CrossCheckFindingRecord{
			PassNum:     3,
			Severity:    sev,
			Disposition: disp,
			Axis:        axis,
			FilePath:    fp,
			LineNum:     ln,
			Title:       title,
			H2GoGap:     gap,
		})
	}

	visited := visitedFlags(fs)
	effP2Block := *p2Blocking
	if !visited["p2-blocking"] && autoP2Block > 0 {
		effP2Block = autoP2Block
	}
	effP2Minor := *p2Minor
	if !visited["p2-minor"] && autoP2Minor > 0 {
		effP2Minor = autoP2Minor
	}
	effP3Block := *p3Blocking
	if !visited["p3-blocking"] && autoP3Block > 0 {
		effP3Block = autoP3Block
	}
	effP3Minor := *p3Minor
	if !visited["p3-minor"] && autoP3Minor > 0 {
		effP3Minor = autoP3Minor
	}
	effFalsePos := *falsePos
	if !visited["false-positives"] && autoFalsePos > 0 {
		effFalsePos = autoFalsePos
	}
	effDeferred := *deferred
	if !visited["deferred"] && autoDeferred > 0 {
		effDeferred = autoDeferred
	}

	subIDs := parseCSV(*subagentsCSV)
	var agg crosscheck.AggregatedTelemetry
	if len(subIDs) > 0 {
		var tErr error
		agg, tErr = crosscheck.InspectSubagents(config.ResolveHomeOrConfigPath("", *brainRoot), subIDs)
		if tErr != nil {
			_, _ = fmt.Fprintf(stderr, "h2go crosscheck record: %v\n", tErr)
			return 1
		}
	}

	effPasses := *passes
	if effPasses <= 0 {
		switch {
		case len(subIDs) >= 2 || effP2Block > 0 || effP3Block > 0 || effP3Minor > 0:
			effPasses = 3
		default:
			effPasses = 2
		}
	}
	earlyTerm := effPasses <= 2 && effP2Block == 0
	effFixed := *fixed
	if effFixed < 0 {
		effFixed = max(0, effP2Block+effP2Minor+effP3Block+effP3Minor-effDeferred)
	}
	effModels := strings.Join(agg.Models, ",")
	if strings.TrimSpace(*modelsOverride) != "" {
		effModels = strings.TrimSpace(*modelsOverride)
	}
	effDur := agg.DurationSec
	if *durationOverride > 0 {
		effDur = *durationOverride
	}

	st, _, _, err := openCLIStore(*cfgPath, *dbFlag, "")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "h2go crosscheck record: %v\n", err)
		return 1
	}
	defer func() { _ = st.Close() }()

	rec := store.CrossCheckRecord{
		CheckID:          strings.TrimSpace(*checkID),
		Repo:             effRepo,
		Branch:           strings.TrimSpace(*branch),
		BaseSHA:          strings.TrimSpace(*baseSHA),
		LandedSHA:        strings.TrimSpace(*landedSHA),
		PRURL:            strings.TrimSpace(*prURL),
		Workflow:         strings.TrimSpace(*workflow),
		LinkedRunID:      strings.TrimSpace(*linkedRun),
		CIPassedBeforeP2: *ciPassed,
		PassesRun:        effPasses,
		EarlyTerminated:  earlyTerm,
		Pass2Blocking:    effP2Block,
		Pass2Minor:       effP2Minor,
		Pass3Blocking:    effP3Block,
		Pass3Minor:       effP3Minor,
		FalsePositives:   effFalsePos,
		FixedCount:       effFixed,
		DeferredCount:    effDeferred,
		ReviewerModels:   effModels,
		SubagentIDs:      agg.SubagentIDs,
		ParentConvID:     strings.TrimSpace(*parentConv),
		InputTokens:      agg.InputTokens,
		OutputTokens:     agg.OutputTokens,
		CacheReadTokens:  agg.CacheReadTokens,
		ToolCalls:        agg.ToolCalls,
		DurationSec:      effDur,
		EstCostUSD:       agg.EstCostUSD,
		Outcome:          strings.TrimSpace(*outcome),
		Notes:            strings.TrimSpace(*notes),
		Findings:         findings,
	}
	if len(rec.SubagentIDs) == 0 && len(subIDs) > 0 {
		rec.SubagentIDs = subIDs
	}

	saved, err := st.UpsertCrossCheck(ctx, rec)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "h2go crosscheck record: %v\n", err)
		return 1
	}

	if *asJSON {
		enc, _ := json.MarshalIndent(saved, "", "  ")
		_, _ = fmt.Fprintln(stdout, string(enc))
		return 0
	}
	_, _ = fmt.Fprintf(stdout, "[crosscheck] %s (%s @ %s, passes=%d, early_stop=%t, p2=%db/%dm, fixed=%d, tokens=%d in/%d out, cost=$%.4f, elapsed=%.1fs, outcome=%s)\n",
		saved.CheckID, saved.Repo, saved.Branch, saved.PassesRun, saved.EarlyTerminated,
		saved.Pass2Blocking, saved.Pass2Minor, saved.FixedCount,
		saved.InputTokens, saved.OutputTokens, saved.EstCostUSD, saved.DurationSec, saved.Outcome)
	return 0
}

func runCrossCheckStatsCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("h2go crosscheck stats", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "Path to charness.json")
	dbFlag := fs.String("db", "", "SQLite database path override")
	repo := fs.String("repo", "", "Optional repository filter")
	workflow := fs.String("workflow", "", "Optional workflow filter")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "h2go crosscheck stats: unexpected positional arguments: %v\n", fs.Args())
		return 2
	}

	st, _, _, err := openCLIStore(*cfgPath, *dbFlag, "")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "h2go crosscheck stats: %v\n", err)
		return 1
	}
	defer func() { _ = st.Close() }()

	stats, err := st.ComputeCrossCheckStats(ctx, store.CrossCheckFilter{
		Repo:     strings.TrimSpace(*repo),
		Workflow: strings.TrimSpace(*workflow),
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "h2go crosscheck stats: %v\n", err)
		return 1
	}
	if *asJSON {
		enc, _ := json.MarshalIndent(stats, "", "  ")
		_, _ = fmt.Fprintln(stdout, string(enc))
		return 0
	}

	_, _ = fmt.Fprintf(stdout, "Multi-Pass Review Cross-Check ROI (total=%d, ci_passed_before_p2=%d)\n",
		stats.TotalChecks, stats.CIPassedBeforeP2Count)
	_, _ = fmt.Fprintf(stdout, "  early_termination: %d/%d (%.1f%% stopped at Pass 2 with 0 Blocking)\n",
		stats.EarlyTerminatedCount, stats.TotalChecks, stats.EarlyTerminationPct)
	_, _ = fmt.Fprintf(stdout, "  post_ci_catches:   blocking=%d across %d/%d checks (%.1f%%) | minor=%d | any_catch=%d/%d (%.1f%%)\n",
		stats.TotalBlockingCaught, stats.ChecksWithBlockingCatch, stats.TotalChecks, stats.BlockingCatchRatePct,
		stats.TotalMinorCaught, stats.ChecksWithAnyCatch, stats.TotalChecks, stats.AnyCatchRatePct)
	_, _ = fmt.Fprintf(stdout, "  precision:         %.1f%% (true=%d, false_positives=%d, fixed=%d, deferred=%d)\n",
		stats.PrecisionPct, stats.TotalBlockingCaught+stats.TotalMinorCaught, stats.TotalFalsePositives, stats.TotalFixed, stats.TotalDeferred)
	_, _ = fmt.Fprintf(stdout, "  cost_&_latency:    mean=%d tok / %.1fs per check | total=$%.4f (%d in / %d out / %d cached tok, %d tool calls)\n",
		stats.MeanTokensPerCheck, stats.MeanDurationSec, stats.TotalEstCostUSD,
		stats.TotalInputTokens, stats.TotalOutputTokens, stats.TotalCacheReadTokens, stats.TotalToolCalls)
	if stats.TotalBlockingCaught > 0 {
		_, _ = fmt.Fprintf(stdout, "  roi_per_blocking:  %d tok ($%.4f) per post-CI Blocking bug caught\n",
			stats.TokensPerBlockingCatch, stats.CostUSDPerBlockingCatch)
	}
	if len(stats.OpenGapsByCategory) > 0 {
		_, _ = fmt.Fprintf(stdout, "  open_h2go_gaps:    %v\n", stats.OpenGapsByCategory)
	}
	return 0
}

func runCrossCheckGapsCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("h2go crosscheck gaps", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "Path to charness.json")
	dbFlag := fs.String("db", "", "SQLite database path override")
	repo := fs.String("repo", "", "Optional repository filter")
	onlyOpen := fs.Bool("open", true, "Show only unremediated h2go gaps (remediation_ref == '')")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "h2go crosscheck gaps: unexpected positional arguments: %v\n", fs.Args())
		return 2
	}

	st, _, _, err := openCLIStore(*cfgPath, *dbFlag, "")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "h2go crosscheck gaps: %v\n", err)
		return 1
	}
	defer func() { _ = st.Close() }()

	gaps, err := st.SummarizeCrossCheckGaps(ctx, strings.TrimSpace(*repo), *onlyOpen)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "h2go crosscheck gaps: %v\n", err)
		return 1
	}
	if *asJSON {
		enc, _ := json.MarshalIndent(gaps, "", "  ")
		_, _ = fmt.Fprintln(stdout, string(enc))
		return 0
	}
	if len(gaps) == 0 {
		_, _ = fmt.Fprintln(stdout, "No matching h2go cross-check gaps.")
		return 0
	}
	for _, g := range gaps {
		_, _ = fmt.Fprintf(stdout, "%-30s  open=%d  total=%d  (blocking=%d, minor=%d)\n",
			g.H2GoGap, g.OpenCount, g.TotalCount, g.BlockingCount, g.MinorCount)
		for _, f := range g.Findings {
			loc := f.FilePath
			if f.LineNum > 0 {
				loc = fmt.Sprintf("%s:%d", f.FilePath, f.LineNum)
			}
			_, _ = fmt.Fprintf(stdout, "  [%s] (%s) %s — %s (%s)\n", f.FindingID, f.Severity, f.Axis, f.Title, loc)
		}
	}
	return 0
}

func runCrossCheckListCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("h2go crosscheck list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "Path to charness.json")
	dbFlag := fs.String("db", "", "SQLite database path override")
	repo := fs.String("repo", "", "Optional repository filter")
	workflow := fs.String("workflow", "", "Optional workflow filter")
	withFindings := fs.Bool("findings", false, "Include finding rows in output")
	limit := fs.Int("limit", 25, "Maximum rows to list")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "h2go crosscheck list: unexpected positional arguments: %v\n", fs.Args())
		return 2
	}

	st, _, _, err := openCLIStore(*cfgPath, *dbFlag, "")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "h2go crosscheck list: %v\n", err)
		return 1
	}
	defer func() { _ = st.Close() }()

	rows, err := st.ListCrossChecks(ctx, store.CrossCheckFilter{
		Repo:            strings.TrimSpace(*repo),
		Workflow:        strings.TrimSpace(*workflow),
		IncludeFindings: *withFindings,
		Limit:           *limit,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "h2go crosscheck list: %v\n", err)
		return 1
	}
	if *asJSON {
		enc, _ := json.MarshalIndent(rows, "", "  ")
		_, _ = fmt.Fprintln(stdout, string(enc))
		return 0
	}
	if len(rows) == 0 {
		_, _ = fmt.Fprintln(stdout, "No cross-checks recorded.")
		return 0
	}
	for _, r := range rows {
		landed := r.LandedSHA
		if landed == "" {
			landed = "pending"
		}
		_, _ = fmt.Fprintf(stdout, "%-19s  %-16s  %-34s  passes=%d  p2=%db/%dm  fixed=%d  $%.4f  %.0fs  landed=%s  (%s)\n",
			r.CheckID, r.Repo, r.Branch, r.PassesRun, r.Pass2Blocking, r.Pass2Minor, r.FixedCount, r.EstCostUSD, r.DurationSec, landed, r.Outcome)
	}
	return 0
}

func runCrossCheckLinkCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("h2go crosscheck link", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "Path to charness.json")
	dbFlag := fs.String("db", "", "SQLite database path override")
	checkID := fs.String("id", "", "Explicit check_id to stamp")
	repo := fs.String("repo", "", "Repository name when stamping by --branch")
	branch := fs.String("branch", "", "Branch name when --id is omitted")
	landedSHA := fs.String("landed-sha", "", "Landed commit SHA")
	prURL := fs.String("pr-url", "", "Pull request URL or #number")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "h2go crosscheck link: unexpected positional arguments: %v\n", fs.Args())
		return 2
	}
	if strings.TrimSpace(*landedSHA) == "" && strings.TrimSpace(*prURL) == "" {
		_, _ = fmt.Fprintln(stderr, "h2go crosscheck link: --landed-sha and/or --pr-url is required")
		return 2
	}

	st, _, _, err := openCLIStore(*cfgPath, *dbFlag, "")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "h2go crosscheck link: %v\n", err)
		return 1
	}
	defer func() { _ = st.Close() }()

	n, err := st.StampCrossCheckLanded(ctx, *checkID, *repo, *branch, *landedSHA, *prURL)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "h2go crosscheck link: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "Stamped %d cross-check record(s).\n", n)
	return 0
}

func runCrossCheckResolveCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("h2go crosscheck resolve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "Path to charness.json")
	dbFlag := fs.String("db", "", "SQLite database path override")
	findingID := fs.String("finding-id", "", "Finding ID (`xcf-...`) to mark remediated")
	ref := fs.String("ref", "", "Remediation reference (e.g. AP-06, PR #36, harnesses/cine-base/guardrails.md)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "h2go crosscheck resolve: unexpected positional arguments: %v\n", fs.Args())
		return 2
	}
	if strings.TrimSpace(*findingID) == "" || strings.TrimSpace(*ref) == "" {
		_, _ = fmt.Fprintln(stderr, "h2go crosscheck resolve: --finding-id and --ref are required")
		return 2
	}
	st, _, _, err := openCLIStore(*cfgPath, *dbFlag, "")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "h2go crosscheck resolve: %v\n", err)
		return 1
	}
	defer func() { _ = st.Close() }()

	if err := st.ResolveCrossCheckGap(ctx, *findingID, *ref); err != nil {
		_, _ = fmt.Fprintf(stderr, "h2go crosscheck resolve: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "Resolved %s -> %s\n", strings.TrimSpace(*findingID), strings.TrimSpace(*ref))
	return 0
}

func runCrossCheckInspectConvCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("h2go crosscheck inspect-conv", flag.ContinueOnError)
	fs.SetOutput(stderr)
	brainRoot := fs.String("brain-root", crosscheck.DefaultBrainRoot(), "Antigravity brain root directory")
	convID := fs.String("conv", "", "Parent Antigravity conversation ID to scan for Pass 2/3 subagents (required)")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "h2go crosscheck inspect-conv: unexpected positional arguments: %v\n", fs.Args())
		return 2
	}
	if strings.TrimSpace(*convID) == "" {
		_, _ = fmt.Fprintln(stderr, "h2go crosscheck inspect-conv: --conv <conversation-id> is required")
		return 2
	}
	subs, err := crosscheck.ScanParentSubagents(config.ResolveHomeOrConfigPath("", *brainRoot), *convID)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "h2go crosscheck inspect-conv: %v\n", err)
		return 1
	}
	if *asJSON {
		enc, _ := json.MarshalIndent(subs, "", "  ")
		_, _ = fmt.Fprintln(stdout, string(enc))
		return 0
	}
	for i, s := range subs {
		_, _ = fmt.Fprintf(stdout, "%2d. [pass %d] %-28s  id=%s  models=%s  tok=%d/%d  calls=%d  $%.4f  %.1fs\n",
			i+1, s.PassNum, s.Role, s.ConversationID, strings.Join(s.Telemetry.Models, ","),
			s.Telemetry.InputTokens, s.Telemetry.OutputTokens, s.Telemetry.ToolCalls,
			s.Telemetry.EstCostUSD, s.Telemetry.DurationSec)
	}
	return 0
}

// stampMergedCrossChecks best-effort stamps `landed_sha` and `pr_url` onto any
// matching unlanded `review_crosschecks` rows when `h2go gdrive apply --merge`
// / `h2go land` merges a branch.
func stampMergedCrossChecks(ctx context.Context, cfgPath, dbPath string, results []v3drive.ApplyResult) {
	hasMerged := false
	for _, r := range results {
		if r.Merged {
			hasMerged = true
			break
		}
	}
	if !hasMerged {
		return
	}
	st, _, _, err := openCLIStore(cfgPath, dbPath, "")
	if err != nil {
		return
	}
	defer func() { _ = st.Close() }()
	for _, r := range results {
		if !r.Merged {
			continue
		}
		_, _ = st.StampCrossCheckLanded(ctx, "", r.Package.Repo, r.Branch, r.AppliedHEAD, r.PRURL)
	}
}
