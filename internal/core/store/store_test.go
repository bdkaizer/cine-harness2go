package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOpenRejectsDriveMountPaths(t *testing.T) {
	t.Parallel()
	bad := []string{
		"/home/wdk/gdrive/gem/git/charness.db",
		"/mnt/g/My Drive/gem/git/charness.db",
		"/tmp/My Drive/test/charness.db",
	}
	for _, p := range bad {
		if !IsDrivePath(p) {
			t.Errorf("IsDrivePath(%q) = false, want true", p)
		}
		if _, err := Open(p); !errors.Is(err, ErrDriveMountPath) {
			t.Errorf("Open(%q) err = %v, want ErrDriveMountPath", p, err)
		}
	}
}

func TestStoreCRUDFTS5AndBackupRestore(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "charness.db")

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	score := 98.5
	cov := 96.8
	ciOK := true
	if err := st.UpsertRun(ctx, RunRecord{
		RunID:        "work-cine-fx-v2",
		Kind:         "work",
		Origin:       "local-work",
		Suite:        "cine-fx",
		Mode:         "fast",
		SolverModel:  "gemini-helium-medium",
		TasksTotal:   4,
		TasksGraded:  4,
		MeanScorePct: &score,
		MeanCovPct:   &cov,
		DurationSec:  398.0,
	}); err != nil {
		t.Fatalf("UpsertRun: %v", err)
	}

	if err := st.UpsertTaskResult(ctx, TaskResultRecord{
		RunID:        "work-cine-fx-v2",
		TaskID:       "fx2-geopose",
		Label:        "fast",
		Domain:       "fx-math",
		Repo:         "cine-fx",
		Branch:       "feat/v2-fx2-geopose",
		BaseSHA:      "d7748d1",
		PatchText:    "diff --git a/a.go b/a.go\n",
		Chosen:       true,
		OK:           true,
		Graded:       true,
		AllPass:      true,
		NPassed:      41,
		NCriteria:    41,
		ScorePct:     &score,
		CIOK:         &ciOK,
		CoveragePct:  &cov,
		ChangedFiles: []string{"pkg/geopose/geopose.go"},
	}); err != nil {
		t.Fatalf("UpsertTaskResult: %v", err)
	}

	// Lessons + FTS5 ranking
	if err := st.UpsertLesson(ctx, LessonRecord{
		LessonID:        "l-geopose-1",
		Suite:           "cine-fx",
		Domain:          "fx-math",
		SourceTask:      "fx2-geopose",
		Component:       "skills/go-numeric-transforms/SKILL.md",
		Verdict:         "helped",
		ConfidenceLevel: "high",
		Cue:             "invertible WGS-84 ECEF polar singularity Bowring overflow",
		Lesson:          "Test exact polar axis directly in inverse domain and use overflow-safe Bowring scaling",
		Evidence:        "100% coverage on Pass 1",
	}); err != nil {
		t.Fatalf("UpsertLesson 1: %v", err)
	}
	if err := st.UpsertLesson(ctx, LessonRecord{
		LessonID:        "l-cli-1",
		Suite:           "cine-replay",
		Domain:          "cli-tools",
		SourceTask:      "gem-pack",
		Component:       "skills/go-cli-git-workflow/SKILL.md",
		Verdict:         "helped",
		ConfidenceLevel: "medium",
		Cue:             "flag.FlagSet.Visit empty flag vs omitted flag",
		Lesson:          "Use Visit() to distinguish omitted flags from explicit empty strings",
		Evidence:        "31/31 tests pass",
	}); err != nil {
		t.Fatalf("UpsertLesson 2: %v", err)
	}

	hits, err := st.SearchLessons(ctx, LessonSearchOptions{
		Domain:     "fx-math",
		Query:      "Bowring polar ECEF singularity!",
		OnlyHelped: true,
		Limit:      5,
	})
	if err != nil {
		t.Fatalf("SearchLessons: %v", err)
	}
	if len(hits) != 1 || hits[0].LessonID != "l-geopose-1" {
		t.Fatalf("SearchLessons = %+v, want [l-geopose-1]", hits)
	}

	// VM dispatches lifecycle
	id1, err := st.NextDispatchID(ctx, time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC))
	if err != nil || id1 != "vm-20261225-001" {
		t.Fatalf("NextDispatchID = (%q, %v), want vm-20261225-001", id1, err)
	}
	if err := st.UpsertDispatch(ctx, VMDispatchRecord{
		DispatchID:   id1,
		Repo:         "cine-fx",
		Domain:       "fx-math",
		Branch:       "feat/fx5-lens",
		BaseSHA:      "ce1555c",
		UseSpannerCG: true,
		PromptText:   "Implement lens distortion model",
		Status:       "packed",
	}); err != nil {
		t.Fatalf("UpsertDispatch: %v", err)
	}
	id2, err := st.NextDispatchID(ctx, time.Date(2026, 12, 25, 10, 5, 0, 0, time.UTC))
	if err != nil || id2 != "vm-20261225-002" {
		t.Fatalf("NextDispatchID 2 = (%q, %v), want vm-20261225-002", id2, err)
	}

	// Promotions & Web jobs
	if err := st.UpsertPromotion(ctx, PromotionRecord{
		ProposalID: "promo-1",
		Status:     "applied",
		Mode:       "direct",
		Valid:      true,
	}); err != nil {
		t.Fatalf("UpsertPromotion: %v", err)
	}
	if err := st.UpsertPromotionLedger(ctx, PromotionLedgerRecord{
		Action:     "apply",
		ProposalID: "promo-1",
		LessonIDs:  []string{"l-geopose-1"},
	}); err != nil {
		t.Fatalf("UpsertPromotionLedger: %v", err)
	}
	if err := st.UpsertWebJob(ctx, WebJobRecord{
		JobID:  "job-1",
		Kind:   "eval",
		Args:   []string{"eval", "list"},
		Status: "ok",
		Logs:   []string{"line 1", "line 2"},
	}); err != nil {
		t.Fatalf("UpsertWebJob: %v", err)
	}

	// Backup via VACUUM INTO + restore + integrity check
	backupDir := filepath.Join(tmp, "backups")
	bres, err := st.BackupTo(ctx, backupDir, 3)
	if err != nil {
		t.Fatalf("BackupTo: %v", err)
	}
	if bres.SizeBytes == 0 || bres.SHA256 == "" {
		t.Fatalf("unexpected backup result: %+v", bres)
	}
	if _, err := os.Stat(bres.LatestPath); err != nil {
		t.Fatalf("missing latest backup: %v", err)
	}

	restoredPath := filepath.Join(tmp, "restored", "charness.db")
	if err := RestoreFrom(ctx, bres.LatestPath, restoredPath); err != nil {
		t.Fatalf("RestoreFrom: %v", err)
	}
	st2, err := Open(restoredPath)
	if err != nil {
		t.Fatalf("Open restored: %v", err)
	}
	defer func() { _ = st2.Close() }()

	stats, err := st2.Stats(ctx)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if stats.Runs != 1 || stats.TaskResults != 1 || stats.Lessons != 1+1 || stats.VMDispatches != 1 || stats.Promotions != 1 || stats.PromotionLedger != 1 || stats.WebJobs != 1 {
		t.Fatalf("unexpected restored stats: %+v", stats)
	}
}

func TestStoreV1ToV2MigrationBackupAndFindingsCRUD(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "legacy_v1.db")

	// Seed a pure v1 schema database directly.
	rawDB, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	if _, err := rawDB.ExecContext(ctx, schemaV1SQL); err != nil {
		t.Fatalf("exec v1: %v", err)
	}
	if _, err := rawDB.ExecContext(ctx, `INSERT INTO schema_migrations(version, applied_at) VALUES (1, '2026-12-24T00:00:00Z')`); err != nil {
		t.Fatalf("insert v1 migration: %v", err)
	}
	if _, err := rawDB.ExecContext(ctx, `INSERT INTO runs(run_id, kind, origin, updated_at) VALUES ('r1', 'work', 'local-work', '2026-12-24T00:00:00Z')`); err != nil {
		t.Fatalf("insert legacy run: %v", err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatalf("close legacy db: %v", err)
	}

	// Open triggers v1 -> v2 migration and creates legacy_v1.db.v1.bak.
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open(v1->v2): %v", err)
	}
	defer func() { _ = st.Close() }()

	if fi, err := os.Stat(dbPath + ".v1.bak"); err != nil || fi.Size() == 0 {
		t.Fatalf("expected non-empty pre-migration backup %s.v1.bak, err=%v", dbPath, err)
	}

	stats, err := st.Stats(ctx)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if stats.SchemaVersion != 4 || stats.Runs != 1 {
		t.Fatalf("unexpected v3 stats: %+v", stats)
	}

	// Verify component_usage & lesson_usage CRUD.
	if err := st.ReplaceTaskComponentUsage(ctx, "r1", "task-a", "fast", []ComponentUsageRecord{
		{ComponentPath: "skills/go-diff-audit/SKILL.md", Kind: "skill", CallCount: 1, FirstStep: 4, HarnessFP: "abc123"},
		{ComponentPath: "scripts/diff_summary.go", Kind: "script", CallCount: 2, FirstStep: 6, HarnessFP: "abc123"},
	}); err != nil {
		t.Fatalf("ReplaceTaskComponentUsage: %v", err)
	}
	if err := st.ReplaceTaskLessonUsage(ctx, "r1", "task-a", "fast", "activated_component", []LessonUsageRecord{
		{LessonID: "l-1", ProposalID: "promo-1", ComponentPath: "skills/go-diff-audit/SKILL.md", UsageKind: "activated_component", CallCount: 1},
	}); err != nil {
		t.Fatalf("ReplaceTaskLessonUsage: %v", err)
	}
	cu, err := st.ListComponentUsage(ctx, UsageFilter{RunID: "r1"})
	if err != nil || len(cu) != 2 {
		t.Fatalf("ListComponentUsage: (%+v, %v)", cu, err)
	}
	lu, err := st.ListLessonUsage(ctx, UsageFilter{LessonID: "l-1"})
	if err != nil || len(lu) != 1 {
		t.Fatalf("ListLessonUsage: (%+v, %v)", lu, err)
	}

	// Verify findings CRUD and replacement semantics.
	err = st.ReplaceTaskFindings(ctx, "r1", "task-a", "fast", []JudgeFindingRecord{
		{
			Layer:      "static",
			Axis:       "static",
			RuleID:     "AP-01",
			Severity:   "blocking",
			FilePath:   "pkg/foo.go",
			LineNum:    42,
			Title:      "TOCTOU close",
			Detail:     "double close hazard",
			TestStatus: "not_run",
		},
		{
			Layer:      "fail_first",
			Axis:       "concurrency_shutdown",
			RuleID:     "JF-01",
			Severity:   "blocking",
			FilePath:   "pkg/foo.go",
			LineNum:    88,
			Title:      "Race on stop",
			TestName:   "TestJudgeAdversarialStopRace",
			TestStatus: "failed_repro",
			TestOutput: "DATA RACE",
		},
	})
	if err != nil {
		t.Fatalf("ReplaceTaskFindings: %v", err)
	}

	got, err := st.ListFindings(ctx, FindingFilter{RunID: "r1"})
	if err != nil {
		t.Fatalf("ListFindings: %v", err)
	}
	if len(got) != 2 || got[0].Layer != "fail_first" || got[1].RuleID != "AP-01" {
		t.Fatalf("unexpected findings order/content: %+v", got)
	}

	// Replace with 1 item removes prior stale item.
	if err := st.ReplaceTaskFindings(ctx, "r1", "task-a", "fast", got[:1]); err != nil {
		t.Fatalf("ReplaceTaskFindings shrink: %v", err)
	}
	got2, err := st.ListFindings(ctx, FindingFilter{RunID: "r1", TestStatus: "failed_repro"})
	if err != nil || len(got2) != 1 {
		t.Fatalf("ListFindings after shrink: (%+v, %v)", got2, err)
	}
}

func TestBrokerMessagesIdempotent(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	ctx := context.Background()
	m := MessageRecord{EnvelopeID: "env-1", SessionID: "sess", Seq: 1, SentAt: "2026-12-29T00:00:00Z",
		Sender: "orch", SenderRole: "orchestrator", Recipient: "w1", RecipientRole: "worker", Kind: "task", Ref: "ev-1"}
	for i, want := range []bool{true, false} {
		got, err := s.InsertMessage(ctx, m)
		if err != nil || got != want {
			t.Fatalf("insert %d: got %v err %v", i, got, err)
		}
	}
	if _, err := s.InsertMessage(ctx, MessageRecord{EnvelopeID: "x"}); err == nil {
		t.Fatal("missing fields must fail")
	}
	msgs, err := s.ListMessages(ctx, "sess", 0)
	if err != nil || len(msgs) != 1 || msgs[0].Ref != "ev-1" {
		t.Fatalf("list: %+v %v", msgs, err)
	}
}

func TestV3ToV4MigrationAddsBrokerMessages(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v3.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	// Rewind to a v3 database.
	if _, err := s.DB().ExecContext(ctx, `DROP TABLE broker_messages; DELETE FROM schema_migrations WHERE version = 4`); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	var n int
	if err := s.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE version = 4`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("v4 not recorded: n=%d err=%v", n, err)
	}
	if _, err := s.InsertMessage(ctx, MessageRecord{EnvelopeID: "e", SessionID: "s", Sender: "a", Recipient: "b", Kind: "task"}); err != nil {
		t.Fatalf("broker_messages missing after upgrade: %v", err)
	}
}
