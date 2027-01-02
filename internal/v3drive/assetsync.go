package v3drive

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/fsx"
)

//go:embed all:assets
var embeddedAssets embed.FS

// SyncReceiptRelPath is the relative path under `GemRoot` (`~/gdrive/gem/`)
// where [SyncAssets] records the last pushed commit, timestamp, and per-asset
// SHA-256 digests.
const SyncReceiptRelPath = "git/.v3-sync-manifest.json"

// SyncManifestSchema describes `internal/v3drive/assets/sync-manifest.json`.
type SyncManifestSchema struct {
	SchemaVersion         int            `json:"schema_version"`
	ManagedBy             string         `json:"managed_by"`
	Assets                []ManagedAsset `json:"assets"`
	LegacyQuarantineGlobs []string       `json:"legacy_quarantine_globs,omitempty"`
}

// ManagedAsset maps one Git-versioned Workflow v3 file to its Google Drive target.
type ManagedAsset struct {
	ID          string `json:"id"`
	Source      string `json:"source"`
	GDriveRel   string `json:"gdrive_rel"`
	Mode        string `json:"mode"`
	Description string `json:"description,omitempty"`
}

// ParsedMode returns the octal permission bits configured on [ManagedAsset] (default 0644).
func (a ManagedAsset) ParsedMode() os.FileMode {
	raw := strings.TrimSpace(a.Mode)
	if raw == "" {
		return 0o644
	}
	v, err := strconv.ParseUint(raw, 8, 32)
	if err != nil || v == 0 {
		return 0o644
	}
	return os.FileMode(v)
}

// SyncReceipt is written atomically to `<GemRoot>/git/.v3-sync-manifest.json`
// after [SyncAssets] updates Google Drive.
type SyncReceipt struct {
	SchemaVersion int               `json:"schema_version"`
	ManagedBy     string            `json:"managed_by"`
	SourceCommit  string            `json:"source_commit,omitempty"`
	SyncedAtUTC   string            `json:"synced_at_utc"`
	Files         []SyncedAssetFile `json:"files"`
	VMBinary      *SyncedVMBinary   `json:"vm_binary,omitempty"`
	ArchivedFiles []string          `json:"archived_files,omitempty"`
}

// SyncedAssetFile records one pushed asset's checksum and size on Google Drive.
type SyncedAssetFile struct {
	ID        string `json:"id"`
	Source    string `json:"source"`
	GDriveRel string `json:"gdrive_rel"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
}

// AssetSyncOptions configures [SyncAssets] (`h2go gdrive sync`).
type AssetSyncOptions struct {
	GemRoot          string // Target Google Drive `gem` directory (default ~/gdrive/gem)
	SourceRepoRoot   string // Optional live cine-harness2go checkout root (falls back to embedded assets)
	PublishVMBinary  bool   // When true, build & publish static linux/amd64 git/in/h2go-linux-amd64.xz (<= 10 MB)
	ForceVMBinary    bool   // Force rebuilding git/in/h2go-linux-amd64.xz even if HEAD commit & SHA match receipt
	VMBinaryMaxBytes int64  // Optional byte cap override for h2go-linux-amd64.xz (defaults to DefaultMaxArchiveBytes)
	VMBinaryBuilder  func(ctx context.Context, sourceRepoRoot, outBinPath string) error
	ArchiveLegacy    bool      // Non-destructively move legacy unversioned clutter into <GemRoot>/_archive/<YYYYMMDD>/
	DryRun           bool      // Report actions without writing or moving files on Google Drive
	Now              time.Time // Optional clock override for deterministic tests
	Out              io.Writer
}

// AssetSyncAction records the sync action taken for a single [ManagedAsset].
type AssetSyncAction struct {
	ID        string `json:"id"`
	GDriveRel string `json:"gdrive_rel"`
	DestPath  string `json:"dest_path"`
	Status    string `json:"status"` // "created" | "updated" | "unchanged"
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
}

// AssetSyncResult summarizes a [SyncAssets] execution.
type AssetSyncResult struct {
	GemRoot       string                 `json:"gem_root"`
	SourceMode    string                 `json:"source_mode"` // "repo" | "embedded"
	SourceCommit  string                 `json:"source_commit,omitempty"`
	DryRun        bool                   `json:"dry_run"`
	Created       int                    `json:"created"`
	Updated       int                    `json:"updated"`
	Unchanged     int                    `json:"unchanged"`
	Actions       []AssetSyncAction      `json:"actions"`
	VMBinary      *PublishVMBinaryResult `json:"vm_binary,omitempty"`
	ArchiveDir    string                 `json:"archive_dir,omitempty"`
	ArchivedFiles []string               `json:"archived_files,omitempty"`
	ReceiptPath   string                 `json:"receipt_path,omitempty"`
}

// LoadSyncManifest loads and validates the declarative Workflow v3 sync manifest
// from `sourceRepoRoot` when present on disk, falling back to the embedded copy
// compiled into `h2go`.
func LoadSyncManifest(sourceRepoRoot string) (SyncManifestSchema, string, error) {
	var raw []byte
	mode := "embedded"
	if root := strings.TrimSpace(sourceRepoRoot); root != "" {
		cand := filepath.Join(root, "internal", "v3drive", "assets", "sync-manifest.json")
		if diskRaw, err := os.ReadFile(cand); err == nil {
			raw = diskRaw
			mode = "repo"
		}
	}
	if len(raw) == 0 {
		var err error
		raw, err = embeddedAssets.ReadFile("assets/sync-manifest.json")
		if err != nil {
			return SyncManifestSchema{}, "", fmt.Errorf("read embedded sync-manifest.json: %w", err)
		}
	}

	var m SyncManifestSchema
	if err := json.Unmarshal(raw, &m); err != nil {
		return SyncManifestSchema{}, "", fmt.Errorf("decode sync-manifest.json: %w", err)
	}
	if m.SchemaVersion != 1 {
		return SyncManifestSchema{}, "", fmt.Errorf("unsupported sync-manifest schema_version %d (want 1)", m.SchemaVersion)
	}
	if len(m.Assets) == 0 {
		return SyncManifestSchema{}, "", errors.New("sync-manifest.json defines zero assets")
	}
	seenDest := make(map[string]string, len(m.Assets))
	for _, a := range m.Assets {
		if strings.TrimSpace(a.ID) == "" || strings.TrimSpace(a.Source) == "" || strings.TrimSpace(a.GDriveRel) == "" {
			return SyncManifestSchema{}, "", fmt.Errorf("invalid asset entry %+v", a)
		}
		cleanRel, err := sanitizeRelPath(a.GDriveRel)
		if err != nil {
			return SyncManifestSchema{}, "", fmt.Errorf("asset %s gdrive_rel: %w", a.ID, err)
		}
		if prev, dup := seenDest[cleanRel]; dup {
			return SyncManifestSchema{}, "", fmt.Errorf("duplicate gdrive_rel %q on assets %s and %s", cleanRel, prev, a.ID)
		}
		seenDest[cleanRel] = a.ID
	}
	return m, mode, nil
}

func readAssetBytes(sourceRepoRoot, assetSource string) ([]byte, error) {
	cleanSrc, err := sanitizeRelPath(assetSource)
	if err != nil {
		return nil, err
	}
	if root := strings.TrimSpace(sourceRepoRoot); root != "" {
		// For assets/docs/* canonical files, prefer top-level docs/v3/<basename> if edited directly in a working tree,
		// otherwise read internal/v3drive/<cleanSrc> — verifying EvalSymlinks confinement inside sourceRepoRoot.
		if strings.HasPrefix(cleanSrc, "assets/docs/") {
			topDoc := filepath.Join(root, "docs", "v3", filepath.Base(cleanSrc))
			if raw, rErr := readConfinedRegularFile(root, topDoc); rErr == nil {
				return normalizeLF(raw), nil
			}
		}
		diskPath := filepath.Join(root, "internal", "v3drive", filepath.FromSlash(cleanSrc))
		if raw, rErr := readConfinedRegularFile(root, diskPath); rErr == nil {
			return normalizeLF(raw), nil
		}
	}
	raw, err := embeddedAssets.ReadFile(cleanSrc)
	if err != nil {
		return nil, fmt.Errorf("read embedded asset %q: %w", cleanSrc, err)
	}
	return normalizeLF(raw), nil
}

// readConfinedRegularFile reads candidatePath only if it is a regular non-symlink
// file whose resolved parent directory remains confined within rootDir.
func readConfinedRegularFile(rootDir, candidatePath string) ([]byte, error) {
	info, err := os.Lstat(candidatePath)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("refusing non-regular file %q", candidatePath)
	}
	if err := ensureParentConfined(rootDir, candidatePath); err != nil {
		return nil, err
	}
	return os.ReadFile(candidatePath)
}

// ensureParentConfined verifies that no existing ancestor directory of targetPath
// resolves via symlink outside rootDir.
func ensureParentConfined(rootDir, targetPath string) error {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return err
	}
	realRoot := absRoot
	if evalRoot, eErr := filepath.EvalSymlinks(absRoot); eErr == nil {
		realRoot = evalRoot
	}
	absTarget, err := filepath.Abs(targetPath)
	if err != nil {
		return err
	}
	cur := filepath.Dir(absTarget)
	for {
		if _, sErr := os.Lstat(cur); sErr == nil {
			realCur, eErr := filepath.EvalSymlinks(cur)
			if eErr != nil {
				return fmt.Errorf("resolve parent %q: %w", cur, eErr)
			}
			rel, rErr := filepath.Rel(realRoot, realCur)
			if rErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return fmt.Errorf("path %q escapes root %q via symlink (%q)", targetPath, rootDir, realCur)
			}
			return nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return nil
}

func regularFileSHA256(rootDir, targetPath string) (digest string, size int64, isSymlink bool, err error) {
	if cErr := ensureParentConfined(rootDir, targetPath); cErr != nil {
		return "", 0, false, cErr
	}
	info, sErr := os.Lstat(targetPath)
	if sErr != nil {
		return "", 0, false, sErr
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", 0, true, nil
	}
	if !info.Mode().IsRegular() {
		return "", 0, false, fmt.Errorf("destination %q is not a regular file", targetPath)
	}
	d, n, hErr := fileSHA256(targetPath)
	return d, n, false, hErr
}

// ReadEmbeddedGraphSyncScript returns the LF-normalized `cine-graph-sync.sh`
// script from `sourceRepoRoot` (if non-empty and present) or embedded assets.
func ReadEmbeddedGraphSyncScript(sourceRepoRoot string) ([]byte, error) {
	return readAssetBytes(sourceRepoRoot, "assets/gram/cine-graph-sync.sh")
}

func sanitizeRelPath(rel string) (string, error) {
	trimmed := strings.TrimSpace(filepath.ToSlash(rel))
	if trimmed == "" || strings.HasPrefix(trimmed, "/") {
		return "", fmt.Errorf("path %q must be non-empty relative", rel)
	}
	cleaned := path.Clean(trimmed)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("path %q escapes root", rel)
	}
	return cleaned, nil
}

// SyncAssets compares all version-controlled Workflow v3 scripts, skills, and
// Markdown docs against `opts.GemRoot` (`~/gdrive/gem/`), atomically pushes any
// missing or modified files (LF-normalized), optionally quarantines retired
// legacy files into `_archive/<YYYYMMDD>/`, and writes `.v3-sync-manifest.json`.
func SyncAssets(ctx context.Context, opts AssetSyncOptions) (AssetSyncResult, error) {
	gemRoot := strings.TrimSpace(opts.GemRoot)
	if gemRoot == "" {
		gemRoot = DefaultGemRoot()
	}
	out := opts.Out
	if out == nil {
		out = io.Discard
	}
	now := opts.Now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}

	manifest, mode, err := LoadSyncManifest(opts.SourceRepoRoot)
	if err != nil {
		return AssetSyncResult{}, err
	}

	sourceCommit := ""
	if strings.TrimSpace(opts.SourceRepoRoot) != "" {
		if sha, gErr := runGit(ctx, opts.SourceRepoRoot, "rev-parse", "--short=7", "HEAD"); gErr == nil {
			sourceCommit = strings.TrimSpace(sha)
		}
	}

	res := AssetSyncResult{
		GemRoot:      gemRoot,
		SourceMode:   mode,
		SourceCommit: sourceCommit,
		DryRun:       opts.DryRun,
		Actions:      make([]AssetSyncAction, 0, len(manifest.Assets)),
	}

	if !opts.DryRun {
		for _, sub := range []string{"git/in", "git/out", "git/state", "docs"} {
			if mkErr := os.MkdirAll(filepath.Join(gemRoot, filepath.FromSlash(sub)), 0o755); mkErr != nil {
				return res, fmt.Errorf("ensure %s/%s: %w", gemRoot, sub, mkErr)
			}
		}
	}

	receiptFiles := make([]SyncedAssetFile, 0, len(manifest.Assets))

	for _, asset := range manifest.Assets {
		cleanRel, _ := sanitizeRelPath(asset.GDriveRel)
		wantBytes, rErr := readAssetBytes(opts.SourceRepoRoot, asset.Source)
		if rErr != nil {
			return res, fmt.Errorf("load asset %s (%s): %w", asset.ID, asset.Source, rErr)
		}
		wantSHA := sha256HexBytes(wantBytes)
		destPath := filepath.Join(gemRoot, filepath.FromSlash(cleanRel))
		if cErr := ensureParentConfined(gemRoot, destPath); cErr != nil {
			return res, fmt.Errorf("asset %s confinement check failed: %w", asset.ID, cErr)
		}

		status := "created"
		if gotSHA, _, isSym, fErr := regularFileSHA256(gemRoot, destPath); fErr == nil {
			if isSym || gotSHA != wantSHA {
				status = "updated"
			} else {
				status = "unchanged"
			}
		} else if !errors.Is(fErr, os.ErrNotExist) {
			return res, fmt.Errorf("inspect destination %s: %w", destPath, fErr)
		}

		switch status {
		case "created":
			res.Created++
		case "updated":
			res.Updated++
		default:
			res.Unchanged++
		}

		if status != "unchanged" && !opts.DryRun {
			if wErr := fsx.AtomicWrite(destPath, wantBytes, asset.ParsedMode()); wErr != nil {
				return res, fmt.Errorf("sync asset %s -> %s: %w", asset.ID, destPath, wErr)
			}
		}
		if status != "unchanged" || opts.DryRun {
			prefix := "[gdrive-sync]"
			if opts.DryRun {
				prefix = "[gdrive-sync dry-run]"
			}
			if status != "unchanged" {
				_, _ = fmt.Fprintf(out, "%s %-9s %s -> %s (sha256=%s)\n",
					prefix, status, asset.Source, destPath, wantSHA[:12])
			}
		}

		res.Actions = append(res.Actions, AssetSyncAction{
			ID:        asset.ID,
			GDriveRel: cleanRel,
			DestPath:  destPath,
			Status:    status,
			SHA256:    wantSHA,
			SizeBytes: int64(len(wantBytes)),
		})
		receiptFiles = append(receiptFiles, SyncedAssetFile{
			ID:        asset.ID,
			Source:    asset.Source,
			GDriveRel: cleanRel,
			SHA256:    wantSHA,
			SizeBytes: int64(len(wantBytes)),
		})
	}

	if opts.ArchiveLegacy {
		matches, mErr := findLegacyClutter(gemRoot, manifest.LegacyQuarantineGlobs)
		if mErr != nil {
			return res, mErr
		}
		if len(matches) > 0 {
			archiveRoot := filepath.Join(gemRoot, "_archive", now.Format("20060102"))
			res.ArchiveDir = archiveRoot
			for _, rel := range matches {
				srcPath := filepath.Join(gemRoot, filepath.FromSlash(rel))
				dstPath := filepath.Join(archiveRoot, filepath.FromSlash(rel))
				if cErr := ensureParentConfined(gemRoot, srcPath); cErr != nil {
					return res, fmt.Errorf("legacy quarantine confinement check failed for %s: %w", rel, cErr)
				}
				if cErr := ensureParentConfined(gemRoot, dstPath); cErr != nil {
					return res, fmt.Errorf("archive destination confinement check failed for %s: %w", rel, cErr)
				}
				if !opts.DryRun {
					if mkErr := os.MkdirAll(filepath.Dir(dstPath), 0o755); mkErr != nil {
						return res, fmt.Errorf("create archive dir for %s: %w", rel, mkErr)
					}
					if rnErr := os.Rename(srcPath, dstPath); rnErr != nil {
						return res, fmt.Errorf("quarantine legacy file %s -> %s: %w", srcPath, dstPath, rnErr)
					}
				}
				res.ArchivedFiles = append(res.ArchivedFiles, rel)
				prefix := "[gdrive-archive]"
				if opts.DryRun {
					prefix = "[gdrive-archive dry-run]"
				}
				_, _ = fmt.Fprintf(out, "%s %s -> %s\n", prefix, srcPath, dstPath)
			}
		}
	}

	var syncedVMBin *SyncedVMBinary
	if opts.PublishVMBinary || opts.VMBinaryBuilder != nil {
		vmRes, vmErr := PublishVMBinary(ctx, PublishVMBinaryOptions{
			GemRoot:         gemRoot,
			SourceRepoRoot:  opts.SourceRepoRoot,
			MaxArchiveBytes: opts.VMBinaryMaxBytes,
			Force:           opts.ForceVMBinary,
			DryRun:          opts.DryRun,
			Out:             out,
			BuildFunc:       opts.VMBinaryBuilder,
		})
		if vmErr != nil {
			return res, fmt.Errorf("publish vm binary: %w", vmErr)
		}
		if vmRes.Status != "skipped" {
			res.VMBinary = &vmRes
			if vmRes.SHA256 != "" {
				syncedVMBin = &SyncedVMBinary{
					GDriveRel:    vmRes.GDriveRel,
					SourceCommit: vmRes.SourceCommit,
					SHA256:       vmRes.SHA256,
					SizeBytes:    vmRes.SizeBytes,
				}
			}
		}
	}
	if syncedVMBin == nil {
		syncedVMBin = readPrevVMBinaryReceipt(gemRoot)
	}

	receiptPath := filepath.Join(gemRoot, filepath.FromSlash(SyncReceiptRelPath))
	res.ReceiptPath = receiptPath
	if !opts.DryRun {
		rec := SyncReceipt{
			SchemaVersion: 1,
			ManagedBy:     manifest.ManagedBy,
			SourceCommit:  sourceCommit,
			SyncedAtUTC:   now.Format(time.RFC3339),
			Files:         receiptFiles,
			VMBinary:      syncedVMBin,
			ArchivedFiles: res.ArchivedFiles,
		}
		recBytes, mErr := json.MarshalIndent(rec, "", "  ")
		if mErr != nil {
			return res, mErr
		}
		if wErr := fsx.AtomicWrite(receiptPath, append(recBytes, '\n'), 0o644); wErr != nil {
			return res, fmt.Errorf("write sync receipt %s: %w", receiptPath, wErr)
		}
	}

	return res, nil
}

func findLegacyClutter(gemRoot string, globs []string) ([]string, error) {
	seen := make(map[string]bool)
	for _, pat := range globs {
		cleanPat, err := sanitizeRelPath(pat)
		if err != nil {
			return nil, fmt.Errorf("invalid legacy_quarantine_glob %q: %w", pat, err)
		}
		fullPat := filepath.Join(gemRoot, filepath.FromSlash(cleanPat))
		hits, gErr := filepath.Glob(fullPat)
		if gErr != nil {
			return nil, fmt.Errorf("glob %q: %w", fullPat, gErr)
		}
		for _, h := range hits {
			st, sErr := os.Lstat(h)
			if sErr != nil || st.IsDir() {
				continue
			}
			rel, rErr := filepath.Rel(gemRoot, h)
			if rErr != nil {
				continue
			}
			relSlash := filepath.ToSlash(rel)
			if strings.HasPrefix(relSlash, "_archive/") || strings.HasPrefix(relSlash, "../") {
				continue
			}
			seen[relSlash] = true
		}
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out, nil
}

// ReadEmbeddedGemVMBootScript returns the LF-normalized `spannercg-omni-boot-gemvm.sh`
// bootstrap script from sourceRepoRoot when present on disk, falling back to the
// embedded copy compiled into `h2go`.
func ReadEmbeddedGemVMBootScript(sourceRepoRoot string) ([]byte, error) {
	return readAssetBytes(sourceRepoRoot, "assets/gemvm/spannercg-omni-boot-gemvm.sh")
}

// GraphSyncOptions configures [RunGraphSync] (`cine-graph-sync` / `h2go gdrive graph-sync`).
type GraphSyncOptions struct {
	Bin            string // optional external script/binary override; empty executes embedded cine-graph-sync.sh
	SourceRepoRoot string // optional cine-harness2go repo root override when using embedded script
	ReposRoot      string
	BundleTar      string
	SCIPTar        string
	NoSCIP         bool
	Repos          []string
	GraphDir       string
	Refresh        bool
	Out            io.Writer
}

// RunGraphSync refreshes the unified 7-repo SCIP-overlaid local SQLite SpannerCG
// code graph (`~/.local/share/cine-graph-all`) using the version-controlled
// `cine-graph-sync.sh` asset (or an explicit `opts.Bin` override).
func RunGraphSync(ctx context.Context, opts GraphSyncOptions) error {
	out := opts.Out
	if out == nil {
		out = io.Discard
	}
	var args []string
	if strings.TrimSpace(opts.ReposRoot) != "" {
		args = append(args, "--repos-dir", strings.TrimSpace(opts.ReposRoot))
	}
	if strings.TrimSpace(opts.BundleTar) != "" {
		args = append(args, "--bundle", strings.TrimSpace(opts.BundleTar))
	}
	if strings.TrimSpace(opts.SCIPTar) != "" {
		args = append(args, "--scip-tar", strings.TrimSpace(opts.SCIPTar))
	}
	if opts.NoSCIP {
		args = append(args, "--no-scip")
	}
	if len(opts.Repos) > 0 {
		args = append(args, "--repos", strings.Join(opts.Repos, ","))
	}
	if strings.TrimSpace(opts.GraphDir) != "" {
		args = append(args, "--graph-dir", strings.TrimSpace(opts.GraphDir))
	}
	if opts.Refresh {
		args = append(args, "--refresh")
	}

	if explicit := strings.TrimSpace(opts.Bin); explicit != "" {
		cmd := exec.CommandContext(ctx, explicit, args...)
		cmd.Stdout = out
		cmd.Stderr = out
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("cine-graph-sync (%s): %w", explicit, err)
		}
		return nil
	}

	scriptBytes, err := ReadEmbeddedGraphSyncScript(opts.SourceRepoRoot)
	if err != nil {
		return err
	}
	tmpFile, err := os.CreateTemp("", "cine-graph-sync-*.sh")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if _, err := tmpFile.Write(scriptBytes); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Chmod(0o755); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}

	cmdArgs := append([]string{tmpPath}, args...)
	cmd := exec.CommandContext(ctx, "bash", cmdArgs...)
	cmd.Stdout = out
	cmd.Stderr = out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("cine-graph-sync: %w", err)
	}
	return nil
}

// DriveStatusOptions configures [InspectStatus] (`h2go gdrive status` and
// `cine-mcp` `gdrive.status`).
type DriveStatusOptions struct {
	GemRoot        string
	ReposRoot      string
	SourceRepoRoot string
	MaxArchiveCap  int64
}

// AssetDriftEntry reports the live sync status of one managed Workflow v3 asset.
type AssetDriftEntry struct {
	ID         string `json:"id"`
	Source     string `json:"source"`
	GDriveRel  string `json:"gdrive_rel"`
	DestPath   string `json:"dest_path"`
	State      string `json:"state"` // "in_sync" | "drifted" | "missing"
	WantSHA256 string `json:"want_sha256"`
	GotSHA256  string `json:"got_sha256,omitempty"`
	SizeBytes  int64  `json:"size_bytes,omitempty"`
}

// ArchiveStatus summarizes one inbound rolling archive (`cine-workspace.tar.gz` or `cine-scip.tar.xz`).
type ArchiveStatus struct {
	Path         string   `json:"path"`
	Exists       bool     `json:"exists"`
	SizeBytes    int64    `json:"size_bytes"`
	MaxCapBytes  int64    `json:"max_cap_bytes"`
	WithinCap    bool     `json:"within_cap"`
	ModifiedUTC  string   `json:"modified_utc,omitempty"`
	GeneratedUTC string   `json:"generated_utc,omitempty"`
	RepoCount    int      `json:"repo_count,omitempty"`
	StaleRepos   []string `json:"stale_repos,omitempty"`
}

// DriveStatusReport captures the complete health and drift state of `~/gdrive/gem/`.
type DriveStatusReport struct {
	GemRoot          string            `json:"gem_root"`
	MountAccessible  bool              `json:"mount_accessible"`
	AllAssetsInSync  bool              `json:"all_assets_in_sync"`
	InSyncCount      int               `json:"in_sync_count"`
	DriftedCount     int               `json:"drifted_count"`
	MissingCount     int               `json:"missing_count"`
	Assets           []AssetDriftEntry `json:"assets"`
	WorkspaceArchive ArchiveStatus     `json:"workspace_archive"`
	SCIPArchive      ArchiveStatus     `json:"scip_archive"`
	VMBinaryArchive  ArchiveStatus     `json:"vm_binary_archive"`
	PendingBriefs    []string          `json:"pending_briefs"`
	PendingPatches   []string          `json:"pending_patches"`
	LatestDBBackup   string            `json:"latest_db_backup,omitempty"`
	LatestDBBytes    int64             `json:"latest_db_bytes,omitempty"`
	LegacyClutter    []string          `json:"legacy_clutter,omitempty"`
	LastSyncCommit   string            `json:"last_sync_commit,omitempty"`
	LastSyncedAtUTC  string            `json:"last_synced_at_utc,omitempty"`
}

// InspectStatus audits `opts.GemRoot` (`~/gdrive/gem/`) against `cine-harness2go`'s
// versioned Workflow v3 manifest, archive caps, local repo HEAD SHAs, pending
// briefs/outbox patches, and legacy clutter without modifying any file.
func InspectStatus(ctx context.Context, opts DriveStatusOptions) (DriveStatusReport, error) {
	gemRoot := strings.TrimSpace(opts.GemRoot)
	if gemRoot == "" {
		gemRoot = DefaultGemRoot()
	}
	maxCap := opts.MaxArchiveCap
	if maxCap <= 0 {
		maxCap = DefaultMaxArchiveBytes
	}
	manifest, _, err := LoadSyncManifest(opts.SourceRepoRoot)
	if err != nil {
		return DriveStatusReport{}, err
	}

	rep := DriveStatusReport{
		GemRoot:        gemRoot,
		Assets:         make([]AssetDriftEntry, 0, len(manifest.Assets)),
		PendingBriefs:  []string{},
		PendingPatches: []string{},
	}
	if st, sErr := os.Stat(gemRoot); sErr == nil && st.IsDir() {
		rep.MountAccessible = true
	}

	for _, asset := range manifest.Assets {
		cleanRel, _ := sanitizeRelPath(asset.GDriveRel)
		wantBytes, rErr := readAssetBytes(opts.SourceRepoRoot, asset.Source)
		if rErr != nil {
			return rep, rErr
		}
		wantSHA := sha256HexBytes(wantBytes)
		destPath := filepath.Join(gemRoot, filepath.FromSlash(cleanRel))

		entry := AssetDriftEntry{
			ID:         asset.ID,
			Source:     asset.Source,
			GDriveRel:  cleanRel,
			DestPath:   destPath,
			WantSHA256: wantSHA,
		}
		if gotSHA, sz, isSym, fErr := regularFileSHA256(gemRoot, destPath); fErr == nil {
			if isSym {
				entry.State = "drifted"
				rep.DriftedCount++
			} else {
				entry.GotSHA256 = gotSHA
				entry.SizeBytes = sz
				if gotSHA == wantSHA {
					entry.State = "in_sync"
					rep.InSyncCount++
				} else {
					entry.State = "drifted"
					rep.DriftedCount++
				}
			}
		} else if errors.Is(fErr, os.ErrNotExist) {
			entry.State = "missing"
			rep.MissingCount++
		} else {
			return rep, fErr
		}
		rep.Assets = append(rep.Assets, entry)
	}
	rep.AllAssetsInSync = rep.DriftedCount == 0 && rep.MissingCount == 0

	if recRaw, rErr := os.ReadFile(filepath.Join(gemRoot, filepath.FromSlash(SyncReceiptRelPath))); rErr == nil {
		var rec SyncReceipt
		if json.Unmarshal(recRaw, &rec) == nil {
			rep.LastSyncCommit = rec.SourceCommit
			rep.LastSyncedAtUTC = rec.SyncedAtUTC
		}
	}

	wsPath := filepath.Join(gemRoot, "git", "in", "cine-workspace.tar.gz")
	rep.WorkspaceArchive = inspectArchive(ctx, wsPath, maxCap, opts.ReposRoot, true)

	scipPath := filepath.Join(gemRoot, "git", "in", "cine-scip.tar.xz")
	rep.SCIPArchive = inspectArchive(ctx, scipPath, maxCap, "", false)

	vmBinPath := filepath.Join(gemRoot, filepath.FromSlash(VMBinaryRelPath))
	rep.VMBinaryArchive = inspectArchive(ctx, vmBinPath, maxCap, "", false)

	if inEntries, iErr := os.ReadDir(filepath.Join(gemRoot, "git", "in")); iErr == nil {
		for _, e := range inEntries {
			if !e.IsDir() && strings.HasPrefix(e.Name(), "vm-") && strings.HasSuffix(e.Name(), ".md") {
				rep.PendingBriefs = append(rep.PendingBriefs, e.Name())
			}
		}
		sort.Strings(rep.PendingBriefs)
	}

	if pkgs, pErr := ScanDir(filepath.Join(gemRoot, "git", "out"), ""); pErr == nil {
		for _, p := range pkgs {
			rep.PendingPatches = append(rep.PendingPatches, p.Filename)
		}
	} else if outEntries, oErr := os.ReadDir(filepath.Join(gemRoot, "git", "out")); oErr == nil {
		for _, e := range outEntries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), PatchExt) {
				rep.PendingPatches = append(rep.PendingPatches, e.Name())
			}
		}
		sort.Strings(rep.PendingPatches)
	}

	latestDB := filepath.Join(gemRoot, "git", "state", "h2go-latest.db")
	if st, sErr := os.Stat(latestDB); sErr == nil && !st.IsDir() {
		rep.LatestDBBackup = latestDB
		rep.LatestDBBytes = st.Size()
	} else {
		legacyDB := filepath.Join(gemRoot, "git", "state", "charness-latest.db")
		if lst, lErr := os.Stat(legacyDB); lErr == nil && !lst.IsDir() {
			rep.LatestDBBackup = legacyDB
			rep.LatestDBBytes = lst.Size()
		}
	}

	if rep.MountAccessible {
		if clutter, cErr := findLegacyClutter(gemRoot, manifest.LegacyQuarantineGlobs); cErr == nil {
			rep.LegacyClutter = clutter
		}
	}

	return rep, nil
}

func inspectArchive(ctx context.Context, archivePath string, maxCap int64, reposRoot string, parseWorkspaceManifest bool) ArchiveStatus {
	st := ArchiveStatus{
		Path:        archivePath,
		MaxCapBytes: maxCap,
	}
	info, err := os.Stat(archivePath)
	if err != nil || info.IsDir() {
		return st
	}
	st.Exists = true
	st.SizeBytes = info.Size()
	st.WithinCap = info.Size() <= maxCap
	st.ModifiedUTC = info.ModTime().UTC().Format(time.RFC3339)

	if parseWorkspaceManifest {
		if m, mErr := readWorkspaceManifestFromTarGz(archivePath); mErr == nil {
			st.RepoCount = len(m.Repos)
			if !m.GeneratedUTC.IsZero() {
				st.GeneratedUTC = m.GeneratedUTC.UTC().Format(time.RFC3339)
			}
			if strings.TrimSpace(reposRoot) != "" {
				for _, r := range m.Repos {
					localRepo := filepath.Join(reposRoot, r.Name)
					if head, hErr := resolveHeadSHA(ctx, localRepo); hErr == nil && head != "" && r.HeadSHA != "" && !strings.EqualFold(head, r.HeadSHA) {
						st.StaleRepos = append(st.StaleRepos, fmt.Sprintf("%s(tar=%s,local=%s)", r.Name, shortSHA(r.HeadSHA), shortSHA(head)))
					}
				}
			}
		}
	}
	return st
}

func readWorkspaceManifestFromTarGz(tarPath string) (Manifest, error) {
	f, err := os.Open(tarPath)
	if err != nil {
		return Manifest{}, err
	}
	defer func() { _ = f.Close() }()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return Manifest{}, err
	}
	defer func() { _ = gz.Close() }()

	tr := tar.NewReader(gz)
	for {
		hdr, nErr := tr.Next()
		if errors.Is(nErr, io.EOF) {
			break
		}
		if nErr != nil {
			return Manifest{}, nErr
		}
		if filepath.Base(hdr.Name) == "manifest.json" {
			raw, rErr := io.ReadAll(io.LimitReader(tr, 4<<20))
			if rErr != nil {
				return Manifest{}, rErr
			}
			var m Manifest
			if err := json.Unmarshal(raw, &m); err != nil {
				return Manifest{}, err
			}
			return m, nil
		}
	}
	return Manifest{}, errors.New("manifest.json not found")
}
