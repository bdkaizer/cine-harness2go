package store

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestRestoreFromSidecarFailClosedAndPruneStrictPattern(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "h2go.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertDispatch(ctx, VMDispatchRecord{
		DispatchID: "vm-20261228-001",
		Repo:       "demo",
		Branch:     "fix/x",
	}); err != nil {
		t.Fatal(err)
	}

	backupDir := filepath.Join(tmp, "backups")
	res, err := st.BackupTo(ctx, backupDir, 1)
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	// S1-18: Manual file and legacy charness-*.db snapshots must NOT be pruned.
	manualPath := filepath.Join(backupDir, "h2go-manual.db")
	if err := os.WriteFile(manualPath, []byte("manual"), 0o600); err != nil {
		t.Fatal(err)
	}
	legacySnap := filepath.Join(backupDir, "charness-20250101-000000Z.db")
	if err := os.WriteFile(legacySnap, []byte("legacy"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Create an older h2go timestamped snapshot so keep=1 prunes only the older h2go one.
	oldSnap := filepath.Join(backupDir, "h2go-20250101-000000Z.db")
	if err := os.WriteFile(oldSnap, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	pruned := pruneOldSnapshots(backupDir, 1)
	if pruned != 1 {
		t.Fatalf("pruned = %d, want 1", pruned)
	}
	if _, err := os.Stat(manualPath); err != nil {
		t.Fatalf("manual snapshot was erroneously deleted: %v", err)
	}
	if _, err := os.Stat(legacySnap); err != nil {
		t.Fatalf("legacy charness snapshot was erroneously deleted: %v", err)
	}
	if _, err := os.Stat(oldSnap); !os.IsNotExist(err) {
		t.Fatalf("expected old timestamped snapshot to be pruned")
	}

	// S1-14: Empty .sha256 sidecar must fail closed.
	emptySidecar := res.SnapshotPath + ".sha256"
	if err := os.WriteFile(emptySidecar, []byte("   \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	restoreTarget := filepath.Join(tmp, "restored.db")
	if err := RestoreFrom(ctx, res.SnapshotPath, restoreTarget); err == nil {
		t.Fatalf("expected error on empty .sha256 sidecar, got nil")
	}

	// Remove bad sidecar and verify clean restore succeeds.
	_ = os.Remove(emptySidecar)
	if err := RestoreFrom(ctx, res.SnapshotPath, restoreTarget); err != nil {
		t.Fatalf("RestoreFrom failed after removing bad sidecar: %v", err)
	}
}

func TestAllocateAndInsertDispatchConcurrentNoCollision(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	st, err := Open(filepath.Join(tmp, "concurrent.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	day := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	const workers = 8
	var (
		wg  sync.WaitGroup
		mu  sync.Mutex
		ids = make(map[string]bool, workers)
	)
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec, aErr := st.AllocateAndInsertDispatch(ctx, day, VMDispatchRecord{
				Repo:   "demo",
				Branch: "fix/concurrent",
			})
			if aErr != nil {
				errs <- aErr
				return
			}
			mu.Lock()
			ids[rec.DispatchID] = true
			mu.Unlock()
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatalf("AllocateAndInsertDispatch error: %v", e)
	}
	if len(ids) != workers {
		t.Fatalf("unique allocated IDs = %d, want %d (ids=%v)", len(ids), workers, ids)
	}
}

func TestMigrateLegacyDBVacuumInto(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	legacyPath := filepath.Join(tmp, "charness.db")
	targetPath := filepath.Join(tmp, "h2go.db")

	// Seed legacy charness.db in WAL mode with a dispatch record.
	st, err := Open(legacyPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertDispatch(ctx, VMDispatchRecord{
		DispatchID: "vm-20261231-099",
		Repo:       "cine-fx",
		Branch:     "feat/migrate-test",
	}); err != nil {
		t.Fatal(err)
	}
	// Leave open briefly or close after write; VACUUM INTO preserves WAL frames cleanly.
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	migrated, err := MigrateLegacyDB(ctx, legacyPath, targetPath)
	if err != nil {
		t.Fatalf("MigrateLegacyDB: %v", err)
	}
	if !migrated {
		t.Fatalf("expected migrated=true")
	}
	// Legacy file must remain intact.
	if _, err := os.Stat(legacyPath); err != nil {
		t.Fatalf("legacy db was removed: %v", err)
	}
	// Re-running migration when target exists must be a no-op.
	migrated2, err := MigrateLegacyDB(ctx, legacyPath, targetPath)
	if err != nil || migrated2 {
		t.Fatalf("second MigrateLegacyDB = (%v, %v), want (false, nil)", migrated2, err)
	}
	// Verify migrated target DB contains the seeded dispatch.
	newSt, err := Open(targetPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = newSt.Close() }()
	got, err := newSt.GetDispatch(ctx, "vm-20261231-099")
	if err != nil || got.Repo != "cine-fx" || got.Branch != "feat/migrate-test" {
		t.Fatalf("migrated dispatch = (%+v, %v)", got, err)
	}
}
