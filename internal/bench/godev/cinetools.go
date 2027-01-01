package godev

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
	"regexp"
	"strings"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/fsx"
	"github.com/bdkaizer/cine-harness2go/internal/procx"
	"github.com/bdkaizer/cine-harness2go/internal/v3drive"
)

const (
	gemTimestampLayout    = "20060102-150405Z"
	gemTimestampLayoutISO = "20060102T150405Z"
)

// parseGemTimestamp parses a patch filename UTC timestamp. It accepts the
// canonical hyphenated layout (`20060102-150405Z`) and falls back to compact
// ISO-8601 (`20060102T150405Z`), returning nonCanonical=true for the fallback
// so callers can surface a warning.
func parseGemTimestamp(raw string) (time.Time, bool, error) {
	if ts, err := time.Parse(gemTimestampLayout, raw); err == nil {
		return ts.UTC(), false, nil
	}
	if ts, err := time.Parse(gemTimestampLayoutISO, raw); err == nil {
		return ts.UTC(), true, nil
	}
	return time.Time{}, false, fmt.Errorf("invalid UTC timestamp %q (expected %s)", raw, gemTimestampLayout)
}

var rxGemUnsafeSlug = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// GemMetadata mirrors `cine-tools/internal/patchpkg.Metadata` (`<stem>.meta.json`)
// so exported patches drop straight into `gem-apply` (`~/gdrive/gem/git/out`).
type GemMetadata struct {
	Version      int       `json:"version"`
	Repo         string    `json:"repo"`
	Branch       string    `json:"branch,omitempty"`
	BaseSHA      string    `json:"base_sha,omitempty"`
	PRTitle      string    `json:"pr_title,omitempty"`
	PRBody       string    `json:"pr_body,omitempty"`
	CIPassed     bool      `json:"ci_passed"`
	CreatedAtUTC time.Time `json:"created_at_utc,omitempty"`
	DispatchID   string    `json:"dispatch_id,omitempty"`
	Origin       string    `json:"origin,omitempty"`
}

// GemExportOptions configures exporting a finished rollout to a `gem-apply`
// inbox directory (`<repo>__<YYYYMMDD-HHMMSSZ>__<sha7>__<slug>.patch` + `.meta.json`).
type GemExportOptions struct {
	OutDir          string
	RepoName        string
	Branch          string
	BaseSHA         string
	FormatPatchPath string
	PRTitle         string
	PRBody          string
	CIPassed        bool
	DispatchID      string
	Origin          string
	Timestamp       time.Time // 0 defaults to time.Now().UTC()
}

// ExportGemPatch writes a `gem-apply`-compatible `.meta.json` sidecar and
// mailbox `.patch` package into `opts.OutDir` atomically (sidecar first, then
// `.patch`), returning `(patchPath, metaPath, nil)`.
func ExportGemPatch(opts GemExportOptions) (string, string, error) {
	if strings.TrimSpace(opts.OutDir) == "" {
		return "", "", errors.New("godev gem-export: out_dir is required")
	}
	repo := strings.TrimSpace(opts.RepoName)
	if repo == "" {
		return "", "", errors.New("godev gem-export: repo_name is required")
	}
	if strings.ContainsAny(repo, `/\`) || strings.Contains(repo, "..") {
		return "", "", fmt.Errorf("godev gem-export: invalid repo name %q", repo)
	}
	sha := strings.ToLower(strings.TrimSpace(opts.BaseSHA))
	if len(sha) < 7 {
		return "", "", fmt.Errorf("godev gem-export: base_sha %q must be at least 7 hex chars", opts.BaseSHA)
	}
	shortSHA := sha
	if len(shortSHA) > 7 {
		shortSHA = shortSHA[:7]
	}
	branch := strings.TrimSpace(opts.Branch)
	if branch == "" {
		branch = "worker/patch"
	}
	slug := formatGemBranchSlug(branch)

	patchRaw, err := os.ReadFile(opts.FormatPatchPath)
	if err != nil {
		return "", "", fmt.Errorf("godev gem-export: read format.patch %s: %w", opts.FormatPatchPath, err)
	}
	if len(strings.TrimSpace(string(patchRaw))) == 0 {
		return "", "", errors.New("godev gem-export: format.patch is empty")
	}

	ts := opts.Timestamp.UTC()
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	stem := fmt.Sprintf("%s__%s__%s__%s", repo, ts.Format(gemTimestampLayout), shortSHA, slug)
	patchPath := filepath.Join(opts.OutDir, stem+".patch")
	metaPath := filepath.Join(opts.OutDir, stem+".meta.json")

	meta := GemMetadata{
		Version:      1,
		Repo:         repo,
		Branch:       branch,
		BaseSHA:      sha,
		PRTitle:      strings.TrimSpace(opts.PRTitle),
		PRBody:       strings.TrimSpace(opts.PRBody),
		CIPassed:     opts.CIPassed,
		CreatedAtUTC: ts,
		DispatchID:   strings.TrimSpace(opts.DispatchID),
		Origin:       strings.TrimSpace(opts.Origin),
	}
	metaBytes, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return "", "", err
	}
	// Write sidecar before `.patch` so any directory watcher sees complete metadata.
	if err := fsx.AtomicWrite(metaPath, append(metaBytes, '\n'), 0o644); err != nil {
		return "", "", err
	}
	if err := fsx.AtomicWrite(patchPath, patchRaw, 0o644); err != nil {
		_ = os.Remove(metaPath)
		return "", "", err
	}
	return patchPath, metaPath, nil
}

func formatGemBranchSlug(branch string) string {
	s := strings.TrimPrefix(strings.TrimSpace(branch), "refs/heads/")
	s = strings.ReplaceAll(s, "/", "-")
	s = rxGemUnsafeSlug.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-._")
	if s == "" {
		return "patch"
	}
	if len(s) > 100 {
		s = strings.TrimRight(s[:100], "-._")
	}
	return s
}

type gemPackManifest struct {
	Repos []struct {
		Name       string `json:"name"`
		BundleFile string `json:"bundle_file"`
		HeadSHA    string `json:"head_sha"`
	} `json:"repos"`
}

// ExtractBundleFromWorkspaceTar extracts `<repoName>.bundle` from a `gem-pack`
// rolling workspace archive (`cine-workspace.tar.gz`) atomically into destBundle
// and returns the repo's recorded HeadSHA (if present in `manifest.json`).
func ExtractBundleFromWorkspaceTar(tarGzPath, repoName, destBundle string) (string, error) {
	if strings.TrimSpace(tarGzPath) == "" || strings.TrimSpace(repoName) == "" {
		return "", errors.New("godev: workspace tar path and repo name are required")
	}
	f, err := os.Open(tarGzPath)
	if err != nil {
		return "", fmt.Errorf("godev: open workspace archive %s: %w", tarGzPath, err)
	}
	defer func() {
		_ = f.Close()
	}()
	gzr, err := gzip.NewReader(f)
	if err != nil {
		return "", fmt.Errorf("godev: gzip open %s: %w", tarGzPath, err)
	}
	defer func() {
		_ = gzr.Close()
	}()

	wantBundle := repoName + ".bundle"
	var (
		foundBundle bool
		manifestRaw []byte
	)
	tr := tar.NewReader(gzr)
	for {
		hdr, nextErr := tr.Next()
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			return "", fmt.Errorf("godev: read tar %s: %w", tarGzPath, nextErr)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		name := filepath.Base(hdr.Name)
		switch name {
		case "manifest.json":
			const maxManifestBytes = 4 << 20
			data, rErr := io.ReadAll(io.LimitReader(tr, maxManifestBytes+1))
			if rErr != nil {
				return "", fmt.Errorf("godev: read manifest.json from %s: %w", tarGzPath, rErr)
			}
			if len(data) > maxManifestBytes {
				return "", fmt.Errorf("godev: manifest.json in %s exceeds %d bytes", tarGzPath, maxManifestBytes)
			}
			manifestRaw = data
		case wantBundle:
			const maxBundleBytes = 512 << 20
			if err := os.MkdirAll(filepath.Dir(destBundle), 0o755); err != nil {
				return "", err
			}
			tmpFile, cErr := os.CreateTemp(filepath.Dir(destBundle), ".bundle-*.tmp")
			if cErr != nil {
				return "", cErr
			}
			tmpPath := tmpFile.Name()
			n, cpErr := io.Copy(tmpFile, io.LimitReader(tr, maxBundleBytes+1))
			closeErr := tmpFile.Close()
			if cpErr != nil {
				_ = os.Remove(tmpPath)
				return "", fmt.Errorf("godev: read %s from %s: %w", wantBundle, tarGzPath, cpErr)
			}
			if closeErr != nil {
				_ = os.Remove(tmpPath)
				return "", closeErr
			}
			if n > maxBundleBytes {
				_ = os.Remove(tmpPath)
				return "", fmt.Errorf("godev: %s in %s exceeds %d bytes", wantBundle, tarGzPath, maxBundleBytes)
			}
			if chErr := os.Chmod(tmpPath, 0o644); chErr != nil {
				_ = os.Remove(tmpPath)
				return "", chErr
			}
			if rnErr := os.Rename(tmpPath, destBundle); rnErr != nil {
				_ = os.Remove(tmpPath)
				return "", rnErr
			}
			foundBundle = true
		}
	}
	if !foundBundle {
		return "", fmt.Errorf("godev: %s not found in workspace archive %s", wantBundle, tarGzPath)
	}

	headSHA := ""
	if len(manifestRaw) > 0 {
		var m gemPackManifest
		if json.Unmarshal(manifestRaw, &m) == nil {
			for _, r := range m.Repos {
				if r.Name == repoName {
					headSHA = strings.TrimSpace(r.HeadSHA)
					break
				}
			}
		}
	}
	return headSHA, nil
}

// HistoryEntry records one completed worker run as a compact single-line TSV
// record in an append-only `history.log` (`O_APPEND`), matching `~/cine/.log/history.log`.
type HistoryEntry struct {
	Timestamp time.Time
	Repo      string
	IssueID   string
	Domain    string
	Mode      string
	Branch    string
	BaseSHA   string
	Status    string
	Artifact  string
}

// AppendHistoryLog appends one tab-separated line to logPath via `O_APPEND`.
func AppendHistoryLog(logPath string, entry HistoryEntry) error {
	if strings.TrimSpace(logPath) == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer func() {
		_ = f.Close()
	}()
	ts := entry.Timestamp.UTC()
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	clean := func(s string) string {
		s = strings.ReplaceAll(s, "\t", " ")
		s = strings.ReplaceAll(s, "\n", " ")
		s = strings.ReplaceAll(s, "\r", " ")
		return strings.TrimSpace(s)
	}
	sha := clean(entry.BaseSHA)
	if len(sha) > 7 {
		sha = sha[:7]
	}
	line := fmt.Sprintf("%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
		ts.Format(time.RFC3339),
		clean(entry.Repo),
		clean(entry.IssueID),
		clean(entry.Domain),
		clean(entry.Mode),
		clean(entry.Branch),
		sha,
		clean(entry.Status),
		clean(entry.Artifact),
	)
	_, err = io.WriteString(f, line)
	return err
}

// GemApplyOptions configures invoking `cine-tools`'s `gem-apply` binary after
// exporting a verified `.patch` + `.meta.json` package.
type GemApplyOptions struct {
	Bin        string // optional override; defaults to PATH `gem-apply` or `~/cine/.bin/gem-apply`
	OutDir     string // `--inbox` directory holding exported `.patch` + `.meta.json`
	ReposRoot  string // `--repos` parent directory containing `<repo>`
	RepoName   string // `--repo` filter
	LogPath    string // optional `--log` override for gem-apply's own history log
	NoPush     bool
	KeepPatch  bool
	Merge      bool
	Pack       bool
	SkipCI     bool
	RunCI      bool
	DryRun     bool
	TimeoutSec int
}

// ResolveGemApplyBin locates `gem-apply` via explicit override, `$PATH`, or `~/cine/.bin/gem-apply`.
func ResolveGemApplyBin(explicit string) string {
	if s := strings.TrimSpace(explicit); s != "" {
		return s
	}
	if found, err := exec.LookPath("gem-apply"); err == nil && found != "" {
		return found
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cand := filepath.Join(home, "cine", ".bin", "gem-apply")
		if st, stErr := os.Stat(cand); stErr == nil && !st.IsDir() {
			return cand
		}
	}
	return "gem-apply"
}

// RunGemApply applies, conditionally verifies, pushes, and optionally
// squash-merges exported worker patches. When opts.Bin is non-empty, it invokes
// that explicit binary (preserving hermetic test stub overrides); otherwise it
// executes cine-harness2go's native [v3drive.RunBatchApply] engine directly.
func RunGemApply(ctx context.Context, opts GemApplyOptions) (string, error) {
	if strings.TrimSpace(opts.Bin) == "" {
		home, _ := os.UserHomeDir()
		defaultGem := v3drive.DefaultGemRoot()
		inbox := strings.TrimSpace(opts.OutDir)
		if inbox == "" {
			inbox = strings.TrimSpace(os.Getenv("GEM_GIT_OUT_DIR"))
		}
		if inbox == "" {
			inbox = strings.TrimSpace(os.Getenv("GEM_GIT_DIR"))
		}
		if inbox == "" {
			inbox = filepath.Join(defaultGem, "git", "out")
		}
		reposRoot := strings.TrimSpace(opts.ReposRoot)
		if reposRoot == "" {
			reposRoot = v3drive.DefaultReposRoot()
		}
		logPath := strings.TrimSpace(opts.LogPath)
		if logPath == "" {
			logPath = strings.TrimSpace(os.Getenv("GEM_LOG_FILE"))
		}
		if logPath == "" && home != "" {
			logPath = filepath.Join(home, "cine", ".log", "history.log")
		}
		packOut := strings.TrimSpace(os.Getenv("GEM_PACK_OUT"))
		if packOut == "" {
			packOut = filepath.Join(defaultGem, "git", "in", "cine-workspace.tar.gz")
		}
		packSCIPOut := strings.TrimSpace(os.Getenv("GEM_SCIP_OUT"))
		if packSCIPOut == "" {
			if _, hasEnv := os.LookupEnv("GEM_SCIP_OUT"); !hasEnv {
				packSCIPOut = filepath.Join(defaultGem, "git", "in", "cine-scip.tar.xz")
			}
		}
		var packRepos []string
		if envRepos, hasEnv := os.LookupEnv("GEM_REPOS_LIST"); hasEnv {
			for _, p := range strings.Split(envRepos, ",") {
				if n := strings.TrimSpace(p); n != "" {
					packRepos = append(packRepos, n)
				}
			}
		} else {
			packRepos = v3drive.DefaultCineFamilyRepos()
		}
		graphSyncBin := strings.TrimSpace(os.Getenv("GEM_GRAPH_SYNC_BIN"))
		ciMode := v3drive.CIAuto
		if opts.SkipCI {
			ciMode = v3drive.CINever
		} else if opts.RunCI {
			ciMode = v3drive.CIAlways
		}

		timeout := time.Duration(opts.TimeoutSec) * time.Second
		if timeout <= 0 {
			timeout = 10 * time.Minute
		}
		tctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()

		_, hasPackOutEnv := os.LookupEnv("GEM_PACK_OUT")
		_, hasReposListEnv := os.LookupEnv("GEM_REPOS_LIST")
		packProfile := ""
		if !hasPackOutEnv && !hasReposListEnv {
			packProfile = "auto"
		}

		var buf bytes.Buffer
		_, err := v3drive.RunBatchApply(tctx, v3drive.BatchApplyOptions{
			InboxDir:       inbox,
			ReposRoot:      reposRoot,
			RepoFilter:     strings.TrimSpace(opts.RepoName),
			CIMode:         ciMode,
			HistoryLogPath: logPath,
			DryRun:         opts.DryRun,
			NoPush:         opts.NoPush,
			KeepPatch:      opts.KeepPatch,
			Merge:          opts.Merge,
			Pack:           opts.Pack,
			PackProfile:    packProfile,
			PackOut:        packOut,
			PackSCIPOut:    packSCIPOut,
			PackMaxBytes:   v3drive.DefaultMaxArchiveBytes,
			PackRepos:      packRepos,
			GraphSyncBin:   graphSyncBin,
			Out:            &buf,
		})
		combined := strings.TrimSpace(buf.String())
		if err != nil {
			return combined, fmt.Errorf("godev gem-apply: %w (%s)", err, combined)
		}
		return combined, nil
	}

	bin := ResolveGemApplyBin(opts.Bin)
	args := []string{}
	if opts.OutDir != "" {
		args = append(args, "--inbox", opts.OutDir)
	}
	if opts.ReposRoot != "" {
		args = append(args, "--repos", opts.ReposRoot)
	}
	if opts.RepoName != "" {
		args = append(args, "--repo", opts.RepoName)
	}
	if opts.LogPath != "" {
		args = append(args, "--log", opts.LogPath)
	}
	if opts.DryRun {
		args = append(args, "--dry-run")
	}
	if opts.NoPush {
		args = append(args, "--no-push")
	}
	if opts.KeepPatch {
		args = append(args, "--keep")
	}
	if opts.Merge {
		args = append(args, "--merge")
	}
	if opts.Pack {
		args = append(args, "--pack")
	}
	if opts.SkipCI {
		args = append(args, "--skip-ci")
	} else if opts.RunCI {
		args = append(args, "--run-ci")
	}

	timeout := time.Duration(opts.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	res, err := procx.Run(ctx, procx.Spec{
		Bin:     bin,
		Args:    args,
		Timeout: timeout,
	})
	combined := strings.TrimSpace(res.Stdout + "\n" + res.Stderr)
	if err != nil {
		return combined, fmt.Errorf("godev gem-apply: %w (%s)", err, combined)
	}
	if res.ExitCode != 0 {
		return combined, fmt.Errorf("godev gem-apply exited %d: %s", res.ExitCode, combined)
	}
	return combined, nil
}

// GemPackOptions configures invoking `cine-tools`'s `gem-pack` binary to build
// a full-family rolling `cine-workspace.tar.gz` bundle archive (and optional
// `cine-scip.tar.xz` SCIP index archive) for Google Drive / Gemini VM hydration.
type GemPackOptions struct {
	Bin         string // optional override; defaults to PATH `gem-pack` or `~/cine/.bin/gem-pack`
	ReposRoot   string // optional `--repos` parent directory (defaults to gem-pack's ~/cine)
	OutPath     string // optional `--out` path (defaults to ~/gdrive/gem/git/in/cine-workspace.tar.gz)
	ScipOutPath string // optional `--scip-out` path (e.g. ~/gdrive/gem/git/in/cine-scip.tar.xz)
	ReposList   string // optional `--repos-list` comma list (empty uses gem-pack canonical cine-family list)
	NoFetch     bool   // pass `--no-fetch` (offline/local pack without hitting origin)
	TimeoutSec  int
}

// ResolveGemPackBin locates `gem-pack` via explicit override, `$PATH`, or `~/cine/.bin/gem-pack`.
func ResolveGemPackBin(explicit string) string {
	if s := strings.TrimSpace(explicit); s != "" {
		return s
	}
	if found, err := exec.LookPath("gem-pack"); err == nil && found != "" {
		return found
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cand := filepath.Join(home, "cine", ".bin", "gem-pack")
		if st, stErr := os.Stat(cand); stErr == nil && !st.IsDir() {
			return cand
		}
	}
	return "gem-pack"
}

// RunGemPack syncs clean `main` checkouts, writes a rolling full-family
// `<repo>.bundle` + `manifest.json` tar.gz archive (and optional SCIP archive),
// and pushes versioned Workflow v3 scripts/docs to Google Drive. When opts.Bin
// is non-empty, it invokes that explicit binary (preserving hermetic test stub
// overrides); otherwise it runs cine-harness2go's native [v3drive.Pack] engine.
func RunGemPack(ctx context.Context, opts GemPackOptions) (string, error) {
	if strings.TrimSpace(opts.Bin) == "" {
		reposRoot := strings.TrimSpace(opts.ReposRoot)
		if reposRoot == "" {
			reposRoot = v3drive.DefaultReposRoot()
		}
		outPath := strings.TrimSpace(opts.OutPath)
		if outPath == "" {
			outPath = strings.TrimSpace(os.Getenv("GEM_PACK_OUT"))
		}
		if outPath == "" {
			outPath = filepath.Join(v3drive.DefaultGemRoot(), "git", "in", "cine-workspace.tar.gz")
		}
		scipOut := strings.TrimSpace(opts.ScipOutPath)
		if scipOut == "" {
			scipOut = strings.TrimSpace(os.Getenv("GEM_SCIP_OUT"))
		}
		var explicitRepos []string
		if strings.TrimSpace(opts.ReposList) != "" {
			for _, p := range strings.Split(opts.ReposList, ",") {
				if n := strings.TrimSpace(p); n != "" {
					explicitRepos = append(explicitRepos, n)
				}
			}
		} else if envRepos, hasEnv := os.LookupEnv("GEM_REPOS_LIST"); hasEnv {
			for _, p := range strings.Split(envRepos, ",") {
				if n := strings.TrimSpace(p); n != "" {
					explicitRepos = append(explicitRepos, n)
				}
			}
		} else {
			explicitRepos = v3drive.DefaultCineFamilyRepos()
		}
		timeout := time.Duration(opts.TimeoutSec) * time.Second
		if timeout <= 0 {
			timeout = 5 * time.Minute
		}
		tctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()

		var buf bytes.Buffer
		_, err := v3drive.Pack(tctx, v3drive.PackOptions{
			ReposRoot:       reposRoot,
			Repos:           explicitRepos,
			OutputPath:      outPath,
			SCIPOutputPath:  scipOut,
			MaxArchiveBytes: v3drive.DefaultMaxArchiveBytes,
			NoFetch:         opts.NoFetch,
			SyncAssets:      true,
			Out:             &buf,
		})
		combined := strings.TrimSpace(buf.String())
		if err != nil {
			return combined, fmt.Errorf("godev gem-pack: %w (%s)", err, combined)
		}
		return combined, nil
	}

	bin := ResolveGemPackBin(opts.Bin)
	var args []string
	if strings.TrimSpace(opts.ReposRoot) != "" {
		args = append(args, "--repos", strings.TrimSpace(opts.ReposRoot))
	}
	if strings.TrimSpace(opts.OutPath) != "" {
		args = append(args, "--out", strings.TrimSpace(opts.OutPath))
	}
	if strings.TrimSpace(opts.ScipOutPath) != "" {
		args = append(args, "--scip-out", strings.TrimSpace(opts.ScipOutPath))
	}
	if strings.TrimSpace(opts.ReposList) != "" {
		args = append(args, "--repos-list", strings.TrimSpace(opts.ReposList))
	}
	if opts.NoFetch {
		args = append(args, "--no-fetch")
	}

	timeout := time.Duration(opts.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	res, err := procx.Run(ctx, procx.Spec{
		Bin:     bin,
		Args:    args,
		Timeout: timeout,
	})
	combined := strings.TrimSpace(res.Stdout + "\n" + res.Stderr)
	if err != nil {
		return combined, fmt.Errorf("godev gem-pack: %w (%s)", err, combined)
	}
	if res.ExitCode != 0 {
		return combined, fmt.Errorf("godev gem-pack exited %d: %s", res.ExitCode, combined)
	}
	return combined, nil
}

// GraphSyncOptions configures invoking `cine-graph-sync` to rebuild the local
// unified SQLite SpannerCG code graph after `gem-pack` refreshes repos & SCIP.
type GraphSyncOptions struct {
	Bin        string // optional override; defaults to PATH `cine-graph-sync` or `~/cine/.bin/cine-graph-sync`
	ReposRoot  string // optional `--repos-dir` parent directory
	ScipTar    string // optional `--scip-tar` path to cine-scip.tar.xz
	ReposList  string // optional `--repos` comma-separated repo list
	GraphDir   string // optional `--graph-dir` local SQLite shadow workspace
	TimeoutSec int
}

// ResolveGraphSyncBin locates `cine-graph-sync` via explicit override, `$PATH`,
// or `~/cine/.bin/cine-graph-sync`.
func ResolveGraphSyncBin(explicit string) string {
	if s := strings.TrimSpace(explicit); s != "" {
		return s
	}
	if found, err := exec.LookPath("cine-graph-sync"); err == nil && found != "" {
		return found
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cand := filepath.Join(home, "cine", ".bin", "cine-graph-sync")
		if st, stErr := os.Stat(cand); stErr == nil && !st.IsDir() {
			return cand
		}
	}
	return "cine-graph-sync"
}

// RunGraphSync refreshes the local unified SQLite SpannerCG code graph using
// live repos and the freshly built SCIP archive. When opts.Bin is non-empty, it
// invokes that explicit script/binary; otherwise it executes cine-harness2go's
// embedded version-controlled [v3drive.RunGraphSync] script.
func RunGraphSync(ctx context.Context, opts GraphSyncOptions) (string, error) {
	if strings.TrimSpace(opts.Bin) == "" {
		var explicitRepos []string
		if strings.TrimSpace(opts.ReposList) != "" {
			for _, p := range strings.Split(opts.ReposList, ",") {
				if n := strings.TrimSpace(p); n != "" {
					explicitRepos = append(explicitRepos, n)
				}
			}
		}
		timeout := time.Duration(opts.TimeoutSec) * time.Second
		if timeout <= 0 {
			timeout = 3 * time.Minute
		}
		tctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()

		var buf bytes.Buffer
		err := v3drive.RunGraphSync(tctx, v3drive.GraphSyncOptions{
			ReposRoot: strings.TrimSpace(opts.ReposRoot),
			SCIPTar:   strings.TrimSpace(opts.ScipTar),
			Repos:     explicitRepos,
			GraphDir:  strings.TrimSpace(opts.GraphDir),
			Out:       &buf,
		})
		combined := strings.TrimSpace(buf.String())
		if err != nil {
			return combined, fmt.Errorf("godev cine-graph-sync: %w (%s)", err, combined)
		}
		return combined, nil
	}

	bin := ResolveGraphSyncBin(opts.Bin)
	var args []string
	if strings.TrimSpace(opts.ReposRoot) != "" {
		args = append(args, "--repos-dir", strings.TrimSpace(opts.ReposRoot))
	}
	if strings.TrimSpace(opts.ScipTar) != "" {
		args = append(args, "--scip-tar", strings.TrimSpace(opts.ScipTar))
	}
	if strings.TrimSpace(opts.ReposList) != "" {
		args = append(args, "--repos", strings.TrimSpace(opts.ReposList))
	}
	if strings.TrimSpace(opts.GraphDir) != "" {
		args = append(args, "--graph-dir", strings.TrimSpace(opts.GraphDir))
	}

	timeout := time.Duration(opts.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 3 * time.Minute
	}
	res, err := procx.Run(ctx, procx.Spec{
		Bin:     bin,
		Args:    args,
		Timeout: timeout,
	})
	combined := strings.TrimSpace(res.Stdout + "\n" + res.Stderr)
	if err != nil {
		return combined, fmt.Errorf("godev cine-graph-sync: %w (%s)", err, combined)
	}
	if res.ExitCode != 0 {
		return combined, fmt.Errorf("godev cine-graph-sync exited %d: %s", res.ExitCode, combined)
	}
	return combined, nil
}
