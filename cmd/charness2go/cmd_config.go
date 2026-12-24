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
	return config.LoadEffectiveConfig(cwd, configPath)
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
	}
	return rt, suite, nil
}

func runConfigCmd(_ context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		_, _ = fmt.Fprintln(stdout, "Usage: charness2go config <init|validate|show|schema> [flags]")
		return 0
	}
	sub := args[0]
	rest := args[1:]

	switch sub {
	case "init":
		fs := flag.NewFlagSet("charness2go config init", flag.ContinueOnError)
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

	case "validate":
		fs := flag.NewFlagSet("charness2go config validate", flag.ContinueOnError)
		fs.SetOutput(stderr)
		cfgPath := fs.String("config", "", "Path to charness.json (defaults to ./charness.json)")
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			return 2
		}
		target := strings.TrimSpace(*cfgPath)
		if target == "" {
			target = config.DefaultConfigFileName
		}
		cfg, baseDir, err := config.LoadProjectConfig(target)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "INVALID: %v\n", err)
			return 1
		}
		_, _ = fmt.Fprintf(stdout, "VALID: %s (schema_version=%d, suites=%d, base=%s)\n",
			target, cfg.SchemaVersion, len(cfg.Suites), baseDir)
		return 0

	case "show":
		fs := flag.NewFlagSet("charness2go config show", flag.ContinueOnError)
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
		_, _ = fmt.Fprintf(stderr, "charness2go config: unknown action %q (expected init|validate|show|schema)\n", sub)
		return 2
	}
}
