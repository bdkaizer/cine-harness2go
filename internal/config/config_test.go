package config_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bdkaizer/cine-harness2go/internal/config"
)

func TestParseDotEnvAndPrecedence(t *testing.T) {
	src := `
# Comment line
export HARNESS2_PROPOSER_MODEL="gemini-4-neon-xhigh"
HARNESS2_SOLVER_MODEL='gemini-4-hydrogen-high'
HARNESS2_AGY_MAX_CONCURRENCY=4 # inline comment
QUOTED_HASH="keep # inside quotes"
INVALID-KEY=ignored
`
	got := config.ParseDotEnv(src)
	if got["HARNESS2_PROPOSER_MODEL"] != "gemini-4-neon-xhigh" {
		t.Fatalf("proposer = %q", got["HARNESS2_PROPOSER_MODEL"])
	}
	if got["HARNESS2_SOLVER_MODEL"] != "gemini-4-hydrogen-high" {
		t.Fatalf("solver = %q", got["HARNESS2_SOLVER_MODEL"])
	}
	if got["HARNESS2_AGY_MAX_CONCURRENCY"] != "4" {
		t.Fatalf("concurrency = %q", got["HARNESS2_AGY_MAX_CONCURRENCY"])
	}
	if got["QUOTED_HASH"] != "keep # inside quotes" {
		t.Fatalf("quoted hash = %q", got["QUOTED_HASH"])
	}
	if _, exists := got["INVALID-KEY"]; exists {
		t.Fatalf("hyphenated key should be ignored")
	}

	envFile := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(envFile, []byte("HARNESS2_TEST_DOTENV_VAR=from_file\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HARNESS2_TEST_DOTENV_VAR", "from_shell")
	if err := config.LoadDotEnv(envFile); err != nil {
		t.Fatal(err)
	}
	if gotShell := config.Env("HARNESS2_TEST_DOTENV_VAR", ""); gotShell != "from_shell" {
		t.Fatalf("shell env should win over .env, got %q", gotShell)
	}
}

func TestScrubEnvAndProviderKeys(t *testing.T) {
	t.Parallel()

	base := []string{
		"PATH=/usr/bin",
		"OPENAI_API_KEY=sk-secret",
		"GEMINI_API_KEY=gm-secret",
		"GITHUB_TOKEN=ghp-secret",
		"SAFE_VAR=ok",
	}
	scrubbed := config.ScrubEnv(base, config.ProviderKeys("google/gemini-pro")...)
	if slices.Contains(scrubbed, "OPENAI_API_KEY=sk-secret") || slices.Contains(scrubbed, "GITHUB_TOKEN=ghp-secret") {
		t.Fatalf("expected non-google secrets removed: %v", scrubbed)
	}
	if !slices.Contains(scrubbed, "GEMINI_API_KEY=gm-secret") || !slices.Contains(scrubbed, "SAFE_VAR=ok") {
		t.Fatalf("expected kept google key and SAFE_VAR: %v", scrubbed)
	}

	for _, kv := range config.ScrubEnv(base) {
		k, _, _ := strings.Cut(kv, "=")
		if slices.Contains(config.ScrubbedEnvKeys, k) {
			t.Fatalf("secret %s leaked through ScrubEnv", k)
		}
	}
}
