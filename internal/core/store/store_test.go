package store

import (
	"context"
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
