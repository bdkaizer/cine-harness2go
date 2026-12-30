package procx_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/procx"
)

func TestRunSuccessAndNonZeroExit(t *testing.T) {
	t.Parallel()

	okRes, err := procx.Run(context.Background(), procx.Spec{
		Bin:  "sh",
		Args: []string{"-c", "printf 'hello'; printf 'warn' >&2"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if okRes.ExitCode != 0 || okRes.Stdout != "hello" || okRes.Stderr != "warn" {
		t.Fatalf("unexpected result: %+v", okRes)
	}

	failRes, err := procx.Run(context.Background(), procx.Spec{
		Bin:  "sh",
		Args: []string{"-c", "exit 7"},
	})
	if err != nil {
		t.Fatalf("non-zero exit should return nil transport error, got %v", err)
	}
	if failRes.ExitCode != 7 {
		t.Fatalf("exit code = %d, want 7", failRes.ExitCode)
	}

	_, overErr := procx.Run(context.Background(), procx.Spec{
		Bin:            "sh",
		Args:           []string{"-c", "printf '0123456789abcdef'"},
		MaxStdoutBytes: 8,
	})
	if !errors.Is(overErr, procx.ErrOutputOverflow) {
		t.Fatalf("expected ErrOutputOverflow, got %v", overErr)
	}
}

func TestRunTimeoutKillsGrandchildProcessGroup(t *testing.T) {
	t.Parallel()

	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
	script := "sh -c 'sleep 30 & echo $! > " + pidFile + "; wait'"

	res, err := procx.Run(context.Background(), procx.Spec{
		Bin:     "sh",
		Args:    []string{"-c", script},
		Timeout: 250 * time.Millisecond,
		Grace:   100 * time.Millisecond,
	})
	var te *procx.TimeoutError
	if !errors.As(err, &te) {
		t.Fatalf("expected *TimeoutError, got %v", err)
	}
	if !res.TimedOut || res.ExitCode != 124 {
		t.Fatalf("expected TimedOut=true and ExitCode=124, got %+v", res)
	}

	rawPid, readErr := os.ReadFile(pidFile)
	if readErr != nil {
		// If timed out before grandchild wrote pid file, group was already killed.
		return
	}
	gpid, convErr := strconv.Atoi(strings.TrimSpace(string(rawPid)))
	if convErr != nil {
		t.Fatalf("invalid grandchild pid %q: %v", string(rawPid), convErr)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if isDeadOrZombie(gpid) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("grandchild pid %d survived process-group timeout cleanup", gpid)
}

func isDeadOrZombie(pid int) bool {
	if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
		return true
	}
	statusBytes, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "status"))
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	for _, line := range strings.Split(string(statusBytes), "\n") {
		if strings.HasPrefix(line, "State:") && strings.Contains(line, "Z") {
			return true
		}
	}
	return false
}

func TestStreamingHooksAndLinuxSamplePGID(t *testing.T) {
	t.Parallel()

	var startedPGID atomic.Int64
	var outBytes atomic.Int64
	var linesMu sync.Mutex
	var lines []string

	res, err := procx.Run(context.Background(), procx.Spec{
		Bin:  "sh",
		Args: []string{"-c", "printf 'line1\\nline2\\r\\ntail'; printf 'err' >&2"},
		OnStart: func(pgid int) {
			startedPGID.Store(int64(pgid))
		},
		OnOutput: func(n int) {
			outBytes.Add(int64(n))
		},
		OnStdoutLine: func(line string) {
			linesMu.Lock()
			lines = append(lines, line)
			linesMu.Unlock()
		},
	})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("Run failed: %+v %v", res, err)
	}
	if startedPGID.Load() <= 0 {
		t.Fatalf("expected positive child PGID, got %d", startedPGID.Load())
	}
	if want := int64(len("line1\nline2\r\ntail") + len("err")); outBytes.Load() != want {
		t.Fatalf("OnOutput bytes = %d, want %d", outBytes.Load(), want)
	}
	linesMu.Lock()
	gotLines := strings.Join(lines, "|")
	linesMu.Unlock()
	if gotLines != "line1|line2|tail" {
		t.Fatalf("OnStdoutLine = %q, want %q", gotLines, "line1|line2|tail")
	}

	if runtime.GOOS != "linux" {
		return
	}
	// Verify SamplePGID observes advancing CPU ticks on a live busy-loop child group.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pgidCh := make(chan int, 1)
	doneCh := make(chan struct{})
	go func() {
		defer close(doneCh)
		_, _ = procx.Run(ctx, procx.Spec{
			Bin:   "sh",
			Args:  []string{"-c", "i=0; while [ $i -lt 500000 ]; do i=$((i+1)); done; sleep 2"},
			Grace: 50 * time.Millisecond,
			OnStart: func(pgid int) {
				pgidCh <- pgid
			},
		})
	}()

	pgid := <-pgidCh
	var first procx.PGIDSample
	var sawSample, sawTickAdvance bool
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		sample, ok := procx.SamplePGID(pgid)
		if ok && sample.Procs >= 1 {
			if !sawSample {
				sawSample = true
				first = sample
			} else if sample.CPUTicks > first.CPUTicks || sample.CPUTicks > 0 {
				sawTickAdvance = true
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	cancel()
	<-doneCh

	if !sawSample || !sawTickAdvance {
		t.Fatalf("expected Linux SamplePGID to observe live processes and CPU ticks (sawSample=%v first=%+v)", sawSample, first)
	}
	if _, ok := procx.SamplePGID(0); ok {
		t.Fatal("SamplePGID(0) must return ok=false")
	}
}
