package agy_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/core/runmark"
	"github.com/bdkaizer/cine-harness2go/internal/core/spec"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
	"github.com/bdkaizer/cine-harness2go/internal/procx"
	"github.com/bdkaizer/cine-harness2go/internal/substrate/agy"
)

func runTestGit(t *testing.T, dir string, args ...string) string {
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

func TestGitBundlePackUnpackRolloutHarvestAndFetch(t *testing.T) {
	t.Parallel()

	// 1. Create a host Go repository with a base commit and a future "secret" commit that must NOT leak.
	hostRepo := filepath.Join(t.TempDir(), "host-repo")
	if err := os.MkdirAll(hostRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, hostRepo, "init", "-q")
	runTestGit(t, hostRepo, "config", "user.name", "Test")
	runTestGit(t, hostRepo, "config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(hostRepo, "go.mod"), []byte("module example.com/calc\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostRepo, "calc.go"), []byte("package calc\n\nfunc Add(a, b int) int { return a - b }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, hostRepo, "add", "-A")
	runTestGit(t, hostRepo, "commit", "-q", "-m", "base buggy add")
	baseSHA := runTestGit(t, hostRepo, "rev-parse", "HEAD")

	// Future commit on host repo containing the answer (must NOT appear in bundle!).
	if err := os.WriteFile(filepath.Join(hostRepo, "calc.go"), []byte("package calc\n\nfunc Add(a, b int) int { return a + b }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, hostRepo, "commit", "-q", "-am", "future answer commit")

	// 2. Pack standalone bundle at baseSHA.
	bundlePath := filepath.Join(t.TempDir(), "task.bundle")
	packedSHA, err := agy.PackBundle(context.Background(), agy.PackBundleOptions{
		RepoDir: hostRepo,
		BaseRef: baseSHA,
	}, bundlePath)
	if err != nil {
		t.Fatalf("PackBundle failed: %v", err)
	}
	if packedSHA != baseSHA {
		t.Fatalf("packed SHA %s != baseSHA %s", packedSHA, baseSHA)
	}
	if err := agy.VerifyStandaloneBundle(context.Background(), bundlePath); err != nil {
		t.Fatalf("VerifyStandaloneBundle failed: %v", err)
	}

	fp1, err := runmark.BundleInputsFingerprint("Fix Add", bundlePath)
	if err != nil || len(fp1) != 16 {
		t.Fatalf("BundleInputsFingerprint failed: (%q, %v)", fp1, err)
	}

	// 3. Stage an AGY harness with a pre-compiled Go helper script and run a fake agy rollout over the bundle.
	treeDir := t.TempDir()
	editable := tree.Tree{
		"system.md":       "Fix Go code cleanly.",
		"scripts/info.go": "package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Println(\"ok\") }\n",
	}
	if err := tree.WriteTree(tree.AgySurface(), editable, treeDir, false); err != nil {
		t.Fatal(err)
	}

	fakeAgy := filepath.Join(t.TempDir(), "fake-agy-go.sh")
	script := `#!/usr/bin/env bash
set -euo pipefail
# Verify git history is real, zero remotes exist, future commit did not leak, and overlay is excluded from git status.
test -z "$(git remote)"
if git log --all --oneline | grep -q "future answer commit"; then
  echo "LEAKED FUTURE COMMIT" >&2
  exit 1
fi
test -z "$(git status --porcelain)"
test -x ".agents/bin/scripts__info"
test "$(.agents/bin/scripts__info)" = "ok"
# Apply the fix and create a new regression test file.
cat > calc.go <<'EOF'
package calc

func Add(a, b int) int { return a + b }
EOF
cat > calc_test.go <<'EOF'
package calc

import "testing"

func TestAdd(t *testing.T) {
	if got := Add(2, 3); got != 5 {
		t.Fatalf("got %d", got)
	}
}
EOF
go test ./... >/dev/null
LOGDIR="$HOME/.gemini/antigravity-cli/brain/g1/.system_generated/logs"
mkdir -p "$LOGDIR"
echo '{"step_index":1,"type":"PLANNER_RESPONSE","model":"gemini-4-hydrogen-medium","input_tokens":200,"output_tokens":40,"content":"Fixed Add."}' > "$LOGDIR/transcript_full.jsonl"
echo '{"event":"result","conversation_id":"g1","result":{"conversation_id":"g1","status":"SUCCESS","num_turns":1,"usage":{"input_tokens":200,"output_tokens":40,"thinking_tokens":0,"cache_read_tokens":0}}}'
`
	if err := os.WriteFile(fakeAgy, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	sub := agy.New(agy.Options{
		AgyBin:            fakeAgy,
		SolverModel:       "gemini-4-hydrogen-medium",
		RequireOAuth:      false,
		EnforceModelMatch: true,
	})
	bs := spec.BenchSpec{
		Name:        "godev",
		InstallMode: spec.InstallAgyWorkspace,
		Channels: map[string]spec.ChannelSpec{
			"proposer": {Kind: "agy", Model: "gemini-4-neon-high"},
			"selector": {Kind: "agy", Model: "gemini-4-neon-high"},
		},
	}.WithDefaults()
	inst, err := sub.Materialise(treeDir, bs, nil)
	if err != nil {
		t.Fatalf("Materialise failed: %v", err)
	}
	defer func() {
		_ = os.RemoveAll(inst.StagingDir)
	}()

	runDir := filepath.Join(t.TempDir(), "run1")
	rr, err := sub.RunRollout(context.Background(), agy.RolloutSpec{
		RunID:      "godev/task1/base1",
		Prompt:     "Fix Add in calc.go",
		BundlePath: bundlePath,
		Install:    inst,
		RunDir:     runDir,
		TimeoutSec: 30,
		GoProxyOff: true,
		HarvestGit: true,
		InputsFP:   fp1,
	})
	if err != nil || !rr.OK {
		t.Fatalf("RunRollout over git bundle failed: (%+v, %v)", rr, err)
	}
	if !rr.HasChanges || rr.PatchPath == "" || rr.ResultBundlePath == "" {
		t.Fatalf("expected harvested patch and result.bundle, got %+v", rr)
	}

	patchBytes, err := os.ReadFile(rr.PatchPath)
	if err != nil {
		t.Fatal(err)
	}
	patchStr := string(patchBytes)
	if !strings.Contains(patchStr, "return a + b") || !strings.Contains(patchStr, "TestAdd") {
		t.Fatalf("unexpected patch.diff:\n%s", patchStr)
	}
	if strings.Contains(patchStr, "GEMINI.md") || strings.Contains(patchStr, ".agents/") || strings.Contains(patchStr, "scripts/info.go") {
		t.Fatalf("harness overlay leaked into patch.diff:\n%s", patchStr)
	}

	// 4. Fetch result.bundle back into hostRepo as a new branch without touching host working tree!
	if err := agy.FetchResultBundle(context.Background(), hostRepo, rr.ResultBundlePath, "worker/fix-add"); err != nil {
		t.Fatalf("FetchResultBundle failed: %v", err)
	}
	branchFiles := runTestGit(t, hostRepo, "ls-tree", "--name-only", "worker/fix-add")
	if !strings.Contains(branchFiles, "calc_test.go") {
		t.Fatalf("expected calc_test.go on fetched worker branch, got:\n%s", branchFiles)
	}
	if strings.Contains(branchFiles, "GEMINI.md") || strings.Contains(branchFiles, ".agents") {
		t.Fatalf("harness overlay leaked into worker branch:\n%s", branchFiles)
	}
}
