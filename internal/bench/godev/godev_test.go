package godev_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/bench/godev"
	"github.com/bdkaizer/cine-harness2go/internal/core/judge"
	"github.com/bdkaizer/cine-harness2go/internal/core/library"
	"github.com/bdkaizer/cine-harness2go/internal/core/proposer"
	"github.com/bdkaizer/cine-harness2go/internal/core/report"
	"github.com/bdkaizer/cine-harness2go/internal/core/schedule"
	"github.com/bdkaizer/cine-harness2go/internal/core/spec"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
	"github.com/bdkaizer/cine-harness2go/internal/fsx"
	"github.com/bdkaizer/cine-harness2go/internal/procx"
	"github.com/bdkaizer/cine-harness2go/internal/substrate/agy"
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

func makeSampleGoRepo(t *testing.T) (repoDir, baseSHA string) {
	t.Helper()
	repoDir = filepath.Join(t.TempDir(), "sample-go")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, repoDir, "init", "-q")
	runGit(t, repoDir, "config", "user.name", "Test")
	runGit(t, repoDir, "config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(repoDir, "go.mod"), []byte("module example.com/mathx\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "mathx.go"), []byte("package mathx\n\nfunc Sum(xs []int) int {\n\ttotal := 0\n\tfor _, x := range xs {\n\t\tif x > 0 {\n\t\t\ttotal += x\n\t\t}\n\t}\n\treturn total\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "mathx_test.go"), []byte("package mathx\n\nimport \"testing\"\n\nfunc TestSumPositive(t *testing.T) {\n\tif got := Sum([]int{1, 2, 3}); got != 6 {\n\t\tt.Fatalf(\"got %d\", got)\n\t}\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repoDir, "add", "-A")
	runGit(t, repoDir, "commit", "-q", "-m", "initial buggy sum")
	baseSHA = runGit(t, repoDir, "rev-parse", "HEAD")
	return repoDir, baseSHA
}

func TestStarterGoBaseHarnessValidatesAndPreCompiles(t *testing.T) {
	t.Parallel()

	baseDir, err := filepath.Abs(filepath.Join("..", "..", "..", "harnesses", "godev-base"))
	if err != nil {
		t.Fatal(err)
	}
	surf := tree.AgySurface()
	tr, rejected, err := tree.ReadTree(surf, baseDir)
	if err != nil {
		t.Fatalf("ReadTree(godev-base) failed: %v", err)
	}
	if len(rejected) > 0 {
		t.Fatalf("godev-base has off-surface files: %v", rejected)
	}
	census, err := tree.Validate(context.Background(), surf, tr, tree.ValidateOptions{AllowSubagents: true})
	if err != nil {
		t.Fatalf("godev-base failed validation: %v", err)
	}
	if census.Subagents != 3 || census.Skills != 2 || census.Scripts != 2 || census.Hooks != 1 {
		t.Fatalf("unexpected godev-base census: %+v", census)
	}

	sub := agy.New(agy.Options{})
	bs := spec.BenchSpec{
		Name:           "godev",
		InstallMode:    spec.InstallAgyWorkspace,
		AllowSubagents: true,
		Channels: map[string]spec.ChannelSpec{
			"proposer": {Kind: "agy", Model: "gemini-4-neon-high"},
			"selector": {Kind: "agy", Model: "gemini-4-neon-high"},
		},
	}.WithDefaults()
	inst, err := sub.Materialise(baseDir, bs, nil)
	if err != nil {
		t.Fatalf("Materialise(godev-base) failed: %v", err)
	}
	defer func() {
		_ = os.RemoveAll(inst.StagingDir)
	}()

	// Execute pre-compiled guard_git hook directly and verify destructive git commands are denied.
	guardBin := filepath.Join(inst.StagingDir, ".agents", "bin", "scripts__guard_git")
	checkGuard := func(cmdLine, wantDecision string) {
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
	checkGuard("git push origin main", "deny")
	checkGuard("git reset --hard HEAD~1", "deny")
	checkGuard("go test -race ./...", "allow")
}

// mockCodingProposer deterministically adds a guardrail to include negative integers,
// selects patches containing `total += x` without `if x > 0`, and emits a transferable lesson.
type mockCodingProposer struct {
	mu       sync.Mutex
	calls    []proposer.Reply
	tempDirs []string
}

func (m *mockCodingProposer) Calls() []proposer.Reply {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]proposer.Reply(nil), m.calls...)
}

func (m *mockCodingProposer) Cleanup() {
	m.mu.Lock()
	dirs := append([]string(nil), m.tempDirs...)
	m.tempDirs = nil
	m.mu.Unlock()
	for _, d := range dirs {
		_ = os.RemoveAll(d)
	}
}

func (m *mockCodingProposer) Call(_ context.Context, req proposer.CallRequest) (proposer.Reply, error) {
	var text, ws string
	switch {
	case strings.HasPrefix(req.Label, "select."):
		entries, err := os.ReadDir(filepath.Join(req.ContextDir, "candidates"))
		if err != nil {
			return proposer.Reply{}, err
		}
		chosen := "A"
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
				raw, _ := os.ReadFile(filepath.Join(req.ContextDir, "candidates", e.Name()))
				if strings.Contains(string(raw), "+// fixed-signed") {
					chosen = strings.TrimSuffix(e.Name(), ".md")
					break
				}
			}
		}
		text = fmt.Sprintf("<why>Fixes signed sum cleanly.</why>\n```choice\n%s\n```", chosen)

	case strings.HasPrefix(req.Label, "experience."):
		text = "<edits>\ncomponent: guardrails.md\ncandidates: inv1\nchange: added signed-value check\nobserved: patch included negative numbers\nverdict: helped\n</edits>\n\n" +
			"<experience>\ncue: when summing numeric slices in Go\nlesson: verify negative and zero edge cases in guardrails.md and regression tests\nevidence: inv1 fixed negative handling where base1 skipped negative elements\nconfidence: high\n</experience>"

	default:
		tmp, err := os.MkdirTemp("", "godev-mock-prop-")
		if err != nil {
			return proposer.Reply{}, err
		}
		m.mu.Lock()
		m.tempDirs = append(m.tempDirs, tmp)
		m.mu.Unlock()
		if err := fsx.CopyTree(filepath.Join(req.ContextDir, "harness"), tmp, nil); err != nil {
			return proposer.Reply{}, err
		}
		gPath := filepath.Join(tmp, "guardrails.md")
		prev, _ := os.ReadFile(gPath)
		if !strings.Contains(string(prev), "FIX_SIGNED_SUM") {
			_ = os.WriteFile(gPath, append(prev, []byte("\n- FIX_SIGNED_SUM: handle negative inputs too.\n")...), 0o644)
		}
		ws = tmp
		text = "<notes>Added signed-input guardrail.</notes>"
	}
	rep := proposer.Reply{
		Label:         req.Label,
		Text:          text,
		OK:            true,
		Attempts:      1,
		Channel:       "local",
		WorkspacePath: ws,
	}
	m.mu.Lock()
	m.calls = append(m.calls, rep)
	m.mu.Unlock()
	return rep, nil
}

func TestGoDevAdapterSweepJudgeReportAndParallelWork(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	repoDir, baseSHA := makeSampleGoRepo(t)
	tmpRoot := t.TempDir()
	bundlePath := filepath.Join(tmpRoot, "mathx.bundle")
	if _, err := agy.PackBundle(ctx, agy.PackBundleOptions{RepoDir: repoDir, BaseRef: baseSHA}, bundlePath); err != nil {
		t.Fatal(err)
	}

	// Hidden verification test file used ONLY by Score() / VerifyPatch().
	hiddenTest := filepath.Join(tmpRoot, "hidden_signed_test.go")
	if err := os.WriteFile(hiddenTest, []byte("package mathx\n\nimport \"testing\"\n\nfunc TestSumNegativeHidden(t *testing.T) {\n\tif got := Sum([]int{10, -4, -1}); got != 5 {\n\t\tt.Fatalf(\"got %d, want 5\", got)\n\t}\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	baseHarness, err := filepath.Abs(filepath.Join("..", "..", "..", "harnesses", "godev-base"))
	if err != nil {
		t.Fatal(err)
	}

	// Fake agy CLI: only fixes mathx.go when GEMINI.md carries the refined FIX_SIGNED_SUM guardrail!
	fakeAgy := filepath.Join(tmpRoot, "fake-agy.sh")
	fakeScript := `#!/usr/bin/env bash
set -euo pipefail
if grep -q "FIX_SIGNED_SUM" GEMINI.md; then
  cat > mathx.go <<'EOF'
package mathx

// fixed-signed
func Sum(xs []int) int {
	total := 0
	for _, x := range xs {
		total += x
	}
	return total
}
EOF
else
  cat > mathx.go <<'EOF'
package mathx

// base-attempt
func Sum(xs []int) int {
	total := 0
	for _, x := range xs {
		if x > 0 {
			total += x
		}
	}
	return total
}
EOF
fi
LOGDIR="$HOME/.gemini/antigravity-cli/brain/r1/.system_generated/logs"
mkdir -p "$LOGDIR"
echo '{"step_index":1,"type":"PLANNER_RESPONSE","model":"gemini-4-hydrogen-medium","input_tokens":100,"output_tokens":30,"content":"Edited mathx.go"}' > "$LOGDIR/transcript_full.jsonl"
echo '{"event":"result","conversation_id":"r1","result":{"conversation_id":"r1","status":"SUCCESS","num_turns":1,"usage":{"input_tokens":100,"output_tokens":30,"thinking_tokens":0,"cache_read_tokens":0}}}'
`
	if err := os.WriteFile(fakeAgy, []byte(fakeScript), 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Test Manifest -> Adapter -> RunDomain -> Judge -> Report.
	manifestPath := filepath.Join(tmpRoot, "tasks.json")
	raceTrue := true
	goProxyOff := true
	m := godev.Manifest{
		Name:        "godev",
		BaseHarness: baseHarness,
		GoProxyOff:  &goProxyOff,
		Tasks: []godev.TaskSpec{
			{
				ID:     "sum-signed-1",
				Domain: "algorithms",
				Bundle: bundlePath,
				Prompt: "Update Sum in mathx.go so it sums negative integers as well as positive ones.",
				Verify: godev.VerifySpec{
					TestFiles: []string{hiddenTest},
					Race:      &raceTrue,
					RunVet:    true,
				},
			},
		},
	}
	if err := godev.SaveManifest(manifestPath, m); err != nil {
		t.Fatal(err)
	}

	sub := agy.New(agy.Options{
		AgyBin:            fakeAgy,
		SolverModel:       "gemini-4-hydrogen-medium",
		RequireOAuth:      false,
		EnforceModelMatch: true,
	})
	runsRoot := filepath.Join(tmpRoot, "runs")
	ad, err := godev.NewAdapterFromManifest(manifestPath, runsRoot, "", sub)
	if err != nil {
		t.Fatal(err)
	}
	prop := &mockCodingProposer{}
	defer prop.Cleanup()

	tasks, _ := ad.Tasks("all")
	domRep, err := schedule.RunDomain(ctx, "algorithms", tasks, 1, schedule.DomainOptions{
		Adapter:     ad,
		Prop:        prop,
		RunsRoot:    runsRoot,
		LibraryRoot: filepath.Join(tmpRoot, "lib"),
		Modes:       []string{"agg"},
	})
	if err != nil || domRep.Done != 1 || domRep.Failed != 0 {
		t.Fatalf("RunDomain(godev) failed: (%+v, %v)", domRep, err)
	}

	nsDir := filepath.Join(runsRoot, "godev-agy-agg1")
	sels, err := judge.CollectSelections(nsDir, []string{"agg"})
	if err != nil || len(sels) != 1 {
		t.Fatalf("CollectSelections failed: (%+v, %v)", sels, err)
	}
	rows := judge.Selections(ctx, ad, sels, 2)
	if len(rows) != 1 || !rows[0].Graded() || *rows[0].NPassed != *rows[0].NCriteria {
		t.Fatalf("expected 100%% passing Go test+vet score on refined patch, got %+v", rows)
	}
	summaries := report.Summarise(rows, nil, nil)
	rendered := report.Render(summaries, "godev-agy", "godev")
	if !strings.Contains(rendered, "godev-agy") {
		t.Fatalf("unexpected report:\n%s", rendered)
	}

	// 2. Test Parallel Work Batch in `refine` mode sharing a domain library -> branches fetched back into live repo!
	sharedLibRoot := filepath.Join(tmpRoot, "shared-lib")
	issues := []godev.WorkIssue{
		{
			ID:        "issue-1",
			Domain:    "algorithms",
			Repo:      repoDir,
			BaseRef:   baseSHA,
			Branch:    "worker/issue-1",
			Prompt:    "Fix negative numbers in Sum.",
			RunVerify: true,
			Verify:    godev.VerifySpec{TestFiles: []string{hiddenTest}, Race: &raceTrue, RunVet: true},
		},
		{
			ID:        "issue-2",
			Domain:    "algorithms",
			Repo:      repoDir,
			BaseRef:   baseSHA,
			Branch:    "worker/issue-2",
			Prompt:    "Fix negative numbers in Sum (issue 2).",
			RunVerify: true,
			Verify:    godev.VerifySpec{TestFiles: []string{hiddenTest}, Race: &raceTrue, RunVet: true},
		},
	}
	workResults, err := godev.RunWorkBatch(ctx, issues, godev.WorkOptions{
		Mode:            "refine",
		K:               1,
		Workers:         2,
		RunsRoot:        filepath.Join(tmpRoot, "work-refine"),
		LibraryRoot:     sharedLibRoot,
		BaseHarness:     baseHarness,
		AgySubstrate:    sub,
		Proposer:        prop,
		GoProxyOff:      true,
		RequireVerified: true,
	})
	if err != nil {
		t.Fatalf("RunWorkBatch(refine) failed: %v", err)
	}
	for _, wr := range workResults {
		if !wr.OK || !wr.BranchFetched || !wr.PromotedToLib || wr.Verified == nil || !*wr.Verified {
			t.Fatalf("expected verified + fetched + promoted work result, got %+v", wr)
		}
	}
	// Verify both worker branches landed cleanly in live repoDir!
	for _, br := range []string{"worker/issue-1", "worker/issue-2"} {
		body := runGit(t, repoDir, "show", br+":mathx.go")
		if !strings.Contains(body, "fixed-signed") {
			t.Fatalf("branch %s missing fixed mathx.go:\n%s", br, body)
		}
	}

	// 3. Test `fast` mode picks up the promoted harness from sharedLibRoot and passes immediately in 1 rollout!
	fastRes, err := godev.RunWorkBatch(ctx, []godev.WorkIssue{
		{
			ID:        "issue-3",
			Domain:    "algorithms",
			Repo:      repoDir,
			BaseRef:   baseSHA,
			Branch:    "worker/issue-3",
			Prompt:    "Fix negative numbers in Sum using adopted domain harness.",
			RunVerify: true,
			Verify:    godev.VerifySpec{TestFiles: []string{hiddenTest}, Race: &raceTrue},
		},
	}, godev.WorkOptions{
		Mode:            "fast",
		Workers:         1,
		RunsRoot:        filepath.Join(tmpRoot, "work-fast"),
		LibraryRoot:     sharedLibRoot,
		BaseHarness:     baseHarness,
		AgySubstrate:    sub,
		GoProxyOff:      true,
		RequireVerified: true,
	})
	if err != nil || len(fastRes) != 1 || !fastRes[0].OK || !fastRes[0].BranchFetched {
		t.Fatalf("fast mode with shared domain library failed: (%+v, %v)", fastRes, err)
	}
	if !strings.HasPrefix(fastRes[0].HarnessSource, "library:algorithms/") {
		t.Fatalf("expected fast mode to load harness from shared domain library, got %q", fastRes[0].HarnessSource)
	}
	// Double-check shared library actually holds both refined entries.
	domLib := library.New(sharedLibRoot, "algorithms", tree.AgySurface())
	entries, err := domLib.Entries()
	if err != nil || len(entries) != 2 {
		t.Fatalf("expected 2 entries in shared algorithms library, got %v (%v)", entries, err)
	}
}
