// Package procx executes external subprocesses in isolated Unix process groups
// with deterministic wall-clock timeouts, SIGTERM-then-SIGKILL group cleanup,
// and parent-death signal protection.
package procx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

// DefaultGracePeriod is the delay between SIGTERM and SIGKILL when terminating
// a timed-out or cancelled subprocess group.
const DefaultGracePeriod = 5 * time.Second

// TimeoutError reports that a subprocess exceeded its configured wall-clock limit.
type TimeoutError struct {
	After time.Duration
}

// Error formats the timeout message matching Harness²'s `timeout after Ns` convention.
func (e *TimeoutError) Error() string {
	secs := int(e.After.Round(time.Second) / time.Second)
	if secs <= 0 {
		return fmt.Sprintf("timeout after %s", e.After)
	}
	return fmt.Sprintf("timeout after %ds", secs)
}

// ErrOutputOverflow is returned when a subprocess exceeds Spec.MaxStdoutBytes.
var ErrOutputOverflow = errors.New("procx: stdout exceeded limit")

// Spec describes one external subprocess invocation.
type Spec struct {
	Bin            string
	Args           []string
	Dir            string
	Env            []string
	Stdin          io.Reader
	Timeout        time.Duration
	Grace          time.Duration
	MaxStdoutBytes int // optional cap on captured stdout; >0 fails with ErrOutputOverflow when exceeded
}

// Result captures the exit status, streams, and elapsed wall duration of a finished command.
type Result struct {
	ExitCode int
	Stdout   string
	Stderr   string
	Duration time.Duration
	TimedOut bool
}

// Registry tracks live subprocess group IDs so a top-level shutdown handler can
// terminate all active descendant trees cleanly. Note that Unix PGIDs become
// eligible for reuse once the group leader is reaped (`cmd.Wait`), so callers
// remove each PGID immediately upon `cmd.Wait` completion; a residual microsecond
// window exists between `Wait` returning and `remove`.
type Registry struct {
	mu    sync.Mutex
	pgids map[int]struct{}
}

// NewRegistry creates an empty process-group registry.
func NewRegistry() *Registry {
	return &Registry{pgids: make(map[int]struct{})}
}

func (r *Registry) add(pgid int) {
	if r == nil || pgid <= 0 {
		return
	}
	r.mu.Lock()
	r.pgids[pgid] = struct{}{}
	r.mu.Unlock()
}

func (r *Registry) remove(pgid int) {
	if r == nil || pgid <= 0 {
		return
	}
	r.mu.Lock()
	delete(r.pgids, pgid)
	r.mu.Unlock()
}

// KillAll sends SIGKILL to every currently registered process group.
func (r *Registry) KillAll() {
	if r == nil {
		return
	}
	r.mu.Lock()
	ids := make([]int, 0, len(r.pgids))
	for id := range r.pgids {
		ids = append(ids, id)
	}
	r.mu.Unlock()
	for _, pgid := range ids {
		// Ignore ESRCH if the group exited concurrently between snapshot and signal.
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
	}
}

// DefaultRegistry is the process-wide subprocess group registry.
var DefaultRegistry = NewRegistry()

// Run executes spec in its own Unix process group and waits for completion or
// timeout. When Timeout > 0 and expires, Run terminates the entire process group
// and returns a *TimeoutError alongside the captured partial Result.
func Run(ctx context.Context, spec Spec) (Result, error) {
	return RunWithRegistry(ctx, DefaultRegistry, spec)
}

// RunWithRegistry executes spec like Run while recording the live process group in reg.
func RunWithRegistry(ctx context.Context, reg *Registry, spec Spec) (Result, error) {
	if spec.Bin == "" {
		return Result{}, errors.New("procx: binary path must not be empty")
	}

	runCtx := ctx
	var cancel context.CancelFunc
	if spec.Timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, spec.Timeout)
		defer cancel()
	}

	grace := spec.Grace
	if grace <= 0 {
		grace = DefaultGracePeriod
	}

	cmd := exec.CommandContext(runCtx, spec.Bin, spec.Args...)
	cmd.Dir = spec.Dir
	if spec.Env != nil {
		cmd.Env = spec.Env
	}
	cmd.Stdin = spec.Stdin
	// Note: Linux delivers Pdeathsig when the specific OS thread that forked the
	// child exits; Go's stdlib syscall.forkAndExecInChild locks the OS thread across
	// fork+exec on Linux (golang/go#27505) so pooled worker threads are not terminated
	// mid-spawn, and process-group signals (-pgid) remain the primary teardown mechanism.
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid:   true,
		Pdeathsig: syscall.SIGKILL,
	}

	var stdoutBuf, stderrBuf bytes.Buffer
	stdoutCap := &cappedBuffer{buf: &stdoutBuf, max: spec.MaxStdoutBytes}
	if spec.MaxStdoutBytes > 0 {
		cmd.Stdout = stdoutCap
	} else {
		cmd.Stdout = &stdoutBuf
	}
	cmd.Stderr = &stderrBuf

	var killTimerMu sync.Mutex
	var killTimer *time.Timer
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		pgid := cmd.Process.Pid
		err := syscall.Kill(-pgid, syscall.SIGTERM)
		killTimerMu.Lock()
		killTimer = time.AfterFunc(grace, func() {
			// Escalate to SIGKILL on the process group if descendants survive grace.
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
		})
		killTimerMu.Unlock()
		return err
	}
	cmd.WaitDelay = grace + 250*time.Millisecond

	start := time.Now()
	if err := cmd.Start(); err != nil {
		return Result{}, fmt.Errorf("procx: start %s: %w", spec.Bin, err)
	}
	pgid := cmd.Process.Pid
	reg.add(pgid)
	var waitErr error
	defer func() {
		reg.remove(pgid)
		killTimerMu.Lock()
		if killTimer != nil {
			killTimer.Stop()
		}
		killTimerMu.Unlock()
		// Reap any straggling background grandchildren only on error/cancel
		// to avoid signalling an unrelated process group after clean exit PID reuse.
		if waitErr != nil || runCtx.Err() != nil {
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
		}
	}()

	waitErr = cmd.Wait()
	dur := time.Since(start)
	res := Result{
		ExitCode: 0,
		Stdout:   stdoutBuf.String(),
		Stderr:   stderrBuf.String(),
		Duration: dur,
	}

	if stdoutCap.overflowed {
		return res, fmt.Errorf("%w (%s > %d bytes)", ErrOutputOverflow, spec.Bin, spec.MaxStdoutBytes)
	}

	if errors.Is(runCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
		res.TimedOut = true
		res.ExitCode = 124
		return res, &TimeoutError{After: spec.Timeout}
	}

	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
			if res.ExitCode < 0 {
				if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
					res.ExitCode = 128 + int(ws.Signal())
				}
			}
			return res, nil
		}
		return res, fmt.Errorf("procx: wait %s: %w", spec.Bin, waitErr)
	}
	return res, nil
}

type cappedBuffer struct {
	buf        *bytes.Buffer
	max        int
	overflowed bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	origLen := len(p)
	if c.overflowed {
		return origLen, nil
	}
	rem := c.max - c.buf.Len()
	if len(p) > rem {
		if rem > 0 {
			_, _ = c.buf.Write(p[:rem])
		}
		c.overflowed = true
		return origLen, nil
	}
	_, err := c.buf.Write(p)
	return origLen, err
}
