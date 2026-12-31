package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/fsx"
)

// BackupResult summarizes a completed atomic VACUUM INTO snapshot backup.
type BackupResult struct {
	LatestPath      string `json:"latest_path"`
	SnapshotPath    string `json:"snapshot_path"`
	SHA256Path      string `json:"sha256_path"`
	SHA256          string `json:"sha256"`
	SizeBytes       int64  `json:"size_bytes"`
	PrunedSnapshots int    `json:"pruned_snapshots"`
	CreatedAt       string `json:"created_at"`
}

// BackupTo creates an atomic, self-contained, zero-WAL snapshot of the SQLite
// database via `VACUUM INTO` in a local temp file, then atomically writes:
//   - `<dstDir>/h2go-latest.db`
//   - `<dstDir>/h2go-latest.db.sha256`
//   - `<dstDir>/h2go-<YYYYMMDD-HHMMSSZ>.db`
//
// Older timestamped snapshots beyond `keep` (default 10) are pruned.
func (s *Store) BackupTo(ctx context.Context, dstDir string, keep int) (BackupResult, error) {
	if s == nil || s.db == nil {
		return BackupResult{}, errors.New("store: database is not open")
	}
	dstDir = strings.TrimSpace(dstDir)
	if dstDir == "" {
		return BackupResult{}, errors.New("store: backup destination directory is required")
	}
	if keep <= 0 {
		keep = 10
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return BackupResult{}, fmt.Errorf("store: create backup dir %s: %w", dstDir, err)
	}

	tmpDir, err := os.MkdirTemp("", "h2go-vacuum-*")
	if err != nil {
		return BackupResult{}, fmt.Errorf("store: create temp dir for vacuum: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	tmpSnap := filepath.Join(tmpDir, "h2go-snapshot.db")
	escaped := strings.ReplaceAll(tmpSnap, "'", "''")
	if _, err := s.db.ExecContext(ctx, fmt.Sprintf("VACUUM INTO '%s'", escaped)); err != nil {
		return BackupResult{}, fmt.Errorf("store: VACUUM INTO failed: %w", err)
	}

	raw, err := os.ReadFile(tmpSnap)
	if err != nil {
		return BackupResult{}, fmt.Errorf("store: read vacuum snapshot: %w", err)
	}
	digest := SHA256Hex(raw)
	now := time.Now().UTC()
	ts := now.Format("20060102-150405Z")

	latestPath := filepath.Join(dstDir, "h2go-latest.db")
	shaPath := filepath.Join(dstDir, "h2go-latest.db.sha256")
	snapPath := filepath.Join(dstDir, fmt.Sprintf("h2go-%s.db", ts))

	if err := fsx.AtomicWrite(snapPath, raw, 0o644); err != nil {
		return BackupResult{}, fmt.Errorf("store: write snapshot %s: %w", snapPath, err)
	}
	if err := fsx.AtomicWrite(latestPath, raw, 0o644); err != nil {
		return BackupResult{}, fmt.Errorf("store: write latest %s: %w", latestPath, err)
	}
	shaLine := fmt.Sprintf("%s  h2go-latest.db\n", digest)
	if err := fsx.AtomicWrite(shaPath, []byte(shaLine), 0o644); err != nil {
		return BackupResult{}, fmt.Errorf("store: write sha256 %s: %w", shaPath, err)
	}

	pruned := pruneOldSnapshots(dstDir, keep)
	return BackupResult{
		LatestPath:      latestPath,
		SnapshotPath:    snapPath,
		SHA256Path:      shaPath,
		SHA256:          digest,
		SizeBytes:       int64(len(raw)),
		PrunedSnapshots: pruned,
		CreatedAt:       now.Format(time.RFC3339),
	}, nil
}

var rxSnapshotFile = regexp.MustCompile(`^h2go-\d{8}-\d{6}Z\.db$`)

func pruneOldSnapshots(dstDir string, keep int) int {
	entries, err := os.ReadDir(dstDir)
	if err != nil {
		return 0
	}
	var snaps []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !rxSnapshotFile.MatchString(name) {
			continue
		}
		snaps = append(snaps, name)
	}
	slices.Sort(snaps)
	pruned := 0
	for len(snaps) > keep {
		oldest := snaps[0]
		snaps = snaps[1:]
		if os.Remove(filepath.Join(dstDir, oldest)) == nil {
			pruned++
		}
	}
	return pruned
}

// RestoreFrom validates a SQLite backup file (`PRAGMA integrity_check`) on local
// SSD and atomically installs it at targetPath (clearing stale `-wal`/`-shm`).
func RestoreFrom(ctx context.Context, snapshotPath, targetPath string) error {
	absTarget, err := filepath.Abs(strings.TrimSpace(targetPath))
	if err != nil {
		return err
	}
	if IsDrivePath(absTarget) {
		return fmt.Errorf("%w: %s", ErrDriveMountPath, absTarget)
	}
	raw, err := os.ReadFile(snapshotPath)
	if err != nil {
		return fmt.Errorf("store: read backup %s: %w", snapshotPath, err)
	}
	// Verify optional adjacent .sha256 sidecar when present (fail closed on read error or empty file).
	if shaRaw, sErr := os.ReadFile(snapshotPath + ".sha256"); sErr != nil {
		if !errors.Is(sErr, os.ErrNotExist) {
			return fmt.Errorf("store: read backup checksum sidecar: %w", sErr)
		}
	} else {
		fields := strings.Fields(string(shaRaw))
		if len(fields) == 0 {
			return fmt.Errorf("store: empty or malformed backup checksum sidecar %s.sha256", snapshotPath)
		}
		actual := SHA256Hex(raw)
		if !strings.EqualFold(fields[0], actual) {
			return fmt.Errorf("store: backup checksum mismatch (expected %s, got %s)", fields[0], actual)
		}
	}

	tmpDir, err := os.MkdirTemp("", "charness-restore-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	staged := filepath.Join(tmpDir, "check.db")
	if err := os.WriteFile(staged, raw, 0o600); err != nil {
		return err
	}
	checkDB, err := sql.Open("sqlite", "file:"+staged+"?mode=ro")
	if err != nil {
		return fmt.Errorf("store: open backup for verification: %w", err)
	}
	var integrity string
	qErr := checkDB.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&integrity)
	_ = checkDB.Close()
	if qErr != nil {
		return fmt.Errorf("store: integrity check failed: %w", qErr)
	}
	if strings.ToLower(strings.TrimSpace(integrity)) != "ok" {
		return fmt.Errorf("store: backup failed integrity check: %s", integrity)
	}

	if err := os.MkdirAll(filepath.Dir(absTarget), 0o755); err != nil {
		return err
	}
	// Atomically replace target DB first so a failed write never strips live WAL/SHM.
	if err := fsx.AtomicWrite(absTarget, raw, 0o644); err != nil {
		return fmt.Errorf("store: write restored db %s: %w", absTarget, err)
	}
	_ = os.Remove(absTarget + "-wal")
	_ = os.Remove(absTarget + "-shm")
	return nil
}

// MigrateLegacyDB atomically copies legacyPath (e.g. `charness.db`) into
// targetPath (e.g. `h2go.db`) via SQLite `VACUUM INTO` when targetPath does not
// exist yet and legacyPath exists. All WAL frames from legacyPath are preserved
// cleanly while legacyPath itself is left untouched as a fallback.
func MigrateLegacyDB(ctx context.Context, legacyPath, targetPath string) (bool, error) {
	legacyPath = strings.TrimSpace(legacyPath)
	targetPath = strings.TrimSpace(targetPath)
	if legacyPath == "" || targetPath == "" {
		return false, nil
	}
	absLegacy, err := filepath.Abs(legacyPath)
	if err != nil {
		return false, err
	}
	absTarget, err := filepath.Abs(targetPath)
	if err != nil {
		return false, err
	}
	if absLegacy == absTarget {
		return false, nil
	}
	if _, err := os.Stat(absTarget); err == nil {
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("store: stat target db %s: %w", absTarget, err)
	}
	if st, err := os.Stat(absLegacy); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("store: stat legacy db %s: %w", absLegacy, err)
	} else if st.IsDir() {
		return false, nil
	}
	if IsDrivePath(absTarget) {
		return false, fmt.Errorf("%w: %s", ErrDriveMountPath, absTarget)
	}

	tmpDir, err := os.MkdirTemp("", "h2go-migrate-*")
	if err != nil {
		return false, fmt.Errorf("store: create temp dir for migration: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	srcDB, err := sql.Open("sqlite", absLegacy)
	if err != nil {
		return false, fmt.Errorf("store: open legacy db %s: %w", absLegacy, err)
	}
	defer func() { _ = srcDB.Close() }()
	_, _ = srcDB.ExecContext(ctx, `PRAGMA busy_timeout = 5000`)

	tmpSnap := filepath.Join(tmpDir, "migrated.db")
	escaped := strings.ReplaceAll(tmpSnap, "'", "''")
	if _, err := srcDB.ExecContext(ctx, fmt.Sprintf("VACUUM INTO '%s'", escaped)); err != nil {
		return false, fmt.Errorf("store: migrate legacy db VACUUM INTO failed: %w", err)
	}

	raw, err := os.ReadFile(tmpSnap)
	if err != nil {
		return false, fmt.Errorf("store: read migrated snapshot: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(absTarget), 0o755); err != nil {
		return false, fmt.Errorf("store: create target db dir: %w", err)
	}
	if err := fsx.AtomicWrite(absTarget, raw, 0o644); err != nil {
		return false, fmt.Errorf("store: write migrated db %s: %w", absTarget, err)
	}
	return true, nil
}
