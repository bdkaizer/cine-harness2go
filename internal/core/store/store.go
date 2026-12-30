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

// Store wraps an open WAL-mode SQLite connection managing all h2go state.
type Store struct {
	path string
	db   *sql.DB
}

// Stats summarizes table row counts and file sizes for `h2go db status`.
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
	JudgeFindings   int    `json:"judge_findings"`
	ComponentUsage  int    `json:"component_usage"`
	LessonUsage     int    `json:"lesson_usage"`
	CrossChecks     int    `json:"crosschecks"`
	CrossCheckFinds int    `json:"crosscheck_findings"`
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
	var existingVer int
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&existingVer); err != nil {
		return fmt.Errorf("store: read schema version: %w", err)
	}

	now := time.Now().UTC().Format(time.RFC3339)
	if existingVer == 0 {
		if _, err := s.db.ExecContext(ctx,
			`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES (1, ?)`, now,
		); err != nil {
			return fmt.Errorf("store: record schema v1 migration: %w", err)
		}
	}

	if existingVer < 2 {
		// Write a one-time local .v1.bak safety copy when upgrading an existing v1 database.
		if existingVer == 1 && s.path != "" {
			s.writePreMigrationBackup(ctx, ".v1.bak")
		}
		if err := s.applyV2Migration(ctx, now); err != nil {
			return err
		}
	}
	if existingVer < 3 {
		// Write a one-time local .v2.bak safety copy when upgrading an existing v2 database.
		if existingVer == 2 && s.path != "" {
			s.writePreMigrationBackup(ctx, ".v2.bak")
		}
		if err := s.applyV3Migration(ctx, now); err != nil {
			return err
		}
	}
	if existingVer < 4 {
		if existingVer == 3 && s.path != "" {
			s.writePreMigrationBackup(ctx, ".v3.bak")
		}
		if err := s.applyV4Migration(ctx, now); err != nil {
			return err
		}
	}
	if existingVer < currentSchemaVersion {
		if existingVer == 4 && s.path != "" {
			s.writePreMigrationBackup(ctx, ".v4.bak")
		}
		if err := s.applyV5Migration(ctx, now); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) writePreMigrationBackup(ctx context.Context, suffix string) {
	if fi, stErr := os.Stat(s.path); stErr == nil && fi.Size() > 0 {
		bakPath := s.path + suffix
		if _, bErr := os.Stat(bakPath); errors.Is(bErr, os.ErrNotExist) {
			_, _ = s.db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
			if raw, rErr := os.ReadFile(s.path); rErr == nil {
				_ = os.WriteFile(bakPath, raw, 0o600)
			}
		}
	}
}

func (s *Store) applyV3Migration(ctx context.Context, now string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin v3 migration: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	if _, err := tx.ExecContext(ctx, schemaV3SQL); err != nil {
		return fmt.Errorf("store: apply schema v3 tables: %w", err)
	}
	for _, col := range schemaV3AlterColumns {
		exists, cErr := tableHasColumnTx(ctx, tx, col.table, col.column)
		if cErr != nil {
			return fmt.Errorf("store: check %s.%s: %w", col.table, col.column, cErr)
		}
		if !exists {
			if _, aErr := tx.ExecContext(ctx, col.ddl); aErr != nil {
				return fmt.Errorf("store: alter %s.%s: %w", col.table, col.column, aErr)
			}
		}
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES (3, ?)`, now,
	); err != nil {
		return fmt.Errorf("store: record schema v3 migration: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit v3 migration: %w", err)
	}
	return nil
}

func (s *Store) applyV4Migration(ctx context.Context, now string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin v4 migration: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()
	if _, err := tx.ExecContext(ctx, schemaV4SQL); err != nil {
		return fmt.Errorf("store: apply schema v4 tables: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES (4, ?)`, now,
	); err != nil {
		return fmt.Errorf("store: record schema v4 migration: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit v4 migration: %w", err)
	}
	return nil
}

func (s *Store) applyV5Migration(ctx context.Context, now string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin v5 migration: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()
	if _, err := tx.ExecContext(ctx, schemaV5SQL); err != nil {
		return fmt.Errorf("store: apply schema v5 tables: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES (5, ?)`, now,
	); err != nil {
		return fmt.Errorf("store: record schema v5 migration: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit v5 migration: %w", err)
	}
	return nil
}

func (s *Store) applyV2Migration(ctx context.Context, now string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin v2 migration: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	if _, err := tx.ExecContext(ctx, schemaV2SQL); err != nil {
		return fmt.Errorf("store: apply schema v2 tables: %w", err)
	}
	for _, col := range schemaV2AlterColumns {
		exists, cErr := tableHasColumnTx(ctx, tx, col.table, col.column)
		if cErr != nil {
			return fmt.Errorf("store: check %s.%s: %w", col.table, col.column, cErr)
		}
		if !exists {
			if _, aErr := tx.ExecContext(ctx, col.ddl); aErr != nil {
				return fmt.Errorf("store: alter %s.%s: %w", col.table, col.column, aErr)
			}
		}
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES (2, ?)`, now,
	); err != nil {
		return fmt.Errorf("store: record schema v2 migration: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit v2 migration: %w", err)
	}
	return nil
}

func tableHasColumnTx(ctx context.Context, tx *sql.Tx, table, column string) (bool, error) {
	rows, err := tx.QueryContext(ctx, fmt.Sprintf(`PRAGMA table_info(%s)`, table))
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return false, err
		}
		if strings.EqualFold(name, column) {
			return true, nil
		}
	}
	return false, rows.Err()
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
		{`SELECT COUNT(*) FROM judge_findings`, &st.JudgeFindings},
		{`SELECT COUNT(*) FROM component_usage`, &st.ComponentUsage},
		{`SELECT COUNT(*) FROM lesson_usage`, &st.LessonUsage},
		{`SELECT COUNT(*) FROM review_crosschecks`, &st.CrossChecks},
		{`SELECT COUNT(*) FROM review_crosscheck_findings`, &st.CrossCheckFinds},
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
