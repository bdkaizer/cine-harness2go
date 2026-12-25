package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite" // Pure-Go CGO-free SQLite driver.
)

// ErrDriveMountPath is returned when a caller attempts to open a live SQLite
// database directly on a Google Drive / FUSE mount.
var ErrDriveMountPath = errors.New("store: refusing to open live SQLite database on Google Drive mount (use local SSD + BackupTo)")

// Store wraps an open WAL-mode SQLite connection managing all charness2go state.
type Store struct {
	path string
	db   *sql.DB
}

// Stats summarizes table row counts and file sizes for `charness2go db status`.
type Stats struct {
	Path            string `json:"path"`
	SchemaVersion   int    `json:"schema_version"`
	FileBytes       int64  `json:"file_bytes"`
	WALBytes        int64  `json:"wal_bytes"`
	Runs            int    `json:"runs"`
	TaskResults     int    `json:"task_results"`
	Lessons         int    `json:"lessons"`
	VMDispatches    int    `json:"vm_dispatches"`
	Promotions      int    `json:"promotions"`
	PromotionLedger int    `json:"promotion_ledger"`
	WebJobs         int    `json:"web_jobs"`
	LastBackfillAt  string `json:"last_backfill_at,omitempty"`
}

// BackfillSummary records the counts upserted by a disk migration/backfill pass.
type BackfillSummary struct {
	SourcePath      string `json:"source_path"`
	RunsUpserted    int    `json:"runs_upserted"`
	TasksUpserted   int    `json:"tasks_upserted"`
	LessonsUpserted int    `json:"lessons_upserted"`
	PromosUpserted  int    `json:"promos_upserted"`
	JobsUpserted    int    `json:"jobs_upserted"`
	VMUpserted      int    `json:"vm_upserted"`
	RanAt           string `json:"ran_at"`
}

// IsDrivePath reports whether path looks like a Google Drive or FUSE mount where
// live SQLite WAL files are unsafe.
func IsDrivePath(path string) bool {
	low := strings.ToLower(filepath.ToSlash(filepath.Clean(path)))
	return strings.HasPrefix(low, "/mnt/g/") ||
		strings.Contains(low, "/gdrive/") ||
		strings.HasSuffix(low, "/gdrive") ||
		strings.Contains(low, "/my drive/")
}

// Open opens (or initializes) a local SSD SQLite database at path with WAL mode,
// busy timeout, foreign keys, and current schema migrations applied.
func Open(path string) (*Store, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil, errors.New("store: database path is required")
	}
	absPath, err := filepath.Abs(trimmed)
	if err != nil {
		return nil, fmt.Errorf("store: resolve path %q: %w", path, err)
	}
	if IsDrivePath(absPath) {
		return nil, fmt.Errorf("%w: %s", ErrDriveMountPath, absPath)
	}
	if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
		return nil, fmt.Errorf("store: create parent dir: %w", err)
	}

	dsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)", absPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open sqlite %s: %w", absPath, err)
	}
	// Single writer pool avoids SQLITE_BUSY contention inside one process while
	// WAL still permits concurrent multi-process readers.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	s := &Store{path: absPath, db: db}
	if err := s.migrate(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// Close flushes and closes the underlying SQLite connection.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// Path returns the absolute filesystem path of the SQLite database file.
func (s *Store) Path() string {
	if s == nil {
		return ""
	}
	return s.path
}

// DB exposes the underlying *sql.DB for advanced queries or tests.
func (s *Store) DB() *sql.DB {
	if s == nil {
		return nil
	}
	return s.db
}

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, schemaV1SQL); err != nil {
		return fmt.Errorf("store: apply schema v1: %w", err)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := s.db.ExecContext(ctx,
		`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES (?, ?)`,
		currentSchemaVersion, now,
	); err != nil {
		return fmt.Errorf("store: record schema migration: %w", err)
	}
	return nil
}

// RecordBackfill logs an audit row in backfill_log after a migration pass.
func (s *Store) RecordBackfill(ctx context.Context, sum BackfillSummary) error {
	if sum.RanAt == "" {
		sum.RanAt = time.Now().UTC().Format(time.RFC3339)
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO backfill_log(
			source_path, runs_upserted, tasks_upserted, lessons_upserted,
			promos_upserted, jobs_upserted, vm_upserted, ran_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		sum.SourcePath, sum.RunsUpserted, sum.TasksUpserted, sum.LessonsUpserted,
		sum.PromosUpserted, sum.JobsUpserted, sum.VMUpserted, sum.RanAt,
	)
	return err
}

// Stats returns row counts, schema version, and DB/WAL file sizes.
func (s *Store) Stats(ctx context.Context) (Stats, error) {
	st := Stats{Path: s.path}
	if fi, err := os.Stat(s.path); err == nil {
		st.FileBytes = fi.Size()
	}
	if fi, err := os.Stat(s.path + "-wal"); err == nil {
		st.WALBytes = fi.Size()
	}
	_ = s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&st.SchemaVersion)

	counts := []struct {
		query string
		dst   *int
	}{
		{`SELECT COUNT(*) FROM runs`, &st.Runs},
		{`SELECT COUNT(*) FROM task_results`, &st.TaskResults},
		{`SELECT COUNT(*) FROM lessons`, &st.Lessons},
		{`SELECT COUNT(*) FROM vm_dispatches`, &st.VMDispatches},
		{`SELECT COUNT(*) FROM promotions`, &st.Promotions},
		{`SELECT COUNT(*) FROM promotion_ledger`, &st.PromotionLedger},
		{`SELECT COUNT(*) FROM web_jobs`, &st.WebJobs},
	}
	for _, c := range counts {
		if err := s.db.QueryRowContext(ctx, c.query).Scan(c.dst); err != nil {
			return st, fmt.Errorf("store: stats query %q: %w", c.query, err)
		}
	}
	var lastBF sql.NullString
	_ = s.db.QueryRowContext(ctx, `SELECT MAX(ran_at) FROM backfill_log`).Scan(&lastBF)
	if lastBF.Valid {
		st.LastBackfillAt = lastBF.String
	}
	return st, nil
}

func nowRFC3339() string {
	return time.Now().UTC().Format(time.RFC3339)
}

// SHA256Hex computes the lowercase hex SHA-256 digest of data.
func SHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func nullBoolToSQL(b *bool) sql.NullInt64 {
	if b == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: int64(boolToInt(*b)), Valid: true}
}

func sqlToNullBool(v sql.NullInt64) *bool {
	if !v.Valid {
		return nil
	}
	b := v.Int64 != 0
	return &b
}

func nullFloatToSQL(f *float64) sql.NullFloat64 {
	if f == nil {
		return sql.NullFloat64{}
	}
	return sql.NullFloat64{Float64: *f, Valid: true}
}

func sqlToNullFloat(v sql.NullFloat64) *float64 {
	if !v.Valid {
		return nil
	}
	f := v.Float64
	return &f
}
