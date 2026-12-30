package v3drive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/fsx"
)

var nonSlugChar = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// ExportOptions configures [ExportWorkingTree] (`gem-export` / `charness2go gdrive export`)
// for packaging uncommitted local changes into a Workflow v3 `.patch` + `.meta.json`
// pair without mutating the source repository's `.git` directory.
type ExportOptions struct {
	RepoDir  string
	RepoName string // optional override; defaults to basename of RepoDir
	OutDir   string
	Branch   string
	Title    string
	Body     string
	Paths    []string // optional repo-relative paths filter (empty exports all dirty/untracked files)
	CIPassed bool
	Clean    bool
	Now      time.Time
	Out      io.Writer
}

// ExportResult summarizes a completed [ExportWorkingTree] call.
type ExportResult struct {
	PatchPath string   `json:"patch_path"`
	MetaPath  string   `json:"meta_path"`
	Repo      string   `json:"repo"`
	Branch    string   `json:"branch"`
	BaseSHA   string   `json:"base_sha"`
	BaseShort string   `json:"base_short"`
	Files     []string `json:"files"`
	Cleaned   bool     `json:"cleaned"`
}

// BranchToSlug normalizes a Git branch name into a sortable patch filename slug.
func BranchToSlug(branch string) string {
	s := strings.TrimPrefix(strings.TrimSpace(branch), "refs/heads/")
	s = strings.ReplaceAll(s, "/", "-")
	s = nonSlugChar.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-._")
	if s == "" {
		return "patch"
	}
	if len(s) > 100 {
		s = strings.TrimRight(s[:100], "-._")
	}
	return s
}

// ExportWorkingTree clones `opts.RepoDir` into a temporary workspace (never
// writing into `opts.RepoDir/.git`), stages and commits the selected dirty or
// untracked paths, writes `<stem>.meta.json` and `<stem>.patch` (`--binary`)
// atomically into `opts.OutDir`, self-validates both files, and optionally
// restores the exported paths in `opts.RepoDir` back to `HEAD` when `opts.Clean`
// is set.
func ExportWorkingTree(ctx context.Context, opts ExportOptions) (ExportResult, error) {
	out := opts.Out
	if out == nil {
		out = io.Discard
	}
	branchVal := strings.TrimSpace(opts.Branch)
	if branchVal == "" {
		return ExportResult{}, errors.New("--branch is required")
	}
	if err := ValidateRef(branchVal); err != nil {
		return ExportResult{}, fmt.Errorf("invalid --branch %q: %w", branchVal, err)
	}
	if strings.TrimSpace(opts.Title) == "" {
		return ExportResult{}, errors.New("--title is required")
	}
	outDir := strings.TrimSpace(opts.OutDir)
	if outDir == "" {
		outDir = filepath.Join(DefaultGemRoot(), "git", "out")
	}
	repoInput := strings.TrimSpace(opts.RepoDir)
	if repoInput == "" {
		repoInput = "."
	}
	absRepo, err := filepath.Abs(repoInput)
	if err != nil {
		return ExportResult{}, fmt.Errorf("resolve repo path: %w", err)
	}
	repoName := strings.TrimSpace(opts.RepoName)
	if repoName == "" {
		repoName = filepath.Base(absRepo)
	}
	if err := ValidateRepoName(repoName); err != nil {
		return ExportResult{}, fmt.Errorf("invalid --repo-name %q: %w", repoName, err)
	}

	baseShortOut, err := runGit(ctx, absRepo, "rev-parse", "--short=7", "HEAD")
	if err != nil {
		return ExportResult{}, fmt.Errorf("read HEAD short SHA in %s: %w", absRepo, err)
	}
	baseShort := strings.TrimSpace(baseShortOut)
	baseFullOut, err := runGit(ctx, absRepo, "rev-parse", "HEAD")
	if err != nil {
		return ExportResult{}, fmt.Errorf("read HEAD SHA in %s: %w", absRepo, err)
	}
	baseFull := strings.TrimSpace(baseFullOut)

	dirty, err := listDirtyFiles(ctx, absRepo)
	if err != nil {
		return ExportResult{}, err
	}
	if len(opts.Paths) > 0 {
		want := make(map[string]bool, len(opts.Paths))
		for _, p := range opts.Paths {
			cleaned := filepath.ToSlash(filepath.Clean(strings.TrimSpace(p)))
			if cleaned != "" && cleaned != "." {
				want[cleaned] = true
			}
		}
		var filtered []dirtyFile
		for _, d := range dirty {
			if want[d.rel] {
				filtered = append(filtered, d)
			}
		}
		dirty = filtered
	}
	if len(dirty) == 0 {
		return ExportResult{}, fmt.Errorf("no modified or untracked files to export in %s", absRepo)
	}
	if opts.Clean {
		var stagedPaths []string
		for _, d := range dirty {
			if d.staged {
				stagedPaths = append(stagedPaths, d.rel)
			}
		}
		if len(stagedPaths) > 0 {
			return ExportResult{}, fmt.Errorf("--clean cannot restore staged index changes (%s); unstage them with git reset first", strings.Join(stagedPaths, ", "))
		}
	}

	authorNameOut, _ := runGit(ctx, absRepo, "config", "user.name")
	authorEmailOut, _ := runGit(ctx, absRepo, "config", "user.email")
	authorName := strings.TrimSpace(authorNameOut)
	authorEmail := strings.TrimSpace(authorEmailOut)
	if authorName == "" {
		authorName = "charness2go"
	}
	if authorEmail == "" {
		authorEmail = "charness2go@local"
	}

	tmpDir, err := os.MkdirTemp("", "v3drive-export-*")
	if err != nil {
		return ExportResult{}, fmt.Errorf("create temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	workDir := filepath.Join(tmpDir, "work")
	if _, err := runGit(ctx, tmpDir, "clone", "--local", "--no-hardlinks", "--quiet", absRepo, workDir); err != nil {
		return ExportResult{}, fmt.Errorf("clone temp workspace: %w", err)
	}
	if _, err := runGit(ctx, workDir, "checkout", "--quiet", baseFull); err != nil {
		return ExportResult{}, fmt.Errorf("checkout base %s in temp workspace: %w", baseShort, err)
	}
	if _, err := runGit(ctx, workDir, "config", "user.name", authorName); err != nil {
		return ExportResult{}, err
	}
	if _, err := runGit(ctx, workDir, "config", "user.email", authorEmail); err != nil {
		return ExportResult{}, err
	}

	files := make([]string, 0, len(dirty))
	for _, d := range dirty {
		files = append(files, d.rel)
		src := filepath.Join(absRepo, filepath.FromSlash(d.rel))
		dst := filepath.Join(workDir, filepath.FromSlash(d.rel))
		if err := ensureParentConfined(absRepo, src); err != nil {
			return ExportResult{}, fmt.Errorf("source path confinement failed for %s: %w", d.rel, err)
		}
		if d.deleted {
			if rmErr := os.Remove(dst); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
				return ExportResult{}, fmt.Errorf("remove deleted file %s in temp workspace: %w", d.rel, rmErr)
			}
			continue
		}
		if err := copyFilePreservingMode(src, dst); err != nil {
			return ExportResult{}, fmt.Errorf("copy %s to temp workspace: %w", d.rel, err)
		}
	}

	if _, err := runGit(ctx, workDir, "add", "-A"); err != nil {
		return ExportResult{}, fmt.Errorf("stage changes in temp workspace: %w", err)
	}
	commitArgs := []string{"commit", "--quiet", "-m", strings.TrimSpace(opts.Title)}
	if strings.TrimSpace(opts.Body) != "" {
		commitArgs = append(commitArgs, "-m", strings.TrimSpace(opts.Body))
	}
	if _, err := runGit(ctx, workDir, commitArgs...); err != nil {
		return ExportResult{}, fmt.Errorf("commit in temp workspace: %w", err)
	}

	patchBytes, err := runGitRaw(ctx, workDir, "format-patch", "--binary", "-1", "HEAD", "--stdout")
	if err != nil {
		return ExportResult{}, fmt.Errorf("format-patch: %w", err)
	}
	if len(bytes.TrimSpace(patchBytes)) == 0 {
		return ExportResult{}, errors.New("generated patch is empty")
	}

	now := opts.Now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	slug := BranchToSlug(branchVal)
	stem := fmt.Sprintf("%s__%s__%s__%s", repoName, now.Format(TimestampLayout), baseShort, slug)

	patchPath := filepath.Join(outDir, stem+PatchExt)
	metaPath := SidecarPath(patchPath)
	if _, err := ParseFilename(patchPath); err != nil {
		return ExportResult{}, fmt.Errorf("exported filename failed validation: %w", err)
	}

	meta := Metadata{
		Version:      1,
		Repo:         repoName,
		Branch:       branchVal,
		BaseSHA:      baseFull,
		PRTitle:      strings.TrimSpace(opts.Title),
		PRBody:       strings.TrimSpace(opts.Body),
		CIPassed:     opts.CIPassed,
		CreatedAtUTC: now,
	}
	metaBytes, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return ExportResult{}, fmt.Errorf("marshal metadata: %w", err)
	}
	metaBytes = append(metaBytes, '\n')

	// Write sidecar before `.patch` so any outbox watcher observes complete metadata.
	if err := fsx.AtomicWrite(metaPath, metaBytes, 0o644); err != nil {
		return ExportResult{}, fmt.Errorf("write metadata %s: %w", metaPath, err)
	}
	if err := fsx.AtomicWrite(patchPath, patchBytes, 0o644); err != nil {
		_ = os.Remove(metaPath)
		return ExportResult{}, fmt.Errorf("write patch %s: %w", patchPath, err)
	}

	if _, err := ParseFilename(patchPath); err != nil {
		_ = os.Remove(patchPath)
		_ = os.Remove(metaPath)
		return ExportResult{}, fmt.Errorf("exported filename failed validation: %w", err)
	}
	if _, err := LoadMetadata(metaPath); err != nil {
		_ = os.Remove(patchPath)
		_ = os.Remove(metaPath)
		return ExportResult{}, fmt.Errorf("exported metadata failed validation: %w", err)
	}

	if opts.Clean {
		if err := restoreCleanTree(ctx, absRepo, workDir, dirty); err != nil {
			return ExportResult{}, fmt.Errorf("patch exported to %s, but --clean failed: %w", patchPath, err)
		}
	}

	_, _ = fmt.Fprintf(out, "[export] %s (%d file(s), base=%s, branch=%s, clean=%t)\n",
		patchPath, len(dirty), baseShort, meta.Branch, opts.Clean)
	_, _ = fmt.Fprintf(out, "[meta]   %s\n", metaPath)

	return ExportResult{
		PatchPath: patchPath,
		MetaPath:  metaPath,
		Repo:      repoName,
		Branch:    branchVal,
		BaseSHA:   baseFull,
		BaseShort: baseShort,
		Files:     files,
		Cleaned:   opts.Clean,
	}, nil
}

type dirtyFile struct {
	rel       string
	deleted   bool
	untracked bool
	staged    bool
}

func listDirtyFiles(ctx context.Context, repoDir string) ([]dirtyFile, error) {
	raw, err := runGitRaw(ctx, repoDir, "status", "--porcelain=v1", "-z", "-uall")
	if err != nil {
		return nil, fmt.Errorf("git status in %s: %w", repoDir, err)
	}
	entries := bytes.Split(raw, []byte{0})
	seen := map[string]dirtyFile{}
	for i := 0; i < len(entries); i++ {
		rec := entries[i]
		if len(rec) < 4 {
			continue
		}
		x, y := rec[0], rec[1]
		staged := x != ' ' && x != '?'
		rel := filepath.ToSlash(string(rec[3:]))
		if x == 'R' || x == 'C' || y == 'R' || y == 'C' {
			if i+1 < len(entries) {
				oldRel := filepath.ToSlash(string(entries[i+1]))
				i++
				if x == 'R' || y == 'R' {
					seen[oldRel] = dirtyFile{rel: oldRel, deleted: true, staged: staged}
				}
			}
		}
		if x == '?' && y == '?' {
			seen[rel] = dirtyFile{rel: rel, untracked: true}
			continue
		}
		if x == 'D' || y == 'D' {
			seen[rel] = dirtyFile{rel: rel, deleted: true, staged: staged}
			continue
		}
		seen[rel] = dirtyFile{rel: rel, staged: staged}
	}

	out := make([]dirtyFile, 0, len(seen))
	for _, d := range seen {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].rel < out[j].rel })
	return out, nil
}

func restoreCleanTree(ctx context.Context, absRepo, workDir string, dirty []dirtyFile) error {
	if _, err := runGit(ctx, workDir, "checkout", "--quiet", "HEAD~1"); err != nil {
		return fmt.Errorf("checkout HEAD~1 in temp workspace: %w", err)
	}
	for _, d := range dirty {
		dst := filepath.Join(absRepo, filepath.FromSlash(d.rel))
		src := filepath.Join(workDir, filepath.FromSlash(d.rel))
		if _, err := os.Lstat(src); err == nil {
			if err := copyFilePreservingMode(src, dst); err != nil {
				return fmt.Errorf("restore %s: %w", d.rel, err)
			}
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("stat %s in temp workspace: %w", d.rel, err)
		}
		if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove untracked %s: %w", d.rel, err)
		}
		pruneEmptyParents(filepath.Dir(dst), absRepo)
	}
	return nil
}

func pruneEmptyParents(dir, stopAt string) {
	cleanStop := filepath.Clean(stopAt)
	for cur := filepath.Clean(dir); cur != cleanStop && strings.HasPrefix(cur, cleanStop+string(filepath.Separator)); cur = filepath.Dir(cur) {
		entries, err := os.ReadDir(cur)
		if err != nil || len(entries) > 0 {
			return
		}
		_ = os.Remove(cur)
	}
}

func copyFilePreservingMode(src, dst string) error {
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(src)
		if err != nil {
			return err
		}
		_ = os.Remove(dst)
		return os.Symlink(target, dst)
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return fsx.AtomicWrite(dst, data, info.Mode().Perm())
}
