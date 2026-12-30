package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bdkaizer/cine-harness2go/internal/v3drive"
)

func TestGDriveCLISyncStatusPackAndExport(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	gemRoot := filepath.Join(tmp, "gem")
	reposRoot := filepath.Join(tmp, "repos")
	repoDir := filepath.Join(reposRoot, "cine-tools")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	runGitCLI := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, string(out))
		}
	}
	runGitCLI("init", "-q", "-b", "main")
	runGitCLI("config", "user.name", "Test")
	runGitCLI("config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# cine-tools\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCLI("add", "README.md")
	runGitCLI("commit", "-q", "-m", "init")

	if code, out, _ := runCLICapture(t, "gdrive", "--help"); code != 0 || !strings.Contains(out, "h2go gdrive") {
		t.Fatalf("gdrive --help failed: code=%d out=%q", code, out)
	}

	// 1. Strict status fails before sync.
	if code, _, _ := runCLICapture(t, "gdrive", "status", "--gem-root", gemRoot, "--repos", reposRoot, "--strict"); code == 0 {
		t.Fatalf("expected gdrive status --strict to fail before sync")
	}

	// 2. Sync assets to fake Drive root.
	if code, out, errOut := runCLICapture(t, "gdrive", "sync", "--gem-root", gemRoot); code != 0 || !strings.Contains(out, "Synced Workflow v3 assets") {
		t.Fatalf("gdrive sync failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// 3. Pack workspace archive into gem/git/in/cine-workspace.tar.gz.
	wsTar := filepath.Join(gemRoot, "git", "in", "cine-workspace.tar.gz")
	if code, out, errOut := runCLICapture(t, "gdrive", "pack",
		"--repos", reposRoot,
		"--repos-list", "cine-tools",
		"--out", wsTar,
		"--no-fetch",
	); code != 0 || !strings.Contains(out, "[ok] wrote") {
		t.Fatalf("gdrive pack failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// 4. Export an uncommitted working-tree edit with --clean.
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# cine-tools updated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outDir := filepath.Join(gemRoot, "git", "out")
	if code, out, errOut := runCLICapture(t, "gdrive", "export",
		"--repo", repoDir,
		"--out-dir", outDir,
		"--branch", "docs/readme-v3",
		"--title", "docs: update readme",
		"--ci-passed",
		"--clean",
	); code != 0 || !strings.Contains(out, "[export]") {
		t.Fatalf("gdrive export failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// 5. Strict JSON status now succeeds and sees 1 pending outbox patch!
	code, statusJSON, errOut := runCLICapture(t, "gdrive", "status",
		"--gem-root", gemRoot,
		"--repos", reposRoot,
		"--strict",
		"--json",
	)
	if code != 0 {
		t.Fatalf("gdrive status --strict --json failed: code=%d err=%q out=%q", code, errOut, statusJSON)
	}
	var rep v3drive.DriveStatusReport
	if err := json.Unmarshal([]byte(statusJSON), &rep); err != nil {
		t.Fatalf("decode DriveStatusReport: %v", err)
	}
	if !rep.AllAssetsInSync || !rep.WorkspaceArchive.Exists || len(rep.PendingPatches) != 1 {
		t.Fatalf("unexpected DriveStatusReport: %+v", rep)
	}

	// 6. Verify `h2go gdrive land --dry-run` (and `h2go drive land --dry-run`) defaults merge=true!
	code, dryOut, errOut := runCLICapture(t, "gdrive", "land",
		"--inbox", outDir,
		"--repos", reposRoot,
		"--dry-run",
	)
	if code != 0 || !strings.Contains(dryOut, "merge=true") {
		t.Fatalf("gdrive land --dry-run failed: code=%d out=%q err=%q", code, dryOut, errOut)
	}
	code, dryAliasOut, errOut := runCLICapture(t, "drive", "land",
		"--inbox", outDir,
		"--repos", reposRoot,
		"--dry-run",
	)
	if code != 0 || !strings.Contains(dryAliasOut, "merge=true") {
		t.Fatalf("drive land --dry-run failed: code=%d out=%q err=%q", code, dryAliasOut, errOut)
	}

	// 7. Smart `h2go land --dry-run`:
	//    (a) Gram patch (no .result.json or dispatch_id), INCLUDING `--config <cfg>` and `--branch help` -> routes cleanly to `gdrive land`!
	cfgPath, _, dbPath, _ := writeTestConfig(t, tmp)
	code, landGramOut, landGramErr := runCLICapture(t, "land",
		"--config", cfgPath,
		"-inbox="+outDir,
		"--repos", reposRoot,
		"--branch", "help",
		"--dry-run",
	)
	if code != 0 || !strings.Contains(landGramOut, "merge=true") || !strings.Contains(landGramOut, "branch=help") || strings.Contains(landGramErr, "gemvm land") {
		t.Fatalf("h2go land --config (Gram patch) failed: code=%d out=%q err=%q", code, landGramOut, landGramErr)
	}

	//    (b) GemVM patch (add `<stem>.result.json` sidecar) -> routes automatically to `gemvm land`!
	patchPath := filepath.Join(outDir, rep.PendingPatches[0])
	resSidecar := strings.TrimSuffix(patchPath, ".patch") + ".result.json"
	if err := os.WriteFile(resSidecar, []byte(`{"dispatch_id":"vm-test-001","ci_passed":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	fakeGemApply := filepath.Join(tmp, "fake-gem-apply.sh")
	if err := os.WriteFile(fakeGemApply, []byte("#!/bin/sh\nprintf 'FAKE_GEM_APPLY %s\\n' \"$*\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	code, landVMOut, landVMErr := runCLICapture(t, "land",
		"--config", cfgPath,
		"--db", dbPath,
		"--inbox", outDir,
		"--repos", reposRoot,
		"--skip-verify",
		"--gem-apply-bin", fakeGemApply,
		"--dry-run",
	)
	if code != 0 || !strings.Contains(landVMOut, "FAKE_GEM_APPLY") {
		t.Fatalf("h2go land (GemVM patch) failed: code=%d out=%q err=%q", code, landVMOut, landVMErr)
	}
	// Also test pure auto-detection without any GemVM-only flags (only --config/--inbox/--repos/--dry-run)!
	code, _, autoVMErr := runCLICapture(t, "land",
		"--inbox", outDir,
		"--repos", reposRoot,
		"--dry-run",
	)
	if !strings.Contains(autoVMErr, "routing to `h2go gemvm land`") {
		t.Fatalf("expected auto-detection banner routing to gemvm land, got code=%d err=%q", code, autoVMErr)
	}
}

func TestHelpCommandListAndCommandParameterDetails(t *testing.T) {
	t.Parallel()

	// 1. `h2go help` lists all top-level commands on stdout.
	code, out, errOut := runCLICapture(t, "help")
	if code != 0 || errOut != "" {
		t.Fatalf("h2go help failed: code=%d err=%q", code, errOut)
	}
	for _, wantCmd := range []string{"pack", "run", "judge", "report", "work", "check", "config", "eval", "promote", "pipeline", "integrate", "pack-workspace", "db", "gemvm", "gdrive", "land", "node", "approve", "mainline", "web", "help"} {
		if !strings.Contains(out, "  "+wantCmd+" ") {
			t.Fatalf("h2go help missing command %q in:\n%s", wantCmd, out)
		}
	}

	// 2. `h2go help <cmd>` prints parameter/flag details to stdout with exit 0 across every command!
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"help", "pack"}, "-out"},
		{[]string{"help", "run"}, "-suite"},
		{[]string{"help", "judge"}, "-llm-judge"},
		{[]string{"help", "report"}, "-suite"},
		{[]string{"help", "work"}, "-export-gem-out"},
		{[]string{"help", "check"}, "-offline"},
		{[]string{"help", "config"}, "--- config install ---"},
		{[]string{"help", "config", "install"}, "-with-bin"},
		{[]string{"help", "config", "schema"}, "JSON Schema"},
		{[]string{"help", "eval"}, "--- eval compare ---"},
		{[]string{"help", "promote"}, "--- promote plan ---"},
		{[]string{"help", "pipeline"}, "-stages"},
		{[]string{"help", "integrate"}, "-branches"},
		{[]string{"help", "pack-workspace"}, "-scip-out"},
		{[]string{"help", "db"}, "--- db backup ---"},
		{[]string{"help", "gemvm"}, "--- gemvm land ---"},
		{[]string{"help", "gemvm", "land"}, "-skip-verify"},
		{[]string{"help", "gdrive"}, "--- gdrive land ---"},
		{[]string{"help", "gdrive", "land"}, "-merge"},
		{[]string{"help", "drive", "land"}, "-pack"},
		{[]string{"gdrive", "help", "export"}, "-clean"},
		{[]string{"help", "land"}, "--mode string"},
		{[]string{"help", "node"}, "--- node run ---"},
		{[]string{"help", "approve"}, "-state-dir"},
		{[]string{"help", "mainline"}, "--- mainline reconcile ---"},
		{[]string{"help", "web"}, "-addr"},
	}
	for _, tc := range cases {
		c, hOut, hErr := runCLICapture(t, tc.args...)
		if c != 0 {
			t.Fatalf("h2go %s exited %d (err=%q, out=%q)", strings.Join(tc.args, " "), c, hErr, hOut)
		}
		if !strings.Contains(hOut, tc.want) {
			t.Fatalf("h2go %s output missing %q:\n%s", strings.Join(tc.args, " "), tc.want, hOut)
		}
	}

	// 3. Unknown command or internal hidden helper (`_fence`) exits 2 and writes error to stderr (not stdout).
	if c, badOut, badErr := runCLICapture(t, "help", "no-such-cmd"); c != 2 || badOut != "" || !strings.Contains(badErr, "unknown subcommand") {
		t.Fatalf("expected exit 2 on stderr for unknown command help, got code=%d out=%q err=%q", c, badOut, badErr)
	}
	if c, badOut, badErr := runCLICapture(t, "help", "_fence"); c != 2 || badOut != "" || !strings.Contains(badErr, "unknown command") {
		t.Fatalf("expected exit 2 on stderr for internal _fence help, got code=%d out=%q err=%q", c, badOut, badErr)
	}
	if c, badOut, badErr := runCLICapture(t, "gdrive", "help", "_fence"); c != 2 || badOut != "" || !strings.Contains(badErr, "unknown command") {
		t.Fatalf("expected exit 2 on stderr for gdrive help _fence, got code=%d out=%q err=%q", c, badOut, badErr)
	}
}
