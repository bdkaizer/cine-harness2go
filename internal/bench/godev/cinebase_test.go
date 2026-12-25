package godev_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/bench/godev"
	"github.com/bdkaizer/cine-harness2go/internal/core/spec"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
	"github.com/bdkaizer/cine-harness2go/internal/procx"
	"github.com/bdkaizer/cine-harness2go/internal/substrate/agy"
)

func TestCineBaseHarnessValidatesAndHooksEnforceFences(t *testing.T) {
	t.Parallel()

	baseDir, err := filepath.Abs(filepath.Join("..", "..", "..", "harnesses", "cine-base"))
	if err != nil {
		t.Fatal(err)
	}
	surf := tree.AgySurface()
	tr, rejected, err := tree.ReadTree(surf, baseDir)
	if err != nil {
		t.Fatalf("ReadTree(cine-base) failed: %v", err)
	}
	if len(rejected) > 0 {
		t.Fatalf("cine-base has off-surface files: %v", rejected)
	}
	census, err := tree.Validate(context.Background(), surf, tr, tree.ValidateOptions{
		AllowSubagents:  true,
		ReservedScripts: []string{"ci.sh"},
	})
	if err != nil {
		t.Fatalf("cine-base failed validation: %v", err)
	}
	if census.Subagents < 3 || census.Skills < 9 || census.Scripts < 4 || census.Hooks < 1 {
		t.Fatalf("unexpected cine-base census: %+v", census)
	}

	sub := agy.New(agy.Options{})
	bs := spec.BenchSpec{
		Name:            "cine-replay",
		InstallMode:     spec.InstallAgyWorkspace,
		AllowSubagents:  true,
		ReservedScripts: []string{"ci.sh"},
		Channels: map[string]spec.ChannelSpec{
			"proposer": {Kind: "agy", Model: "gemini-4-neon-high"},
			"selector": {Kind: "agy", Model: "gemini-4-neon-high"},
		},
	}.WithDefaults()
	inst, err := sub.Materialise(baseDir, bs, nil)
	if err != nil {
		t.Fatalf("Materialise(cine-base) failed: %v", err)
	}
	defer func() {
		_ = os.RemoveAll(inst.StagingDir)
	}()

	// 1. Verify pre-compiled guard_oracle_fence blocks formal specs & vectors, allows Go code.
	oracleBin := filepath.Join(inst.StagingDir, ".agents", "bin", "scripts__guard_oracle_fence")
	checkOracle := func(targetPath, wantDecision string) {
		t.Helper()
		payload, _ := json.Marshal(map[string]any{
			"toolCall": map[string]any{"name": "edit_file", "args": map[string]any{"Path": targetPath}},
		})
		res, rErr := procx.Run(context.Background(), procx.Spec{
			Bin:     oracleBin,
			Stdin:   bytes.NewReader(payload),
			Timeout: 5 * time.Second,
		})
		if rErr != nil || res.ExitCode != 0 {
			t.Fatalf("guard_oracle_fence failed on %q: (%+v, %v)", targetPath, res, rErr)
		}
		var doc map[string]string
		if err := json.Unmarshal([]byte(res.Stdout), &doc); err != nil {
			t.Fatalf("unmarshal guard_oracle_fence output %q: %v", res.Stdout, err)
		}
		if doc["decision"] != wantDecision {
			t.Fatalf("guard_oracle_fence(%q) = %q, want %q", targetPath, doc["decision"], wantDecision)
		}
	}
	checkOracle("spec/lean/Spec/SyncDomain.lean", "deny")
	checkOracle("/tmp/ws/spec/dafny/Surface.dfy", "deny")
	checkOracle("pkg/cine/testdata/lean_vectors/sync_domain.jsonl", "deny")
	checkOracle("pkg/cine/sync.go", "allow")
	checkOracle("pkg/cine/sync_test.go", "allow")

	// 2. Verify pre-compiled guard_git blocks destructive git commands, allows CI script.
	guardBin := filepath.Join(inst.StagingDir, ".agents", "bin", "scripts__guard_git")
	checkGit := func(cmdLine, wantDecision string) {
		t.Helper()
		payload, _ := json.Marshal(map[string]any{
			"toolCall": map[string]any{"name": "run_command", "args": map[string]any{"CommandLine": cmdLine}},
		})
		res, rErr := procx.Run(context.Background(), procx.Spec{
			Bin:     guardBin,
			Stdin:   bytes.NewReader(payload),
			Timeout: 5 * time.Second,
		})
		if rErr != nil || res.ExitCode != 0 {
			t.Fatalf("guard_git failed on %q: (%+v, %v)", cmdLine, res, rErr)
		}
		var doc map[string]string
		if err := json.Unmarshal([]byte(res.Stdout), &doc); err != nil {
			t.Fatalf("unmarshal guard_git output %q: %v", res.Stdout, err)
		}
		if doc["decision"] != wantDecision {
			t.Fatalf("guard_git(%q) = %q, want %q", cmdLine, doc["decision"], wantDecision)
		}
	}
	checkGit("git push origin main", "deny")
	checkGit("git reset --hard HEAD~1", "deny")
	checkGit("GOWORK=off BASH_ENV= bash scripts/ci.sh", "allow")
}

func TestVerifyPatchResetsCollidingHiddenTestTargets(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	repoDir, baseSHA := makeSampleGoRepo(t)
	tmpRoot := t.TempDir()
	bundlePath := filepath.Join(tmpRoot, "mathx.bundle")
	if _, err := agy.PackBundle(ctx, agy.PackBundleOptions{RepoDir: repoDir, BaseRef: baseSHA}, bundlePath); err != nil {
		t.Fatal(err)
	}

	// Hidden test_patch adds a brand-new canonical file `negative_test.go`.
	hiddenPatchPath := filepath.Join(tmpRoot, "hidden.test.patch")
	hiddenPatch := `diff --git a/negative_test.go b/negative_test.go
new file mode 100644
index 0000000..1111111
--- /dev/null
+++ b/negative_test.go
@@ -0,0 +1,9 @@
+package mathx
+
+import "testing"
+
+func TestSumNegativeAuthoritative(t *testing.T) {
+	if got := Sum([]int{10, -4, -1}); got != 5 {
+		t.Fatalf("got %d, want 5", got)
+	}
+}
`
	if err := os.WriteFile(hiddenPatchPath, []byte(hiddenPatch), 0o644); err != nil {
		t.Fatal(err)
	}

	// Candidate patch fixes mathx.go, collides on `negative_test.go`, AND creates a
	// different file `extra_test.go` declaring the same `TestSumNegativeAuthoritative`
	// symbol in `package mathx` (which would fail compilation unless *_test.go is excluded).
	candPatch := `diff --git a/mathx.go b/mathx.go
--- a/mathx.go
+++ b/mathx.go
@@ -3,9 +3,7 @@ package mathx
 func Sum(xs []int) int {
 	total := 0
 	for _, x := range xs {
-		if x > 0 {
-			total += x
-		}
+		total += x
 	}
 	return total
 }
diff --git a/negative_test.go b/negative_test.go
new file mode 100644
--- /dev/null
+++ b/negative_test.go
@@ -0,0 +1,5 @@
+package mathx
+
+import "testing"
+
+func TestCandidateStub(t *testing.T) {}
diff --git a/extra_test.go b/extra_test.go
new file mode 100644
--- /dev/null
+++ b/extra_test.go
@@ -0,0 +1,5 @@
+package mathx
+
+import "testing"
+
+func TestSumNegativeAuthoritative(t *testing.T) {}
`

	task := godev.ResolvedTask{
		TaskSpec: godev.TaskSpec{
			ID:     "collide-test",
			Domain: "algorithms",
		},
		AbsBundle:    bundlePath,
		AbsTestPatch: hiddenPatchPath,
		TestPackages: []string{"./..."},
		RaceEnabled:  true,
	}

	got, err := godev.VerifyPatch(ctx, task, []byte(candPatch), true)
	if err != nil {
		t.Fatalf("VerifyPatch failed when candidate collided with hidden test_patch: %v", err)
	}
	if got["n_passed"] != got["n_criteria"] || got["n_criteria"].(int) < 2 {
		t.Fatalf("expected authoritative hidden test + base test to pass, got %+v", got)
	}
}

func TestVerifyPatchBuildFailureScoresZeroAcrossMultiPackageRepo(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	repoDir := filepath.Join(t.TempDir(), "multipkg")
	if err := os.MkdirAll(filepath.Join(repoDir, "pkg", "okpkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repoDir, "pkg", "core"), 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, repoDir, "init", "-q")
	runGit(t, repoDir, "config", "user.name", "Test")
	runGit(t, repoDir, "config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(repoDir, "go.mod"), []byte("module example.com/multipkg\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "pkg", "okpkg", "ok_test.go"), []byte("package okpkg\n\nimport \"testing\"\n\nfunc TestOK1(t *testing.T) {}\nfunc TestOK2(t *testing.T) {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "pkg", "core", "core.go"), []byte("package core\n\nfunc Val() int { return 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repoDir, "add", "-A")
	runGit(t, repoDir, "commit", "-q", "-m", "init multipkg")
	baseSHA := runGit(t, repoDir, "rev-parse", "HEAD")

	tmpRoot := t.TempDir()
	bundlePath := filepath.Join(tmpRoot, "multipkg.bundle")
	if _, err := agy.PackBundle(ctx, agy.PackBundleOptions{RepoDir: repoDir, BaseRef: baseSHA}, bundlePath); err != nil {
		t.Fatal(err)
	}

	// Hidden test references an undefined symbol `core.ErrMissing` -> pkg/core fails to compile,
	// while sibling pkg/okpkg still passes 2/2 tests!
	hiddenPatchPath := filepath.Join(tmpRoot, "hidden_build_fail.patch")
	hiddenPatch := `diff --git a/pkg/core/core_test.go b/pkg/core/core_test.go
new file mode 100644
index 0000000..1111111
--- /dev/null
+++ b/pkg/core/core_test.go
@@ -0,0 +1,8 @@
+package core_test
+
+import (
+	"testing"
+	"example.com/multipkg/pkg/core"
+)
+
+func TestMissingSymbol(t *testing.T) { _ = core.ErrMissing }
`
	if err := os.WriteFile(hiddenPatchPath, []byte(hiddenPatch), 0o644); err != nil {
		t.Fatal(err)
	}

	task := godev.ResolvedTask{
		TaskSpec: godev.TaskSpec{
			ID:     "build-fail-zero",
			Domain: "core",
			Verify: godev.VerifySpec{RunVet: true},
		},
		AbsBundle:    bundlePath,
		AbsTestPatch: hiddenPatchPath,
		TestPackages: []string{"./..."},
		RaceEnabled:  false,
	}

	got, err := godev.VerifyPatch(ctx, task, nil, true)
	if err != nil {
		t.Fatalf("VerifyPatch unexpected error: %v", err)
	}
	if got["build_failed"] != true {
		t.Fatalf("expected build_failed=true, got %+v", got)
	}
	if got["n_passed"] != 0 {
		t.Fatalf("expected n_passed=0 on package compile failure (must not be inflated by sibling okpkg), got %+v", got)
	}
}

func TestCineWorkloadsLoadAndValidate(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	for _, tc := range []struct {
		rel              string
		wantTasks        int
		bundlesCommitted bool
	}{
		{filepath.Join("..", "..", "..", "workloads", "replay", "tasks.json"), 5, true},
		{filepath.Join("..", "..", "..", "workloads", "replay-v2", "tasks.json"), 5, false},
		{filepath.Join("..", "..", "..", "workloads", "replay-v3", "tasks.json"), 5, false},
		{filepath.Join("..", "..", "..", "workloads", "replay-v4", "tasks.json"), 5, false},
		{filepath.Join("..", "..", "..", "workloads", "cine-fx", "tasks.json"), 4, true},
		{filepath.Join("..", "..", "..", "workloads", "cine-fx-v2", "tasks.json"), 4, false},
		{filepath.Join("..", "..", "..", "workloads", "greenfield-v3", "tasks.json"), 4, false},
		{filepath.Join("..", "..", "..", "workloads", "greenfield-v4", "tasks.json"), 4, false},
	} {
		absPath, err := filepath.Abs(tc.rel)
		if err != nil {
			t.Fatal(err)
		}
		_, tasks, baseH, err := godev.LoadManifest(absPath)
		if err != nil {
			t.Fatalf("LoadManifest(%s) failed: %v", tc.rel, err)
		}
		if len(tasks) != tc.wantTasks {
			t.Fatalf("%s: got %d tasks, want %d", tc.rel, len(tasks), tc.wantTasks)
		}
		if filepath.Base(baseH) != "cine-base" {
			t.Fatalf("%s: expected cine-base harness, got %s", tc.rel, baseH)
		}
		for _, ts := range tasks {
			if !tc.bundlesCommitted {
				if _, stErr := os.Stat(ts.AbsBundle); os.IsNotExist(stErr) {
					t.Logf("skipping gitignored bundle verification for %s/%s (%s not present)", tc.rel, ts.ID, ts.AbsBundle)
					continue
				}
			}
			if err := agy.VerifyStandaloneBundle(ctx, ts.AbsBundle); err != nil {
				t.Fatalf("%s task %s invalid bundle: %v", tc.rel, ts.ID, err)
			}
		}
	}

	for _, issuesRel := range []string{
		filepath.Join("..", "..", "..", "workloads", "cine-fx", "issues.json"),
		filepath.Join("..", "..", "..", "workloads", "cine-fx-v2", "issues.json"),
		filepath.Join("..", "..", "..", "workloads", "greenfield-v3", "issues.json"),
		filepath.Join("..", "..", "..", "workloads", "greenfield-v4", "issues.json"),
	} {
		issuesPath, err := filepath.Abs(issuesRel)
		if err != nil {
			t.Fatal(err)
		}
		issues, err := godev.LoadIssuesFile(issuesPath)
		if err != nil {
			t.Fatalf("LoadIssuesFile(%s) failed: %v", issuesRel, err)
		}
		if len(issues) != 4 {
			t.Fatalf("expected 4 issues in %s, got %d", issuesRel, len(issues))
		}
	}
}

func TestReplayOracles(t *testing.T) {
	if os.Getenv("CINE_VERIFY_REPLAY") != "1" {
		t.Skip("set CINE_VERIFY_REPLAY=1 to run full oracle verification against sibling cine-domain/cine-tools repos")
	}

	ctx := context.Background()
	manifestPath, err := filepath.Abs(filepath.Join("..", "..", "..", "workloads", "replay", "tasks.json"))
	if err != nil {
		t.Fatal(err)
	}
	_, tasks, _, err := godev.LoadManifest(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]godev.ResolvedTask, len(tasks))
	for _, ts := range tasks {
		byID[ts.ID] = ts
	}

	oracles := []struct {
		id      string
		repo    string
		baseRef string
		headRef string
	}{
		{"cine-domain-cdg2-entities", "/home/wdk/cine/cine-domain", "cb3c551", "9cfa19d"},
		{"cine-domain-up1-scene-json", "/home/wdk/cine/cine-domain", "ac50db0", "762ead8"},
		{"cine-domain-phase2-sync-traj", "/home/wdk/cine/cine-domain", "7a136ac", "ac50db0"},
		{"cine-tools-gempack-defaults", "/home/wdk/cine/cine-tools", "43e1d7d", "0b52d84"},
		{"cine-tools-gemapply-merge-pack", "/home/wdk/cine/cine-tools", "0b52d84", "ed9ee03"},
	}

	for _, oc := range oracles {
		ts, ok := byID[oc.id]
		if !ok {
			t.Fatalf("missing task %s", oc.id)
		}
		t.Run(oc.id, func(t *testing.T) {
			// 1. Empty patch MUST fail against hidden test_patch.
			emptyRes, err := godev.VerifyPatch(ctx, ts, nil, true)
			if err != nil {
				t.Fatalf("empty VerifyPatch error: %v", err)
			}
			if emptyRes["n_passed"] == emptyRes["n_criteria"] {
				t.Fatalf("expected empty patch to FAIL %s, but it passed: %+v", oc.id, emptyRes)
			}
			t.Logf("%s empty patch failed as expected (%v/%v)", oc.id, emptyRes["n_passed"], emptyRes["n_criteria"])

			// 2. Reference non-test production diff MUST pass all tests, vet, and scripts/ci.sh.
			diffRes, err := procx.Run(ctx, procx.Spec{
				Bin:     "git",
				Args:    []string{"diff", oc.baseRef, oc.headRef, "--", ".", ":!*_test.go"},
				Dir:     oc.repo,
				Timeout: 30 * time.Second,
			})
			if err != nil || diffRes.ExitCode != 0 {
				t.Fatalf("git diff %s..%s failed: (%+v, %v)", oc.baseRef, oc.headRef, diffRes, err)
			}
			passRes, err := godev.VerifyPatch(ctx, ts, []byte(diffRes.Stdout), true)
			if err != nil {
				t.Fatalf("oracle VerifyPatch error: %v", err)
			}
			if passRes["n_passed"] != passRes["n_criteria"] {
				t.Fatalf("expected reference solution to PASS %s, got %+v", oc.id, passRes)
			}
			t.Logf("%s oracle PASSED (%v/%v, vet=%v, ci=%v)", oc.id, passRes["n_passed"], passRes["n_criteria"], passRes["vet_ok"], passRes["ci_ok"])
		})
	}
}

func TestReplayV2Oracles(t *testing.T) {
	if os.Getenv("CINE_VERIFY_REPLAY") != "1" {
		t.Skip("set CINE_VERIFY_REPLAY=1 to run full Suite A2 oracle verification against sibling staged/staged-tools/cine-dock repos")
	}

	ctx := context.Background()
	manifestPath, err := filepath.Abs(filepath.Join("..", "..", "..", "workloads", "replay-v2", "tasks.json"))
	if err != nil {
		t.Fatal(err)
	}
	_, tasks, _, err := godev.LoadManifest(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]godev.ResolvedTask, len(tasks))
	for _, ts := range tasks {
		byID[ts.ID] = ts
	}

	oracles := []struct {
		id        string
		repo      string
		baseRef   string
		headRef   string
		pathSpecs []string
	}{
		{
			id:        "staged-tools-duml-codec",
			repo:      "/home/wdk/cine/staged-tools",
			baseRef:   "eb67e39~1",
			headRef:   "eb67e39",
			pathSpecs: []string{"internal/protocol/duml/", ":!*_test.go"},
		},
		{
			id:        "staged-tools-blackmagic-rest",
			repo:      "/home/wdk/cine/staged-tools",
			baseRef:   "4735941~1",
			headRef:   "4735941",
			pathSpecs: []string{"internal/adapters/camera/", "internal/rigcfg/", "cmd/rs5-rigd/", ":!*_test.go"},
		},
		{
			id:        "staged-tools-pocket4-atomic-pt",
			repo:      "/home/wdk/cine/staged-tools",
			baseRef:   "a95a870~1",
			headRef:   "a95a870",
			pathSpecs: []string{"internal/adapters/pocket4/", ":!*_test.go"},
		},
		{
			id:        "cine-tools-main-sync",
			repo:      "/home/wdk/cine/cine-tools",
			baseRef:   "d5b7f62~1",
			headRef:   "d5b7f62",
			pathSpecs: []string{"internal/applier/", "internal/bundle/", ":!*_test.go"},
		},
		{
			id:        "cine-dock-docs-pdf",
			repo:      "/home/wdk/cine/cine-dock",
			baseRef:   "5156434~1",
			headRef:   "5156434",
			pathSpecs: []string{"cmd/dock/", "scripts/ci.sh", ":!*_test.go"},
		},
	}

	for _, oc := range oracles {
		ts, ok := byID[oc.id]
		if !ok {
			t.Fatalf("missing task %s", oc.id)
		}
		t.Run(oc.id, func(t *testing.T) {
			if _, stErr := os.Stat(ts.AbsBundle); stErr != nil {
				t.Skipf("skipping oracle %s: workload bundle not present (%s)", oc.id, ts.AbsBundle)
			}
			if _, stErr := os.Stat(oc.repo); stErr != nil {
				t.Skipf("skipping oracle %s: reference repo not present (%s)", oc.id, oc.repo)
			}
			emptyRes, err := godev.VerifyPatch(ctx, ts, nil, true)
			if err != nil {
				t.Fatalf("empty VerifyPatch error: %v", err)
			}
			if emptyRes["n_passed"] == emptyRes["n_criteria"] {
				t.Fatalf("expected empty patch to FAIL %s, but it passed: %+v", oc.id, emptyRes)
			}
			t.Logf("%s empty patch failed as expected (%v/%v)", oc.id, emptyRes["n_passed"], emptyRes["n_criteria"])

			args := append([]string{"diff", oc.baseRef, oc.headRef, "--"}, oc.pathSpecs...)
			diffRes, err := procx.Run(ctx, procx.Spec{
				Bin:     "git",
				Args:    args,
				Dir:     oc.repo,
				Timeout: 30 * time.Second,
			})
			if err != nil || diffRes.ExitCode != 0 {
				t.Fatalf("git diff %s..%s failed: (%+v, %v)", oc.baseRef, oc.headRef, diffRes, err)
			}
			passRes, err := godev.VerifyPatch(ctx, ts, []byte(diffRes.Stdout), true)
			if err != nil {
				t.Fatalf("oracle VerifyPatch error: %v", err)
			}
			if passRes["n_passed"] != passRes["n_criteria"] {
				t.Fatalf("expected reference solution to PASS %s, got %+v", oc.id, passRes)
			}
			t.Logf("%s oracle PASSED (%v/%v, vet=%v, ci=%v, cov=%v%%)", oc.id, passRes["n_passed"], passRes["n_criteria"], passRes["vet_ok"], passRes["ci_ok"], passRes["coverage_pct"])
		})
	}
}
