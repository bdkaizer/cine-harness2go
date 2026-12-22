// Package fsx provides deterministic directory traversal, SHA-256 tree
// fingerprinting, filtered directory copying, goroutine-safe atomic file writes,
// and advisory file locking.
package fsx

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

var (
	tmpSeq     atomic.Uint64
	flockChMap sync.Map // clean lockPath -> chan struct{} (cap 1) for cancellable happens-before safety
)

// IsDefaultIgnored reports whether a relative slash-separated path belongs to
// transient Python or macOS metadata (`__pycache__`, `*.pyc`, `.DS_Store`).
func IsDefaultIgnored(rel string) bool {
	base := filepath.Base(rel)
	if base == ".DS_Store" || strings.HasSuffix(base, ".pyc") {
		return true
	}
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if part == "__pycache__" {
			return true
		}
	}
	return false
}

// WalkFiles returns sorted slash-separated relative paths for all regular files
// under root that are not excluded by skip. If root does not exist, WalkFiles
// returns an empty slice and a nil error.
func WalkFiles(root string, skip func(rel string) bool) ([]string, error) {
	info, err := os.Stat(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("fsx: stat %s: %w", root, err)
	}
	if !info.IsDir() {
		return nil, nil
	}

	var rels []string
	walkErr := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == root {
			return nil
		}
		rel, rErr := filepath.Rel(root, p)
		if rErr != nil {
			return rErr
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if filepath.Base(rel) == "__pycache__" {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if skip != nil && skip(rel) {
			return nil
		}
		rels = append(rels, rel)
		return nil
	})
	if walkErr != nil {
		return nil, fmt.Errorf("fsx: walk %s: %w", root, walkErr)
	}
	slices.Sort(rels)
	return rels, nil
}

// Fingerprint computes a 16-hex-character SHA-256 digest over sorted relative
// file paths and their raw bytes under dir. An empty dir string returns "base",
// and a missing or non-directory path returns "absent".
func Fingerprint(dir string, extraIgnoreNames ...string) (string, error) {
	if dir == "" {
		return "base", nil
	}
	info, err := os.Stat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "absent", nil
		}
		return "", fmt.Errorf("fsx: stat %s: %w", dir, err)
	}
	if !info.IsDir() {
		return "absent", nil
	}

	ignoreSet := make(map[string]struct{}, len(extraIgnoreNames))
	for _, n := range extraIgnoreNames {
		ignoreSet[n] = struct{}{}
	}

	rels, err := WalkFiles(dir, func(rel string) bool {
		if IsDefaultIgnored(rel) {
			return true
		}
		_, dropRel := ignoreSet[rel]
		_, dropBase := ignoreSet[filepath.Base(rel)]
		return dropRel || dropBase
	})
	if err != nil {
		return "", err
	}

	h := sha256.New()
	for _, rel := range rels {
		_, _ = h.Write([]byte(rel))
		_, _ = h.Write([]byte{0})
		data, readErr := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if readErr != nil {
			// Match runmark.py fallback sentinel when a transient file becomes unreadable.
			_, _ = h.Write([]byte("<unreadable>"))
		} else {
			_, _ = h.Write(data)
		}
		_, _ = h.Write([]byte{0})
	}
	sum := h.Sum(nil)
	return hex.EncodeToString(sum)[:16], nil
}

// CopyTree recursively copies regular files from src into dst, skipping default
// ignored artifacts (`__pycache__`, `*.pyc`, `.DS_Store`) and any path matching skip.
func CopyTree(src, dst string, skip func(rel string) bool) error {
	rels, err := WalkFiles(src, func(rel string) bool {
		if IsDefaultIgnored(rel) {
			return true
		}
		return skip != nil && skip(rel)
	})
	if err != nil {
		return err
	}
	if mkErr := os.MkdirAll(dst, 0o755); mkErr != nil {
		return fmt.Errorf("fsx: mkdir %s: %w", dst, mkErr)
	}
	for _, rel := range rels {
		srcFile := filepath.Join(src, filepath.FromSlash(rel))
		dstFile := filepath.Join(dst, filepath.FromSlash(rel))
		if err := copySingleFile(srcFile, dstFile); err != nil {
			return err
		}
	}
	return nil
}

func copySingleFile(srcFile, dstFile string) error {
	info, err := os.Stat(srcFile)
	if err != nil {
		return fmt.Errorf("fsx: stat %s: %w", srcFile, err)
	}
	if err := os.MkdirAll(filepath.Dir(dstFile), 0o755); err != nil {
		return fmt.Errorf("fsx: mkdir parent %s: %w", dstFile, err)
	}
	in, err := os.Open(srcFile)
	if err != nil {
		return fmt.Errorf("fsx: open %s: %w", srcFile, err)
	}
	defer func() {
		// Read-only source handle close error cannot corrupt already-copied destination bytes.
		_ = in.Close()
	}()

	out, err := os.OpenFile(dstFile, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return fmt.Errorf("fsx: create %s: %w", dstFile, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close() // Best-effort cleanup on copy error before returning primary error.
		return fmt.Errorf("fsx: copy %s -> %s: %w", srcFile, dstFile, err)
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("fsx: close %s: %w", dstFile, err)
	}
	return nil
}

// AtomicWrite writes data to path atomically by writing to a unique per-goroutine
// sibling temporary file and renaming it into place.
func AtomicWrite(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("fsx: mkdir %s: %w", dir, err)
	}
	seq := tmpSeq.Add(1)
	tmpPath := fmt.Sprintf("%s.%d.%d.tmp", path, os.Getpid(), seq)

	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, perm)
	if err != nil {
		return fmt.Errorf("fsx: create temp %s: %w", tmpPath, err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()          // Close handle before unlinking failed temp file.
		_ = os.Remove(tmpPath) // Best-effort removal of incomplete temp file.
		return fmt.Errorf("fsx: write temp %s: %w", tmpPath, err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath) // Clean up temp file if flush-on-close fails.
		return fmt.Errorf("fsx: close temp %s: %w", tmpPath, err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath) // Clean up temp file if atomic replace fails.
		return fmt.Errorf("fsx: rename %s -> %s: %w", tmpPath, path, err)
	}
	return nil
}

// WithFlock acquires both an in-process per-path lock channel (providing Go
// memory-model happens-before ordering across goroutines while respecting ctx
// cancellation) and an exclusive non-blocking OS advisory lock (`flock`) on
// lockPath across processes while executing fn.
func WithFlock(ctx context.Context, lockPath string, fn func() error) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("fsx: flock context: %w", err)
	}
	cleanPath, absErr := filepath.Abs(lockPath)
	if absErr != nil {
		cleanPath = filepath.Clean(lockPath)
	}
	chVal, _ := flockChMap.LoadOrStore(cleanPath, make(chan struct{}, 1))
	pathCh := chVal.(chan struct{})
	select {
	case pathCh <- struct{}{}:
	case <-ctx.Done():
		return fmt.Errorf("fsx: flock context: %w", ctx.Err())
	}
	defer func() {
		<-pathCh
	}()

	if err := os.MkdirAll(filepath.Dir(cleanPath), 0o755); err != nil {
		return fmt.Errorf("fsx: mkdir lock dir: %w", err)
	}
	f, err := os.OpenFile(cleanPath, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return fmt.Errorf("fsx: open lock %s: %w", lockPath, err)
	}
	defer func() {
		// Closing f releases any remaining file descriptor reference after unlock.
		_ = f.Close()
	}()

	fd := int(f.Fd())
	backoff := 5 * time.Millisecond
	for {
		err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) && !errors.Is(err, syscall.EINTR) {
			return fmt.Errorf("fsx: acquire flock %s: %w", lockPath, err)
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("fsx: flock context: %w", ctx.Err())
		case <-timer.C:
		}
		if backoff < 25*time.Millisecond {
			backoff += 5 * time.Millisecond
		}
	}
	defer func() {
		// Unlock best-effort on exit; closing fd below also releases the flock.
		_ = syscall.Flock(fd, syscall.LOCK_UN)
	}()

	return fn()
}
