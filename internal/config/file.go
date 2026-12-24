package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bdkaizer/cine-harness2go/internal/fsx"
)

// ConfigSchemaVersion is the current supported version of `charness.json`.
const ConfigSchemaVersion = 1

// DefaultConfigFileName is the auto-discovered project config filename.
const DefaultConfigFileName = "charness.json"

// ProjectConfig is the versioned JSON configuration schema (`charness.json`)
// unifying runtime, suite, verification, daily-driver work, eval, lesson
// promotion, and web management settings.
type ProjectConfig struct {
	SchemaVersion int                    `json:"schema_version"`
	Runtime       RuntimeConfig          `json:"runtime"`
	Suites        map[string]SuiteConfig `json:"suites,omitempty"`
	Verify        VerifyConfig           `json:"verify"`
	Work          WorkConfig             `json:"work"`
	Eval          EvalConfig             `json:"eval"`
	Promote       PromoteConfig          `json:"promote"`
	Web           WebConfig              `json:"web"`
}

// RuntimeConfig holds model, CLI binary, sandbox, and root directory defaults.
type RuntimeConfig struct {
	RunsDir        string          `json:"runs_dir"`
	AgyBin         string          `json:"agy_bin,omitempty"`
	AgySandbox     bool            `json:"agy_sandbox"`
	MaxConcurrency int             `json:"max_concurrency"`
	GoProxyOff     bool            `json:"go_proxy_off"`
	BaseHarness    string          `json:"base_harness,omitempty"`
	Models         ModelConfig     `json:"models"`
	SpannerCG      SpannerCGConfig `json:"spannercg,omitzero"`
}

// SpannerCGConfig configures optional warm SpannerCG MCP injection into solver rollouts.
// Disabled by default so time-travel replay benchmarks stay strictly leak-free.
type SpannerCGConfig struct {
	Enabled     bool   `json:"enabled"`
	Backend     string `json:"backend,omitempty"`      // "sqlite" (default), "omni", or "cloud"
	Endpoint    string `json:"endpoint,omitempty"`     // default "127.0.0.1:15000" when backend=="omni"
	ProjectPath string `json:"project_path,omitempty"` // local SQLite graph workspace (default "~/.local/share/cine-graph-all" when backend=="sqlite")
	Bin         string `json:"bin,omitempty"`          // optional path to spannercg CLI binary
	MaxFiles    int    `json:"max_files,omitempty"`    // default 2 so explore responses fit under agy's 10KB inline tool cap
}

// ModelConfig configures the model slugs used by each Harness² role.
type ModelConfig struct {
	Solver   string `json:"solver"`
	Proposer string `json:"proposer"`
	Selector string `json:"selector"`
	Judge    string `json:"judge,omitempty"`
}

// SuiteConfig describes one named benchmark/work suite (e.g. `cine-fx`, `cine-replay`).
// It can point to `manifest` (`tasks.json`), `issues` (`issues.json`), or both,
// plus optional `repo` / `branch_prefix` so a single suite drives both `run` and `work`.
type SuiteConfig struct {
	Description  string   `json:"description,omitempty"`
	Manifest     string   `json:"manifest,omitempty"`
	Issues       string   `json:"issues,omitempty"`
	Repo         string   `json:"repo,omitempty"`
	BranchPrefix string   `json:"branch_prefix,omitempty"`
	BaseHarness  string   `json:"base_harness,omitempty"`
	K            int      `json:"k,omitempty"`
	Modes        []string `json:"modes,omitempty"`
	Workers      int      `json:"workers,omitempty"`
	Tag          string   `json:"tag,omitempty"`
	Split        string   `json:"split,omitempty"`
	OnlyDomains  []string `json:"only_domains,omitempty"`
	OnlyTasks    []string `json:"only_tasks,omitempty"`
	MaxTasks     int      `json:"max_tasks,omitempty"`
	GoProxyOff   *bool    `json:"go_proxy_off,omitempty"`
	SpannerCG    *bool    `json:"spannercg,omitempty"`
}

// VerifyConfig configures default post-hoc Go verification and coverage telemetry.
type VerifyConfig struct {
	Race            bool `json:"race"`
	Vet             bool `json:"vet"`
	Lint            bool `json:"lint"`
	CIScript        bool `json:"ci_script"`
	CollectCoverage bool `json:"collect_coverage"`
	TimeoutSec      int  `json:"timeout_sec"`
}

// WorkConfig configures `charness2go work` defaults and `gem-apply` delivery flags.
type WorkConfig struct {
	Mode            string         `json:"mode"`
	K               int            `json:"k"`
	RecursionMode   string         `json:"recursion_mode"`
	Workers         int            `json:"workers"`
	RunsDir         string         `json:"runs_dir,omitempty"`
	LibraryRoot     string         `json:"library_root,omitempty"`
	HistoryLog      string         `json:"history_log,omitempty"`
	WorkspaceTar    string         `json:"workspace_tar,omitempty"`
	RequireVerified bool           `json:"require_verified"`
	UseJSONSchema   bool           `json:"json_schema,omitempty"`
	Delivery        DeliveryConfig `json:"delivery"`
}

// DeliveryConfig holds `gem-apply` and `gem-pack` delivery/sync settings.
type DeliveryConfig struct {
	ExportGemOut     string `json:"export_gem_out,omitempty"`
	GemApply         bool   `json:"gem_apply"`
	GemApplyBin      string `json:"gem_apply_bin,omitempty"`
	ReposRoot        string `json:"repos_root,omitempty"`
	NoPush           bool   `json:"no_push"`
	Merge            bool   `json:"merge"`
	Pack             bool   `json:"pack"`
	Keep             bool   `json:"keep"`
	SkipCI           bool   `json:"skip_ci"`
	RunCI            bool   `json:"run_ci"`
	GemPackBin       string `json:"gem_pack_bin,omitempty"`
	GemPackOut       string `json:"gem_pack_out,omitempty"`
	GemPackScipOut   string `json:"gem_pack_scip_out,omitempty"`
	GemPackReposList string `json:"gem_pack_repos_list,omitempty"`
	GemPackNoFetch   bool   `json:"gem_pack_no_fetch,omitempty"`
	GraphSyncBin     string `json:"graph_sync_bin,omitempty"`
}

// EvalConfig configures comparison reports and regression guardrails.
type EvalConfig struct {
	OutputDir             string   `json:"output_dir"`
	MinCoveragePct        float64  `json:"min_coverage_pct"`
	MaxScoreRegressionPct float64  `json:"max_score_regression_pct"`
	Baselines             []string `json:"baselines,omitempty"`
}

// PromoteConfig configures lesson filtering, staging, and base-harness promotion gates.
type PromoteConfig struct {
	TargetHarness       string   `json:"target_harness"`
	Mode                string   `json:"mode"` // "direct" (default) | "curator"
	CuratorModel        string   `json:"curator_model,omitempty"`
	MinScoreFrac        float64  `json:"min_score_frac"`
	RequireCIPass       bool     `json:"require_ci_pass"`
	AllowedVerdicts     []string `json:"allowed_verdicts"`
	MinConfidence       string   `json:"min_confidence"`
	AlwaysOnBudgetBytes int      `json:"always_on_budget_bytes"`
	ExcludePaths        []string `json:"exclude_paths"`
}

// WebConfig configures the embedded local management web server.
type WebConfig struct {
	Addr         string   `json:"addr"`
	AllowedRoots []string `json:"allowed_roots,omitempty"`
}

// DefaultProjectConfig returns a valid ProjectConfig populated with built-in defaults.
func DefaultProjectConfig() ProjectConfig {
	return ProjectConfig{
		SchemaVersion: ConfigSchemaVersion,
		Runtime: RuntimeConfig{
			RunsDir:        "./runs",
			AgySandbox:     false,
			MaxConcurrency: DefaultMaxConcurrency,
			GoProxyOff:     true,
			BaseHarness:    "./harnesses/cine-base",
			Models: ModelConfig{
				Solver:   DefaultSolverModel,
				Proposer: DefaultProposerModel,
				Selector: DefaultSelectorModel,
			},
			SpannerCG: SpannerCGConfig{
				Enabled:     false,
				Backend:     "sqlite",
				ProjectPath: "~/.local/share/cine-graph-all",
				MaxFiles:    2,
			},
		},
		Suites: map[string]SuiteConfig{},
		Verify: VerifyConfig{
			Race:            true,
			Vet:             true,
			Lint:            false,
			CIScript:        true,
			CollectCoverage: true,
			TimeoutSec:      300,
		},
		Work: WorkConfig{
			Mode:            "fast",
			K:               1,
			RecursionMode:   "parallel",
			Workers:         2,
			RequireVerified: true,
			Delivery: DeliveryConfig{
				NoPush: true,
			},
		},
		Eval: EvalConfig{
			OutputDir:             "./runs/evals",
			MinCoveragePct:        85.0,
			MaxScoreRegressionPct: 0.5,
		},
		Promote: PromoteConfig{
			TargetHarness:       "./harnesses/cine-base",
			Mode:                "direct",
			CuratorModel:        DefaultProposerModel,
			MinScoreFrac:        0.95,
			RequireCIPass:       true,
			AllowedVerdicts:     []string{"helped"},
			MinConfidence:       "medium",
			AlwaysOnBudgetBytes: 22000,
			ExcludePaths:        []string{"*/README.md", "README.md"},
		},
		Web: WebConfig{
			Addr: "127.0.0.1:8787",
		},
	}
}

// ParseProjectConfig strictly decodes JSON into a ProjectConfig layered over built-in defaults.
// Unknown fields or trailing tokens are rejected.
func ParseProjectConfig(raw []byte) (ProjectConfig, error) {
	cfg := DefaultProjectConfig()
	if len(bytes.TrimSpace(raw)) == 0 {
		return cfg, errors.New("config: empty JSON payload")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return ProjectConfig{}, fmt.Errorf("config: decode json: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return ProjectConfig{}, errors.New("config: trailing data after JSON object")
	}
	if cfg.Suites == nil {
		cfg.Suites = map[string]SuiteConfig{}
	}
	if err := ValidateProjectConfig(cfg); err != nil {
		return ProjectConfig{}, err
	}
	return cfg, nil
}

// LoadProjectConfig reads and validates a ProjectConfig JSON file, returning the
// parsed config and the absolute base directory of the file.
func LoadProjectConfig(path string) (ProjectConfig, string, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return ProjectConfig{}, "", err
	}
	raw, err := os.ReadFile(absPath)
	if err != nil {
		return ProjectConfig{}, "", fmt.Errorf("config: read %s: %w", path, err)
	}
	cfg, err := ParseProjectConfig(raw)
	if err != nil {
		return ProjectConfig{}, "", fmt.Errorf("%s: %w", path, err)
	}
	return cfg, filepath.Dir(absPath), nil
}

// LoadEffectiveConfig loads configuration using the standard precedence chain:
//
//	built-in defaults < auto-discovered ./charness.json < explicit configPath < HARNESS2_* env vars
//
// Returns the effective config, the base directory for resolving relative paths,
// and the path of the loaded config file (empty if none existed).
func LoadEffectiveConfig(cwd, configPath string) (ProjectConfig, string, string, error) {
	absCwd, err := filepath.Abs(cwd)
	if err != nil {
		return ProjectConfig{}, "", "", err
	}
	cfg := DefaultProjectConfig()
	baseDir := absCwd
	loadedPath := ""

	target := strings.TrimSpace(configPath)
	if target == "" {
		cand := filepath.Join(absCwd, DefaultConfigFileName)
		if st, stErr := os.Stat(cand); stErr == nil && st.Mode().IsRegular() {
			target = cand
		}
	}
	if target != "" {
		loaded, dir, lErr := LoadProjectConfig(target)
		if lErr != nil {
			return ProjectConfig{}, "", "", lErr
		}
		cfg = loaded
		baseDir = dir
		absTarget, _ := filepath.Abs(target)
		loadedPath = absTarget
	}

	if err := cfg.ApplyEnvOverrides(); err != nil {
		return ProjectConfig{}, "", "", err
	}
	return cfg, baseDir, loadedPath, nil
}

// ApplyEnvOverrides layers recognized `HARNESS2_*` environment variables over cfg.
func (c *ProjectConfig) ApplyEnvOverrides() error {
	if v := Env("HARNESS2_RUNS_DIR", ""); v != "" {
		c.Runtime.RunsDir = v
	}
	if v := Env("HARNESS2_AGY_BIN", ""); v != "" {
		c.Runtime.AgyBin = v
	}
	if v := Env("HARNESS2_AGY_SANDBOX", ""); v != "" {
		low := strings.ToLower(v)
		c.Runtime.AgySandbox = low == "1" || low == "true" || low == "yes"
	}
	if v := Env("HARNESS2_AGY_MAX_CONCURRENCY", ""); v != "" {
		n, err := EnvInt("HARNESS2_AGY_MAX_CONCURRENCY", c.Runtime.MaxConcurrency)
		if err != nil {
			return err
		}
		if n < 1 {
			return &Error{Msg: fmt.Sprintf("HARNESS2_AGY_MAX_CONCURRENCY must be >= 1, got %d", n)}
		}
		c.Runtime.MaxConcurrency = n
	}
	if v := Env("HARNESS2_SOLVER_MODEL", ""); v != "" {
		c.Runtime.Models.Solver = v
	}
	if v := Env("HARNESS2_PROPOSER_MODEL", Env("HARNESS2_IMPROVER_MODEL", "")); v != "" {
		c.Runtime.Models.Proposer = v
	}
	if v := Env("HARNESS2_SELECTOR_MODEL", ""); v != "" {
		c.Runtime.Models.Selector = v
	}
	if v := Env("HARNESS2_JUDGE_MODEL", ""); v != "" {
		c.Runtime.Models.Judge = v
	}
	if v := Env("HARNESS2_SPANNERCG", ""); v != "" {
		low := strings.ToLower(v)
		c.Runtime.SpannerCG.Enabled = low == "1" || low == "true" || low == "yes"
	}
	if v := Env("HARNESS2_SPANNERCG_BACKEND", ""); v != "" {
		c.Runtime.SpannerCG.Backend = v
	}
	if v := Env("HARNESS2_SPANNERCG_ENDPOINT", ""); v != "" {
		c.Runtime.SpannerCG.Endpoint = v
	}
	if v := Env("HARNESS2_SPANNERCG_PROJECT_PATH", ""); v != "" {
		c.Runtime.SpannerCG.ProjectPath = v
	}
	if v := Env("HARNESS2_SPANNERCG_BIN", ""); v != "" {
		c.Runtime.SpannerCG.Bin = v
	}
	return nil
}

// ToRuntime converts the config's RuntimeConfig into the legacy Runtime struct,
// resolving relative paths against baseDir.
func (c ProjectConfig) ToRuntime(baseDir string) Runtime {
	runsDir := ResolveConfigPath(baseDir, c.Runtime.RunsDir)
	if runsDir == "" {
		runsDir = filepath.Join(baseDir, "runs")
	}
	agyBin := strings.TrimSpace(c.Runtime.AgyBin)
	if agyBin == "" {
		agyBin = ResolveAgyBin()
	}
	solver := strings.TrimSpace(c.Runtime.Models.Solver)
	if solver == "" {
		solver = DefaultSolverModel
	}
	proposer := strings.TrimSpace(c.Runtime.Models.Proposer)
	if proposer == "" {
		proposer = DefaultProposerModel
	}
	selector := strings.TrimSpace(c.Runtime.Models.Selector)
	if selector == "" {
		selector = proposer
	}
	maxConc := c.Runtime.MaxConcurrency
	if maxConc < 1 {
		maxConc = DefaultMaxConcurrency
	}
	spBackend := strings.ToLower(strings.TrimSpace(c.Runtime.SpannerCG.Backend))
	if spBackend == "" {
		spBackend = "sqlite"
	}
	spEndpoint := strings.TrimSpace(c.Runtime.SpannerCG.Endpoint)
	if spEndpoint == "" && spBackend == "omni" {
		spEndpoint = "127.0.0.1:15000"
	}
	spProjPath := expandHomePath(strings.TrimSpace(c.Runtime.SpannerCG.ProjectPath))
	if spProjPath == "" && spBackend == "sqlite" {
		spProjPath = expandHomePath("~/.local/share/cine-graph-all")
	} else if spProjPath != "" && !filepath.IsAbs(spProjPath) {
		spProjPath = ResolveConfigPath(baseDir, spProjPath)
	}
	spMaxFiles := c.Runtime.SpannerCG.MaxFiles
	if spMaxFiles <= 0 {
		spMaxFiles = 2
	}
	return Runtime{
		RunsDir:              runsDir,
		AgyBin:               agyBin,
		AgySandbox:           c.Runtime.AgySandbox,
		MaxConcurrency:       maxConc,
		ProposerModel:        proposer,
		SelectorModel:        selector,
		SolverModel:          solver,
		JudgeModel:           strings.TrimSpace(c.Runtime.Models.Judge),
		SpannerCGEnabled:     c.Runtime.SpannerCG.Enabled,
		SpannerCGBackend:     spBackend,
		SpannerCGEndpoint:    spEndpoint,
		SpannerCGProjectPath: spProjPath,
		SpannerCGBin:         strings.TrimSpace(c.Runtime.SpannerCG.Bin),
		SpannerCGMaxFiles:    spMaxFiles,
	}
}

// ResolveSuite returns a copy of the named suite with paths resolved against baseDir
// and unset defaults inherited from RuntimeConfig / WorkConfig.
func (c ProjectConfig) ResolveSuite(name, baseDir string) (SuiteConfig, error) {
	sc, ok := c.Suites[name]
	if !ok {
		names := make([]string, 0, len(c.Suites))
		for k := range c.Suites {
			names = append(names, k)
		}
		slices.Sort(names)
		return SuiteConfig{}, fmt.Errorf("config: unknown suite %q (available: %s)", name, strings.Join(names, ", "))
	}
	out := sc
	out.Manifest = ResolveConfigPath(baseDir, sc.Manifest)
	out.Issues = ResolveConfigPath(baseDir, sc.Issues)
	out.Repo = ResolveConfigPath(baseDir, sc.Repo)
	bh := sc.BaseHarness
	if bh == "" {
		bh = c.Runtime.BaseHarness
	}
	out.BaseHarness = ResolveConfigPath(baseDir, bh)
	if out.K <= 0 {
		out.K = 1
	}
	if len(out.Modes) == 0 {
		out.Modes = []string{"parallel"}
	}
	if out.Workers <= 0 {
		out.Workers = max(1, c.Work.Workers)
	}
	if out.Split == "" {
		out.Split = "all"
	}
	return out, nil
}

func expandHomePath(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

// ResolveConfigPath resolves path relative to baseDir if non-empty and relative.
func ResolveConfigPath(baseDir, p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	if filepath.IsAbs(trimmed) {
		return filepath.Clean(trimmed)
	}
	if baseDir == "" {
		abs, err := filepath.Abs(trimmed)
		if err == nil {
			return abs
		}
		return filepath.Clean(trimmed)
	}
	return filepath.Clean(filepath.Join(baseDir, trimmed))
}

// SaveProjectConfig validates and writes cfg atomically as pretty-printed JSON.
func SaveProjectConfig(path string, cfg ProjectConfig) error {
	if err := ValidateProjectConfig(cfg); err != nil {
		return err
	}
	enc, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return fsx.AtomicWrite(path, append(enc, '\n'), 0o644)
}

// ValidateProjectConfig checks semantic bounds and allowed enum values on cfg.
func ValidateProjectConfig(cfg ProjectConfig) error {
	if cfg.SchemaVersion != ConfigSchemaVersion {
		return fmt.Errorf("config: unsupported schema_version %d (expected %d)", cfg.SchemaVersion, ConfigSchemaVersion)
	}
	if cfg.Runtime.MaxConcurrency < 1 {
		return fmt.Errorf("config: runtime.max_concurrency must be >= 1, got %d", cfg.Runtime.MaxConcurrency)
	}
	if b := strings.ToLower(strings.TrimSpace(cfg.Runtime.SpannerCG.Backend)); b != "" && b != "sqlite" && b != "omni" && b != "cloud" {
		return fmt.Errorf("config: runtime.spannercg.backend must be sqlite, omni, or cloud, got %q", cfg.Runtime.SpannerCG.Backend)
	}
	if cfg.Verify.TimeoutSec < 1 {
		return fmt.Errorf("config: verify.timeout_sec must be >= 1, got %d", cfg.Verify.TimeoutSec)
	}
	workMode := strings.ToLower(strings.TrimSpace(cfg.Work.Mode))
	if workMode != "" && workMode != "fast" && workMode != "refine" {
		return fmt.Errorf("config: work.mode must be fast or refine, got %q", cfg.Work.Mode)
	}
	if cfg.Work.K < 1 {
		return fmt.Errorf("config: work.k must be >= 1, got %d", cfg.Work.K)
	}
	if cfg.Work.Workers < 1 {
		return fmt.Errorf("config: work.workers must be >= 1, got %d", cfg.Work.Workers)
	}
	recMode := strings.ToLower(strings.TrimSpace(cfg.Work.RecursionMode))
	if recMode != "" && recMode != "parallel" && recMode != "sequential" && recMode != "agg" && recMode != "seq" {
		return fmt.Errorf("config: work.recursion_mode must be parallel or sequential, got %q", cfg.Work.RecursionMode)
	}
	if cfg.Eval.MinCoveragePct < 0 || cfg.Eval.MinCoveragePct > 100 {
		return fmt.Errorf("config: eval.min_coverage_pct must be in [0, 100], got %.2f", cfg.Eval.MinCoveragePct)
	}
	if cfg.Eval.MaxScoreRegressionPct < 0 || cfg.Eval.MaxScoreRegressionPct > 100 {
		return fmt.Errorf("config: eval.max_score_regression_pct must be in [0, 100], got %.2f", cfg.Eval.MaxScoreRegressionPct)
	}
	pMode := strings.ToLower(strings.TrimSpace(cfg.Promote.Mode))
	if pMode != "" && pMode != "direct" && pMode != "curator" {
		return fmt.Errorf("config: promote.mode must be direct or curator, got %q", cfg.Promote.Mode)
	}
	if cfg.Promote.MinScoreFrac < 0 || cfg.Promote.MinScoreFrac > 1 {
		return fmt.Errorf("config: promote.min_score_frac must be in [0, 1], got %.2f", cfg.Promote.MinScoreFrac)
	}
	if cfg.Promote.AlwaysOnBudgetBytes < 1 || cfg.Promote.AlwaysOnBudgetBytes > 24000 {
		return fmt.Errorf("config: promote.always_on_budget_bytes must be in [1, 24000], got %d", cfg.Promote.AlwaysOnBudgetBytes)
	}
	conf := strings.ToLower(strings.TrimSpace(cfg.Promote.MinConfidence))
	if conf != "" && conf != "low" && conf != "medium" && conf != "high" {
		return fmt.Errorf("config: promote.min_confidence must be low, medium, or high, got %q", cfg.Promote.MinConfidence)
	}
	validVerdicts := map[string]bool{
		"helped":             true,
		"confounded":         true,
		"no observed effect": true,
		"hurt":               true,
	}
	for _, v := range cfg.Promote.AllowedVerdicts {
		if !validVerdicts[strings.ToLower(strings.TrimSpace(v))] {
			return fmt.Errorf("config: promote.allowed_verdicts contains unknown verdict %q", v)
		}
	}
	for name, sc := range cfg.Suites {
		if strings.TrimSpace(name) == "" {
			return errors.New("config: suites map contains empty suite name")
		}
		if sc.K < 0 {
			return fmt.Errorf("config: suite %q k must be >= 0, got %d", name, sc.K)
		}
		if sc.Workers < 0 {
			return fmt.Errorf("config: suite %q workers must be >= 0, got %d", name, sc.Workers)
		}
		if sc.MaxTasks < 0 {
			return fmt.Errorf("config: suite %q max_tasks must be >= 0, got %d", name, sc.MaxTasks)
		}
		if sc.Split != "" && sc.Split != "all" && sc.Split != "train" && sc.Split != "test" {
			return fmt.Errorf("config: suite %q split must be all, train, or test, got %q", name, sc.Split)
		}
		for _, m := range sc.Modes {
			low := strings.ToLower(strings.TrimSpace(m))
			if low != "parallel" && low != "sequential" && low != "agg" && low != "seq" && low != "both" {
				return fmt.Errorf("config: suite %q has invalid mode %q", name, m)
			}
		}
	}
	return nil
}

// DiscoverStarterConfig scans rootDir for `harnesses/` and `workloads/*/{tasks.json,issues.json}`
// and constructs a ready-to-use ProjectConfig.
func DiscoverStarterConfig(rootDir string) ProjectConfig {
	cfg := DefaultProjectConfig()

	// Pick cine-base if present, otherwise godev-base.
	if st, err := os.Stat(filepath.Join(rootDir, "harnesses", "cine-base")); err == nil && st.IsDir() {
		cfg.Runtime.BaseHarness = "./harnesses/cine-base"
		cfg.Promote.TargetHarness = "./harnesses/cine-base"
	} else if st, err := os.Stat(filepath.Join(rootDir, "harnesses", "godev-base")); err == nil && st.IsDir() {
		cfg.Runtime.BaseHarness = "./harnesses/godev-base"
		cfg.Promote.TargetHarness = "./harnesses/godev-base"
	}

	entries, err := os.ReadDir(filepath.Join(rootDir, "workloads"))
	if err != nil {
		return cfg
	}
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		dirName := ent.Name()
		wDir := filepath.Join(rootDir, "workloads", dirName)
		tasksPath := filepath.Join(wDir, "tasks.json")
		issuesPath := filepath.Join(wDir, "issues.json")

		var sc SuiteConfig
		suiteKey := dirName
		hasAny := false
		if raw, rErr := os.ReadFile(tasksPath); rErr == nil {
			sc.Manifest = "./workloads/" + dirName + "/tasks.json"
			hasAny = true
			var hdr struct {
				Name       string `json:"name"`
				GoProxyOff *bool  `json:"go_proxy_off"`
			}
			if json.Unmarshal(raw, &hdr) == nil {
				if strings.TrimSpace(hdr.Name) != "" {
					suiteKey = strings.TrimSpace(hdr.Name)
				}
				sc.GoProxyOff = hdr.GoProxyOff
			}
		}
		if raw, rErr := os.ReadFile(issuesPath); rErr == nil {
			sc.Issues = "./workloads/" + dirName + "/issues.json"
			hasAny = true
			var wrapped struct {
				Issues []struct {
					Repo string `json:"repo"`
				} `json:"issues"`
			}
			if json.Unmarshal(raw, &wrapped) == nil && len(wrapped.Issues) > 0 && wrapped.Issues[0].Repo != "" {
				sc.Repo = wrapped.Issues[0].Repo
			}
		}
		if !hasAny {
			continue
		}
		sc.BaseHarness = cfg.Runtime.BaseHarness
		sc.K = 1
		sc.Modes = []string{"parallel"}
		sc.Workers = 2
		sc.Tag = "helium"
		cfg.Suites[suiteKey] = sc
	}
	return cfg
}

// ProjectConfigJSONSchema returns a JSON Schema Draft 2020-12 document describing `charness.json`.
func ProjectConfigJSONSchema() map[string]any {
	return map[string]any{
		"$schema":              "https://json-schema.org/draft/2020-12/schema",
		"$id":                  "https://cine-harness2go.local/schemas/charness.v1.json",
		"title":                "charness2go Project Configuration",
		"type":                 "object",
		"required":             []string{"schema_version", "runtime"},
		"additionalProperties": false,
		"properties": map[string]any{
			"schema_version": map[string]any{"type": "integer", "const": ConfigSchemaVersion},
			"runtime": map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"properties": map[string]any{
					"runs_dir":        map[string]any{"type": "string"},
					"agy_bin":         map[string]any{"type": "string"},
					"agy_sandbox":     map[string]any{"type": "boolean"},
					"max_concurrency": map[string]any{"type": "integer", "minimum": 1},
					"go_proxy_off":    map[string]any{"type": "boolean"},
					"base_harness":    map[string]any{"type": "string"},
					"models": map[string]any{
						"type":                 "object",
						"additionalProperties": false,
						"properties": map[string]any{
							"solver":   map[string]any{"type": "string"},
							"proposer": map[string]any{"type": "string"},
							"selector": map[string]any{"type": "string"},
							"judge":    map[string]any{"type": "string"},
						},
					},
				},
			},
			"suites": map[string]any{
				"type": "object",
				"additionalProperties": map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					"properties": map[string]any{
						"description":   map[string]any{"type": "string"},
						"manifest":      map[string]any{"type": "string"},
						"issues":        map[string]any{"type": "string"},
						"repo":          map[string]any{"type": "string"},
						"branch_prefix": map[string]any{"type": "string"},
						"base_harness":  map[string]any{"type": "string"},
						"k":             map[string]any{"type": "integer", "minimum": 1},
						"modes":         map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": []string{"parallel", "sequential", "agg", "seq", "both"}}},
						"workers":       map[string]any{"type": "integer", "minimum": 1},
						"tag":           map[string]any{"type": "string"},
						"split":         map[string]any{"type": "string", "enum": []string{"all", "train", "test"}},
						"only_domains":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"only_tasks":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"max_tasks":     map[string]any{"type": "integer", "minimum": 0},
						"go_proxy_off":  map[string]any{"type": "boolean"},
					},
				},
			},
			"verify": map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"properties": map[string]any{
					"race":             map[string]any{"type": "boolean"},
					"vet":              map[string]any{"type": "boolean"},
					"lint":             map[string]any{"type": "boolean"},
					"ci_script":        map[string]any{"type": "boolean"},
					"collect_coverage": map[string]any{"type": "boolean"},
					"timeout_sec":      map[string]any{"type": "integer", "minimum": 1},
				},
			},
			"work": map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"properties": map[string]any{
					"mode":             map[string]any{"type": "string", "enum": []string{"fast", "refine"}},
					"k":                map[string]any{"type": "integer", "minimum": 1},
					"recursion_mode":   map[string]any{"type": "string", "enum": []string{"parallel", "sequential"}},
					"workers":          map[string]any{"type": "integer", "minimum": 1},
					"runs_dir":         map[string]any{"type": "string"},
					"library_root":     map[string]any{"type": "string"},
					"history_log":      map[string]any{"type": "string"},
					"workspace_tar":    map[string]any{"type": "string"},
					"require_verified": map[string]any{"type": "boolean"},
					"json_schema":      map[string]any{"type": "boolean"},
					"delivery": map[string]any{
						"type":                 "object",
						"additionalProperties": false,
						"properties": map[string]any{
							"export_gem_out":      map[string]any{"type": "string"},
							"gem_apply":           map[string]any{"type": "boolean"},
							"gem_apply_bin":       map[string]any{"type": "string"},
							"repos_root":          map[string]any{"type": "string"},
							"no_push":             map[string]any{"type": "boolean"},
							"merge":               map[string]any{"type": "boolean"},
							"pack":                map[string]any{"type": "boolean"},
							"keep":                map[string]any{"type": "boolean"},
							"skip_ci":             map[string]any{"type": "boolean"},
							"run_ci":              map[string]any{"type": "boolean"},
							"gem_pack_bin":        map[string]any{"type": "string"},
							"gem_pack_out":        map[string]any{"type": "string"},
							"gem_pack_scip_out":   map[string]any{"type": "string"},
							"gem_pack_repos_list": map[string]any{"type": "string"},
							"gem_pack_no_fetch":   map[string]any{"type": "boolean"},
							"graph_sync_bin":      map[string]any{"type": "string"},
						},
					},
				},
			},
			"eval": map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"properties": map[string]any{
					"output_dir":               map[string]any{"type": "string"},
					"min_coverage_pct":         map[string]any{"type": "number", "minimum": 0, "maximum": 100},
					"max_score_regression_pct": map[string]any{"type": "number", "minimum": 0, "maximum": 100},
					"baselines":                map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				},
			},
			"promote": map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"properties": map[string]any{
					"target_harness":         map[string]any{"type": "string"},
					"mode":                   map[string]any{"type": "string", "enum": []string{"direct", "curator"}},
					"curator_model":          map[string]any{"type": "string"},
					"min_score_frac":         map[string]any{"type": "number", "minimum": 0, "maximum": 1},
					"require_ci_pass":        map[string]any{"type": "boolean"},
					"allowed_verdicts":       map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": []string{"helped", "confounded", "no observed effect", "hurt"}}},
					"min_confidence":         map[string]any{"type": "string", "enum": []string{"low", "medium", "high"}},
					"always_on_budget_bytes": map[string]any{"type": "integer", "minimum": 1, "maximum": 24000},
					"exclude_paths":          map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				},
			},
			"web": map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"properties": map[string]any{
					"addr":          map[string]any{"type": "string"},
					"allowed_roots": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				},
			},
		},
	}
}
