// Package mailbox implements the file-based task mailbox shared between the
// coordinator (LG Gram) and remote node sessions (Gemini VM, other PCs).
//
// Layout under the mailbox root:
//
//	tasks/<task-id>.json                         task posted by the coordinator
//	leases/<task-id>.lease.json                  current lease (one live holder at a time)
//	sessions/<session-id>/journal.atif-e.jsonl   node's ATIF events journal
//	sessions/<session-id>/<task-id>.patch        delivered patch (on finish)
//
// Every lease read-modify-write (claim, renew, cancel, release, complete) runs
// under an exclusive kernel lock (flock) on a sibling lock file, so on one
// filesystem a task has at most one live holder. Leases are renewed by an
// in-process client-context [Supervisor] gated behind an observable
// activity/stall watchdog and hard wall-clock cap; a lapsed, released, or
// coordinator-canceled lease is reclaimable by another session. When the
// mailbox is replicated by a sync client (Google Drive), two machines can
// still race, so the coordinator re-checks lease ownership against each
// session journal at ingest time.
//
// All [Mailbox] methods are safe for concurrent use by multiple processes on
// the same filesystem.
package mailbox

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/fsx"
	"github.com/bdkaizer/cine-harness2go/internal/preflight"
)

// Limits.
const (
	MaxBriefBytes        = 64 << 10
	MaxTaskBytes         = MaxBriefBytes + 64<<10
	MaxLeaseBytes        = 4 << 10
	MaxCancelReasonBytes = 512
	MaxPatchBytes        = 10 << 20
	DefaultLeaseTTL      = 30 * time.Minute
	MaxLeaseTTL          = 6 * time.Hour
)

// Sentinel errors; inspect with errors.Is.
// [ErrLeaseCanceled] wraps [ErrLeaseLost] so callers checking errors.Is(err, ErrLeaseLost)
// automatically treat coordinator cancellation as a lost lease (exit code 3).
var (
	ErrInvalid           = errors.New("mailbox: invalid input")
	ErrNoTask            = errors.New("mailbox: no claimable task")
	ErrLeaseHeld         = errors.New("mailbox: lease held by another session")
	ErrLeaseLost         = errors.New("mailbox: lease expired or not held")
	ErrLeaseCanceled     = fmt.Errorf("%w: canceled by coordinator", ErrLeaseLost)
	ErrWorkerStalled     = errors.New("mailbox: worker stalled without observable progress")
	ErrWallClockExceeded = errors.New("mailbox: worker exceeded hard wall-clock cap")
	ErrTaskExists        = errors.New("mailbox: task already exists")
	ErrTaskMissing       = errors.New("mailbox: task not found")
)

var idRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// ValidID reports whether s is a valid task or session ID.
func ValidID(s string) bool { return idRe.MatchString(s) && !strings.Contains(s, "..") }

// Task is a unit of remote work.
type Task struct {
	TaskID    string `json:"task_id"`
	Repo      string `json:"repo"`
	Branch    string `json:"branch,omitempty"`
	Title     string `json:"title,omitempty"`
	Brief     string `json:"brief"`
	CreatedAt string `json:"created_at"`
	// LeaseSeconds is the heartbeat window granted per claim/renew.
	LeaseSeconds int `json:"lease_seconds,omitempty"`
	// Preflight is the optional code-graph blast-radius report computed at post time.
	Preflight *preflight.Report `json:"preflight,omitempty"`
}

// LeaseTTL returns t's effective per-claim/renew lease TTL, clamped to
// [DefaultLeaseTTL] when unset and capped at [MaxLeaseTTL].
func (t Task) LeaseTTL() time.Duration {
	if t.LeaseSeconds <= 0 {
		return DefaultLeaseTTL
	}
	return min(time.Duration(t.LeaseSeconds)*time.Second, MaxLeaseTTL)
}

// Lease records the session currently holding (or most recently holding) a task.
type Lease struct {
	TaskID       string `json:"task_id"`
	SessionID    string `json:"session_id"`
	Holder       string `json:"holder,omitempty"`
	AcquiredAt   string `json:"acquired_at"`
	ExpiresAt    string `json:"expires_at"`
	Beats        int    `json:"beats"`
	Released     bool   `json:"released,omitempty"`
	Canceled     bool   `json:"canceled,omitempty"`
	CancelReason string `json:"cancel_reason,omitempty"`
}

// Expired reports whether the lease timestamp has lapsed at now.
func (l Lease) Expired(now time.Time) bool {
	exp, err := time.Parse(time.RFC3339Nano, l.ExpiresAt)
	return err != nil || !now.Before(exp)
}

// Live reports whether l is currently active (neither released, canceled, nor expired at now).
func (l Lease) Live(now time.Time) bool {
	return !l.Released && !l.Canceled && !l.Expired(now)
}

// Mailbox is a mailbox rooted at a directory.
type Mailbox struct {
	root string
	now  func() time.Time
}

// Open returns a mailbox rooted at root, creating its subdirectories
// (mode 0700). now may be nil (time.Now).
func Open(root string, now func() time.Time) (*Mailbox, error) {
	if strings.TrimSpace(root) == "" {
		return nil, fmt.Errorf("%w: empty mailbox root", ErrInvalid)
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("mailbox: resolve root: %w", err)
	}
	for _, d := range []string{"tasks", "leases", "sessions"} {
		p := filepath.Join(abs, d)
		if err := os.MkdirAll(p, 0o700); err != nil {
			return nil, fmt.Errorf("mailbox: create %s: %w", d, err)
		}
		if err := requireRealDir(p); err != nil {
			return nil, err
		}
	}
	if now == nil {
		now = time.Now
	}
	return &Mailbox{root: abs, now: now}, nil
}

// Root returns the absolute mailbox root.
func (m *Mailbox) Root() string { return m.root }

func (m *Mailbox) taskPath(id string) string { return filepath.Join(m.root, "tasks", id+".json") }
func (m *Mailbox) leasePath(id string) string {
	return filepath.Join(m.root, "leases", id+".lease.json")
}

// SessionDir returns the directory for sessionID.
func (m *Mailbox) SessionDir(sessionID string) string {
	return filepath.Join(m.root, "sessions", sessionID)
}

// JournalPath returns the ATIF events journal path for sessionID.
func (m *Mailbox) JournalPath(sessionID string) string {
	return filepath.Join(m.SessionDir(sessionID), "journal.atif-e.jsonl")
}

func (m *Mailbox) stamp() string { return m.now().UTC().Format(time.RFC3339Nano) }

func readJSONCapped(path string, limit int64, v any) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("%w: %s is not a regular file", ErrInvalid, path)
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return fmt.Errorf("mailbox: read %s: %w", path, err)
	}
	if int64(len(data)) > limit {
		return fmt.Errorf("%w: %s exceeds %d bytes", ErrInvalid, path, limit)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%w: decode %s: %v", ErrInvalid, path, err)
	}
	return nil
}

// Post publishes t. It fails with [ErrTaskExists] if the ID is taken.
func (m *Mailbox) Post(t Task) error {
	if !ValidID(t.TaskID) || !ValidID(t.Repo) {
		return fmt.Errorf("%w: task id %q / repo %q", ErrInvalid, t.TaskID, t.Repo)
	}
	if strings.TrimSpace(t.Brief) == "" || len(t.Brief) > MaxBriefBytes {
		return fmt.Errorf("%w: brief must be 1..%d bytes", ErrInvalid, MaxBriefBytes)
	}
	if t.LeaseSeconds < 0 {
		return fmt.Errorf("%w: negative lease_seconds", ErrInvalid)
	}
	if t.CreatedAt == "" {
		t.CreatedAt = m.stamp()
	}
	raw, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		return fmt.Errorf("mailbox: marshal task: %w", err)
	}
	if len(raw)+1 > MaxTaskBytes {
		return fmt.Errorf("%w: encoded task exceeds %d bytes", ErrInvalid, MaxTaskBytes)
	}
	f, err := os.OpenFile(m.taskPath(t.TaskID), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("%w: %s", ErrTaskExists, t.TaskID)
		}
		return fmt.Errorf("mailbox: create task: %w", err)
	}
	if _, err := f.Write(append(raw, '\n')); err != nil {
		_ = f.Close()
		return fmt.Errorf("mailbox: write task: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("mailbox: close task: %w", err)
	}
	return nil
}

// Task reads a posted task.
func (m *Mailbox) Task(id string) (Task, error) {
	if !ValidID(id) {
		return Task{}, fmt.Errorf("%w: task id %q", ErrInvalid, id)
	}
	var t Task
	if err := readJSONCapped(m.taskPath(id), MaxTaskBytes, &t); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Task{}, fmt.Errorf("%w: %s", ErrTaskMissing, id)
		}
		return Task{}, err
	}
	if t.TaskID != id {
		return Task{}, fmt.Errorf("%w: task file %s declares id %q", ErrInvalid, id, t.TaskID)
	}
	return t, nil
}

// Lease reads the lease for taskID; ok is false when none exists.
func (m *Mailbox) Lease(taskID string) (l Lease, ok bool, err error) {
	if !ValidID(taskID) {
		return Lease{}, false, fmt.Errorf("%w: task id %q", ErrInvalid, taskID)
	}
	if err := readJSONCapped(m.leasePath(taskID), MaxLeaseBytes, &l); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Lease{}, false, nil
		}
		return Lease{}, false, err
	}
	return l, true, nil
}

// TaskIDs lists posted task IDs in sorted order.
func (m *Mailbox) TaskIDs() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(m.root, "tasks"))
	if err != nil {
		return nil, fmt.Errorf("mailbox: list tasks: %w", err)
	}
	var ids []string
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if ok && e.Type().IsRegular() && ValidID(id) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids, nil
}

// Claim acquires a lease on taskID (or, when taskID is empty, the first
// task in sorted order without a live lease) for sessionID. A released,
// canceled, or expired lease is reclaimable; a live lease yields [ErrLeaseHeld].
func (m *Mailbox) Claim(taskID, sessionID, holder string) (Task, Lease, error) {
	if !ValidID(sessionID) {
		return Task{}, Lease{}, fmt.Errorf("%w: session id %q", ErrInvalid, sessionID)
	}
	if len(holder) > 128 {
		return Task{}, Lease{}, fmt.Errorf("%w: holder too long", ErrInvalid)
	}
	candidates := []string{taskID}
	if taskID == "" {
		ids, err := m.TaskIDs()
		if err != nil {
			return Task{}, Lease{}, err
		}
		candidates = ids
	}
	for _, id := range candidates {
		t, err := m.Task(id)
		if err != nil {
			if taskID != "" {
				return Task{}, Lease{}, err
			}
			continue
		}
		l, err := m.tryClaim(t, sessionID, holder)
		if err == nil {
			return t, l, nil
		}
		if taskID != "" || !errors.Is(err, ErrLeaseHeld) {
			return Task{}, Lease{}, err
		}
	}
	return Task{}, Lease{}, ErrNoTask
}

func (m *Mailbox) tryClaim(t Task, sessionID, holder string) (Lease, error) {
	var out Lease
	err := m.withLeaseLock(t.TaskID, func() error {
		cur, ok, err := m.Lease(t.TaskID)
		if err != nil {
			return err
		}
		now := m.now().UTC()
		if ok && cur.Live(now) {
			return fmt.Errorf("%w: %s by %s", ErrLeaseHeld, t.TaskID, cur.SessionID)
		}
		out = Lease{
			TaskID: t.TaskID, SessionID: sessionID, Holder: holder,
			AcquiredAt: now.Format(time.RFC3339Nano),
			ExpiresAt:  now.Add(t.LeaseTTL()).Format(time.RFC3339Nano),
		}
		return m.writeLease(out)
	})
	return out, err
}

// lockWait bounds how long a lease operation waits for the per-task lock.
const lockWait = 5 * time.Second

// withLeaseLock runs fn while holding an exclusive kernel advisory lock
// (flock) on the permanent sibling file `leases/<id>.lock`, so claim, renew,
// cancel, release, and complete are linearizable on one filesystem. The lock
// file is never deleted while tasks may still use it, and the kernel releases
// the lock automatically if the holder crashes, so there is no staleness timeout.
func (m *Mailbox) withLeaseLock(taskID string, fn func() error) error {
	if !ValidID(taskID) {
		return fmt.Errorf("%w: task id %q", ErrInvalid, taskID)
	}
	lock := filepath.Join(m.root, "leases", taskID+".lock")
	if st, err := os.Lstat(lock); err == nil && !st.Mode().IsRegular() {
		return fmt.Errorf("%w: lease lock %s is not a regular file", ErrInvalid, lock)
	}
	f, err := os.OpenFile(lock, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("mailbox: open lease lock: %w", err)
	}
	defer func() { _ = f.Close() }() // closing the fd releases the flock
	deadline := time.Now().Add(lockWait)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return fn()
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			return fmt.Errorf("mailbox: lock lease %s: %w", taskID, err)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w: %s (lease lock busy)", ErrLeaseHeld, taskID)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Renew extends sessionID's live lease on taskID by the task's lease window
// and increments its beat counter. A canceled lease yields [ErrLeaseCanceled]
// (wrapping [ErrLeaseLost]); a lapsed, released, or foreign lease yields
// [ErrLeaseLost].
func (m *Mailbox) Renew(taskID, sessionID string) (Lease, error) {
	t, err := m.Task(taskID)
	if err != nil {
		return Lease{}, err
	}
	var l Lease
	err = m.withLeaseLock(taskID, func() error {
		cur, ok, err := m.Lease(taskID)
		if err != nil {
			return err
		}
		now := m.now().UTC()
		if !ok || cur.SessionID != sessionID {
			return fmt.Errorf("%w: %s", ErrLeaseLost, taskID)
		}
		if cur.Canceled {
			if cur.CancelReason != "" {
				return fmt.Errorf("%w: %s (%s)", ErrLeaseCanceled, taskID, cur.CancelReason)
			}
			return fmt.Errorf("%w: %s", ErrLeaseCanceled, taskID)
		}
		if cur.Released || cur.Expired(now) {
			return fmt.Errorf("%w: %s", ErrLeaseLost, taskID)
		}
		cur.Beats++
		cur.ExpiresAt = now.Add(t.LeaseTTL()).Format(time.RFC3339Nano)
		l = cur
		return m.writeLease(cur)
	})
	return l, err
}

// Cancel revokes any active lease on taskID on behalf of the coordinator so
// the active worker supervisor immediately observes [ErrLeaseCanceled] on its
// next renewal check and terminates its child process group. If taskID has no
// lease file yet, Cancel records a canceled placeholder lease; if the task is
// missing, Cancel returns [ErrTaskMissing].
func (m *Mailbox) Cancel(taskID, reason string) (Lease, error) {
	if _, err := m.Task(taskID); err != nil {
		return Lease{}, err
	}
	reason = strings.TrimSpace(reason)
	if len(reason) > MaxCancelReasonBytes {
		return Lease{}, fmt.Errorf("%w: cancel reason exceeds %d bytes", ErrInvalid, MaxCancelReasonBytes)
	}
	var l Lease
	err := m.withLeaseLock(taskID, func() error {
		cur, ok, err := m.Lease(taskID)
		if err != nil {
			return err
		}
		stamp := m.stamp()
		if !ok {
			cur = Lease{
				TaskID:     taskID,
				AcquiredAt: stamp,
			}
		}
		cur.Canceled = true
		cur.CancelReason = reason
		cur.ExpiresAt = stamp
		l = cur
		return m.writeLease(cur)
	})
	return l, err
}

// Release marks sessionID's lease on taskID released (the task is then
// reclaimable). Releasing a lease not held by sessionID (or already released
// or canceled) yields [ErrLeaseLost].
func (m *Mailbox) Release(taskID, sessionID string) (Lease, error) {
	var l Lease
	err := m.withLeaseLock(taskID, func() error {
		cur, ok, err := m.Lease(taskID)
		if err != nil {
			return err
		}
		if !ok || cur.SessionID != sessionID {
			return fmt.Errorf("%w: %s", ErrLeaseLost, taskID)
		}
		if cur.Canceled {
			return fmt.Errorf("%w: %s", ErrLeaseCanceled, taskID)
		}
		if cur.Released {
			return fmt.Errorf("%w: %s", ErrLeaseLost, taskID)
		}
		cur.Released = true
		cur.ExpiresAt = m.stamp()
		l = cur
		return m.writeLease(cur)
	})
	return l, err
}

func (m *Mailbox) writeLease(l Lease) error {
	raw, err := json.Marshal(l)
	if err != nil {
		return fmt.Errorf("mailbox: marshal lease: %w", err)
	}
	if len(raw) > MaxLeaseBytes {
		return fmt.Errorf("%w: encoded lease exceeds %d bytes", ErrInvalid, MaxLeaseBytes)
	}
	if err := fsx.AtomicWrite(m.leasePath(l.TaskID), raw, 0o600); err != nil {
		return fmt.Errorf("mailbox: write lease: %w", err)
	}
	return nil
}

// Complete removes taskID from the mailbox after the coordinator has
// ingested its result. The lease file is removed too.
func (m *Mailbox) Complete(taskID string) error {
	if !ValidID(taskID) {
		return fmt.Errorf("%w: task id %q", ErrInvalid, taskID)
	}
	err := m.withLeaseLock(taskID, func() error {
		if err := os.Remove(m.taskPath(taskID)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("mailbox: remove task: %w", err)
		}
		if err := os.Remove(m.leasePath(taskID)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("mailbox: remove lease: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	// The task file is gone, so no new claim can start; drop the lock file.
	if err := os.Remove(filepath.Join(m.root, "leases", taskID+".lock")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("mailbox: remove lease lock: %w", err)
	}
	return nil
}

// requireRealDir rejects symlinks and non-directories so synced entries
// cannot redirect writes outside the mailbox root.
func requireRealDir(p string) error {
	st, err := os.Lstat(p)
	if err != nil {
		return fmt.Errorf("mailbox: stat %s: %w", p, err)
	}
	if !st.IsDir() {
		return fmt.Errorf("%w: %s must be a real directory", ErrInvalid, p)
	}
	return nil
}
