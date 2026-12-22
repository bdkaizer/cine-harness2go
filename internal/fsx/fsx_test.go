package fsx_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/fsx"
)

func TestFingerprintAndIgnoreRules(t *testing.T) {
	t.Parallel()

	fpBase, err := fsx.Fingerprint("")
	if err != nil || fpBase != "base" {
		t.Fatalf("empty dir fingerprint = (%q, %v), want (\"base\", nil)", fpBase, err)
	}

	fpAbsent, err := fsx.Fingerprint(filepath.Join(t.TempDir(), "nonexistent"))
	if err != nil || fpAbsent != "absent" {
		t.Fatalf("missing dir fingerprint = (%q, %v), want (\"absent\", nil)", fpAbsent, err)
	}

	d1 := t.TempDir()
	if err := fsx.AtomicWrite(filepath.Join(d1, "system.md"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fsx.AtomicWrite(filepath.Join(d1, "__pycache__", "x.cpython-312.pyc"), []byte("junk"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fsx.AtomicWrite(filepath.Join(d1, ".DS_Store"), []byte("mac"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fsx.AtomicWrite(filepath.Join(d1, ".adapt_complete"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	d2 := t.TempDir()
	if err := fsx.CopyTree(d1, d2, func(rel string) bool { return rel == ".adapt_complete" }); err != nil {
		t.Fatal(err)
	}

	fp1, err := fsx.Fingerprint(d1, ".adapt_complete")
	if err != nil {
		t.Fatal(err)
	}
	fp2, err := fsx.Fingerprint(d2, ".adapt_complete")
	if err != nil {
		t.Fatal(err)
	}
	if fp1 != fp2 || len(fp1) != 16 {
		t.Fatalf("fingerprints mismatch or wrong length: %q vs %q", fp1, fp2)
	}

	if err := fsx.AtomicWrite(filepath.Join(d2, "system.md"), []byte("hello!"), 0o644); err != nil {
		t.Fatal(err)
	}
	fpChanged, err := fsx.Fingerprint(d2, ".adapt_complete")
	if err != nil {
		t.Fatal(err)
	}
	if fpChanged == fp1 {
		t.Fatalf("content mutation did not change fingerprint: %q", fpChanged)
	}
}

func TestConcurrentAtomicWriteAndFlock(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	target := filepath.Join(dir, "summary.json")
	lock := filepath.Join(dir, "summary.lock")

	var counter int
	var wg sync.WaitGroup
	for g := range 12 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			err := fsx.WithFlock(context.Background(), lock, func() error {
				counter++
				return fsx.AtomicWrite(target, []byte{byte('A' + id)}, 0o644)
			})
			if err != nil {
				t.Errorf("goroutine %d failed: %v", id, err)
			}
		}(g)
	}
	wg.Wait()

	if counter != 12 {
		t.Fatalf("flock serialized counter = %d, want 12", counter)
	}
	got, err := os.ReadFile(target)
	if err != nil || len(got) != 1 {
		t.Fatalf("unexpected atomic target content: %v, err=%v", got, err)
	}
}

func TestWithFlockCrossProcessHelper(t *testing.T) {
	if os.Getenv("GO_WANT_FLOCK_HELPER") != "1" {
		return
	}
	lockPath := os.Getenv("GO_FLOCK_PATH")
	err := fsx.WithFlock(context.Background(), lockPath, func() error {
		_, _ = fmt.Fprintln(os.Stdout, "LOCKED")
		buf := make([]byte, 1)
		_, _ = os.Stdin.Read(buf)
		return nil
	})
	if err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}

func TestWithFlockRespectsContextCancellationAndCrossProcess(t *testing.T) {
	t.Parallel()

	// 1. In-process contention must unblock promptly on ctx cancellation.
	lockPath := filepath.Join(t.TempDir(), "inproc.lock")
	acquired := make(chan struct{})
	release := make(chan struct{})
	holderDone := make(chan error, 1)
	go func() {
		holderDone <- fsx.WithFlock(context.Background(), lockPath, func() error {
			close(acquired)
			<-release
			return nil
		})
	}()
	<-acquired

	shortCtx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	t0 := time.Now()
	err := fsx.WithFlock(shortCtx, lockPath, func() error {
		return nil
	})
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(t0) > 1*time.Second {
		close(release)
		t.Fatalf("expected WithFlock to return DeadlineExceeded promptly, got (%v, elapsed=%v)", err, time.Since(t0))
	}
	close(release)
	if hErr := <-holderDone; hErr != nil {
		t.Fatalf("holder failed: %v", hErr)
	}

	// 2. Cross-process advisory flock contention must also respect ctx cancellation and succeed once released.
	xLockPath := filepath.Join(t.TempDir(), "xproc.lock")
	// #nosec G204 -- re-invoking current test binary for cross-process flock verification.
	cmd := exec.Command(os.Args[0], "-test.run=^TestWithFlockCrossProcessHelper$")
	cmd.Env = append(os.Environ(), "GO_WANT_FLOCK_HELPER=1", "GO_FLOCK_PATH="+xLockPath)
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = stdinPipe.Close()
		_ = cmd.Wait()
	}()

	rd := bufio.NewReader(stdoutPipe)
	line, err := rd.ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "LOCKED" {
		t.Fatalf("helper failed to acquire flock: (%q, %v)", line, err)
	}

	xShortCtx, xCancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer xCancel()
	if xErr := fsx.WithFlock(xShortCtx, xLockPath, func() error { return nil }); !errors.Is(xErr, context.DeadlineExceeded) {
		t.Fatalf("expected cross-process contention to return DeadlineExceeded, got %v", xErr)
	}

	// Release child lock and confirm parent can acquire immediately.
	_ = stdinPipe.Close()
	if wErr := cmd.Wait(); wErr != nil {
		t.Fatalf("helper wait failed: %v", wErr)
	}
	ran := false
	if err := fsx.WithFlock(context.Background(), xLockPath, func() error {
		ran = true
		return nil
	}); err != nil || !ran {
		t.Fatalf("expected parent to acquire lock after child exit, got (ran=%v, err=%v)", ran, err)
	}
}
