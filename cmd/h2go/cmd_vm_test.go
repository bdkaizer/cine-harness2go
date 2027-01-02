package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bdkaizer/cine-harness2go/internal/bench/godev"
	"github.com/bdkaizer/cine-harness2go/internal/vmworker"
)

func TestCLIVMHelpAndLifecycleCommands(t *testing.T) {
	ctx := context.Background()
	runCLI := func(args ...string) (int, string, string) {
		t.Helper()
		var outBuf, errBuf bytes.Buffer
		code := dispatch(ctx, args, strings.NewReader(""), &outBuf, &errBuf)
		return code, outBuf.String(), errBuf.String()
	}

	// 1. `h2go help vm` expands boot, status, start, export, cg-explore, and gopls-mcp subcommands.
	code, out, errOut := runCLI("help", "vm")
	if code != 0 || !strings.Contains(out, "--- vm boot ---") || !strings.Contains(out, "--- vm status ---") || !strings.Contains(out, "--- vm start ---") || !strings.Contains(out, "--- vm export ---") || !strings.Contains(out, "--- vm cg-explore ---") || !strings.Contains(out, "--- vm gopls-mcp ---") {
		t.Fatalf("help vm failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// 2. Build a minimal bundle fixture and run `vm status`, `vm start`, `vm pack` (alias for export).
	tmp := t.TempDir()
	reposRoot := filepath.Join(tmp, "repos")
	srcDir := filepath.Join(reposRoot, "demo-cli")
	bundlesDir := filepath.Join(tmp, "bundles")
	workRoot := filepath.Join(tmp, "work")
	stateDir := filepath.Join(tmp, "state")
	outDir := filepath.Join(tmp, "out")
	if err := os.MkdirAll(filepath.Join(srcDir, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bundlesDir, 0o755); err != nil {
		t.Fatal(err)
	}

	runGit(t, srcDir, "init", "-q", "-b", "main")
	runGit(t, srcDir, "config", "user.name", "Test")
	runGit(t, srcDir, "config", "user.email", "test@example.com")
	_ = os.WriteFile(filepath.Join(srcDir, "go.mod"), []byte("module github.com/bdkaizer/demo-cli\n\ngo 1.24\n"), 0o644)
	_ = os.WriteFile(filepath.Join(srcDir, "a.go"), []byte("package democli\n\nfunc A() int { return 1 }\n"), 0o644)
	_ = os.WriteFile(filepath.Join(srcDir, "scripts", "ci.sh"), []byte("#!/usr/bin/env bash\nset -euo pipefail\necho 'total:\t(statements)\t100.0%'\n"), 0o755)
	_ = os.Chmod(filepath.Join(srcDir, "scripts", "ci.sh"), 0o755)
	runGit(t, srcDir, "add", "-A")
	runGit(t, srcDir, "commit", "-q", "-m", "base")
	headSHA := runGit(t, srcDir, "rev-parse", "HEAD")
	runGit(t, srcDir, "bundle", "create", filepath.Join(bundlesDir, "demo-cli.bundle"), "--all")

	manifest := godev.WorkspaceManifest{
		Version:      1,
		GeneratedUTC: "2026-12-31T08:00:00Z",
		Repos:        []godev.WorkspaceManifestRepo{{Name: "demo-cli", BundleFile: "demo-cli.bundle", HeadSHA: headSHA, DefaultBranch: "main"}},
	}
	mRaw, _ := json.Marshal(manifest)
	_ = os.WriteFile(filepath.Join(bundlesDir, "manifest.json"), mRaw, 0o644)

	code, out, errOut = runCLI("vm", "status", "--bundles-dir", bundlesDir, "--repos-root", reposRoot, "--state-dir", stateDir, "--json")
	if code != 0 || !strings.Contains(out, `"demo-cli"`) {
		t.Fatalf("vm status failed: code=%d out=%q err=%q", code, out, errOut)
	}

	code, out, errOut = runCLI("vm", "start", "--repo", "demo-cli", "--stage", "s1", "--bundles-dir", bundlesDir, "--work-root", workRoot, "--state-dir", stateDir, "--json")
	if code != 0 {
		t.Fatalf("vm start failed: code=%d out=%q err=%q", code, out, errOut)
	}
	var started vmworker.StartResult
	if err := json.Unmarshal([]byte(out), &started); err != nil {
		t.Fatalf("decode start json: %v (%s)", err, out)
	}

	_ = os.WriteFile(filepath.Join(started.StageDir, "b.go"), []byte("package democli\n\nfunc B() int { return 2 }\n"), 0o644)

	// Verify `vm pack` alias AND positional <stage-dir> BEFORE flags both work cleanly.
	code, out, errOut = runCLI("vm", "pack", started.StageDir, "--branch", "feat/add-b", "--title", "feat: add B", "--out-dir", outDir, "--state-dir", stateDir, "--json")
	if code != 0 {
		t.Fatalf("vm pack failed: code=%d out=%q err=%q", code, out, errOut)
	}
	var exported vmworker.ExportResult
	if err := json.Unmarshal([]byte(out), &exported); err != nil {
		t.Fatalf("decode export json: %v (%s)", err, out)
	}
	if !exported.CIPassed || len(exported.OutputFiles) != 4 || exported.AuditLogPath == "" || exported.CoveragePct != 100.0 {
		t.Fatalf("unexpected export result: %+v", exported)
	}
}
