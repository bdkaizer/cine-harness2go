package mailbox

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/atif"
	"github.com/bdkaizer/cine-harness2go/internal/fsx"
)

// HeartbeatNamespace is the ATIF extension namespace on heartbeat steps.
const HeartbeatNamespace = "com.bdkaizer.charness.heartbeat"

// LeaseNamespace is the ATIF trajectory extension recording task/session.
const LeaseNamespace = "com.bdkaizer.charness.lease"

// MaxStatusBytes caps one heartbeat status message.
const MaxStatusBytes = 2 << 10

// Session is a node's work session on one claimed task. Its ATIF journal
// lives at [Mailbox.JournalPath]; trajectory_id is the task ID and
// session_id the session ID. A Session is used by one process at a time
// (the agent invokes `charness2go node beat` step by step).
type Session struct {
	mb        *Mailbox
	SessionID string
	TaskID    string
}

// Beat is one recorded heartbeat.
type Beat struct {
	N      int    `json:"n"`
	At     string `json:"at"`
	Status string `json:"status"`
}

// Summary is the compact context returned to the agent on every beat.
type Summary struct {
	SessionID      string `json:"session_id"`
	TaskID         string `json:"task_id"`
	ClaimedAt      string `json:"claimed_at"`
	LeaseExpiresAt string `json:"lease_expires_at"`
	TotalBeats     int    `json:"total_beats"`
	Recent         []Beat `json:"recent"`
}

func (m *Mailbox) journal(sessionID string) (*atif.Journal, error) {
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
// opens the session journal with a trajectory header (agent, environment,
// lease metadata) and the task brief as the first user step.
func (m *Mailbox) StartSession(taskID, sessionID, holder string, agent atif.AgentMetadata, env *atif.Environment) (*Session, Task, error) {
	t, l, err := m.Claim(taskID, sessionID, holder)
	if err != nil {
		return nil, Task{}, err
	}
	j, err := m.journal(sessionID)
	if err != nil {
		_, _ = m.Release(t.TaskID, sessionID)
		return nil, Task{}, err
	}
	defer func() { _ = j.Close() }()
	leaseExt, _ := json.Marshal(map[string]string{"task_id": t.TaskID, "session_id": sessionID, "holder": holder, "acquired_at": l.AcquiredAt})
	patch := &atif.Trajectory{Title: t.Title, Status: "running", Agent: &agent, Extensions: atif.Extensions{LeaseNamespace: leaseExt}}
	if env != nil {
		patch.Environments = []atif.Environment{*env}
	}
	ts := l.AcquiredAt
	if err := j.AppendEvent(atif.Record{SessionID: sessionID, TrajectoryID: t.TaskID, Event: &atif.Event{EventID: "header", Timestamp: ts, Trajectory: patch}}); err != nil {
		_, _ = m.Release(t.TaskID, sessionID)
		return nil, Task{}, err
	}
	brief := t.Brief
	if err := j.AppendEvent(atif.Record{SessionID: sessionID, TrajectoryID: t.TaskID, Event: &atif.Event{EventID: "brief", Timestamp: ts,
		Step: &atif.Step{Source: atif.SourceUser, Content: []atif.ContentPart{{Text: &brief}}}}}); err != nil {
		_, _ = m.Release(t.TaskID, sessionID)
		return nil, Task{}, err
	}
	return &Session{mb: m, SessionID: sessionID, TaskID: t.TaskID}, t, nil
}

// ResumeSession returns a handle for an existing session (used by each
// step-wise `node beat` / `node finish` invocation).
func (m *Mailbox) ResumeSession(taskID, sessionID string) (*Session, error) {
	if !ValidID(taskID) || !ValidID(sessionID) {
		return nil, fmt.Errorf("%w: task %q / session %q", ErrInvalid, taskID, sessionID)
	}
	if _, err := os.Stat(m.JournalPath(sessionID)); err != nil {
		return nil, fmt.Errorf("%w: session %s has no journal", ErrInvalid, sessionID)
	}
	return &Session{mb: m, SessionID: sessionID, TaskID: taskID}, nil
}

// Beat renews the lease, records status as a heartbeat agent step, and
// returns a summary of the most recent window beats (window <= 0 means 5).
// A lost lease yields [ErrLeaseLost] and records nothing.
func (s *Session) Beat(status string, window int) (Summary, error) {
	if len(status) > MaxStatusBytes {
		return Summary{}, fmt.Errorf("%w: status exceeds %d bytes", ErrInvalid, MaxStatusBytes)
	}
	if window <= 0 {
		window = 5
	}
	l, err := s.mb.Renew(s.TaskID, s.SessionID)
	if err != nil {
		return Summary{}, err
	}
	j, err := s.mb.journal(s.SessionID)
	if err != nil {
		return Summary{}, err
	}
	ext, _ := json.Marshal(map[string]any{"beat": l.Beats, "lease_expires_at": l.ExpiresAt})
	id := "beat-" + strconv.Itoa(l.Beats)
	text := status
	err = j.AppendEvent(atif.Record{SessionID: s.SessionID, TrajectoryID: s.TaskID, Event: &atif.Event{
		EventID: id, Timestamp: s.mb.stamp(), ResponseID: id,
		Step: &atif.Step{Source: atif.SourceAgent, Content: []atif.ContentPart{{Text: &text}}, Extensions: atif.Extensions{HeartbeatNamespace: ext}},
	}})
	if cErr := j.Close(); err == nil {
		err = cErr
	}
	if err != nil {
		return Summary{}, err
	}
	return s.summary(l, window)
}

func (s *Session) summary(l Lease, window int) (Summary, error) {
	doc, err := readJournal(s.mb.JournalPath(s.SessionID))
	if err != nil {
		return Summary{}, err
	}
	var beats []Beat
	for _, rec := range doc.Records {
		ev := rec.Event
		if rec.Type != atif.TypeEvent || ev == nil || ev.Step == nil || rec.TrajectoryID != s.TaskID {
			continue
		}
		raw, ok := ev.Step.Extensions[HeartbeatNamespace]
		if !ok {
			continue
		}
		var meta struct {
			Beat int `json:"beat"`
		}
		_ = json.Unmarshal(raw, &meta)
		status := ""
		if len(ev.Step.Content) > 0 && ev.Step.Content[0].Text != nil {
			status = *ev.Step.Content[0].Text
		}
		beats = append(beats, Beat{N: meta.Beat, At: ev.Timestamp, Status: status})
	}
	recent := beats
	if len(recent) > window {
		recent = recent[len(recent)-window:]
	}
	return Summary{SessionID: s.SessionID, TaskID: s.TaskID, ClaimedAt: l.AcquiredAt, LeaseExpiresAt: l.ExpiresAt, TotalBeats: len(beats), Recent: recent}, nil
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
	return out, nil
}

// PatchPath returns where Finish stores the session's patch.
func (s *Session) PatchPath() string {
	return filepath.Join(s.mb.SessionDir(s.SessionID), s.TaskID+".patch")
}

// Finish records the outcome and releases the lease. When patchPath is set
// the patch (at most [MaxPatchBytes], regular file) is copied into the
// session directory. ciExit, when non-nil, is recorded as a `scripts/ci.sh`
// shell_command action; a non-zero exit forces status "failed". The lease
// must still be held, otherwise [ErrLeaseLost] is returned and nothing is
// recorded.
func (s *Session) Finish(patchPath string, ciExit *int, note string) (status string, err error) {
	l, ok, err := s.mb.Lease(s.TaskID)
	if err != nil {
		return "", err
	}
	if !ok || l.SessionID != s.SessionID || l.Released || l.Expired(s.mb.now()) {
		return "", fmt.Errorf("%w: %s", ErrLeaseLost, s.TaskID)
	}
	if len(note) > MaxStatusBytes {
		return "", fmt.Errorf("%w: note exceeds %d bytes", ErrInvalid, MaxStatusBytes)
	}
	status = "completed"
	if patchPath == "" {
		status = "failed"
	} else if err := copyPatch(patchPath, s.PatchPath()); err != nil {
		return "", err
	}
	j, err := s.mb.journal(s.SessionID)
	if err != nil {
		return "", err
	}
	defer func() { _ = j.Close() }()
	ts := s.mb.stamp()
	if ciExit != nil {
		if *ciExit != 0 {
			status = "failed"
		}
		code := *ciExit
		if err := j.AppendEvent(atif.Record{SessionID: s.SessionID, TrajectoryID: s.TaskID, Event: &atif.Event{
			EventID: "ci", Timestamp: ts, ResponseID: "ci",
			Action: &atif.Action{ActionID: "ci", Type: "tool", Name: "scripts/ci.sh", EndTime: ts, Errored: boolPtrIf(code != 0),
				Canonical: &atif.CanonicalAction{ShellCommand: &atif.CanonicalShellCommand{Command: "bash scripts/ci.sh", ExitCode: &code}}},
		}}); err != nil && !errors.Is(err, atif.ErrDuplicateEvent) {
			return "", err
		}
	}
	patch := &atif.Trajectory{Status: status, Notes: note}
	if status == "failed" {
		patch.Error = &atif.ErrorInfo{Code: "task_failed", Message: "no patch delivered or CI failed"}
	}
	// Fixed IDs make a retried Finish (e.g. after a failed release) idempotent.
	if err := j.AppendEvent(atif.Record{SessionID: s.SessionID, TrajectoryID: s.TaskID, Event: &atif.Event{EventID: "finish", Timestamp: ts, Trajectory: patch}}); err != nil && !errors.Is(err, atif.ErrDuplicateEvent) {
		return "", err
	}
	if _, err := s.mb.Release(s.TaskID, s.SessionID); err != nil {
		return "", err
	}
	return status, nil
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
	State string `json:"state"` // open | leased | expired | released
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
