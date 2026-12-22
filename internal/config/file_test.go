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

	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.DiscoverStarterConfig(repoRoot)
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
