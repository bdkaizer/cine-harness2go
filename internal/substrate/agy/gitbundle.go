package agy

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bdkaizer/cine-harness2go/internal/fsx"
	"github.com/bdkaizer/cine-harness2go/internal/procx"
)

// ChangedFile records one file delta captured from a finished git rollout.
type ChangedFile struct {
	Status string `json:"status"`
	Path   string `json:"path"`
}

// GitHarvest summarizes the workspace code mutations harvested from a rollout.
type GitHarvest struct {
	BaseSHA          string        `json:"base_sha"`
	HeadSHA          string        `json:"head_sha"`
	HasChanges       bool          `json:"has_changes"`
	PatchPath        string        `json:"patch_path"`
	FormatPatchPath  string        `json:"format_patch_path,omitempty"`
	ResultBundlePath string        `json:"result_bundle_path,omitempty"`
	Stat             string        `json:"stat"`
	Files            []ChangedFile `json:"files"`
}

// PackBundleOptions configures standalone git bundle creation from a local repository.
type PackBundleOptions struct {
	RepoDir      string
	BaseRef      string // defaults to "HEAD"
	IncludeDirty bool   // when true, uses `git stash create` to include uncommitted changes without touching worktree
	BundleRef    string // canonical ref stored in bundle; defaults to "refs/heads/base"
}

// PackBundle creates a verified, standalone git bundle at outBundle containing
// the complete ancestry of opts.BaseRef (or a dirty-tree commit when IncludeDirty
// is set) under opts.BundleRef, and returns the resolved commit SHA.
func PackBundle(ctx context.Context, opts PackBundleOptions, outBundle string) (string, error) {
	if strings.TrimSpace(opts.RepoDir) == "" {
		return "", errors.New("gitbundle: repo_dir is required")
	}
	absRepo, err := filepath.Abs(opts.RepoDir)
	if err != nil {
		return "", err
	}
	absOut, err := filepath.Abs(outBundle)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(absOut), 0o755); err != nil {
		return "", err
	}
	refName := opts.BundleRef
	if refName == "" {
		refName = "refs/heads/base"
	}

	targetRev := strings.TrimSpace(opts.BaseRef)
	if targetRev == "" {
		targetRev = "HEAD"
	}

	var resolvedSHA string
	if opts.IncludeDirty {
		stRes, stErr := runGit(ctx, absRepo, 30*time.Second, "stash", "create")
		if stErr != nil {
			return "", fmt.Errorf("gitbundle: git stash create: %w", stErr)
		}
		if sha := strings.TrimSpace(stRes); sha != "" {
			resolvedSHA = sha
		}
	}
	if resolvedSHA == "" {
		rev, rErr := runGit(ctx, absRepo, 30*time.Second, "rev-parse", "--verify", targetRev+"^{commit}")
		if rErr != nil {
			return "", fmt.Errorf("gitbundle: resolve %q in %s: %w", targetRev, absRepo, rErr)
		}
		resolvedSHA = strings.TrimSpace(rev)
	}

	// Create a temporary ref inside a scratch bare clone or temporary ref in repo?
	// Using a temporary ref under refs/harness2-pack/<pid> avoids modifying branches and cleans up cleanly.
	tmpRef := fmt.Sprintf("refs/harness2-pack/%d-%d", os.Getpid(), time.Now().UnixNano())
	if _, err := runGit(ctx, absRepo, 30*time.Second, "update-ref", tmpRef, resolvedSHA); err != nil {
		return "", fmt.Errorf("gitbundle: create temp ref: %w", err)
	}
	defer func() {
		_, _ = runGit(context.WithoutCancel(ctx), absRepo, 10*time.Second, "update-ref", "-d", tmpRef)
	}()

	// Pack into a unique temp file beside absOut, then atomically rename.
	tmpFile, err := os.CreateTemp(filepath.Dir(absOut), filepath.Base(absOut)+".*.tmp")
	if err != nil {
		return "", fmt.Errorf("gitbundle: create temp bundle: %w", err)
	}
	tmpBundle := tmpFile.Name()
	_ = tmpFile.Close()
	defer func() {
		_ = os.Remove(tmpBundle)
	}()

	// Write canonical bundle ref by first bundling tmpRef and mapping via temporary bare repo,
	// OR simpler: if targetRev is already a branch ref and refName == targetRev, bundle directly;
	// for full generality (including SHAs and stash commits), pack via a lightweight local ref-mapped clone.
	stageBare, err := os.MkdirTemp("", "harness2-pack-bare-")
	if err != nil {
		return "", err
	}
	defer func() {
		_ = os.RemoveAll(stageBare)
	}()
	if _, err := runGit(ctx, stageBare, 30*time.Second, "init", "--bare", "-q"); err != nil {
		return "", fmt.Errorf("gitbundle: init staging bare repo: %w", err)
	}
	if _, err := runGit(ctx, stageBare, 60*time.Second, "fetch", "--no-tags", "-q", absRepo, tmpRef+":"+refName); err != nil {
		return "", fmt.Errorf("gitbundle: fetch %s into staging bare repo: %w", resolvedSHA, err)
	}
	if _, err := runGit(ctx, stageBare, 60*time.Second, "bundle", "create", tmpBundle, refName); err != nil {
		return "", fmt.Errorf("gitbundle: git bundle create: %w", err)
	}
	if err := VerifyStandaloneBundle(ctx, tmpBundle); err != nil {
		return "", err
	}
	if err := os.Rename(tmpBundle, absOut); err != nil {
		return "", err
	}
	return resolvedSHA, nil
}

// VerifyStandaloneBundle checks that bundlePath is a readable standalone git
// bundle (containing at least one head ref and zero prerequisite commits).
func VerifyStandaloneBundle(ctx context.Context, bundlePath string) error {
	absBundle, err := filepath.Abs(bundlePath)
	if err != nil {
		return err
	}
	f, err := os.Open(absBundle)
	if err != nil {
		return fmt.Errorf("gitbundle: read %s: %w", bundlePath, err)
	}
	// Stream only the ASCII header up to the first blank line.
	br := bufio.NewReader(f)
	firstLine, rErr := br.ReadString('\n')
	if rErr != nil && !errors.Is(rErr, io.EOF) {
		_ = f.Close()
		return fmt.Errorf("gitbundle: read %s: %w", bundlePath, rErr)
	}
	firstLine = strings.TrimRight(firstLine, "\r\n")
	if !strings.HasPrefix(firstLine, "# v2 git bundle") && !strings.HasPrefix(firstLine, "# v3 git bundle") {
		_ = f.Close()
		return fmt.Errorf("gitbundle: %s is not a valid git bundle header", bundlePath)
	}
	heads := 0
	for {
		ln, lErr := br.ReadString('\n')
		if lErr != nil && !errors.Is(lErr, io.EOF) {
			_ = f.Close()
			return fmt.Errorf("gitbundle: read %s: %w", bundlePath, lErr)
		}
		ln = strings.TrimRight(ln, "\r\n")
		if ln == "" {
			break
		}
		if strings.HasPrefix(ln, "@") {
			if errors.Is(lErr, io.EOF) {
				break
			}
			continue // bundle v3 capability line (e.g. @object-format=sha1)
		}
		if strings.HasPrefix(ln, "-") {
			_ = f.Close()
			return fmt.Errorf("gitbundle: %s is a prerequisite (incremental) bundle, not standalone: %s", bundlePath, ln)
		}
		heads++
		if errors.Is(lErr, io.EOF) {
			break
		}
	}
	_ = f.Close()
	if heads == 0 {
		return fmt.Errorf("gitbundle: %s contains no head refs", bundlePath)
	}

	// Verify integrity by fetching into an empty temp git repo.
	chkDir, err := os.MkdirTemp("", "harness2-bundle-chk-")
	if err != nil {
		return err
	}
	defer func() {
		_ = os.RemoveAll(chkDir)
	}()
	if _, err := runGit(ctx, chkDir, 20*time.Second, "init", "-q"); err != nil {
		return err
	}
	if _, err := runGit(ctx, chkDir, 30*time.Second, "bundle", "verify", absBundle); err != nil {
		return fmt.Errorf("gitbundle: verify %s: %w", bundlePath, err)
	}
	return nil
}

// UnpackBundle initializes a fresh isolated git repository at wsDir from
// bundlePath with zero configured remotes, checks out branch `work` at the
// requested ref (or preferred head ref), and returns the base commit SHA.
func UnpackBundle(ctx context.Context, bundlePath, bundleRef, wsDir string) (string, error) {
	absBundle, err := filepath.Abs(bundlePath)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		return "", err
	}
	ref := strings.TrimSpace(bundleRef)
	if ref == "" {
		chosen, hErr := pickBundleHeadRef(ctx, absBundle)
		if hErr != nil {
			return "", hErr
		}
		ref = chosen
	}
	if _, err := runGit(ctx, wsDir, 20*time.Second, "init", "-q"); err != nil {
		return "", fmt.Errorf("gitbundle: git init %s: %w", wsDir, err)
	}
	if _, err := runGit(ctx, wsDir, 60*time.Second, "fetch", "--no-tags", "-q", absBundle, ref); err != nil {
		return "", fmt.Errorf("gitbundle: fetch %s (%s): %w", absBundle, ref, err)
	}
	if _, err := runGit(ctx, wsDir, 30*time.Second, "checkout", "-q", "-b", "work", "FETCH_HEAD"); err != nil {
		return "", fmt.Errorf("gitbundle: checkout work branch: %w", err)
	}
	shaOut, err := runGit(ctx, wsDir, 15*time.Second, "rev-parse", "HEAD")
	if err != nil {
		return "", fmt.Errorf("gitbundle: rev-parse HEAD: %w", err)
	}
	return strings.TrimSpace(shaOut), nil
}

func pickBundleHeadRef(ctx context.Context, absBundle string) (string, error) {
	out, err := runGit(ctx, filepath.Dir(absBundle), 20*time.Second, "bundle", "list-heads", absBundle)
	if err != nil {
		return "", fmt.Errorf("gitbundle: list-heads %s: %w", absBundle, err)
	}
	var refs []string
	for _, ln := range strings.Split(out, "\n") {
		fields := strings.Fields(ln)
		if len(fields) >= 2 {
			refs = append(refs, fields[1])
		}
	}
	if len(refs) == 0 {
		return "", fmt.Errorf("gitbundle: %s has no head refs", absBundle)
	}
	for _, pref := range []string{"refs/heads/base", "HEAD", "refs/heads/main", "refs/heads/master"} {
		if slices.Contains(refs, pref) {
			return pref, nil
		}
	}
	return refs[0], nil
}

// HideHarnessOverlay appends harness overlay paths to `<wsDir>/.git/info/exclude`
// so `git status`, `git diff`, and `git add -A` never expose or capture harness files.
func HideHarnessOverlay(wsDir string, extraPaths []string) error {
	excludePath := filepath.Join(wsDir, ".git", "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(excludePath), 0o755); err != nil {
		return err
	}
	existing, _ := os.ReadFile(excludePath)
	var b strings.Builder
	b.Write(existing)
	if len(existing) > 0 && !strings.HasSuffix(string(existing), "\n") {
		b.WriteByte('\n')
	}
	b.WriteString("\n# harness2 overlay (excluded from git)\n")
	baseExcludes := []string{
		"/GEMINI.md",
		"/.agents/",
		"/scripts/",
	}
	for _, p := range append(baseExcludes, extraPaths...) {
		clean := strings.TrimSpace(p)
		if clean == "" {
			continue
		}
		if !strings.HasPrefix(clean, "/") {
			clean = "/" + clean
		}
		b.WriteString(clean)
		b.WriteByte('\n')
	}
	return os.WriteFile(excludePath, []byte(b.String()), 0o644)
}

// HarvestGitDeliverables captures all non-excluded workspace mutations in wsDir
// relative to baseSHA into runDir (`patch.diff`, `changed_files.json`,
// `changed/<path>`, and incremental `result.bundle`).
func HarvestGitDeliverables(ctx context.Context, wsDir, baseSHA, runDir string) (GitHarvest, error) {
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		return GitHarvest{}, err
	}
	// Stage all non-ignored tracked and untracked changes.
	if _, err := runGit(ctx, wsDir, 30*time.Second, "add", "-A"); err != nil {
		return GitHarvest{}, fmt.Errorf("gitbundle: git add -A: %w", err)
	}
	// Safety guard: unstage any reserved harness overlay paths if somehow tracked.
	for _, reserved := range []string{"GEMINI.md", ".agents", "scripts"} {
		_, _ = runGit(ctx, wsDir, 10*time.Second, "reset", "-q", "HEAD", "--", reserved)
	}

	patchText, err := runGit(ctx, wsDir, 30*time.Second, "diff", "--cached", "--no-color", baseSHA)
	if err != nil {
		return GitHarvest{}, fmt.Errorf("gitbundle: git diff: %w", err)
	}
	statText, _ := runGit(ctx, wsDir, 20*time.Second, "diff", "--cached", "--stat", "--no-color", baseSHA)
	nameStatusOut, err := runGit(ctx, wsDir, 20*time.Second, "diff", "--cached", "--name-status", baseSHA)
	if err != nil {
		return GitHarvest{}, fmt.Errorf("gitbundle: git diff --name-status: %w", err)
	}

	var files []ChangedFile
	for _, ln := range strings.Split(nameStatusOut, "\n") {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		parts := strings.Split(ln, "\t")
		if len(parts) < 2 {
			continue
		}
		status := parts[0]
		path := parts[len(parts)-1]
		if isReservedStagedPath(path) {
			continue
		}
		files = append(files, ChangedFile{Status: status, Path: filepath.ToSlash(path)})
	}

	patchPath := filepath.Join(runDir, "patch.diff")
	if err := fsx.AtomicWrite(patchPath, []byte(patchText), 0o644); err != nil {
		return GitHarvest{}, err
	}

	// Copy modified/added text files (<= 512 KiB) into `<runDir>/changed/` for proposer/selector inspection.
	changedRoot := filepath.Join(runDir, "changed")
	_ = os.RemoveAll(changedRoot)
	for _, cf := range files {
		if strings.HasPrefix(cf.Status, "D") {
			continue
		}
		src := filepath.Join(wsDir, filepath.FromSlash(cf.Path))
		info, stErr := os.Stat(src)
		if stErr != nil || !info.Mode().IsRegular() || info.Size() > 512*1024 {
			continue
		}
		raw, rErr := os.ReadFile(src)
		if rErr != nil || !utf8.Valid(raw) {
			continue
		}
		dst := filepath.Join(changedRoot, filepath.FromSlash(cf.Path))
		if mkErr := os.MkdirAll(filepath.Dir(dst), 0o755); mkErr == nil {
			_ = os.WriteFile(dst, raw, 0o644)
		}
	}

	// Commit any remaining staged changes so we can export a clean incremental result.bundle.
	dirtyStatus, _ := runGit(ctx, wsDir, 15*time.Second, "status", "--porcelain")
	if strings.TrimSpace(dirtyStatus) != "" {
		_, _ = runGit(
			ctx, wsDir, 30*time.Second,
			"-c", "user.name=harness2",
			"-c", "user.email=harness2@local",
			"commit", "-q", "-m", "harness2: rollout changes",
		)
	}

	headSHAOut, err := runGit(ctx, wsDir, 15*time.Second, "rev-parse", "HEAD")
	if err != nil {
		return GitHarvest{}, err
	}
	headSHA := strings.TrimSpace(headSHAOut)
	hasChanges := len(files) > 0 || (headSHA != "" && headSHA != baseSHA)

	resultBundlePath := ""
	formatPatchPath := ""
	if headSHA != "" && headSHA != baseSHA {
		cand := filepath.Join(runDir, "result.bundle")
		if _, bErr := runGit(ctx, wsDir, 30*time.Second, "bundle", "create", cand, baseSHA+"..refs/heads/work"); bErr == nil {
			resultBundlePath = cand
		}
		if fpOut, fpErr := runGit(ctx, wsDir, 30*time.Second, "format-patch", "--stdout", "--binary", baseSHA+"..HEAD"); fpErr == nil && strings.TrimSpace(fpOut) != "" {
			fpDest := filepath.Join(runDir, "format.patch")
			if wErr := fsx.AtomicWrite(fpDest, []byte(fpOut), 0o644); wErr == nil {
				formatPatchPath = fpDest
			}
		}
	}

	harvest := GitHarvest{
		BaseSHA:          baseSHA,
		HeadSHA:          headSHA,
		HasChanges:       hasChanges,
		PatchPath:        patchPath,
		FormatPatchPath:  formatPatchPath,
		ResultBundlePath: resultBundlePath,
		Stat:             strings.TrimSpace(statText),
		Files:            files,
	}
	if enc, mErr := json.MarshalIndent(harvest, "", "  "); mErr == nil {
		_ = fsx.AtomicWrite(filepath.Join(runDir, "changed_files.json"), append(enc, '\n'), 0o644)
	}
	return harvest, nil
}

// FetchResultBundle imports a worker's `result.bundle` into targetRepo as
// `refs/heads/<branchName>` without modifying targetRepo's active working tree.
func FetchResultBundle(ctx context.Context, targetRepo, resultBundle, branchName string) error {
	absRepo, err := filepath.Abs(targetRepo)
	if err != nil {
		return err
	}
	absBundle, err := filepath.Abs(resultBundle)
	if err != nil {
		return err
	}
	cleanBranch := strings.TrimPrefix(strings.TrimSpace(branchName), "refs/heads/")
	if cleanBranch == "" {
		return errors.New("gitbundle: branchName is required")
	}
	_, err = runGit(ctx, absRepo, 30*time.Second, "fetch", "--no-tags", "-q", absBundle, "refs/heads/work:refs/heads/"+cleanBranch)
	return err
}

func runGit(ctx context.Context, dir string, timeout time.Duration, args ...string) (string, error) {
	res, err := procx.Run(ctx, procx.Spec{
		Bin:     "git",
		Args:    args,
		Dir:     dir,
		Timeout: timeout,
	})
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 {
		detail := strings.TrimSpace(res.Stderr)
		if detail == "" {
			detail = strings.TrimSpace(res.Stdout)
		}
		return "", fmt.Errorf("git %s failed (exit %d): %s", strings.Join(args, " "), res.ExitCode, detail)
	}
	return res.Stdout, nil
}
