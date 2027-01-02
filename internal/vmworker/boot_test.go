package vmworker

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRunGoplsMCPAndCGExplore(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed for fake MCP stdio server")
	}

	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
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

	fakeSpanner := filepath.Join(binDir, "spannercg")
	fakeSpannerScript := `#!/usr/bin/env python3
import json, sys

if len(sys.argv) < 3 or sys.argv[1] != "serve" or sys.argv[2] != "--mcp":
    sys.exit(2)

for raw in sys.stdin:
    raw = raw.strip()
    if not raw:
        continue
    msg = json.loads(raw)
    mid = msg.get("id")
    method = msg.get("method")
    if method == "initialize":
        sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": mid, "result": {"protocolVersion": "2024-11-05"}}) + "\n")
        sys.stdout.flush()
    elif method == "tools/list":
        sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": mid, "result": {"tools": [{"name": "spannercg_explore"}]}}) + "\n")
        sys.stdout.flush()
    elif method == "tools/call":
        q = ((msg.get("params") or {}).get("arguments") or {}).get("query", "")
        sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": mid, "result": {"content": [{"type": "text", "text": "graph:" + q}]}}) + "\n")
        sys.stdout.flush()
`
	if err := os.WriteFile(fakeSpanner, []byte(fakeSpannerScript), 0o755); err != nil {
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

	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx := context.Background()

	runGopls := func(args ...string) (int, string, string) {
		var out, errBuf bytes.Buffer
		code := RunGoplsMCP(ctx, args, &out, &errBuf)
		return code, out.String(), errBuf.String()
	}

	if code, out, _ := runGopls("--help"); code != 0 || !strings.Contains(out, "gopls-mcp diag") {
		t.Fatalf("gopls-mcp --help failed: code=%d out=%q", code, out)
	}
	if code, out, errOut := runGopls("tools", repoDir); code != 0 || !strings.Contains(out, "go_package_api") {
		t.Fatalf("gopls-mcp tools failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, errOut := runGopls("api", repoDir, "github.com/bdkaizer/cine-domain/pkg/cine"); code != 0 ||
		!strings.Contains(out, `called=go_package_api`) || !strings.Contains(out, `github.com/bdkaizer/cine-domain/pkg/cine`) {
		t.Fatalf("gopls-mcp api failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, errOut := runGopls("diag", repoDir, "main.go"); code != 0 ||
		!strings.Contains(out, `called=go_diagnostics`) || !strings.Contains(out, sampleFile) {
		t.Fatalf("gopls-mcp diag failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, errOut := runGopls("refs", repoDir, "main.go", "StageSpot"); code != 0 ||
		!strings.Contains(out, `called=go_symbol_references`) || !strings.Contains(out, `"symbol": "StageSpot"`) {
		t.Fatalf("gopls-mcp refs failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, errOut := runGopls("search", repoDir, "Stage"); code != 0 ||
		!strings.Contains(out, `called=go_search`) || !strings.Contains(out, `"query": "Stage"`) {
		t.Fatalf("gopls-mcp search failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, _ := runGopls("call", repoDir, "force_error", `{}`); code != 1 || !strings.Contains(out, "boom") {
		t.Fatalf("expected exit 1 on isError=true, got code=%d out=%q", code, out)
	}
	if code, _, errOut := runGopls("call", repoDir, "go_search", `{bad-json`); code != 2 || !strings.Contains(errOut, "invalid JSON arguments") {
		t.Fatalf("expected exit 2 on invalid JSON, got code=%d err=%q", code, errOut)
	}
	if code, out, errOut := runGopls("search", repoDir, "--raw"); code != 0 || !strings.Contains(out, `"query": "--raw"`) {
		t.Fatalf("expected literal --raw search query preserved, got code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, errOut := runGopls("search", repoDir, "Stage", "--raw"); code != 0 || !strings.Contains(out, `"content"`) {
		t.Fatalf("expected trailing --raw to emit JSON result, got code=%d out=%q err=%q", code, out, errOut)
	}

	var cgOut, cgErr bytes.Buffer
	if code := RunCGExplore(ctx, []string{repoDir, "What calls StageSpot?"}, &cgOut, &cgErr); code != 0 || !strings.Contains(cgOut.String(), "graph:What calls StageSpot?") {
		t.Fatalf("cg-explore failed: code=%d out=%q err=%q", code, cgOut.String(), cgErr.String())
	}
	cgOut.Reset()
	cgErr.Reset()
	if code := RunCGExplore(ctx, []string{repoDir, "StageSpot", "--raw"}, &cgOut, &cgErr); code != 0 || !strings.Contains(cgOut.String(), `"content"`) {
		t.Fatalf("cg-explore --raw failed: code=%d out=%q err=%q", code, cgOut.String(), cgErr.String())
	}
}

func TestBootEndToEndWarmCacheMultiBundleAndZ3(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	// Build two tiny git repos and pack them into two workspace archives to exercise
	// pure-Go multi-bundle manifest merging, shadow workspace indexing, and Z3 setup.
	makeBundleTar := func(tarName, repoName, generatedUTC string, extraFiles map[string]string) string {
		srcDir := filepath.Join(tmp, "src-"+repoName)
		if err := os.MkdirAll(srcDir, 0o755); err != nil {
			t.Fatal(err)
		}
		runGitTest(t, srcDir, "init", "-q", "-b", "main")
		runGitTest(t, srcDir, "config", "user.name", "Test")
		runGitTest(t, srcDir, "config", "user.email", "test@example.com")
		if err := os.WriteFile(filepath.Join(srcDir, "README.md"), []byte("# "+repoName+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		for rel, body := range extraFiles {
			full := filepath.Join(srcDir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			mode := os.FileMode(0o644)
			if strings.HasSuffix(rel, ".sh") {
				mode = 0o755
			}
			if err := os.WriteFile(full, []byte(body), mode); err != nil {
				t.Fatal(err)
			}
		}
		runGitTest(t, srcDir, "add", "-A")
		runGitTest(t, srcDir, "commit", "-q", "-m", "init")
		sha := strings.TrimSpace(runGitTest(t, srcDir, "rev-parse", "HEAD"))
		bundlePath := filepath.Join(tmp, repoName+".bundle")
		runGitTest(t, srcDir, "bundle", "create", bundlePath, "--all")

		tarPath := filepath.Join(tmp, tarName)
		f, err := os.Create(tarPath)
		if err != nil {
			t.Fatal(err)
		}
		gzw := gzip.NewWriter(f)
		tw := tar.NewWriter(gzw)

		manifestObj := map[string]any{
			"version":       1,
			"generated_utc": generatedUTC,
			"repos": []map[string]any{{
				"name":           repoName,
				"bundle_file":    repoName + ".bundle",
				"head_sha":       sha,
				"default_branch": "main",
			}},
		}
		mRaw, _ := json.Marshal(manifestObj)
		writeTarTestBytes(t, tw, "manifest.json", mRaw)
		bRaw, err := os.ReadFile(bundlePath)
		if err != nil {
			t.Fatal(err)
		}
		writeTarTestBytes(t, tw, repoName+".bundle", bRaw)
		_ = tw.Close()
		_ = gzw.Close()
		_ = f.Close()
		return tarPath
	}

	tar1 := makeBundleTar("cine-workspace.tar.gz", "alpha-repo", "2027-01-01T10:00:00Z", nil)
	tar2 := makeBundleTar("goforge-workspace.tar.gz", "gosmt-cmplt", "2027-01-01T11:00:00Z", map[string]string{
		"scripts/setup-z3.sh": `#!/usr/bin/env bash
set -euo pipefail
dest="$1"
mkdir -p "$dest/z3-4.16.0-x64-glibc/bin"
cat > "$dest/z3-4.16.0-x64-glibc/bin/z3" <<'Z3EOF'
#!/usr/bin/env bash
echo "Z3 version 4.16.0 - 64 bit"
Z3EOF
chmod 0755 "$dest/z3-4.16.0-x64-glibc/bin/z3"
`,
	})

	// Seed pre-installed stub node, spannercg, golangci-lint, and gopls so Boot runs 100% offline.
	stateRoot := filepath.Join(tmp, "h2go")
	binDir := filepath.Join(stateRoot, "bin")
	runtimeDir := filepath.Join(tmp, "runtime")
	graphDir := filepath.Join(tmp, "graph-all")
	bundlesDir := filepath.Join(tmp, "bundles")
	stagingReposDir := filepath.Join(tmp, "repos")
	z3Dir := filepath.Join(tmp, "z3")

	for _, d := range []string{
		binDir,
		filepath.Join(runtimeDir, "node", "bin"),
		filepath.Join(runtimeDir, "spannercg", "node_modules", ".bin"),
		filepath.Join(runtimeDir, "bin"),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeStubExec := func(p, body string) {
		if err := os.WriteFile(p, []byte("#!/usr/bin/env bash\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeStubExec(filepath.Join(runtimeDir, "node", "bin", "node"), `echo "v22.12.0"`)
	writeStubExec(filepath.Join(runtimeDir, "spannercg", "node_modules", ".bin", "spannercg"), `
if [[ "${1:-}" == "--version" ]]; then echo "1.0.0"; exit 0; fi
mkdir -p .spannercg
printf '%s\n' "$*" > .spannercg/last-args.txt
`)
	writeStubExec(filepath.Join(binDir, "golangci-lint"), `echo "golangci-lint has version 2.15.0 built with go1.99.0"`)
	writeStubExec(filepath.Join(binDir, "gopls"), `echo "golang.org/x/tools/gopls v0.25.0"`)

	var outBuf, errBuf bytes.Buffer
	opts := BootOptions{
		Bundles:         []string{tar1, tar2},
		BinDir:          binDir,
		RuntimeDir:      runtimeDir,
		GraphDir:        graphDir,
		BundlesDir:      bundlesDir,
		StagingReposDir: stagingReposDir,
		Z3Dir:           z3Dir,
		Out:             &outBuf,
		ErrOut:          &errBuf,
	}

	res, err := Boot(ctx, opts)
	if err != nil {
		t.Fatalf("Boot failed: %v\nout:\n%s\nerr:\n%s", err, outBuf.String(), errBuf.String())
	}
	if res.WarmHit {
		t.Fatalf("expected cold boot on first run, got WarmHit=true")
	}
	if len(res.Repos) != 2 || res.Repos[0] != "alpha-repo" || res.Repos[1] != "gosmt-cmplt" {
		t.Fatalf("unexpected hydrated repos: %v", res.Repos)
	}
	if res.Z3Bin == "" || !isExec(filepath.Join(binDir, "z3")) {
		t.Fatalf("expected Z3 provisioned, got res.Z3Bin=%q", res.Z3Bin)
	}
	if !isFile(filepath.Join(stateRoot, "z3.env")) {
		t.Fatalf("expected z3.env written")
	}
	for _, shim := range []string{"h2go-vm", "cg-explore", "gopls-mcp"} {
		if !isExec(filepath.Join(binDir, shim)) {
			t.Fatalf("expected executable shim %s in %s", shim, binDir)
		}
	}
	// Verify merged manifest.json contains both repos with latest timestamp.
	mBytes, err := os.ReadFile(filepath.Join(bundlesDir, "manifest.json"))
	if err != nil {
		t.Fatalf("read merged manifest.json: %v", err)
	}
	if !strings.Contains(string(mBytes), `"alpha-repo"`) || !strings.Contains(string(mBytes), `"gosmt-cmplt"`) || !strings.Contains(string(mBytes), "2027-01-01T11:00:00Z") {
		t.Fatalf("unexpected merged manifest.json:\n%s", string(mBytes))
	}
	// Verify shadow graph ran spannercg index.
	if idxArgs, err := os.ReadFile(filepath.Join(graphDir, ".spannercg", "last-args.txt")); err != nil || !strings.HasPrefix(string(idxArgs), "index") {
		t.Fatalf("expected spannercg index invoked in graphDir, got err=%v args=%q", err, string(idxArgs))
	}

	// Second run with identical inputs must warm-hit cleanly.
	outBuf.Reset()
	res2, err := Boot(ctx, opts)
	if err != nil {
		t.Fatalf("second Boot failed: %v", err)
	}
	if !res2.WarmHit {
		t.Fatalf("expected WarmHit=true on second identical Boot")
	}

	// Verify structured boot events log captured cold + warm lifecycle events.
	evRaw, err := os.ReadFile(res2.EventsPath)
	if err != nil {
		t.Fatalf("read boot.events.log: %v", err)
	}
	for _, want := range []string{"event=BOOT_START", "event=BOOT_STAGE1", "event=BOOT_Z3", "event=BOOT_DONE", "event=BOOT_WARM_HIT"} {
		if !strings.Contains(string(evRaw), want) {
			t.Fatalf("boot.events.log missing %q:\n%s", want, string(evRaw))
		}
	}
}

func runGitTest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s failed: %v (%s)", strings.Join(args, " "), err, string(out))
	}
	return string(out)
}

func writeTarTestBytes(t *testing.T, tw *tar.Writer, name string, data []byte) {
	t.Helper()
	hdr := &tar.Header{
		Name:    name,
		Mode:    0o644,
		Size:    int64(len(data)),
		ModTime: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(data); err != nil {
		t.Fatal(err)
	}
}

func TestEnsureGoToolchainAutoAndPreferredGoBin(t *testing.T) {
	gotUnset := ensureGoToolchainAuto([]string{"PATH=/usr/bin"})
	if !slices.Contains(gotUnset, "GOTOOLCHAIN=auto") {
		t.Fatalf("expected GOTOOLCHAIN=auto when unset, got %v", gotUnset)
	}
	gotLocal := ensureGoToolchainAuto([]string{"PATH=/usr/bin", "GOTOOLCHAIN=local"})
	if !slices.Contains(gotLocal, "GOTOOLCHAIN=auto") {
		t.Fatalf("expected GOTOOLCHAIN=local to be upgraded to auto, got %v", gotLocal)
	}
	gotExplicit := ensureGoToolchainAuto([]string{"PATH=/usr/bin", "GOTOOLCHAIN=go1.26.0+auto"})
	if !slices.Contains(gotExplicit, "GOTOOLCHAIN=go1.26.0+auto") {
		t.Fatalf("expected explicit GOTOOLCHAIN to be preserved, got %v", gotExplicit)
	}

	tmp := t.TempDir()
	for _, ver := range []string{"go1.24.3", "go1.26.0", "go1.25.1"} {
		binDir := filepath.Join(tmp, ver, "bin")
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(binDir, "go"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	best := discoverPreferredGoBinIn(filepath.Join(tmp, "go*", "bin"))
	want := filepath.Join(tmp, "go1.26.0", "bin")
	if best != want {
		t.Fatalf("discoverPreferredGoBinIn = %q, want %q", best, want)
	}

	shimBin := filepath.Join(tmp, "h2go-bin")
	if err := os.MkdirAll(shimBin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := installBootShims(BootOptions{BinDir: shimBin, SkipGopls: true}); err != nil {
		t.Fatalf("installBootShims: %v", err)
	}
	shimRaw, err := os.ReadFile(filepath.Join(shimBin, "h2go-vm"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(shimRaw), `export GOTOOLCHAIN="auto"`) {
		t.Fatalf("expected h2go-vm shim to export GOTOOLCHAIN=auto:\n%s", string(shimRaw))
	}
}
