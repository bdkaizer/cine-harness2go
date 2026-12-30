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

	if code, out, _ := runCLICapture(t, "gdrive", "--help"); code != 0 || !strings.Contains(out, "charness2go gdrive") {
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
}
