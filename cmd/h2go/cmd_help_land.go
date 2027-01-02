package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bdkaizer/cine-harness2go/internal/config"
	"github.com/bdkaizer/cine-harness2go/internal/v3drive"
)

// runHelpCmd implements `h2go help` (top-level command summary) and
// `h2go help <command> [subcommand]` (full parameter/flag reference for any
// single-level or multi-subcommand CLI command, written cleanly to stdout).
func runHelpCmd(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	// Strip leading/trailing -h / --help / help tokens so `h2go help land` and `h2go help gdrive land` work identically.
	var topic []string
	for _, a := range args {
		t := strings.TrimSpace(a)
		if t == "" || t == "-h" || t == "--help" || t == "help" {
			continue
		}
		if strings.HasPrefix(t, "_") {
			_, _ = fmt.Fprintf(stderr, "h2go help: unknown command %q\n\n", t)
			printUsage(stderr)
			return 2
		}
		topic = append(topic, t)
	}
	if len(topic) == 0 {
		printUsage(stdout)
		return 0
	}

	cmd := topic[0]

	// Special zero-flag subcommand `config schema`:
	if cmd == "config" && len(topic) >= 2 && topic[1] == "schema" {
		_, _ = fmt.Fprintln(stdout, "Usage: h2go config schema")
		_, _ = fmt.Fprintln(stdout, "")
		_, _ = fmt.Fprintln(stdout, "Emit the JSON Schema document describing charness.json to stdout.")
		return 0
	}

	// Multi-subcommand groups: when invoked as `h2go help <group>` with no subcommand,
	// print the group summary AND every subcommand's parameter details so the user
	// gets full parameter details in one shot.
	if len(topic) == 1 {
		if subs := subcommandsForGroup(cmd); len(subs) > 0 {
			if code := dispatchCommandHelp(ctx, []string{cmd, "--help"}, stdin, stdout, stderr); code != 0 {
				return code
			}
			for _, sub := range subs {
				_, _ = fmt.Fprintln(stdout, "")
				_, _ = fmt.Fprintf(stdout, "--- %s %s ---\n", canonicalGroupName(cmd), sub)
				if cmd == "config" && sub == "schema" {
					_, _ = fmt.Fprintln(stdout, "Usage: h2go config schema")
					_, _ = fmt.Fprintln(stdout, "  Emit the JSON Schema document describing charness.json.")
					continue
				}
				_ = dispatchCommandHelp(ctx, []string{cmd, sub, "--help"}, stdin, stdout, stderr)
			}
			return 0
		}
	}

	// Single command (`h2go help work`, `h2go help land`) or specific subcommand (`h2go help gdrive land`).
	probeArgs := append(slices.Clone(topic), "--help")
	return dispatchCommandHelp(ctx, probeArgs, stdin, stdout, stderr)
}

func canonicalGroupName(cmd string) string {
	if cmd == "drive" {
		return "gdrive"
	}
	return cmd
}

func subcommandsForGroup(cmd string) []string {
	switch cmd {
	case "gdrive", "drive":
		return []string{"land", "status", "sync", "pack", "export", "apply", "graph-sync"}
	case "gemvm":
		return []string{"pack", "ingest", "land", "status", "integrate"}
	case "vm":
		return []string{"boot", "status", "next", "start", "export", "vocab", "impact", "plan", "backlog", "audit", "cg-explore", "gopls-mcp"}
	case "config":
		return []string{"init", "install", "validate", "show", "schema", "mcp-snippet"}
	case "db":
		return []string{"migrate", "status", "backup", "restore", "lessons"}
	case "eval":
		return []string{"list", "inspect", "compare", "lessons", "diagnose", "utility"}
	case "promote":
		return []string{"list", "plan", "show", "apply", "rollback", "history"}
	case "node":
		return []string{"post", "plan", "run", "cancel", "status", "ingest", "messages"}
	case "mainline":
		return []string{"candidates", "run", "reconcile"}
	case "crosscheck":
		return []string{"record", "stats", "gaps", "list", "link", "resolve", "inspect-conv"}
	case "approve":
		return nil // runApproveCmd prints usage + flags in one FlagSet
	default:
		return nil
	}
}

// dispatchCommandHelp invokes `dispatch` with `--help` appended, routing both
// stdout and FlagSet stderr usage output to `stdout` when `code == 0`, while
// writing error output to `stderr` when `code != 0`.
func dispatchCommandHelp(ctx context.Context, argsWithHelp []string, stdin io.Reader, stdout, stderr io.Writer) int {
	var buf strings.Builder
	code := dispatch(ctx, argsWithHelp, stdin, &buf, &buf)
	if code == 0 {
		_, _ = io.WriteString(stdout, buf.String())
	} else {
		_, _ = io.WriteString(stderr, buf.String())
	}
	return code
}

// isSubcommandHelp handles `<group> help [subcmd]` inside subcommand routers
// (`h2go gdrive help land`, `h2go gemvm help pack`, etc.).
func isSubcommandHelp(group string, args []string, ctx context.Context, stdout, stderr io.Writer) (handled bool, code int) {
	if len(args) >= 2 && args[0] == "help" {
		return true, runHelpCmd(ctx, append([]string{group}, args[1:]...), strings.NewReader(""), stdout, stderr)
	}
	return false, 0
}

// runLandCmd implements top-level `h2go land`: automatically inspects pending
// `.patch` packages in the Workflow v3 outbox (`~/gdrive/gem/git/out/`) and
// routes to:
//   - `h2go gemvm land` when any pending patch came from a Gemini VM session
//     (has a `<stem>.result.json` sidecar or a `dispatch_id`/`brief_id` in `<stem>.meta.json`,
//     or when GemVM-specific flags like `--skip-verify` / `--db` are passed),
//     so SQLite run verification, FTS5 lesson indexing, brief cleanup, and DB backup run automatically; or
//   - `h2go gdrive land` (`h2go gdrive apply --merge --pack`) for fast local Gram
//     `gem-export` patches that have no VM dispatch telemetry.
//
// Callers may also force either path explicitly via `--mode=auto|gdrive|gemvm`.
func runLandCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if wantsLandHelp(args) {
		printLandHelp(stdout)
		return 0
	}

	mode, outDirHint, repoHint, cfgHint, forwarded, err := extractLandRoutingFlags(args)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "h2go land: %v\n", err)
		return 2
	}

	switch mode {
	case "gdrive", "drive":
		return runGDriveApplyWithDefaults(ctx, forwarded, true, true, "h2go gdrive land", stdout, stderr)
	case "gemvm", "vm":
		return runGemVMLandCmd(ctx, forwarded, stdout, stderr)
	case "auto", "":
		// Auto-detect from flags and pending outbox files.
	default:
		_, _ = fmt.Fprintf(stderr, "h2go land: invalid --mode %q (want auto, gdrive, or gemvm)\n", mode)
		return 2
	}

	// If caller passed GemVM-specific flags (e.g. --skip-verify, --db, --llm-judge),
	// always route directly to `h2go gemvm land` even if the outbox is empty or has warnings.
	if hasGemVMOnlyFlags(forwarded) {
		return runGemVMLandCmd(ctx, forwarded, stdout, stderr)
	}

	inboxDir := resolveLandOutboxDir(cfgHint, outDirHint)
	if outboxHasGemVMArtifacts(inboxDir, repoHint) {
		_, _ = fmt.Fprintf(stderr, "[land] detected Gemini VM dispatch artifacts in %s -> routing to `h2go gemvm land`\n", inboxDir)
		return runGemVMLandCmd(ctx, forwarded, stdout, stderr)
	}
	return runGDriveApplyWithDefaults(ctx, forwarded, true, true, "h2go land", stdout, stderr)
}

func wantsLandHelp(args []string) bool {
	if len(args) > 0 && args[0] == "help" {
		return true
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		if a == "-h" || a == "--help" {
			return true
		}
		// Skip value token of string flags so `--branch help` never mis-triggers help.
		if landFlagTakesValue(a) && i+1 < len(args) {
			i++
		}
	}
	return false
}

func landFlagTakesValue(arg string) bool {
	if !strings.HasPrefix(arg, "-") || strings.Contains(arg, "=") {
		return false
	}
	switch strings.TrimLeft(arg, "-") {
	case "mode", "inbox", "out-dir", "repos", "repos-root", "repo", "branch",
		"config", "db", "log", "owner", "clone-proto", "workspace-tar",
		"gem-apply-bin", "static-audit-mode", "judge-model", "llm-judge-gate",
		"pack-out", "pack-scip-out", "pack-max-bytes", "pack-repos-list", "graph-sync-bin":
		return true
	default:
		return false
	}
}

func printLandHelp(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: h2go land [flags]")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Smart Workflow v3 landing command:")
	_, _ = fmt.Fprintln(w, "  • Local Gram patches (no VM dispatch sidecars): runs `h2go gdrive land` (`h2go gdrive apply --merge --pack`).")
	_, _ = fmt.Fprintln(w, "  • Gemini VM patches (`.result.json` or `dispatch_id` in `.meta.json`): runs `h2go gemvm land`")
	_, _ = fmt.Fprintln(w, "    (local CI verify + SQLite/FTS5 ingest + brief cleanup + DB backup + `gdrive apply --merge --pack`).")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Routing & Common Flags:")
	_, _ = fmt.Fprintln(w, "  --mode string")
	_, _ = fmt.Fprintln(w, "    \tLanding route: auto (default), gdrive (fast apply+merge+pack), or gemvm (SQLite ingest+verify+merge+pack)")
	_, _ = fmt.Fprintln(w, "  --config string")
	_, _ = fmt.Fprintln(w, "    \tOptional path to charness.json")
	_, _ = fmt.Fprintln(w, "  --inbox string / --out-dir string")
	_, _ = fmt.Fprintln(w, "    \tGoogle Drive outbound patch directory (default ~/gdrive/gem/git/out)")
	_, _ = fmt.Fprintln(w, "  --repos string / --repos-root string")
	_, _ = fmt.Fprintln(w, "    \tParent directory containing local git repositories (default ~/cine)")
	_, _ = fmt.Fprintln(w, "  --repo string")
	_, _ = fmt.Fprintln(w, "    \tApply/land patches only for this repository name")
	_, _ = fmt.Fprintln(w, "  --merge")
	_, _ = fmt.Fprintln(w, "    \tCreate and squash-merge a GitHub PR via gh CLI after pushing (default true; pass --merge=false for push-only)")
	_, _ = fmt.Fprintln(w, "  --pack")
	_, _ = fmt.Fprintln(w, "    \tRepack workspace/SCIP archives, sync Drive assets, and refresh SQLite SpannerCG after merge (default true)")
	_, _ = fmt.Fprintln(w, "  --dry-run")
	_, _ = fmt.Fprintln(w, "    \tPreview landing without mutating repositories or deleting outbox files")
	_, _ = fmt.Fprintln(w, "  --no-push")
	_, _ = fmt.Fprintln(w, "    \tApply locally without pushing, merging, packing, or deleting patch files")
	_, _ = fmt.Fprintln(w, "  --keep")
	_, _ = fmt.Fprintln(w, "    \tKeep .patch and .meta.json files in outbox after pushing")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "See `h2go help gdrive land` and `h2go help gemvm land` for route-specific flags.")
}

func extractLandRoutingFlags(args []string) (mode, outDir, repoFilter, cfgPath string, forwarded []string, err error) {
	mode = "auto"
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			forwarded = append(forwarded, args[i:]...)
			break
		}
		if arg == "--mode" || arg == "-mode" {
			if i+1 >= len(args) {
				return "", "", "", "", nil, errors.New("--mode requires a value (auto|gdrive|gemvm)")
			}
			mode = strings.ToLower(strings.TrimSpace(args[i+1]))
			i++
			continue
		}
		if strings.HasPrefix(arg, "-") {
			trimmed := strings.TrimLeft(arg, "-")
			if name, val, hasEq := strings.Cut(trimmed, "="); hasEq {
				if name == "mode" {
					mode = strings.ToLower(strings.TrimSpace(val))
					continue
				}
				forwarded = append(forwarded, arg)
				switch name {
				case "inbox", "out-dir":
					outDir = val
				case "repo":
					repoFilter = val
				case "config":
					cfgPath = val
				}
				continue
			}

			forwarded = append(forwarded, arg)
			switch trimmed {
			case "inbox", "out-dir":
				if i+1 < len(args) {
					outDir = args[i+1]
					forwarded = append(forwarded, args[i+1])
					i++
				}
			case "repo":
				if i+1 < len(args) {
					repoFilter = args[i+1]
					forwarded = append(forwarded, args[i+1])
					i++
				}
			case "config":
				if i+1 < len(args) {
					cfgPath = args[i+1]
					forwarded = append(forwarded, args[i+1])
					i++
				}
			default:
				if landFlagTakesValue(arg) && i+1 < len(args) {
					forwarded = append(forwarded, args[i+1])
					i++
				}
			}
			continue
		}
		forwarded = append(forwarded, arg)
	}
	return mode, strings.TrimSpace(outDir), strings.TrimSpace(repoFilter), strings.TrimSpace(cfgPath), forwarded, nil
}

func resolveLandOutboxDir(cfgPath, explicitOutDir string) string {
	if explicitOutDir != "" {
		return config.ResolveHomeOrConfigPath("", explicitOutDir)
	}
	if env := strings.TrimSpace(os.Getenv("GEM_GIT_OUT_DIR")); env != "" {
		return config.ResolveHomeOrConfigPath("", env)
	}
	if env := strings.TrimSpace(os.Getenv("GEM_GIT_DIR")); env != "" {
		return config.ResolveHomeOrConfigPath("", env)
	}
	if projCfg, baseDir, _, err := loadCLIProjectConfig(cfgPath); err == nil && strings.TrimSpace(projCfg.GemVM.OutDir) != "" {
		return config.ResolveHomeOrConfigPath(baseDir, projCfg.GemVM.OutDir)
	}
	return filepath.Join(v3drive.DefaultGemRoot(), "git", "out")
}

// outboxHasGemVMArtifacts scans outboxDir entries directly (never aborting on an
// unrelated malformed filename) and returns true when any pending `.patch`
// matching repoFilter carries a `<stem>.result.json` sidecar or a non-empty
// `dispatch_id` / `brief_id` in `<stem>.meta.json`.
func outboxHasGemVMArtifacts(outboxDir, repoFilter string) bool {
	entries, err := os.ReadDir(outboxDir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), v3drive.PatchExt) {
			continue
		}
		stem := strings.TrimSuffix(entry.Name(), v3drive.PatchExt)
		if repoFilter != "" {
			repoPart, _, ok := strings.Cut(stem, "__")
			if !ok || repoPart != repoFilter {
				continue
			}
		}
		resultPath := filepath.Join(outboxDir, stem+".result.json")
		if st, sErr := os.Stat(resultPath); sErr == nil && !st.IsDir() {
			return true
		}
		metaPath := filepath.Join(outboxDir, stem+v3drive.MetaExt)
		if raw, rErr := os.ReadFile(metaPath); rErr == nil {
			var probe struct {
				DispatchID string `json:"dispatch_id"`
				BriefID    string `json:"brief_id"`
			}
			if json.Unmarshal(raw, &probe) == nil {
				if strings.TrimSpace(probe.DispatchID) != "" || strings.TrimSpace(probe.BriefID) != "" {
					return true
				}
			}
		}
	}
	return false
}

func hasGemVMOnlyFlags(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		if !strings.HasPrefix(a, "-") {
			continue
		}
		name := strings.TrimLeft(a, "-")
		hasEq := false
		if idx := strings.IndexByte(name, '='); idx >= 0 {
			name = name[:idx]
			hasEq = true
		}
		switch name {
		case "db", "skip-verify", "reverify", "llm-judge", "fail-first-judge",
			"judge-model", "llm-judge-gate", "static-audit-mode", "workspace-tar",
			"gem-apply-bin", "keep-brief", "keep-results", "force", "no-backup", "offline", "json":
			return true
		}
		if !hasEq && landFlagTakesValue(a) && i+1 < len(args) {
			i++
		}
	}
	return false
}
