package v3drive

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ManifestVersion is the schema version written to manifest.json inside the
// workspace archive.
const ManifestVersion = 1

// DefaultMaxArchiveBytes is the 10,000,000-byte (10.0 MB decimal) hard ceiling
// enforced on cine-workspace.tar.gz and cine-scip.tar.xz so Google Drive MCP
// downloads inside Gemini Sandbox VMs never hit the 10 MB ceiling.
const DefaultMaxArchiveBytes int64 = 10_000_000

// ErrArchiveTooLarge is returned when a generated workspace or SCIP archive
// exceeds PackOptions.MaxArchiveBytes.
var ErrArchiveTooLarge = errors.New("archive exceeds maximum size limit")

// Manifest describes the repositories packed into a workspace archive.
type Manifest struct {
	Version      int         `json:"version"`
	GeneratedUTC time.Time   `json:"generated_utc"`
	Host         string      `json:"host,omitempty"`
	ReposRoot    string      `json:"repos_root"`
	Repos        []RepoEntry `json:"repos"`
}

// RepoEntry records the bundle filename, ref state, and integrity digest for a
// single packaged repository.
type RepoEntry struct {
	Name          string   `json:"name"`
	BundleFile    string   `json:"bundle_file"`
	HeadSHA       string   `json:"head_sha"`
	DefaultBranch string   `json:"default_branch"`
	Tags          []string `json:"tags,omitempty"`
	SHA256        string   `json:"sha256"`
	SizeBytes     int64    `json:"size_bytes"`
}

// SCIPManifest records the pre-built `<repo>.scip` files packed into `cine-scip.tar.xz`.
type SCIPManifest struct {
	Version      int         `json:"version"`
	GeneratedUTC time.Time   `json:"generated_utc"`
	Host         string      `json:"host,omitempty"`
	Repos        []SCIPEntry `json:"repos"`
}

// SCIPEntry describes one repository's SCIP index file inside `cine-scip.tar.xz`.
type SCIPEntry struct {
	Name      string `json:"name"`
	SCIPFile  string `json:"scip_file"`
	HeadSHA   string `json:"head_sha,omitempty"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
}

// PackOptions configures how [Pack] discovers repositories, refreshes remotes,
// creates Git bundles, writes the rolling `cine-workspace.tar.gz` archive (plus
// optional `cine-scip.tar.xz`), and optionally pushes versioned Workflow v3
// scripts/docs to Google Drive (`GemRoot`).
type PackOptions struct {
	ReposRoot       string
	Repos           []string // optional explicit list; empty discovers all git repos under ReposRoot
	OutputPath      string
	SCIPOutputPath  string // optional separate .tar.xz path for <repo>.scip indexes
	SCIPBin         string // optional scip-go binary path (defaults to PATH or GOPATH/bin/scip-go)
	MaxArchiveBytes int64  // if > 0, fail without overwriting output when archive exceeds this byte limit
	NoFetch         bool
	SyncAssets      bool   // when true, also sync versioned Workflow v3 scripts/docs to GemRoot (or inferred gem root)
	PublishVMBinary bool   // when true (with SyncAssets), also build & publish static linux/amd64 git/in/h2go-linux-amd64.xz
	GemRoot         string // optional Google Drive gem root for SyncAssets (inferred from OutputPath when empty)
	SourceRepoRoot  string // optional cine-harness2go repo root override for SyncAssets
	Out             io.Writer
	// SCIPGenerator optionally overrides scip-go invocation (primarily for unit tests).
	SCIPGenerator func(ctx context.Context, repoDir, goWorkPath, outSCIP string) error
}

type sizedEntry struct {
	name string
	size int64
}

// Pack creates a single rolling tar.gz archive at opts.OutputPath containing
// `<repo>.bundle` files for every selected Git repository under opts.ReposRoot
// plus a top-level `manifest.json`. Both workspace and optional SCIP archives
// are staged and size-checked against MaxArchiveBytes before either destination
// is renamed atomically.
func Pack(ctx context.Context, opts PackOptions) (Manifest, error) {
	if strings.TrimSpace(opts.ReposRoot) == "" {
		return Manifest{}, errors.New("repos root directory is required")
	}
	if strings.TrimSpace(opts.OutputPath) == "" {
		return Manifest{}, errors.New("output archive path is required")
	}
	out := opts.Out
	if out == nil {
		out = io.Discard
	}

	repoNames, err := resolveRepos(opts.ReposRoot, opts.Repos)
	if err != nil {
		return Manifest{}, err
	}
	if len(repoNames) == 0 {
		return Manifest{}, fmt.Errorf("no git repositories found under %q", opts.ReposRoot)
	}

	stageDir, err := os.MkdirTemp("", "v3drive-pack-*")
	if err != nil {
		return Manifest{}, fmt.Errorf("create staging dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(stageDir) }()

	hostname, _ := os.Hostname()
	manifest := Manifest{
		Version:      ManifestVersion,
		GeneratedUTC: time.Now().UTC(),
		Host:         hostname,
		ReposRoot:    opts.ReposRoot,
		Repos:        make([]RepoEntry, 0, len(repoNames)),
	}

	type stagedBundle struct {
		name string
		path string
		size int64
	}
	staged := make([]stagedBundle, 0, len(repoNames))

	for _, name := range repoNames {
		repoDir := filepath.Join(opts.ReposRoot, name)
		dirty := false
		if statusOut, sErr := runGit(ctx, repoDir, "status", "--porcelain"); sErr != nil {
			dirty = true
			_, _ = fmt.Fprintf(out, "[warn] %s git status failed (%v); treating worktree as dirty and skipping main sync\n", name, sErr)
		} else if strings.TrimSpace(statusOut) != "" {
			dirty = true
			_, _ = fmt.Fprintf(out, "[warn] %s has uncommitted local changes (bundles pack committed refs only; skipping main sync)\n", name)
		}

		if !opts.NoFetch && hasOrigin(ctx, repoDir) {
			if _, fErr := runGit(ctx, repoDir, "fetch", "--prune", "--tags", "origin"); fErr != nil {
				return Manifest{}, fmt.Errorf("fetch %s: %w", name, fErr)
			}
			if !dirty {
				syncCleanMain(ctx, repoDir, name, out)
			}
		}

		bundleName := name + ".bundle"
		bundlePath := filepath.Join(stageDir, bundleName)
		if _, bErr := runGit(ctx, repoDir, "bundle", "create", bundlePath, "--all"); bErr != nil {
			return Manifest{}, fmt.Errorf("create bundle for %s: %w", name, bErr)
		}

		digest, size, hErr := fileSHA256(bundlePath)
		if hErr != nil {
			return Manifest{}, fmt.Errorf("hash bundle for %s: %w", name, hErr)
		}

		headSHA, rErr := resolveHeadSHA(ctx, repoDir)
		if rErr != nil {
			return Manifest{}, fmt.Errorf("resolve HEAD for %s: %w", name, rErr)
		}
		defaultBranch := resolveDefaultBranch(ctx, repoDir)
		tags := listTags(ctx, repoDir)

		manifest.Repos = append(manifest.Repos, RepoEntry{
			Name:          name,
			BundleFile:    bundleName,
			HeadSHA:       headSHA,
			DefaultBranch: defaultBranch,
			Tags:          tags,
			SHA256:        digest,
			SizeBytes:     size,
		})
		staged = append(staged, stagedBundle{name: bundleName, path: bundlePath, size: size})
		_, _ = fmt.Fprintf(out, "[pack] %s (%s @ %s, %d tags, %d bytes)\n",
			name, defaultBranch, shortSHA(headSHA), len(tags), size)
	}

	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return Manifest{}, fmt.Errorf("encode manifest: %w", err)
	}
	manifestBytes = append(manifestBytes, '\n')

	if err := os.MkdirAll(filepath.Dir(opts.OutputPath), 0o755); err != nil {
		return Manifest{}, fmt.Errorf("create output directory: %w", err)
	}

	tmpArchive, err := os.CreateTemp(filepath.Dir(opts.OutputPath), ".cine-workspace-*.tar.gz.tmp")
	if err != nil {
		return Manifest{}, fmt.Errorf("create temp archive: %w", err)
	}
	tmpPath := tmpArchive.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	gzw := gzip.NewWriter(tmpArchive)
	tw := tar.NewWriter(gzw)

	now := manifest.GeneratedUTC
	if err := writeTarBytes(tw, "manifest.json", manifestBytes, now); err != nil {
		_ = tw.Close()
		_ = gzw.Close()
		_ = tmpArchive.Close()
		return Manifest{}, fmt.Errorf("write manifest.json to archive: %w", err)
	}

	bootSrcRepo := strings.TrimSpace(opts.SourceRepoRoot)
	if bootSrcRepo == "" {
		cand := filepath.Join(opts.ReposRoot, "cine-harness2go")
		if st, sErr := os.Stat(filepath.Join(cand, "internal", "v3drive", "assets", "sync-manifest.json")); sErr == nil && !st.IsDir() {
			bootSrcRepo = cand
		}
	}
	bootBytes, bErr := ReadEmbeddedGemVMBootScript(bootSrcRepo)
	if bErr != nil {
		_ = tw.Close()
		_ = gzw.Close()
		_ = tmpArchive.Close()
		return Manifest{}, fmt.Errorf("read boot.sh for archive: %w", bErr)
	}
	if err := writeTarBytesMode(tw, "boot.sh", bootBytes, 0o755, now); err != nil {
		_ = tw.Close()
		_ = gzw.Close()
		_ = tmpArchive.Close()
		return Manifest{}, fmt.Errorf("write boot.sh to archive: %w", err)
	}

	for _, sb := range staged {
		if err := writeTarFile(tw, sb.name, sb.path, sb.size, now); err != nil {
			_ = tw.Close()
			_ = gzw.Close()
			_ = tmpArchive.Close()
			return Manifest{}, fmt.Errorf("write %s to archive: %w", sb.name, err)
		}
	}

	if err := tw.Close(); err != nil {
		_ = gzw.Close()
		_ = tmpArchive.Close()
		return Manifest{}, fmt.Errorf("close tar writer: %w", err)
	}
	if err := gzw.Close(); err != nil {
		_ = tmpArchive.Close()
		return Manifest{}, fmt.Errorf("close gzip writer: %w", err)
	}
	if err := tmpArchive.Sync(); err != nil {
		_ = tmpArchive.Close()
		return Manifest{}, fmt.Errorf("sync archive file: %w", err)
	}
	if err := tmpArchive.Close(); err != nil {
		return Manifest{}, fmt.Errorf("close archive file: %w", err)
	}

	archiveInfo, err := os.Stat(tmpPath)
	if err != nil {
		return Manifest{}, fmt.Errorf("stat archive file: %w", err)
	}
	if opts.MaxArchiveBytes > 0 && archiveInfo.Size() > opts.MaxArchiveBytes {
		return Manifest{}, formatOversizeError(opts.OutputPath, archiveInfo.Size(), opts.MaxArchiveBytes, sizedEntriesFromManifest(manifest))
	}

	var scipTmpPath string
	var scipRepoCount int
	var scipSize int64
	cleanupSCIPTmp := false
	if strings.TrimSpace(opts.SCIPOutputPath) != "" {
		scipTmpPath, scipRepoCount, scipSize, err = stageSCIPArchive(ctx, opts, stageDir, repoNames, manifest, out)
		if err != nil {
			return Manifest{}, err
		}
		cleanupSCIPTmp = true
		defer func() {
			if cleanupSCIPTmp {
				_ = os.Remove(scipTmpPath)
			}
		}()
	}

	if err := os.Rename(tmpPath, opts.OutputPath); err != nil {
		return Manifest{}, fmt.Errorf("rename archive to %q: %w", opts.OutputPath, err)
	}
	cleanupTmp = false

	_, _ = fmt.Fprintf(out, "[ok] wrote %s (%d repos, %.2f MB)\n",
		opts.OutputPath, len(manifest.Repos), float64(archiveInfo.Size())/1e6)

	if scipTmpPath != "" {
		if err := os.Rename(scipTmpPath, opts.SCIPOutputPath); err != nil {
			return Manifest{}, fmt.Errorf("rename scip archive to %q: %w", opts.SCIPOutputPath, err)
		}
		cleanupSCIPTmp = false
		_, _ = fmt.Fprintf(out, "[ok] wrote %s (%d scip indexes, %.2f MB compressed)\n",
			opts.SCIPOutputPath, scipRepoCount, float64(scipSize)/1e6)
	}

	if opts.SyncAssets {
		gemRoot := strings.TrimSpace(opts.GemRoot)
		if gemRoot == "" {
			gemRoot = inferGemRootFromArchivePath(opts.OutputPath)
		}
		srcRepo := strings.TrimSpace(opts.SourceRepoRoot)
		if srcRepo == "" {
			cand := filepath.Join(opts.ReposRoot, "cine-harness2go")
			if st, sErr := os.Stat(filepath.Join(cand, "internal", "v3drive", "assets", "sync-manifest.json")); sErr == nil && !st.IsDir() {
				srcRepo = cand
			}
		}
		if gemRoot != "" {
			if _, sErr := SyncAssets(ctx, AssetSyncOptions{
				GemRoot:          gemRoot,
				SourceRepoRoot:   srcRepo,
				PublishVMBinary:  opts.PublishVMBinary,
				VMBinaryMaxBytes: opts.MaxArchiveBytes,
				Out:              out,
			}); sErr != nil {
				return manifest, fmt.Errorf("sync workflow v3 assets to %s: %w", gemRoot, sErr)
			}
		}
	}

	return manifest, nil
}

// inferGemRootFromArchivePath maps `<gemRoot>/git/in/<file>` back to `<gemRoot>`
// when OutputPath sits inside a standard `gem/git/in` layout.
func inferGemRootFromArchivePath(archivePath string) string {
	dir := filepath.Clean(filepath.Dir(archivePath))
	if filepath.Base(dir) == "in" && filepath.Base(filepath.Dir(dir)) == "git" {
		return filepath.Dir(filepath.Dir(dir))
	}
	return ""
}

func sizedEntriesFromManifest(m Manifest) []sizedEntry {
	out := make([]sizedEntry, 0, len(m.Repos))
	for _, r := range m.Repos {
		out = append(out, sizedEntry{name: r.BundleFile, size: r.SizeBytes})
	}
	return out
}

func formatOversizeError(outPath string, gotBytes, limitBytes int64, entries []sizedEntry) error {
	sorted := append([]sizedEntry(nil), entries...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].size != sorted[j].size {
			return sorted[i].size > sorted[j].size
		}
		return sorted[i].name < sorted[j].name
	})
	top := make([]string, 0, min(5, len(sorted)))
	for i := 0; i < len(sorted) && i < 5; i++ {
		top = append(top, fmt.Sprintf("%s=%.2fMB", sorted[i].name, float64(sorted[i].size)/1e6))
	}
	detail := ""
	if len(top) > 0 {
		detail = "; largest entries: " + strings.Join(top, ", ")
	}
	return fmt.Errorf("%w: %s is %d bytes (%.2f MB), limit is %d bytes (%.2f MB)%s",
		ErrArchiveTooLarge, filepath.Base(outPath), gotBytes, float64(gotBytes)/1e6, limitBytes, float64(limitBytes)/1e6, detail)
}

func stageSCIPArchive(
	ctx context.Context,
	opts PackOptions,
	stageDir string,
	repoNames []string,
	wsManifest Manifest,
	out io.Writer,
) (string, int, int64, error) {
	shaByRepo := make(map[string]string, len(wsManifest.Repos))
	for _, r := range wsManifest.Repos {
		shaByRepo[r.Name] = r.HeadSHA
	}

	var goRepos []string
	var goModDirs []string
	for _, name := range repoNames {
		repoDir := filepath.Join(opts.ReposRoot, name)
		if _, err := os.Stat(filepath.Join(repoDir, "go.mod")); err == nil {
			goRepos = append(goRepos, name)
			goModDirs = append(goModDirs, repoDir)
			// Include nested std module (e.g. goplus-cmplt/std) in the temporary
			// go.work so sibling consumers like gosmt-cmplt resolve cross-repo
			// SCIP edges against the local checkout.
			stdDir := filepath.Join(repoDir, "std")
			if st, sErr := os.Stat(filepath.Join(stdDir, "go.mod")); sErr == nil && !st.IsDir() {
				goModDirs = append(goModDirs, stdDir)
			}
		}
	}
	if len(goRepos) == 0 {
		return "", 0, 0, fmt.Errorf("scip-out requested (%s) but no selected repo contains go.mod", opts.SCIPOutputPath)
	}

	xzPath, err := exec.LookPath("xz")
	if err != nil {
		return "", 0, 0, fmt.Errorf("xz binary required for --scip-out (%s): %w", opts.SCIPOutputPath, err)
	}

	var goWorkPath string
	if opts.SCIPGenerator == nil {
		goWorkPath = filepath.Join(stageDir, "scip.work")
		args := append([]string{"work", "init"}, goModDirs...)
		if err := runCmdEnv(ctx, stageDir, []string{"GOWORK=" + goWorkPath}, "go", args...); err != nil {
			return "", 0, 0, fmt.Errorf("create temporary go.work for scip-go: %w", err)
		}
	}

	scipBin := ""
	if opts.SCIPGenerator == nil {
		scipBin, err = resolveSCIPGoBin(opts.SCIPBin)
		if err != nil {
			return "", 0, 0, err
		}
	}

	scipManifest := SCIPManifest{
		Version:      ManifestVersion,
		GeneratedUTC: wsManifest.GeneratedUTC,
		Host:         wsManifest.Host,
		Repos:        make([]SCIPEntry, 0, len(goRepos)),
	}

	type stagedSCIP struct {
		name string
		path string
		size int64
	}
	staged := make([]stagedSCIP, 0, len(goRepos))
	sizes := make([]sizedEntry, 0, len(goRepos))

	for _, name := range goRepos {
		repoDir := filepath.Join(opts.ReposRoot, name)
		scipName := name + ".scip"
		scipPath := filepath.Join(stageDir, scipName)

		if opts.SCIPGenerator != nil {
			if err := opts.SCIPGenerator(ctx, repoDir, goWorkPath, scipPath); err != nil {
				return "", 0, 0, fmt.Errorf("generate scip for %s: %w", name, err)
			}
		} else {
			if err := runCmdEnv(ctx, repoDir, []string{"GOWORK=" + goWorkPath}, scipBin, "--module-version=.", "--output", scipPath); err != nil {
				return "", 0, 0, fmt.Errorf("scip-go %s: %w", name, err)
			}
		}

		digest, size, err := fileSHA256(scipPath)
		if err != nil {
			return "", 0, 0, fmt.Errorf("hash scip for %s: %w", name, err)
		}
		if size == 0 {
			return "", 0, 0, fmt.Errorf("scip-go produced empty index for %s", name)
		}

		scipManifest.Repos = append(scipManifest.Repos, SCIPEntry{
			Name:      name,
			SCIPFile:  scipName,
			HeadSHA:   shaByRepo[name],
			SHA256:    digest,
			SizeBytes: size,
		})
		staged = append(staged, stagedSCIP{name: scipName, path: scipPath, size: size})
		sizes = append(sizes, sizedEntry{name: scipName, size: size})
		_, _ = fmt.Fprintf(out, "[scip] %s (%s, %.2f MB raw)\n", name, shortSHA(shaByRepo[name]), float64(size)/1e6)
	}

	manifestBytes, err := json.MarshalIndent(scipManifest, "", "  ")
	if err != nil {
		return "", 0, 0, fmt.Errorf("encode scip manifest: %w", err)
	}
	manifestBytes = append(manifestBytes, '\n')

	if err := os.MkdirAll(filepath.Dir(opts.SCIPOutputPath), 0o755); err != nil {
		return "", 0, 0, fmt.Errorf("create scip output directory: %w", err)
	}
	tmpArchive, err := os.CreateTemp(filepath.Dir(opts.SCIPOutputPath), ".cine-scip-*.tar.xz.tmp")
	if err != nil {
		return "", 0, 0, fmt.Errorf("create temp scip archive: %w", err)
	}
	tmpPath := tmpArchive.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	xzCmd := exec.CommandContext(ctx, xzPath, "-c", "-6")
	xzCmd.Stdout = tmpArchive
	var xzStderr bytes.Buffer
	xzCmd.Stderr = &xzStderr
	xzIn, err := xzCmd.StdinPipe()
	if err != nil {
		_ = tmpArchive.Close()
		return "", 0, 0, fmt.Errorf("xz stdin pipe: %w", err)
	}
	if err := xzCmd.Start(); err != nil {
		_ = xzIn.Close()
		_ = tmpArchive.Close()
		return "", 0, 0, fmt.Errorf("start xz: %w", err)
	}

	tw := tar.NewWriter(xzIn)
	now := scipManifest.GeneratedUTC
	writeErr := writeTarBytes(tw, "scip_manifest.json", manifestBytes, now)
	if writeErr == nil {
		for _, ss := range staged {
			if err := writeTarFile(tw, ss.name, ss.path, ss.size, now); err != nil {
				writeErr = fmt.Errorf("write %s to scip archive: %w", ss.name, err)
				break
			}
		}
	}
	closeTarErr := tw.Close()
	closePipeErr := xzIn.Close()
	waitErr := xzCmd.Wait()
	syncFileErr := tmpArchive.Sync()
	closeFileErr := tmpArchive.Close()

	if writeErr != nil {
		return "", 0, 0, writeErr
	}
	if closeTarErr != nil {
		return "", 0, 0, fmt.Errorf("close scip tar writer: %w", closeTarErr)
	}
	if closePipeErr != nil {
		return "", 0, 0, fmt.Errorf("close xz pipe: %w", closePipeErr)
	}
	if waitErr != nil {
		return "", 0, 0, fmt.Errorf("xz compress failed: %w (%s)", waitErr, strings.TrimSpace(xzStderr.String()))
	}
	if syncFileErr != nil {
		return "", 0, 0, fmt.Errorf("sync scip archive file: %w", syncFileErr)
	}
	if closeFileErr != nil {
		return "", 0, 0, fmt.Errorf("close scip archive file: %w", closeFileErr)
	}

	info, err := os.Stat(tmpPath)
	if err != nil {
		return "", 0, 0, fmt.Errorf("stat scip archive: %w", err)
	}
	if opts.MaxArchiveBytes > 0 && info.Size() > opts.MaxArchiveBytes {
		return "", 0, 0, formatOversizeError(opts.SCIPOutputPath, info.Size(), opts.MaxArchiveBytes, sizes)
	}

	cleanupTmp = false
	return tmpPath, len(scipManifest.Repos), info.Size(), nil
}

func resolveSCIPGoBin(explicit string) (string, error) {
	if p := strings.TrimSpace(explicit); p != "" {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
		if found, err := exec.LookPath(p); err == nil && found != "" {
			return found, nil
		}
		return "", fmt.Errorf("scip-go binary not found at %q", p)
	}
	if found, err := exec.LookPath("scip-go"); err == nil && found != "" {
		return found, nil
	}
	if gopath := strings.TrimSpace(os.Getenv("GOPATH")); gopath != "" {
		for _, dir := range filepath.SplitList(gopath) {
			if dir == "" {
				continue
			}
			cand := filepath.Join(dir, "bin", "scip-go")
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				return cand, nil
			}
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cand := filepath.Join(home, "go", "bin", "scip-go")
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand, nil
		}
	}
	return "", errors.New("scip-go not found on PATH, $GOPATH/bin, or ~/go/bin; install with: go install github.com/scip-code/scip-go/cmd/scip-go@latest")
}

func resolveRepos(root string, explicit []string) ([]string, error) {
	if len(explicit) > 0 {
		seen := make(map[string]struct{}, len(explicit))
		out := make([]string, 0, len(explicit))
		for _, raw := range explicit {
			name := strings.TrimSpace(raw)
			if name == "" {
				continue
			}
			if _, ok := seen[name]; ok {
				continue
			}
			if name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
				return nil, fmt.Errorf("invalid repository name %q", name)
			}
			gitDir := filepath.Join(root, name, ".git")
			if _, err := os.Stat(gitDir); err != nil {
				return nil, fmt.Errorf("repository %q under %q is not a git repo: %w", name, root, err)
			}
			seen[name] = struct{}{}
			out = append(out, name)
		}
		sort.Strings(out)
		return out, nil
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("read repos root %q: %w", root, err)
	}
	var repos []string
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		gitPath := filepath.Join(root, entry.Name(), ".git")
		if _, err := os.Stat(gitPath); err == nil {
			repos = append(repos, entry.Name())
		}
	}
	sort.Strings(repos)
	return repos, nil
}

func syncCleanMain(ctx context.Context, repoDir, name string, out io.Writer) {
	if _, err := runGit(ctx, repoDir, "show-ref", "--verify", "--quiet", "refs/remotes/origin/main"); err != nil {
		return
	}
	if _, err := runGit(ctx, repoDir, "show-ref", "--verify", "--quiet", "refs/heads/main"); err != nil {
		return
	}
	curBranch, err := runGit(ctx, repoDir, "rev-parse", "--abbrev-ref", "HEAD")
	if err == nil && strings.TrimSpace(curBranch) != "main" {
		if _, cErr := runGit(ctx, repoDir, "checkout", "main"); cErr != nil {
			_, _ = fmt.Fprintf(out, "[warn] %s could not checkout main: %v\n", name, cErr)
			return
		}
	}
	before, _ := runGit(ctx, repoDir, "rev-parse", "HEAD")
	if _, err := runGit(ctx, repoDir, "merge", "--ff-only", "origin/main"); err != nil {
		_, _ = fmt.Fprintf(out, "[warn] %s local main diverged from origin/main (skipped fast-forward): %v\n", name, err)
		return
	}
	after, _ := runGit(ctx, repoDir, "rev-parse", "HEAD")
	if strings.TrimSpace(before) != strings.TrimSpace(after) {
		_, _ = fmt.Fprintf(out, "[sync] %s fast-forwarded main -> %s\n", name, shortSHA(strings.TrimSpace(after)))
	}
}

func hasOrigin(ctx context.Context, repoDir string) bool {
	_, err := runGit(ctx, repoDir, "remote", "get-url", "origin")
	return err == nil
}

func resolveHeadSHA(ctx context.Context, repoDir string) (string, error) {
	out, err := runGit(ctx, repoDir, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func resolveDefaultBranch(ctx context.Context, repoDir string) string {
	if _, err := runGit(ctx, repoDir, "show-ref", "--verify", "--quiet", "refs/heads/main"); err == nil {
		return "main"
	}
	if out, err := runGit(ctx, repoDir, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		return strings.TrimSpace(out)
	}
	return "main"
}

func listTags(ctx context.Context, repoDir string) []string {
	out, err := runGit(ctx, repoDir, "tag", "--sort=-creatordate")
	if err != nil {
		return nil
	}
	var tags []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if t := strings.TrimSpace(line); t != "" {
			tags = append(tags, t)
		}
	}
	return tags
}

func writeTarBytes(tw *tar.Writer, name string, data []byte, modTime time.Time) error {
	return writeTarBytesMode(tw, name, data, 0o644, modTime)
}

func writeTarBytesMode(tw *tar.Writer, name string, data []byte, mode int64, modTime time.Time) error {
	hdr := &tar.Header{
		Name:    name,
		Mode:    mode,
		Size:    int64(len(data)),
		ModTime: modTime,
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err := tw.Write(data)
	return err
}

func writeTarFile(tw *tar.Writer, name, srcPath string, size int64, modTime time.Time) error {
	f, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	hdr := &tar.Header{
		Name:    name,
		Mode:    0o644,
		Size:    size,
		ModTime: modTime,
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err = io.Copy(tw, f)
	return err
}
