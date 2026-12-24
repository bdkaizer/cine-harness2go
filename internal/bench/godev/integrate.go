package godev

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/procx"
)

// IntegrateOptions configures merging verified worker branches from a `work`
// batch onto a single integration branch and running `scripts/ci.sh`.
type IntegrateOptions struct {
	WorkDir      string   // Directory containing `work_summary.json` (or `*/work_result.json`)
	RepoDir      string   // Target local git repository holding the fetched worker branches
	BaseRef      string   // Base ref for the integration branch (default "HEAD")
	Branch       string   // Target integration branch name (required)
	OnlyBranches []string // Optional explicit branch list overriding work_summary discovery
	SkipCI       bool     // Skip running `scripts/ci.sh` after merging
	GoProxyOff   bool     // Set GOPROXY=off when running `scripts/ci.sh`
	TimeoutSec   int      // Timeout for `scripts/ci.sh` (default 600s)
}

// IntegrateResult summarizes an integrated branch merge and CI check.
type IntegrateResult struct {
	RepoDir  string   `json:"repo_dir"`
	Branch   string   `json:"branch"`
	BaseRef  string   `json:"base_ref"`
	Merged   []string `json:"merged_branches"`
	HeadSHA  string   `json:"head_sha"`
	CIRan    bool     `json:"ci_ran"`
	CIPassed bool     `json:"ci_passed"`
	CIOutput string   `json:"ci_output,omitempty"`
}

// IntegrateWorkBatch creates/resets `opts.Branch` from `opts.BaseRef` in
// `opts.RepoDir`, cherry-picks each verified worker branch from `opts.WorkDir`
// (or `opts.OnlyBranches`) cleanly, and runs `GOWORK=off BASH_ENV= bash scripts/ci.sh`.
func IntegrateWorkBatch(ctx context.Context, opts IntegrateOptions) (IntegrateResult, error) {
	if strings.TrimSpace(opts.RepoDir) == "" {
		return IntegrateResult{}, errors.New("godev integrate: repo dir is required")
	}
	if strings.TrimSpace(opts.Branch) == "" {
		return IntegrateResult{}, errors.New("godev integrate: target branch is required")
	}
	absRepo, err := filepath.Abs(opts.RepoDir)
	if err != nil {
		return IntegrateResult{}, err
	}
	baseRef := strings.TrimSpace(opts.BaseRef)
	if baseRef == "" {
		baseRef = "HEAD"
	}

	// Refuse dirty target repo so we never clobber uncommitted user edits.
	stRes, err := procx.Run(ctx, procx.Spec{
		Bin:     "git",
		Args:    []string{"status", "--porcelain"},
		Dir:     absRepo,
		Timeout: 15 * time.Second,
	})
	if err != nil || stRes.ExitCode != 0 {
		return IntegrateResult{}, fmt.Errorf("godev integrate: git status failed: %s", strings.TrimSpace(stRes.Stderr))
	}
	if strings.TrimSpace(stRes.Stdout) != "" {
		return IntegrateResult{}, fmt.Errorf("godev integrate: repo %s has uncommitted changes; commit or stash first", absRepo)
	}

	type branchItem struct {
		branch string
		msg    string
	}
	var items []branchItem
	if len(opts.OnlyBranches) > 0 {
		for _, b := range opts.OnlyBranches {
			bt := strings.TrimSpace(b)
			if bt != "" {
				items = append(items, branchItem{branch: bt, msg: "integrate: merge " + bt})
			}
		}
	} else {
		if strings.TrimSpace(opts.WorkDir) == "" {
			return IntegrateResult{}, errors.New("godev integrate: work-dir or branches is required")
		}
		absWork, wErr := filepath.Abs(opts.WorkDir)
		if wErr != nil {
			return IntegrateResult{}, wErr
		}
		results, rErr := loadWorkResults(absWork)
		if rErr != nil {
			return IntegrateResult{}, rErr
		}
		for _, wr := range results {
			if !wr.OK || strings.TrimSpace(wr.Branch) == "" {
				continue
			}
			msg := fmt.Sprintf("feat(%s): integrate %s", wr.ID, wr.Branch)
			if wr.ExportedMetaPath != "" {
				if raw, mErr := os.ReadFile(wr.ExportedMetaPath); mErr == nil {
					var meta struct {
						PRTitle string `json:"pr_title"`
					}
					if json.Unmarshal(raw, &meta) == nil && strings.TrimSpace(meta.PRTitle) != "" {
						msg = strings.TrimSpace(meta.PRTitle)
					}
				}
			}
			items = append(items, branchItem{branch: strings.TrimSpace(wr.Branch), msg: msg})
		}
	}
	if len(items) == 0 {
		return IntegrateResult{}, errors.New("godev integrate: no verified worker branches found to merge")
	}

	// Create/reset target integration branch cleanly from baseRef.
	coRes, err := procx.Run(ctx, procx.Spec{
		Bin:     "git",
		Args:    []string{"checkout", "-B", opts.Branch, baseRef},
		Dir:     absRepo,
		Timeout: 20 * time.Second,
	})
	if err != nil || coRes.ExitCode != 0 {
		return IntegrateResult{}, fmt.Errorf("godev integrate: git checkout -B %s %s failed: %s",
			opts.Branch, baseRef, strings.TrimSpace(coRes.Stderr))
	}

	res := IntegrateResult{
		RepoDir: absRepo,
		Branch:  opts.Branch,
		BaseRef: baseRef,
	}

	for _, it := range items {
		cpRes, cpErr := procx.Run(ctx, procx.Spec{
			Bin:     "git",
			Args:    []string{"cherry-pick", "--no-commit", it.branch},
			Dir:     absRepo,
			Timeout: 30 * time.Second,
		})
		if cpErr != nil || cpRes.ExitCode != 0 {
			_, _ = procx.Run(ctx, procx.Spec{Bin: "git", Args: []string{"cherry-pick", "--abort"}, Dir: absRepo, Timeout: 10 * time.Second})
			_, _ = procx.Run(ctx, procx.Spec{Bin: "git", Args: []string{"reset", "--hard", "HEAD"}, Dir: absRepo, Timeout: 10 * time.Second})
			return res, fmt.Errorf("godev integrate: cherry-pick %s failed: %s", it.branch, strings.TrimSpace(cpRes.Stderr))
		}
		cmRes, cmErr := procx.Run(ctx, procx.Spec{
			Bin:     "git",
			Args:    []string{"commit", "-m", it.msg},
			Dir:     absRepo,
			Timeout: 20 * time.Second,
		})
		if cmErr != nil || cmRes.ExitCode != 0 {
			return res, fmt.Errorf("godev integrate: commit %s failed: %s", it.branch, strings.TrimSpace(cmRes.Stderr))
		}
		res.Merged = append(res.Merged, it.branch)
	}

	shaRes, _ := procx.Run(ctx, procx.Spec{
		Bin:     "git",
		Args:    []string{"rev-parse", "HEAD"},
		Dir:     absRepo,
		Timeout: 10 * time.Second,
	})
	res.HeadSHA = strings.TrimSpace(shaRes.Stdout)

	if !opts.SkipCI {
		ciScript := filepath.Join(absRepo, "scripts", "ci.sh")
		if st, stErr := os.Stat(ciScript); stErr == nil && !st.IsDir() {
			res.CIRan = true
			timeout := time.Duration(opts.TimeoutSec) * time.Second
			if timeout <= 0 {
				timeout = 10 * time.Minute
			}
			env := append(verifyEnv(opts.GoProxyOff, ""), "GOWORK=off", "BASH_ENV=")
			ciRes, ciErr := procx.Run(ctx, procx.Spec{
				Bin:     "bash",
				Args:    []string{"scripts/ci.sh"},
				Dir:     absRepo,
				Env:     env,
				Timeout: timeout,
			})
			res.CIOutput = tailText(strings.TrimSpace(ciRes.Stdout+"\n"+ciRes.Stderr), 4000)
			if ciErr != nil || ciRes.ExitCode != 0 {
				res.CIPassed = false
				return res, fmt.Errorf("godev integrate: scripts/ci.sh failed on %s: %s", opts.Branch, res.CIOutput)
			}
			res.CIPassed = true
		}
	}
	return res, nil
}

func loadWorkResults(absWork string) ([]WorkResult, error) {
	if raw, err := os.ReadFile(filepath.Join(absWork, "work_summary.json")); err == nil {
		var ws WorkBatchSummary
		if json.Unmarshal(raw, &ws) == nil && len(ws.Results) > 0 {
			return ws.Results, nil
		}
	}
	matches, err := filepath.Glob(filepath.Join(absWork, "*", "work_result.json"))
	if err != nil {
		return nil, err
	}
	slices.Sort(matches)
	var out []WorkResult
	for _, mp := range matches {
		if raw, rErr := os.ReadFile(mp); rErr == nil {
			var wr WorkResult
			if json.Unmarshal(raw, &wr) == nil && wr.ID != "" {
				out = append(out, wr)
			}
		}
	}
	return out, nil
}
