// Package godev implements a native Go software-engineering BenchmarkAdapter
// and daily-driver parallel issue-worker runner backed by standalone git bundles,
// pre-compiled Go/shell harness helpers, and post-hoc `go test -json` judging.
package godev

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/bdkaizer/cine-harness2go/internal/fsx"
)

// Manifest defines a local collection of bundled Go coding tasks for Harness²
// refinement, post-hoc judging, and reporting.
type Manifest struct {
	Name        string     `json:"name,omitempty"`
	BaseHarness string     `json:"base_harness,omitempty"`
	GoProxyOff  *bool      `json:"go_proxy_off,omitempty"`
	Tasks       []TaskSpec `json:"tasks"`
}

// TaskSpec describes one bundled Go coding task.
// `Verify` is strictly judge-only and is never exposed to rollouts, proposers, or selectors.
type TaskSpec struct {
	ID         string     `json:"id"`
	Domain     string     `json:"domain"`
	Bundle     string     `json:"bundle"`
	BundleRef  string     `json:"bundle_ref,omitempty"`
	Prompt     string     `json:"prompt,omitempty"`
	PromptFile string     `json:"prompt_file,omitempty"`
	TimeoutSec int        `json:"timeout_sec,omitempty"`
	LeakGlobs  []string   `json:"leak_globs,omitempty"`
	Verify     VerifySpec `json:"verify"`
}

// VerifySpec defines post-hoc judge verification applied to a clean bundle
// checkout plus the rollout's harvested `patch.diff`.
type VerifySpec struct {
	TestPatch         string   `json:"test_patch,omitempty"`
	TestFiles         []string `json:"test_files,omitempty"`
	GoTestPackages    []string `json:"go_test_packages,omitempty"`
	TestSkip          string   `json:"test_skip,omitempty"`
	AllowSkippedTests bool     `json:"allow_skipped_tests,omitempty"`
	Race              *bool    `json:"race,omitempty"`
	CollectCoverage   *bool    `json:"collect_coverage,omitempty"`
	RunVet            bool     `json:"run_vet,omitempty"`
	RunLint           bool     `json:"run_lint,omitempty"`
	RunCIScript       bool     `json:"run_ci_script,omitempty"`
	StaticAudit       *bool    `json:"static_audit,omitempty"`
	StaticAuditMode   string   `json:"static_audit_mode,omitempty"` // "advisory" (default) | "blocking"
	Cmd               []string `json:"cmd,omitempty"`
	TimeoutSec        int      `json:"timeout_sec,omitempty"`
}

// ResolvedTask holds a validated TaskSpec with absolute paths and loaded prompt text.
type ResolvedTask struct {
	TaskSpec
	AbsBundle       string
	ReposRoot       string
	ResolvedText    string
	AbsTestPatch    string
	AbsTestFiles    []string
	RaceEnabled     bool
	CollectCoverage bool
	StaticAudit     bool
	StaticAuditMode string
	TestPackages    []string
	VerifyTimeout   int
}

// LoadManifest reads, resolves relative paths against the manifest's directory,
// and validates a JSON task manifest file.
func LoadManifest(manifestPath string) (Manifest, []ResolvedTask, string, error) {
	absManifest, err := filepath.Abs(manifestPath)
	if err != nil {
		return Manifest{}, nil, "", err
	}
	raw, err := os.ReadFile(absManifest)
	if err != nil {
		return Manifest{}, nil, "", fmt.Errorf("godev: read manifest %s: %w", manifestPath, err)
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return Manifest{}, nil, "", fmt.Errorf("godev: parse manifest %s: %w", manifestPath, err)
	}
	if strings.TrimSpace(m.Name) == "" {
		m.Name = "godev"
	}
	baseDir := filepath.Dir(absManifest)
	baseHarness := ""
	if strings.TrimSpace(m.BaseHarness) != "" {
		baseHarness = resolvePath(baseDir, m.BaseHarness)
	}

	if len(m.Tasks) == 0 {
		return Manifest{}, nil, "", fmt.Errorf("godev: manifest %s has zero tasks", manifestPath)
	}
	seen := make(map[string]struct{}, len(m.Tasks))
	resolved := make([]ResolvedTask, 0, len(m.Tasks))
	for i, ts := range m.Tasks {
		tid := strings.TrimSpace(ts.ID)
		if tid == "" {
			return Manifest{}, nil, "", fmt.Errorf("godev: task[%d] missing id", i)
		}
		if _, dup := seen[tid]; dup {
			return Manifest{}, nil, "", fmt.Errorf("godev: duplicate task id %q", tid)
		}
		seen[tid] = struct{}{}

		dom := strings.TrimSpace(ts.Domain)
		if dom == "" {
			dom = "general"
		}
		ts.ID = tid
		ts.Domain = dom

		if strings.TrimSpace(ts.Bundle) == "" {
			return Manifest{}, nil, "", fmt.Errorf("godev: task %q missing bundle path", tid)
		}
		absBundle := resolvePath(baseDir, ts.Bundle)

		promptText := strings.TrimSpace(ts.Prompt)
		if promptText == "" && strings.TrimSpace(ts.PromptFile) != "" {
			pPath := resolvePath(baseDir, ts.PromptFile)
			pb, rErr := os.ReadFile(pPath)
			if rErr != nil {
				return Manifest{}, nil, "", fmt.Errorf("godev: task %q read prompt_file %s: %w", tid, pPath, rErr)
			}
			promptText = strings.TrimSpace(string(pb))
		}
		if promptText == "" {
			return Manifest{}, nil, "", fmt.Errorf("godev: task %q must specify prompt or prompt_file", tid)
		}

		absTestPatch := ""
		if strings.TrimSpace(ts.Verify.TestPatch) != "" {
			absTestPatch = resolvePath(baseDir, ts.Verify.TestPatch)
		}
		var absTestFiles []string
		for _, tf := range ts.Verify.TestFiles {
			if strings.TrimSpace(tf) != "" {
				absTestFiles = append(absTestFiles, resolvePath(baseDir, tf))
			}
		}

		raceOn := true
		if ts.Verify.Race != nil {
			raceOn = *ts.Verify.Race
		}
		collectCov := true
		if ts.Verify.CollectCoverage != nil {
			collectCov = *ts.Verify.CollectCoverage
		}
		staticAudit := true
		if ts.Verify.StaticAudit != nil {
			staticAudit = *ts.Verify.StaticAudit
		}
		staticMode := strings.ToLower(strings.TrimSpace(ts.Verify.StaticAuditMode))
		if staticMode == "" {
			staticMode = StaticAuditModeAdvisory
		}
		pkgs := ts.Verify.GoTestPackages
		if len(pkgs) == 0 {
			pkgs = []string{"./..."}
		}
		vTimeout := ts.Verify.TimeoutSec
		if vTimeout <= 0 {
			vTimeout = 300
		}

		resolved = append(resolved, ResolvedTask{
			TaskSpec:        ts,
			AbsBundle:       absBundle,
			ResolvedText:    promptText,
			AbsTestPatch:    absTestPatch,
			AbsTestFiles:    absTestFiles,
			RaceEnabled:     raceOn,
			CollectCoverage: collectCov,
			StaticAudit:     staticAudit,
			StaticAuditMode: staticMode,
			TestPackages:    pkgs,
			VerifyTimeout:   vTimeout,
		})
	}
	return m, resolved, baseHarness, nil
}

// SaveManifest atomically writes m to path as formatted JSON.
func SaveManifest(path string, m Manifest) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("godev: manifest path must not be empty")
	}
	enc, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return fsx.AtomicWrite(path, append(enc, '\n'), 0o644)
}

func resolvePath(baseDir, p string) string {
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Clean(filepath.Join(baseDir, p))
}
