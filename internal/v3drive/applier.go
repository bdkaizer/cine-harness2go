package v3drive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const rollbackTimeout = 30 * time.Second

// CIMode controls whether [Applier] runs a repository's local `scripts/ci.sh`
// after `git am --3way` succeeds and before pushing to `origin`.
type CIMode int

const (
	// CIAuto skips scripts/ci.sh when origin/main still matches the patch's
	// base SHA and the sidecar (if present) reports ci_passed=true, and runs
	// scripts/ci.sh automatically when origin/main has moved or ci_passed=false.
	CIAuto CIMode = iota
	// CIAlways forces scripts/ci.sh to run whenever present.
	CIAlways
	// CINever skips scripts/ci.sh even when origin/main has moved.
	CINever
)

// MergePRFunc creates and squash-merges a GitHub pull request for branch into
// main, returning the created pull request URL.
type MergePRFunc func(ctx context.Context, repoDir, owner, repo, branch, title string) (string, error)

// ApplyOptions configures how [Applier] locates repositories, clones missing
// ones, applies patch packages, runs conditional CI, pushes branches,
// optionally merges PRs, logs history, and cleans up the outbox.
type ApplyOptions struct {
	ReposRoot      string
	Owner          string
	CloneProto     string // "ssh" (default) or "https"
	CloneURLFunc   func(owner, repo string) string
	MergePRFunc    MergePRFunc // optional override for gh CLI PR create+merge (used in tests)
	BranchOverride string
	CIMode         CIMode
	HistoryLogPath string
	DryRun         bool
	NoPush         bool
	KeepPatch      bool
	Merge          bool
	Out            io.Writer
}

// ApplyResult records the outcome of applying a single [Package].
type ApplyResult struct {
	Package     Package `json:"package"`
	RepoDir     string  `json:"repo_dir"`
	Branch      string  `json:"branch"`
	Cloned      bool    `json:"cloned"`
	MainMoved   bool    `json:"main_moved"`
	CIRan       bool    `json:"ci_ran"`
	Pushed      bool    `json:"pushed"`
	Merged      bool    `json:"merged"`
	Removed     bool    `json:"removed"`
	DryRun      bool    `json:"dry_run"`
	AppliedHEAD string  `json:"applied_head"`
	PRURL       string  `json:"pr_url"`
}

// Applier applies patch packages sequentially against local Git checkouts.
type Applier struct {
	opts ApplyOptions
}

// NewApplier constructs an [Applier] with validated defaults.
func NewApplier(opts ApplyOptions) (*Applier, error) {
	if strings.TrimSpace(opts.ReposRoot) == "" {
		return nil, errors.New("repos root directory is required")
	}
	if strings.TrimSpace(opts.Owner) == "" {
		opts.Owner = "bdkaizer"
	}
	if opts.CloneProto == "" {
		opts.CloneProto = "ssh"
	}
	if opts.CloneProto != "ssh" && opts.CloneProto != "https" {
		return nil, fmt.Errorf("invalid clone protocol %q (want ssh or https)", opts.CloneProto)
	}
	if opts.BranchOverride != "" {
		if err := ValidateRef(opts.BranchOverride); err != nil {
			return nil, fmt.Errorf("invalid branch override %q: %w", opts.BranchOverride, err)
		}
	}
	if opts.Merge && opts.NoPush {
		return nil, errors.New("merge cannot be enabled when NoPush is true")
	}
	if opts.Out == nil {
		opts.Out = io.Discard
	}
	return &Applier{opts: opts}, nil
}

// ApplyOne validates the target repository, clones it if missing or empty,
// applies pkg via `git am --3way`, runs `scripts/ci.sh` per ApplyOptions.CIMode,
// pushes to origin, returns the local checkout to `main`, deletes `pkg.Path`
// (plus its optional `.meta.json` sidecar) ONLY after both apply and push
// return exit 0, optionally creates and squash-merges a GitHub PR when
// ApplyOptions.Merge is true, and appends to HistoryLogPath if configured.
func (a *Applier) ApplyOne(ctx context.Context, pkg Package) (ApplyResult, error) {
	repoDir := filepath.Join(a.opts.ReposRoot, pkg.Repo)
	branch := pkg.TargetBranch()
	if a.opts.BranchOverride != "" {
		branch = a.opts.BranchOverride
	}
	if err := ValidateRef(branch); err != nil {
		return ApplyResult{}, fmt.Errorf("invalid target branch %q: %w", branch, err)
	}

	res := ApplyResult{
		Package: pkg,
		RepoDir: repoDir,
		Branch:  branch,
		DryRun:  a.opts.DryRun,
		PRURL:   buildPRURL(a.opts.Owner, pkg.Repo, branch, pkg.Meta),
	}

	if a.opts.DryRun {
		_, _ = fmt.Fprintf(a.opts.Out, "[dry-run] %s -> repo=%s branch=%s base=%s merge=%t pr=%s\n",
			pkg.Filename, repoDir, branch, pkg.BaseSHA, a.opts.Merge, res.PRURL)
		return res, nil
	}

	cloned, err := a.ensureRepo(ctx, pkg.Repo, repoDir)
	if err != nil {
		return res, err
	}
	res.Cloned = cloned

	if err := ensureCleanTree(ctx, repoDir); err != nil {
		return res, fmt.Errorf("repo %s: %w", pkg.Repo, err)
	}

	prevRef, prevSHA := currentRefAndSHA(ctx, repoDir)

	if _, err := runGit(ctx, repoDir, "fetch", "--prune", "origin"); err != nil {
		return res, fmt.Errorf("fetch %s: %w", pkg.Repo, err)
	}

	res.MainMoved = hasOriginMainMoved(ctx, repoDir, pkg.BaseSHA)

	createdBranch, preApplySHA, err := checkoutTargetBranch(ctx, repoDir, branch, pkg.BaseSHA, prevRef, prevSHA)
	if err != nil {
		return res, fmt.Errorf("checkout %s (%s): %w", pkg.Repo, branch, err)
	}

	if _, err := runGit(ctx, repoDir, "am", "--3way", "--", pkg.Path); err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackTimeout)
		defer cancel()
		var rbErrs []error
		if _, abortErr := runGit(cleanupCtx, repoDir, "am", "--abort"); abortErr != nil {
			rbErrs = append(rbErrs, fmt.Errorf("git am --abort: %w", abortErr))
		}
		if rbErr := rollbackBranch(cleanupCtx, repoDir, branch, prevRef, prevSHA, preApplySHA, createdBranch); rbErr != nil {
			rbErrs = append(rbErrs, rbErr)
		}
		if len(rbErrs) > 0 {
			return res, fmt.Errorf("git am failed for %s (patch kept in inbox; rollback warnings: %v): %w", pkg.Filename, errors.Join(rbErrs...), err)
		}
		return res, fmt.Errorf("git am failed for %s (rolled back cleanly; patch kept in inbox): %w", pkg.Filename, err)
	}

	if a.shouldRunCI(repoDir, res.MainMoved, pkg.Meta) {
		ciSpec, _ := ResolveRepoCI(repoDir)
		_, _ = fmt.Fprintf(a.opts.Out, "[ci] running %s in %s (main_moved=%t)\n", ciSpec.Label, pkg.Repo, res.MainMoved)
		if err := runRepoCI(ctx, repoDir); err != nil {
			cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackTimeout)
			defer cancel()
			if rbErr := rollbackBranch(cleanupCtx, repoDir, branch, prevRef, prevSHA, preApplySHA, createdBranch); rbErr != nil {
				return res, fmt.Errorf("%s failed for %s (patch kept in inbox; rollback warning: %v): %w", ciSpec.Label, pkg.Filename, rbErr, err)
			}
			return res, fmt.Errorf("%s failed for %s (rolled back cleanly; patch kept in inbox): %w", ciSpec.Label, pkg.Filename, err)
		}
		res.CIRan = true
	}

	headSHA, err := runGit(ctx, repoDir, "rev-parse", "--short", "HEAD")
	if err == nil {
		res.AppliedHEAD = strings.TrimSpace(headSHA)
	}

	if !a.opts.NoPush {
		if _, err := runGit(ctx, repoDir, "push", "-u", "origin", "--", branch); err != nil {
			cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackTimeout)
			defer cancel()
			if rbErr := rollbackBranch(cleanupCtx, repoDir, branch, prevRef, prevSHA, preApplySHA, createdBranch); rbErr != nil {
				return res, fmt.Errorf("git push failed for %s on %s (patch kept in inbox; rollback warning: %v): %w", pkg.Filename, branch, rbErr, err)
			}
			return res, fmt.Errorf("git push failed for %s on %s (rolled back cleanly; patch kept in inbox): %w", pkg.Filename, branch, err)
		}
		res.Pushed = true
		if branch != "main" {
			if _, err := runGit(ctx, repoDir, "show-ref", "--verify", "--quiet", "refs/heads/main"); err == nil {
				if _, err := runGit(ctx, repoDir, "checkout", "main"); err != nil {
					_, _ = fmt.Fprintf(a.opts.Out, "[warn] %s pushed, but could not return checkout to main: %v\n", pkg.Repo, err)
				}
			}
		}
	}

	// Hard Invariant: remove .patch and .meta.json ONLY after both git am and git push exit 0.
	if !a.opts.KeepPatch && !a.opts.NoPush && res.Pushed {
		if err := os.Remove(pkg.Path); err != nil {
			return res, fmt.Errorf("remove applied patch %s: %w", pkg.Path, err)
		}
		if pkg.MetaPath != "" {
			if err := os.Remove(pkg.MetaPath); err != nil && !errors.Is(err, os.ErrNotExist) {
				_, _ = fmt.Fprintf(a.opts.Out, "[warn] remove applied sidecar %s: %v\n", pkg.MetaPath, err)
			}
		}
		res.Removed = true
	}

	if a.opts.Merge && res.Pushed {
		mergeFn := a.opts.MergePRFunc
		if mergeFn == nil {
			mergeFn = mergePRWithGH
		}
		var prTitle string
		if pkg.Meta != nil {
			prTitle = strings.TrimSpace(pkg.Meta.PRTitle)
		}
		prURL, err := mergeFn(ctx, repoDir, a.opts.Owner, pkg.Repo, branch, prTitle)
		if err != nil {
			if a.opts.HistoryLogPath != "" {
				_ = appendApplyHistoryLog(a.opts.HistoryLogPath, pkg.Repo, branch, res.AppliedHEAD, res.PRURL)
			}
			return res, fmt.Errorf("merge PR for %s on %s: %w", pkg.Filename, branch, err)
		}
		if strings.TrimSpace(prURL) != "" {
			res.PRURL = strings.TrimSpace(prURL)
		}
		res.Merged = true
		syncMainAfterMerge(ctx, repoDir, pkg.Repo, a.opts.Out)
	}

	if a.opts.HistoryLogPath != "" && res.Pushed {
		if err := appendApplyHistoryLog(a.opts.HistoryLogPath, pkg.Repo, branch, res.AppliedHEAD, res.PRURL); err != nil {
			return res, fmt.Errorf("append history log %s: %w", a.opts.HistoryLogPath, err)
		}
	}

	_, _ = fmt.Fprintf(a.opts.Out, "[ok] %s -> %s@%s (head=%s, ci=%t, pushed=%t, merged=%t, removed=%t)\n",
		pkg.Filename, pkg.Repo, branch, res.AppliedHEAD, res.CIRan, res.Pushed, res.Merged, res.Removed)
	if res.Pushed {
		_, _ = fmt.Fprintf(a.opts.Out, "[pr] %s\n", res.PRURL)
	}
	return res, nil
}

// BatchApplyOptions configures an end-to-end `gem-apply` / `h2go gdrive apply`
// batch across `InboxDir`, including post-merge `cine-harness2go` self-reinstall,
// workspace/SCIP repacking, Google Drive asset push, and SQLite SpannerCG sync.
type BatchApplyOptions struct {
	InboxDir       string
	ReposRoot      string
	RepoFilter     string
	BranchOverride string
	Owner          string
	CloneProto     string
	CloneURLFunc   func(owner, repo string) string
	MergePRFunc    MergePRFunc
	CIMode         CIMode
	HistoryLogPath string
	DryRun         bool
	NoPush         bool
	KeepPatch      bool
	Merge          bool
	Pack           bool
	PackProfile    string // "", "auto", "cine", or "goforge" ("auto" routes by merged repos)
	PackOut        string
	PackSCIPOut    string
	PackMaxBytes   int64
	PackRepos      []string
	NoGraphSync    bool
	GraphDir       string
	GraphSyncBin   string // optional external override; when empty, runs native RunGraphSync
	GemRoot        string // Google Drive gem root for SyncAssets (auto-inferred when empty)
	// SelfReinstallFunc optionally overrides rebuilding/installing cine-harness2go
	// when a merged patch modified `cine-harness2go` (used in hermetic tests).
	SelfReinstallFunc func(ctx context.Context, harnessRepoDir string, out io.Writer) error
	Out               io.Writer
}

// BatchApplyResult summarizes a completed [RunBatchApply] invocation.
type BatchApplyResult struct {
	Results       []ApplyResult `json:"results"`
	MergedCount   int           `json:"merged_count"`
	SelfRefreshed bool          `json:"self_refreshed,omitempty"`
	Packed        bool          `json:"packed,omitempty"`
	AssetsSynced  bool          `json:"assets_synced,omitempty"`
	GraphSynced   bool          `json:"graph_synced,omitempty"`
}

// RunBatchApply scans `opts.InboxDir`, applies pending patch packages in FIFO
// order, and—when `opts.Pack` is set and at least one PR merged—automatically
// reinstalls `cine-harness2go` if it was among the merged repos, repacks
// `cine-workspace.tar.gz` + `cine-scip.tar.xz`, pushes all versioned Workflow v3
// scripts/docs to `~/gdrive/gem/`, and refreshes the local SQLite SpannerCG graph.
func RunBatchApply(ctx context.Context, opts BatchApplyOptions) (BatchApplyResult, error) {
	out := opts.Out
	if out == nil {
		out = io.Discard
	}
	if opts.Pack && !opts.Merge {
		return BatchApplyResult{}, errors.New("--pack requires --merge")
	}
	if opts.Merge && opts.NoPush {
		return BatchApplyResult{}, errors.New("--merge cannot be used with --no-push")
	}
	if opts.PackMaxBytes < 0 {
		return BatchApplyResult{}, fmt.Errorf("--pack-max-bytes must be >= 0, got %d", opts.PackMaxBytes)
	}

	pkgs, err := ScanDir(opts.InboxDir, opts.RepoFilter)
	if err != nil {
		return BatchApplyResult{}, err
	}
	if len(pkgs) == 0 {
		_, _ = fmt.Fprintf(out, "No pending .patch packages in %s\n", opts.InboxDir)
		return BatchApplyResult{}, nil
	}

	app, err := NewApplier(ApplyOptions{
		ReposRoot:      opts.ReposRoot,
		Owner:          opts.Owner,
		CloneProto:     opts.CloneProto,
		CloneURLFunc:   opts.CloneURLFunc,
		MergePRFunc:    opts.MergePRFunc,
		BranchOverride: opts.BranchOverride,
		CIMode:         opts.CIMode,
		HistoryLogPath: opts.HistoryLogPath,
		DryRun:         opts.DryRun,
		NoPush:         opts.NoPush,
		KeepPatch:      opts.KeepPatch,
		Merge:          opts.Merge,
		Out:            out,
	})
	if err != nil {
		return BatchApplyResult{}, err
	}

	var batchRes BatchApplyResult
	mergedHarnessRepo := false
	var mergedRepos []string
	var batchErr error

	for _, pkg := range pkgs {
		if pkg.NonCanonicalTimestamp {
			_, _ = fmt.Fprintf(out, "[warn] %s uses non-canonical ISO-8601 timestamp (expected YYYYMMDD-HHMMSSZ)\n", pkg.Filename)
		}
		res, aErr := app.ApplyOne(ctx, pkg)
		batchRes.Results = append(batchRes.Results, res)
		if aErr != nil {
			batchErr = aErr
			break
		}
		if res.Merged {
			batchRes.MergedCount++
			mergedRepos = append(mergedRepos, pkg.Repo)
			if pkg.Repo == "cine-harness2go" {
				mergedHarnessRepo = true
			}
		}
	}

	if opts.Pack && !opts.DryRun && batchRes.MergedCount > 0 {
		harnessDir := filepath.Join(opts.ReposRoot, "cine-harness2go")
		if mergedHarnessRepo {
			reinstallFn := opts.SelfReinstallFunc
			if reinstallFn == nil {
				reinstallFn = defaultSelfReinstall
			}
			if rErr := reinstallFn(ctx, harnessDir, out); rErr != nil {
				_, _ = fmt.Fprintf(out, "[warn] cine-harness2go self-reinstall after merge returned warning: %v\n", rErr)
			} else {
				batchRes.SelfRefreshed = true
			}
		}

		gemRoot := strings.TrimSpace(opts.GemRoot)
		if gemRoot == "" {
			gemRoot = inferGemRootFromArchivePath(opts.PackOut)
		}
		if gemRoot == "" {
			gemRoot = inferGemRootFromOutDir(opts.InboxDir)
		}

		type packTarget struct {
			repos    []string
			outPath  string
			scipOut  string
			graphDir string
		}
		var targets []packTarget
		packProfile := strings.ToLower(strings.TrimSpace(opts.PackProfile))
		switch packProfile {
		case "auto":
			for _, prof := range ProfilesForRepos(mergedRepos) {
				scipOut := ""
				if strings.TrimSpace(opts.PackSCIPOut) != "" {
					scipOut = prof.SCIPPath(gemRoot)
				}
				graphDir := strings.TrimSpace(opts.GraphDir)
				if graphDir == "" {
					graphDir = prof.DefaultGraphDir()
				}
				targets = append(targets, packTarget{
					repos:    prof.Repos,
					outPath:  prof.ArchivePath(gemRoot),
					scipOut:  scipOut,
					graphDir: graphDir,
				})
			}
		case "cine", "goforge":
			prof, _ := LookupWorkspaceProfile(packProfile)
			scipOut := ""
			if strings.TrimSpace(opts.PackSCIPOut) != "" {
				scipOut = prof.SCIPPath(gemRoot)
			}
			graphDir := strings.TrimSpace(opts.GraphDir)
			if graphDir == "" {
				graphDir = prof.DefaultGraphDir()
			}
			targets = append(targets, packTarget{
				repos:    prof.Repos,
				outPath:  prof.ArchivePath(gemRoot),
				scipOut:  scipOut,
				graphDir: graphDir,
			})
		default:
			targets = append(targets, packTarget{
				repos:    opts.PackRepos,
				outPath:  opts.PackOut,
				scipOut:  strings.TrimSpace(opts.PackSCIPOut),
				graphDir: strings.TrimSpace(opts.GraphDir),
			})
		}

		for i, tgt := range targets {
			_, pErr := Pack(ctx, PackOptions{
				ReposRoot:       opts.ReposRoot,
				Repos:           tgt.repos,
				OutputPath:      tgt.outPath,
				SCIPOutputPath:  tgt.scipOut,
				MaxArchiveBytes: opts.PackMaxBytes,
				SyncAssets:      i == 0 && gemRoot != "",
				PublishVMBinary: i == 0 && gemRoot != "",
				GemRoot:         gemRoot,
				SourceRepoRoot:  harnessDir,
				Out:             out,
			})
			if pErr != nil {
				return batchRes, errors.Join(batchErr, fmt.Errorf("repack after merge: %w", pErr))
			}
			batchRes.Packed = true
			if i == 0 && gemRoot != "" {
				batchRes.AssetsSynced = true
			}

			if !opts.NoGraphSync {
				gErr := RunGraphSync(ctx, GraphSyncOptions{
					Bin:       strings.TrimSpace(opts.GraphSyncBin),
					ReposRoot: opts.ReposRoot,
					SCIPTar:   tgt.scipOut,
					Repos:     tgt.repos,
					GraphDir:  tgt.graphDir,
					Out:       out,
				})
				if gErr != nil {
					return batchRes, errors.Join(batchErr, fmt.Errorf("graph sync after merge: %w", gErr))
				}
				batchRes.GraphSynced = true
			}
		}
	}

	return batchRes, batchErr
}

func inferGemRootFromOutDir(outDir string) string {
	dir := filepath.Clean(outDir)
	if filepath.Base(dir) == "out" && filepath.Base(filepath.Dir(dir)) == "git" {
		return filepath.Dir(filepath.Dir(dir))
	}
	return ""
}

func defaultSelfReinstall(ctx context.Context, harnessRepoDir string, out io.Writer) error {
	installScript := filepath.Join(harnessRepoDir, "tools", "install.sh")
	if st, err := os.Stat(installScript); err != nil || st.IsDir() {
		return nil
	}
	_, _ = fmt.Fprintf(out, "[self-refresh] rebuilding h2go & shims from %s ...\n", harnessRepoDir)
	// Pass --no-gdrive-sync because RunBatchApply immediately calls Pack(..., SyncAssets: true)
	// against the exact resolved GemRoot right after self-reinstall completes.
	cmd := exec.CommandContext(ctx, "bash", installScript, "--no-gdrive-sync")
	cmd.Dir = harnessRepoDir
	cmd.Env = append(os.Environ(), "GOWORK=off", "BASH_ENV=")
	cmd.Stdout = out
	cmd.Stderr = out
	return cmd.Run()
}

func mergePRWithGH(ctx context.Context, repoDir, owner, repo, branch, title string) (string, error) {
	repoSlug := fmt.Sprintf("%s/%s", owner, repo)
	createArgs := []string{"pr", "create", "--repo", repoSlug, "--base", "main", "--head", branch}
	if title != "" {
		createArgs = append(createArgs, "--title", title, "--body", "Applied and verified via Workflow v3 (h2go gdrive apply).")
	} else {
		createArgs = append(createArgs, "--fill")
	}

	prURL, err := runCmd(ctx, repoDir, "gh", createArgs...)
	prURL = strings.TrimSpace(prURL)
	if err != nil {
		if raw, viewErr := runCmd(ctx, repoDir, "gh", "pr", "view", branch, "--repo", repoSlug, "--json", "url,state"); viewErr == nil {
			var existing struct {
				URL   string `json:"url"`
				State string `json:"state"`
			}
			if jsonErr := json.Unmarshal([]byte(raw), &existing); jsonErr == nil &&
				strings.EqualFold(strings.TrimSpace(existing.State), "OPEN") &&
				strings.TrimSpace(existing.URL) != "" {
				prURL = strings.TrimSpace(existing.URL)
			} else {
				return "", fmt.Errorf("gh pr create: %w", err)
			}
		} else {
			return "", fmt.Errorf("gh pr create: %w", err)
		}
	}

	mergeTarget := prURL
	if mergeTarget == "" {
		mergeTarget = branch
	}
	if _, err := runCmd(ctx, repoDir, "gh", "pr", "merge", mergeTarget, "--repo", repoSlug, "--squash", "--delete-branch"); err != nil {
		return prURL, fmt.Errorf("gh pr merge %s: %w", mergeTarget, err)
	}
	return prURL, nil
}

func syncMainAfterMerge(ctx context.Context, repoDir, repo string, out io.Writer) {
	cur, err := currentRef(ctx, repoDir)
	if err != nil || cur != "main" {
		return
	}
	if _, err := runGit(ctx, repoDir, "fetch", "--prune", "origin"); err != nil {
		_, _ = fmt.Fprintf(out, "[warn] %s merged, but could not fetch origin/main: %v\n", repo, err)
		return
	}
	if _, err := runGit(ctx, repoDir, "merge", "--ff-only", "origin/main"); err != nil {
		_, _ = fmt.Fprintf(out, "[warn] %s merged, but local main could not fast-forward: %v\n", repo, err)
	}
}

func (a *Applier) shouldRunCI(repoDir string, mainMoved bool, meta *Metadata) bool {
	if a.opts.CIMode == CINever {
		return false
	}
	if _, ok := ResolveRepoCI(repoDir); !ok {
		return false
	}
	if a.opts.CIMode == CIAlways {
		return true
	}
	return mainMoved || (meta != nil && !meta.CIPassed)
}

func (a *Applier) ensureRepo(ctx context.Context, repo, repoDir string) (bool, error) {
	gitDir := filepath.Join(repoDir, ".git")
	if _, err := os.Stat(gitDir); err == nil {
		return false, nil
	}
	if entries, err := os.ReadDir(repoDir); err == nil && len(entries) > 0 {
		return false, fmt.Errorf("directory %q exists and is not empty, but has no .git", repoDir)
	}
	if err := os.MkdirAll(a.opts.ReposRoot, 0o755); err != nil {
		return false, fmt.Errorf("create repos root %q: %w", a.opts.ReposRoot, err)
	}
	cloneURL := a.cloneURL(repo)
	_, _ = fmt.Fprintf(a.opts.Out, "[clone] %s -> %s\n", cloneURL, repoDir)
	if _, err := runGit(ctx, a.opts.ReposRoot, "clone", "--", cloneURL, repoDir); err != nil {
		return false, fmt.Errorf("clone %s: %w", cloneURL, err)
	}
	return true, nil
}

func (a *Applier) cloneURL(repo string) string {
	if a.opts.CloneURLFunc != nil {
		return a.opts.CloneURLFunc(a.opts.Owner, repo)
	}
	if a.opts.CloneProto == "https" {
		return fmt.Sprintf("https://github.com/%s/%s.git", a.opts.Owner, repo)
	}
	return fmt.Sprintf("git@github.com:%s/%s.git", a.opts.Owner, repo)
}

func buildPRURL(owner, repo, branch string, meta *Metadata) string {
	u := fmt.Sprintf("https://github.com/%s/%s/compare/main...%s?quick_pull=1", owner, repo, branch)
	if meta != nil && strings.TrimSpace(meta.PRTitle) != "" {
		u += "&title=" + url.QueryEscape(strings.TrimSpace(meta.PRTitle))
	}
	return u
}

func hasOriginMainMoved(ctx context.Context, repoDir, baseSHA string) bool {
	if baseSHA == "" {
		return true
	}
	originMain, err := runGit(ctx, repoDir, "rev-parse", "origin/main^{commit}")
	if err != nil {
		return true
	}
	baseCommit, err := runGit(ctx, repoDir, "rev-parse", baseSHA+"^{commit}")
	if err != nil {
		return true
	}
	return strings.TrimSpace(originMain) != strings.TrimSpace(baseCommit)
}

func ensureCleanTree(ctx context.Context, repoDir string) error {
	out, err := runGit(ctx, repoDir, "status", "--porcelain")
	if err != nil {
		return fmt.Errorf("check git status: %w", err)
	}
	if strings.TrimSpace(out) != "" {
		return errors.New("working tree is dirty; commit or stash local changes before applying patches")
	}
	return nil
}

func currentRef(ctx context.Context, repoDir string) (string, error) {
	out, err := runGit(ctx, repoDir, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func currentRefAndSHA(ctx context.Context, repoDir string) (string, string) {
	ref, _ := currentRef(ctx, repoDir)
	sha, _ := runGit(ctx, repoDir, "rev-parse", "HEAD")
	return ref, strings.TrimSpace(sha)
}

func checkoutTargetBranch(ctx context.Context, repoDir, branch, baseSHA, prevRef, prevSHA string) (created bool, preApplySHA string, err error) {
	if _, err := runGit(ctx, repoDir, "show-ref", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
		if _, err := runGit(ctx, repoDir, "checkout", branch); err != nil {
			return false, "", err
		}
		if _, err := runGit(ctx, repoDir, "show-ref", "--verify", "--quiet", "refs/remotes/origin/"+branch); err == nil {
			if _, err := runGit(ctx, repoDir, "merge", "--ff-only", "origin/"+branch); err != nil {
				cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackTimeout)
				defer cancel()
				_ = restorePreviousRef(cleanupCtx, repoDir, branch, prevRef, prevSHA)
				return false, "", fmt.Errorf("fast-forward %s from origin/%s: %w", branch, branch, err)
			}
		}
		sha, _ := runGit(ctx, repoDir, "rev-parse", "HEAD")
		return false, strings.TrimSpace(sha), nil
	}

	if _, err := runGit(ctx, repoDir, "show-ref", "--verify", "--quiet", "refs/remotes/origin/"+branch); err == nil {
		if _, err := runGit(ctx, repoDir, "checkout", "-b", branch, "--track", "origin/"+branch); err != nil {
			return false, "", err
		}
		sha, _ := runGit(ctx, repoDir, "rev-parse", "HEAD")
		return true, strings.TrimSpace(sha), nil
	}

	startPoint := "origin/main"
	if branch != "dev" && baseSHA != "" {
		if _, err := runGit(ctx, repoDir, "cat-file", "-e", baseSHA+"^{commit}"); err == nil {
			startPoint = baseSHA
		}
	}
	if _, err := runGit(ctx, repoDir, "checkout", "-b", branch, startPoint); err != nil {
		return false, "", err
	}
	sha, _ := runGit(ctx, repoDir, "rev-parse", "HEAD")
	return true, strings.TrimSpace(sha), nil
}

func restorePreviousRef(ctx context.Context, repoDir, branch, prevRef, prevSHA string) error {
	if prevRef == "HEAD" {
		if prevSHA == "" {
			return nil
		}
		_, err := runGit(ctx, repoDir, "checkout", "--detach", prevSHA)
		return err
	}
	if prevRef != "" && prevRef != branch {
		_, err := runGit(ctx, repoDir, "checkout", prevRef)
		return err
	}
	return nil
}

func rollbackBranch(ctx context.Context, repoDir, branch, prevRef, prevSHA, preApplySHA string, createdBranch bool) error {
	var errs []error
	if preApplySHA != "" {
		if _, err := runGit(ctx, repoDir, "reset", "--hard", preApplySHA); err != nil {
			errs = append(errs, fmt.Errorf("git reset --hard: %w", err))
		}
	}
	switchedBack := false
	if prevRef == "HEAD" && prevSHA != "" {
		if err := restorePreviousRef(ctx, repoDir, branch, prevRef, prevSHA); err != nil {
			errs = append(errs, fmt.Errorf("restore detached HEAD: %w", err))
		} else {
			switchedBack = true
		}
	} else if prevRef != "" && prevRef != branch {
		if err := restorePreviousRef(ctx, repoDir, branch, prevRef, prevSHA); err != nil {
			errs = append(errs, fmt.Errorf("restore branch %s: %w", prevRef, err))
		} else {
			switchedBack = true
		}
	}
	if createdBranch && switchedBack {
		if _, err := runGit(ctx, repoDir, "branch", "-D", "--", branch); err != nil {
			errs = append(errs, fmt.Errorf("delete branch %s: %w", branch, err))
		}
	}
	return errors.Join(errs...)
}

func runRepoCI(ctx context.Context, repoDir string) error {
	spec, ok := ResolveRepoCI(repoDir)
	if !ok {
		return nil
	}
	cmd := exec.CommandContext(ctx, spec.Bin, spec.Args...)
	cmd.Dir = repoDir
	cmd.Env = BuildRepoCIEnv(os.Environ(), spec)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w (%s)", spec.Label, err, strings.TrimSpace(out.String()))
	}
	return nil
}

func appendApplyHistoryLog(logPath, repo, branch, sha, prURL string) error {
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	line := fmt.Sprintf("%s\t%s\t%s\t%s\t%s\n",
		time.Now().UTC().Format(time.RFC3339), repo, branch, sha, prURL)
	_, err = io.WriteString(f, line)
	return err
}
