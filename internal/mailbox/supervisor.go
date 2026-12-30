package mailbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/bdkaizer/cine-harness2go/internal/procx"
)

// Default supervisor & watchdog timings (Option C: phase-aware TurnStall vs
// ToolStall + Linux /proc PGID CPU/IO IdleToolStall + hard MaxWall).
const (
	DefaultTurnStall                  = 3 * time.Minute
	DefaultToolStall                  = 15 * time.Minute
	DefaultIdleToolStall              = 2 * time.Minute
	DefaultMaxWall                    = 60 * time.Minute
	DefaultPollInterval               = 2 * time.Second
	DefaultMilestoneDebounce          = 15 * time.Second
	DefaultKeepaliveMilestoneInterval = 5 * time.Minute
)

// Phase identifies whether the supervised worker is waiting on model reasoning
// ([PhaseModel]) or executing a local tool/subprocess ([PhaseTool]).
type Phase string

// Worker execution phases.
const (
	PhaseModel Phase = "model"
	PhaseTool  Phase = "tool"
)

// ActivityReporter receives forward-progress signals from a supervised child
// process (`procx` output taps, `agy --output-format stream-json` updates) or
// an in-process Go MCP worker wrapper. All methods are safe for concurrent use.
type ActivityReporter interface {
	// SetPGID registers (or clears with 0) the active child Unix process group ID
	// for `/proc` CPU/IO delta probing during [PhaseTool].
	SetPGID(pgid int)
	// TouchOutput records n bytes of child stdout/stderr output.
	TouchOutput(n int)
	// TouchModel records forward model-turn streaming or reasoning activity.
	TouchModel(detail string)
	// EnterTool transitions into [PhaseTool] for toolName and emits a debounced
	// ATIF milestone breadcrumb.
	EnterTool(toolName, detail string)
	// ExitTool transitions back to [PhaseModel] after toolName completes.
	ExitTool(toolName string)
	// Milestone records an explicit semantic milestone step (subject to debounce
	// unless force is true).
	Milestone(status string, force bool)
}

// WatchdogConfig configures [NewSupervisor]. Zero durations select the
// package defaults derived from the session's lease TTL.
type WatchdogConfig struct {
	// RenewInterval is how often the supervisor calls Mailbox.Renew while healthy.
	// Defaults to max(1s, LeaseTTL/3).
	RenewInterval time.Duration
	// PollInterval is how often the watchdog checks stall/wall limits and PGID
	// CPU/IO deltas. Defaults to min(DefaultPollInterval, RenewInterval).
	PollInterval time.Duration
	// TurnStall bounds silent waits in [PhaseModel] (default 3m).
	TurnStall time.Duration
	// ToolStall bounds a single continuous [PhaseTool] invocation even when
	// producing output or CPU ticks (default 15m).
	ToolStall time.Duration
	// IdleToolStall bounds completely idle [PhaseTool] periods where both pipe
	// output bytes and `/proc` PGID CPU/IO deltas remain zero (default 2m). When
	// Probe returns ok == false, IdleToolStall is skipped in favor of ToolStall.
	IdleToolStall time.Duration
	// MaxWall is the hard total wall-clock cap for the session regardless of
	// activity (default 60m, clamped to MaxLeaseTTL).
	MaxWall time.Duration
	// MilestoneDebounce rate-limits automatic ATIF milestone steps (default 15s).
	// Negative values disable debouncing (useful in unit tests).
	MilestoneDebounce time.Duration
	// KeepaliveMilestoneInterval emits a compact keepalive ATIF step during long
	// quiet builds when no semantic milestone has been logged for this duration
	// (default 5m).
	KeepaliveMilestoneInterval time.Duration
	// Probe samples `/proc` process-group CPU/IO activity. Nil defaults to
	// [procx.SamplePGID]; pass a stub in hermetic unit tests.
	Probe procx.PGIDProber
	// TickerCh optionally overrides the wall-clock ticker in hermetic tests using
	// a fake Mailbox clock. Each value sent on TickerCh triggers one supervisor
	// evaluation step.
	TickerCh <-chan time.Time
}

// Outcome is the deliverable returned by a supervised worker callback.
type Outcome struct {
	PatchPath string
	CIExit    *int
	Note      string
}

// Supervisor owns client-context lease renewal, Option C stall/wall-clock
// watchdog enforcement, child context cancellation, and concise ATIF milestone
// journaling for one [Session].
type Supervisor struct {
	sess *Session
	cfg  WatchdogConfig

	mu              sync.Mutex
	startedAt       time.Time
	nextRenewAt     time.Time
	phase           Phase
	activeTool      string
	phaseEnteredAt  time.Time
	lastModelAt     time.Time
	lastToolProgAt  time.Time
	lastMilestoneAt time.Time
	pendingStatus   string
	pgid            int
	haveSample      bool
	lastSample      procx.PGIDSample
}

// NewSupervisor binds an activity-gated lease supervisor to sess.
func NewSupervisor(sess *Session, cfg WatchdogConfig) (*Supervisor, error) {
	if sess == nil || sess.mb == nil {
		return nil, fmt.Errorf("%w: nil session", ErrInvalid)
	}
	ttl := sess.LeaseTTL()
	if ttl <= 0 {
		ttl = DefaultLeaseTTL
	}
	if cfg.RenewInterval <= 0 {
		cfg.RenewInterval = max(time.Second, ttl/3)
	}
	if cfg.TurnStall <= 0 {
		cfg.TurnStall = DefaultTurnStall
	}
	if cfg.ToolStall <= 0 {
		cfg.ToolStall = DefaultToolStall
	}
	if cfg.IdleToolStall <= 0 {
		cfg.IdleToolStall = DefaultIdleToolStall
	}
	if cfg.MaxWall <= 0 {
		cfg.MaxWall = DefaultMaxWall
	}
	if cfg.MaxWall > MaxLeaseTTL {
		cfg.MaxWall = MaxLeaseTTL
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = min(DefaultPollInterval, cfg.RenewInterval)
		if minWin := min(cfg.TurnStall, cfg.IdleToolStall) / 4; minWin > 0 && minWin < cfg.PollInterval {
			cfg.PollInterval = max(10*time.Millisecond, minWin)
		}
	}
	if cfg.MilestoneDebounce == 0 {
		cfg.MilestoneDebounce = DefaultMilestoneDebounce
	}
	if cfg.KeepaliveMilestoneInterval <= 0 {
		cfg.KeepaliveMilestoneInterval = DefaultKeepaliveMilestoneInterval
	}
	if cfg.Probe == nil {
		cfg.Probe = procx.SamplePGID
	}
	return &Supervisor{sess: sess, cfg: cfg}, nil
}

// Session returns the supervised [Session].
func (s *Supervisor) Session() *Session { return s.sess }

// Run executes fn under a supervised child context and completes or aborts the
// session atomically:
//   - If fn returns a nil error and the lease is still held, Run calls
//     [Session.Finish] with fn's [Outcome] and returns the terminal status
//     ("completed" or "failed").
//   - If the watchdog trips ([ErrWorkerStalled] or [ErrWallClockExceeded]),
//     Run cancels fn's context immediately, waits for fn (and its `-pgid`
//     subprocesses) to exit, records the failure in ATIF, and releases the
//     lease so another worker can reclaim immediately.
//   - If [Mailbox.Renew] fails with [ErrLeaseLost] or [ErrLeaseCanceled], Run
//     cancels fn's context immediately, waits for fn to exit, records the
//     abort in the local session journal without touching the mailbox lease
//     file, and returns the wrapped [ErrLeaseLost] error.
func (s *Supervisor) Run(
	parentCtx context.Context,
	fn func(ctx context.Context, rep ActivityReporter) (Outcome, error),
) (status string, err error) {
	if fn == nil {
		_ = s.sess.Abort("invalid_worker", "nil worker callback", true)
		return "failed", fmt.Errorf("%w: nil worker callback", ErrInvalid)
	}
	now := s.sess.mb.now().UTC()
	s.mu.Lock()
	s.startedAt = now
	s.nextRenewAt = now.Add(s.cfg.RenewInterval)
	s.phase = PhaseModel
	s.phaseEnteredAt = now
	s.lastModelAt = now
	s.lastToolProgAt = now
	s.mu.Unlock()

	_, _ = s.sess.RecordMilestone("start", "session started")

	workCtx, cancelWork := context.WithCancelCause(parentCtx)
	defer cancelWork(nil)

	stopLoop := make(chan struct{})
	loopDone := make(chan error, 1)
	go func() {
		loopDone <- s.loop(workCtx, cancelWork, stopLoop)
	}()

	out, fnErr := fn(workCtx, s)
	close(stopLoop)
	supErr := <-loopDone

	// Flush any pending debounced milestone before recording terminal state,
	// unless supervision aborted the run.
	if supErr == nil && fnErr == nil {
		s.flushPendingMilestone()
	}

	if supErr != nil {
		return "failed", supErr
	}
	if parentCtx.Err() != nil {
		_ = s.sess.Abort("context_canceled", parentCtx.Err().Error(), true)
		return "failed", parentCtx.Err()
	}
	if fnErr != nil {
		if errors.Is(fnErr, ErrLeaseLost) {
			_ = s.sess.Abort(abortCodeFor(fnErr), fnErr.Error(), false)
			return "failed", fnErr
		}
		note := out.Note
		if note == "" {
			note = clipUTF8(fnErr.Error(), MaxStatusBytes)
		}
		// If the worker produced a deliverable/CI outcome despite returning an
		// error, record it via Finish; otherwise Abort and release cleanly.
		if out.PatchPath != "" || out.CIExit != nil {
			st, fErr := s.sess.Finish(out.PatchPath, out.CIExit, note)
			if fErr != nil {
				_ = s.sess.Close()
				return "failed", fErr
			}
			return st, fnErr
		}
		_ = s.sess.Abort("worker_error", note, true)
		return "failed", fnErr
	}

	st, fErr := s.sess.Finish(out.PatchPath, out.CIExit, out.Note)
	if fErr != nil {
		_ = s.sess.Close()
		return "failed", fErr
	}
	return st, nil
}

func (s *Supervisor) loop(
	workCtx context.Context,
	cancelWork context.CancelCauseFunc,
	stopLoop <-chan struct{},
) error {
	var tickCh <-chan time.Time
	if s.cfg.TickerCh != nil {
		tickCh = s.cfg.TickerCh
	} else {
		tk := time.NewTicker(s.cfg.PollInterval)
		defer tk.Stop()
		tickCh = tk.C
	}

	for {
		select {
		case <-stopLoop:
			return nil
		case <-workCtx.Done():
			return nil
		case <-tickCh:
			if abortErr := s.step(); abortErr != nil {
				cancelWork(abortErr)
				// Wait for the worker callback (and any procx -pgid children)
				// to terminate before mutating terminal ATIF/lease state.
				<-stopLoop
				releaseLease := !errors.Is(abortErr, ErrLeaseLost)
				_ = s.sess.Abort(abortCodeFor(abortErr), abortErr.Error(), releaseLease)
				return abortErr
			}
		}
	}
}

// step runs one watchdog + lease-renewal evaluation cycle.
func (s *Supervisor) step() error {
	now := s.sess.mb.now().UTC()

	s.mu.Lock()
	// Sample /proc PGID CPU/IO deltas while a child PGID is registered in PhaseTool.
	if s.phase == PhaseTool && s.pgid > 0 && s.cfg.Probe != nil {
		if sample, ok := s.cfg.Probe(s.pgid); ok {
			if !s.haveSample {
				s.haveSample = true
				s.lastSample = sample
			} else if sample.CPUTicks > s.lastSample.CPUTicks || sample.IOBytes > s.lastSample.IOBytes {
				s.lastSample = sample
				s.lastToolProgAt = now
			}
		} else {
			// Probe unavailable (non-Linux or sandboxed PID namespace); mark
			// haveSample false so IdleToolStall degrades cleanly to ToolStall.
			s.haveSample = false
		}
	}

	// 1. Unconditional hard wall-clock cap.
	if wallElapsed := now.Sub(s.startedAt); wallElapsed >= s.cfg.MaxWall {
		maxWall := s.cfg.MaxWall
		s.mu.Unlock()
		return fmt.Errorf("%w: elapsed %s >= %s", ErrWallClockExceeded, wallElapsed.Round(time.Millisecond), maxWall)
	}

	// 2. Phase-aware stall watchdog (Option C).
	switch s.phase {
	case PhaseTool:
		toolElapsed := now.Sub(s.phaseEnteredAt)
		if toolElapsed > s.cfg.ToolStall {
			tool := s.activeTool
			limit := s.cfg.ToolStall
			s.mu.Unlock()
			return fmt.Errorf("%w: tool %q active %s > %s", ErrWorkerStalled, tool, toolElapsed.Round(time.Millisecond), limit)
		}
		if s.haveSample {
			idleElapsed := now.Sub(s.lastToolProgAt)
			if idleElapsed > s.cfg.IdleToolStall {
				tool := s.activeTool
				limit := s.cfg.IdleToolStall
				s.mu.Unlock()
				return fmt.Errorf("%w: tool %q idle (0 output / 0 CPU-IO delta) for %s > %s", ErrWorkerStalled, tool, idleElapsed.Round(time.Millisecond), limit)
			}
		}
	default: // PhaseModel
		turnIdle := now.Sub(s.lastModelAt)
		if turnIdle > s.cfg.TurnStall {
			limit := s.cfg.TurnStall
			s.mu.Unlock()
			return fmt.Errorf("%w: model turn silent for %s > %s", ErrWorkerStalled, turnIdle.Round(time.Millisecond), limit)
		}
	}

	// Flush any debounced milestone whose debounce window has elapsed.
	var flushStatus string
	if s.pendingStatus != "" && (s.cfg.MilestoneDebounce < 0 || now.Sub(s.lastMilestoneAt) >= s.cfg.MilestoneDebounce) {
		flushStatus = s.pendingStatus
		s.pendingStatus = ""
		s.lastMilestoneAt = now
	}

	dueRenew := !now.Before(s.nextRenewAt)
	needKeepaliveMS := dueRenew && flushStatus == "" &&
		(s.lastMilestoneAt.IsZero() || now.Sub(s.lastMilestoneAt) >= s.cfg.KeepaliveMilestoneInterval)
	activePhase := s.phase
	activeTool := s.activeTool
	s.mu.Unlock()

	if flushStatus != "" {
		_, _ = s.sess.RecordMilestone("phase", flushStatus)
	}

	// 3. Renew lease only after passing all watchdog checks.
	if dueRenew {
		if _, err := s.sess.RenewLease(); err != nil {
			return err
		}
		s.mu.Lock()
		s.nextRenewAt = now.Add(s.cfg.RenewInterval)
		if needKeepaliveMS {
			s.lastMilestoneAt = now
		}
		s.mu.Unlock()

		if needKeepaliveMS {
			msg := "keepalive (" + string(activePhase) + ")"
			if activePhase == PhaseTool && activeTool != "" {
				msg = "keepalive (tool: " + activeTool + ")"
			}
			_, _ = s.sess.RecordMilestone("keepalive", msg)
		}
	}
	return nil
}

func abortCodeFor(err error) string {
	switch {
	case errors.Is(err, ErrLeaseCanceled):
		return "lease_canceled"
	case errors.Is(err, ErrLeaseLost):
		return "lease_lost"
	case errors.Is(err, ErrWallClockExceeded):
		return "wall_clock_exceeded"
	case errors.Is(err, ErrWorkerStalled):
		return "worker_stalled"
	default:
		return "task_aborted"
	}
}

// SetPGID implements [ActivityReporter].
func (s *Supervisor) SetPGID(pgid int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pgid != pgid {
		s.pgid = pgid
		s.haveSample = false
		s.lastSample = procx.PGIDSample{}
		if pgid > 0 && s.cfg.Probe != nil {
			if sample, ok := s.cfg.Probe(pgid); ok {
				s.haveSample = true
				s.lastSample = sample
			}
		}
	}
}

// TouchOutput implements [ActivityReporter].
func (s *Supervisor) TouchOutput(n int) {
	if n <= 0 {
		return
	}
	now := s.sess.mb.now().UTC()
	s.mu.Lock()
	s.lastToolProgAt = now
	if s.phase == PhaseModel {
		s.lastModelAt = now
	}
	s.mu.Unlock()
}

// TouchModel implements [ActivityReporter].
func (s *Supervisor) TouchModel(detail string) {
	now := s.sess.mb.now().UTC()
	s.mu.Lock()
	s.lastModelAt = now
	s.mu.Unlock()
	if trimmed := strings.TrimSpace(detail); trimmed != "" {
		s.recordDebounced("phase", trimmed, false)
	}
}

// EnterTool implements [ActivityReporter].
func (s *Supervisor) EnterTool(toolName, detail string) {
	now := s.sess.mb.now().UTC()
	name := strings.TrimSpace(toolName)
	if name == "" {
		name = "tool"
	}
	s.mu.Lock()
	s.phase = PhaseTool
	s.activeTool = name
	s.phaseEnteredAt = now
	s.lastToolProgAt = now
	s.lastModelAt = now
	if s.pgid > 0 && s.cfg.Probe != nil {
		if sample, ok := s.cfg.Probe(s.pgid); ok {
			s.haveSample = true
			s.lastSample = sample
		} else {
			s.haveSample = false
		}
	}
	s.mu.Unlock()

	msg := "tool: " + name
	if d := strings.TrimSpace(detail); d != "" {
		msg += " — " + d
	}
	s.recordDebounced("tool", msg, false)
}

// ExitTool implements [ActivityReporter].
func (s *Supervisor) ExitTool(_ string) {
	now := s.sess.mb.now().UTC()
	s.mu.Lock()
	s.phase = PhaseModel
	s.activeTool = ""
	s.phaseEnteredAt = now
	s.lastModelAt = now
	s.lastToolProgAt = now
	s.mu.Unlock()
}

// Milestone implements [ActivityReporter].
func (s *Supervisor) Milestone(status string, force bool) {
	trimmed := strings.TrimSpace(status)
	if trimmed == "" {
		return
	}
	now := s.sess.mb.now().UTC()
	s.mu.Lock()
	s.lastModelAt = now
	s.lastToolProgAt = now
	s.mu.Unlock()
	s.recordDebounced("milestone", trimmed, force)
}

func (s *Supervisor) recordDebounced(kind, status string, force bool) {
	status = clipUTF8(status, MaxStatusBytes)
	now := s.sess.mb.now().UTC()
	s.mu.Lock()
	if !force && s.cfg.MilestoneDebounce > 0 && !s.lastMilestoneAt.IsZero() && now.Sub(s.lastMilestoneAt) < s.cfg.MilestoneDebounce {
		s.pendingStatus = status
		s.mu.Unlock()
		return
	}
	s.pendingStatus = ""
	s.lastMilestoneAt = now
	s.mu.Unlock()
	_, _ = s.sess.RecordMilestone(kind, status)
}

func (s *Supervisor) flushPendingMilestone() {
	s.mu.Lock()
	pending := s.pendingStatus
	s.pendingStatus = ""
	if pending != "" {
		s.lastMilestoneAt = s.sess.mb.now().UTC()
	}
	s.mu.Unlock()
	if pending != "" {
		_, _ = s.sess.RecordMilestone("phase", pending)
	}
}

func clipUTF8(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// ParseAgyStreamLine inspects one NDJSON line emitted by
// `agy --output-format stream-json` (`spec/agy-cli.lock.md` §2.2) and forwards
// model/tool activity and concise milestone transitions into rep. Malformed or
// non-JSON lines still count as child output via [ActivityReporter.TouchOutput]
// when handled by `procx.Spec.OnOutput`.
func ParseAgyStreamLine(line string, rep ActivityReporter) {
	if rep == nil {
		return
	}
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "{") {
		return
	}
	var ev struct {
		Event      string `json:"event"`
		StepUpdate *struct {
			StepType string `json:"step_type"`
			State    string `json:"state"`
			ToolName string `json:"tool_name"`
			ToolInfo *struct {
				Name       string         `json:"name"`
				Parameters map[string]any `json:"parameters"`
			} `json:"tool_info"`
		} `json:"step_update"`
	}
	if err := json.Unmarshal([]byte(trimmed), &ev); err != nil {
		return
	}
	switch ev.Event {
	case "init":
		rep.TouchModel("agy session initialized")
	case "result":
		rep.Milestone("agy turn completed", true)
	case "step_update":
		su := ev.StepUpdate
		if su == nil {
			rep.TouchModel("")
			return
		}
		switch su.StepType {
		case "tool":
			name := su.ToolName
			var detail string
			if su.ToolInfo != nil {
				if name == "" {
					name = su.ToolInfo.Name
				}
				detail = summarizeToolParams(name, su.ToolInfo.Parameters)
			}
			if strings.EqualFold(su.State, "ACTIVE") {
				rep.EnterTool(name, detail)
			} else {
				rep.ExitTool(name)
			}
		case "agent_response":
			rep.TouchModel("")
		default:
			rep.TouchModel("")
		}
	}
}

func summarizeToolParams(toolName string, params map[string]any) string {
	if len(params) == 0 {
		return ""
	}
	for _, key := range []string{"toolSummary", "Path", "path", "CommandLine", "command", "query"} {
		if v, ok := params[key].(string); ok {
			v = strings.TrimSpace(strings.ReplaceAll(v, "\n", " "))
			if v != "" {
				return clipUTF8(v, 120)
			}
		}
	}
	_ = toolName
	return ""
}
