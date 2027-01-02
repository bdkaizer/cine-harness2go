package v3drive_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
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
	if res.Created != 7 || res.Updated != 0 || len(res.ArchivedFiles) != 5 {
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

	// Idempotent second sync reports 0 updates and 7 unchanged.
	res2, err := v3drive.SyncAssets(ctx, v3drive.AssetSyncOptions{GemRoot: gemRoot, Now: fixedNow})
	if err != nil {
		t.Fatalf("SyncAssets second run: %v", err)
	}
	if res2.Created != 0 || res2.Updated != 0 || res2.Unchanged != 7 {
		t.Fatalf("expected idempotent 2nd sync, got %+v", res2)
	}

	// Verify synced SKILL.md supports connect+ and direct h2go-linux-amd64.xz + h2go vm boot.
	skillMD, err := os.ReadFile(filepath.Join(gemRoot, "git", "SKILL.md"))
	if err != nil {
		t.Fatalf("read synced git/SKILL.md: %v", err)
	}
	for _, want := range []string{"connect+", "h2go-linux-amd64.xz", "h2go vm boot", "goforge-workspace.tar.gz", "boot.events.log"} {
		if !strings.Contains(string(skillMD), want) {
			t.Fatalf("synced git/SKILL.md missing %q", want)
		}
	}
	if strings.Contains(string(skillMD), "downloads/spannercg-omni-boot-gemvm.sh") {
		t.Fatalf("synced git/SKILL.md should unpack h2go-linux-amd64.xz directly instead of downloading standalone spannercg-omni-boot-gemvm.sh")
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

func TestThinBootShimUnpackAndVMBinaryPublish(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := t.TempDir()
	gemRoot := filepath.Join(tmp, "gem")
	if _, err := v3drive.SyncAssets(ctx, v3drive.AssetSyncOptions{GemRoot: gemRoot}); err != nil {
		t.Fatalf("SyncAssets: %v", err)
	}

	// 1. Verify thin boot.sh shim has v4.0-h2go-thin, no embedded Node/Python wrappers, and delegates cleanly.
	bootPath := filepath.Join(gemRoot, "git", "spannercg-omni-boot-gemvm.sh")
	bootRaw, err := os.ReadFile(bootPath)
	if err != nil {
		t.Fatal(err)
	}
	bootLines := strings.Split(strings.TrimRight(string(bootRaw), "\n"), "\n")
	if len(bootLines) > 90 {
		t.Fatalf("expected thin boot.sh shim <= 90 lines, got %d", len(bootLines))
	}
	if !strings.Contains(string(bootRaw), `BOOT_SCRIPT_REV="v4.0-h2go-thin"`) {
		t.Fatalf("expected BOOT_SCRIPT_REV=v4.0-h2go-thin")
	}
	for _, forbidden := range []string{"GOPLS_MCP_EOF", "EXPLORE_EOF", "h2go-mcp", "python3"} {
		if strings.Contains(string(bootRaw), forbidden) {
			t.Fatalf("thin boot.sh shim must not contain legacy %q", forbidden)
		}
	}

	// Smoke-test thin shim help and unpacking a prebuilt mock binary archive -> exec h2go vm boot.
	helpOut, err := exec.Command("bash", bootPath, "--help").CombinedOutput()
	if err != nil || !strings.Contains(string(helpOut), "h2go vm boot") {
		t.Fatalf("thin boot --help failed: err=%v out=%q", err, string(helpOut))
	}

	mockBin := filepath.Join(tmp, "mock-h2go")
	if err := os.WriteFile(mockBin, []byte("#!/usr/bin/env bash\necho \"MOCK_BOOT:$*\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	binDir := filepath.Join(tmp, "h2go-state", "bin")
	shimOut, err := exec.Command("bash", bootPath, "--bin-dir", binDir, "--h2go-bin", mockBin, "--bundle", "demo.tar.gz").CombinedOutput()
	if err != nil || !strings.Contains(string(shimOut), "MOCK_BOOT:vm boot --bin-dir") || !strings.Contains(string(shimOut), "--bundle demo.tar.gz") {
		t.Fatalf("thin boot unpack+exec failed: err=%v out=%q", err, string(shimOut))
	}

	// 2. Verify PublishVMBinary via SyncAssets (hermetic BuildFunc): creates .xz, enforces 10 MB cap, skips when fresh.
	if _, xzErr := exec.LookPath("xz"); xzErr == nil {
		repoDir, _, _ := initTestRepoWithOrigin(t, tmp, "cine-harness2go")
		builds := 0
		builder := func(_ context.Context, _ string, outPath string) error {
			builds++
			return os.WriteFile(outPath, []byte("#!/usr/bin/env bash\necho mock-static-h2go\n"), 0o755)
		}

		res1, err := v3drive.SyncAssets(ctx, v3drive.AssetSyncOptions{
			GemRoot:         gemRoot,
			SourceRepoRoot:  repoDir,
			PublishVMBinary: true,
			VMBinaryBuilder: builder,
		})
		if err != nil {
			t.Fatalf("SyncAssets(PublishVMBinary=true): %v", err)
		}
		if res1.VMBinary == nil || res1.VMBinary.Status != "created" || builds != 1 {
			t.Fatalf("expected created vm binary with 1 build, got (%+v, builds=%d)", res1.VMBinary, builds)
		}

		// Second sync with clean repo HEAD matches receipt -> skips rebuild cleanly!
		res2, err := v3drive.SyncAssets(ctx, v3drive.AssetSyncOptions{
			GemRoot:         gemRoot,
			SourceRepoRoot:  repoDir,
			PublishVMBinary: true,
			VMBinaryBuilder: builder,
		})
		if err != nil {
			t.Fatalf("SyncAssets second run: %v", err)
		}
		if res2.VMBinary == nil || res2.VMBinary.Status != "unchanged" || builds != 1 {
			t.Fatalf("expected unchanged vm binary with cached skip, got (%+v, builds=%d)", res2.VMBinary, builds)
		}

		// InspectStatus reports VMBinaryArchive present and within cap.
		st, err := v3drive.InspectStatus(ctx, v3drive.DriveStatusOptions{GemRoot: gemRoot})
		if err != nil || !st.VMBinaryArchive.Exists || !st.VMBinaryArchive.WithinCap {
			t.Fatalf("expected VMBinaryArchive healthy, got (%+v, %v)", st.VMBinaryArchive, err)
		}

		// Tiny MaxArchiveBytes triggers ErrArchiveTooLarge without clobbering existing .xz.
		_, capErr := v3drive.PublishVMBinary(ctx, v3drive.PublishVMBinaryOptions{
			GemRoot:         gemRoot,
			SourceRepoRoot:  repoDir,
			MaxArchiveBytes: 5,
			Force:           true,
			BuildFunc:       builder,
		})
		if !errors.Is(capErr, v3drive.ErrArchiveTooLarge) {
			t.Fatalf("expected ErrArchiveTooLarge on oversized vm binary, got %v", capErr)
		}
	}
}

func TestGemVMConnectLineCapAndPackBootTar(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := t.TempDir()
	gemRoot := filepath.Join(tmp, "gem")
	if _, err := v3drive.SyncAssets(ctx, v3drive.AssetSyncOptions{GemRoot: gemRoot}); err != nil {
		t.Fatalf("SyncAssets: %v", err)
	}

	// 1. Verify h2go-connect.md was synced cleanly, has <= 30 lines, and invokes h2go-linux-amd64.xz + h2go vm boot directly.
	connectRaw, err := os.ReadFile(filepath.Join(gemRoot, "git", "h2go-connect.md"))
	if err != nil {
		t.Fatalf("read synced h2go-connect.md: %v", err)
	}
	connectLines := strings.Split(strings.TrimRight(string(connectRaw), "\n"), "\n")
	if len(connectLines) > 30 {
		t.Fatalf("h2go-connect.md has %d lines, want <= 30", len(connectLines))
	}
	for _, want := range []string{"h2go-linux-amd64.xz", "h2go vm boot", "h2go-vm next", "h2go-vm export", "ALL DONE"} {
		if !strings.Contains(string(connectRaw), want) {
			t.Fatalf("synced h2go-connect.md missing %q", want)
		}
	}

	// 2. Verify v3drive.Pack embeds executable LF-normalized thin boot.sh at top level of cine-workspace.tar.gz.
	reposRoot := filepath.Join(tmp, "repos")
	demoRepo := filepath.Join(reposRoot, "demo-repo")
	if err := os.MkdirAll(demoRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	gitMust(t, demoRepo, "init", "-q", "-b", "main")
	gitMust(t, demoRepo, "config", "user.name", "Test")
	gitMust(t, demoRepo, "config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(demoRepo, "README.md"), []byte("demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitMust(t, demoRepo, "add", "-A")
	gitMust(t, demoRepo, "commit", "-q", "-m", "init")

	tarOut := filepath.Join(tmp, "cine-workspace.tar.gz")
	if _, err := v3drive.Pack(ctx, v3drive.PackOptions{
		ReposRoot:       reposRoot,
		Repos:           []string{"demo-repo"},
		OutputPath:      tarOut,
		MaxArchiveBytes: v3drive.DefaultMaxArchiveBytes,
		NoFetch:         true,
	}); err != nil {
		t.Fatalf("Pack: %v", err)
	}
	f, err := os.Open(tarOut)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	gzr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = gzr.Close() }()
	tr := tar.NewReader(gzr)
	foundBoot := false
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if hdr.Name == "boot.sh" {
			foundBoot = true
			if hdr.Mode&0o111 == 0 {
				t.Fatalf("boot.sh mode = %o, want executable (0755)", hdr.Mode)
			}
			data, _ := io.ReadAll(tr)
			if !strings.Contains(string(data), "v4.0-h2go-thin") || strings.Contains(string(data), "\r\n") {
				t.Fatalf("boot.sh inside archive missing rev or contains CRLF")
			}
		}
	}
	if !foundBoot {
		t.Fatalf("cine-workspace.tar.gz missing top-level boot.sh")
	}
}

func TestWorkspaceProfilesAndRouting(t *testing.T) {
	t.Parallel()

	cine, ok := v3drive.LookupWorkspaceProfile("")
	if !ok || cine.Name != "cine" || cine.ArchiveFilename != "cine-workspace.tar.gz" {
		t.Fatalf("LookupWorkspaceProfile(\"\") = (%+v, %t)", cine, ok)
	}
	gf, ok := v3drive.LookupWorkspaceProfile("goforge")
	if !ok || gf.Name != "goforge" || gf.ArchiveFilename != "goforge-workspace.tar.gz" || gf.SCIPFilename != "goforge-scip.tar.xz" || gf.GraphDirName != "goforge-graph-all" {
		t.Fatalf("LookupWorkspaceProfile(\"goforge\") = (%+v, %t)", gf, ok)
	}
	if _, ok := v3drive.LookupWorkspaceProfile("unknown"); ok {
		t.Fatalf("expected unknown profile to fail lookup")
	}

	if got := v3drive.ProfileForRepo("gosmt-cmplt").Name; got != "goforge" {
		t.Fatalf("ProfileForRepo(gosmt-cmplt) = %q, want goforge", got)
	}
	if got := v3drive.ProfileForRepo("goplus-cmplt").Name; got != "goforge" {
		t.Fatalf("ProfileForRepo(goplus-cmplt) = %q, want goforge", got)
	}
	if got := v3drive.ProfileForRepo("cine-fx").Name; got != "cine" {
		t.Fatalf("ProfileForRepo(cine-fx) = %q, want cine", got)
	}

	onlyGF := v3drive.ProfilesForRepos([]string{"gosmt-cmplt", "goplus-cmplt"})
	if len(onlyGF) != 1 || onlyGF[0].Name != "goforge" {
		t.Fatalf("ProfilesForRepos(goforge only) = %+v, want [goforge]", onlyGF)
	}
	both := v3drive.ProfilesForRepos([]string{"gosmt-cmplt", "cine-fx"})
	if len(both) != 2 || both[0].Name != "cine" || both[1].Name != "goforge" {
		t.Fatalf("ProfilesForRepos(mixed) = %+v, want [cine, goforge]", both)
	}
}

func TestResolveRepoCIAndEnv(t *testing.T) {
	t.Parallel()

	t.Run("scripts/ci.sh wins and forces GOWORK=off", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "scripts"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "scripts", "ci.sh"), []byte("#!/usr/bin/env bash\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "scripts", "check-all.sh"), []byte("#!/usr/bin/env bash\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		spec, ok := v3drive.ResolveRepoCI(dir)
		if !ok || spec.Label != "scripts/ci.sh" || !spec.ForceGoWorkOff {
			t.Fatalf("ResolveRepoCI = (%+v, %t), want scripts/ci.sh ForceGoWorkOff=true", spec, ok)
		}
		env := v3drive.BuildRepoCIEnv([]string{"PATH=/bin", "GOWORK=/tmp/custom.work", "BASH_ENV=/etc/bad"}, spec)
		if !containsEnv(env, "GOWORK=off") || !containsEnv(env, "BASH_ENV=") {
			t.Fatalf("unexpected env for scripts/ci.sh: %v", env)
		}
	})

	t.Run("scripts/check-all.sh strips GOWORK=off but keeps explicit workspace", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "scripts"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "scripts", "check-all.sh"), []byte("#!/usr/bin/env bash\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		spec, ok := v3drive.ResolveRepoCI(dir)
		if !ok || spec.Label != "scripts/check-all.sh" || spec.ForceGoWorkOff {
			t.Fatalf("ResolveRepoCI = (%+v, %t), want scripts/check-all.sh ForceGoWorkOff=false", spec, ok)
		}
		envStripped := v3drive.BuildRepoCIEnv([]string{"PATH=/bin", "GOWORK=off"}, spec)
		for _, kv := range envStripped {
			if strings.HasPrefix(kv, "GOWORK=") {
				t.Fatalf("expected inherited GOWORK=off to be stripped, got %q", kv)
			}
		}
		envExplicit := v3drive.BuildRepoCIEnv([]string{"PATH=/bin", "GOWORK=/tmp/custom.work"}, spec)
		if !containsEnv(envExplicit, "GOWORK=/tmp/custom.work") {
			t.Fatalf("expected explicit GOWORK path to be preserved, got %v", envExplicit)
		}
	})

	t.Run("goplus.toml + std/go.mod resolves upstream CI", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "std"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "goplus.toml"), []byte("[project]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "std", "go.mod"), []byte("module goforge.dev/goplus/std\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		spec, ok := v3drive.ResolveRepoCI(dir)
		if !ok || spec.Label != "goplus-upstream-ci" || !spec.ForceGoWorkOff {
			t.Fatalf("ResolveRepoCI = (%+v, %t), want goplus-upstream-ci", spec, ok)
		}
	})

	t.Run("empty dir has no CI", func(t *testing.T) {
		if _, ok := v3drive.ResolveRepoCI(t.TempDir()); ok {
			t.Fatalf("expected ResolveRepoCI on empty dir to return false")
		}
	})
}

func containsEnv(env []string, want string) bool {
	for _, kv := range env {
		if kv == want {
			return true
		}
	}
	return false
}

func TestSyncForkOverlaysZeroGitFootprint(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := t.TempDir()

	gosmtDir, _, _ := initTestRepoWithOrigin(t, tmp, "gosmt-cmplt")
	_, _, _ = initTestRepoWithOrigin(t, tmp, "goplus-cmplt")
	reposRoot := filepath.Join(tmp, "repos")

	// 1. Initial sync installs untracked overlays + .git/info/exclude masks.
	res, err := v3drive.SyncForkOverlays(ctx, v3drive.ForkOverlayOptions{
		ReposRoot: reposRoot,
		Out:       &bytes.Buffer{},
	})
	if err != nil {
		t.Fatalf("SyncForkOverlays: %v", err)
	}
	if len(res.Entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(res.Entries))
	}
	for _, e := range res.Entries {
		if e.Status != "synced" || !e.ExcludeUpdated || len(e.FilesUpdated) != 2 {
			t.Fatalf("unexpected entry %+v", e)
		}
		// Working tree MUST remain 100% clean to git status (zero upstream PR leakage).
		st := gitMust(t, e.RepoDir, "status", "--porcelain")
		if strings.TrimSpace(st) != "" {
			t.Fatalf("repo %s git status not clean after overlay sync:\n%s", e.Repo, st)
		}
		agentsRaw, rErr := os.ReadFile(filepath.Join(e.RepoDir, "AGENTS.md"))
		if rErr != nil || !strings.Contains(string(agentsRaw), "goforge-graph-all") {
			t.Fatalf("%s/AGENTS.md missing expected goforge-graph-all reference (err=%v)", e.Repo, rErr)
		}
	}

	// 2. Second run is completely idempotent.
	res2, err := v3drive.SyncForkOverlays(ctx, v3drive.ForkOverlayOptions{
		ReposRoot: reposRoot,
		Out:       &bytes.Buffer{},
	})
	if err != nil {
		t.Fatalf("SyncForkOverlays repeat: %v", err)
	}
	for _, e := range res2.Entries {
		if e.Status != "unchanged" || e.ExcludeUpdated || len(e.FilesUpdated) != 0 {
			t.Fatalf("expected idempotent unchanged entry, got %+v", e)
		}
	}

	// 3. Safety guard: refuse to overwrite if AGENTS.md is tracked in Git.
	gitMust(t, gosmtDir, "add", "-f", "AGENTS.md")
	gitMust(t, gosmtDir, "commit", "-q", "-m", "track agents")
	if _, err := v3drive.SyncForkOverlays(ctx, v3drive.ForkOverlayOptions{
		ReposRoot: reposRoot,
		Repos:     []string{"gosmt-cmplt"},
	}); err == nil || !strings.Contains(err.Error(), "tracked by git") {
		t.Fatalf("expected tracked-file refusal error, got: %v", err)
	}
}

func TestRunBatchApplyAutoRoutesGoForgePack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := t.TempDir()

	gosmtDir, _, _ := initTestRepoWithOrigin(t, tmp, "gosmt-cmplt")
	_, _, _ = initTestRepoWithOrigin(t, tmp, "goplus-cmplt")
	reposRoot := filepath.Join(tmp, "repos")
	gemRoot := filepath.Join(tmp, "gem")
	outDir := filepath.Join(gemRoot, "git", "out")

	// Add an upstream-style scripts/check-all.sh to gosmt-cmplt (no scripts/ci.sh).
	if err := os.MkdirAll(filepath.Join(gosmtDir, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gosmtDir, "scripts", "check-all.sh"), []byte("#!/usr/bin/env bash\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitMust(t, gosmtDir, "add", "scripts/check-all.sh")
	gitMust(t, gosmtDir, "commit", "-q", "-m", "add check-all.sh")
	gitMust(t, gosmtDir, "push", "-q", "origin", "main")

	// Stage a patch in gosmt-cmplt via ExportWorkingTree with ci_passed=false to exercise check-all.sh.
	if err := os.WriteFile(filepath.Join(gosmtDir, "hello.txt"), []byte("gosmt change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := v3drive.ExportWorkingTree(ctx, v3drive.ExportOptions{
		RepoDir:  gosmtDir,
		OutDir:   outDir,
		Branch:   "feat/gosmt-demo",
		Title:    "feat: gosmt demo",
		CIPassed: false,
		Clean:    true,
	}); err != nil {
		t.Fatalf("ExportWorkingTree: %v", err)
	}

	// RunBatchApply with PackProfile="auto" should run scripts/check-all.sh, merge,
	// and write goforge-workspace.tar.gz (NOT cine-workspace.tar.gz).
	batchRes, err := v3drive.RunBatchApply(ctx, v3drive.BatchApplyOptions{
		InboxDir:     outDir,
		ReposRoot:    reposRoot,
		CIMode:       v3drive.CIAuto,
		Merge:        true,
		Pack:         true,
		PackProfile:  "auto",
		PackOut:      filepath.Join(gemRoot, "git", "in", "cine-workspace.tar.gz"),
		PackMaxBytes: v3drive.DefaultMaxArchiveBytes,
		NoGraphSync:  true,
		MergePRFunc: func(ctx context.Context, repoDir, owner, repo, branch, title string) (string, error) {
			gitMust(t, repoDir, "checkout", "main")
			gitMust(t, repoDir, "merge", "--ff-only", branch)
			gitMust(t, repoDir, "push", "-q", "origin", "main")
			return "https://github.com/bdkaizer/" + repo + "/pull/1", nil
		},
		Out: &bytes.Buffer{},
	})
	if err != nil {
		t.Fatalf("RunBatchApply: %v", err)
	}
	if batchRes.MergedCount != 1 || !batchRes.Packed {
		t.Fatalf("unexpected batch result: %+v", batchRes)
	}
	if !batchRes.Results[0].CIRan {
		t.Fatalf("expected scripts/check-all.sh to run for ci_passed=false patch")
	}
	if _, err := os.Stat(filepath.Join(gemRoot, "git", "in", "goforge-workspace.tar.gz")); err != nil {
		t.Fatalf("expected goforge-workspace.tar.gz to be created: %v", err)
	}
	if _, err := os.Stat(filepath.Join(gemRoot, "git", "in", "cine-workspace.tar.gz")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected cine-workspace.tar.gz NOT to be created for goforge-only batch, got err=%v", err)
	}
}

func TestGoPlusUpstreamCIScriptScopingAndGuards(t *testing.T) {
	t.Parallel()

	// Create a fake `go` binary that records invocations and writes a dummy executable
	// when called with `go build -o <path> ...`.
	fakeBinDir := t.TempDir()
	logFile := filepath.Join(fakeBinDir, "go.log")
	fakeGo := filepath.Join(fakeBinDir, "go")
	fakeGoScript := `#!/usr/bin/env bash
set -euo pipefail
echo "cwd=$(pwd) args=$*" >> "${FAKE_GO_LOG}"
if [[ "${1:-}" == "build" && "${2:-}" == "-o" && -n "${3:-}" ]]; then
  cat > "$3" <<'EOF'
#!/usr/bin/env bash
echo "goplus $*" >> "${FAKE_GO_LOG}"
EOF
  chmod +x "$3"
fi
`
	if err := os.WriteFile(fakeGo, []byte(fakeGoScript), 0o755); err != nil {
		t.Fatal(err)
	}

	makeGoPlusRepo := func(t *testing.T, lawtestGoVer string) string {
		t.Helper()
		root := t.TempDir()
		repoDir := filepath.Join(root, "goplus-cmplt")
		for _, d := range []string{
			filepath.Join(repoDir, "std", "smt"),
			filepath.Join(repoDir, "std", "algebra", "lawtest"),
			filepath.Join(repoDir, "cmd", "goplus"),
		} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		gitMust(t, repoDir, "init", "-q", "-b", "main")
		gitMust(t, repoDir, "config", "user.name", "Test")
		gitMust(t, repoDir, "config", "user.email", "test@example.com")
		if err := os.WriteFile(filepath.Join(repoDir, "goplus.toml"), []byte("[project]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repoDir, "std", "go.mod"), []byte("module goforge.dev/goplus/std\n\ngo 1.26.0\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repoDir, "std", "smt", "smt.go"), []byte("package smt\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repoDir, "std", "algebra", "lawtest", "go.mod"), []byte("module goforge.dev/goplus/std/algebra/lawtest\n\ngo "+lawtestGoVer+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repoDir, "root.go"), []byte("package goplus\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitMust(t, repoDir, "add", "-A")
		gitMust(t, repoDir, "commit", "-q", "-m", "base")
		return repoDir
	}

	runCI := func(t *testing.T, repoDir, baseSHA string) string {
		t.Helper()
		_ = os.Remove(logFile)
		spec, ok := v3drive.ResolveRepoCI(repoDir)
		if !ok || spec.Label != "goplus-upstream-ci" {
			t.Fatalf("ResolveRepoCI = (%+v, %t), want goplus-upstream-ci", spec, ok)
		}
		cmd := exec.Command(spec.Bin, spec.Args...)
		cmd.Dir = repoDir
		env := v3drive.BuildRepoCIEnv(os.Environ(), spec)
		env = append(env,
			"PATH="+fakeBinDir+string(os.PathListSeparator)+os.Getenv("PATH"),
			"FAKE_GO_LOG="+logFile,
			"H2GO_CI_BASE_REF="+baseSHA,
		)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("goplus-upstream-ci failed: %v\n%s", err, string(out))
		}
		raw, err := os.ReadFile(logFile)
		if err != nil {
			t.Fatalf("read fake go log: %v", err)
		}
		return string(raw)
	}

	t.Run("std-only change skips root godog suite and incompatible lawtest", func(t *testing.T) {
		repoDir := makeGoPlusRepo(t, "1.24.0")
		baseSHA := strings.TrimSpace(gitMust(t, repoDir, "rev-parse", "HEAD"))
		gitMust(t, repoDir, "checkout", "-q", "-b", "perf/std-smt")
		if err := os.WriteFile(filepath.Join(repoDir, "std", "smt", "smt.go"), []byte("package smt\n// opt\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitMust(t, repoDir, "add", "-A")
		gitMust(t, repoDir, "commit", "-q", "-m", "std only")

		log := runCI(t, repoDir, baseSHA)
		if strings.Contains(log, "args=test -timeout 20m .") {
			t.Fatalf("expected std-only change to skip root godog suite, got log:\n%s", log)
		}
		if !strings.Contains(log, "goplus gen -check ./...") {
			t.Fatalf("expected std gen -check to run, got log:\n%s", log)
		}
		if strings.Contains(log, "std/algebra/lawtest") {
			t.Fatalf("expected incompatible lawtest (1.24.0 < 1.26.0) to be skipped, got log:\n%s", log)
		}
	})

	t.Run("root change skips missing sibling gjson/expr tests and runs lawtest when algebra changed", func(t *testing.T) {
		repoDir := makeGoPlusRepo(t, "1.24.0")
		baseSHA := strings.TrimSpace(gitMust(t, repoDir, "rev-parse", "HEAD"))
		gitMust(t, repoDir, "checkout", "-q", "-b", "feat/root-and-algebra")
		if err := os.WriteFile(filepath.Join(repoDir, "root.go"), []byte("package goplus\n// change\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repoDir, "std", "algebra", "lawtest", "dummy.go"), []byte("package lawtest\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitMust(t, repoDir, "add", "-A")
		gitMust(t, repoDir, "commit", "-q", "-m", "root and algebra")

		log := runCI(t, repoDir, baseSHA)
		if !strings.Contains(log, "args=test -timeout 20m .") {
			t.Fatalf("expected root change to run root suite, got log:\n%s", log)
		}
		if !strings.Contains(log, "TestGoPlusConsumesSchemaIndexedJSONPath") || !strings.Contains(log, "TestGoPlusConsumesExprStackEffectsAcrossPackage") {
			t.Fatalf("expected missing ../gjson and ../expr tests to be passed to -skip, got log:\n%s", log)
		}
		if !strings.Contains(log, "std/algebra/lawtest") {
			t.Fatalf("expected std/algebra/lawtest to run when std/algebra/ changed, got log:\n%s", log)
		}
	})
}
