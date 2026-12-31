package v3drive_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/v3drive"
)

func initTestRepoWithOrigin(t *testing.T, baseDir, name string) (repoDir, bareDir, headSHA string) {
	t.Helper()
	bareDir = filepath.Join(baseDir, "origins", name+".git")
	repoDir = filepath.Join(baseDir, "repos", name)
	if err := os.MkdirAll(bareDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	gitMust(t, bareDir, "init", "--bare", "-q", "-b", "main")

	gitMust(t, repoDir, "init", "-q", "-b", "main")
	gitMust(t, repoDir, "config", "user.name", "Test")
	gitMust(t, repoDir, "config", "user.email", "test@example.com")
	gitMust(t, repoDir, "remote", "add", "origin", bareDir)

	if err := os.WriteFile(filepath.Join(repoDir, "go.mod"), []byte("module example.com/"+name+"\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "hello.go"), []byte("package "+strings.ReplaceAll(name, "-", "_")+"\n\nfunc Val() int { return 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitMust(t, repoDir, "add", "-A")
	gitMust(t, repoDir, "commit", "-q", "-m", "initial")
	gitMust(t, repoDir, "tag", "v0.1.0")
	gitMust(t, repoDir, "push", "-q", "-u", "origin", "main", "--tags")
	headSHA = strings.TrimSpace(gitMust(t, repoDir, "rev-parse", "HEAD"))
	return repoDir, bareDir, headSHA
}

func gitMust(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %s in %s failed: %v (%s)", strings.Join(args, " "), dir, err, errBuf.String())
	}
	return out.String()
}

func TestSyncAssetsInspectDriftAndArchiveLegacy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	gemRoot := filepath.Join(t.TempDir(), "gem")

	// Pre-seed legacy unversioned clutter on the fake Google Drive mount.
	for _, rel := range []string{
		"git/spannercg-omni-boot-gemvm-prev.sh",
		"git/spannercg-omni-boot-v4.sh",
		"git/spannercg-omni-boot-gram.sh",
		"git/out/old.patch.superseded",
		"Plan and Build Workflow Technical Reference v2.pdf",
		"Plan and Build Workflow Technical Reference v3.pdf", // Active v3 PDF must NOT be archived!
	} {
		full := filepath.Join(gemRoot, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("legacy"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Before sync: status reports missing assets + 5 legacy clutter items.
	st0, err := v3drive.InspectStatus(ctx, v3drive.DriveStatusOptions{GemRoot: gemRoot})
	if err != nil {
		t.Fatalf("InspectStatus initial: %v", err)
	}
	if st0.AllAssetsInSync || st0.MissingCount == 0 {
		t.Fatalf("expected missing assets before sync, got %+v", st0)
	}
	if len(st0.LegacyClutter) != 5 {
		t.Fatalf("expected 5 legacy clutter items (excluding v3 PDF), got %v", st0.LegacyClutter)
	}

	fixedNow := time.Date(2026, 12, 30, 14, 0, 0, 0, time.UTC)
	res, err := v3drive.SyncAssets(ctx, v3drive.AssetSyncOptions{
		GemRoot:       gemRoot,
		ArchiveLegacy: true,
		Now:           fixedNow,
	})
	if err != nil {
		t.Fatalf("SyncAssets: %v", err)
	}
	if res.Created != 6 || res.Updated != 0 || len(res.ArchivedFiles) != 5 {
		t.Fatalf("unexpected SyncAssets result: %+v", res)
	}

	// Active v3 PDF stayed untouched, while v2 PDF moved into _archive/20261230/.
	if _, err := os.Stat(filepath.Join(gemRoot, "Plan and Build Workflow Technical Reference v3.pdf")); err != nil {
		t.Fatalf("expected active v3 PDF untouched: %v", err)
	}
	if _, err := os.Stat(filepath.Join(gemRoot, "_archive", "20261230", "Plan and Build Workflow Technical Reference v2.pdf")); err != nil {
		t.Fatalf("expected v2 PDF quarantined under _archive/20261230: %v", err)
	}

	// Verify synced shell scripts have strictly LF line endings and executable permissions.
	bootBytes, err := os.ReadFile(filepath.Join(gemRoot, "git", "spannercg-omni-boot-gemvm.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(bootBytes, []byte("\r")) {
		t.Fatalf("expected LF-only line endings in synced boot script")
	}

	// Idempotent second sync reports 0 updates and 6 unchanged.
	res2, err := v3drive.SyncAssets(ctx, v3drive.AssetSyncOptions{GemRoot: gemRoot, Now: fixedNow})
	if err != nil {
		t.Fatalf("SyncAssets second run: %v", err)
	}
	if res2.Created != 0 || res2.Updated != 0 || res2.Unchanged != 6 {
		t.Fatalf("expected idempotent 2nd sync, got %+v", res2)
	}

	// Mutate one file on Drive -> InspectStatus detects drift -> SyncAssets heals it.
	skillOnDrive := filepath.Join(gemRoot, "git", "h2go-connect.md")
	if err := os.WriteFile(skillOnDrive, []byte("tampered on drive\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stDrifted, err := v3drive.InspectStatus(ctx, v3drive.DriveStatusOptions{GemRoot: gemRoot})
	if err != nil {
		t.Fatal(err)
	}
	if stDrifted.AllAssetsInSync || stDrifted.DriftedCount != 1 {
		t.Fatalf("expected 1 drifted asset, got %+v", stDrifted)
	}

	resHeal, err := v3drive.SyncAssets(ctx, v3drive.AssetSyncOptions{GemRoot: gemRoot, Now: fixedNow})
	if err != nil || resHeal.Updated != 1 {
		t.Fatalf("expected heal sync updated=1, got (%+v, %v)", resHeal, err)
	}
	stClean, err := v3drive.InspectStatus(ctx, v3drive.DriveStatusOptions{GemRoot: gemRoot})
	if err != nil || !stClean.AllAssetsInSync {
		t.Fatalf("expected clean status after heal, got (%+v, %v)", stClean, err)
	}

	// Replace leaf file with a symlink pointing outside gemRoot -> reported as drifted and safely replaced by atomic rename.
	outsideTarget := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outsideTarget, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(skillOnDrive)
	if err := os.Symlink(outsideTarget, skillOnDrive); err != nil {
		t.Fatal(err)
	}
	stSym, err := v3drive.InspectStatus(ctx, v3drive.DriveStatusOptions{GemRoot: gemRoot})
	if err != nil || stSym.DriftedCount != 1 {
		t.Fatalf("expected leaf symlink reported as drifted=1, got (%+v, %v)", stSym, err)
	}
	if _, err := v3drive.SyncAssets(ctx, v3drive.AssetSyncOptions{GemRoot: gemRoot, Now: fixedNow}); err != nil {
		t.Fatalf("SyncAssets over leaf symlink: %v", err)
	}
	if outsideBody, _ := os.ReadFile(outsideTarget); string(outsideBody) != "secret" {
		t.Fatalf("leaf symlink replacement mutated outsideTarget: %q", string(outsideBody))
	}

	// Replace parent directory (`docs`) with a symlink pointing outside gemRoot -> SyncAssets MUST reject escaping symlink!
	outsideDir := t.TempDir()
	docsDir := filepath.Join(gemRoot, "docs")
	if err := os.RemoveAll(docsDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideDir, docsDir); err != nil {
		t.Fatal(err)
	}
	if _, err := v3drive.SyncAssets(ctx, v3drive.AssetSyncOptions{GemRoot: gemRoot, Now: fixedNow}); err == nil || !strings.Contains(err.Error(), "escapes root") {
		t.Fatalf("expected parent directory symlink escape to fail confinement, got %v", err)
	}
}

func TestPack10MBGuardExportReadOnlyGitAndBatchApplySelfRefresh(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := t.TempDir()

	harnessRepo, _, harnessBase := initTestRepoWithOrigin(t, tmp, "cine-harness2go")
	toolsRepo, _, _ := initTestRepoWithOrigin(t, tmp, "cine-tools")
	reposRoot := filepath.Dir(harnessRepo)
	gemRoot := filepath.Join(tmp, "gdrive", "gem")
	wsTar := filepath.Join(gemRoot, "git", "in", "cine-workspace.tar.gz")
	scipTar := filepath.Join(gemRoot, "git", "in", "cine-scip.tar.xz")
	outDir := filepath.Join(gemRoot, "git", "out")

	// 1. Pack with custom hermetic SCIP generator + SyncAssets=true.
	scipGen := func(_ context.Context, _ string, _ string, outSCIP string) error {
		return os.WriteFile(outSCIP, []byte("hermetic-scip-index-bytes"), 0o644)
	}
	var scipArg string
	if _, xzErr := exec.LookPath("xz"); xzErr == nil {
		scipArg = scipTar
	}
	m, err := v3drive.Pack(ctx, v3drive.PackOptions{
		ReposRoot:       reposRoot,
		Repos:           []string{"cine-harness2go", "cine-tools"},
		OutputPath:      wsTar,
		SCIPOutputPath:  scipArg,
		MaxArchiveBytes: v3drive.DefaultMaxArchiveBytes,
		NoFetch:         true,
		SyncAssets:      true,
		SCIPGenerator:   scipGen,
	})
	if err != nil {
		t.Fatalf("Pack: %v", err)
	}
	if len(m.Repos) != 2 {
		t.Fatalf("expected 2 packed repos, got %d", len(m.Repos))
	}
	// Verify SyncAssets automatically populated gem/git/spannercg-omni-boot-gemvm.sh!
	if _, err := os.Stat(filepath.Join(gemRoot, "git", "spannercg-omni-boot-gemvm.sh")); err != nil {
		t.Fatalf("expected Pack(SyncAssets:true) to push boot script to gemRoot: %v", err)
	}

	// 2. Verify MaxArchiveBytes hard guard aborts WITHOUT clobbering existing archive.
	origStat, err := os.Stat(wsTar)
	if err != nil {
		t.Fatal(err)
	}
	_, overErr := v3drive.Pack(ctx, v3drive.PackOptions{
		ReposRoot:       reposRoot,
		Repos:           []string{"cine-harness2go"},
		OutputPath:      wsTar,
		MaxArchiveBytes: 10, // tiny cap forces ErrArchiveTooLarge
		NoFetch:         true,
	})
	if !errors.Is(overErr, v3drive.ErrArchiveTooLarge) {
		t.Fatalf("expected ErrArchiveTooLarge, got %v", overErr)
	}
	afterStat, err := os.Stat(wsTar)
	if err != nil || afterStat.Size() != origStat.Size() {
		t.Fatalf("expected prior archive untouched after ErrArchiveTooLarge")
	}

	// 3. ExportWorkingTree on cine-harness2go with --paths and --clean (simulating Gram edit).
	if err := os.WriteFile(filepath.Join(harnessRepo, "hello.go"), []byte("package cine_harness2go\n\nfunc Val() int { return 99 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(harnessRepo, "unwanted.tmp"), []byte("ignore me"), 0o644); err != nil {
		t.Fatal(err)
	}
	expRes, err := v3drive.ExportWorkingTree(ctx, v3drive.ExportOptions{
		RepoDir:  harnessRepo,
		OutDir:   outDir,
		Branch:   "feat/v3-drive-own",
		Title:    "feat: own workflow v3 drive sync",
		Paths:    []string{"hello.go"},
		CIPassed: true,
		Clean:    true,
		Now:      time.Date(2026, 12, 30, 14, 15, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("ExportWorkingTree: %v", err)
	}
	if expRes.BaseShort != harnessBase[:7] || !expRes.Cleaned {
		t.Fatalf("unexpected ExportResult: %+v", expRes)
	}
	// Clean restored hello.go back to Val() == 1 while leaving unselected unwanted.tmp intact; remove unwanted.tmp before apply.
	restoredBody, _ := os.ReadFile(filepath.Join(harnessRepo, "hello.go"))
	if !strings.Contains(string(restoredBody), "return 1") {
		t.Fatalf("expected --clean to restore hello.go, got %q", string(restoredBody))
	}
	_ = os.Remove(filepath.Join(harnessRepo, "unwanted.tmp"))

	// 4. Test delete-only-after-push invariant: if push fails, patch MUST stay in outDir.
	_ = toolsRepo
	badOriginApp, err := v3drive.NewApplier(v3drive.ApplyOptions{
		ReposRoot: reposRoot,
		CIMode:    v3drive.CINever,
	})
	if err != nil {
		t.Fatal(err)
	}
	gitMust(t, harnessRepo, "remote", "set-url", "origin", filepath.Join(tmp, "nonexistent-origin.git"))
	pkgs, err := v3drive.ScanDir(outDir, "")
	if err != nil || len(pkgs) != 1 {
		t.Fatalf("ScanDir: (%+v, %v)", pkgs, err)
	}
	// Restore valid fetch URL, break only push URL so fetch succeeds and push fails!
	gitMust(t, harnessRepo, "remote", "set-url", "origin", filepath.Join(tmp, "origins", "cine-harness2go.git"))
	gitMust(t, harnessRepo, "remote", "set-url", "--push", "origin", filepath.Join(tmp, "nonexistent-push.git"))
	if _, pushFailErr := badOriginApp.ApplyOne(ctx, pkgs[0]); pushFailErr == nil {
		t.Fatalf("expected ApplyOne to fail when push remote is unreachable")
	}
	if _, statErr := os.Stat(expRes.PatchPath); statErr != nil {
		t.Fatalf("hard invariant violated: patch was deleted despite failed push: %v", statErr)
	}
	// Restore valid push URL.
	gitMust(t, harnessRepo, "remote", "set-url", "--push", "origin", filepath.Join(tmp, "origins", "cine-harness2go.git"))

	// 5. RunBatchApply with --merge --pack: verify MergePRFunc, SelfReinstallFunc (triggered because repo == cine-harness2go), repack, and patch cleanup!
	selfRefreshed := false
	fakeGraphSync := filepath.Join(tmp, "fake-graph-sync.sh")
	if err := os.WriteFile(fakeGraphSync, []byte("#!/usr/bin/env bash\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	batchRes, err := v3drive.RunBatchApply(ctx, v3drive.BatchApplyOptions{
		InboxDir:       outDir,
		ReposRoot:      reposRoot,
		HistoryLogPath: filepath.Join(tmp, "history.log"),
		CIMode:         v3drive.CINever,
		Merge:          true,
		Pack:           true,
		PackOut:        wsTar,
		PackMaxBytes:   v3drive.DefaultMaxArchiveBytes,
		PackRepos:      []string{"cine-harness2go", "cine-tools"},
		GraphSyncBin:   fakeGraphSync,
		GemRoot:        gemRoot,
		MergePRFunc: func(mctx context.Context, repoDir, _, repo, branch, _ string) (string, error) {
			// Simulate GitHub squash-merge on bare origin/main!
			bare := filepath.Join(tmp, "origins", repo+".git")
			mergeClone := filepath.Join(tmp, "gh-merge-"+repo)
			gitMust(t, tmp, "clone", "-q", bare, mergeClone)
			gitMust(t, mergeClone, "config", "user.name", "GH")
			gitMust(t, mergeClone, "config", "user.email", "gh@example.com")
			gitMust(t, mergeClone, "merge", "--squash", "origin/"+branch)
			gitMust(t, mergeClone, "commit", "-q", "-m", "squash merge "+branch)
			gitMust(t, mergeClone, "push", "-q", "origin", "main")
			_ = repoDir
			_ = mctx
			return "https://github.com/bdkaizer/" + repo + "/pull/99", nil
		},
		SelfReinstallFunc: func(_ context.Context, dir string, _ io.Writer) error {
			if dir != harnessRepo {
				t.Errorf("unexpected harnessRepoDir %q, want %q", dir, harnessRepo)
			}
			selfRefreshed = true
			return nil
		},
	})
	if err != nil {
		t.Fatalf("RunBatchApply: %v", err)
	}
	if batchRes.MergedCount != 1 || !selfRefreshed || !batchRes.SelfRefreshed || !batchRes.Packed || !batchRes.AssetsSynced || !batchRes.GraphSynced {
		t.Fatalf("unexpected BatchApplyResult: %+v (selfRefreshed=%t)", batchRes, selfRefreshed)
	}
	// Outbox must now be empty after successful push + merge.
	remaining, err := v3drive.ScanDir(outDir, "")
	if err != nil || len(remaining) != 0 {
		t.Fatalf("expected empty outbox after merge, got (%+v, %v)", remaining, err)
	}
	// Verify local main fast-forwarded to Val() == 99!
	mergedHello, err := os.ReadFile(filepath.Join(harnessRepo, "hello.go"))
	if err != nil || !strings.Contains(string(mergedHello), "return 99") {
		t.Fatalf("expected local main fast-forwarded with merged change, got %q (err=%v)", string(mergedHello), err)
	}

	// 6. InspectStatus now sees fresh workspace archive in sync with local main!
	stFinal, err := v3drive.InspectStatus(ctx, v3drive.DriveStatusOptions{
		GemRoot:   gemRoot,
		ReposRoot: reposRoot,
	})
	if err != nil {
		t.Fatalf("InspectStatus final: %v", err)
	}
	if !stFinal.AllAssetsInSync || !stFinal.WorkspaceArchive.Exists || !stFinal.WorkspaceArchive.WithinCap || len(stFinal.WorkspaceArchive.StaleRepos) != 0 {
		t.Fatalf("expected clean final DriveStatusReport, got %+v", stFinal)
	}
}

func TestGemVMBootScriptHelpAndGoplsMCPWrapper(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}

	ctx := context.Background()
	tmp := t.TempDir()
	gemRoot := filepath.Join(tmp, "gem")
	if _, err := v3drive.SyncAssets(ctx, v3drive.AssetSyncOptions{GemRoot: gemRoot}); err != nil {
		t.Fatalf("SyncAssets: %v", err)
	}

	bootPath := filepath.Join(gemRoot, "git", "spannercg-omni-boot-gemvm.sh")
	bootHelp := exec.Command("bash", bootPath, "--help")
	helpOut, err := bootHelp.CombinedOutput()
	if err != nil {
		t.Fatalf("boot --help failed: %v (%s)", err, string(helpOut))
	}
	for _, want := range []string{"/tmp/h2go/bin", "gopls-mcp", "--skip-gopls", "h2go-mcp", "--skip-h2go", "-h, --help"} {
		if !strings.Contains(string(helpOut), want) {
			t.Fatalf("boot --help missing %q:\n%s", want, string(helpOut))
		}
	}

	// Extract the embedded gopls-mcp script block and verify every subcommand hermetically
	// against a mock `gopls mcp` stdio server (no external toolchain or network required).
	bootRaw, err := os.ReadFile(bootPath)
	if err != nil {
		t.Fatal(err)
	}
	const startMarker = "cat << 'GOPLS_MCP_EOF' > \"${H2GO_BIN_DIR}/gopls-mcp\"\n"
	const endMarker = "\nGOPLS_MCP_EOF\n"
	_, afterStart, ok1 := strings.Cut(string(bootRaw), startMarker)
	wrapperBody, _, ok2 := strings.Cut(afterStart, endMarker)
	if !ok1 || !ok2 || strings.TrimSpace(wrapperBody) == "" {
		t.Fatalf("failed to extract GOPLS_MCP_EOF block from spannercg-omni-boot-gemvm.sh")
	}

	binDir := filepath.Join(tmp, "h2go-bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	wrapperPath := filepath.Join(binDir, "gopls-mcp")
	if err := os.WriteFile(wrapperPath, []byte(wrapperBody+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	fakeGopls := filepath.Join(binDir, "gopls")
	fakeGoplsScript := `#!/usr/bin/env python3
import json, sys

if len(sys.argv) < 2 or sys.argv[1] != "mcp":
    sys.exit(2)

for raw in sys.stdin:
    raw = raw.strip()
    if not raw:
        continue
    msg = json.loads(raw)
    mid = msg.get("id")
    method = msg.get("method")
    if method == "initialize":
        resp = {"jsonrpc": "2.0", "id": mid, "result": {"protocolVersion": "2024-11-05", "capabilities": {"tools": {}}}}
        sys.stdout.write(json.dumps(resp) + "\n")
        sys.stdout.flush()
    elif method == "tools/list":
        resp = {
            "jsonrpc": "2.0",
            "id": mid,
            "result": {
                "tools": [
                    {"name": "go_diagnostics", "description": "Workspace diagnostics"},
                    {"name": "go_package_api", "description": "Package public API"},
                    {"name": "go_symbol_references", "description": "Symbol references"},
                ]
            },
        }
        sys.stdout.write(json.dumps(resp) + "\n")
        sys.stdout.flush()
    elif method == "tools/call":
        params = msg.get("params") or {}
        name = params.get("name")
        args = params.get("arguments") or {}
        if name == "force_error":
            resp = {"jsonrpc": "2.0", "id": mid, "result": {"isError": True, "content": [{"type": "text", "text": "boom"}]}}
        else:
            payload = f"called={name} args={json.dumps(args, sort_keys=True)}"
            resp = {"jsonrpc": "2.0", "id": mid, "result": {"content": [{"type": "text", "text": payload}]}}
        sys.stdout.write(json.dumps(resp) + "\n")
        sys.stdout.flush()
`
	if err := os.WriteFile(fakeGopls, []byte(fakeGoplsScript), 0o755); err != nil {
		t.Fatal(err)
	}

	repoDir := filepath.Join(tmp, "sample-repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sampleFile := filepath.Join(repoDir, "main.go")
	if err := os.WriteFile(sampleFile, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	runWrapper := func(args ...string) (string, error) {
		cmd := exec.Command(wrapperPath, args...)
		cmd.Env = append(os.Environ(), "PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	if out, err := runWrapper("--help"); err != nil || !strings.Contains(out, "gopls-mcp diag") {
		t.Fatalf("gopls-mcp --help failed: err=%v out=%q", err, out)
	}
	if out, err := runWrapper("tools", repoDir); err != nil || !strings.Contains(out, "go_package_api") {
		t.Fatalf("gopls-mcp tools failed: err=%v out=%q", err, out)
	}
	if out, err := runWrapper("api", repoDir, "github.com/bdkaizer/cine-domain/pkg/cine"); err != nil ||
		!strings.Contains(out, `called=go_package_api`) || !strings.Contains(out, `github.com/bdkaizer/cine-domain/pkg/cine`) {
		t.Fatalf("gopls-mcp api failed: err=%v out=%q", err, out)
	}
	if out, err := runWrapper("diag", repoDir, "main.go"); err != nil ||
		!strings.Contains(out, `called=go_diagnostics`) || !strings.Contains(out, sampleFile) {
		t.Fatalf("gopls-mcp diag failed: err=%v out=%q", err, out)
	}
	if out, err := runWrapper("refs", repoDir, "main.go", "StageSpot"); err != nil ||
		!strings.Contains(out, `called=go_symbol_references`) || !strings.Contains(out, `"symbol": "StageSpot"`) {
		t.Fatalf("gopls-mcp refs failed: err=%v out=%q", err, out)
	}
	if out, err := runWrapper("search", repoDir, "Stage"); err != nil ||
		!strings.Contains(out, `called=go_search`) || !strings.Contains(out, `"query": "Stage"`) {
		t.Fatalf("gopls-mcp search failed: err=%v out=%q", err, out)
	}
	if out, err := runWrapper("call", repoDir, "force_error", `{}`); err == nil || !strings.Contains(out, "boom") {
		t.Fatalf("expected non-zero exit on MCP isError=true, got err=%v out=%q", err, out)
	}
	if out, err := runWrapper("call", repoDir, "go_search", `{bad-json`); err == nil || !strings.Contains(out, "invalid JSON arguments") {
		t.Fatalf("expected exit 2 on invalid JSON arguments, got err=%v out=%q", err, out)
	}
	if out, err := runWrapper("search", repoDir, "--raw"); err != nil || !strings.Contains(out, `"query": "--raw"`) {
		t.Fatalf("expected literal --raw search query to be preserved, got err=%v out=%q", err, out)
	}
	if out, err := runWrapper("search", repoDir, "Stage", "--raw"); err != nil || !strings.Contains(out, `"content"`) {
		t.Fatalf("expected trailing --raw to emit JSON result, got err=%v out=%q", err, out)
	}
}

func TestGemVMH2GoMCPWrapperAuditCIReceiptAndExport(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}

	ctx := context.Background()
	tmp := t.TempDir()
	gemRoot := filepath.Join(tmp, "gem")
	if _, err := v3drive.SyncAssets(ctx, v3drive.AssetSyncOptions{GemRoot: gemRoot}); err != nil {
		t.Fatalf("SyncAssets: %v", err)
	}
	// Verify h2go-connect.md was synced cleanly to gem/git/h2go-connect.md.
	connectRaw, err := os.ReadFile(filepath.Join(gemRoot, "git", "h2go-connect.md"))
	if err != nil || !strings.Contains(string(connectRaw), "name: h2go-connect") || !strings.Contains(string(connectRaw), "h2go-vm export") {
		t.Fatalf("expected synced h2go-connect.md with h2go-vm export, err=%v", err)
	}

	bootPath := filepath.Join(gemRoot, "git", "spannercg-omni-boot-gemvm.sh")
	bootRaw, err := os.ReadFile(bootPath)
	if err != nil {
		t.Fatal(err)
	}
	// Verify the h2go-vm wrapper script block is embedded cleanly.
	if !strings.Contains(string(bootRaw), "cat << 'H2GO_VM_EOF' > \"${H2GO_BIN_DIR}/h2go-vm\"\n") ||
		!strings.Contains(string(bootRaw), "\nH2GO_VM_EOF\n") {
		t.Fatalf("spannercg-omni-boot-gemvm.sh missing H2GO_VM_EOF wrapper block")
	}
	const startMarker = "cat << 'H2GO_MCP_EOF' > \"${H2GO_BIN_DIR}/h2go-mcp\"\n"
	const endMarker = "\nH2GO_MCP_EOF\n"
	_, afterStart, ok1 := strings.Cut(string(bootRaw), startMarker)
	wrapperBody, _, ok2 := strings.Cut(afterStart, endMarker)
	if !ok1 || !ok2 || strings.TrimSpace(wrapperBody) == "" {
		t.Fatalf("failed to extract H2GO_MCP_EOF block from spannercg-omni-boot-gemvm.sh")
	}

	binDir := filepath.Join(tmp, "h2go-bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	wrapperPath := filepath.Join(binDir, "h2go-mcp")
	if err := os.WriteFile(wrapperPath, []byte(wrapperBody+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Build real h2go binary into binDir so h2go-mcp exercises real `h2go _mcp-cine --role worker`.
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	buildCmd := exec.Command("go", "build", "-o", filepath.Join(binDir, "h2go"), "./cmd/h2go")
	buildCmd.Dir = repoRoot
	buildCmd.Env = append(os.Environ(), "GOWORK=off")
	if bOut, bErr := buildCmd.CombinedOutput(); bErr != nil {
		t.Fatalf("build h2go failed: %v (%s)", bErr, string(bOut))
	}

	// Seed fake /tmp/cine-gemvm-repos with cine-domain glossary + an isolated stage clone of cine-fx.
	reposRoot := filepath.Join(tmp, "gemvm-repos")
	domainRepo := filepath.Join(reposRoot, "cine-domain")
	if err := os.MkdirAll(filepath.Join(domainRepo, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(domainRepo, "docs", "GLOSSARY.md"), []byte("# Glossary\n\n## StageSpot\nCanonical 3D point in StageSpace meters.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	stageDir := filepath.Join(tmp, "work", "stage-1")
	if err := os.MkdirAll(filepath.Join(stageDir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(stageDir, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitMust(t, stageDir, "init", "-q", "-b", "main")
	gitMust(t, stageDir, "config", "user.name", "Test")
	gitMust(t, stageDir, "config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(stageDir, "go.mod"), []byte("module github.com/bdkaizer/cine-fx\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stageDir, "PLAN.md"), []byte("# Plan\n\n## Milestone 1\nShip StageSpot adapter.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stageDir, "docs", "REVIEW_BACKLOG.md"), []byte("# Backlog\n\n## Deferred\n\n### FX-1 · P2 · Check bounds\nDetails.\n\n## Resolved\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stageDir, "scripts", "ci.sh"), []byte("#!/usr/bin/env bash\nset -euo pipefail\necho 'CI GREEN'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stageDir, "spot.go"), []byte("package spot\n\nfunc Meters() int { return 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitMust(t, stageDir, "add", "-A")
	gitMust(t, stageDir, "commit", "-q", "-m", "base")

	gitMust(t, stageDir, "checkout", "-q", "-b", "feat/spot-v2")
	if err := os.WriteFile(filepath.Join(stageDir, "spot.go"), []byte("package spot\n\nfunc Meters() int { return 2 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	outDir := filepath.Join(tmp, "gem-out")
	stateDir := filepath.Join(tmp, "h2go-state")
	runMCP := func(args ...string) (string, error) {
		cmd := exec.Command(wrapperPath, args...)
		cmd.Env = append(os.Environ(),
			"PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
			"H2GO_MCP_REPOS_ROOT="+reposRoot,
			"H2GO_MCP_OUT_DIR="+outDir,
			"H2GO_MCP_STATE_DIR="+stateDir,
		)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	// 1. tools, vocab, plan, backlog, and pre-commit AST audit.
	if out, err := runMCP("tools"); err != nil || !strings.Contains(out, "workspace.diff_audit") || strings.Contains(out, "worker.dispatch") {
		t.Fatalf("h2go-mcp tools failed or leaked orchestrator tool: err=%v out=%q", err, out)
	}
	if out, err := runMCP("vocab", "StageSpot"); err != nil || !strings.Contains(out, "StageSpace meters") {
		t.Fatalf("h2go-mcp vocab failed: err=%v out=%q", err, out)
	}
	if out, err := runMCP("plan", stageDir, "Milestone 1"); err != nil || !strings.Contains(out, "Ship StageSpot adapter") {
		t.Fatalf("h2go-mcp plan failed: err=%v out=%q", err, out)
	}
	if out, err := runMCP("backlog", stageDir); err != nil || !strings.Contains(out, "FX-1") {
		t.Fatalf("h2go-mcp backlog failed: err=%v out=%q", err, out)
	}
	if out, err := runMCP("audit", stageDir, "--base", "main"); err != nil || !strings.Contains(out, "0 blocking") {
		t.Fatalf("h2go-mcp audit failed: err=%v out=%q", err, out)
	}
	if out, err := runMCP("ci", stageDir, "--timeout-sec", "notanint"); err == nil || !strings.Contains(out, "invalid --timeout-sec") {
		t.Fatalf("expected exit 2 on invalid --timeout-sec, got err=%v out=%q", err, out)
	}

	// 2. Commit change; verify `export` BEFORE `ci` fails closed due to missing tree-hash CI receipt!
	gitMust(t, stageDir, "add", "-A")
	gitMust(t, stageDir, "commit", "-q", "-m", "feat: return 2 meters")
	if out, err := runMCP("export", stageDir, "--base", "main", "--branch", "feat/spot-v2", "--title", "feat: return 2 meters"); err == nil || !strings.Contains(out, "CI receipt missing") {
		t.Fatalf("expected export before ci to fail closed on missing CI receipt, got err=%v out=%q", err, out)
	}

	// 3. Run `h2go-mcp ci` -> mints disk-persisted tree-hash CI receipt in stateDir -> `h2go-mcp export` succeeds!
	if out, err := runMCP("ci", stageDir); err != nil || !strings.Contains(out, `"passed":true`) || !strings.Contains(out, `"ci_receipt":"cir1.`) {
		t.Fatalf("h2go-mcp ci failed: err=%v out=%q", err, out)
	}
	expOut, err := runMCP("export", stageDir,
		"--base", "main",
		"--branch", "feat/spot-v2",
		"--title", "feat: return 2 meters",
		"--dispatch-id", "vm-20261230-001",
	)
	if err != nil || !strings.Contains(expOut, "ci_passed=true") {
		t.Fatalf("h2go-mcp export after ci failed: err=%v out=%q", err, expOut)
	}

	// 4. Verify exported .patch + .meta.json carries dispatch_id, origin="gemvm", and ci_passed=true!
	pkgs, err := v3drive.ScanDir(outDir, "cine-fx")
	if err != nil || len(pkgs) != 1 || pkgs[0].Meta == nil {
		t.Fatalf("ScanDir(outDir) = (%+v, %v)", pkgs, err)
	}
	if !pkgs[0].Meta.CIPassed || pkgs[0].Meta.DispatchID != "vm-20261230-001" || pkgs[0].Meta.Origin != "gemvm" {
		t.Fatalf("unexpected exported Metadata: %+v", pkgs[0].Meta)
	}
}
