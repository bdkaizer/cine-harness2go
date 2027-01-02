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
	"github.com/bdkaizer/cine-harness2go/internal/v3drive"
)

func runGDriveCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if handled, code := isSubcommandHelp("gdrive", args, ctx, stdout, stderr); handled {
		return code
	}
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		printGDriveUsage(stdout)
		return 0
	}
	sub := args[0]
	rest := args[1:]

	switch sub {
	case "land":
		return runGDriveLandCmd(ctx, rest, stdout, stderr)
	case "status":
		return runGDriveStatusCmd(ctx, rest, stdout, stderr)
	case "sync":
		return runGDriveSyncCmd(ctx, rest, stdout, stderr)
	case "sync-overlays":
		return runGDriveSyncOverlaysCmd(ctx, rest, stdout, stderr)
	case "pack":
		return runGDrivePackCmd(ctx, rest, stdout, stderr)
	case "export":
		return runGDriveExportCmd(ctx, rest, stdout, stderr)
	case "apply":
		return runGDriveApplyCmd(ctx, rest, stdout, stderr)
	case "graph-sync":
		return runGDriveGraphSyncCmd(ctx, rest, stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "h2go gdrive: unknown subcommand %q (expected land, status, sync, sync-overlays, pack, export, apply, graph-sync)\n", sub)
		return 2
	}
}

func printGDriveUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: h2go gdrive <land|status|sync|sync-overlays|pack|export|apply|graph-sync> [flags]")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Subcommands:")
	_, _ = fmt.Fprintln(w, "  land           Apply pending outbox patches, squash-merge PRs, repack workspace/SCIP, sync Drive, and refresh SQLite graph (`apply --merge --pack`)")
	_, _ = fmt.Fprintln(w, "  status         Inspect Google Drive (~/gdrive/gem/) asset drift, bundle sizes, HEAD freshness, and pending outbox")
	_, _ = fmt.Fprintln(w, "  sync           Push version-controlled Workflow v3 scripts, skills, and Markdown docs to ~/gdrive/gem/")
	_, _ = fmt.Fprintln(w, "  sync-overlays  Install untracked local AGENTS.md/.agents overlays & .git/info/exclude masks into segregated forks (gosmt-cmplt, goplus-cmplt)")
	_, _ = fmt.Fprintln(w, "  pack           Create rolling workspace/SCIP archives (--profile cine|goforge) and sync Drive assets (gem-pack)")
	_, _ = fmt.Fprintln(w, "  export         Export uncommitted local edits into ~/gdrive/gem/git/out/ without mutating .git (gem-export)")
	_, _ = fmt.Fprintln(w, "  apply          Apply pending outbox patches in FIFO order, push, and optionally merge/repack (gem-apply)")
	_, _ = fmt.Fprintln(w, "  graph-sync     Rebuild SCIP-overlaid local SQLite SpannerCG code graph (--profile cine|goforge) (cine-graph-sync)")
}

func detectSourceRepoRoot(cfgPath, reposRoot string) string {
	if _, baseDir, _, err := loadCLIProjectConfig(cfgPath); err == nil && baseDir != "" {
		if st, sErr := os.Stat(filepath.Join(baseDir, "internal", "v3drive", "assets", "sync-manifest.json")); sErr == nil && !st.IsDir() {
			return baseDir
		}
	}
	if strings.TrimSpace(reposRoot) != "" {
		cand := filepath.Join(reposRoot, "cine-harness2go")
		if st, sErr := os.Stat(filepath.Join(cand, "internal", "v3drive", "assets", "sync-manifest.json")); sErr == nil && !st.IsDir() {
			return cand
		}
	}
	if cwd, err := os.Getwd(); err == nil && cwd != "" {
		if st, sErr := os.Stat(filepath.Join(cwd, "internal", "v3drive", "assets", "sync-manifest.json")); sErr == nil && !st.IsDir() {
			return cwd
		}
	}
	return ""
}

func runGDriveStatusCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("h2go gdrive status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "Path to charness.json")
	gemRoot := fs.String("gem-root", v3drive.DefaultGemRoot(), "Google Drive gem root directory")
	reposRoot := fs.String("repos", v3drive.DefaultReposRoot(), "Parent directory containing local cine-family Git repositories")
	strict := fs.Bool("strict", false, "Exit non-zero when any asset is drifted/missing or archive exceeds 10 MB cap")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	effGemRoot := config.ResolveHomeOrConfigPath("", *gemRoot)
	effReposRoot := config.ResolveHomeOrConfigPath("", *reposRoot)
	srcRepo := detectSourceRepoRoot(*cfgPath, effReposRoot)

	rep, err := v3drive.InspectStatus(ctx, v3drive.DriveStatusOptions{
		GemRoot:        effGemRoot,
		ReposRoot:      effReposRoot,
		SourceRepoRoot: srcRepo,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	if *asJSON {
		enc, _ := json.MarshalIndent(rep, "", "  ")
		_, _ = fmt.Fprintln(stdout, string(enc))
	} else {
		_, _ = fmt.Fprintf(stdout, "Google Drive v3 Status: %s (accessible=%t)\n", rep.GemRoot, rep.MountAccessible)
		_, _ = fmt.Fprintf(stdout, "  assets: in_sync=%d drifted=%d missing=%d", rep.InSyncCount, rep.DriftedCount, rep.MissingCount)
		if rep.LastSyncCommit != "" || rep.LastSyncedAtUTC != "" {
			_, _ = fmt.Fprintf(stdout, " (last_sync=%s @ %s)", rep.LastSyncCommit, rep.LastSyncedAtUTC)
		}
		_, _ = fmt.Fprintln(stdout)
		for _, a := range rep.Assets {
			_, _ = fmt.Fprintf(stdout, "    [%-7s] %-38s sha256=%s\n", a.State, a.GDriveRel, a.WantSHA256[:12])
		}
		printArchiveLine(stdout, "workspace", rep.WorkspaceArchive)
		printArchiveLine(stdout, "scip", rep.SCIPArchive)
		printArchiveLine(stdout, "vm_binary", rep.VMBinaryArchive)
		_, _ = fmt.Fprintf(stdout, "  queues: pending_briefs=%d pending_patches=%d legacy_clutter=%d\n",
			len(rep.PendingBriefs), len(rep.PendingPatches), len(rep.LegacyClutter))
		if rep.LatestDBBackup != "" {
			_, _ = fmt.Fprintf(stdout, "  db_backup: %s (%.1f MB)\n", rep.LatestDBBackup, float64(rep.LatestDBBytes)/1e6)
		}
	}

	if *strict {
		if !rep.MountAccessible || !rep.AllAssetsInSync ||
			(rep.WorkspaceArchive.Exists && !rep.WorkspaceArchive.WithinCap) ||
			(rep.SCIPArchive.Exists && !rep.SCIPArchive.WithinCap) ||
			(rep.VMBinaryArchive.Exists && !rep.VMBinaryArchive.WithinCap) {
			return 1
		}
	}
	return 0
}

func printArchiveLine(w io.Writer, label string, st v3drive.ArchiveStatus) {
	if !st.Exists {
		_, _ = fmt.Fprintf(w, "  %-9s MISSING (%s)\n", label+":", st.Path)
		return
	}
	stale := ""
	if len(st.StaleRepos) > 0 {
		stale = " STALE=" + strings.Join(st.StaleRepos, ",")
	}
	_, _ = fmt.Fprintf(w, "  %-9s %.2f / %.2f MB (within_cap=%t, repos=%d)%s\n",
		label+":", float64(st.SizeBytes)/1e6, float64(st.MaxCapBytes)/1e6, st.WithinCap, st.RepoCount, stale)
}

func runGDriveSyncCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("h2go gdrive sync", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "Path to charness.json")
	gemRoot := fs.String("gem-root", v3drive.DefaultGemRoot(), "Google Drive gem root directory")
	sourceRepo := fs.String("source-repo", "", "Optional cine-harness2go repository root override (defaults to local checkout or embedded assets)")
	archiveLegacy := fs.Bool("archive-legacy", false, "Non-destructively move retired unversioned scripts/PDFs into <gem-root>/_archive/<YYYYMMDD>/")
	noVMBin := fs.Bool("no-vm-bin", false, "Skip building and publishing static linux/amd64 git/in/h2go-linux-amd64.xz")
	forceVMBin := fs.Bool("force-vm-bin", false, "Force rebuilding git/in/h2go-linux-amd64.xz even if HEAD commit & SHA match receipt")
	dryRun := fs.Bool("dry-run", false, "Preview actions without mutating Google Drive")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	effGemRoot := config.ResolveHomeOrConfigPath("", *gemRoot)
	srcRepo := strings.TrimSpace(*sourceRepo)
	if srcRepo == "" {
		srcRepo = detectSourceRepoRoot(*cfgPath, v3drive.DefaultReposRoot())
	} else {
		srcRepo = config.ResolveHomeOrConfigPath("", srcRepo)
	}

	logOut := stdout
	if *asJSON {
		logOut = io.Discard
	}
	res, err := v3drive.SyncAssets(ctx, v3drive.AssetSyncOptions{
		GemRoot:         effGemRoot,
		SourceRepoRoot:  srcRepo,
		PublishVMBinary: !*noVMBin,
		ForceVMBinary:   *forceVMBin,
		ArchiveLegacy:   *archiveLegacy,
		DryRun:          *dryRun,
		Out:             logOut,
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
	_, _ = fmt.Fprintf(stdout, "Synced Workflow v3 assets -> %s (source=%s, created=%d, updated=%d, unchanged=%d, archived=%d)\n",
		res.GemRoot, res.SourceMode, res.Created, res.Updated, res.Unchanged, len(res.ArchivedFiles))
	return 0
}

func runGDriveSyncOverlaysCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("h2go gdrive sync-overlays", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "Path to charness.json")
	reposRoot := fs.String("repos", v3drive.DefaultReposRoot(), "Parent directory containing local fork repositories")
	sourceRepo := fs.String("source-repo", "", "Optional cine-harness2go repository root override")
	reposCSV := fs.String("repo-filter", "", "Optional comma-separated subset of fork repos (default: gosmt-cmplt,goplus-cmplt)")
	dryRun := fs.Bool("dry-run", false, "Preview actions without mutating fork directories")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "sync-overlays: unexpected positional arguments: %v\n", fs.Args())
		return 2
	}

	effRepos := config.ResolveHomeOrConfigPath("", *reposRoot)
	srcRepo := strings.TrimSpace(*sourceRepo)
	if srcRepo == "" {
		srcRepo = detectSourceRepoRoot(*cfgPath, effRepos)
	} else {
		srcRepo = config.ResolveHomeOrConfigPath("", srcRepo)
	}

	logOut := stdout
	if *asJSON {
		logOut = io.Discard
	}
	res, err := v3drive.SyncForkOverlays(ctx, v3drive.ForkOverlayOptions{
		ReposRoot:      effRepos,
		SourceRepoRoot: srcRepo,
		Repos:          parseCSV(*reposCSV),
		DryRun:         *dryRun,
		Out:            logOut,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "sync-overlays: %v\n", err)
		return 1
	}
	if *asJSON {
		enc, _ := json.MarshalIndent(res, "", "  ")
		_, _ = fmt.Fprintln(stdout, string(enc))
		return 0
	}
	return 0
}

func runGDrivePackCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	defaultRepos := v3drive.DefaultReposRoot()
	defaultGem := v3drive.DefaultGemRoot()
	defaultOut := os.Getenv("GEM_PACK_OUT")
	if defaultOut == "" {
		defaultOut = filepath.Join(defaultGem, "git", "in", "cine-workspace.tar.gz")
	}
	defaultReposList := strings.TrimSpace(os.Getenv("GEM_REPOS_LIST"))
	if defaultReposList == "" {
		defaultReposList = strings.Join(v3drive.DefaultCineFamilyRepos(), ",")
	}
	defaultSCIPOut := strings.TrimSpace(os.Getenv("GEM_SCIP_OUT"))

	fs := flag.NewFlagSet("gem-pack", flag.ContinueOnError)
	fs.SetOutput(stderr)
	profile := fs.String("profile", "", "workspace profile preset: cine | goforge (sets default --repos-list, --out, and --scip-out when unset)")
	reposRoot := fs.String("repos", defaultRepos, "parent directory containing local Git repos (env: GEM_REPOS_DIR)")
	outPath := fs.String("out", defaultOut, "output rolling tar.gz archive path (env: GEM_PACK_OUT)")
	scipOut := fs.String("scip-out", defaultSCIPOut, "optional output tar.xz path for pre-built <repo>.scip indexes (env: GEM_SCIP_OUT)")
	scipBin := fs.String("scip-bin", "", "optional path to scip-go binary (default: PATH or ~/go/bin/scip-go)")
	maxBytes := fs.Int64("max-bytes", v3drive.DefaultMaxArchiveBytes, "fail if output archive exceeds this byte limit (default 10000000 for 10 MB GDrive MCP cap; 0 disables)")
	reposCSV := fs.String("repos-list", defaultReposList, `comma-separated list of repo names to pack (env: GEM_REPOS_LIST; pass "" to pack all git repos)`)
	noFetch := fs.Bool("no-fetch", false, "skip git fetch --prune --tags origin before bundling")
	noSyncAssets := fs.Bool("no-sync-assets", false, "skip syncing versioned Workflow v3 scripts/docs to Google Drive")
	noVMBin := fs.Bool("no-vm-bin", false, "skip building and publishing static linux/amd64 git/in/h2go-linux-amd64.xz")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "gem-pack: unexpected positional arguments: %v\n", fs.Args())
		return 2
	}
	if *maxBytes < 0 {
		_, _ = fmt.Fprintf(stderr, "gem-pack: --max-bytes must be >= 0, got %d\n", *maxBytes)
		return 2
	}

	visited := visitedFlags(fs)
	if strings.TrimSpace(*profile) != "" {
		prof, ok := v3drive.LookupWorkspaceProfile(*profile)
		if !ok {
			_, _ = fmt.Fprintf(stderr, "gem-pack: unknown --profile %q (want cine or goforge)\n", *profile)
			return 2
		}
		if !visited["repos-list"] {
			*reposCSV = strings.Join(prof.Repos, ",")
		}
		if !visited["out"] {
			*outPath = prof.ArchivePath(defaultGem)
		}
		if !visited["scip-out"] && os.Getenv("GEM_SCIP_OUT") == "" {
			*scipOut = prof.SCIPPath(defaultGem)
		}
	}

	var explicitRepos []string
	if strings.TrimSpace(*reposCSV) != "" {
		explicitRepos = parseCSV(*reposCSV)
	}
	effRepos := config.ResolveHomeOrConfigPath("", *reposRoot)
	effOut := config.ResolveHomeOrConfigPath("", *outPath)
	effSCIP := ""
	if strings.TrimSpace(*scipOut) != "" {
		effSCIP = config.ResolveHomeOrConfigPath("", *scipOut)
	}

	_, err := v3drive.Pack(ctx, v3drive.PackOptions{
		ReposRoot:       effRepos,
		Repos:           explicitRepos,
		OutputPath:      effOut,
		SCIPOutputPath:  effSCIP,
		SCIPBin:         strings.TrimSpace(*scipBin),
		MaxArchiveBytes: *maxBytes,
		NoFetch:         *noFetch,
		SyncAssets:      !*noSyncAssets,
		PublishVMBinary: !*noSyncAssets && !*noVMBin,
		SourceRepoRoot:  detectSourceRepoRoot("", effRepos),
		Out:             stdout,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "gem-pack: %v\n", err)
		return 1
	}
	return 0
}

func runGDriveExportCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	defaultOutDir := os.Getenv("GEM_GIT_OUT_DIR")
	if defaultOutDir == "" {
		defaultOutDir = os.Getenv("GEM_GIT_DIR")
	}
	if defaultOutDir == "" {
		defaultOutDir = filepath.Join(v3drive.DefaultGemRoot(), "git", "out")
	}

	fs := flag.NewFlagSet("gem-export", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repoDir := fs.String("repo", ".", "path to local Git repository with changes to export")
	repoNameFlag := fs.String("repo-name", "", "optional repository name override (default: directory basename)")
	outDir := fs.String("out-dir", defaultOutDir, "destination directory for .patch and .meta.json (env: GEM_GIT_OUT_DIR, GEM_GIT_DIR)")
	branch := fs.String("branch", "", "target Git branch name (required, e.g. feat/my-change)")
	title := fs.String("title", "", "commit subject and PR title (required)")
	body := fs.String("body", "", "optional commit/PR body")
	pathsCSV := fs.String("paths", "", "optional comma-separated repo-relative paths to export (default: all dirty/untracked files)")
	ciPassed := fs.Bool("ci-passed", false, "mark ci_passed=true in .meta.json sidecar")
	clean := fs.Bool("clean", false, "restore exported files in --repo back to HEAD so gem-apply sees a clean tree")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "gem-export: unexpected positional arguments: %v\n", fs.Args())
		return 2
	}

	_, err := v3drive.ExportWorkingTree(ctx, v3drive.ExportOptions{
		RepoDir:  config.ResolveHomeOrConfigPath("", *repoDir),
		RepoName: strings.TrimSpace(*repoNameFlag),
		OutDir:   config.ResolveHomeOrConfigPath("", *outDir),
		Branch:   strings.TrimSpace(*branch),
		Title:    strings.TrimSpace(*title),
		Body:     strings.TrimSpace(*body),
		Paths:    parseCSV(*pathsCSV),
		CIPassed: *ciPassed,
		Clean:    *clean,
		Out:      stdout,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "gem-export: %v\n", err)
		return 1
	}
	return 0
}

func runGDriveLandCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return runGDriveApplyWithDefaults(ctx, args, true, true, "h2go gdrive land", stdout, stderr)
}

func runGDriveApplyCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return runGDriveApplyWithDefaults(ctx, args, false, false, "gem-apply", stdout, stderr)
}

func runGDriveApplyWithDefaults(ctx context.Context, args []string, defaultMerge, defaultPack bool, fsName string, stdout, stderr io.Writer) int {
	home, _ := os.UserHomeDir()
	defaultGem := v3drive.DefaultGemRoot()
	defaultInbox := os.Getenv("GEM_GIT_OUT_DIR")
	if defaultInbox == "" {
		defaultInbox = os.Getenv("GEM_GIT_DIR")
	}
	if defaultInbox == "" {
		defaultInbox = filepath.Join(defaultGem, "git", "out")
	}
	defaultRepos := v3drive.DefaultReposRoot()
	defaultLog := os.Getenv("GEM_LOG_FILE")
	if defaultLog == "" && home != "" {
		defaultLog = filepath.Join(home, "cine", ".log", "history.log")
	}
	defaultPackOut := os.Getenv("GEM_PACK_OUT")
	if defaultPackOut == "" {
		defaultPackOut = filepath.Join(defaultGem, "git", "in", "cine-workspace.tar.gz")
	}
	defaultPackReposList := strings.TrimSpace(os.Getenv("GEM_REPOS_LIST"))
	if defaultPackReposList == "" {
		defaultPackReposList = strings.Join(v3drive.DefaultCineFamilyRepos(), ",")
	}
	defaultPackSCIPOut := strings.TrimSpace(os.Getenv("GEM_SCIP_OUT"))
	if defaultPackSCIPOut == "" {
		defaultPackSCIPOut = filepath.Join(defaultGem, "git", "in", "cine-scip.tar.xz")
	}
	defaultGraphSyncBin := strings.TrimSpace(os.Getenv("GEM_GRAPH_SYNC_BIN"))

	fs := flag.NewFlagSet(fsName, flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "optional path to charness.json")
	dbFlag := fs.String("db", "", "optional SQLite database path override for landed cross-check stamping")
	inbox := fs.String("inbox", defaultInbox, "directory containing *.patch files (env: GEM_GIT_OUT_DIR, GEM_GIT_DIR)")
	outDirAlias := fs.String("out-dir", "", "alias for --inbox (Google Drive outbound patch directory)")
	repos := fs.String("repos", defaultRepos, "parent directory containing local repos (env: GEM_REPOS_DIR)")
	reposRootAlias := fs.String("repos-root", "", "alias for --repos (parent directory containing local repos)")
	logFile := fs.String("log", defaultLog, "history log file for applied SHAs and PR URLs (env: GEM_LOG_FILE)")
	owner := fs.String("owner", "bdkaizer", "GitHub owner used for cloning and PR URLs")
	proto := fs.String("clone-proto", "ssh", "clone protocol for missing repos: ssh or https")
	repoFilter := fs.String("repo", "", "apply patches only for this repository name")
	branchOverride := fs.String("branch", "", "override target branch for all applied patches")
	runCI := fs.Bool("run-ci", false, "force scripts/ci.sh even when origin/main matches base SHA")
	skipCI := fs.Bool("skip-ci", false, "skip scripts/ci.sh even when origin/main has moved")
	dryRun := fs.Bool("dry-run", false, "preview patches without mutating repos or deleting files")
	noPush := fs.Bool("no-push", false, "apply patches locally without pushing or deleting patch files")
	keep := fs.Bool("keep", false, "keep patch and sidecar files in inbox after pushing")
	merge := fs.Bool("merge", defaultMerge, "create and squash-merge a GitHub PR via gh CLI after pushing")
	pack := fs.Bool("pack", defaultPack, "repack workspace archive and sync Drive assets after merges succeed (requires --merge)")
	packProfile := fs.String("pack-profile", "", "workspace pack routing when --pack is set: auto | cine | goforge (default: auto unless explicit --pack-out/--pack-repos-list is set)")
	packOut := fs.String("pack-out", defaultPackOut, "output rolling tar.gz archive path when --pack is set (env: GEM_PACK_OUT)")
	packSCIPOut := fs.String("pack-scip-out", defaultPackSCIPOut, `output tar.xz path for <repo>.scip indexes when --pack is set (env: GEM_SCIP_OUT; pass "" to disable)`)
	packMaxBytes := fs.Int64("pack-max-bytes", v3drive.DefaultMaxArchiveBytes, "fail --pack if archive exceeds this byte limit (default 10000000; 0 disables)")
	packReposCSV := fs.String("pack-repos-list", defaultPackReposList, `comma-separated repo names to pack when --pack is set (env: GEM_REPOS_LIST; pass "" for all git repos)`)
	graphSyncBin := fs.String("graph-sync-bin", defaultGraphSyncBin, "optional external cine-graph-sync override (empty runs embedded versioned script)")
	noGraphSync := fs.Bool("no-graph-sync", false, "skip refreshing local SQLite SpannerCG graph after --pack")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "%s: unexpected positional arguments: %v\n", fsName, fs.Args())
		return 2
	}
	if *runCI && *skipCI {
		_, _ = fmt.Fprintf(stderr, "%s: --run-ci and --skip-ci cannot both be set\n", fsName)
		return 2
	}

	visited := visitedFlags(fs)
	effMerge := *merge
	effPack := *pack
	if defaultMerge && *noPush {
		if !visited["merge"] {
			effMerge = false
		}
		if !visited["pack"] {
			effPack = false
		}
	}
	if defaultPack && !effMerge && !visited["pack"] {
		effPack = false
	}

	effInbox := *inbox
	if strings.TrimSpace(*outDirAlias) != "" && !visited["inbox"] {
		effInbox = strings.TrimSpace(*outDirAlias)
	}
	effRepos := *repos
	if strings.TrimSpace(*reposRootAlias) != "" && !visited["repos"] {
		effRepos = strings.TrimSpace(*reposRootAlias)
	}
	if strings.TrimSpace(*cfgPath) != "" {
		projCfg, baseDir, _, cfgErr := loadCLIProjectConfig(*cfgPath)
		if cfgErr != nil {
			_, _ = fmt.Fprintf(stderr, "%s: %v\n", fsName, cfgErr)
			return 1
		}
		if !visited["inbox"] && !visited["out-dir"] && os.Getenv("GEM_GIT_OUT_DIR") == "" && os.Getenv("GEM_GIT_DIR") == "" && strings.TrimSpace(projCfg.GemVM.OutDir) != "" {
			effInbox = config.ResolveHomeOrConfigPath(baseDir, projCfg.GemVM.OutDir)
		}
		if !visited["repos"] && !visited["repos-root"] && os.Getenv("GEM_REPOS_DIR") == "" && strings.TrimSpace(projCfg.Work.Delivery.ReposRoot) != "" {
			effRepos = config.ResolveHomeOrConfigPath(baseDir, projCfg.Work.Delivery.ReposRoot)
		}
	}

	ciMode := v3drive.CIAuto
	if *runCI {
		ciMode = v3drive.CIAlways
	} else if *skipCI {
		ciMode = v3drive.CINever
	}

	var packRepos []string
	if strings.TrimSpace(*packReposCSV) != "" {
		packRepos = parseCSV(*packReposCSV)
	}
	effSCIPOut := ""
	if strings.TrimSpace(*packSCIPOut) != "" {
		effSCIPOut = config.ResolveHomeOrConfigPath("", *packSCIPOut)
	}
	effPackProfile := strings.ToLower(strings.TrimSpace(*packProfile))
	if effPackProfile != "" && effPackProfile != "auto" && effPackProfile != "cine" && effPackProfile != "goforge" {
		_, _ = fmt.Fprintf(stderr, "%s: unknown --pack-profile %q (want auto, cine, or goforge)\n", fsName, *packProfile)
		return 2
	}
	if effPackProfile == "" && !visited["pack-out"] && !visited["pack-repos-list"] &&
		os.Getenv("GEM_PACK_OUT") == "" && os.Getenv("GEM_REPOS_LIST") == "" {
		effPackProfile = "auto"
	}

	batchRes, err := v3drive.RunBatchApply(ctx, v3drive.BatchApplyOptions{
		InboxDir:       config.ResolveHomeOrConfigPath("", effInbox),
		ReposRoot:      config.ResolveHomeOrConfigPath("", effRepos),
		RepoFilter:     strings.TrimSpace(*repoFilter),
		BranchOverride: strings.TrimSpace(*branchOverride),
		Owner:          strings.TrimSpace(*owner),
		CloneProto:     strings.TrimSpace(*proto),
		CIMode:         ciMode,
		HistoryLogPath: config.ResolveHomeOrConfigPath("", *logFile),
		DryRun:         *dryRun,
		NoPush:         *noPush,
		KeepPatch:      *keep,
		Merge:          effMerge,
		Pack:           effPack,
		PackProfile:    effPackProfile,
		PackOut:        config.ResolveHomeOrConfigPath("", *packOut),
		PackSCIPOut:    effSCIPOut,
		PackMaxBytes:   *packMaxBytes,
		PackRepos:      packRepos,
		NoGraphSync:    *noGraphSync,
		GraphSyncBin:   strings.TrimSpace(*graphSyncBin),
		Out:            stdout,
	})
	stampMergedCrossChecks(ctx, *cfgPath, *dbFlag, batchRes.Results)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "%s: %v\n", fsName, err)
		return 1
	}
	return 0
}

func runGDriveGraphSyncCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	defaultRepos := v3drive.DefaultReposRoot()
	home, _ := os.UserHomeDir()
	defaultGraphDir := ""
	if home != "" {
		defaultGraphDir = filepath.Join(home, ".local", "share", "cine-graph-all")
	}

	fs := flag.NewFlagSet("cine-graph-sync", flag.ContinueOnError)
	fs.SetOutput(stderr)
	profile := fs.String("profile", "", "workspace profile preset: cine | goforge (sets default --repos, --scip-tar, and --graph-dir when unset)")
	reposDir := fs.String("repos-dir", defaultRepos, "parent dir holding live cine repos")
	bundleTar := fs.String("bundle", "", "optional cine-workspace.tar.gz to index instead of live checkouts")
	scipTar := fs.String("scip-tar", "", "path to cine-scip.tar.xz (auto-detects ~/gdrive/gem/git/in/cine-scip.tar.xz)")
	noSCIP := fs.Bool("no-scip", false, "build syntax-only graph without applying .scip indexes")
	reposCSV := fs.String("repos", strings.Join(v3drive.DefaultCineFamilyRepos(), ","), "comma-separated repo list")
	graphDir := fs.String("graph-dir", defaultGraphDir, "unified shadow workspace dir")
	refresh := fs.Bool("refresh", false, "incremental sync instead of full rebuild when DB exists")
	binOverride := fs.String("bin", "", "optional external cine-graph-sync script override")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "cine-graph-sync: unexpected positional arguments: %v\n", fs.Args())
		return 2
	}

	visited := visitedFlags(fs)
	if strings.TrimSpace(*profile) != "" {
		prof, ok := v3drive.LookupWorkspaceProfile(*profile)
		if !ok {
			_, _ = fmt.Fprintf(stderr, "cine-graph-sync: unknown --profile %q (want cine or goforge)\n", *profile)
			return 2
		}
		if !visited["repos"] {
			*reposCSV = strings.Join(prof.Repos, ",")
		}
		if !visited["scip-tar"] && !*noSCIP {
			*scipTar = prof.SCIPPath(v3drive.DefaultGemRoot())
		}
		if !visited["graph-dir"] {
			if gd := prof.DefaultGraphDir(); gd != "" {
				*graphDir = gd
			}
		}
	}

	effRepos := config.ResolveHomeOrConfigPath("", *reposDir)
	err := v3drive.RunGraphSync(ctx, v3drive.GraphSyncOptions{
		Bin:            strings.TrimSpace(*binOverride),
		SourceRepoRoot: detectSourceRepoRoot("", effRepos),
		ReposRoot:      effRepos,
		BundleTar:      config.ResolveHomeOrConfigPath("", *bundleTar),
		SCIPTar:        config.ResolveHomeOrConfigPath("", *scipTar),
		NoSCIP:         *noSCIP,
		Repos:          parseCSV(*reposCSV),
		GraphDir:       config.ResolveHomeOrConfigPath("", *graphDir),
		Refresh:        *refresh,
		Out:            stdout,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "cine-graph-sync: %v\n", err)
		return 1
	}
	return 0
}
