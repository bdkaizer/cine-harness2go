package agy

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/bdkaizer/cine-harness2go/internal/fsx"
)

// DefaultSpannerCGMaxResponseChars caps `spannercg_explore` MCP text responses
// safely below `agy` CLI's 10 KB inline tool-output truncation threshold
// (leaving headroom for `agy`'s timestamp header).
const DefaultSpannerCGMaxResponseChars = 9400

// SpannerCGOptions configures warm SpannerCG MCP server injection into each
// rollout's isolated `$HOME/.gemini/config/mcp_config.json`.
// Disabled by default to prevent time-travel answer leakage on replay suites.
type SpannerCGOptions struct {
	Enabled     bool
	Backend     string // "sqlite" (default), "omni", or "cloud"
	Endpoint    string // default "127.0.0.1:15000" when Backend == "omni"
	ProjectPath string // local SQLite graph workspace (default ~/.local/share/cine-graph-all when Backend == "sqlite")
	Bin         string // optional path to spannercg CLI; auto-detected when empty
	MaxFiles    int    // caps spannercg_explore maxFiles (default 2) so responses stay under agy's 10KB cap
	ProxyBin    string // optional path to h2go binary for `_mcp-spannercg` proxy (defaults to os.Executable())
}

type agyMCPConfig struct {
	MCPServers map[string]agyMCPServer `json:"mcpServers"`
}

type agyMCPServer struct {
	Command  string                   `json:"command"`
	Args     []string                 `json:"args"`
	Disabled bool                     `json:"disabled"`
	Env      map[string]string        `json:"env,omitempty"`
	Tools    map[string]agyMCPToolCfg `json:"tools,omitempty"`
}

type agyMCPToolCfg struct {
	Eager bool `json:"eager,omitempty"`
}

var (
	defaultFallbackGoplsPaths = []string{
		"/tmp/h2go/bin/gopls",
		"/tmp/cine-bin/gopls",
	}
	defaultFallbackSpannerCGPaths = []string{
		"/tmp/h2go/bin/spannercg",
		"/tmp/spannercg-runtime/spannercg/node_modules/.bin/spannercg",
	}
)

func isExecutableFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0
}

// ResolveSpannerCGBin locates the local `spannercg` CLI binary so MCP servers
// boot directly without `npx` network lookups.
func ResolveSpannerCGBin(explicit string) (string, error) {
	if p := strings.TrimSpace(explicit); p != "" {
		if isExecutableFile(p) {
			abs, aErr := filepath.Abs(p)
			if aErr == nil {
				return abs, nil
			}
			return p, nil
		}
		if found, err := exec.LookPath(p); err == nil && found != "" {
			return found, nil
		}
		return "", fmt.Errorf("agy: spannercg binary not found at %q", p)
	}

	if found, err := exec.LookPath("spannercg"); err == nil && found != "" {
		return found, nil
	}
	for _, cand := range defaultFallbackSpannerCGPaths {
		if isExecutableFile(cand) {
			return cand, nil
		}
	}

	if home, err := os.UserHomeDir(); err == nil && home != "" {
		matches, _ := filepath.Glob(filepath.Join(home, ".nvm", "versions", "node", "*", "bin", "spannercg"))
		slices.Sort(matches)
		for i := len(matches) - 1; i >= 0; i-- {
			if isExecutableFile(matches[i]) {
				return matches[i], nil
			}
		}
		for _, cand := range []string{
			filepath.Join(home, ".local", "bin", "spannercg"),
			filepath.Join(home, ".npm-global", "bin", "spannercg"),
		} {
			if isExecutableFile(cand) {
				return cand, nil
			}
		}
	}

	return "", fmt.Errorf("agy: spannercg CLI not found on PATH, /tmp/h2go/bin, or ~/.nvm; install with `npm i -g @google-cloud/spannercg` or set runtime.spannercg.bin")
}

// GoplsOptions configures optional local workspace-scoped `gopls mcp` server
// injection into each rollout's isolated `$HOME/.gemini/config/mcp_config.json`.
// Leak-free even on time-travel replays because `gopls mcp` only indexes the
// worker's own isolated checkout and pinned GOMODCACHE.
type GoplsOptions struct {
	Enabled  bool
	Optional bool   // when true and Bin == "", gracefully skip injection if gopls is not installed on the host
	Bin      string // optional path to gopls binary; auto-detected from PATH, /tmp/h2go/bin, or ~/go/bin/gopls
}

// CineMCPOptions configures optional worker-scoped `h2go _mcp-cine`
// injection for mainline development rollouts (never enabled on replay
// benchmarks). Role is always pinned to `worker` (read-only ledgers), and
// OverrideRepo binds that repo name to the worker's isolated workspace checkout.
type CineMCPOptions struct {
	Enabled      bool
	ReposRoot    string
	OverrideRepo string
	ProxyBin     string // optional path to h2go binary (defaults to os.Executable())
}

// ResolveGoplsBin locates the local `gopls` binary (PATH, /tmp/h2go/bin/gopls,
// ~/go/bin/gopls, ~/.local/bin/gopls, or GOPATH/bin/gopls).
func ResolveGoplsBin(explicit string) (string, error) {
	if p := strings.TrimSpace(explicit); p != "" {
		if isExecutableFile(p) {
			abs, aErr := filepath.Abs(p)
			if aErr == nil {
				return abs, nil
			}
			return p, nil
		}
		if found, err := exec.LookPath(p); err == nil && found != "" {
			return found, nil
		}
		return "", fmt.Errorf("agy: gopls binary not found at %q", p)
	}

	if found, err := exec.LookPath("gopls"); err == nil && found != "" {
		return found, nil
	}
	cands := slices.Clone(defaultFallbackGoplsPaths)
	if gp := strings.TrimSpace(os.Getenv("GOPATH")); gp != "" {
		cands = append(cands, filepath.Join(gp, "bin", "gopls"))
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cands = append(cands,
			filepath.Join(home, "go", "bin", "gopls"),
			filepath.Join(home, ".local", "bin", "gopls"),
		)
	}
	for _, cand := range cands {
		if isExecutableFile(cand) {
			return cand, nil
		}
	}
	return "", fmt.Errorf("agy: gopls binary not found on PATH, /tmp/h2go/bin, or ~/go/bin; install with `go install golang.org/x/tools/gopls@latest` or set runtime.gopls.bin")
}

// InstallSpannerCGMCP writes `<isolatedHome>/.gemini/config/mcp_config.json`
// registering the local warm `spannercg serve --mcp` stdio server with
// `spannercg_explore` marked eager. When cfg.Enabled is false, this is a no-op.
func InstallSpannerCGMCP(isolatedHome string, cfg SpannerCGOptions) error {
	return InstallRolloutMCPs(isolatedHome, cfg, GoplsOptions{}, "", "", "", false)
}

// InstallRolloutMCPs writes `<isolatedHome>/.gemini/config/mcp_config.json`
// registering any enabled rollout MCP servers (`spannercg` and/or local
// workspace-scoped `gopls mcp`). When neither is enabled, this is a no-op.
func InstallRolloutMCPs(isolatedHome string, spanner SpannerCGOptions, goplsCfg GoplsOptions, goCache, goModCache, goPath string, goProxyOff bool) error {
	return InstallRolloutMCPsWithCine(isolatedHome, "", spanner, goplsCfg, CineMCPOptions{}, goCache, goModCache, goPath, goProxyOff)
}

// InstallRolloutMCPsWithCine writes `<isolatedHome>/.gemini/config/mcp_config.json`
// registering any enabled rollout MCP servers (`spannercg`, `gopls`, and/or
// mainline worker-role `cine`). When none is enabled, this is a no-op.
func InstallRolloutMCPsWithCine(
	isolatedHome, wsDir string,
	spanner SpannerCGOptions,
	goplsCfg GoplsOptions,
	cineCfg CineMCPOptions,
	goCache, goModCache, goPath string,
	goProxyOff bool,
) error {
	if !spanner.Enabled && !goplsCfg.Enabled && !cineCfg.Enabled {
		return nil
	}
	doc := agyMCPConfig{
		MCPServers: map[string]agyMCPServer{},
	}

	if spanner.Enabled {
		srv, err := buildSpannerCGServer(isolatedHome, spanner)
		if err != nil {
			return err
		}
		doc.MCPServers["spannercg"] = srv
	}

	if goplsCfg.Enabled {
		srv, err := buildGoplsServer(goplsCfg, goCache, goModCache, goPath, goProxyOff)
		if err != nil {
			if !goplsCfg.Optional || strings.TrimSpace(goplsCfg.Bin) != "" {
				return err
			}
		} else {
			doc.MCPServers["gopls"] = srv
		}
	}

	if cineCfg.Enabled {
		srv, err := buildCineMCPServer(wsDir, cineCfg, goCache, goModCache, goPath, goProxyOff)
		if err != nil {
			return err
		}
		doc.MCPServers["cine"] = srv
	}

	if len(doc.MCPServers) == 0 {
		return nil
	}

	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("agy: marshal mcp_config.json: %w", err)
	}
	dst := filepath.Join(isolatedHome, ".gemini", "config", "mcp_config.json")
	if err := fsx.AtomicWrite(dst, append(raw, '\n'), 0o600); err != nil {
		return fmt.Errorf("agy: write %s: %w", dst, err)
	}
	return nil
}

func buildCineMCPServer(wsDir string, cfg CineMCPOptions, goCache, goModCache, goPath string, goProxyOff bool) (agyMCPServer, error) {
	bin := strings.TrimSpace(cfg.ProxyBin)
	if bin == "" {
		exe, err := os.Executable()
		if err != nil || exe == "" {
			return agyMCPServer{}, fmt.Errorf("agy: resolve h2go executable for cine-mcp: %w", err)
		}
		if resolved, rErr := filepath.EvalSymlinks(exe); rErr == nil && resolved != "" {
			exe = resolved
		}
		bin = exe
	}
	reposRoot := strings.TrimSpace(cfg.ReposRoot)
	if reposRoot == "" {
		reposRoot = "~/cine"
	}
	args := []string{"_mcp-cine", "--role", "worker", "--repos-root", reposRoot}
	if repo := strings.TrimSpace(cfg.OverrideRepo); repo != "" && strings.TrimSpace(wsDir) != "" {
		args = append(args, "--repo-override", repo+"="+wsDir)
	}
	envMap := map[string]string{"GOWORK": "off"}
	if goCache != "" {
		envMap["GOCACHE"] = goCache
	}
	if goModCache != "" {
		envMap["GOMODCACHE"] = goModCache
	}
	if goPath != "" {
		envMap["GOPATH"] = goPath
	}
	if goProxyOff {
		envMap["GOPROXY"] = "off"
	}
	if hostPath := os.Getenv("PATH"); hostPath != "" {
		envMap["PATH"] = hostPath
	}
	if sock := strings.TrimSpace(os.Getenv("CHARNESS_SUPERVISOR_SOCK")); sock != "" {
		envMap["CHARNESS_SUPERVISOR_SOCK"] = sock
	}
	return agyMCPServer{
		Command:  bin,
		Args:     args,
		Disabled: false,
		Env:      envMap,
		Tools: map[string]agyMCPToolCfg{
			"ci.run":               {Eager: true},
			"workspace.diff_audit": {Eager: true},
			"preflight.impact":     {Eager: true},
			"domain.vocab":         {Eager: true},
		},
	}, nil
}

func buildGoplsServer(cfg GoplsOptions, goCache, goModCache, goPath string, goProxyOff bool) (agyMCPServer, error) {
	bin, err := ResolveGoplsBin(cfg.Bin)
	if err != nil {
		return agyMCPServer{}, err
	}
	envMap := map[string]string{
		"GOWORK": "off",
	}
	if goCache != "" {
		envMap["GOCACHE"] = goCache
	}
	if goModCache != "" {
		envMap["GOMODCACHE"] = goModCache
	}
	if goPath != "" {
		envMap["GOPATH"] = goPath
	}
	if goProxyOff {
		envMap["GOPROXY"] = "off"
	}
	// Ensure `gopls` can always invoke `go` and `gofmt` inside isolated rollouts.
	pathDirs := []string{filepath.Dir(bin)}
	if goBin, err := exec.LookPath("go"); err == nil && goBin != "" {
		if resolved, rErr := filepath.EvalSymlinks(goBin); rErr == nil {
			pathDirs = append(pathDirs, filepath.Dir(resolved))
		}
		pathDirs = append(pathDirs, filepath.Dir(goBin))
	} else {
		pathDirs = append(pathDirs, "/usr/local/go/bin")
	}
	hostPath := os.Getenv("PATH")
	if hostPath == "" {
		hostPath = "/usr/local/bin:/usr/bin:/bin"
	}
	for _, d := range pathDirs {
		if d != "" && !strings.Contains(hostPath, d) {
			hostPath = d + string(os.PathListSeparator) + hostPath
		}
	}
	envMap["PATH"] = hostPath

	return agyMCPServer{
		Command:  bin,
		Args:     []string{"mcp"},
		Disabled: false,
		Env:      envMap,
		// Mark only the 3 highest-signal read/check tools eager so the rest
		// stay lazy and don't bloat worker tool context.
		Tools: map[string]agyMCPToolCfg{
			"go_package_api":       {Eager: true},
			"go_diagnostics":       {Eager: true},
			"go_symbol_references": {Eager: true},
		},
	}, nil
}

func buildSpannerCGServer(isolatedHome string, cfg SpannerCGOptions) (agyMCPServer, error) {
	bin, err := ResolveSpannerCGBin(cfg.Bin)
	if err != nil {
		return agyMCPServer{}, err
	}
	backend := strings.ToLower(strings.TrimSpace(cfg.Backend))
	if backend == "" {
		backend = "sqlite"
	}

	envMap := map[string]string{}
	projectPath := strings.TrimSpace(cfg.ProjectPath)
	if backend == "sqlite" {
		if projectPath == "" {
			if home, hErr := os.UserHomeDir(); hErr == nil && home != "" {
				projectPath = filepath.Join(home, ".local", "share", "cine-graph-all")
			}
		}
		if projectPath == "" {
			return agyMCPServer{}, fmt.Errorf("agy: spannercg sqlite backend requires project_path")
		}
		if _, stErr := os.Stat(filepath.Join(projectPath, ".spannercg")); stErr != nil {
			return agyMCPServer{}, fmt.Errorf("agy: spannercg sqlite index not found at %s/.spannercg (run cine-graph-sync first): %w", projectPath, stErr)
		}
		// Point XDG_CONFIG_HOME to the isolated home so spannercg never reads
		// a host-level Omni/Cloud config.json when running in pure SQLite mode.
		envMap["XDG_CONFIG_HOME"] = filepath.Join(isolatedHome, ".config")
	} else {
		endpoint := strings.TrimSpace(cfg.Endpoint)
		if endpoint == "" && backend == "omni" {
			endpoint = "127.0.0.1:15000"
		}
		envMap["SPANNERCG_SPANNER_BACKEND"] = backend
		if endpoint != "" {
			envMap["SPANNERCG_SPANNER_ENDPOINT"] = endpoint
		}
	}
	// Prepend the bin's directory to PATH so `#!/usr/bin/env node` inside
	// nvm-installed spannercg always resolves the matching Node 22+ runtime.
	binDir := filepath.Dir(bin)
	hostPath := os.Getenv("PATH")
	if hostPath == "" {
		envMap["PATH"] = binDir + ":/usr/local/bin:/usr/bin:/bin"
	} else if !strings.Contains(hostPath, binDir) {
		envMap["PATH"] = binDir + string(os.PathListSeparator) + hostPath
	} else {
		envMap["PATH"] = hostPath
	}

	cmdBin := bin
	cmdArgs := []string{"serve", "--mcp", "--no-watch"}
	if backend == "sqlite" && projectPath != "" {
		cmdArgs = append(cmdArgs, "-p", projectPath)
	}
	maxFiles := cfg.MaxFiles
	if maxFiles > 0 || backend == "sqlite" {
		proxyBin := strings.TrimSpace(cfg.ProxyBin)
		if proxyBin == "" {
			if exe, eErr := os.Executable(); eErr == nil && exe != "" {
				proxyBin = exe
			}
		}
		if proxyBin != "" {
			cmdBin = proxyBin
			cmdArgs = []string{"_mcp-spannercg", strconv.Itoa(maxFiles), bin}
			if backend == "sqlite" && projectPath != "" {
				cmdArgs = append(cmdArgs, projectPath)
			}
		}
	}

	return agyMCPServer{
		Command:  cmdBin,
		Args:     cmdArgs,
		Disabled: false,
		Env:      envMap,
		Tools: map[string]agyMCPToolCfg{
			"spannercg_explore": {Eager: true},
		},
	}, nil
}

// SeedWorkspaceSpannerCG ensures wsDir has a `spannercg.json` pointing at the
// workspace's `<owner>/<repo>` (inferred from `go.mod` `module github.com/...`
// when absent) and hides any newly created file via `.git/info/exclude` so it
// never appears in `git status` or harvested patches.
func SeedWorkspaceSpannerCG(wsDir string, cfg SpannerCGOptions) error {
	backend := strings.ToLower(strings.TrimSpace(cfg.Backend))
	if !cfg.Enabled || strings.TrimSpace(wsDir) == "" || backend == "" || backend == "sqlite" {
		return nil
	}
	cfgPath := filepath.Join(wsDir, "spannercg.json")
	if _, err := os.Stat(cfgPath); err == nil {
		return nil // already committed in repo
	}
	repoID := inferRepoIDFromGoMod(filepath.Join(wsDir, "go.mod"))
	if repoID == "" {
		return nil
	}
	raw, err := json.MarshalIndent(map[string]string{"repoId": repoID}, "", "  ")
	if err != nil {
		return err
	}
	if err := fsx.AtomicWrite(cfgPath, append(raw, '\n'), 0o644); err != nil {
		return fmt.Errorf("agy: seed %s: %w", cfgPath, err)
	}
	return HideHarnessOverlay(wsDir, []string{"spannercg.json"})
}

func inferRepoIDFromGoMod(goModPath string) string {
	raw, err := os.ReadFile(goModPath)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		ln := strings.TrimSpace(line)
		if !strings.HasPrefix(ln, "module ") {
			continue
		}
		modPath := strings.Trim(strings.TrimSpace(strings.TrimPrefix(ln, "module ")), `"`)
		parts := strings.Split(modPath, "/")
		if len(parts) >= 3 && strings.Contains(parts[0], ".") {
			return parts[1] + "/" + parts[2]
		}
		return ""
	}
	return ""
}

// ClampSpannerCGExploreRequest rewrites a single JSON-RPC request line so any
// `tools/call` targeting `spannercg_explore` has `arguments.maxFiles` bounded
// to [1, maxFiles] (keeping responses under agy CLI's 10 KB inline tool cap).
// When sqliteProjectPath is non-empty, it also strips any remote `repo` field
// and pins `projectPath` to sqliteProjectPath so queries always hit the local
// unified SQLite graph cleanly. Non-matching lines are returned unchanged.
func ClampSpannerCGExploreRequest(line []byte, maxFiles int, sqliteProjectPath string) []byte {
	if (maxFiles <= 0 && sqliteProjectPath == "") || !bytes.Contains(line, []byte("spannercg_explore")) {
		return line
	}
	var msg map[string]any
	if err := json.Unmarshal(line, &msg); err != nil {
		return line
	}
	if m, _ := msg["method"].(string); m != "tools/call" {
		return line
	}
	params, ok := msg["params"].(map[string]any)
	if !ok {
		return line
	}
	if name, _ := params["name"].(string); name != "spannercg_explore" {
		return line
	}
	args, ok := params["arguments"].(map[string]any)
	if !ok || args == nil {
		args = map[string]any{}
		params["arguments"] = args
	}
	if maxFiles > 0 {
		cur, hasCur := args["maxFiles"].(float64)
		if !hasCur || math.IsNaN(cur) || math.IsInf(cur, 0) || cur <= 0 || cur > float64(maxFiles) {
			args["maxFiles"] = maxFiles
		}
	}
	if sqliteProjectPath != "" {
		delete(args, "repo")
		args["projectPath"] = sqliteProjectPath
	}
	out, err := json.Marshal(msg)
	if err != nil {
		return line
	}
	return out
}

// TrimSpannerCGResponse caps oversized JSON-RPC MCP tool text payloads to
// maxChars so `agy` CLI never middle-truncates the response. Boilerplate
// banners are stripped first; if still over budget, the text is cleanly cut at
// a line boundary with any open Markdown code fence closed.
func TrimSpannerCGResponse(line []byte, maxChars int) []byte {
	if maxChars <= 0 || len(line) <= maxChars {
		return line
	}
	var msg map[string]any
	if err := json.Unmarshal(line, &msg); err != nil {
		return line
	}
	res, ok := msg["result"].(map[string]any)
	if !ok {
		return line
	}
	content, ok := res["content"].([]any)
	if !ok || len(content) == 0 {
		return line
	}
	changed := false
	remaining := maxChars
	for _, rawItem := range content {
		item, ok := rawItem.(map[string]any)
		if !ok {
			continue
		}
		if typ, _ := item["type"].(string); typ != "text" {
			continue
		}
		text, _ := item["text"].(string)
		if remaining <= 0 {
			if text != "" {
				item["text"] = ""
				changed = true
			}
			continue
		}
		if len(text) <= remaining {
			remaining -= len(text)
			continue
		}
		trimmed := trimExploreText(text, remaining)
		if trimmed != text {
			item["text"] = trimmed
			changed = true
		}
		remaining -= len(trimmed)
	}
	if !changed {
		return line
	}
	out, err := json.Marshal(msg)
	if err != nil {
		return line
	}
	return out
}

func trimExploreText(text string, maxChars int) string {
	// 1. Strip verbose SpannerCG boilerplate paragraphs before cutting code.
	lines := strings.Split(text, "\n")
	filtered := make([]string, 0, len(lines))
	for _, ln := range lines {
		if strings.HasPrefix(ln, "> The code below is the **verbatim source**") ||
			strings.HasPrefix(ln, "> Some file sections were trimmed for size.") ||
			strings.HasPrefix(ln, "... (output truncated to budget;") {
			continue
		}
		filtered = append(filtered, ln)
	}
	cleaned := strings.Join(filtered, "\n")
	if len(cleaned) <= maxChars {
		return cleaned
	}

	const footer = "\n> [trimmed to fit 10 KB inline cap; re-query with narrower symbol names if needed]"
	budget := maxChars - len(footer) - 8
	if budget < 0 {
		budget = max(maxChars, 0)
		cutLen := min(budget, len(cleaned))
		for cutLen > 0 && cutLen < len(cleaned) && !utf8.RuneStart(cleaned[cutLen]) {
			cutLen--
		}
		return cleaned[:cutLen]
	}
	cutLen := min(budget, len(cleaned))
	for cutLen > 0 && cutLen < len(cleaned) && !utf8.RuneStart(cleaned[cutLen]) {
		cutLen--
	}
	cut := cleaned[:cutLen]
	if nl := strings.LastIndexByte(cut, '\n'); nl > budget/2 {
		cut = cut[:nl]
	}
	if strings.Count(cut, "```")%2 == 1 {
		cut += "\n```"
	}
	return cut + footer
}

// RunSpannerCGMCPProxy runs `spannercgBin serve --mcp --no-watch` (plus `-p sqliteProjectPath`
// when running in local SQLite mode) as a child stdio MCP server, transparently
// clamping `spannercg_explore` `maxFiles` and trimming oversized text responses
// below `agy`'s 10 KB inline cap.
func RunSpannerCGMCPProxy(maxFiles int, spannercgBin, sqliteProjectPath string, stdin io.Reader, stdout, stderr io.Writer) int {
	args := []string{"serve", "--mcp", "--no-watch"}
	if strings.TrimSpace(sqliteProjectPath) != "" {
		args = append(args, "-p", strings.TrimSpace(sqliteProjectPath))
	}
	cmd := exec.Command(spannercgBin, args...)
	cmd.Stderr = stderr
	if strings.TrimSpace(sqliteProjectPath) != "" {
		// Strip any remote SPANNERCG_SPANNER_* env vars so child stays pure SQLite.
		filtered := make([]string, 0, len(os.Environ()))
		for _, kv := range os.Environ() {
			k, _, _ := strings.Cut(kv, "=")
			if strings.HasPrefix(k, "SPANNERCG_SPANNER_") || strings.HasPrefix(k, "SPANNERCG_REGISTRY_") {
				continue
			}
			filtered = append(filtered, kv)
		}
		cmd.Env = filtered
	}
	childIn, err := cmd.StdinPipe()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "h2go _mcp-spannercg: stdin pipe: %v\n", err)
		return 1
	}
	childOut, err := cmd.StdoutPipe()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "h2go _mcp-spannercg: stdout pipe: %v\n", err)
		return 1
	}
	if err := cmd.Start(); err != nil {
		_, _ = fmt.Fprintf(stderr, "h2go _mcp-spannercg: start %s: %v\n", spannercgBin, err)
		return 1
	}

	var (
		wg         sync.WaitGroup
		outScanErr error
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		outSc := bufio.NewScanner(childOut)
		outSc.Buffer(make([]byte, 64*1024), 16*1024*1024)
		for outSc.Scan() {
			trimmed := TrimSpannerCGResponse(outSc.Bytes(), DefaultSpannerCGMaxResponseChars)
			if _, wErr := stdout.Write(append(trimmed, '\n')); wErr != nil {
				break
			}
		}
		if sErr := outSc.Err(); sErr != nil {
			outScanErr = sErr
			_, _ = fmt.Fprintf(stderr, "h2go _mcp-spannercg: read child stdout: %v\n", sErr)
		}
	}()

	sc := bufio.NewScanner(stdin)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for sc.Scan() {
		rewritten := ClampSpannerCGExploreRequest(sc.Bytes(), maxFiles, strings.TrimSpace(sqliteProjectPath))
		if _, wErr := childIn.Write(append(rewritten, '\n')); wErr != nil {
			break
		}
	}
	inScanErr := sc.Err()
	if inScanErr != nil {
		_, _ = fmt.Fprintf(stderr, "h2go _mcp-spannercg: read stdin: %v\n", inScanErr)
	}
	_ = childIn.Close()
	wg.Wait()
	if wErr := cmd.Wait(); wErr != nil {
		var exitErr *exec.ExitError
		if errors.As(wErr, &exitErr) {
			return exitErr.ExitCode()
		}
		return 1
	}
	if outScanErr != nil || inScanErr != nil {
		return 1
	}
	return 0
}
