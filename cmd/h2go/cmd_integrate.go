package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/bdkaizer/cine-harness2go/internal/bench/godev"
	"github.com/bdkaizer/cine-harness2go/internal/config"
	"github.com/bdkaizer/cine-harness2go/internal/v3drive"
)

func runIntegrateCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("h2go integrate", flag.ContinueOnError)
	fs.SetOutput(stderr)

	cfgPath := fs.String("config", "", "Path to charness.json")
	suiteName := fs.String("suite", "", "Optional suite name from charness.json (resolves --repo)")
	workDir := fs.String("work-dir", "", "Completed work batch directory containing work_summary.json")
	repoDir := fs.String("repo", "", "Target local git repository holding worker branches")
	baseRef := fs.String("base-ref", "HEAD", "Base git ref for the integration branch")
	branch := fs.String("branch", "", "Target integration branch name (required)")
	branchesCSV := fs.String("branches", "", "Optional comma-separated explicit branch names (overrides --work-dir)")
	skipCI := fs.Bool("skip-ci", false, "Skip running scripts/ci.sh after cherry-picking")
	packAfter := fs.Bool("pack-workspace", false, "Invoke gem-pack after successful integration and CI")
	asJSON := fs.Bool("json", false, "Emit JSON output")

	if err := fs.Parse(args); err != nil {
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
	if strings.TrimSpace(*suiteName) != "" {
		sc, sErr := projCfg.ResolveSuite(strings.TrimSpace(*suiteName), baseDir)
		if sErr != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", sErr)
			return 1
		}
		if strings.TrimSpace(*repoDir) == "" {
			*repoDir = sc.Repo
		}
	}

	res, err := godev.IntegrateWorkBatch(ctx, godev.IntegrateOptions{
		WorkDir:      strings.TrimSpace(*workDir),
		RepoDir:      strings.TrimSpace(*repoDir),
		BaseRef:      strings.TrimSpace(*baseRef),
		Branch:       strings.TrimSpace(*branch),
		OnlyBranches: parseCSV(*branchesCSV),
		SkipCI:       *skipCI,
		GoProxyOff:   projCfg.Runtime.GoProxyOff,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	if *packAfter {
		deliv := projCfg.Work.Delivery
		reposRoot := config.ResolveConfigPath(baseDir, deliv.ReposRoot)
		outTar := config.ResolveConfigPath(baseDir, deliv.GemPackOut)
		scipTar := config.ResolveConfigPath(baseDir, deliv.GemPackScipOut)
		out, pErr := godev.RunGemPack(ctx, godev.GemPackOptions{
			Bin:         deliv.GemPackBin,
			ReposRoot:   reposRoot,
			OutPath:     outTar,
			ScipOutPath: scipTar,
			ReposList:   deliv.GemPackReposList,
			NoFetch:     deliv.GemPackNoFetch,
		})
		if pErr != nil {
			_, _ = fmt.Fprintf(stderr, "error: pack-workspace after integrate: %v\n", pErr)
			return 1
		}
		if !*asJSON && out != "" {
			_, _ = fmt.Fprintln(stdout, out)
		}
		rt := projCfg.ToRuntime(baseDir)
		gOut, gErr := godev.RunGraphSync(ctx, godev.GraphSyncOptions{
			Bin:       deliv.GraphSyncBin,
			ReposRoot: reposRoot,
			ScipTar:   scipTar,
			ReposList: deliv.GemPackReposList,
			GraphDir:  rt.SpannerCGProjectPath,
		})
		if gErr != nil {
			_, _ = fmt.Fprintf(stderr, "error: cine-graph-sync after integrate: %v\n", gErr)
			return 1
		}
		if !*asJSON && gOut != "" {
			_, _ = fmt.Fprintln(stdout, gOut)
		}
	}

	if *asJSON {
		enc, _ := json.MarshalIndent(res, "", "  ")
		_, _ = fmt.Fprintln(stdout, string(enc))
		return 0
	}
	_, _ = fmt.Fprintf(stdout, "Integrated %d branch(es) onto %s (%s) in %s (ci_ran=%v, ci_passed=%v)\n",
		len(res.Merged), res.Branch, res.HeadSHA, res.RepoDir, res.CIRan, res.CIPassed)
	for _, b := range res.Merged {
		_, _ = fmt.Fprintf(stdout, "  - %s\n", b)
	}
	return 0
}

func runPackWorkspaceCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("h2go pack-workspace", flag.ContinueOnError)
	fs.SetOutput(stderr)

	cfgPath := fs.String("config", "", "Path to charness.json")
	profile := fs.String("profile", "", "Workspace profile preset: cine | goforge (sets default repos, archive paths, and SpannerCG graph dir)")
	binPath := fs.String("bin", "", "Path to gem-pack binary (default PATH or ~/cine/.bin/gem-pack)")
	reposRoot := fs.String("repos", "", "Parent directory of cine repos (default gem-pack ~/cine)")
	outPath := fs.String("out", "", "Output archive path (default ~/gdrive/gem/git/in/cine-workspace.tar.gz)")
	scipOutPath := fs.String("scip-out", "", "Optional output tar.xz path for pre-built <repo>.scip indexes")
	reposList := fs.String("repos-list", "", "Optional comma-separated repo list override")
	noFetch := fs.Bool("no-fetch", false, "Skip git fetch origin before packing")
	graphSyncBin := fs.String("graph-sync-bin", "", "Optional path to cine-graph-sync to refresh local SQLite SpannerCG index after packing")
	noGraphSync := fs.Bool("no-graph-sync", false, "Skip running cine-graph-sync after gem-pack")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	visited := visitedFlags(fs)
	projCfg, baseDir, _, err := loadCLIProjectConfig(*cfgPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	deliv := projCfg.Work.Delivery
	graphDir := ""
	if strings.TrimSpace(*profile) != "" {
		prof, ok := v3drive.LookupWorkspaceProfile(*profile)
		if !ok {
			_, _ = fmt.Fprintf(stderr, "error: unknown --profile %q (want cine or goforge)\n", *profile)
			return 2
		}
		gemRoot := v3drive.DefaultGemRoot()
		if !visited["out"] {
			*outPath = prof.ArchivePath(gemRoot)
		}
		if !visited["scip-out"] {
			*scipOutPath = prof.SCIPPath(gemRoot)
		}
		if !visited["repos-list"] {
			*reposList = strings.Join(prof.Repos, ",")
		}
		graphDir = prof.DefaultGraphDir()
	}
	if !visited["bin"] && deliv.GemPackBin != "" {
		*binPath = deliv.GemPackBin
	}
	if !visited["repos"] && deliv.ReposRoot != "" {
		*reposRoot = config.ResolveConfigPath(baseDir, deliv.ReposRoot)
	}
	if !visited["out"] && *outPath == "" && deliv.GemPackOut != "" {
		*outPath = config.ResolveConfigPath(baseDir, deliv.GemPackOut)
	}
	if !visited["scip-out"] && *scipOutPath == "" && deliv.GemPackScipOut != "" {
		*scipOutPath = config.ResolveConfigPath(baseDir, deliv.GemPackScipOut)
	}
	if !visited["repos-list"] && *reposList == "" && deliv.GemPackReposList != "" {
		*reposList = deliv.GemPackReposList
	}
	if !visited["no-fetch"] {
		*noFetch = deliv.GemPackNoFetch
	}
	if !visited["graph-sync-bin"] && deliv.GraphSyncBin != "" {
		*graphSyncBin = deliv.GraphSyncBin
	}

	out, err := godev.RunGemPack(ctx, godev.GemPackOptions{
		Bin:         *binPath,
		ReposRoot:   *reposRoot,
		OutPath:     *outPath,
		ScipOutPath: *scipOutPath,
		ReposList:   *reposList,
		NoFetch:     *noFetch,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if out != "" {
		_, _ = fmt.Fprintln(stdout, out)
	}
	if !*noGraphSync {
		rt := projCfg.ToRuntime(baseDir)
		effGraphDir := graphDir
		if effGraphDir == "" {
			effGraphDir = rt.SpannerCGProjectPath
		}
		gOut, gErr := godev.RunGraphSync(ctx, godev.GraphSyncOptions{
			Bin:       *graphSyncBin,
			ReposRoot: *reposRoot,
			ScipTar:   *scipOutPath,
			ReposList: *reposList,
			GraphDir:  effGraphDir,
		})
		if gErr != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", gErr)
			return 1
		}
		if gOut != "" {
			_, _ = fmt.Fprintln(stdout, gOut)
		}
	}
	return 0
}
