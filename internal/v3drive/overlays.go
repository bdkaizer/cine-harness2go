package v3drive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/bdkaizer/cine-harness2go/internal/fsx"
)

const (
	overlayExcludeBegin = "# BEGIN h2go-v3-overlay (managed by cine-harness2go; never tracked)"
	overlayExcludeEnd   = "# END h2go-v3-overlay"
)

var overlayExcludeEntries = []string{
	"/AGENTS.md",
	"/.agents/",
	"/.spannercg/",
	"/spannercg.json",
	"/.convergence-queue.json*",
}

// ForkOverlaySpec maps one segregated upstream-fork repository to its embedded
// untracked local Workflow v3 overlay files.
type ForkOverlaySpec struct {
	Repo          string
	AgentsAsset   string
	WorkflowAsset string
}

// DefaultForkOverlays returns the fork repositories that receive zero-footprint
// local `.git/info/exclude` + untracked `AGENTS.md` / `.agents/rules/workflow-v3.md`
// overlays so Workflow v3 scaffolding never enters upstream PRs.
func DefaultForkOverlays() []ForkOverlaySpec {
	return []ForkOverlaySpec{
		{
			Repo:          "gosmt-cmplt",
			AgentsAsset:   "assets/overlays/gosmt-cmplt/AGENTS.md",
			WorkflowAsset: "assets/overlays/gosmt-cmplt/workflow-v3.md",
		},
		{
			Repo:          "goplus-cmplt",
			AgentsAsset:   "assets/overlays/goplus-cmplt/AGENTS.md",
			WorkflowAsset: "assets/overlays/goplus-cmplt/workflow-v3.md",
		},
	}
}

// ForkOverlayOptions configures [SyncForkOverlays] (`h2go gdrive sync-overlays`).
type ForkOverlayOptions struct {
	ReposRoot      string // parent directory containing local repo checkouts (default ~/cine)
	SourceRepoRoot string // optional live cine-harness2go repo root override
	Repos          []string
	DryRun         bool
	Out            io.Writer
}

// ForkOverlayEntry records the sync outcome for a single fork repository.
type ForkOverlayEntry struct {
	Repo           string   `json:"repo"`
	RepoDir        string   `json:"repo_dir"`
	Status         string   `json:"status"` // "synced" | "unchanged" | "skipped" | "dry_run"
	ExcludeUpdated bool     `json:"exclude_updated,omitempty"`
	FilesUpdated   []string `json:"files_updated,omitempty"`
}

// ForkOverlayResult summarizes a [SyncForkOverlays] execution.
type ForkOverlayResult struct {
	ReposRoot string             `json:"repos_root"`
	DryRun    bool               `json:"dry_run"`
	Entries   []ForkOverlayEntry `json:"entries"`
}

// SyncForkOverlays installs or refreshes zero-footprint local Workflow v3
// overlays (`AGENTS.md`, `.agents/rules/workflow-v3.md`, and `.git/info/exclude`
// rules) inside each checked-out segregated fork repository under opts.ReposRoot.
//
// Safety invariant: if any target overlay path is tracked by Git in the fork,
// SyncForkOverlays refuses to overwrite it so tracked fork history is never
// mutated silently.
func SyncForkOverlays(ctx context.Context, opts ForkOverlayOptions) (ForkOverlayResult, error) {
	reposRoot := strings.TrimSpace(opts.ReposRoot)
	if reposRoot == "" {
		reposRoot = DefaultReposRoot()
	}
	out := opts.Out
	if out == nil {
		out = io.Discard
	}

	var filter map[string]bool
	if len(opts.Repos) > 0 {
		filter = make(map[string]bool, len(opts.Repos))
		for _, r := range opts.Repos {
			if n := strings.TrimSpace(r); n != "" {
				filter[n] = true
			}
		}
	}

	res := ForkOverlayResult{
		ReposRoot: reposRoot,
		DryRun:    opts.DryRun,
	}

	for _, spec := range DefaultForkOverlays() {
		if len(filter) > 0 && !filter[spec.Repo] {
			continue
		}
		repoDir := filepath.Join(reposRoot, spec.Repo)
		entry := ForkOverlayEntry{
			Repo:    spec.Repo,
			RepoDir: repoDir,
		}
		gitPath := filepath.Join(repoDir, ".git")
		if _, err := os.Stat(gitPath); err != nil {
			entry.Status = "skipped"
			res.Entries = append(res.Entries, entry)
			continue
		}

		// Safety guard: refuse to touch files already tracked in Git.
		for _, rel := range []string{"AGENTS.md", ".agents/rules/workflow-v3.md"} {
			if trackedOut, gErr := runGit(ctx, repoDir, "ls-files", "--", rel); gErr == nil && strings.TrimSpace(trackedOut) != "" {
				return res, fmt.Errorf("sync-overlays: %s/%s is tracked by git; refusing to write untracked overlay", spec.Repo, rel)
			}
		}

		excludePath, err := resolveGitInfoExcludePath(ctx, repoDir)
		if err != nil {
			return res, fmt.Errorf("sync-overlays %s: %w", spec.Repo, err)
		}
		excludeChanged, err := ensureOverlayExcludeBlock(excludePath, opts.DryRun)
		if err != nil {
			return res, fmt.Errorf("sync-overlays %s exclude: %w", spec.Repo, err)
		}
		entry.ExcludeUpdated = excludeChanged

		targets := []struct {
			rel   string
			asset string
		}{
			{rel: "AGENTS.md", asset: spec.AgentsAsset},
			{rel: filepath.Join(".agents", "rules", "workflow-v3.md"), asset: spec.WorkflowAsset},
		}
		for _, t := range targets {
			want, rErr := readAssetBytes(opts.SourceRepoRoot, t.asset)
			if rErr != nil {
				return res, fmt.Errorf("sync-overlays %s read %s: %w", spec.Repo, t.asset, rErr)
			}
			dest := filepath.Join(repoDir, t.rel)
			if cErr := ensureParentConfined(repoDir, dest); cErr != nil {
				return res, fmt.Errorf("sync-overlays %s confinement: %w", spec.Repo, cErr)
			}
			wantSHA := sha256HexBytes(want)
			needWrite := true
			if gotSHA, _, isSym, sErr := regularFileSHA256(repoDir, dest); sErr == nil && !isSym && gotSHA == wantSHA {
				needWrite = false
			} else if sErr != nil && !errors.Is(sErr, os.ErrNotExist) {
				return res, fmt.Errorf("sync-overlays %s inspect %s: %w", spec.Repo, t.rel, sErr)
			}
			if needWrite {
				entry.FilesUpdated = append(entry.FilesUpdated, filepath.ToSlash(t.rel))
				if !opts.DryRun {
					if mkErr := os.MkdirAll(filepath.Dir(dest), 0o755); mkErr != nil {
						return res, fmt.Errorf("sync-overlays %s mkdir: %w", spec.Repo, mkErr)
					}
					if wErr := fsx.AtomicWrite(dest, want, 0o644); wErr != nil {
						return res, fmt.Errorf("sync-overlays %s write %s: %w", spec.Repo, t.rel, wErr)
					}
				}
			}
		}

		switch {
		case opts.DryRun:
			entry.Status = "dry_run"
		case entry.ExcludeUpdated || len(entry.FilesUpdated) > 0:
			entry.Status = "synced"
		default:
			entry.Status = "unchanged"
		}
		res.Entries = append(res.Entries, entry)
		_, _ = fmt.Fprintf(out, "[overlay] %-14s status=%s exclude_updated=%t files=%d\n",
			entry.Repo, entry.Status, entry.ExcludeUpdated, len(entry.FilesUpdated))
	}

	return res, nil
}

func resolveGitInfoExcludePath(ctx context.Context, repoDir string) (string, error) {
	raw, err := runGit(ctx, repoDir, "rev-parse", "--git-path", "info/exclude")
	if err != nil {
		return "", fmt.Errorf("resolve info/exclude: %w", err)
	}
	p := strings.TrimSpace(raw)
	if !filepath.IsAbs(p) {
		p = filepath.Join(repoDir, p)
	}
	return filepath.Clean(p), nil
}

func ensureOverlayExcludeBlock(excludePath string, dryRun bool) (bool, error) {
	var existing string
	if raw, err := os.ReadFile(excludePath); err == nil {
		existing = string(normalizeLF(raw))
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}

	block := overlayExcludeBegin + "\n" + strings.Join(overlayExcludeEntries, "\n") + "\n" + overlayExcludeEnd + "\n"

	var next string
	beginIdx := strings.Index(existing, overlayExcludeBegin)
	endIdx := strings.Index(existing, overlayExcludeEnd)
	if beginIdx >= 0 && endIdx > beginIdx {
		afterEnd := endIdx + len(overlayExcludeEnd)
		if afterEnd < len(existing) && existing[afterEnd] == '\n' {
			afterEnd++
		}
		next = existing[:beginIdx] + block + existing[afterEnd:]
	} else {
		trimmed := strings.TrimRight(existing, "\n")
		if trimmed == "" {
			next = block
		} else {
			next = trimmed + "\n\n" + block
		}
	}

	if next == existing {
		return false, nil
	}
	if !dryRun {
		if err := os.MkdirAll(filepath.Dir(excludePath), 0o755); err != nil {
			return false, err
		}
		if err := fsx.AtomicWrite(excludePath, []byte(next), 0o644); err != nil {
			return false, err
		}
	}
	return true, nil
}
