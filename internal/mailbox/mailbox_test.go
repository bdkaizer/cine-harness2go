package mailbox

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/atif"
	"github.com/bdkaizer/cine-harness2go/internal/preflight"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func newMB(t *testing.T) (*Mailbox, *clock) {
	t.Helper()
	c := &clock{t: time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)}
	mb, err := Open(t.TempDir(), c.now)
	if err != nil {
		t.Fatal(err)
	}
	return mb, c
}

func post(t *testing.T, mb *Mailbox, id string) {
	t.Helper()
	if err := mb.Post(Task{TaskID: id, Repo: "cine-tools", Title: "t " + id, Brief: "do " + id, LeaseSeconds: 600}); err != nil {
		t.Fatal(err)
	}
}

func TestPostValidation(t *testing.T) {
	mb, _ := newMB(t)
	post(t, mb, "task-1")
	for i, tk := range []Task{
		{TaskID: "task-1", Repo: "cine-tools", Brief: "x"},
		{TaskID: "../x", Repo: "cine-tools", Brief: "x"},
		{TaskID: "a", Repo: "Bad Repo", Brief: "x"},
		{TaskID: "b", Repo: "cine-tools", Brief: ""},
		{TaskID: "c", Repo: "cine-tools", Brief: strings.Repeat("x", MaxBriefBytes+1)},
		{TaskID: "d", Repo: "cine-tools", Brief: "x", LeaseSeconds: -1},
	} {
		if err := mb.Post(tk); err == nil {
			t.Errorf("case %d accepted", i)
		}
	}
	if err := mb.Post(Task{TaskID: "task-1", Repo: "cine-tools", Brief: "x"}); !errors.Is(err, ErrTaskExists) {
		t.Fatalf("want ErrTaskExists, got %v", err)
	}
}

func TestClaimExclusiveExpiryAndReclaim(t *testing.T) {
	mb, c := newMB(t)
	post(t, mb, "task-a")
	post(t, mb, "task-b")
	ta, _, err := mb.Claim("", "s1", "gram")
	if err != nil || ta.TaskID != "task-a" {
		t.Fatalf("first claim: %v %v", ta.TaskID, err)
	}
	tb, _, err := mb.Claim("", "s2", "vm")
	if err != nil || tb.TaskID != "task-b" {
		t.Fatalf("second claim should skip held task: %v %v", tb.TaskID, err)
	}
	if _, _, err := mb.Claim("", "s3", "vm"); !errors.Is(err, ErrNoTask) {
		t.Fatalf("want ErrNoTask, got %v", err)
	}
	if _, _, err := mb.Claim("task-a", "s3", "vm"); !errors.Is(err, ErrLeaseHeld) {
		t.Fatalf("want ErrLeaseHeld, got %v", err)
	}
	// s1 keeps its lease alive; s2 lets task-b lapse.
	c.advance(5 * time.Minute)
	if _, err := mb.Renew("task-a", "s1"); err != nil {
		t.Fatal(err)
	}
	c.advance(6 * time.Minute)
	if _, err := mb.Renew("task-b", "s2"); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("expired renew must fail, got %v", err)
	}
	if _, err := mb.Renew("task-a", "s2"); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("foreign renew must fail, got %v", err)
	}
	got, l, err := mb.Claim("", "s3", "vm")
	if err != nil || got.TaskID != "task-b" || l.SessionID != "s3" {
		t.Fatalf("expired task must be reclaimable: %v %+v %v", got.TaskID, l, err)
	}
	st, err := mb.Statuses()
	if err != nil || len(st) != 2 || st[0].State != "leased" || st[1].Lease.SessionID != "s3" || st[0].Task.Brief != "" {
		t.Fatalf("statuses: %+v %v", st, err)
	}
	if _, err := mb.Release("task-b", "s3"); err != nil {
		t.Fatal(err)
	}
	if _, err := mb.Release("task-b", "s3"); !errors.Is(err, ErrLeaseLost) {
		t.Fatal("double release must fail")
	}
	if _, _, err := mb.Claim("task-b", "s4", "vm"); err != nil {
		t.Fatalf("released task must be reclaimable: %v", err)
	}
	if err := mb.Complete("task-b"); err != nil {
		t.Fatal(err)
	}
	if _, err := mb.Task("task-b"); !errors.Is(err, ErrTaskMissing) {
		t.Fatalf("completed task must be gone: %v", err)
	}
}

func TestConcurrentClaimsSingleWinner(t *testing.T) {
	mb, _ := newMB(t)
	post(t, mb, "only")
	var wg sync.WaitGroup
	var mu sync.Mutex
	winners := 0
	for i := range 16 {
		wg.Go(func() {
			if _, _, err := mb.Claim("only", "s"+string(rune('a'+i)), "h"); err == nil {
				mu.Lock()
				winners++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if winners != 1 {
		t.Fatalf("want exactly 1 lease holder, got %d", winners)
	}
}

func TestSessionBeatsSummaryAndFinish(t *testing.T) {
	mb, c := newMB(t)
	post(t, mb, "task-1")
	env := &atif.Environment{OS: "linux", VCS: &atif.VCSInfo{System: "git", Branch: "feat/x"}}
	s, task, err := mb.StartSession("", "vm-1", "gemvm", atif.AgentMetadata{Name: "gemini-vm", Role: "worker"}, env)
	if err != nil || task.TaskID != "task-1" {
		t.Fatalf("start: %v", err)
	}
	for i := 1; i <= 4; i++ {
		c.advance(time.Minute)
		sum, err := s.Beat("step "+string(rune('0'+i)), 2)
		if err != nil {
			t.Fatal(err)
		}
		if sum.TotalBeats != i || len(sum.Recent) != min(i, 2) || sum.Recent[len(sum.Recent)-1].N != i {
			t.Fatalf("beat %d summary: %+v", i, sum)
		}
	}
	if _, err := s.Beat(strings.Repeat("x", MaxStatusBytes+1), 1); !errors.Is(err, ErrInvalid) {
		t.Fatal("oversize status must fail")
	}
	// A resumed handle (next CLI invocation) sees the same history.
	r, err := mb.ResumeSession("task-1", "vm-1")
	if err != nil {
		t.Fatal(err)
	}
	patch := filepath.Join(t.TempDir(), "x.patch")
	if err := os.WriteFile(patch, []byte("From abc Mon Sep 17 00:00:00 2001\nSubject: x\n\ndiff --git a/a b/a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	zero := 0
	status, err := r.Finish(patch, &zero, "done")
	if err != nil || status != "completed" {
		t.Fatalf("finish: %s %v", status, err)
	}
	if _, err := os.Stat(r.PatchPath()); err != nil {
		t.Fatal("patch not stored")
	}
	if _, err := r.Beat("late", 1); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("beat after finish must fail: %v", err)
	}
	// The journal consolidates into a completed trajectory with 1 user + 4 heartbeat steps + ci.
	doc, err := mb.ReadSessionJournal("vm-1")
	if err != nil {
		t.Fatal(err)
	}
	_, recs, err := atif.Consolidate(doc, atif.ConsolidateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var traj *atif.Trajectory
	steps := 0
	for _, rec := range recs {
		if rec.Trajectory != nil {
			traj = rec.Trajectory
		}
		if rec.Step != nil {
			steps++
		}
	}
	if traj == nil || traj.Status != "completed" || traj.Agent.Name != "gemini-vm" || traj.Environments[0].VCS.Branch != "feat/x" || steps != 6 {
		t.Fatalf("consolidated session wrong: steps=%d traj=%+v", steps, traj)
	}
	ids, err := mb.SessionIDs()
	if err != nil || len(ids) != 1 || ids[0] != "vm-1" {
		t.Fatalf("session ids: %v %v", ids, err)
	}
}

func TestFinishFailureModes(t *testing.T) {
	mb, c := newMB(t)
	post(t, mb, "task-1")
	s, _, err := mb.StartSession("task-1", "vm-1", "h", atif.AgentMetadata{Name: "n"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	notPatch := filepath.Join(t.TempDir(), "x.txt")
	if err := os.WriteFile(notPatch, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Finish(notPatch, nil, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("non-patch must be rejected: %v", err)
	}
	link := filepath.Join(t.TempDir(), "l.patch")
	if err := os.Symlink(notPatch, link); err == nil {
		if _, err := s.Finish(link, nil, ""); !errors.Is(err, ErrInvalid) {
			t.Fatalf("symlinked patch must be rejected: %v", err)
		}
	}
	one := 1
	if status, err := s.Finish("", &one, "ci red"); err != nil || status != "failed" {
		t.Fatalf("failed finish: %s %v", status, err)
	}
	post(t, mb, "task-2")
	s2, _, err := mb.StartSession("task-2", "vm-2", "h", atif.AgentMetadata{Name: "n"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.advance(time.Hour)
	if _, err := s2.Finish("", nil, ""); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("finish after expiry must fail: %v", err)
	}
	if _, err := mb.ResumeSession("task-2", "nope"); !errors.Is(err, ErrInvalid) {
		t.Fatal("resume without journal must fail")
	}
}

func TestConcurrentReclaimOfExpiredLeaseSingleWinner(t *testing.T) {
	for round := range 20 {
		mb, c := newMB(t)
		post(t, mb, "only")
		if _, _, err := mb.Claim("only", "old", "h"); err != nil {
			t.Fatal(err)
		}
		c.advance(time.Hour) // lease expired; everyone races to reclaim
		var wg sync.WaitGroup
		var mu sync.Mutex
		var winners []string
		for i := range 8 {
			sid := "r" + string(rune('a'+i))
			wg.Go(func() {
				if _, _, err := mb.Claim("only", sid, "h"); err == nil {
					mu.Lock()
					winners = append(winners, sid)
					mu.Unlock()
				}
			})
		}
		wg.Wait()
		if len(winners) != 1 {
			t.Fatalf("round %d: want 1 winner, got %v", round, winners)
		}
		l, _, _ := mb.Lease("only")
		if l.SessionID != winners[0] {
			t.Fatalf("round %d: lease file holder %s != winner %s", round, l.SessionID, winners[0])
		}
		// The stale holder can no longer renew over the winner's lease.
		if _, err := mb.Renew("only", "old"); !errors.Is(err, ErrLeaseLost) {
			t.Fatalf("stale holder renewed: %v", err)
		}
	}
}

func TestLeaseLockHeldAndCrashRelease(t *testing.T) {
	mb, _ := newMB(t)
	post(t, mb, "t1")
	// A leftover lock file from a crashed holder (no flock held) never blocks.
	lock := filepath.Join(mb.Root(), "leases", "t1.lock")
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := mb.Claim("t1", "s1", "h"); err != nil {
		t.Fatalf("leftover lock file must not block: %v", err)
	}
	// A live holder blocks other lease operations until it releases.
	held := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- mb.withLeaseLock("t1", func() error {
			close(held)
			<-release
			return nil
		})
	}()
	<-held
	start := time.Now()
	go func() {
		time.Sleep(50 * time.Millisecond)
		close(release)
	}()
	if _, err := mb.Renew("t1", "s1"); err != nil {
		t.Fatalf("renew after holder releases: %v", err)
	}
	if time.Since(start) < 40*time.Millisecond {
		t.Fatal("renew did not wait for the lock holder")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := mb.Complete("t1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(lock); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("lock file not removed on complete")
	}
}

func TestSymlinkedEntriesRejected(t *testing.T) {
	mb, _ := newMB(t)
	post(t, mb, "t1")
	outside := t.TempDir()
	if err := os.Symlink(outside, mb.SessionDir("evil")); err != nil {
		t.Skip("symlinks unsupported")
	}
	if _, _, err := mb.StartSession("t1", "evil", "h", atif.AgentMetadata{Name: "n"}, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("symlinked session dir must be rejected: %v", err)
	}
	if _, err := mb.ReadSessionJournal("evil"); err == nil {
		t.Fatal("reading through symlinked session dir must fail")
	}
	taskLink := filepath.Join(mb.Root(), "tasks", "t2.json")
	if err := os.Symlink(filepath.Join(mb.Root(), "tasks", "t1.json"), taskLink); err != nil {
		t.Fatal(err)
	}
	if _, err := mb.Task("t2"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("symlinked task file must be rejected: %v", err)
	}
}

func TestFinishRetryIsIdempotent(t *testing.T) {
	mb, _ := newMB(t)
	post(t, mb, "t1")
	s, _, err := mb.StartSession("t1", "s1", "h", atif.AgentMetadata{Name: "n"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a crash after journaling but before release: write the finish
	// event directly, then retry Finish.
	j, err := mb.journal("s1")
	if err != nil {
		t.Fatal(err)
	}
	if err := j.AppendEvent(atif.Record{SessionID: "s1", TrajectoryID: "t1", Event: &atif.Event{EventID: "finish", Timestamp: "2026-12-29T12:00:00Z", Trajectory: &atif.Trajectory{Status: "failed"}}}); err != nil {
		t.Fatal(err)
	}
	_ = j.Close()
	if status, err := s.Finish("", nil, ""); err != nil || status != "failed" {
		t.Fatalf("retried finish: %s %v", status, err)
	}
}

func TestLegacyTaskJSONAndOversizedPostRejected(t *testing.T) {
	mb, _ := newMB(t)
	// Legacy Phase 2 task JSON (no preflight field) must decode cleanly.
	legacy := `{"task_id":"leg-1","repo":"cine-tools","brief":"hello","created_at":"2026-12-29T12:00:00Z"}`
	if err := os.WriteFile(filepath.Join(mb.Root(), "tasks", "leg-1.json"), []byte(legacy+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tk, err := mb.Task("leg-1")
	if err != nil || tk.Preflight != nil || tk.Brief != "hello" {
		t.Fatalf("legacy task decode failed: %+v %v", tk, err)
	}

	// Post must fail closed before writing if JSON encoding exceeds MaxTaskBytes.
	var hugeFiles []string
	for i := range 2000 {
		hugeFiles = append(hugeFiles, strings.Repeat("a", 80)+string(rune('0'+i%10)))
	}
	err = mb.Post(Task{
		TaskID:    "too-big",
		Repo:      "cine-tools",
		Brief:     strings.Repeat("x", MaxBriefBytes),
		Preflight: &preflight.Report{TaskID: "too-big", Files: hugeFiles, Size: "L"},
	})
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("oversized encoded task must fail closed with ErrInvalid, got %v", err)
	}
	if _, err := mb.Task("too-big"); !errors.Is(err, ErrTaskMissing) {
		t.Fatalf("rejected task must not exist on disk: %v", err)
	}
}
