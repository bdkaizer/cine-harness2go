package godev_test

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/bench/godev"
	"github.com/bdkaizer/cine-harness2go/internal/substrate/agy"
)

func makeGemPackArchive(t *testing.T, tarPath, repoName, bundlePath, headSHA string) {
	t.Helper()
	bundleBytes, err := os.ReadFile(bundlePath)
	if err != nil {
		t.Fatal(err)
	}
	manifestBytes, err := json.MarshalIndent(map[string]any{
		"version": 1,
		"repos": []map[string]any{
			{
				"name":           repoName,
				"bundle_file":    repoName + ".bundle",
				"head_sha":       headSHA,
				"default_branch": "main",
			},
		},
	}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}

	f, err := os.Create(tarPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = f.Close()
	}()
	gzw := gzip.NewWriter(f)
	tw := tar.NewWriter(gzw)
	now := time.Now().UTC()

	writeEntry := func(name string, data []byte) {
		t.Helper()
		if err := tw.WriteHeader(&tar.Header{
			Name:    name,
			Mode:    0o644,
			Size:    int64(len(data)),
			ModTime: now,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	writeEntry("manifest.json", manifestBytes)
	writeEntry(repoName+".bundle", bundleBytes)
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestCineToolsInteropWorkspaceTarCIScriptHistoryAndGemApply(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	tmp := t.TempDir()
	reposRoot := filepath.Join(tmp, "repos")
	repoName := "sample-cine-repo"
	repoDir := filepath.Join(reposRoot, repoName)
	originBare := filepath.Join(tmp, "origin.git")

	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(originBare, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, originBare, "init", "--bare", "-q")

	runGit(t, repoDir, "init", "-q", "-b", "main")
	runGit(t, repoDir, "config", "user.name", "Test")
	runGit(t, repoDir, "config", "user.email", "test@example.com")
	runGit(t, repoDir, "remote", "add", "origin", originBare)

	if err := os.WriteFile(filepath.Join(repoDir, "go.mod"), []byte("module example.com/sample\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "val.go"), []byte("package sample\n\nfunc Answer() int { return 0 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "val_test.go"), []byte("package sample\n\nimport \"testing\"\n\nfunc TestAnswer(t *testing.T) {\n\tif Answer() != 42 {\n\t\tt.Fatalf(\"got %d, want 42\", Answer())\n\t}\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repoDir, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	ciBody := "#!/usr/bin/env bash\nset -euo pipefail\ntest \"${GOWORK:-}\" = \"off\"\ngo vet ./...\ngo test -race -count=1 ./...\n"
	if err := os.WriteFile(filepath.Join(repoDir, "scripts", "ci.sh"), []byte(ciBody), 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, repoDir, "add", "-A")
	runGit(t, repoDir, "commit", "-q", "-m", "initial commit")
	runGit(t, repoDir, "push", "-q", "-u", "origin", "main")
	baseSHA := runGit(t, repoDir, "rev-parse", "HEAD")

	// Pack into a `gem-pack` rolling workspace tar.gz.
	rawBundle := filepath.Join(tmp, repoName+".bundle")
	if _, err := agy.PackBundle(ctx, agy.PackBundleOptions{RepoDir: repoDir, BaseRef: "main"}, rawBundle); err != nil {
		t.Fatal(err)
	}
	wsTar := filepath.Join(tmp, "cine-workspace.tar.gz")
	makeGemPackArchive(t, wsTar, repoName, rawBundle, baseSHA)

	// Fake agy CLI fixes val.go.
	fakeAgy := filepath.Join(tmp, "fake-agy.sh")
	fakeScript := `#!/usr/bin/env bash
set -euo pipefail
cat > val.go <<'EOF'
package sample

func Answer() int { return 42 }
EOF
LOGDIR="$HOME/.gemini/antigravity-cli/brain/ct1/.system_generated/logs"
mkdir -p "$LOGDIR"
echo '{"step_index":1,"type":"PLANNER_RESPONSE","model":"gemini-4-hydrogen-medium","input_tokens":80,"output_tokens":20,"content":"Fixed Answer."}' > "$LOGDIR/transcript_full.jsonl"
echo '{"event":"result","conversation_id":"ct1","result":{"conversation_id":"ct1","status":"SUCCESS","num_turns":1,"usage":{"input_tokens":80,"output_tokens":20,"thinking_tokens":0,"cache_read_tokens":0}}}'
`
	if err := os.WriteFile(fakeAgy, []byte(fakeScript), 0o755); err != nil {
		t.Fatal(err)
	}

	baseHarness, err := filepath.Abs(filepath.Join("..", "..", "..", "harnesses", "godev-base"))
	if err != nil {
		t.Fatal(err)
	}
	gemOutDir := filepath.Join(tmp, "gem-out")
	histLog := filepath.Join(tmp, "history.log")
	sub := agy.New(agy.Options{
		AgyBin:            fakeAgy,
		SolverModel:       "gemini-4-hydrogen-medium",
		RequireOAuth:      false,
		EnforceModelMatch: true,
	})

	gemApplyBin := godev.ResolveGemApplyBin("")
	hasRealGemApply := false
	if st, stErr := os.Stat(gemApplyBin); stErr == nil && !st.IsDir() {
		hasRealGemApply = true
	}

	raceTrue := true
	results, err := godev.RunWorkBatch(ctx, []godev.WorkIssue{
		{
			ID:        "fix-answer",
			Domain:    "core",
			Repo:      repoDir,
			RepoName:  repoName,
			Branch:    "fix/answer-42",
			PRTitle:   "fix: return 42 from Answer",
			Prompt:    "Update Answer in val.go to return 42.",
			RunVerify: true,
			Verify: godev.VerifySpec{
				Race:        &raceTrue,
				RunCIScript: true,
			},
		},
	}, godev.WorkOptions{
		Mode:            "fast",
		RunsRoot:        filepath.Join(tmp, "work-runs"),
		LibraryRoot:     filepath.Join(tmp, "shared-lib"),
		BaseHarness:     baseHarness,
		WorkspaceTar:    wsTar,
		HistoryLogPath:  histLog,
		ExportGemOutDir: gemOutDir,
		RunGemApply:     hasRealGemApply,
		GemApplyBin:     gemApplyBin,
		GemApplyRepos:   reposRoot,
		GemApplyLogPath: filepath.Join(tmp, "gem-apply-history.log"),
		GemApplyNoPush:  true,
		GemApplyKeep:    true,
		GemApplySkipCI:  true,
		AgySubstrate:    sub,
		GoProxyOff:      true,
		RequireVerified: true,
	})
	if err != nil || len(results) != 1 {
		t.Fatalf("RunWorkBatch failed: (%+v, %v)", results, err)
	}
	r := results[0]
	if !r.OK || r.Verified == nil || !*r.Verified {
		t.Fatalf("expected verified OK result, got %+v", r)
	}
	if ciOK, _ := r.VerifyScore["ci_ok"].(bool); !ciOK {
		t.Fatalf("expected scripts/ci.sh ci_ok=true in VerifyScore, got %+v", r.VerifyScore)
	}
	if r.ExportedPatchPath == "" || r.ExportedMetaPath == "" {
		t.Fatalf("expected exported gem-apply patch + sidecar, got %+v", r)
	}
	if !strings.HasPrefix(filepath.Base(r.ExportedPatchPath), repoName+"__") || !strings.HasSuffix(r.ExportedPatchPath, "__fix-answer-42.patch") {
		t.Fatalf("unexpected gem-apply patch filename: %s", filepath.Base(r.ExportedPatchPath))
	}

	// Verify `.meta.json` sidecar matches cine-tools patchpkg.Metadata schema.
	metaBytes, err := os.ReadFile(r.ExportedMetaPath)
	if err != nil {
		t.Fatal(err)
	}
	var meta godev.GemMetadata
	if err := json.Unmarshal(metaBytes, &meta); err != nil {
		t.Fatal(err)
	}
	if meta.Version != 1 || meta.Repo != repoName || meta.Branch != "fix/answer-42" || !meta.CIPassed || meta.PRTitle != "fix: return 42 from Answer" {
		t.Fatalf("unexpected gem-apply sidecar metadata: %+v", meta)
	}

	// Verify TSV history.log recorded one clean 9-column tab-separated line.
	histBytes, err := os.ReadFile(histLog)
	if err != nil {
		t.Fatal(err)
	}
	histLine := strings.TrimSpace(string(histBytes))
	cols := strings.Split(histLine, "\t")
	if len(cols) != 9 || cols[1] != repoName || cols[2] != "fix-answer" || cols[7] != "ok" {
		t.Fatalf("unexpected TSV history.log line (%d cols): %q", len(cols), histLine)
	}

	if hasRealGemApply {
		if !r.GemApplied {
			t.Fatalf("expected real gem-apply to succeed")
		}
		appliedVal := runGit(t, repoDir, "show", "fix/answer-42:val.go")
		if !strings.Contains(appliedVal, "return 42") {
			t.Fatalf("real gem-apply branch missing fix:\n%s", appliedVal)
		}
	} else {
		// Fallback check: verify mailbox format.patch applies cleanly with `git am --3way`.
		runGit(t, repoDir, "checkout", "-q", "-b", "am-check", "main")
		runGit(t, repoDir, "am", "--3way", r.ExportedPatchPath)
		appliedVal := runGit(t, repoDir, "show", "am-check:val.go")
		if !strings.Contains(appliedVal, "return 42") {
			t.Fatalf("git am --3way branch missing fix:\n%s", appliedVal)
		}
	}
}

func TestRunGemPackScipOutAndRunGraphSync(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	fakePack := filepath.Join(tmp, "gem-pack")
	fakeSync := filepath.Join(tmp, "cine-graph-sync")
	stub := "#!/bin/sh\nprintf '%s\\n' \"$*\"\n"
	if err := os.WriteFile(fakePack, []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fakeSync, []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	packOut, err := godev.RunGemPack(ctx, godev.GemPackOptions{
		Bin:         fakePack,
		ReposRoot:   "/tmp/cine",
		OutPath:     "/tmp/cine-workspace.tar.gz",
		ScipOutPath: "/tmp/cine-scip.tar.xz",
		ReposList:   "cine-domain,cine-fx",
		NoFetch:     true,
	})
	if err != nil {
		t.Fatalf("RunGemPack: %v", err)
	}
	wantPack := "--repos /tmp/cine --out /tmp/cine-workspace.tar.gz --scip-out /tmp/cine-scip.tar.xz --repos-list cine-domain,cine-fx --no-fetch"
	if packOut != wantPack {
		t.Fatalf("RunGemPack args = %q, want %q", packOut, wantPack)
	}

	syncOut, err := godev.RunGraphSync(ctx, godev.GraphSyncOptions{
		Bin:       fakeSync,
		ReposRoot: "/tmp/cine",
		ScipTar:   "/tmp/cine-scip.tar.xz",
		ReposList: "cine-domain,cine-fx",
		GraphDir:  "/tmp/cine-graph-all",
	})
	if err != nil {
		t.Fatalf("RunGraphSync: %v", err)
	}
	wantSync := "--repos-dir /tmp/cine --scip-tar /tmp/cine-scip.tar.xz --repos cine-domain,cine-fx --graph-dir /tmp/cine-graph-all"
	if syncOut != wantSync {
		t.Fatalf("RunGraphSync args = %q, want %q", syncOut, wantSync)
	}
}
