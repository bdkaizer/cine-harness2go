package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/bdkaizer/cine-harness2go/internal/config"
	"github.com/bdkaizer/cine-harness2go/internal/core/eval"
	"github.com/bdkaizer/cine-harness2go/internal/core/migrate"
	"github.com/bdkaizer/cine-harness2go/internal/core/store"
)

func syncRunDirToStore(ctx context.Context, runDir, label string) {
	snap, err := eval.LoadRunSnapshot(runDir, label)
	if err != nil {
		return
	}
	st, _, _, err := openCLIStore("", "", "")
	if err != nil {
		return
	}
	defer func() { _ = st.Close() }()
	_ = migrate.UpsertRunSnapshot(ctx, st, snap)
}

func openCLIStore(cfgPath, flagDB, explicitRunsDir string) (*store.Store, config.ProjectConfig, string, error) {
	projCfg, baseDir, _, err := loadCLIProjectConfig(cfgPath)
	if err != nil {
		return nil, config.ProjectConfig{}, "", err
	}
	dbPath := config.ResolveDBPath(flagDB, "", projCfg, baseDir, explicitRunsDir)
	if filepath.Base(dbPath) == "h2go.db" {
		legacyPath := filepath.Join(filepath.Dir(dbPath), "charness.db")
		if _, mErr := store.MigrateLegacyDB(context.Background(), legacyPath, dbPath); mErr != nil {
			return nil, projCfg, baseDir, mErr
		}
	}
	st, err := store.Open(dbPath)
	if err != nil {
		return nil, projCfg, baseDir, err
	}
	return st, projCfg, baseDir, nil
}

func runDBCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if handled, code := isSubcommandHelp("db", args, ctx, stdout, stderr); handled {
		return code
	}
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		_, _ = fmt.Fprintln(stdout, "Usage: h2go db <migrate|status|backup|restore|lessons> [flags]")
		return 0
	}
	sub := args[0]
	rest := args[1:]

	switch sub {
	case "migrate":
		fs := flag.NewFlagSet("h2go db migrate", flag.ContinueOnError)
		fs.SetOutput(stderr)
		cfgPath := fs.String("config", "", "Path to charness.json")
		dbFlag := fs.String("db", "", "SQLite database path override")
		runsDir := fs.String("runs-dir", "", "Runs directory to backfill from")
		gemOut := fs.String("gem-out", "", "Optional gdrive/gem/git/out directory to index")
		baseHarness := fs.String("base-harness", "", "Base harness path for lesson diffing")
		doBackup := fs.Bool("backup", false, "Run atomic VACUUM INTO backup after migration")
		backupDir := fs.String("backup-dir", "", "Backup destination directory override")
		asJSON := fs.Bool("json", false, "Emit JSON output")
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			return 2
		}
		st, projCfg, baseDir, err := openCLIStore(*cfgPath, *dbFlag, *runsDir)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		defer func() { _ = st.Close() }()

		rt := projCfg.ToRuntime(baseDir)
		rd := rt.RunsDir
		if strings.TrimSpace(*runsDir) != "" {
			rd = config.ResolveHomeOrConfigPath("", *runsDir)
		}
		bh := config.ResolveConfigPath(baseDir, projCfg.Runtime.BaseHarness)
		if strings.TrimSpace(*baseHarness) != "" {
			bh = config.ResolveHomeOrConfigPath("", *baseHarness)
		}
		goDir := config.ResolveHomeOrConfigPath(baseDir, projCfg.GemVM.OutDir)
		if strings.TrimSpace(*gemOut) != "" {
			goDir = config.ResolveHomeOrConfigPath("", *gemOut)
		}

		sum, err := migrate.BackfillFromDisk(ctx, st, migrate.BackfillOptions{
			RunsDir:     rd,
			BaseHarness: bh,
			GemOutDir:   goDir,
		})
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: backfill failed: %v\n", err)
			return 1
		}
		var bres *store.BackupResult
		if *doBackup {
			bDir := rt.DBBackupDir
			if strings.TrimSpace(*backupDir) != "" {
				bDir = config.ResolveHomeOrConfigPath("", *backupDir)
			}
			r, bErr := st.BackupTo(ctx, bDir, rt.DBBackupKeep)
			if bErr != nil {
				_, _ = fmt.Fprintf(stderr, "error: backup failed: %v\n", bErr)
				return 1
			}
			bres = &r
		}
		stats, _ := st.Stats(ctx)
		if *asJSON {
			payload := map[string]any{"backfill": sum, "stats": stats}
			if bres != nil {
				payload["backup"] = bres
			}
			enc, _ := json.MarshalIndent(payload, "", "  ")
			_, _ = fmt.Fprintln(stdout, string(enc))
			return 0
		}
		_, _ = fmt.Fprintf(stdout, "Migrated into %s:\n", st.Path())
		_, _ = fmt.Fprintf(stdout, "  runs=%d tasks=%d lessons=%d promotions=%d web_jobs=%d vm_dispatches=%d\n",
			sum.RunsUpserted, sum.TasksUpserted, sum.LessonsUpserted, sum.PromosUpserted, sum.JobsUpserted, sum.VMUpserted)
		_, _ = fmt.Fprintf(stdout, "  total in DB: runs=%d tasks=%d lessons=%d promotions=%d ledger=%d web_jobs=%d vm_dispatches=%d (%.1f KB)\n",
			stats.Runs, stats.TaskResults, stats.Lessons, stats.Promotions, stats.PromotionLedger, stats.WebJobs, stats.VMDispatches, float64(stats.FileBytes)/1024.0)
		if bres != nil {
			_, _ = fmt.Fprintf(stdout, "  backup: %s (%.1f KB, sha256=%s)\n", bres.LatestPath, float64(bres.SizeBytes)/1024.0, bres.SHA256[:12])
		}
		return 0

	case "status":
		fs := flag.NewFlagSet("h2go db status", flag.ContinueOnError)
		fs.SetOutput(stderr)
		cfgPath := fs.String("config", "", "Path to charness.json")
		dbFlag := fs.String("db", "", "SQLite database path override")
		asJSON := fs.Bool("json", false, "Emit JSON output")
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			return 2
		}
		st, _, _, err := openCLIStore(*cfgPath, *dbFlag, "")
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		defer func() { _ = st.Close() }()
		stats, err := st.Stats(ctx)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		if *asJSON {
			enc, _ := json.MarshalIndent(stats, "", "  ")
			_, _ = fmt.Fprintln(stdout, string(enc))
			return 0
		}
		_, _ = fmt.Fprintf(stdout, "SQLite DB: %s (schema v%d, %.1f KB + %.1f KB WAL)\n",
			stats.Path, stats.SchemaVersion, float64(stats.FileBytes)/1024.0, float64(stats.WALBytes)/1024.0)
		_, _ = fmt.Fprintf(stdout, "  runs=%d  tasks=%d  lessons=%d  vm_dispatches=%d  promotions=%d  ledger=%d  web_jobs=%d  findings=%d  comp_usage=%d  lesson_usage=%d  crosschecks=%d (%d findings)\n",
			stats.Runs, stats.TaskResults, stats.Lessons, stats.VMDispatches, stats.Promotions, stats.PromotionLedger, stats.WebJobs, stats.JudgeFindings, stats.ComponentUsage, stats.LessonUsage, stats.CrossChecks, stats.CrossCheckFinds)
		if stats.LastBackfillAt != "" {
			_, _ = fmt.Fprintf(stdout, "  last_backfill: %s\n", stats.LastBackfillAt)
		}
		return 0

	case "backup":
		fs := flag.NewFlagSet("h2go db backup", flag.ContinueOnError)
		fs.SetOutput(stderr)
		cfgPath := fs.String("config", "", "Path to charness.json")
		dbFlag := fs.String("db", "", "SQLite database path override")
		outDir := fs.String("out-dir", "", "Backup destination directory (defaults to runtime.db_backup_dir)")
		keep := fs.Int("keep", 0, "Number of timestamped snapshots to keep (defaults to runtime.db_backup_keep)")
		asJSON := fs.Bool("json", false, "Emit JSON output")
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			return 2
		}
		st, projCfg, baseDir, err := openCLIStore(*cfgPath, *dbFlag, "")
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		defer func() { _ = st.Close() }()
		rt := projCfg.ToRuntime(baseDir)
		dest := rt.DBBackupDir
		if strings.TrimSpace(*outDir) != "" {
			dest = config.ResolveHomeOrConfigPath("", *outDir)
		}
		keepN := rt.DBBackupKeep
		if *keep > 0 {
			keepN = *keep
		}
		res, err := st.BackupTo(ctx, dest, keepN)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		if *asJSON {
			enc, _ := json.MarshalIndent(res, "", "  ")
			_, _ = fmt.Fprintln(stdout, string(enc))
			return 0
		}
		_, _ = fmt.Fprintf(stdout, "Backup written: %s (%.1f KB, sha256=%s, pruned=%d)\n",
			res.LatestPath, float64(res.SizeBytes)/1024.0, res.SHA256[:12], res.PrunedSnapshots)
		return 0

	case "restore":
		fs := flag.NewFlagSet("h2go db restore", flag.ContinueOnError)
		fs.SetOutput(stderr)
		cfgPath := fs.String("config", "", "Path to charness.json")
		dbFlag := fs.String("db", "", "Target SQLite database path override")
		fromPath := fs.String("from", "", "Source snapshot .db path (defaults to <db_backup_dir>/h2go-latest.db, falling back to charness-latest.db)")
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			return 2
		}
		projCfg, baseDir, _, err := loadCLIProjectConfig(*cfgPath)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		rt := projCfg.ToRuntime(baseDir)
		target := config.ResolveDBPath(*dbFlag, "", projCfg, baseDir, "")
		src := strings.TrimSpace(*fromPath)
		if src == "" {
			src = filepath.Join(rt.DBBackupDir, "h2go-latest.db")
			if _, sErr := os.Stat(src); errors.Is(sErr, os.ErrNotExist) {
				legacy := filepath.Join(rt.DBBackupDir, "charness-latest.db")
				if _, lErr := os.Stat(legacy); lErr == nil {
					src = legacy
				}
			}
		} else {
			src = config.ResolveHomeOrConfigPath("", src)
		}
		if err := store.RestoreFrom(ctx, src, target); err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		_, _ = fmt.Fprintf(stdout, "Restored verified SQLite snapshot %s -> %s\n", src, target)
		return 0

	case "lessons":
		fs := flag.NewFlagSet("h2go db lessons", flag.ContinueOnError)
		fs.SetOutput(stderr)
		cfgPath := fs.String("config", "", "Path to charness.json")
		dbFlag := fs.String("db", "", "SQLite database path override")
		domain := fs.String("domain", "", "Filter by domain")
		query := fs.String("query", "", "FTS5 search terms")
		verdict := fs.String("verdict", "", "Filter by verdict (e.g., helped)")
		limit := fs.Int("limit", 10, "Maximum results")
		asJSON := fs.Bool("json", false, "Emit JSON output")
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			return 2
		}
		st, _, _, err := openCLIStore(*cfgPath, *dbFlag, "")
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		defer func() { _ = st.Close() }()
		hits, err := st.SearchLessons(ctx, store.LessonSearchOptions{
			Domain:  *domain,
			Verdict: *verdict,
			Query:   *query,
			Limit:   *limit,
		})
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		if *asJSON {
			enc, _ := json.MarshalIndent(hits, "", "  ")
			_, _ = fmt.Fprintln(stdout, string(enc))
			return 0
		}
		if len(hits) == 0 {
			_, _ = fmt.Fprintln(stdout, "No matching lessons found.")
			return 0
		}
		for _, h := range hits {
			_, _ = fmt.Fprintf(stdout, "[%s] (%s / %s / %s) %s\n  lesson: %s\n",
				h.LessonID, h.Domain, h.Verdict, h.ConfidenceLevel, h.SourceTask, h.Lesson)
		}
		return 0

	default:
		_, _ = fmt.Fprintf(stderr, "h2go db: unknown subcommand %q (expected migrate, status, backup, restore, lessons)\n", sub)
		return 2
	}
}
