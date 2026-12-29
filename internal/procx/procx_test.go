package procx_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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
