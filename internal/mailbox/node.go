package mailbox

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/atif"
	"github.com/bdkaizer/cine-harness2go/internal/fsx"
)

// HeartbeatNamespace is the ATIF extension namespace on heartbeat/milestone steps.
const HeartbeatNamespace = "com.bdkaizer.charness.heartbeat"

// LeaseNamespace is the ATIF trajectory extension recording task/session.
const LeaseNamespace = "com.bdkaizer.charness.lease"

// MaxStatusBytes caps one milestone status message or outcome note.
const MaxStatusBytes = 2 << 10

// maxRecentRing bounds the in-memory ring buffer of recent milestones retained
// on a live [Session] for O(1) [Session.Summary] queries.
const maxRecentRing = 64

// Beat is one recorded milestone or lease keepalive checkpoint.
type Beat struct {
	N      int    `json:"n"`
	Kind   string `json:"kind,omitempty"`
	At     string `json:"at"`
	Status string `json:"status"`
}

// Summary is the compact in-memory context snapshot of a live [Session].
type Summary struct {
	SessionID       string `json:"session_id"`
	TaskID          string `json:"task_id"`
	ClaimedAt       string `json:"claimed_at"`
	LeaseExpiresAt  string `json:"lease_expires_at"`
	TotalBeats      int    `json:"total_beats"`
	TotalMilestones int    `json:"total_milestones"`
	Recent          []Beat `json:"recent"`
}

// Session is a single-owner in-process work session on one claimed task. Its
// ATIF journal lives at [Mailbox.JournalPath] (held open for the session's
// lifetime so background lease checks, milestone emissions, and terminal finish
// never contend on journal file locks or re-read the journal from disk).
//
// All methods on Session are safe for concurrent use within the owning process.
// Callers must invoke [Session.Finish], [Session.Abort], or [Session.Close] to
// release the open journal file descriptor.
type Session struct {
	mb        *Mailbox
	SessionID string
	TaskID    string
	leaseTTL  time.Duration

	mu         sync.Mutex
	j          *atif.Journal
	claimedAt  string
	expiresAt  string
	beats      int
	milestones int
	recent     []Beat
	finished   bool
	closed     bool
}

func (m *Mailbox) openJournal(sessionID string) (*atif.Journal, error) {
	if !ValidID(sessionID) {
		return nil, fmt.Errorf("%w: session id %q", ErrInvalid, sessionID)
	}
	if err := os.Mkdir(m.SessionDir(sessionID), 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, fmt.Errorf("mailbox: create session dir: %w", err)
	}
	if err := requireRealDir(m.SessionDir(sessionID)); err != nil {
		return nil, err
	}
	if st, err := os.Lstat(m.JournalPath(sessionID)); err == nil && !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: journal for %s is not a regular file", ErrInvalid, sessionID)
	}
	return atif.OpenJournal(m.JournalPath(sessionID), atif.JournalOptions{CreateTime: m.stamp(), Sync: true})
}

// StartSession claims a task (taskID, or the first claimable when empty) and
// opens the single-owner session journal with a trajectory header (agent,
// environment, lease metadata) and the task brief as the first user step.
func (m *Mailbox) StartSession(taskID, sessionID, holder string, agent atif.AgentMetadata, env *atif.Environment) (*Session, Task, error) {
	t, l, err := m.Claim(taskID, sessionID, holder)
	if err != nil {
		return nil, Task{}, err
	}
	j, err := m.openJournal(sessionID)
	if err != nil {
		_, _ = m.Release(t.TaskID, sessionID)
		return nil, Task{}, err
	}
	leaseExt, _ := json.Marshal(map[string]string{
		"task_id":     t.TaskID,
		"session_id":  sessionID,
		"holder":      holder,
		"acquired_at": l.AcquiredAt,
	})
	patch := &atif.Trajectory{
		Title:      t.Title,
		Status:     "running",
		Agent:      &agent,
		Extensions: atif.Extensions{LeaseNamespace: leaseExt},
	}
	if env != nil {
		patch.Environments = []atif.Environment{*env}
	}
	ts := l.AcquiredAt
	if err := j.AppendEvent(atif.Record{
		SessionID:    sessionID,
		TrajectoryID: t.TaskID,
		Event:        &atif.Event{EventID: "header", Timestamp: ts, Trajectory: patch},
	}); err != nil {
		_ = j.Close()
		_, _ = m.Release(t.TaskID, sessionID)
		return nil, Task{}, err
	}
	brief := t.Brief
	if err := j.AppendEvent(atif.Record{
		SessionID:    sessionID,
		TrajectoryID: t.TaskID,
		Event: &atif.Event{
			EventID:   "brief",
			Timestamp: ts,
			Step:      &atif.Step{Source: atif.SourceUser, Content: []atif.ContentPart{{Text: &brief}}},
		},
	}); err != nil {
		_ = j.Close()
		_, _ = m.Release(t.TaskID, sessionID)
		return nil, Task{}, err
	}
	return &Session{
		mb:        m,
		SessionID: sessionID,
		TaskID:    t.TaskID,
		leaseTTL:  t.LeaseTTL(),
		j:         j,
		claimedAt: l.AcquiredAt,
		expiresAt: l.ExpiresAt,
	}, t, nil
}

// Mailbox returns the underlying mailbox handle.
func (s *Session) Mailbox() *Mailbox { return s.mb }

// LeaseTTL returns the claimed task's effective lease renewal window.
func (s *Session) LeaseTTL() time.Duration { return s.leaseTTL }

// Close closes the underlying ATIF journal handle without altering lease state.
// It is idempotent.
func (s *Session) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closeLocked()
}

func (s *Session) closeLocked() error {
	if s.closed {
		return nil
	}
	s.closed = true
	if s.j == nil {
		return nil
	}
	return s.j.Close()
}

// RenewLease renews the session's lease in the mailbox and updates the cached
// expiry and beat count in-memory. It returns [ErrLeaseCanceled] or
// [ErrLeaseLost] if ownership was lost.
func (s *Session) RenewLease() (Lease, error) {
	l, err := s.mb.Renew(s.TaskID, s.SessionID)
	if err != nil {
		return Lease{}, err
	}
	s.mu.Lock()
	s.beats = l.Beats
	s.expiresAt = l.ExpiresAt
	s.mu.Unlock()
	return l, nil
}

// RecordMilestone appends a concise ATIF heartbeat/milestone step to the open
// session journal and updates the O(1) in-memory [Summary] ring buffer without
// requiring an extra lease file round-trip.
func (s *Session) RecordMilestone(kind, status string) (Summary, error) {
	if len(status) > MaxStatusBytes {
		return Summary{}, fmt.Errorf("%w: status exceeds %d bytes", ErrInvalid, MaxStatusBytes)
	}
	if kind == "" {
		kind = "milestone"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.finished {
		return Summary{}, fmt.Errorf("%w: session %s is closed", ErrLeaseLost, s.SessionID)
	}
	nextMS := s.milestones + 1
	ts := s.mb.stamp()
	ext, _ := json.Marshal(map[string]any{
		"beat":             s.beats,
		"milestone":        nextMS,
		"kind":             kind,
		"lease_expires_at": s.expiresAt,
	})
	id := "ms-" + strconv.Itoa(nextMS)
	text := status
	if err := s.j.AppendEvent(atif.Record{
		SessionID:    s.SessionID,
		TrajectoryID: s.TaskID,
		Event: &atif.Event{
			EventID:    id,
			Timestamp:  ts,
			ResponseID: id,
			Step: &atif.Step{
				Source:     atif.SourceAgent,
				Content:    []atif.ContentPart{{Text: &text}},
				Extensions: atif.Extensions{HeartbeatNamespace: ext},
			},
		},
	}); err != nil {
		return Summary{}, err
	}
	s.milestones = nextMS
	s.recent = append(s.recent, Beat{N: nextMS, Kind: kind, At: ts, Status: status})
	if len(s.recent) > maxRecentRing {
		s.recent = slices.Clone(s.recent[len(s.recent)-maxRecentRing:])
	}
	return s.summaryLocked(5), nil
}

// Summary returns an O(1) snapshot of the session's lease metadata and most
// recent window milestones (window <= 0 defaults to 5).
func (s *Session) Summary(window int) Summary {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.summaryLocked(window)
}

func (s *Session) summaryLocked(window int) Summary {
	if window <= 0 {
		window = 5
	}
	rec := s.recent
	if len(rec) > window {
		rec = rec[len(rec)-window:]
	}
	return Summary{
		SessionID:       s.SessionID,
		TaskID:          s.TaskID,
		ClaimedAt:       s.claimedAt,
		LeaseExpiresAt:  s.expiresAt,
		TotalBeats:      s.beats,
		TotalMilestones: s.milestones,
		Recent:          slices.Clone(rec),
	}
}

// Abort records a terminal failed trajectory event (`errCode`, `msg`),
// optionally releases the session's lease (when releaseLease is true, e.g. on
// local stall or hard wall-clock abort so another worker can reclaim
// immediately), and closes the journal. When releaseLease is false (e.g.
// [ErrLeaseLost] / [ErrLeaseCanceled]), the mailbox lease file is left untouched
// so a new holder's lease can never be clobbered.
func (s *Session) Abort(errCode, msg string, releaseLease bool) error {
	if len(msg) > MaxStatusBytes {
		msg = msg[:MaxStatusBytes]
	}
	if errCode == "" {
		errCode = "task_aborted"
	}
	s.mu.Lock()
	if s.finished {
		_ = s.closeLocked()
		s.mu.Unlock()
		return nil
	}
	s.finished = true
	var jErr error
	if !s.closed && s.j != nil {
		ts := s.mb.stamp()
		patch := &atif.Trajectory{
			Status: "failed",
			Notes:  msg,
			Error:  &atif.ErrorInfo{Code: errCode, Message: msg},
		}
		if err := s.j.AppendEvent(atif.Record{
			SessionID:    s.SessionID,
			TrajectoryID: s.TaskID,
			Event:        &atif.Event{EventID: "finish", Timestamp: ts, Trajectory: patch},
		}); err != nil && !errors.Is(err, atif.ErrDuplicateEvent) {
			jErr = err
		}
	}
	cErr := s.closeLocked()
	s.mu.Unlock()

	var rErr error
	if releaseLease {
		if _, err := s.mb.Release(s.TaskID, s.SessionID); err != nil && !errors.Is(err, ErrLeaseLost) {
			rErr = err
		}
	}
	return errors.Join(jErr, cErr, rErr)
}

// PatchPath returns where [Session.Finish] stores the session's patch.
func (s *Session) PatchPath() string {
	return filepath.Join(s.mb.SessionDir(s.SessionID), s.TaskID+".patch")
}

// Finish records the outcome, releases the lease, and closes the open journal.
// When patchPath is set the patch (at most [MaxPatchBytes], regular file) is
// copied into the session directory. ciExit, when non-nil, is recorded as a
// `scripts/ci.sh` shell_command action; a non-zero exit forces status "failed".
// The lease must still be live and held by s.SessionID, otherwise
// [ErrLeaseCanceled] or [ErrLeaseLost] is returned and nothing is recorded.
func (s *Session) Finish(patchPath string, ciExit *int, note string) (status string, err error) {
	if len(note) > MaxStatusBytes {
		return "", fmt.Errorf("%w: note exceeds %d bytes", ErrInvalid, MaxStatusBytes)
	}
	l, ok, err := s.mb.Lease(s.TaskID)
	if err != nil {
		return "", err
	}
	if !ok || l.SessionID != s.SessionID {
		return "", fmt.Errorf("%w: %s", ErrLeaseLost, s.TaskID)
	}
	if l.Canceled {
		return "", fmt.Errorf("%w: %s", ErrLeaseCanceled, s.TaskID)
	}
	if l.Released || l.Expired(s.mb.now()) {
		return "", fmt.Errorf("%w: %s", ErrLeaseLost, s.TaskID)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", fmt.Errorf("%w: session %s journal closed", ErrInvalid, s.SessionID)
	}

	status = "completed"
	if patchPath == "" {
		status = "failed"
	} else if err := copyPatch(patchPath, s.PatchPath()); err != nil {
		return "", err
	}

	ts := s.mb.stamp()
	if ciExit != nil {
		if *ciExit != 0 {
			status = "failed"
		}
		code := *ciExit
		if err := s.j.AppendEvent(atif.Record{
			SessionID:    s.SessionID,
			TrajectoryID: s.TaskID,
			Event: &atif.Event{
				EventID:    "ci",
				Timestamp:  ts,
				ResponseID: "ci",
				Action: &atif.Action{
					ActionID: "ci",
					Type:     "tool",
					Name:     "scripts/ci.sh",
					EndTime:  ts,
					Errored:  boolPtrIf(code != 0),
					Canonical: &atif.CanonicalAction{
						ShellCommand: &atif.CanonicalShellCommand{Command: "bash scripts/ci.sh", ExitCode: &code},
					},
				},
			},
		}); err != nil && !errors.Is(err, atif.ErrDuplicateEvent) {
			return "", err
		}
	}

	patch := &atif.Trajectory{Status: status, Notes: note}
	if status == "failed" {
		patch.Error = &atif.ErrorInfo{Code: "task_failed", Message: "no patch delivered or CI failed"}
	}
	if err := s.j.AppendEvent(atif.Record{
		SessionID:    s.SessionID,
		TrajectoryID: s.TaskID,
		Event:        &atif.Event{EventID: "finish", Timestamp: ts, Trajectory: patch},
	}); err != nil && !errors.Is(err, atif.ErrDuplicateEvent) {
		return "", err
	}
	if _, err := s.mb.Release(s.TaskID, s.SessionID); err != nil {
		return "", err
	}
	s.finished = true
	if err := s.closeLocked(); err != nil {
		return "", err
	}
	return status, nil
}

func readJournal(path string) (*atif.Document, error) {
	if err := requireRealDir(filepath.Dir(path)); err != nil {
		return nil, err
	}
	st, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("mailbox: stat journal: %w", err)
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s is not a regular file", ErrInvalid, path)
	}
	return atif.ReadDocumentFile(path)
}

// ReadSessionJournal parses sessionID's journal.
func (m *Mailbox) ReadSessionJournal(sessionID string) (*atif.Document, error) {
	if !ValidID(sessionID) {
		return nil, fmt.Errorf("%w: session id %q", ErrInvalid, sessionID)
	}
	return readJournal(m.JournalPath(sessionID))
}

// SessionIDs lists sessions that have a journal, sorted.
func (m *Mailbox) SessionIDs() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(m.root, "sessions"))
	if err != nil {
		return nil, fmt.Errorf("mailbox: list sessions: %w", err)
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() && ValidID(e.Name()) {
			if _, err := os.Stat(m.JournalPath(e.Name())); err == nil {
				out = append(out, e.Name())
			}
		}
	}
	slices.Sort(out)
	return out, nil
}

func boolPtrIf(b bool) *bool {
	if !b {
		return nil
	}
	return &b
}

func copyPatch(src, dst string) error {
	st, err := os.Lstat(src)
	if err != nil {
		return fmt.Errorf("mailbox: stat patch: %w", err)
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("%w: patch %s is not a regular file", ErrInvalid, src)
	}
	if st.Size() > MaxPatchBytes {
		return fmt.Errorf("%w: patch exceeds %d bytes", ErrInvalid, MaxPatchBytes)
	}
	f, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("mailbox: open patch: %w", err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, MaxPatchBytes+1))
	if err != nil {
		return fmt.Errorf("mailbox: read patch: %w", err)
	}
	isPatch := bytes.HasPrefix(bytes.TrimLeft(data, " \t\r\n"), []byte("From ")) || bytes.Contains(data, []byte("diff --git "))
	if len(data) > MaxPatchBytes || !isPatch {
		return fmt.Errorf("%w: %s is not a git patch", ErrInvalid, src)
	}
	if err := fsx.AtomicWrite(dst, data, 0o600); err != nil {
		return fmt.Errorf("mailbox: store patch: %w", err)
	}
	return nil
}

// Status is a coordinator view of one task.
type Status struct {
	Task  Task   `json:"task"`
	Lease *Lease `json:"lease,omitempty"`
	State string `json:"state"` // open | leased | expired | released | canceled
}

// Statuses reports every posted task with its lease state at now.
func (m *Mailbox) Statuses() ([]Status, error) {
	ids, err := m.TaskIDs()
	if err != nil {
		return nil, err
	}
	now := m.now()
	var out []Status
	for _, id := range ids {
		t, err := m.Task(id)
		if err != nil {
			if errors.Is(err, ErrTaskMissing) {
				continue
			}
			return nil, err
		}
		t.Brief = "" // keep status output compact
		st := Status{Task: t, State: "open"}
		if l, ok, err := m.Lease(id); err != nil {
			return nil, err
		} else if ok {
			st.Lease = &l
			switch {
			case l.Canceled:
				st.State = "canceled"
			case l.Released:
				st.State = "released"
			case l.Expired(now):
				st.State = "expired"
			default:
				st.State = "leased"
			}
		}
		out = append(out, st)
	}
	return out, nil
}

// Now exposes the mailbox clock (for callers formatting timestamps).
func (m *Mailbox) Now() time.Time { return m.now() }
