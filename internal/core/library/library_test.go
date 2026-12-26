package library_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/bdkaizer/cine-harness2go/internal/core/library"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
)

func TestLibraryCausalPrefixAndModeIsolation(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	surf := tree.AgySurface()

	aggLib := library.New(filepath.Join(root, "agg"), "accounting", surf)
	seqLib := library.New(filepath.Join(root, "seq"), "accounting", surf)

	if aggLib.ContextDir() != "" {
		t.Fatalf("empty library should return empty ContextDir")
	}

	// NO_ENTRY (missing cue/lesson/evidence) must not write anything.
	noEntryDir, err := aggLib.Add("ledger-0", tree.Tree{"system.md": "base"}, library.AddOptions{
		Label:      "agg1",
		Experience: &library.Experience{Edits: "component: system.md"},
	})
	if err != nil || noEntryDir != "" || aggLib.Exists() {
		t.Fatalf("NO_ENTRY should not enter library: dir=%q err=%v exists=%v", noEntryDir, err, aggLib.Exists())
	}

	// Add task 1 and task 2 to aggLib, and task 1 to seqLib.
	exp1 := &library.Experience{
		Cue:        "when signed credits appear in a ledger CSV",
		Lesson:     "preserve negative signs in scripts/summarize.go",
		Evidence:   "inv1 vs base1 trajectory contrast",
		Confidence: "high",
	}
	if _, err := aggLib.Add("ledger-1", tree.Tree{"system.md": "agg-t1", "scripts/summarize.go": "package main\nfunc main() {}\n"}, library.AddOptions{
		Why:        "Matched signed sum.",
		Label:      "agg1",
		RunID:      "demo-agy-agg2/ledger-1/agg1",
		Experience: exp1,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := aggLib.Add("ledger-2", tree.Tree{"system.md": "agg-t2"}, library.AddOptions{
		Label:      "agg2",
		Experience: exp1,
	}); err != nil {
		t.Fatal(err)
	}

	// Mode isolation: seqLib must still be empty.
	if seqEntries, err := seqLib.Entries(); err != nil || len(seqEntries) != 0 {
		t.Fatalf("seqLib saw aggLib entries: %v, err=%v", seqEntries, err)
	}

	// Causal prefix pruning before re-running ledger-2: Retain(["ledger-1"]) drops ledger-2!
	if err := aggLib.Retain([]string{"ledger-1"}); err != nil {
		t.Fatal(err)
	}
	gotEntries, err := aggLib.Entries()
	if err != nil || !reflect.DeepEqual(gotEntries, []string{"ledger-1"}) {
		t.Fatalf("after Retain([ledger-1]), entries = %v, err=%v", gotEntries, err)
	}
	if aggLib.ContextDir() == "" {
		t.Fatalf("non-empty library should expose ContextDir")
	}

	idxBytes, err := os.ReadFile(aggLib.IndexPath())
	if err != nil {
		t.Fatal(err)
	}
	idxText := string(idxBytes)
	if !strings.Contains(idxText, "ledger-1") || strings.Contains(idxText, "ledger-2") {
		t.Fatalf("INDEX.md not updated after Retain:\n%s", idxText)
	}

	// Grader verdict tripwire on Experience/Why must reject tainted reflection.
	if _, err := seqLib.Add("ledger-1", tree.Tree{"system.md": "ok"}, library.AddOptions{
		Why:        `{"pass_rate": 0.95}`,
		Experience: exp1,
	}); err == nil {
		t.Fatalf("expected grader verdict in Why to be rejected")
	}
}

func TestConcurrentSharedDomainLibrarySnapshotAndGating(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	lib := library.New(root, "concurrency", tree.AgySurface())
	ctx := context.Background()

	exp := &library.Experience{
		Cue:        "when fixing data races in Go packages",
		Lesson:     "run go test -race on affected packages before finishing",
		Evidence:   "inv1 caught mutex race missed by base1",
		Confidence: "high",
	}

	// Unverified entry must be skipped when RequireVerified=true.
	if dir, err := lib.AddCtx(ctx, "unverified-1", tree.Tree{"system.md": "skip"}, library.AddOptions{
		Label:           "agg1",
		Experience:      exp,
		RequireVerified: true,
		Verified:        false,
	}); err != nil || dir != "" {
		t.Fatalf("expected unverified entry to be gated out, got (%q, %v)", dir, err)
	}

	// Simulate 8 parallel issue workers reading snapshots and writing verified entries concurrently.
	const nWorkers = 8
	var wg sync.WaitGroup
	errCh := make(chan error, nWorkers*2)
	for i := range nWorkers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			snapDir := filepath.Join(t.TempDir(), fmt.Sprintf("snap-%d", idx))
			if _, err := lib.SnapshotTo(ctx, snapDir); err != nil {
				errCh <- err
				return
			}
			tid := fmt.Sprintf("issue-%02d", idx)
			if _, err := lib.AddCtx(ctx, tid, tree.Tree{"system.md": fmt.Sprintf("worker-%d", idx)}, library.AddOptions{
				Label:           "work",
				Experience:      exp,
				RequireVerified: true,
				Verified:        true,
			}); err != nil {
				errCh <- err
				return
			}
			if _, _, err := lib.LatestHarness(ctx); err != nil {
				errCh <- err
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent shared library error: %v", err)
	}

	entries, err := lib.Entries()
	if err != nil || len(entries) != nWorkers {
		t.Fatalf("expected %d entries after concurrent writes, got %d (%v)", nWorkers, len(entries), err)
	}
	latestTree, latestSlug, err := lib.LatestHarness(ctx)
	if err != nil || latestSlug == "" || len(latestTree) == 0 {
		t.Fatalf("LatestHarness failed: tree=%v slug=%q err=%v", latestTree, latestSlug, err)
	}

	finalSnap := filepath.Join(t.TempDir(), "final-snap")
	copied, err := lib.SnapshotTo(ctx, finalSnap)
	if err != nil || !copied {
		t.Fatalf("SnapshotTo failed: copied=%v err=%v", copied, err)
	}
	if _, err := os.Stat(filepath.Join(finalSnap, ".lock")); !os.IsNotExist(err) {
		t.Fatalf(".lock file must not be copied into worker snapshot")
	}
	if _, err := os.Stat(filepath.Join(finalSnap, "INDEX.md")); err != nil {
		t.Fatalf("expected INDEX.md in snapshot: %v", err)
	}
}
