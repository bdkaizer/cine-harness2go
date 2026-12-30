package mailbox

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/atif"
	"github.com/bdkaizer/cine-harness2go/internal/preflight"
	"github.com/bdkaizer/cine-harness2go/internal/procx"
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

func TestClaimExclusiveExpiryCancelAndReclaim(t *testing.T) {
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

	// Coordinator cancels task-a while s1 holds it: Renew returns ErrLeaseCanceled
	// (which also satisfies ErrLeaseLost), status shows "canceled", and task-a is reclaimable.
	if _, err := mb.Cancel("task-a", strings.Repeat("r", MaxCancelReasonBytes+1)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("oversized cancel reason must fail: %v", err)
	}
	if _, err := mb.Cancel("missing-task", "stop"); !errors.Is(err, ErrTaskMissing) {
		t.Fatalf("canceling missing task must fail: %v", err)
	}
	cl, err := mb.Cancel("task-a", "superseded by rebase")
	if err != nil || !cl.Canceled || cl.CancelReason != "superseded by rebase" {
		t.Fatalf("Cancel: %+v %v", cl, err)
	}
	_, rErr := mb.Renew("task-a", "s1")
	if !errors.Is(rErr, ErrLeaseCanceled) || !errors.Is(rErr, ErrLeaseLost) {
		t.Fatalf("canceled renew must wrap ErrLeaseCanceled & ErrLeaseLost, got %v", rErr)
	}
	st, err := mb.Statuses()
	if err != nil || len(st) != 2 || st[0].State != "canceled" || st[1].State != "leased" || st[1].Lease.SessionID != "s3" {
		t.Fatalf("statuses: %+v %v", st, err)
	}
	if _, _, err := mb.Claim("task-a", "s5", "vm"); err != nil {
		t.Fatalf("canceled task must be reclaimable: %v", err)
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

func TestSessionMilestonesSummaryAndFinish(t *testing.T) {
	mb, c := newMB(t)
	post(t, mb, "task-1")
	env := &atif.Environment{OS: "linux", VCS: &atif.VCSInfo{System: "git", Branch: "feat/x"}}
	s, task, err := mb.StartSession("", "vm-1", "gemvm", atif.AgentMetadata{Name: "gemini-vm", Role: "worker"}, env)
	if err != nil || task.TaskID != "task-1" {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = s.Close() }()

	for i := 1; i <= 4; i++ {
		c.advance(time.Minute)
		if _, err := s.RenewLease(); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RecordMilestone("tool", "step "+string(rune('0'+i))); err != nil {
			t.Fatal(err)
		}
		sum := s.Summary(2)
		if sum.TotalBeats != i || sum.TotalMilestones != i || len(sum.Recent) != min(i, 2) || sum.Recent[len(sum.Recent)-1].N != i {
			t.Fatalf("milestone %d summary: %+v", i, sum)
		}
	}
	if _, err := s.RecordMilestone("tool", strings.Repeat("x", MaxStatusBytes+1)); !errors.Is(err, ErrInvalid) {
		t.Fatal("oversize status must fail")
	}
	patch := filepath.Join(t.TempDir(), "x.patch")
	if err := os.WriteFile(patch, []byte("From abc Mon Sep 17 00:00:00 2001\nSubject: x\n\ndiff --git a/a b/a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	zero := 0
	status, err := s.Finish(patch, &zero, "done")
	if err != nil || status != "completed" {
		t.Fatalf("finish: %s %v", status, err)
	}
	if _, err := os.Stat(s.PatchPath()); err != nil {
		t.Fatal("patch not stored")
	}
	if _, err := s.RecordMilestone("tool", "late"); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("milestone after finish must fail: %v", err)
	}

	// The journal consolidates into a completed trajectory with 1 user + 4 milestone steps + ci.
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
	defer func() { _ = s.Close() }()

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
	defer func() { _ = s2.Close() }()
	c.advance(time.Hour)
	if _, err := s2.Finish("", nil, ""); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("finish after expiry must fail: %v", err)
	}
}

func TestSupervisorWatchdogAndCancel(t *testing.T) {
	t.Run("quiet_compute_with_cpu_ticks_renews_across_multiple_ttls", func(t *testing.T) {
		mb, c := newMB(t)
		// 10m lease TTL => RenewInterval = 3m20s.
		post(t, mb, "quiet-build")
		s, _, err := mb.StartSession("quiet-build", "w-cpu", "vm", atif.AgentMetadata{Name: "agy", Role: "worker"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()

		var cpuTicks atomic.Uint64
		cpuTicks.Store(100)
		ticks := make(chan time.Time)
		sup, err := NewSupervisor(s, WatchdogConfig{
			RenewInterval:     3 * time.Minute,
			TurnStall:         2 * time.Minute,
			ToolStall:         20 * time.Minute,
			IdleToolStall:     2 * time.Minute,
			MaxWall:           60 * time.Minute,
			MilestoneDebounce: -1,
			TickerCh:          ticks,
			Probe: func(pgid int) (procx.PGIDSample, bool) {
				if pgid != 4242 {
					return procx.PGIDSample{}, false
				}
				return procx.PGIDSample{Procs: 2, CPUTicks: cpuTicks.Load()}, true
			},
		})
		if err != nil {
			t.Fatal(err)
		}

		patch := filepath.Join(t.TempDir(), "ok.patch")
		if err := os.WriteFile(patch, []byte("From 123\n\ndiff --git a/x b/x\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		ready := make(chan struct{})
		finishWork := make(chan struct{})
		done := make(chan error, 1)
		var finalStatus string
		go func() {
			st, rErr := sup.Run(context.Background(), func(_ context.Context, rep ActivityReporter) (Outcome, error) {
				rep.SetPGID(4242)
				ParseAgyStreamLine(`{"event":"init"}`, rep)
				ParseAgyStreamLine(`{"event":"step_update","step_update":{"step_type":"tool","state":"ACTIVE","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"lake build"}}}}`, rep)
				close(ready)
				<-finishWork
				ParseAgyStreamLine(`{"event":"step_update","step_update":{"step_type":"tool","state":"DONE","tool_name":"run_command"}}`, rep)
				ParseAgyStreamLine(`{"event":"result"}`, rep)
				zero := 0
				return Outcome{PatchPath: patch, CIExit: &zero, Note: "proofs green"}, nil
			})
			finalStatus = st
			done <- rErr
		}()

		<-ready
		// Simulate 15 minutes of completely silent stdout (0 bytes), but advancing
		// /proc CPU ticks every minute — exceeds 10m lease TTL and 2m IdleToolStall!
		for range 15 {
			c.advance(time.Minute)
			cpuTicks.Add(250)
			ticks <- c.now()
		}
		close(finishWork)
		if err := <-done; err != nil || finalStatus != "completed" {
			t.Fatalf("expected completed run across 15m silent CPU build, got status=%q err=%v", finalStatus, err)
		}
		l, ok, err := mb.Lease("quiet-build")
		if err != nil || !ok || !l.Released || l.Beats < 4 {
			t.Fatalf("expected >=4 automatic lease renewals and clean release, got %+v (ok=%v err=%v)", l, ok, err)
		}
		if sum := s.Summary(10); sum.TotalMilestones < 3 {
			t.Fatalf("expected automatic ATIF milestones in Summary, got %+v", sum)
		}
	})

	t.Run("deadlocked_tool_zero_cpu_trips_idle_tool_stall_and_releases_immediately", func(t *testing.T) {
		mb, c := newMB(t)
		post(t, mb, "deadlock-task")
		s, _, err := mb.StartSession("deadlock-task", "w-dead", "vm", atif.AgentMetadata{Name: "agy"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()

		ticks := make(chan time.Time)
		sup, err := NewSupervisor(s, WatchdogConfig{
			RenewInterval: 3 * time.Minute,
			TurnStall:     3 * time.Minute,
			ToolStall:     15 * time.Minute,
			IdleToolStall: 2 * time.Minute,
			MaxWall:       60 * time.Minute,
			TickerCh:      ticks,
			Probe: func(_ int) (procx.PGIDSample, bool) {
				// Frozen at 50 CPU ticks forever (e.g. <-ch deadlock).
				return procx.PGIDSample{Procs: 1, CPUTicks: 50}, true
			},
		})
		if err != nil {
			t.Fatal(err)
		}

		entered := make(chan struct{})
		canceled := make(chan error, 1)
		done := make(chan error, 1)
		go func() {
			_, rErr := sup.Run(context.Background(), func(wctx context.Context, rep ActivityReporter) (Outcome, error) {
				rep.SetPGID(999)
				rep.EnterTool("run_command", "go test ./...")
				close(entered)
				<-wctx.Done()
				canceled <- context.Cause(wctx)
				return Outcome{}, wctx.Err()
			})
			done <- rErr
		}()

		<-entered
		c.advance(150 * time.Second) // > 2m IdleToolStall (but well below 10m TTL and 15m ToolStall)
		ticks <- c.now()

		rErr := <-done
		if !errors.Is(rErr, ErrWorkerStalled) {
			t.Fatalf("want ErrWorkerStalled, got %v", rErr)
		}
		if cause := <-canceled; !errors.Is(cause, ErrWorkerStalled) {
			t.Fatalf("child context cause = %v, want ErrWorkerStalled", cause)
		}
		// Another worker must be able to reclaim immediately without waiting 10m TTL!
		if _, _, err := mb.Claim("deadlock-task", "w-rescue", "vm2"); err != nil {
			t.Fatalf("stalled task was not immediately reclaimable: %v", err)
		}
	})

	t.Run("wedged_model_turn_trips_turn_stall", func(t *testing.T) {
		mb, c := newMB(t)
		post(t, mb, "wedged-llm")
		s, _, err := mb.StartSession("wedged-llm", "w-llm", "vm", atif.AgentMetadata{Name: "agy"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()

		ticks := make(chan time.Time)
		sup, err := NewSupervisor(s, WatchdogConfig{
			TurnStall: 3 * time.Minute,
			MaxWall:   60 * time.Minute,
			TickerCh:  ticks,
		})
		if err != nil {
			t.Fatal(err)
		}

		ready := make(chan struct{})
		done := make(chan error, 1)
		go func() {
			_, rErr := sup.Run(context.Background(), func(wctx context.Context, _ ActivityReporter) (Outcome, error) {
				close(ready)
				<-wctx.Done()
				return Outcome{}, wctx.Err()
			})
			done <- rErr
		}()

		<-ready
		c.advance(4 * time.Minute)
		ticks <- c.now()
		if err := <-done; !errors.Is(err, ErrWorkerStalled) {
			t.Fatalf("want ErrWorkerStalled on wedged model turn, got %v", err)
		}
		if _, _, err := mb.Claim("wedged-llm", "w-next", "vm2"); err != nil {
			t.Fatalf("wedged task must be reclaimable: %v", err)
		}
	})

	t.Run("noisy_infinite_loop_trips_hard_max_wall_cap", func(t *testing.T) {
		mb, c := newMB(t)
		post(t, mb, "noisy-loop")
		s, _, err := mb.StartSession("noisy-loop", "w-noisy", "vm", atif.AgentMetadata{Name: "agy"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()

		ticks := make(chan time.Time)
		sup, err := NewSupervisor(s, WatchdogConfig{
			RenewInterval: 2 * time.Minute,
			TurnStall:     5 * time.Minute,
			MaxWall:       10 * time.Minute,
			TickerCh:      ticks,
		})
		if err != nil {
			t.Fatal(err)
		}

		stepReady := make(chan struct{}, 1)
		done := make(chan error, 1)
		go func() {
			_, rErr := sup.Run(context.Background(), func(wctx context.Context, rep ActivityReporter) (Outcome, error) {
				rep.TouchOutput(64)
				stepReady <- struct{}{}
				<-wctx.Done()
				return Outcome{}, wctx.Err()
			})
			done <- rErr
		}()

		<-stepReady
		// Keep touching activity every 2 minutes up to 10m MaxWall.
		for i := 1; i <= 5; i++ {
			c.advance(2 * time.Minute)
			sup.TouchOutput(128)
			ticks <- c.now()
			if i == 5 {
				break
			}
		}
		if err := <-done; !errors.Is(err, ErrWallClockExceeded) {
			t.Fatalf("want ErrWallClockExceeded on noisy infinite loop, got %v", err)
		}
		if _, _, err := mb.Claim("noisy-loop", "w-reclaim", "vm2"); err != nil {
			t.Fatalf("wall-capped task must be reclaimable: %v", err)
		}
	})

	t.Run("coordinator_cancel_cancels_child_immediately_without_clobbering_reclaimed_lease", func(t *testing.T) {
		mb, c := newMB(t)
		post(t, mb, "cancel-me")
		s, _, err := mb.StartSession("cancel-me", "w-old", "vm1", atif.AgentMetadata{Name: "agy"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()

		ticks := make(chan time.Time)
		sup, err := NewSupervisor(s, WatchdogConfig{
			RenewInterval: time.Minute,
			TurnStall:     5 * time.Minute,
			MaxWall:       30 * time.Minute,
			TickerCh:      ticks,
		})
		if err != nil {
			t.Fatal(err)
		}

		ready := make(chan struct{})
		done := make(chan error, 1)
		go func() {
			_, rErr := sup.Run(context.Background(), func(wctx context.Context, rep ActivityReporter) (Outcome, error) {
				rep.TouchOutput(16)
				close(ready)
				<-wctx.Done()
				return Outcome{}, wctx.Err()
			})
			done <- rErr
		}()

		<-ready
		// Coordinator cancels and a second worker immediately claims before w-old ticks!
		if _, err := mb.Cancel("cancel-me", "abort stale branch"); err != nil {
			t.Fatal(err)
		}
		if _, _, err := mb.Claim("cancel-me", "w-new", "vm2"); err != nil {
			t.Fatalf("reclaim after cancel: %v", err)
		}

		c.advance(time.Minute)
		sup.TouchOutput(16)
		ticks <- c.now()

		rErr := <-done
		if !errors.Is(rErr, ErrLeaseLost) {
			t.Fatalf("want ErrLeaseLost, got %v", rErr)
		}
		// Verify w-new's live lease was NOT overwritten or released by w-old's abort!
		l, ok, err := mb.Lease("cancel-me")
		if err != nil || !ok || l.SessionID != "w-new" || !l.Live(c.now()) {
			t.Fatalf("new holder's lease was clobbered: %+v (ok=%v err=%v)", l, ok, err)
		}
	})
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

func TestSidebandUnixSocketForwardsActivityIntoSupervisor(t *testing.T) {
	mb, c := newMB(t)
	post(t, mb, "sb-task")
	s, _, err := mb.StartSession("sb-task", "w-sb", "vm", atif.AgentMetadata{Name: "agy", Role: "worker"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()

	var probedPGID atomic.Int64
	ticks := make(chan time.Time)
	sup, err := NewSupervisor(s, WatchdogConfig{
		RenewInterval:     2 * time.Minute,
		TurnStall:         3 * time.Minute,
		ToolStall:         15 * time.Minute,
		IdleToolStall:     2 * time.Minute,
		MaxWall:           30 * time.Minute,
		MilestoneDebounce: -1,
		TickerCh:          ticks,
		Probe: func(pgid int) (procx.PGIDSample, bool) {
			probedPGID.Store(int64(pgid))
			return procx.PGIDSample{Procs: 1, CPUTicks: 777}, true
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	sbSrv, err := StartSidebandServer(sup)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sbSrv.Close() }()

	client := NewSidebandClient(sbSrv.SocketPath())
	defer func() { _ = client.Close() }()

	ready := make(chan struct{})
	finish := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, rErr := sup.Run(context.Background(), func(_ context.Context, _ ActivityReporter) (Outcome, error) {
			close(ready)
			<-finish
			return Outcome{Note: "done"}, nil
		})
		done <- rErr
	}()

	<-ready
	client.EnterTool("cine:ci.run", "cine-tools: bash scripts/ci.sh")
	client.SetPGID(8888)
	client.TouchOutput(512)
	client.Milestone("ci green via sideband", true)

	// Wait briefly for Unix socket packets to land in Supervisor.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if probedPGID.Load() == 8888 && s.Summary(5).TotalMilestones >= 3 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if probedPGID.Load() != 8888 {
		t.Fatalf("expected sideband SetPGID(8888) to trigger Probe, got %d", probedPGID.Load())
	}
	sum := s.Summary(10)
	foundMilestone := false
	for _, b := range sum.Recent {
		if strings.Contains(b.Status, "ci green via sideband") {
			foundMilestone = true
		}
	}
	if !foundMilestone {
		t.Fatalf("expected sideband milestone in Summary, got %+v", sum.Recent)
	}

	client.SetPGID(0)
	client.ExitTool("cine:ci.run")
	c.advance(2 * time.Minute)
	ticks <- c.now()
	close(finish)
	if err := <-done; err != nil {
		t.Fatalf("supervisor Run error: %v", err)
	}
}
