package config_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bdkaizer/cine-harness2go/internal/config"
)

func TestProjectConfigParseValidateSaveAndPrecedence(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "charness.json")

	raw := `{
  "schema_version": 1,
  "runtime": {
    "runs_dir": "./custom-runs",
    "max_concurrency": 3,
    "go_proxy_off": true,
    "base_harness": "./harnesses/cine-base",
    "models": {
      "solver": "gemini-helium-medium",
      "proposer": "gemini-4-neon-high",
      "selector": "gemini-4-neon-high"
    }
  },
  "suites": {
    "demo": {
      "manifest": "./workloads/demo/tasks.json",
      "repo": "./repos/demo",
      "k": 2,
      "modes": ["parallel"],
      "workers": 3,
      "tag": "v1"
    }
  },
  "promote": {
    "target_harness": "./harnesses/cine-base",
    "mode": "direct",
    "min_score_frac": 0.9,
    "require_ci_pass": true,
    "allowed_verdicts": ["helped"],
    "min_confidence": "medium",
    "always_on_budget_bytes": 22000,
    "exclude_paths": ["*/README.md"]
  }
}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}

	// Env var should override JSON value.
	t.Setenv("HARNESS2_SOLVER_MODEL", "gemini-4-hydrogen-medium")
	cfg, baseDir, loaded, err := config.LoadEffectiveConfig(tmp, "")
	if err != nil {
		t.Fatalf("LoadEffectiveConfig: %v", err)
	}
	if loaded != cfgPath || baseDir != tmp {
		t.Fatalf("loaded=%q baseDir=%q want %q / %q", loaded, baseDir, cfgPath, tmp)
	}
	if cfg.Runtime.Models.Solver != "gemini-4-hydrogen-medium" {
		t.Fatalf("env override failed: solver=%q", cfg.Runtime.Models.Solver)
	}
	if cfg.Runtime.MaxConcurrency != 3 {
		t.Fatalf("json max_concurrency = %d, want 3", cfg.Runtime.MaxConcurrency)
	}

	rt := cfg.ToRuntime(baseDir)
	if rt.RunsDir != filepath.Join(tmp, "custom-runs") {
		t.Fatalf("resolved RunsDir = %q", rt.RunsDir)
	}

	suite, err := cfg.ResolveSuite("demo", baseDir)
	if err != nil {
		t.Fatalf("ResolveSuite: %v", err)
	}
	if suite.Manifest != filepath.Join(tmp, "workloads", "demo", "tasks.json") {
		t.Fatalf("suite manifest = %q", suite.Manifest)
	}
	if suite.BaseHarness != filepath.Join(tmp, "harnesses", "cine-base") {
		t.Fatalf("suite base_harness = %q", suite.BaseHarness)
	}

	// Save round-trip.
	outPath := filepath.Join(tmp, "saved.json")
	if err := config.SaveProjectConfig(outPath, cfg); err != nil {
		t.Fatalf("SaveProjectConfig: %v", err)
	}
	if _, _, err := config.LoadProjectConfig(outPath); err != nil {
		t.Fatalf("reload saved config: %v", err)
	}
}

func TestProjectConfigRejectsUnknownFieldsAndBadValues(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "unknown field",
			raw:  `{"schema_version": 1, "bogus": true}`,
			want: "unknown field",
		},
		{
			name: "bad schema version",
			raw:  `{"schema_version": 99}`,
			want: "unsupported schema_version",
		},
		{
			name: "bad promote mode",
			raw:  `{"schema_version": 1, "promote": {"mode": "magic"}}`,
			want: "promote.mode",
		},
		{
			name: "bad verdict",
			raw:  `{"schema_version": 1, "promote": {"allowed_verdicts": ["awesome"]}}`,
			want: "allowed_verdicts",
		},
		{
			name: "trailing garbage",
			raw:  `{"schema_version": 1} {"extra": 1}`,
			want: "trailing data",
		},
	}
	for _, tc := range cases {
		_, err := config.ParseProjectConfig([]byte(tc.raw))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: err=%v want substring %q", tc.name, err, tc.want)
		}
	}
}

func TestDiscoverStarterConfigAndJSONSchema(t *testing.T) {
	t.Parallel()

	defCfg := config.DefaultProjectConfig()
	if !defCfg.Runtime.Gopls.Enabled {
		t.Fatalf("expected DefaultProjectConfig().Runtime.Gopls.Enabled = true")
	}

	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.DiscoverStarterConfig(repoRoot)
	if !cfg.Runtime.Gopls.Enabled {
		t.Fatalf("expected DiscoverStarterConfig().Runtime.Gopls.Enabled = true")
	}
	if err := config.ValidateProjectConfig(cfg); err != nil {
		t.Fatalf("starter config invalid: %v", err)
	}
	if _, ok := cfg.Suites["cine-fx"]; !ok {
		t.Fatalf("expected discovered cine-fx suite, got %+v", cfg.Suites)
	}
	if _, ok := cfg.Suites["cine-replay"]; !ok {
		t.Fatalf("expected discovered cine-replay suite, got %+v", cfg.Suites)
	}

	schema := config.ProjectConfigJSONSchema()
	b, err := json.Marshal(schema)
	if err != nil || !strings.Contains(string(b), `"schema_version"`) {
		t.Fatalf("schema marshal failed: err=%v len=%d", err, len(b))
	}
}

func TestCentralConfigInstallAndDiscoveryPrecedence(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("CHARNESS_CONFIG", "")
	t.Setenv("CHARNESS_CONFIG_DIR", "")

	repoDir := filepath.Join(fakeHome, "cine", "cine-harness2go")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	srcPath := filepath.Join(repoDir, "charness.json")
	raw := `{
  "schema_version": 1,
  "runtime": {
    "runs_dir": "./runs",
    "base_harness": "./harnesses/cine-base"
  },
  "suites": {
    "cine-fx": {
      "manifest": "./workloads/cine-fx/tasks.json",
      "repo": "../cine-fx"
    }
  }
}`
	if err := os.WriteFile(srcPath, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Install symlink into ~/cine/.config/charness.json.
	res, err := config.InstallConfigFile(srcPath, "", false)
	if err != nil {
		t.Fatalf("InstallConfigFile(symlink): %v", err)
	}
	wantDest := filepath.Join(fakeHome, "cine", ".config", "charness.json")
	if res.DestPath != wantDest || res.Mode != "symlink" || res.BaseDir != repoDir || res.SuitesCount != 1 {
		t.Fatalf("unexpected InstallResult: %+v", res)
	}
	lst, err := os.Lstat(wantDest)
	if err != nil || lst.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected symlink at %s, err=%v", wantDest, err)
	}

	// 2. Auto-discover central config from an unrelated working directory.
	otherDir := filepath.Join(fakeHome, "cine", "harness2go")
	if err := os.MkdirAll(otherDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg, baseDir, loaded, err := config.LoadEffectiveConfig(otherDir, "")
	if err != nil {
		t.Fatalf("LoadEffectiveConfig(otherDir): %v", err)
	}
	if loaded != wantDest {
		t.Fatalf("loaded = %q, want %q", loaded, wantDest)
	}
	if baseDir != repoDir {
		t.Fatalf("baseDir = %q, want %q (repoDir)", baseDir, repoDir)
	}
	sc, err := cfg.ResolveSuite("cine-fx", baseDir)
	if err != nil {
		t.Fatalf("ResolveSuite: %v", err)
	}
	if sc.Repo != filepath.Join(fakeHome, "cine", "cine-fx") {
		t.Fatalf("suite.Repo = %q, want %q", sc.Repo, filepath.Join(fakeHome, "cine", "cine-fx"))
	}

	// 3. SaveProjectConfig through the symlink preserves the symlink and updates srcPath.
	cfg.Runtime.MaxConcurrency = 4
	if err := config.SaveProjectConfig(wantDest, cfg); err != nil {
		t.Fatalf("SaveProjectConfig(symlink): %v", err)
	}
	if lst2, lErr := os.Lstat(wantDest); lErr != nil || lst2.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("SaveProjectConfig broke symlink at %s", wantDest)
	}
	reloaded, _, err := config.LoadProjectConfig(srcPath)
	if err != nil || reloaded.Runtime.MaxConcurrency != 4 {
		t.Fatalf("srcPath not updated via symlink: max_concurrency=%d err=%v", reloaded.Runtime.MaxConcurrency, err)
	}

	// 4. Local ./charness.json overrides ~/cine/.config/charness.json.
	localCfg := filepath.Join(otherDir, "charness.json")
	if err := os.WriteFile(localCfg, []byte(`{"schema_version": 1, "runtime": {"max_concurrency": 7}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfgLocal, baseLocal, loadedLocal, err := config.LoadEffectiveConfig(otherDir, "")
	if err != nil {
		t.Fatalf("LoadEffectiveConfig(local override): %v", err)
	}
	if loadedLocal != localCfg || baseLocal != otherDir || cfgLocal.Runtime.MaxConcurrency != 7 {
		t.Fatalf("local override failed: loaded=%q base=%q max=%d", loadedLocal, baseLocal, cfgLocal.Runtime.MaxConcurrency)
	}

	// 5. CHARNESS_CONFIG overrides ./charness.json.
	t.Setenv("CHARNESS_CONFIG", wantDest)
	cfgEnv, baseEnv, loadedEnv, err := config.LoadEffectiveConfig(otherDir, "")
	if err != nil {
		t.Fatalf("LoadEffectiveConfig(CHARNESS_CONFIG): %v", err)
	}
	if loadedEnv != wantDest || baseEnv != repoDir || cfgEnv.Runtime.MaxConcurrency != 4 {
		t.Fatalf("CHARNESS_CONFIG override failed: loaded=%q base=%q max=%d", loadedEnv, baseEnv, cfgEnv.Runtime.MaxConcurrency)
	}

	// 6. Install in --copy mode replaces symlink with regular file and pins runtime.project_root.
	resCopy, err := config.InstallConfigFile(srcPath, wantDest, true)
	if err != nil {
		t.Fatalf("InstallConfigFile(copy): %v", err)
	}
	if resCopy.Mode != "copy" || resCopy.BaseDir != repoDir {
		t.Fatalf("unexpected copy InstallResult: %+v", resCopy)
	}
	lstCopy, err := os.Lstat(wantDest)
	if err != nil || lstCopy.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("expected regular file after copy install, mode=%v err=%v", lstCopy.Mode(), err)
	}
	copiedCfg, copiedBase, err := config.LoadProjectConfig(wantDest)
	if err != nil || copiedBase != repoDir || copiedCfg.Runtime.ProjectRoot != repoDir {
		t.Fatalf("copied config base/project_root mismatch: base=%q project_root=%q err=%v",
			copiedBase, copiedCfg.Runtime.ProjectRoot, err)
	}
}
