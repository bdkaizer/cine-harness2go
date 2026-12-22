package runmark_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bdkaizer/cine-harness2go/internal/core/runmark"
	"github.com/bdkaizer/cine-harness2go/internal/fsx"
)

func TestRunmarkTamperInvalidation(t *testing.T) {
	t.Parallel()

	runDir := t.TempDir()
	harnessDir := t.TempDir()
	srcDir := t.TempDir()

	if err := fsx.AtomicWrite(filepath.Join(harnessDir, "system.md"), []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fsx.AtomicWrite(filepath.Join(srcDir, "ledger.csv"), []byte("amount\n10\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	inFP, err := runmark.InputsFingerprint("Reconcile ledger.", srcDir)
	if err != nil {
		t.Fatal(err)
	}

	opts := runmark.Options{
		HarnessDir:   harnessDir,
		MatchHarness: true,
		HasInputs:    true,
		Inputs:       inFP,
	}

	// Unmarked directory is never reusable.
	if runmark.IsComplete(runDir, opts) {
		t.Fatalf("unmarked dir reported complete")
	}
	if got := runmark.WhyNot(runDir, opts); !strings.Contains(got, "no .adapt_complete") {
		t.Fatalf("unexpected WhyNot for unmarked dir: %q", got)
	}

	if _, err := runmark.MarkComplete(runDir, "demo/ledger-1/agg1", opts); err != nil {
		t.Fatal(err)
	}
	if !runmark.IsComplete(runDir, opts) || runmark.WhyNot(runDir, opts) != "reusable" {
		t.Fatalf("freshly marked dir not reusable: %s", runmark.WhyNot(runDir, opts))
	}

	// 1. Prompt mutation invalidates inputs fingerprint.
	newPromptFP, err := runmark.InputsFingerprint("Reconcile ledger (updated).", srcDir)
	if err != nil {
		t.Fatal(err)
	}
	badInOpts := opts
	badInOpts.Inputs = newPromptFP
	if runmark.IsComplete(runDir, badInOpts) {
		t.Fatalf("mutated prompt should invalidate marker")
	}
	if got := runmark.WhyNot(runDir, badInOpts); !strings.Contains(got, "task inputs") {
		t.Fatalf("expected task inputs mismatch reason, got %q", got)
	}

	// 2. Source file mutation invalidates inputs fingerprint.
	if err := fsx.AtomicWrite(filepath.Join(srcDir, "ledger.csv"), []byte("amount\n20\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	srcMutFP, err := runmark.InputsFingerprint("Reconcile ledger.", srcDir)
	if err != nil {
		t.Fatal(err)
	}
	if srcMutFP == inFP {
		t.Fatalf("source file edit did not change inputs fingerprint")
	}

	// 3. Harness tree tamper invalidates reuse.
	if err := fsx.AtomicWrite(filepath.Join(harnessDir, "system.md"), []byte("v2-tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	if runmark.IsComplete(runDir, opts) {
		t.Fatalf("tampered harness should invalidate marker")
	}
	if got := runmark.WhyNot(runDir, opts); !strings.Contains(got, "harness fingerprint") {
		t.Fatalf("expected harness fingerprint mismatch reason, got %q", got)
	}

	// 4. Version corruption invalidates reuse.
	if err := os.WriteFile(filepath.Join(runDir, runmark.MarkFile), []byte(`{"version":2}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if runmark.IsComplete(runDir, opts) {
		t.Fatalf("version 2 marker should be rejected")
	}
	if got := runmark.WhyNot(runDir, opts); !strings.Contains(got, "marker version 2 != 1") {
		t.Fatalf("expected marker version mismatch WhyNot, got %q", got)
	}

	// 5. Corrupt JSON marker, missing version key, and non-existent source dir fingerprint.
	if err := os.WriteFile(filepath.Join(runDir, runmark.MarkFile), []byte(`{"run_id":"x"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := runmark.ReadMark(runDir); ok {
		t.Fatalf("missing version key should return ok=false")
	}
	if err := os.WriteFile(filepath.Join(runDir, runmark.MarkFile), []byte(`{bad json`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := runmark.ReadMark(runDir); ok {
		t.Fatalf("corrupt JSON should return ok=false")
	}

	// Valid JSON object whose field type fails Marker struct unmarshaling (`"version": "one"`).
	if err := os.WriteFile(filepath.Join(runDir, runmark.MarkFile), []byte(`{"version":"one"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := runmark.ReadMark(runDir); ok {
		t.Fatalf("wrong version type should return ok=false")
	}

	noSrcFP, err := runmark.InputsFingerprint("prompt only", filepath.Join(srcDir, "missing-subdir"))
	if err != nil || len(noSrcFP) != 16 {
		t.Fatalf("unexpected InputsFingerprint for missing source dir: (%q, %v)", noSrcFP, err)
	}
	if _, err := runmark.InputsFingerprint("p", "bad\x00path"); err == nil {
		t.Fatalf("expected InputsFingerprint on invalid path to return error")
	}
	if _, err := runmark.MarkComplete(t.TempDir(), "demo/badfp", runmark.Options{HarnessDir: "bad\x00path"}); err == nil {
		t.Fatalf("expected MarkComplete with invalid HarnessDir to return error")
	}

	// 6. MarkComplete with Extra fields and legacy marker without inputs key.
	plainDir := t.TempDir()
	if _, err := runmark.MarkComplete(plainDir, "demo/plain", runmark.Options{
		Extra: map[string]any{"mode": "agg"},
	}); err != nil {
		t.Fatal(err)
	}
	if !runmark.IsComplete(plainDir, runmark.Options{}) {
		t.Fatalf("plain marked dir should be complete when neither harness nor inputs matching is requested")
	}
	// Strict resume (TRACEABILITY §5 / WP7): markers without an `inputs` key MUST NOT be reused when HasInputs=true.
	if runmark.IsComplete(plainDir, runmark.Options{HasInputs: true, Inputs: noSrcFP}) {
		t.Fatalf("marker without inputs key must not be reused under strict resume")
	}
	if runmark.IsComplete(plainDir, runmark.Options{MatchHarness: true, HarnessDir: "bad\x00path"}) {
		t.Fatalf("expected IsComplete with invalid HarnessDir to return false")
	}

	// MarkComplete error when target is blocked by a regular file.
	blocker := filepath.Join(t.TempDir(), "not_a_dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runmark.MarkComplete(blocker, "demo/fail", runmark.Options{}); err == nil {
		t.Fatalf("expected MarkComplete on regular file path to fail")
	}
}
