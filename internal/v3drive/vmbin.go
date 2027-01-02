package v3drive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// VMBinaryRelPath is the relative path under `GemRoot` (`~/gdrive/gem/`) where
// the prebuilt, stripped, statically linked `linux/amd64` `h2go` binary archive
// is published for Gemini Sandbox VMs.
const VMBinaryRelPath = "git/in/h2go-linux-amd64.xz"

// SyncedVMBinary records the provenance and integrity digest of the published
// prebuilt GemVM binary (`git/in/h2go-linux-amd64.xz`) inside `.v3-sync-manifest.json`.
type SyncedVMBinary struct {
	GDriveRel    string `json:"gdrive_rel"`
	SourceCommit string `json:"source_commit,omitempty"`
	SHA256       string `json:"sha256"`
	SizeBytes    int64  `json:"size_bytes"`
}

// PublishVMBinaryOptions configures [PublishVMBinary].
type PublishVMBinaryOptions struct {
	GemRoot         string
	SourceRepoRoot  string
	MaxArchiveBytes int64
	Force           bool
	DryRun          bool
	Out             io.Writer
	// BuildFunc optionally overrides compiling the static linux/amd64 h2go ELF
	// binary to outBinPath (primarily for hermetic unit tests).
	BuildFunc func(ctx context.Context, sourceRepoRoot, outBinPath string) error
}

// PublishVMBinaryResult summarizes a [PublishVMBinary] run.
type PublishVMBinaryResult struct {
	GDriveRel    string `json:"gdrive_rel"`
	DestPath     string `json:"dest_path"`
	Status       string `json:"status"` // "created" | "updated" | "unchanged" | "skipped"
	SourceCommit string `json:"source_commit,omitempty"`
	SHA256       string `json:"sha256,omitempty"`
	SizeBytes    int64  `json:"size_bytes,omitempty"`
}

// PublishVMBinary builds a statically linked, stripped `linux/amd64` `h2go`
// binary (`CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -trimpath`),
// compresses it with `xz -c -6`, enforces the 10 MB Google Drive MCP download
// cap (`MaxArchiveBytes`), and atomically installs it at
// `<GemRoot>/git/in/h2go-linux-amd64.xz`.
//
// When `opts.Force` is false and the existing archive on Drive already matches
// the clean `HEAD` commit and SHA-256 recorded in `.v3-sync-manifest.json`, the
// rebuild is skipped (`Status: "unchanged"`).
func PublishVMBinary(ctx context.Context, opts PublishVMBinaryOptions) (PublishVMBinaryResult, error) {
	gemRoot := strings.TrimSpace(opts.GemRoot)
	if gemRoot == "" {
		gemRoot = DefaultGemRoot()
	}
	srcRepo := strings.TrimSpace(opts.SourceRepoRoot)
	out := opts.Out
	if out == nil {
		out = io.Discard
	}
	maxBytes := opts.MaxArchiveBytes
	if maxBytes == 0 {
		maxBytes = DefaultMaxArchiveBytes
	}

	destPath := filepath.Join(gemRoot, filepath.FromSlash(VMBinaryRelPath))
	res := PublishVMBinaryResult{
		GDriveRel: VMBinaryRelPath,
		DestPath:  destPath,
		Status:    "skipped",
	}

	if opts.BuildFunc == nil {
		if srcRepo == "" {
			return res, nil
		}
		mainGo := filepath.Join(srcRepo, "cmd", "h2go", "main.go")
		if st, err := os.Stat(mainGo); err != nil || st.IsDir() {
			return res, nil
		}
	}

	if err := ensureParentConfined(gemRoot, destPath); err != nil {
		return res, fmt.Errorf("vm binary confinement check failed: %w", err)
	}

	var sourceCommit string
	var repoClean bool
	if srcRepo != "" {
		if sha, gErr := runGit(ctx, srcRepo, "rev-parse", "--short=7", "HEAD"); gErr == nil {
			sourceCommit = strings.TrimSpace(sha)
		}
		if stOut, sErr := runGit(ctx, srcRepo, "status", "--porcelain"); sErr == nil && strings.TrimSpace(stOut) == "" {
			repoClean = true
		}
	}
	res.SourceCommit = sourceCommit

	existed := false
	gotSHA, gotSize, isSym, statErr := regularFileSHA256(gemRoot, destPath)
	if statErr == nil {
		existed = true
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return res, fmt.Errorf("inspect destination %s: %w", destPath, statErr)
	}

	if existed && !isSym && !opts.Force && repoClean && sourceCommit != "" {
		if prev := readPrevVMBinaryReceipt(gemRoot); prev != nil &&
			prev.SourceCommit == sourceCommit &&
			prev.SHA256 != "" &&
			prev.SHA256 == gotSHA {
			res.Status = "unchanged"
			res.SHA256 = gotSHA
			res.SizeBytes = gotSize
			return res, nil
		}
	}

	if opts.DryRun {
		if existed {
			res.Status = "updated"
		} else {
			res.Status = "created"
		}
		_, _ = fmt.Fprintf(out, "[gdrive-sync dry-run] %-9s cmd/h2go -> %s (static linux/amd64 xz)\n", res.Status, destPath)
		return res, nil
	}

	xzPath, err := exec.LookPath("xz")
	if err != nil {
		return res, fmt.Errorf("xz binary required to compress %s: %w", filepath.Base(destPath), err)
	}

	stageDir, err := os.MkdirTemp("", "v3drive-vmbin-*")
	if err != nil {
		return res, fmt.Errorf("create vm binary staging dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(stageDir) }()

	rawBinPath := filepath.Join(stageDir, "h2go")
	if opts.BuildFunc != nil {
		if err := opts.BuildFunc(ctx, srcRepo, rawBinPath); err != nil {
			return res, fmt.Errorf("build static h2go vm binary: %w", err)
		}
	} else {
		buildEnv := []string{
			"CGO_ENABLED=0",
			"GOOS=linux",
			"GOARCH=amd64",
			"GOWORK=off",
		}
		if err := runCmdEnv(ctx, srcRepo, buildEnv, "go", "build", "-ldflags=-s -w", "-trimpath", "-o", rawBinPath, "./cmd/h2go"); err != nil {
			return res, fmt.Errorf("build static linux/amd64 h2go: %w", err)
		}
	}

	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return res, fmt.Errorf("create vm binary output dir: %w", err)
	}

	tmpOut, err := os.CreateTemp(filepath.Dir(destPath), ".h2go-linux-amd64-*.xz.tmp")
	if err != nil {
		return res, fmt.Errorf("create temp vm binary archive: %w", err)
	}
	tmpPath := tmpOut.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	srcFile, err := os.Open(rawBinPath)
	if err != nil {
		_ = tmpOut.Close()
		return res, fmt.Errorf("open built vm binary: %w", err)
	}

	xzCmd := exec.CommandContext(ctx, xzPath, "-c", "-6")
	xzCmd.Stdin = srcFile
	xzCmd.Stdout = tmpOut
	var xzStderr bytes.Buffer
	xzCmd.Stderr = &xzStderr
	xzErr := xzCmd.Run()
	_ = srcFile.Close()
	syncErr := tmpOut.Sync()
	closeErr := tmpOut.Close()
	if xzErr != nil {
		return res, fmt.Errorf("xz compress vm binary: %w (%s)", xzErr, strings.TrimSpace(xzStderr.String()))
	}
	if syncErr != nil {
		return res, fmt.Errorf("sync vm binary archive: %w", syncErr)
	}
	if closeErr != nil {
		return res, fmt.Errorf("close vm binary archive: %w", closeErr)
	}

	newSHA, newSize, err := fileSHA256(tmpPath)
	if err != nil {
		return res, fmt.Errorf("hash vm binary archive: %w", err)
	}
	if maxBytes > 0 && newSize > maxBytes {
		return res, formatOversizeError(destPath, newSize, maxBytes, []sizedEntry{{name: filepath.Base(destPath), size: newSize}})
	}

	if existed && !isSym && gotSHA == newSHA {
		res.Status = "unchanged"
		res.SHA256 = newSHA
		res.SizeBytes = newSize
		return res, nil
	}

	if err := os.Chmod(tmpPath, 0o644); err != nil {
		return res, fmt.Errorf("chmod vm binary archive: %w", err)
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		return res, fmt.Errorf("rename vm binary archive to %s: %w", destPath, err)
	}
	cleanupTmp = false

	if existed {
		res.Status = "updated"
	} else {
		res.Status = "created"
	}
	res.SHA256 = newSHA
	res.SizeBytes = newSize
	_, _ = fmt.Fprintf(out, "[gdrive-sync] %-9s cmd/h2go -> %s (%.2f MB, sha256=%s)\n",
		res.Status, destPath, float64(newSize)/1e6, newSHA[:12])
	return res, nil
}

func readPrevVMBinaryReceipt(gemRoot string) *SyncedVMBinary {
	raw, err := os.ReadFile(filepath.Join(gemRoot, filepath.FromSlash(SyncReceiptRelPath)))
	if err != nil {
		return nil
	}
	var rec SyncReceipt
	if json.Unmarshal(raw, &rec) != nil {
		return nil
	}
	return rec.VMBinary
}
