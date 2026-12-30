package agy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallSpannerCGMCPDisabledNoOp(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	if err := InstallSpannerCGMCP(home, SpannerCGOptions{Enabled: false}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".gemini", "config", "mcp_config.json")); !os.IsNotExist(err) {
		t.Fatalf("expected no mcp_config.json when disabled, got err=%v", err)
	}
}

func TestInstallSpannerCGMCPWritesWarmStdioConfig(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	fakeBin := filepath.Join(tmp, "bin", "spannercg")
	if err := os.MkdirAll(filepath.Dir(fakeBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	home := filepath.Join(tmp, "home")
	err := InstallSpannerCGMCP(home, SpannerCGOptions{
		Enabled:  true,
		Backend:  "omni",
		Endpoint: "127.0.0.1:15000",
		Bin:      fakeBin,
	})
	if err != nil {
		t.Fatalf("InstallSpannerCGMCP: %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(home, ".gemini", "config", "mcp_config.json"))
	if err != nil {
		t.Fatalf("read mcp_config.json: %v", err)
	}
	var got agyMCPConfig
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal mcp_config.json: %v", err)
	}
	srv, ok := got.MCPServers["spannercg"]
	if !ok {
		t.Fatalf("missing spannercg server entry: %+v", got)
	}
	if srv.Command != fakeBin || len(srv.Args) != 3 || srv.Args[0] != "serve" || srv.Args[1] != "--mcp" || srv.Args[2] != "--no-watch" {
		t.Fatalf("unexpected command/args: %+v", srv)
	}
	if srv.Disabled {
		t.Fatalf("expected disabled=false")
	}
	if srv.Env["SPANNERCG_SPANNER_BACKEND"] != "omni" || srv.Env["SPANNERCG_SPANNER_ENDPOINT"] != "127.0.0.1:15000" {
		t.Fatalf("unexpected spannercg env: %+v", srv.Env)
	}
	if !strings.Contains(srv.Env["PATH"], filepath.Dir(fakeBin)) {
		t.Fatalf("expected PATH to contain bin dir %q, got %q", filepath.Dir(fakeBin), srv.Env["PATH"])
	}
	if !srv.Tools["spannercg_explore"].Eager {
		t.Fatalf("expected spannercg_explore eager=true")
	}
}

func TestInstallSpannerCGMCPSQLiteMode(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	fakeBin := filepath.Join(tmp, "bin", "spannercg")
	if err := os.MkdirAll(filepath.Dir(fakeBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	fakeProxy := filepath.Join(tmp, "bin", "h2go")
	if err := os.WriteFile(fakeProxy, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	graphDir := filepath.Join(tmp, "cine-graph-all")
	// Missing .spannercg should fail clearly.
	if err := InstallSpannerCGMCP(filepath.Join(tmp, "home-missing"), SpannerCGOptions{
		Enabled:     true,
		Backend:     "sqlite",
		ProjectPath: graphDir,
		Bin:         fakeBin,
		ProxyBin:    fakeProxy,
		MaxFiles:    2,
	}); err == nil || !strings.Contains(err.Error(), "cine-graph-sync") {
		t.Fatalf("expected missing index error mentioning cine-graph-sync, got %v", err)
	}

	if err := os.MkdirAll(filepath.Join(graphDir, ".spannercg"), 0o755); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(tmp, "home")
	err := InstallSpannerCGMCP(home, SpannerCGOptions{
		Enabled:     true,
		Backend:     "sqlite",
		ProjectPath: graphDir,
		Bin:         fakeBin,
		ProxyBin:    fakeProxy,
		MaxFiles:    2,
	})
	if err != nil {
		t.Fatalf("InstallSpannerCGMCP sqlite: %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(home, ".gemini", "config", "mcp_config.json"))
	if err != nil {
		t.Fatalf("read mcp_config.json: %v", err)
	}
	var got agyMCPConfig
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal mcp_config.json: %v", err)
	}
	srv := got.MCPServers["spannercg"]
	if srv.Command != fakeProxy {
		t.Fatalf("expected proxy command %q, got %q", fakeProxy, srv.Command)
	}
	wantArgs := []string{"_mcp-spannercg", "2", fakeBin, graphDir}
	if len(srv.Args) != len(wantArgs) {
		t.Fatalf("unexpected args: got %v, want %v", srv.Args, wantArgs)
	}
	for i := range wantArgs {
		if srv.Args[i] != wantArgs[i] {
			t.Fatalf("arg[%d]: got %q, want %q", i, srv.Args[i], wantArgs[i])
		}
	}
	if srv.Env["XDG_CONFIG_HOME"] != filepath.Join(home, ".config") {
		t.Fatalf("expected isolated XDG_CONFIG_HOME, got %q", srv.Env["XDG_CONFIG_HOME"])
	}
	if _, hasOmni := srv.Env["SPANNERCG_SPANNER_BACKEND"]; hasOmni {
		t.Fatalf("did not expect SPANNERCG_SPANNER_BACKEND in sqlite mode: %+v", srv.Env)
	}
	if !srv.Tools["spannercg_explore"].Eager {
		t.Fatalf("expected spannercg_explore eager=true")
	}
}

func TestSeedWorkspaceSpannerCGFromGoModAndExclude(t *testing.T) {
	t.Parallel()

	ws := t.TempDir()
	if err := os.MkdirAll(filepath.Join(ws, ".git", "info"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "go.mod"), []byte("module github.com/bdkaizer/cine-fx\n\ngo 1.27.3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SeedWorkspaceSpannerCG(ws, SpannerCGOptions{Enabled: true, Backend: "omni"}); err != nil {
		t.Fatalf("SeedWorkspaceSpannerCG: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(ws, "spannercg.json"))
	if err != nil {
		t.Fatalf("read seeded spannercg.json: %v", err)
	}
	if !strings.Contains(string(raw), `"repoId": "bdkaizer/cine-fx"`) {
		t.Fatalf("unexpected spannercg.json: %s", string(raw))
	}
	excl, err := os.ReadFile(filepath.Join(ws, ".git", "info", "exclude"))
	if err != nil {
		t.Fatalf("read .git/info/exclude: %v", err)
	}
	if !strings.Contains(string(excl), "spannercg.json") {
		t.Fatalf("expected spannercg.json in .git/info/exclude, got %q", string(excl))
	}

	// SQLite mode must be a no-op (leaves workspace untouched).
	wsSQLite := t.TempDir()
	if err := os.WriteFile(filepath.Join(wsSQLite, "go.mod"), []byte("module github.com/bdkaizer/cine-fx\n\ngo 1.27.3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SeedWorkspaceSpannerCG(wsSQLite, SpannerCGOptions{Enabled: true, Backend: "sqlite"}); err != nil {
		t.Fatalf("SeedWorkspaceSpannerCG sqlite: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wsSQLite, "spannercg.json")); !os.IsNotExist(err) {
		t.Fatalf("expected no spannercg.json in sqlite mode, got err=%v", err)
	}
}

func TestClampSpannerCGExploreRequest(t *testing.T) {
	t.Parallel()

	// 1. Omitted maxFiles gets defaulted to 2.
	in1 := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"spannercg_explore","arguments":{"query":"Foo"}}}`
	out1 := ClampSpannerCGExploreRequest([]byte(in1), 2, "")
	if !strings.Contains(string(out1), `"maxFiles":2`) {
		t.Fatalf("expected maxFiles:2, got %s", string(out1))
	}

	// 2. Oversized maxFiles gets clamped to 2.
	in2 := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"spannercg_explore","arguments":{"query":"Foo","maxFiles":12}}}`
	out2 := ClampSpannerCGExploreRequest([]byte(in2), 2, "")
	if !strings.Contains(string(out2), `"maxFiles":2`) {
		t.Fatalf("expected clamped maxFiles:2, got %s", string(out2))
	}

	// 3. Smaller maxFiles (1) is preserved.
	in3 := `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"spannercg_explore","arguments":{"query":"Foo","maxFiles":1}}}`
	out3 := ClampSpannerCGExploreRequest([]byte(in3), 2, "")
	if !strings.Contains(string(out3), `"maxFiles":1`) {
		t.Fatalf("expected preserved maxFiles:1, got %s", string(out3))
	}

	// 4. Other tools pass through untouched.
	in4 := `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"spannercg_list_repos","arguments":{}}}`
	out4 := ClampSpannerCGExploreRequest([]byte(in4), 2, "")
	if string(out4) != in4 {
		t.Fatalf("expected passthrough, got %s", string(out4))
	}

	// 5. SQLite mode pins projectPath and strips remote repo argument.
	in5 := `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"spannercg_explore","arguments":{"query":"StageSpot","repo":"cine-domain","maxFiles":8}}}`
	out5 := ClampSpannerCGExploreRequest([]byte(in5), 2, "/tmp/cine-graph-all")
	if strings.Contains(string(out5), `"repo"`) {
		t.Fatalf("expected repo stripped in sqlite mode, got %s", string(out5))
	}
	if !strings.Contains(string(out5), `"projectPath":"/tmp/cine-graph-all"`) {
		t.Fatalf("expected pinned projectPath, got %s", string(out5))
	}
	if !strings.Contains(string(out5), `"maxFiles":2`) {
		t.Fatalf("expected maxFiles:2, got %s", string(out5))
	}
}

func TestTrimSpannerCGResponseClosesFenceAndStaysUnderCap(t *testing.T) {
	t.Parallel()

	var body strings.Builder
	body.WriteString("**Exploration: Foo**\n\n")
	body.WriteString("> The code below is the **verbatim source** of these files.\n\n")
	body.WriteString("```go\n")
	for range 300 {
		body.WriteString("100\tfunc exampleSymbol(x int) int { return x + 1 }\n")
	}
	body.WriteString("```\n")

	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"result": map[string]any{
			"content": []map[string]any{
				{"type": "text", "text": body.String()},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	const capChars = 4000
	out := TrimSpannerCGResponse(payload, capChars)
	var decoded struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out, &decoded); err != nil {
		t.Fatalf("unmarshal trimmed response: %v", err)
	}
	got := decoded.Result.Content[0].Text
	if len(got) > capChars {
		t.Fatalf("expected trimmed text <= %d chars, got %d", capChars, len(got))
	}
	if strings.Contains(got, "The code below is the **verbatim source**") {
		t.Fatalf("expected boilerplate banner stripped")
	}
	if strings.Count(got, "```")%2 != 0 {
		t.Fatalf("expected balanced code fences after trimming")
	}
	if !strings.Contains(got, "trimmed to fit 10 KB inline cap") {
		t.Fatalf("expected trim footer, got tail: %q", got[max(0, len(got)-120):])
	}
}

func TestInstallRolloutMCPsGoplsAndSpannerCG(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	fakeGopls := filepath.Join(tmp, "gopls")
	fakeSpanner := filepath.Join(tmp, "spannercg")
	graphDir := filepath.Join(tmp, "graph")
	if err := os.MkdirAll(filepath.Join(graphDir, ".spannercg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fakeGopls, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fakeSpanner, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	err := InstallRolloutMCPs(
		home,
		SpannerCGOptions{Enabled: true, Backend: "sqlite", ProjectPath: graphDir, Bin: fakeSpanner, ProxyBin: fakeSpanner, MaxFiles: 2},
		GoplsOptions{Enabled: true, Bin: fakeGopls},
		"/tmp/gocache", "/tmp/gomodcache", "/tmp/gopath", true,
	)
	if err != nil {
		t.Fatalf("InstallRolloutMCPs: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(home, ".gemini", "config", "mcp_config.json"))
	if err != nil {
		t.Fatalf("read mcp_config.json: %v", err)
	}
	var got agyMCPConfig
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal mcp_config.json: %v", err)
	}
	if _, ok := got.MCPServers["spannercg"]; !ok {
		t.Fatalf("missing spannercg server in merged config")
	}
	gsrv, ok := got.MCPServers["gopls"]
	if !ok {
		t.Fatalf("missing gopls server in merged config")
	}
	if gsrv.Command != fakeGopls || len(gsrv.Args) != 1 || gsrv.Args[0] != "mcp" {
		t.Fatalf("unexpected gopls server command/args: %+v", gsrv)
	}
	if gsrv.Env["GOWORK"] != "off" || gsrv.Env["GOPROXY"] != "off" || gsrv.Env["GOMODCACHE"] != "/tmp/gomodcache" {
		t.Fatalf("unexpected gopls env: %+v", gsrv.Env)
	}
	if !gsrv.Tools["go_package_api"].Eager || !gsrv.Tools["go_diagnostics"].Eager || !gsrv.Tools["go_symbol_references"].Eager {
		t.Fatalf("expected 3 eager gopls tools, got %+v", gsrv.Tools)
	}
}

func TestInstallRolloutMCPsWithCinePinsWorkerRoleAndWorkspaceOverride(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	fakeProxy := filepath.Join(tmp, "h2go")
	if err := os.WriteFile(fakeProxy, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(tmp, "home")
	wsDir := filepath.Join(tmp, "ws")
	err := InstallRolloutMCPsWithCine(
		home,
		wsDir,
		SpannerCGOptions{},
		GoplsOptions{},
		CineMCPOptions{
			Enabled:      true,
			ReposRoot:    "/repos",
			OverrideRepo: "cine-tools",
			ProxyBin:     fakeProxy,
		},
		"/tmp/gocache",
		"/tmp/gomod",
		"/tmp/gopath",
		true,
	)
	if err != nil {
		t.Fatalf("InstallRolloutMCPsWithCine: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(home, ".gemini", "config", "mcp_config.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got agyMCPConfig
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	srv, ok := got.MCPServers["cine"]
	if !ok {
		t.Fatalf("missing cine MCP server: %+v", got)
	}
	wantArgs := "_mcp-cine --role worker --repos-root /repos --repo-override cine-tools=" + wsDir
	if srv.Command != fakeProxy || strings.Join(srv.Args, " ") != wantArgs {
		t.Fatalf("unexpected cine MCP command/args: cmd=%s args=%v", srv.Command, srv.Args)
	}
	if srv.Env["GOPROXY"] != "off" || srv.Env["GOWORK"] != "off" {
		t.Fatalf("unexpected cine MCP env: %+v", srv.Env)
	}
}

func TestResolveGoplsBinExplicitAndFallbackPaths(t *testing.T) {
	tmp := t.TempDir()
	explicitBin := filepath.Join(tmp, "custom-gopls")
	if err := os.WriteFile(explicitBin, []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Non-executable file must be rejected.
	if _, err := ResolveGoplsBin(explicitBin); err == nil {
		t.Fatalf("expected error for non-executable explicit gopls path")
	}
	if err := os.Chmod(explicitBin, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveGoplsBin(explicitBin)
	if err != nil || got != explicitBin {
		t.Fatalf("ResolveGoplsBin(explicit) = (%q, %v), want %q", got, err, explicitBin)
	}

	if _, err := ResolveGoplsBin(filepath.Join(tmp, "missing-gopls")); err == nil {
		t.Fatalf("expected error for missing explicit gopls path")
	}

	// Deterministic fallback test isolating defaultFallbackGoplsPaths.
	origFallback := defaultFallbackGoplsPaths
	fakeTmpH2go := filepath.Join(tmp, "tmp-h2go-bin", "gopls")
	defaultFallbackGoplsPaths = []string{fakeTmpH2go}
	t.Cleanup(func() { defaultFallbackGoplsPaths = origFallback })

	fakeHome := filepath.Join(tmp, "home")
	fakeGoPath := filepath.Join(tmp, "gopath")
	t.Setenv("PATH", filepath.Join(tmp, "empty-bin"))
	t.Setenv("HOME", fakeHome)
	t.Setenv("GOPATH", fakeGoPath)

	// Optional=true gracefully skips missing gopls without writing mcp_config.json.
	optHome := filepath.Join(tmp, "opt-home")
	if err := InstallRolloutMCPs(optHome, SpannerCGOptions{}, GoplsOptions{Enabled: true, Optional: true}, "", "", "", false); err != nil {
		t.Fatalf("InstallRolloutMCPs(Optional:true, missing gopls) unexpected error: %v", err)
	}
	if _, err := os.Stat(filepath.Join(optHome, ".gemini", "config", "mcp_config.json")); !os.IsNotExist(err) {
		t.Fatalf("expected no mcp_config.json when optional gopls is missing, got %v", err)
	}
	// Optional=false still fails closed when gopls is missing.
	if err := InstallRolloutMCPs(optHome, SpannerCGOptions{}, GoplsOptions{Enabled: true, Optional: false}, "", "", "", false); err == nil {
		t.Fatalf("expected error when non-optional gopls is missing")
	}

	// Populate GOPATH/bin/gopls -> resolves via GOPATH fallback.
	gopathGopls := filepath.Join(fakeGoPath, "bin", "gopls")
	if err := os.MkdirAll(filepath.Dir(gopathGopls), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gopathGopls, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	resolved, err := ResolveGoplsBin("")
	if err != nil || resolved != gopathGopls {
		t.Fatalf("ResolveGoplsBin GOPATH fallback = (%q, %v), want %q", resolved, err, gopathGopls)
	}

	// Populate /tmp/h2go/bin/gopls -> takes precedence over GOPATH/bin/gopls.
	if err := os.MkdirAll(filepath.Dir(fakeTmpH2go), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fakeTmpH2go, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	resolvedTmp, err := ResolveGoplsBin("")
	if err != nil || resolvedTmp != fakeTmpH2go {
		t.Fatalf("ResolveGoplsBin /tmp/h2go/bin fallback = (%q, %v), want %q", resolvedTmp, err, fakeTmpH2go)
	}
}
