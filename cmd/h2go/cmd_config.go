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
)

func visitedFlags(fs *flag.FlagSet) map[string]bool {
	seen := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		seen[f.Name] = true
	})
	return seen
}

func loadCLIProjectConfig(configPath string) (config.ProjectConfig, string, string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		cwd = "."
	}
	target := strings.TrimSpace(configPath)
	cfg, baseDir, loadedPath, err := config.LoadEffectiveConfig(cwd, target)
	if err != nil || loadedPath != "" || target != "" || config.Env("CHARNESS_CONFIG", "") != "" {
		return cfg, baseDir, loadedPath, err
	}
	// Fallback: when neither ./charness.json nor ~/cine/.config/charness.json exists,
	// auto-discover charness.json beside the resolved h2go binary.
	if exe, eErr := os.Executable(); eErr == nil && exe != "" {
		if resolved, rErr := filepath.EvalSymlinks(exe); rErr == nil {
			exe = resolved
		}
		cand := filepath.Join(filepath.Dir(exe), config.DefaultConfigFileName)
		if st, sErr := os.Stat(cand); sErr == nil && st.Mode().IsRegular() {
			return config.LoadEffectiveConfig(cwd, cand)
		}
	}
	return cfg, baseDir, loadedPath, nil
}

// applyCellConfig overlays loaded ProjectConfig and optional named SuiteConfig
// onto cellFlags for any flag not explicitly provided on the command line.
func applyCellConfig(
	cf *cellFlags,
	visited map[string]bool,
	cfg config.ProjectConfig,
	baseDir string,
) (config.Runtime, *config.SuiteConfig, error) {
	rt := cfg.ToRuntime(baseDir)

	if !visited["runs-dir"] && rt.RunsDir != "" {
		cf.runsDir = rt.RunsDir
	}
	if !visited["agy-bin"] && rt.AgyBin != "" {
		cf.agyBin = rt.AgyBin
	}
	if !visited["agy-sandbox"] {
		cf.agySandbox = rt.AgySandbox
	}
	if !visited["spannercg"] {
		cf.spannerCG = rt.SpannerCGEnabled
	}
	if !visited["gopls"] {
		cf.gopls = rt.GoplsEnabled
	}
	if !visited["proposer-model"] && rt.ProposerModel != "" {
		cf.proposerModel = rt.ProposerModel
	}
	if !visited["selector-model"] && rt.SelectorModel != "" {
		cf.selectorModel = rt.SelectorModel
	}
	if !visited["solver-model"] && rt.SolverModel != "" {
		cf.solverModel = rt.SolverModel
	}
	if !visited["judge-model"] && rt.JudgeModel != "" {
		cf.judgeModel = rt.JudgeModel
	}
	if !visited["base-harness"] && cfg.Runtime.BaseHarness != "" {
		cf.baseHarness = config.ResolveConfigPath(baseDir, cfg.Runtime.BaseHarness)
	}

	var suite *config.SuiteConfig
	if strings.TrimSpace(cf.suite) != "" {
		sc, err := cfg.ResolveSuite(strings.TrimSpace(cf.suite), baseDir)
		if err != nil {
			return rt, nil, err
		}
		suite = &sc
		if !visited["manifest"] && sc.Manifest != "" {
			cf.manifest = sc.Manifest
		}
		if !visited["base-harness"] && sc.BaseHarness != "" {
			cf.baseHarness = sc.BaseHarness
		}
		if !visited["spannercg"] && sc.SpannerCG != nil {
			cf.spannerCG = *sc.SpannerCG
		}
		if !visited["gopls"] && sc.Gopls != nil {
			cf.gopls = *sc.Gopls
		}
	}
	return rt, suite, nil
}

func runConfigCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if handled, code := isSubcommandHelp("config", args, ctx, stdout, stderr); handled {
		return code
	}
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		_, _ = fmt.Fprintln(stdout, "Usage: h2go config <init|install|validate|show|schema|mcp-snippet> [flags]")
		return 0
	}
	sub := args[0]
	rest := args[1:]

	switch sub {
	case "mcp-snippet":
		return runConfigMCPSnippet(rest, stdout, stderr)
	case "init":
		fs := flag.NewFlagSet("h2go config init", flag.ContinueOnError)
		fs.SetOutput(stderr)
		outPath := fs.String("out", config.DefaultConfigFileName, "Output path for generated JSON config")
		force := fs.Bool("force", false, "Overwrite existing config file if present")
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			return 2
		}
		if !*force {
			if _, err := os.Stat(*outPath); err == nil {
				_, _ = fmt.Fprintf(stderr, "error: %s already exists (use --force to overwrite)\n", *outPath)
				return 1
			}
		}
		cwd, _ := os.Getwd()
		cfg := config.DiscoverStarterConfig(cwd)
		if err := config.SaveProjectConfig(*outPath, cfg); err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		absOut, _ := filepath.Abs(*outPath)
		_, _ = fmt.Fprintf(stdout, "Wrote starter config: %s (%d suite(s) discovered)\n", absOut, len(cfg.Suites))
		return 0

	case "install":
		fs := flag.NewFlagSet("h2go config install", flag.ContinueOnError)
		fs.SetOutput(stderr)
		srcPath := fs.String("src", "", "Source charness.json (defaults to ./charness.json or binary-dir charness.json)")
		destPath := fs.String("dest", config.DefaultCentralConfigPath(), "Destination central config path (default ~/cine/.config/charness.json)")
		copyMode := fs.Bool("copy", false, "Copy file with runtime.project_root pinned instead of creating a symlink")
		withBin := fs.Bool("with-bin", false, "Also install symlink <bin-dir>/h2go -> current h2go binary")
		binDir := fs.String("bin-dir", "", "Target directory for --with-bin (default ~/cine/.bin)")
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			return 2
		}
		src := strings.TrimSpace(*srcPath)
		if src == "" {
			if st, sErr := os.Stat(config.DefaultConfigFileName); sErr == nil && st.Mode().IsRegular() {
				src = config.DefaultConfigFileName
			} else if exe, eErr := os.Executable(); eErr == nil && exe != "" {
				if resolved, rErr := filepath.EvalSymlinks(exe); rErr == nil {
					exe = resolved
				}
				cand := filepath.Join(filepath.Dir(exe), config.DefaultConfigFileName)
				if st, sErr := os.Stat(cand); sErr == nil && st.Mode().IsRegular() {
					src = cand
				}
			}
		}
		if src == "" {
			_, _ = fmt.Fprintln(stderr, "error: no source charness.json found (pass --src <path>)")
			return 1
		}
		res, err := config.InstallConfigFile(src, *destPath, *copyMode)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		_, _ = fmt.Fprintf(stdout, "Installed config (%s): %s -> %s (suites=%d, base=%s)\n",
			res.Mode, res.DestPath, res.SrcPath, res.SuitesCount, res.BaseDir)
		if *withBin {
			targetBinDir := strings.TrimSpace(*binDir)
			if targetBinDir == "" {
				targetBinDir = config.ResolveHomeOrConfigPath("", "~/cine/.bin")
			} else {
				targetBinDir = config.ResolveHomeOrConfigPath("", targetBinDir)
			}
			exe, eErr := os.Executable()
			if eErr != nil || exe == "" {
				_, _ = fmt.Fprintf(stderr, "error: resolve executable: %v\n", eErr)
				return 1
			}
			if resolved, rErr := filepath.EvalSymlinks(exe); rErr == nil && resolved != "" {
				exe = resolved
			}
			if mkErr := os.MkdirAll(targetBinDir, 0o755); mkErr != nil {
				_, _ = fmt.Fprintf(stderr, "error: create %s: %v\n", targetBinDir, mkErr)
				return 1
			}
			binLink := filepath.Join(targetBinDir, "h2go")
			if binLink != exe {
				tmpLink := fmt.Sprintf("%s.tmp.%d", binLink, os.Getpid())
				_ = os.Remove(tmpLink)
				if sErr := os.Symlink(exe, tmpLink); sErr != nil {
					_, _ = fmt.Fprintf(stderr, "error: symlink %s: %v\n", binLink, sErr)
					return 1
				}
				if rErr := os.Rename(tmpLink, binLink); rErr != nil {
					_ = os.Remove(tmpLink)
					_, _ = fmt.Fprintf(stderr, "error: install binary symlink %s: %v\n", binLink, rErr)
					return 1
				}
			}
			_, _ = fmt.Fprintf(stdout, "Installed binary symlink: %s -> %s\n", binLink, exe)
		}
		return 0

	case "validate":
		fs := flag.NewFlagSet("h2go config validate", flag.ContinueOnError)
		fs.SetOutput(stderr)
		cfgPath := fs.String("config", "", "Path to charness.json (auto-discovers ./charness.json or ~/cine/.config/charness.json)")
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			return 2
		}
		target := strings.TrimSpace(*cfgPath)
		if target != "" {
			cfg, baseDir, err := config.LoadProjectConfig(target)
			if err != nil {
				_, _ = fmt.Fprintf(stderr, "INVALID: %v\n", err)
				return 1
			}
			_, _ = fmt.Fprintf(stdout, "VALID: %s (schema_version=%d, suites=%d, base=%s)\n",
				target, cfg.SchemaVersion, len(cfg.Suites), baseDir)
			return 0
		}
		cfg, baseDir, loaded, err := loadCLIProjectConfig("")
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "INVALID: %v\n", err)
			return 1
		}
		if loaded == "" {
			_, _ = fmt.Fprintf(stderr, "INVALID: no charness.json found (checked ./charness.json and %s)\n", config.DefaultCentralConfigPath())
			return 1
		}
		_, _ = fmt.Fprintf(stdout, "VALID: %s (schema_version=%d, suites=%d, base=%s)\n",
			loaded, cfg.SchemaVersion, len(cfg.Suites), baseDir)
		return 0

	case "show":
		fs := flag.NewFlagSet("h2go config show", flag.ContinueOnError)
		fs.SetOutput(stderr)
		cfgPath := fs.String("config", "", "Optional path to charness.json")
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			return 2
		}
		cfg, _, loaded, err := loadCLIProjectConfig(*cfgPath)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		if loaded != "" {
			_, _ = fmt.Fprintf(stderr, "# loaded from %s\n", loaded)
		} else {
			_, _ = fmt.Fprintln(stderr, "# built-in defaults + environment")
		}
		enc, err := json.MarshalIndent(cfg, "", "  ")
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		_, _ = fmt.Fprintln(stdout, string(enc))
		return 0

	case "schema":
		schema := config.ProjectConfigJSONSchema()
		enc, err := json.MarshalIndent(schema, "", "  ")
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		_, _ = fmt.Fprintln(stdout, string(enc))
		return 0

	default:
		_, _ = fmt.Fprintf(stderr, "h2go config: unknown action %q (expected init|install|validate|show|schema|mcp-snippet)\n", sub)
		return 2
	}
}
