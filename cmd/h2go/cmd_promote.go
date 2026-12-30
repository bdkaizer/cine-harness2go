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

	"github.com/bdkaizer/cine-harness2go/internal/config"
	"github.com/bdkaizer/cine-harness2go/internal/core/eval"
	"github.com/bdkaizer/cine-harness2go/internal/core/migrate"
	"github.com/bdkaizer/cine-harness2go/internal/core/promote"
	"github.com/bdkaizer/cine-harness2go/internal/core/proposer"
	"github.com/bdkaizer/cine-harness2go/internal/core/spec"
	"github.com/bdkaizer/cine-harness2go/internal/core/store"
	"github.com/bdkaizer/cine-harness2go/internal/quota"
	"github.com/bdkaizer/cine-harness2go/internal/syncx"
)

func runPromoteCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if handled, code := isSubcommandHelp("promote", args, ctx, stdout, stderr); handled {
		return code
	}
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		_, _ = fmt.Fprintln(stdout, "Usage: h2go promote <list|plan|show|apply|rollback|history> [flags]")
		return 0
	}
	sub := args[0]
	rest := args[1:]

	switch sub {
	case "list":
		fs := flag.NewFlagSet("h2go promote list", flag.ContinueOnError)
		fs.SetOutput(stderr)
		cfgPath := fs.String("config", "", "Path to charness.json")
		libRoot := fs.String("library", "", "Optional library directory (defaults to scanning all runs/library/*)")
		judgedPath := fs.String("judged", "", "Optional judged.json to join scores")
		targetHarness := fs.String("target-harness", "", "Target base harness override")
		includeConfounded := fs.Bool("include-confounded", false, "Include confounded edits in eligible candidates")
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
		pol := policyFromConfig(projCfg, baseDir, *targetHarness, "", *includeConfounded, nil, nil)
		cands, err := collectLessonsForPromote(projCfg, baseDir, *libRoot, *judgedPath, pol)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		filtered := promote.FilterCandidates(cands, pol)
		if *asJSON {
			enc, _ := json.MarshalIndent(filtered, "", "  ")
			_, _ = fmt.Fprintln(stdout, string(enc))
			return 0
		}
		_, _ = fmt.Fprintf(stdout, "Eligible for promotion to %s: %d (skipped %d)\n\n",
			pol.TargetHarness, len(filtered.Eligible), len(filtered.Skipped))
		for _, c := range filtered.Eligible {
			_, _ = fmt.Fprintf(stdout, "  [ELIGIBLE] %s  (conf=%s, files=%d)\n             lesson: %s\n",
				c.ID, c.ConfidenceLevel, len(c.ModifiedFiles), c.Lesson)
		}
		if len(filtered.Skipped) > 0 {
			_, _ = fmt.Fprintln(stdout, "")
			for _, sk := range filtered.Skipped {
				_, _ = fmt.Fprintf(stdout, "  [SKIPPED]  %s  (%s)\n", sk.ID, sk.Reason)
			}
		}
		return 0

	case "plan":
		fs := flag.NewFlagSet("h2go promote plan", flag.ContinueOnError)
		fs.SetOutput(stderr)
		cfgPath := fs.String("config", "", "Path to charness.json")
		libRoot := fs.String("library", "", "Optional library directory")
		judgedPath := fs.String("judged", "", "Optional judged.json")
		targetHarness := fs.String("target-harness", "", "Target base harness directory")
		mode := fs.String("mode", "", "Staging mode: direct | curator (defaults to config promote.mode)")
		idsCSV := fs.String("ids", "", "Optional comma-separated lesson or task IDs to include")
		filesCSV := fs.String("files", "", "Optional comma-separated harness file paths to copy (direct mode)")
		includeConfounded := fs.Bool("include-confounded", false, "Include confounded component edits")
		offline := fs.Bool("offline", false, "Skip OAuth requirement for curator mode (testing)")
		asJSON := fs.Bool("json", false, "Emit proposal JSON")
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
		pol := policyFromConfig(projCfg, baseDir, *targetHarness, *mode, *includeConfounded, parseCSV(*idsCSV), parseCSV(*filesCSV))
		cands, err := collectLessonsForPromote(projCfg, baseDir, *libRoot, *judgedPath, pol)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		filtered := promote.FilterCandidates(cands, pol)
		if len(filtered.Eligible) == 0 {
			_, _ = fmt.Fprintf(stderr, "error: zero eligible lessons matched promotion policy (%d skipped)\n", len(filtered.Skipped))
			return 1
		}

		rt := projCfg.ToRuntime(baseDir)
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
			ch, cErr := proposer.NewAgyChannel(proposer.AgyOptions{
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
			if cErr != nil {
				_, _ = fmt.Fprintf(stderr, "error: %v\n", cErr)
				return 1
			}
			curatorCh = ch
		}

		prop, err := promote.StageProposal(ctx, promote.StageOptions{
			PromotionsRoot: promoRoot,
			Policy:         pol,
			Candidates:     filtered.Eligible,
			Curator:        curatorCh,
		})
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		syncPromotionToStore(ctx, *cfgPath, prop, "")
		if *asJSON {
			enc, _ := json.MarshalIndent(prop, "", "  ")
			_, _ = fmt.Fprintln(stdout, string(enc))
			return 0
		}
		_, _ = fmt.Fprintf(stdout, "Staged promotion proposal: %s (mode=%s, valid=%v)\n", prop.ID, prop.Mode, prop.Validation.Valid)
		_, _ = fmt.Fprintf(stdout, "  target:    %s\n", prop.TargetHarness)
		_, _ = fmt.Fprintf(stdout, "  always-on: %d -> %d / %d bytes\n",
			prop.Validation.AlwaysOnBytesBefore, prop.Validation.AlwaysOnBytesAfter, prop.Validation.AlwaysOnBudgetBytes)
		_, _ = fmt.Fprintf(stdout, "  files:     %d changed\n", len(prop.Diffs))
		for _, d := range prop.Diffs {
			_, _ = fmt.Fprintf(stdout, "    [%s] %s (%+d B)\n", d.Status, d.Path, d.BytesDelta)
		}
		if !prop.Validation.Valid {
			for _, ve := range prop.Validation.Errors {
				_, _ = fmt.Fprintf(stderr, "  VALIDATION ERROR: %s\n", ve)
			}
			return 2
		}
		_, _ = fmt.Fprintf(stdout, "\nReview diff:  h2go promote show %s\nApply change: h2go promote apply %s\n", prop.ID, prop.ID)
		return 0

	case "show":
		fs := flag.NewFlagSet("h2go promote show", flag.ContinueOnError)
		fs.SetOutput(stderr)
		cfgPath := fs.String("config", "", "Path to charness.json")
		asJSON := fs.Bool("json", false, "Emit proposal JSON")
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			return 2
		}
		if fs.NArg() < 1 {
			_, _ = fmt.Fprintln(stderr, "error: provide <promo-id>")
			return 2
		}
		projCfg, baseDir, _, err := loadCLIProjectConfig(*cfgPath)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		promoRoot := filepath.Join(projCfg.ToRuntime(baseDir).RunsDir, "promotions")
		prop, err := promote.LoadProposal(promoRoot, fs.Arg(0))
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		if *asJSON {
			enc, _ := json.MarshalIndent(prop, "", "  ")
			_, _ = fmt.Fprintln(stdout, string(enc))
			return 0
		}
		_, _ = fmt.Fprintf(stdout, "Proposal %s  status=%s  mode=%s  valid=%v\nTarget: %s\nAlways-on: %d -> %d / %d bytes\n\n",
			prop.ID, prop.Status, prop.Mode, prop.Validation.Valid, prop.TargetHarness,
			prop.Validation.AlwaysOnBytesBefore, prop.Validation.AlwaysOnBytesAfter, prop.Validation.AlwaysOnBudgetBytes)
		if prop.Rationale != "" {
			_, _ = fmt.Fprintf(stdout, "Rationale:\n%s\n\n", prop.Rationale)
		}
		if rawDiff, rErr := os.ReadFile(prop.DiffPath); rErr == nil {
			_, _ = fmt.Fprintln(stdout, string(rawDiff))
		}
		return 0

	case "apply":
		fs := flag.NewFlagSet("h2go promote apply", flag.ContinueOnError)
		fs.SetOutput(stderr)
		cfgPath := fs.String("config", "", "Path to charness.json")
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			return 2
		}
		if fs.NArg() < 1 {
			_, _ = fmt.Fprintln(stderr, "error: provide <promo-id>")
			return 2
		}
		projCfg, baseDir, _, err := loadCLIProjectConfig(*cfgPath)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		promoRoot := filepath.Join(projCfg.ToRuntime(baseDir).RunsDir, "promotions")
		prop, err := promote.ApplyProposal(ctx, promoRoot, fs.Arg(0))
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		syncPromotionToStore(ctx, *cfgPath, prop, "apply")
		_, _ = fmt.Fprintf(stdout, "Applied %s to %s (%d file(s), always-on=%d B)\nBackup: %s\n",
			prop.ID, prop.TargetHarness, len(prop.Diffs), prop.Validation.AlwaysOnBytesAfter, prop.BackupHarnessDir)
		return 0

	case "rollback":
		fs := flag.NewFlagSet("h2go promote rollback", flag.ContinueOnError)
		fs.SetOutput(stderr)
		cfgPath := fs.String("config", "", "Path to charness.json")
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			return 2
		}
		if fs.NArg() < 1 {
			_, _ = fmt.Fprintln(stderr, "error: provide <promo-id>")
			return 2
		}
		projCfg, baseDir, _, err := loadCLIProjectConfig(*cfgPath)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		promoRoot := filepath.Join(projCfg.ToRuntime(baseDir).RunsDir, "promotions")
		prop, err := promote.RollbackProposal(promoRoot, fs.Arg(0))
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		syncPromotionToStore(ctx, *cfgPath, prop, "rollback")
		_, _ = fmt.Fprintf(stdout, "Rolled back %s: restored %s from %s\n", prop.ID, prop.TargetHarness, prop.BackupHarnessDir)
		return 0

	case "history":
		fs := flag.NewFlagSet("h2go promote history", flag.ContinueOnError)
		fs.SetOutput(stderr)
		cfgPath := fs.String("config", "", "Path to charness.json")
		asJSON := fs.Bool("json", false, "Emit JSON")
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
		promoRoot := filepath.Join(projCfg.ToRuntime(baseDir).RunsDir, "promotions")
		props, err := promote.ListProposals(promoRoot)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		if *asJSON {
			enc, _ := json.MarshalIndent(props, "", "  ")
			_, _ = fmt.Fprintln(stdout, string(enc))
			return 0
		}
		for _, p := range props {
			_, _ = fmt.Fprintf(stdout, "%-26s status=%-11s mode=%-7s valid=%-5v files=%d always_on=%dB\n",
				p.ID, p.Status, p.Mode, p.Validation.Valid, len(p.Diffs), p.Validation.AlwaysOnBytesAfter)
		}
		return 0

	default:
		_, _ = fmt.Fprintf(stderr, "h2go promote: unknown action %q (expected list|plan|show|apply|rollback|history)\n", sub)
		return 2
	}
}

func policyFromConfig(
	projCfg config.ProjectConfig,
	baseDir, targetOverride, modeOverride string,
	includeConfounded bool,
	selectedIDs, selectedFiles []string,
) promote.Policy {
	target := strings.TrimSpace(targetOverride)
	if target == "" {
		target = config.ResolveConfigPath(baseDir, projCfg.Promote.TargetHarness)
	}
	mode := strings.TrimSpace(modeOverride)
	if mode == "" {
		mode = projCfg.Promote.Mode
	}
	if mode == "" {
		mode = "direct"
	}
	return promote.Policy{
		TargetHarness:       target,
		Mode:                mode,
		MinScoreFrac:        projCfg.Promote.MinScoreFrac,
		RequireCIPass:       projCfg.Promote.RequireCIPass,
		RequireCleanStatic:  projCfg.Promote.RequireCleanStatic,
		RequireLLMJudgePass: projCfg.Promote.RequireLLMJudgePass,
		MaxBlockingFindings: projCfg.Promote.MaxBlockingFindings,
		AllowedVerdicts:     projCfg.Promote.AllowedVerdicts,
		MinConfidence:       projCfg.Promote.MinConfidence,
		AlwaysOnBudgetBytes: projCfg.Promote.AlwaysOnBudgetBytes,
		ExcludePaths:        projCfg.Promote.ExcludePaths,
		IncludeConfounded:   includeConfounded,
		SelectedIDs:         selectedIDs,
		SelectedFiles:       selectedFiles,
	}
}

func collectLessonsForPromote(
	projCfg config.ProjectConfig,
	baseDir, libRoot, judgedPath string,
	pol promote.Policy,
) ([]eval.LessonCandidate, error) {
	if strings.TrimSpace(libRoot) != "" {
		return eval.ExtractLessons(eval.ExtractLessonsOptions{
			LibraryRoot:  libRoot,
			JudgedPath:   judgedPath,
			BaseHarness:  pol.TargetHarness,
			ExcludePaths: pol.ExcludePaths,
		})
	}
	rt := projCfg.ToRuntime(baseDir)
	libs, err := eval.DiscoverLibraries(rt.RunsDir)
	if err != nil {
		return nil, err
	}
	var all []eval.LessonCandidate
	for _, lb := range libs {
		jp := judgedPath
		if jp == "" {
			// Best-effort match to adapt/<suite>-agy-agg<k>[-<tag>]/judged.json.
			jp = matchJudgedForLibrary(rt.RunsDir, lb)
		}
		got, eErr := eval.ExtractLessons(eval.ExtractLessonsOptions{
			LibraryRoot:  lb.Path,
			JudgedPath:   jp,
			BaseHarness:  pol.TargetHarness,
			Suite:        lb.Suite,
			ExcludePaths: pol.ExcludePaths,
		})
		if eErr == nil {
			all = append(all, got...)
		}
	}
	return all, nil
}

func matchJudgedForLibrary(runsDir string, lb eval.LibrarySummary) string {
	// e.g. suite="cine-fx", variant="k1-agy-helium" -> adapt/cine-fx-agy-agg1-helium/judged.json
	adaptDir := filepath.Join(runsDir, "adapt")
	entries, err := os.ReadDir(adaptDir)
	if err != nil {
		return ""
	}
	var tagSuffix string
	if idx := strings.Index(lb.Variant, "-agy-"); idx >= 0 {
		tagSuffix = lb.Variant[idx+len("-agy"):] // "-helium"
	}
	for _, ent := range entries {
		if !ent.IsDir() || !strings.HasPrefix(ent.Name(), lb.Suite+"-") {
			continue
		}
		if tagSuffix != "" && !strings.HasSuffix(ent.Name(), tagSuffix) {
			continue
		}
		cand := filepath.Join(adaptDir, ent.Name(), "judged.json")
		if st, sErr := os.Stat(cand); sErr == nil && st.Mode().IsRegular() {
			return cand
		}
	}
	return ""
}

func syncPromotionToStore(ctx context.Context, cfgPath string, prop promote.Proposal, ledgerAction string) {
	st, projCfg, baseDir, err := openCLIStore(cfgPath, "", "")
	if err != nil {
		return
	}
	defer func() { _ = st.Close() }()
	_ = migrate.UpsertPromotion(ctx, st, prop)
	if ledgerAction != "" {
		changed := make([]string, 0, len(prop.Diffs))
		for _, d := range prop.Diffs {
			changed = append(changed, d.Path)
		}
		alwaysOn := prop.Validation.AlwaysOnBytesAfter
		if ledgerAction == "rollback" {
			alwaysOn = prop.Validation.AlwaysOnBytesBefore
		}
		_ = st.UpsertPromotionLedger(ctx, store.PromotionLedgerRecord{
			Timestamp:     prop.UpdatedAt,
			Action:        ledgerAction,
			ProposalID:    prop.ID,
			TargetHarness: prop.TargetHarness,
			Mode:          prop.Mode,
			LessonIDs:     prop.LessonIDs,
			ChangedFiles:  changed,
			AlwaysOnBytes: alwaysOn,
		})
		if ledgerAction == "apply" {
			for _, lid := range prop.LessonIDs {
				_ = st.MarkLessonPromoted(ctx, lid, prop.ID)
			}
		}
		rt := projCfg.ToRuntime(baseDir)
		if rt.DBBackupDir != "" {
			_, _ = st.BackupTo(ctx, rt.DBBackupDir, rt.DBBackupKeep)
		}
	}
}
