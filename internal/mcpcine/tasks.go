package mcpcine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// MCP Task states (`io.modelcontextprotocol/tasks`, worker-autonomy subset:
// omits `input_required` so headless lanes never wedge on interactive stdin).
const (
	TaskStatusWorking   = "working"
	TaskStatusCompleted = "completed"
	TaskStatusFailed    = "failed"
	TaskStatusCancelled = "cancelled"
)

// TaskSupport declares a tool's `execution.taskSupport` contract in `tools/list`.
const (
	TaskSupportForbidden = "forbidden"
	TaskSupportOptional  = "optional"
	TaskSupportRequired  = "required"
)

// Task limits.
const (
	maxRetainedTasks = 128
	maxTaskWaitMS    = 30_000
	defaultPollMS    = 2_000
)

// Sentinel task errors.
var (
	ErrTaskNotFound = errors.New("mcpcine: task not found")
)

// TaskView is the wire representation returned by `CreateTaskResult`,
// `tasks/get`, `tasks/list`, `tasks/cancel`, and `notifications/tasks/status`.
// It dual-emits both SEP-2663 (`2026-07-28`: `resultType`, `ttlMs`,
// `pollIntervalMs`) and `2025-11-25` (`ttl`, `pollInterval`) fields for full
// cross-version compatibility.
type TaskView struct {
	ResultType     string         `json:"resultType,omitempty"`
	TaskID         string         `json:"taskId"`
	ToolName       string         `json:"toolName,omitempty"`
	Status         string         `json:"status"`
	StatusMessage  string         `json:"statusMessage,omitempty"`
	CreatedAt      string         `json:"createdAt"`
	LastUpdatedAt  string         `json:"lastUpdatedAt"`
	TTL            int64          `json:"ttl,omitempty"`
	TTLMS          int64          `json:"ttlMs,omitempty"`
	PollInterval   int64          `json:"pollInterval,omitempty"`
	PollIntervalMS int64          `json:"pollIntervalMs,omitempty"`
	Milestones     []string       `json:"milestones,omitempty"`
	SessionID      string         `json:"sessionId,omitempty"`
	MailboxTaskID  string         `json:"mailboxTaskId,omitempty"`
	Result         map[string]any `json:"result,omitempty"`
}

func isTerminalTaskStatus(st string) bool {
	return st == TaskStatusCompleted || st == TaskStatusFailed || st == TaskStatusCancelled
}

type managedTask struct {
	mu           sync.Mutex
	notifyCh     chan struct{} // closed and replaced on every state/milestone update
	view         TaskView
	milestoneSeq int
	cancel       context.CancelCauseFunc
	done         chan struct{}
}

func (mt *managedTask) snapshot() (TaskView, int, <-chan struct{}) {
	mt.mu.Lock()
	defer mt.mu.Unlock()
	cp := mt.view
	cp.Milestones = slices.Clone(mt.view.Milestones)
	return cp, mt.milestoneSeq, mt.notifyCh
}

func (mt *managedTask) wakeLocked() {
	close(mt.notifyCh)
	mt.notifyCh = make(chan struct{})
}

// TaskHandle lets an async MCP tool report intermediate phase/milestone updates
// and attach mailbox session identifiers while executing in the background.
type TaskHandle struct {
	mt     *managedTask
	notify func(method string, params any)
	now    func() time.Time
}

// BindSession records the underlying mailbox session & task IDs on the MCP task.
func (h *TaskHandle) BindSession(sessionID, mailboxTaskID string) {
	if h == nil || h.mt == nil {
		return
	}
	h.mt.mu.Lock()
	h.mt.view.SessionID = sessionID
	h.mt.view.MailboxTaskID = mailboxTaskID
	h.mt.view.LastUpdatedAt = h.now().UTC().Format(time.RFC3339Nano)
	h.mt.milestoneSeq++
	h.mt.wakeLocked()
	snap := h.mt.view
	snap.Milestones = slices.Clone(h.mt.view.Milestones)
	h.mt.mu.Unlock()
	if h.notify != nil {
		h.notify("notifications/tasks/status", snap)
	}
}

// UpdateStatus updates the task's `statusMessage`, appends a bounded milestone
// breadcrumb, wakes any `wait_ms` long-polling client immediately, and emits
// `notifications/tasks/status`.
func (h *TaskHandle) UpdateStatus(msg string) {
	if h == nil || h.mt == nil || msg == "" {
		return
	}
	clipped := capText(msg, 240)
	h.mt.mu.Lock()
	if isTerminalTaskStatus(h.mt.view.Status) {
		h.mt.mu.Unlock()
		return
	}
	h.mt.view.StatusMessage = clipped
	h.mt.view.LastUpdatedAt = h.now().UTC().Format(time.RFC3339Nano)
	h.mt.view.Milestones = append(h.mt.view.Milestones, clipped)
	if len(h.mt.view.Milestones) > 16 {
		h.mt.view.Milestones = slices.Clone(h.mt.view.Milestones[len(h.mt.view.Milestones)-16:])
	}
	h.mt.milestoneSeq++
	h.mt.wakeLocked()
	snap := h.mt.view
	snap.Milestones = slices.Clone(h.mt.view.Milestones)
	h.mt.mu.Unlock()
	if h.notify != nil {
		h.notify("notifications/tasks/status", snap)
	}
}

// TaskManager owns active and recently completed async MCP Tasks for one [Server].
type TaskManager struct {
	now    func() time.Time
	notify func(method string, params any)

	seq   atomic.Int64
	mu    sync.Mutex
	order []string
	tasks map[string]*managedTask
	wg    sync.WaitGroup
}

func newTaskManager(now func() time.Time, notify func(method string, params any)) *TaskManager {
	if now == nil {
		now = time.Now
	}
	return &TaskManager{
		now:    now,
		notify: notify,
		tasks:  make(map[string]*managedTask),
	}
}

// Spawn creates a new `working` MCP Task, launches fn in a tracked goroutine
// bound to serverCtx, and returns its initial [TaskView] immediately.
func (tm *TaskManager) Spawn(
	serverCtx context.Context,
	toolName string,
	ttlMS int64,
	fn func(ctx context.Context, th *TaskHandle) (toolOutput, error),
) TaskView {
	id := fmt.Sprintf("task-%06d", tm.seq.Add(1))
	nowStr := tm.now().UTC().Format(time.RFC3339Nano)
	if ttlMS <= 0 {
		ttlMS = int64((30 * time.Minute) / time.Millisecond)
	}
	tctx, cancel := context.WithCancelCause(serverCtx)
	mt := &managedTask{
		notifyCh: make(chan struct{}),
		cancel:   cancel,
		done:     make(chan struct{}),
		view: TaskView{
			ResultType:     "complete",
			TaskID:         id,
			ToolName:       toolName,
			Status:         TaskStatusWorking,
			StatusMessage:  "started " + toolName,
			CreatedAt:      nowStr,
			LastUpdatedAt:  nowStr,
			TTL:            ttlMS,
			TTLMS:          ttlMS,
			PollInterval:   defaultPollMS,
			PollIntervalMS: defaultPollMS,
		},
	}

	tm.mu.Lock()
	tm.tasks[id] = mt
	tm.order = append(tm.order, id)
	tm.pruneLocked()
	tm.mu.Unlock()

	th := &TaskHandle{mt: mt, notify: tm.notify, now: tm.now}

	tm.wg.Go(func() {
		defer close(mt.done)
		defer cancel(nil)

		out, err := fn(tctx, th)
		stamp := tm.now().UTC().Format(time.RFC3339Nano)

		mt.mu.Lock()
		switch {
		case errors.Is(context.Cause(tctx), context.Canceled) || errors.Is(err, context.Canceled) || mt.view.Status == TaskStatusCancelled:
			mt.view.Status = TaskStatusCancelled
			if mt.view.StatusMessage == "" || mt.view.StatusMessage == "started "+toolName {
				mt.view.StatusMessage = "cancelled"
			}
			mt.view.Result = encodeToolCallResult(toolOutput{
				Summary: "Task cancelled: " + mt.view.StatusMessage,
				Data: map[string]any{
					"task_id": id,
					"status":  TaskStatusCancelled,
				},
			}, true)
		case err != nil:
			mt.view.Status = TaskStatusFailed
			mt.view.StatusMessage = capText(err.Error(), 240)
			mt.view.Result = encodeToolCallResult(toolOutput{
				Summary: err.Error(),
				Data:    out.Data,
			}, true)
		default:
			mt.view.Status = TaskStatusCompleted
			if out.Summary != "" {
				mt.view.StatusMessage = capText(firstLine(out.Summary), 240)
			} else {
				mt.view.StatusMessage = "completed"
			}
			mt.view.Result = encodeToolCallResult(out, out.IsError)
			if out.IsError {
				mt.view.Status = TaskStatusFailed
			}
		}
		mt.view.LastUpdatedAt = stamp
		mt.milestoneSeq++
		mt.wakeLocked()
		snap := mt.view
		snap.Milestones = slices.Clone(mt.view.Milestones)
		mt.mu.Unlock()

		if tm.notify != nil {
			tm.notify("notifications/tasks/status", snap)
		}
	})

	snap, _, _ := mt.snapshot()
	if tm.notify != nil {
		tm.notify("notifications/tasks/status", snap)
	}
	return snap
}

func (tm *TaskManager) pruneLocked() {
	for len(tm.order) > maxRetainedTasks {
		victimID := ""
		victimIdx := -1
		for i, id := range tm.order {
			mt := tm.tasks[id]
			if mt == nil {
				victimID, victimIdx = id, i
				break
			}
			mt.mu.Lock()
			term := isTerminalTaskStatus(mt.view.Status)
			mt.mu.Unlock()
			if term {
				victimID, victimIdx = id, i
				break
			}
		}
		if victimIdx < 0 {
			break
		}
		delete(tm.tasks, victimID)
		tm.order = slices.Delete(tm.order, victimIdx, victimIdx+1)
	}
}

// Get retrieves taskID's current [TaskView]. When waitMS > 0 (clamped to
// 30,000 ms) and the task is still `working`, Get long-polls until the task
// either reaches a terminal state, records a new milestone/status update (when
// wakeOnMilestone is true), waitMS elapses, or ctx is cancelled.
func (tm *TaskManager) Get(ctx context.Context, taskID string, waitMS int, wakeOnMilestone bool) (TaskView, error) {
	tm.mu.Lock()
	mt, ok := tm.tasks[taskID]
	tm.mu.Unlock()
	if !ok {
		return TaskView{}, fmt.Errorf("%w: %s", ErrTaskNotFound, taskID)
	}

	view, startSeq, ch := mt.snapshot()
	if waitMS <= 0 || isTerminalTaskStatus(view.Status) {
		return view, nil
	}
	if waitMS > maxTaskWaitMS {
		waitMS = maxTaskWaitMS
	}
	timer := time.NewTimer(time.Duration(waitMS) * time.Millisecond)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			v, _, _ := mt.snapshot()
			return v, ctx.Err()
		case <-timer.C:
			v, _, _ := mt.snapshot()
			return v, nil
		case <-ch:
			var curSeq int
			view, curSeq, ch = mt.snapshot()
			if isTerminalTaskStatus(view.Status) || (wakeOnMilestone && curSeq != startSeq) {
				return view, nil
			}
		}
	}
}

// List returns all retained tasks in creation order.
func (tm *TaskManager) List() []TaskView {
	tm.mu.Lock()
	ids := slices.Clone(tm.order)
	mts := make([]*managedTask, 0, len(ids))
	for _, id := range ids {
		if mt := tm.tasks[id]; mt != nil {
			mts = append(mts, mt)
		}
	}
	tm.mu.Unlock()

	out := make([]TaskView, 0, len(mts))
	for _, mt := range mts {
		v, _, _ := mt.snapshot()
		out = append(out, v)
	}
	return out
}

type taskWithSeq struct {
	view TaskView
	seq  int
}

func (tm *TaskManager) listWithSeq() []taskWithSeq {
	tm.mu.Lock()
	ids := slices.Clone(tm.order)
	mts := make([]*managedTask, 0, len(ids))
	for _, id := range ids {
		if mt := tm.tasks[id]; mt != nil {
			mts = append(mts, mt)
		}
	}
	tm.mu.Unlock()

	out := make([]taskWithSeq, 0, len(mts))
	for _, mt := range mts {
		v, seq, _ := mt.snapshot()
		out = append(out, taskWithSeq{view: v, seq: seq})
	}
	return out
}

// Cancel triggers cooperative-plus-process-group cancellation on taskID and
// marks it `cancelled` if still working.
func (tm *TaskManager) Cancel(taskID, reason string) (TaskView, error) {
	tm.mu.Lock()
	mt, ok := tm.tasks[taskID]
	tm.mu.Unlock()
	if !ok {
		return TaskView{}, fmt.Errorf("%w: %s", ErrTaskNotFound, taskID)
	}

	msg := "cancelled by client"
	if reason != "" {
		msg = "cancelled: " + capText(reason, 200)
	}
	mt.mu.Lock()
	if !isTerminalTaskStatus(mt.view.Status) {
		mt.view.Status = TaskStatusCancelled
		mt.view.StatusMessage = msg
		mt.view.LastUpdatedAt = tm.now().UTC().Format(time.RFC3339Nano)
		mt.milestoneSeq++
		mt.wakeLocked()
	}
	cancelFn := mt.cancel
	snap := mt.view
	snap.Milestones = slices.Clone(mt.view.Milestones)
	mt.mu.Unlock()

	if cancelFn != nil {
		cancelFn(context.Canceled)
	}
	return snap, nil
}

// CancelAllAndWait cancels all active tasks and waits for every background
// task goroutine to terminate cleanly.
func (tm *TaskManager) CancelAllAndWait() {
	tm.mu.Lock()
	mts := make([]*managedTask, 0, len(tm.tasks))
	for _, mt := range tm.tasks {
		mts = append(mts, mt)
	}
	tm.mu.Unlock()
	for _, mt := range mts {
		mt.mu.Lock()
		c := mt.cancel
		mt.mu.Unlock()
		if c != nil {
			c(context.Canceled)
		}
	}
	tm.wg.Wait()
}

func firstLine(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' || s[i] == '\r' {
			return s[:i]
		}
	}
	return s
}

func parseInt64Flexible(raw json.RawMessage) int64 {
	if len(raw) == 0 {
		return 0
	}
	var n int64
	if json.Unmarshal(raw, &n) == nil {
		return n
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		v, _ := strconv.ParseInt(s, 10, 64)
		return v
	}
	return 0
}
