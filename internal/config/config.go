// Package config manages environment/.env loading, secret scrubbing, and
// runtime model and concurrency settings for Harness².
package config

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Core method and concurrency constants matching the Python reference.
const (
	// MethodVersion identifies the Harness² on-disk run config format.
	MethodVersion = 2
	// PhaseWidth caps concurrent stage proposals or solver rollouts within a phase.
	PhaseWidth = 2
	// TransportAttempts caps CLI session retries on transient transport failure.
	TransportAttempts = 2
	// DefaultMaxConcurrency is the default shared semaphore size for agy invocations.
	DefaultMaxConcurrency = 2
	// DefaultProposerModel is the default agy model ID for harness editing stages.
	DefaultProposerModel = "gemini-4-neon-high"
	// DefaultSelectorModel is the default agy model ID for blind selection and reflection.
	DefaultSelectorModel = "gemini-4-neon-high"
	// DefaultSolverModel is the default agy model ID for benchmark rollouts.
	DefaultSolverModel = "gemini-4-neon-low"
	// DefaultJudgeModel is the default agy model ID for opt-in adversarial LLM judging.
	DefaultJudgeModel = "gemini-4-neon-medium"
)

// Error represents a missing or malformed deployment setting with remediation guidance.
type Error struct {
	Msg string
}

// Error returns the human-readable configuration error message.
func (e *Error) Error() string {
	return e.Msg
}

// ScrubbedEnvKeys lists the credential and gateway environment variables removed
// from every child subprocess unless explicitly allowlisted via ScrubEnv.
var ScrubbedEnvKeys = []string{
	"HARNESS2_JUDGE_API_KEY",
	"HARNESS2_BRIDGE_KEY",
	"HARNESS2_CODEX_API_KEY",
	"ANTHROPIC_API_KEY",
	"ANTHROPIC_AUTH_TOKEN",
	"ANTHROPIC_BASE_URL",
	"ANTHROPIC_BEDROCK_BASE_URL",
	"CLAUDE_CODE_USE_BEDROCK",
	"OPENAI_API_KEY",
	"GEMINI_API_KEY",
	"GOOGLE_API_KEY",
	"GOOGLE_GENERATIVE_AI_API_KEY",
	"GITHUB_TOKEN",
	"GH_TOKEN",
	"SLACK_BOT_TOKEN",
	"SLACK_WEBHOOK_URL",
	"JIRA_API_TOKEN",
	"AWS_ACCESS_KEY_ID",
	"AWS_SECRET_ACCESS_KEY",
	"AWS_SESSION_TOKEN",
	"AWS_BEARER_TOKEN_BEDROCK",
}

// ParseDotEnv parses `.env` text into key-value pairs, handling blank lines, `#`
// comments, `export ` prefixes, single/double quotes, and ` #` inline comments.
func ParseDotEnv(text string) map[string]string {
	out := make(map[string]string)
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") || !strings.Contains(line, "=") {
			continue
		}
		if strings.HasPrefix(line, "export ") {
			line = strings.TrimLeft(line[len("export "):], " \t")
		}
		key, val, _ := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !isEnvIdent(key) {
			continue
		}
		val = strings.TrimSpace(val)
		if len(val) >= 2 && (val[0] == '\'' || val[0] == '"') && val[len(val)-1] == val[0] {
			val = val[1 : len(val)-1]
		} else if idx := strings.Index(val, " #"); idx >= 0 {
			val = strings.TrimRight(val[:idx], " \t")
		}
		if _, exists := out[key]; !exists {
			out[key] = val
		}
	}
	return out
}

func isEnvIdent(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		isUpper := r >= 'A' && r <= 'Z'
		isLower := r >= 'a' && r <= 'z'
		isDigit := r >= '0' && r <= '9'
		if !isUpper && !isLower && !isDigit && r != '_' {
			return false
		}
	}
	return true
}

// LoadDotEnv reads KEY=VALUE pairs from path and sets any variable not already
// present in the process environment (shell values take precedence). A missing
// file is ignored without error.
func LoadDotEnv(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("config: read %s: %w", path, err)
	}
	parsed := ParseDotEnv(string(data))
	for k, v := range parsed {
		if _, ok := os.LookupEnv(k); !ok {
			if setErr := os.Setenv(k, v); setErr != nil {
				return fmt.Errorf("config: setenv %s: %w", k, setErr)
			}
		}
	}
	return nil
}

// Env returns the environment variable named key, treating an empty string as
// unset and returning fallback instead.
func Env(key, fallback string) string {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	return v
}

// EnvInt parses an integer environment variable or returns fallback when unset/empty.
func EnvInt(key string, fallback int) (int, error) {
	v := Env(key, "")
	if v == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, &Error{Msg: fmt.Sprintf("%s must be an integer, got %q", key, v)}
	}
	return n, nil
}

// Require returns a non-empty environment variable or a *Error naming neededBy.
func Require(key, neededBy string) (string, error) {
	v := Env(key, "")
	if v == "" {
		return "", &Error{
			Msg: fmt.Sprintf("%s is required for %s; set it in .env or the shell (see .env.example)", key, neededBy),
		}
	}
	return v, nil
}

// ScrubEnv returns a filtered copy of baseEnv (`KEY=VALUE` entries; defaults to
// os.Environ() when baseEnv is nil) with ScrubbedEnvKeys removed unless listed in keep.
func ScrubEnv(baseEnv []string, keep ...string) []string {
	if baseEnv == nil {
		baseEnv = os.Environ()
	}
	drop := make(map[string]struct{}, len(ScrubbedEnvKeys))
	for _, k := range ScrubbedEnvKeys {
		if !slices.Contains(keep, k) {
			drop[k] = struct{}{}
		}
	}
	out := make([]string, 0, len(baseEnv))
	for _, kv := range baseEnv {
		k, _, _ := strings.Cut(kv, "=")
		if _, banned := drop[k]; banned {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// ProviderKeys returns the credential variable names needed by an OpenCode-style
// `provider/model` identifier.
func ProviderKeys(model string) []string {
	provider, _, hasSlash := strings.Cut(model, "/")
	if !hasSlash {
		return nil
	}
	switch provider {
	case "openai":
		return []string{"OPENAI_API_KEY"}
	case "anthropic":
		return []string{"ANTHROPIC_API_KEY", "ANTHROPIC_BASE_URL"}
	case "google":
		return []string{"GOOGLE_API_KEY", "GOOGLE_GENERATIVE_AI_API_KEY", "GEMINI_API_KEY"}
	case "amazon-bedrock":
		return []string{
			"AWS_ACCESS_KEY_ID",
			"AWS_SECRET_ACCESS_KEY",
			"AWS_SESSION_TOKEN",
			"AWS_BEARER_TOKEN_BEDROCK",
		}
	default:
		return nil
	}
}

// Runtime holds resolved runtime model, CLI, and directory configuration (Decision D17).
type Runtime struct {
	RunsDir              string
	DBPath               string
	DBBackupDir          string
	DBBackupKeep         int
	AgyBin               string
	AgySandbox           bool
	MaxConcurrency       int
	ProposerModel        string
	SelectorModel        string
	SolverModel          string
	JudgeModel           string
	SpannerCGEnabled     bool
	SpannerCGBackend     string
	SpannerCGEndpoint    string
	SpannerCGProjectPath string
	SpannerCGBin         string
	SpannerCGMaxFiles    int
	GoplsEnabled         bool
	GoplsBin             string
}

// ResolveAgyBin returns the configured `HARNESS2_AGY_BIN` binary path, falling
// back to `agy` on `$PATH`, then `$HOME/.local/bin/agy` (common WSL2 install).
func ResolveAgyBin() string {
	if explicit := Env("HARNESS2_AGY_BIN", ""); explicit != "" {
		return explicit
	}
	if found, err := exec.LookPath("agy"); err == nil && found != "" {
		return found
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cand := filepath.Join(home, ".local", "bin", "agy")
		if st, stErr := os.Stat(cand); stErr == nil && !st.IsDir() {
			return cand
		}
	}
	return "agy"
}

// FromEnv constructs a Runtime from environment variables and defaults rooted at repoRoot.
func FromEnv(repoRoot string) (Runtime, error) {
	maxConc, err := EnvInt("HARNESS2_AGY_MAX_CONCURRENCY", DefaultMaxConcurrency)
	if err != nil {
		return Runtime{}, err
	}
	if maxConc < 1 {
		return Runtime{}, &Error{Msg: fmt.Sprintf("HARNESS2_AGY_MAX_CONCURRENCY must be >= 1, got %d", maxConc)}
	}
	defaultRuns := filepath.Join(repoRoot, "runs")
	runsDir := Env("HARNESS2_RUNS_DIR", defaultRuns)
	absRuns, absErr := filepath.Abs(runsDir)
	if absErr == nil {
		runsDir = absRuns
	}

	solver := Env("HARNESS2_SOLVER_MODEL", DefaultSolverModel)
	proposer := Env("HARNESS2_PROPOSER_MODEL", Env("HARNESS2_IMPROVER_MODEL", DefaultProposerModel))
	selector := Env("HARNESS2_SELECTOR_MODEL", proposer)
	sbRaw := strings.ToLower(Env("HARNESS2_AGY_SANDBOX", ""))

	return Runtime{
		RunsDir:        runsDir,
		AgyBin:         ResolveAgyBin(),
		AgySandbox:     sbRaw == "1" || sbRaw == "true" || sbRaw == "yes",
		MaxConcurrency: maxConc,
		ProposerModel:  proposer,
		SelectorModel:  selector,
		SolverModel:    solver,
		JudgeModel:     Env("HARNESS2_JUDGE_MODEL", ""),
	}, nil
}
