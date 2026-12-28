package web

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/core/store"
	"github.com/bdkaizer/cine-harness2go/internal/fsx"
)

const (
	maxJobLogLines  = 2000
	maxJobLineBytes = 64 * 1024
)

// JobEvent is a single event streamed over SSE to connected web clients.
type JobEvent struct {
	Type   string `json:"type"` // "log" | "status"
	Time   string `json:"time"`
	Line   string `json:"line,omitempty"`
	Status string `json:"status,omitempty"`
	Error  string `json:"error,omitempty"`
}

// Job captures metadata and recent log output of an async workflow job.
type Job struct {
	ID          string   `json:"id"`
	Kind        string   `json:"kind"`
	Args        []string `json:"args"`
	Status      string   `json:"status"` // "running" | "ok" | "failed" | "cancelled"
	ExitCode    int      `json:"exit_code"`
	StartedAt   string   `json:"started_at"`
	FinishedAt  string   `json:"finished_at,omitempty"`
	DurationSec float64  `json:"duration_sec"`
	Error       string   `json:"error,omitempty"`
	Logs        []string `json:"logs"`
}

type liveJob struct {
	mu     sync.RWMutex
	data   Job
	cancel context.CancelFunc
	subs   map[chan JobEvent]struct{}
	closed bool
}

// JobManager launches, tracks, cancels, persists, and streams background jobs.
type JobManager struct {
	storeDir string
	db       *store.Store
	dispatch DispatchFunc

	mu   sync.RWMutex
	jobs map[string]*liveJob
	seq  atomic.Uint64
	wg   sync.WaitGroup
}

// NewJobManager constructs a JobManager rooted at storeDir and reloads any saved history.
func NewJobManager(storeDir string, dispatch DispatchFunc) *JobManager {
	return NewJobManagerWithStore(storeDir, nil, dispatch)
}

// NewJobManagerWithStore constructs a JobManager backed by SQLite (with JSON fallback).
func NewJobManagerWithStore(storeDir string, db *store.Store, dispatch DispatchFunc) *JobManager {
	jm := &JobManager{
		storeDir: storeDir,
		db:       db,
		dispatch: dispatch,
		jobs:     make(map[string]*liveJob),
	}
	jm.loadPersisted()
	return jm
}

func (jm *JobManager) loadPersisted() {
	if jm.db != nil {
		if recs, err := jm.db.ListWebJobs(context.Background(), 200); err == nil {
			for _, rec := range recs {
				j := Job{
					ID:          rec.JobID,
					Kind:        rec.Kind,
					Args:        rec.Args,
					Status:      rec.Status,
					ExitCode:    rec.ExitCode,
					StartedAt:   rec.StartedAt,
					FinishedAt:  rec.FinishedAt,
					DurationSec: rec.DurationSec,
					Error:       rec.Error,
					Logs:        rec.Logs,
				}
				if j.Status == "running" {
					j.Status = "cancelled"
					j.Error = "server restarted while job was running"
				}
				jm.jobs[j.ID] = &liveJob{data: j, closed: true}
			}
		}
	}
	if jm.storeDir == "" {
		return
	}
	matches, err := filepath.Glob(filepath.Join(jm.storeDir, "*.json"))
	if err != nil {
		return
	}
	for _, mp := range matches {
		raw, rErr := os.ReadFile(mp)
		if rErr != nil {
			continue
		}
		var j Job
		if json.Unmarshal(raw, &j) == nil && j.ID != "" {
			if _, exists := jm.jobs[j.ID]; exists {
				continue
			}
			if j.Status == "running" {
				j.Status = "cancelled"
				j.Error = "server restarted while job was running"
			}
			jm.jobs[j.ID] = &liveJob{data: j, closed: true}
		}
	}
}

// Start launches a new background job executing `dispatch(ctx, args, ...)` and returns its initial Job snapshot.
func (jm *JobManager) Start(kind string, args []string) (Job, error) {
	if jm.dispatch == nil {
		return Job{}, errors.New("web: job runner not configured")
	}
	now := time.Now().UTC()
	seq := jm.seq.Add(1)
	id := fmt.Sprintf("job-%s-%03d", now.Format("20060102T150405Z"), seq)

	ctx, cancel := context.WithCancel(context.Background())
	lj := &liveJob{
		data: Job{
			ID:        id,
			Kind:      kind,
			Args:      slices.Clone(args),
			Status:    "running",
			StartedAt: now.Format(time.RFC3339),
			Logs:      []string{},
		},
		cancel: cancel,
		subs:   make(map[chan JobEvent]struct{}),
	}

	jm.mu.Lock()
	jm.jobs[id] = lj
	jm.mu.Unlock()
	jm.persist(lj)

	jm.wg.Add(1)
	go jm.run(ctx, lj, now)
	return lj.snapshot(), nil
}

// Wait blocks until all running job goroutines exit or ctx is cancelled.
func (jm *JobManager) Wait(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		jm.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (jm *JobManager) run(ctx context.Context, lj *liveJob, started time.Time) {
	defer jm.wg.Done()
	pr, pw := io.Pipe()
	doneScan := make(chan struct{})
	go func() {
		defer close(doneScan)
		defer func() { _ = pr.Close() }()
		br := bufio.NewReaderSize(pr, 32*1024)
		var lineBuf []byte
		truncated := false
		for {
			chunk, isPrefix, err := br.ReadLine()
			if len(chunk) > 0 && !truncated {
				remain := maxJobLineBytes - len(lineBuf)
				if remain > 0 {
					if len(chunk) > remain {
						lineBuf = append(lineBuf, chunk[:remain]...)
						truncated = true
					} else {
						lineBuf = append(lineBuf, chunk...)
					}
				} else {
					truncated = true
				}
			}
			if !isPrefix && (len(lineBuf) > 0 || err == nil) {
				line := string(lineBuf)
				if truncated {
					line += " ...[truncated]"
				}
				lj.appendLog(line)
				lineBuf = lineBuf[:0]
				truncated = false
			}
			if err != nil {
				break
			}
		}
	}()

	code := jm.dispatch(ctx, lj.data.Args, pw, pw)
	_ = pw.Close()
	<-doneScan

	end := time.Now().UTC()
	status := "ok"
	errMsg := ""
	if ctx.Err() != nil {
		status = "cancelled"
		errMsg = "cancelled by user"
	} else if code != 0 {
		status = "failed"
		errMsg = fmt.Sprintf("command exited with code %d", code)
	}

	lj.finish(status, code, errMsg, end, end.Sub(started).Seconds())
	jm.persist(lj)
}

func (jm *JobManager) persist(lj *liveJob) {
	snap := lj.snapshot()
	if jm.db != nil {
		_ = jm.db.UpsertWebJob(context.Background(), store.WebJobRecord{
			JobID:       snap.ID,
			Kind:        snap.Kind,
			Args:        snap.Args,
			Status:      snap.Status,
			ExitCode:    snap.ExitCode,
			StartedAt:   snap.StartedAt,
			FinishedAt:  snap.FinishedAt,
			DurationSec: snap.DurationSec,
			Error:       snap.Error,
			Logs:        snap.Logs,
		})
	}
	if jm.storeDir == "" {
		return
	}
	enc, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return
	}
	_ = fsx.AtomicWrite(filepath.Join(jm.storeDir, snap.ID+".json"), append(enc, '\n'), 0o644)
}

// List returns all known jobs sorted newest-first.
func (jm *JobManager) List() []Job {
	jm.mu.RLock()
	list := make([]Job, 0, len(jm.jobs))
	for _, lj := range jm.jobs {
		snap := lj.snapshot()
		// Keep list payload light by capping inline logs to last 20 lines.
		if len(snap.Logs) > 20 {
			snap.Logs = snap.Logs[len(snap.Logs)-20:]
		}
		list = append(list, snap)
	}
	jm.mu.RUnlock()
	slices.SortFunc(list, func(a, b Job) int {
		if c := cmp.Compare(b.StartedAt, a.StartedAt); c != 0 {
			return c
		}
		return cmp.Compare(b.ID, a.ID)
	})
	return list
}

// Get returns a full Job snapshot including buffered log lines.
func (jm *JobManager) Get(id string) (Job, bool) {
	jm.mu.RLock()
	lj, ok := jm.jobs[id]
	jm.mu.RUnlock()
	if !ok {
		return Job{}, false
	}
	return lj.snapshot(), true
}

// Cancel cancels a running job by ID.
func (jm *JobManager) Cancel(id string) error {
	jm.mu.RLock()
	lj, ok := jm.jobs[id]
	jm.mu.RUnlock()
	if !ok {
		return fmt.Errorf("unknown job %q", id)
	}
	lj.mu.RLock()
	cancel := lj.cancel
	closed := lj.closed
	lj.mu.RUnlock()
	if !closed && cancel != nil {
		cancel()
	}
	return nil
}

// CancelAll cancels all currently running jobs on shutdown.
func (jm *JobManager) CancelAll() {
	jm.mu.RLock()
	defer jm.mu.RUnlock()
	for _, lj := range jm.jobs {
		lj.mu.RLock()
		if !lj.closed && lj.cancel != nil {
			lj.cancel()
		}
		lj.mu.RUnlock()
	}
}

// Subscribe attaches a listener channel to receive existing logs and live SSE events.
func (jm *JobManager) Subscribe(id string) (history []string, status string, ch chan JobEvent, unsub func(), ok bool) {
	jm.mu.RLock()
	lj, exists := jm.jobs[id]
	jm.mu.RUnlock()
	if !exists {
		return nil, "", nil, nil, false
	}

	lj.mu.Lock()
	history = slices.Clone(lj.data.Logs)
	status = lj.data.Status
	if lj.closed {
		lj.mu.Unlock()
		return history, status, nil, func() {}, true
	}
	ch = make(chan JobEvent, 128)
	lj.subs[ch] = struct{}{}
	lj.mu.Unlock()

	unsub = func() {
		lj.mu.Lock()
		delete(lj.subs, ch)
		lj.mu.Unlock()
	}
	return history, status, ch, unsub, true
}

func (lj *liveJob) snapshot() Job {
	lj.mu.RLock()
	defer lj.mu.RUnlock()
	cp := lj.data
	cp.Args = slices.Clone(lj.data.Args)
	cp.Logs = slices.Clone(lj.data.Logs)
	return cp
}

func (lj *liveJob) appendLog(line string) {
	ev := JobEvent{
		Type: "log",
		Time: time.Now().UTC().Format(time.RFC3339),
		Line: line,
	}
	lj.mu.Lock()
	lj.data.Logs = append(lj.data.Logs, line)
	if len(lj.data.Logs) > maxJobLogLines {
		lj.data.Logs = lj.data.Logs[len(lj.data.Logs)-maxJobLogLines:]
	}
	for ch := range lj.subs {
		select {
		case ch <- ev:
		default:
		}
	}
	lj.mu.Unlock()
}

func (lj *liveJob) finish(status string, exitCode int, errMsg string, end time.Time, durSec float64) {
	ev := JobEvent{
		Type:   "status",
		Time:   end.Format(time.RFC3339),
		Status: status,
		Error:  errMsg,
	}
	lj.mu.Lock()
	lj.data.Status = status
	lj.data.ExitCode = exitCode
	lj.data.Error = errMsg
	lj.data.FinishedAt = end.Format(time.RFC3339)
	lj.data.DurationSec = durSec
	lj.closed = true
	for ch := range lj.subs {
		select {
		case ch <- ev:
		default:
		}
		close(ch)
		delete(lj.subs, ch)
	}
	lj.mu.Unlock()
}
