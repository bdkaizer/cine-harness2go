// Package v3drive implements cine-harness2go's native pure-Go ownership of the
// Workflow v3 Google Drive (`~/gdrive/gem/`) build, bundle, patch-mailbox,
// SQLite SpannerCG sync, and declarative asset-push lifecycle.
//
// It unifies:
//   - Workspace & SCIP archive packing (`Pack` -> `in/cine-workspace.tar.gz` +
//     `in/cine-scip.tar.xz`, enforcing the 10,000,000-byte Google Drive MCP cap).
//   - Sortable patch package parsing & read-only-`.git`-safe working-tree export
//     (`ParseFilename`, `ScanDir`, `ExportWorkingTree` -> `out/<stem>.patch` + `.meta.json`).
//   - FIFO patch application, Smart Conditional CI, SSH push, optional `gh` PR
//     squash-merge, delete-only-after-push cleanup, and `cine-harness2go`
//     self-reinstall before post-merge repacking (`Applier`).
//   - Local 7-repo SCIP-overlaid SQLite SpannerCG graph rebuild (`RunGraphSync`).
//   - Embedded + repo-overridable declarative Google Drive asset & doc sync,
//     SHA-256 drift inspection, and non-destructive `_archive/<YYYYMMDD>/`
//     quarantine of retired Drive clutter (`SyncAssets`, `InspectStatus`).
package v3drive

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// DefaultGemRoot returns the default Google Drive `gem` root (`~/gdrive/gem`).
func DefaultGemRoot() string {
	if env := strings.TrimSpace(os.Getenv("GEM_DRIVE_ROOT")); env != "" {
		return env
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, "gdrive", "gem")
	}
	return "/home/wdk/gdrive/gem"
}

// DefaultReposRoot returns the default parent directory of cine-family repos (`~/cine`).
func DefaultReposRoot() string {
	if env := strings.TrimSpace(os.Getenv("GEM_REPOS_DIR")); env != "" {
		return env
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, "cine")
	}
	return "/home/wdk/cine"
}

// DefaultCineFamilyRepos returns a fresh copy of the 7 canonical cine-family
// repository names packed and synced by Workflow v3.
func DefaultCineFamilyRepos() []string {
	return []string{
		"cine-dock",
		"cine-domain",
		"cine-fx",
		"cine-harness2go",
		"cine-tools",
		"staged",
		"staged-tools",
	}
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func sha256HexBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func fileSHA256(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = f.Close() }()

	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// normalizeLF converts CRLF (`\r\n`) to LF (`\n`) so shell scripts and Markdown
// assets written across WSL/DrvFS Google Drive mounts never suffer CRLF corruption.
func normalizeLF(data []byte) []byte {
	return bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
}

func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	raw, err := runGitRaw(ctx, dir, args...)
	return string(raw), err
}

func runGitRaw(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return stdout.Bytes(), fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

func runCmd(ctx context.Context, dir, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), fmt.Errorf("%s %s: %w (%s)", name, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

func runCmdEnv(ctx context.Context, dir string, extraEnv []string, bin string, args ...string) error {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), extraEnv...)
	var combined bytes.Buffer
	cmd.Stdout = &combined
	cmd.Stderr = &combined
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s %s: %w (%s)", filepath.Base(bin), strings.Join(args, " "), err, strings.TrimSpace(combined.String()))
	}
	return nil
}
