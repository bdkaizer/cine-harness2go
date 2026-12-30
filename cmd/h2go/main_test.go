package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/fence"
	"github.com/bdkaizer/cine-harness2go/internal/procx"
)

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	res, err := procx.Run(context.Background(), procx.Spec{
		Bin:     "git",
		Args:    args,
		Dir:     dir,
		Timeout: 15 * time.Second,
	})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("git %v in %s failed: (%+v, %v)", args, dir, res, err)
	}
	return strings.TrimSpace(res.Stdout)
}

func TestCLIPackCheckDryRunWorkAndFenceEndToEnd(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	// Isolate HOME and CHARNESS_CONFIG so the end-to-end CLI test never depends on
	// the developer's live ~/cine/.config/charness.json or ~/go/bin/gopls.
	t.Setenv("HOME", filepath.Join(tmp, "isolated-home"))
	t.Setenv("CHARNESS_CONFIG", "")
	t.Setenv("CHARNESS_CONFIG_DIR", filepath.Join(tmp, "isolated-cine-config"))

	runCLI := func(stdin string, args ...string) (int, string, string) {
		t.Helper()
		var outBuf, errBuf bytes.Buffer
		code := dispatch(ctx, args, strings.NewReader(stdin), &outBuf, &errBuf)
		return code, outBuf.String(), errBuf.String()
	}

	// 1. Help & unknown subcommand.
	if code, out, _ := runCLI("", "--help"); code != 0 || !strings.Contains(out, "pack") || !strings.Contains(out, "work") {
		t.Fatalf("help failed: code=%d out=%q", code, out)
	}
	if code, _, errOut := runCLI("", "unknown-cmd"); code != 2 || !strings.Contains(errOut, "unknown subcommand") {
		t.Fatalf("expected exit 2 on unknown subcommand, got code=%d err=%q", code, errOut)
	}

	// 2. Internal pure-Go `_fence` subcommand.
	fenceHome := filepath.Join(tmp, "fence-home")
	if err := fence.InstallGlobalToolFence(fenceHome, fence.Options{Sandbox: true}); err != nil {
		t.Fatal(err)
	}
	policyPath := filepath.Join(fenceHome, ".gemini", "config", "harness2_fence_policy.json")
	if code, out, _ := runCLI(`{"toolCall":{"name":"browser_open","args":{}}}`, "_fence", policyPath); code != 0 || !strings.Contains(out, `"deny"`) {
		t.Fatalf("_fence deny failed: code=%d out=%q", code, out)
	}

	// 3. Create a sample Go repo and `pack` it into a standalone bundle + tasks.json manifest.
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, repoDir, "init", "-q")
	runGit(t, repoDir, "config", "user.name", "Test")
	runGit(t, repoDir, "config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(repoDir, "go.mod"), []byte("module example.com/pkg\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "pkg.go"), []byte("package pkg\n\nfunc Double(n int) int { return n }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "pkg_test.go"), []byte("package pkg\n\nimport \"testing\"\n\nfunc TestDouble(t *testing.T) {\n\tif Double(4) != 8 {\n\t\tt.Fatalf(\"got %d\", Double(4))\n\t}\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repoDir, "add", "-A")
	runGit(t, repoDir, "commit", "-q", "-m", "base")

	bundlePath := filepath.Join(tmp, "pkg.bundle")
	manifestPath := filepath.Join(tmp, "tasks.json")
	if code, out, errOut := runCLI("",
		"pack",
		"--repo", repoDir,
		"--out", bundlePath,
		"--manifest", manifestPath,
		"--id", "double-1",
		"--domain", "core",
		"--prompt", "Fix Double in pkg.go to return n*2.",
	); code != 0 || !strings.Contains(out, "Packed standalone bundle") || !strings.Contains(out, "Updated manifest") {
		t.Fatalf("pack failed: code=%d out=%q err=%q", code, out, errOut)
	}

	baseHarness, err := filepath.Abs(filepath.Join("..", "..", "harnesses", "godev-base"))
	if err != nil {
		t.Fatal(err)
	}

	// 4. `check --offline` validates base harness (including Go script compilation) and standalone bundle!
	if code, out, errOut := runCLI("",
		"check", "--offline",
		"--manifest", manifestPath,
		"--base-harness", baseHarness,
	); code != 0 || !strings.Contains(out, "Ready: godev/agy; 1 bundled Go task(s).") {
		t.Fatalf("check --offline failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// 5. `run --dry-run` prints namespace and budget.
	if code, out, errOut := runCLI("",
		"run", "--dry-run",
		"--manifest", manifestPath,
		"--base-harness", baseHarness,
		"--runs-dir", filepath.Join(tmp, "runs"),
		"--k", "1",
		"--modes", "parallel",
	); code != 0 || !strings.Contains(out, "namespace[parallel]: godev-agy-agg1") || !strings.Contains(out, "double-1") {
		t.Fatalf("run --dry-run failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// 6. `work --offline --mode fast` against a fake agy CLI fixes pkg.go, verifies with `go test -race`, and fetches worker branch!
	fakeAgy := filepath.Join(tmp, "fake-agy.sh")
	fakeScript := `#!/usr/bin/env bash
set -euo pipefail
cat > pkg.go <<'EOF'
package pkg

func Double(n int) int { return n * 2 }
EOF
LOGDIR="$HOME/.gemini/antigravity-cli/brain/w1/.system_generated/logs"
mkdir -p "$LOGDIR"
echo '{"step_index":1,"type":"PLANNER_RESPONSE","model":"gemini-helium-medium","input_tokens":50,"output_tokens":20,"content":"Fixed Double"}' > "$LOGDIR/transcript_full.jsonl"
echo '{"event":"result","conversation_id":"w1","result":{"conversation_id":"w1","status":"SUCCESS","num_turns":1,"usage":{"input_tokens":50,"output_tokens":20,"thinking_tokens":0,"cache_read_tokens":0}}}'
`
	if err := os.WriteFile(fakeAgy, []byte(fakeScript), 0o755); err != nil {
		t.Fatal(err)
	}

	if code, out, errOut := runCLI("",
		"work", "--offline",
		"--mode", "fast",
		"--repo", repoDir,
		"--domain", "core",
		"--id", "double-fix",
		"--branch", "worker/double-fix",
		"--prompt", "Fix Double in pkg.go to return n*2.",
		"--base-harness", baseHarness,
		"--runs-dir", filepath.Join(tmp, "work-runs"),
		"--library-root", filepath.Join(tmp, "shared-lib"),
		"--agy-bin", fakeAgy,
		"--verify",
		"--vet",
		"--goproxy-off",
	); code != 0 || !strings.Contains(out, "[OK] double-fix") || !strings.Contains(out, "branch_fetched=true") {
		t.Fatalf("work --mode fast failed: code=%d out=%q err=%q", code, out, errOut)
	}

	fixedOnBranch := runGit(t, repoDir, "show", "worker/double-fix:pkg.go")
	if !strings.Contains(fixedOnBranch, "return n * 2") {
		t.Fatalf("expected worker/double-fix branch to contain fix, got:\n%s", fixedOnBranch)
	}

	// 7. `config validate`, `config schema`, `eval inspect`, and `pipeline --stages check` with JSON config.
	cfgPath := filepath.Join(tmp, "charness.json")
	cfgRaw := `{
  "schema_version": 1,
  "runtime": {
    "runs_dir": "` + filepath.ToSlash(filepath.Join(tmp, "runs")) + `",
    "base_harness": "` + filepath.ToSlash(baseHarness) + `"
  },
  "suites": {
    "demo": {
      "manifest": "` + filepath.ToSlash(manifestPath) + `",
      "repo": "` + filepath.ToSlash(repoDir) + `",
      "k": 1,
      "modes": ["parallel"],
      "workers": 1
    }
  }
}`
	if err := os.WriteFile(cfgPath, []byte(cfgRaw), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := runCLI("", "config", "validate", "--config", cfgPath); code != 0 || !strings.Contains(out, "VALID:") {
		t.Fatalf("config validate failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, errOut := runCLI("", "config", "schema"); code != 0 || !strings.Contains(out, `"schema_version"`) {
		t.Fatalf("config schema failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, errOut := runCLI("", "eval", "inspect", "--run", filepath.Join(tmp, "work-runs")); code != 0 || !strings.Contains(out, "double-fix") {
		t.Fatalf("eval inspect failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, errOut := runCLI("", "pipeline", "--config", cfgPath, "--suite", "demo", "--stages", "check", "--offline"); code != 0 || !strings.Contains(out, "Ready: godev/agy") {
		t.Fatalf("pipeline check failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// 8. `config install` into central config dir and `config validate` auto-discovery.
	installDest := filepath.Join(tmp, "cine-config", "charness.json")
	if code, out, errOut := runCLI("", "config", "install", "--src", cfgPath, "--dest", installDest); code != 0 || !strings.Contains(out, "Installed config (symlink)") {
		t.Fatalf("config install failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, errOut := runCLI("", "config", "validate", "--config", installDest); code != 0 || !strings.Contains(out, "VALID:") {
		t.Fatalf("config validate installed failed: code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestPrintVerifyFailuresSurfacesCIFailures(t *testing.T) {
	t.Parallel()

	var buf strings.Builder
	printVerifyFailures(&buf, map[string]any{
		"n_passed":   1015,
		"n_criteria": 1016,
		"vet_ok":     true,
		"ci_ok":      false,
		"ci_output":  "Key failure lines:\n--- FAIL: TestCompanionSave (0.01s)\n    s9_test.go:83: mismatch\nFAIL\texample.com/companion\t0.15s\n\nTail:\nPASS\nFAIL",
	})
	got := buf.String()
	if !strings.Contains(got, "score: 1015/1016") {
		t.Fatalf("missing score in output:\n%s", got)
	}
	if !strings.Contains(got, "ci_failed:") || !strings.Contains(got, "--- FAIL: TestCompanionSave") {
		t.Fatalf("expected ci_failed summary with failing test name, got:\n%s", got)
	}
}
