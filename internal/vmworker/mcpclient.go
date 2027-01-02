package vmworker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	defaultCGExploreTimeout = 30 * time.Second
	defaultGoplsMCPTimeout  = 60 * time.Second
	mcpStderrTailCap        = 4096
)

type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
	cap int
}

func newTailBuffer(limit int) *tailBuffer {
	return &tailBuffer{cap: limit}
}

func (tb *tailBuffer) Write(p []byte) (int, error) {
	tb.mu.Lock()
	defer tb.mu.Unlock()
	tb.buf = append(tb.buf, p...)
	if len(tb.buf) > tb.cap {
		tb.buf = append([]byte(nil), tb.buf[len(tb.buf)-tb.cap:]...)
	}
	return len(p), nil
}

func (tb *tailBuffer) String() string {
	tb.mu.Lock()
	defer tb.mu.Unlock()
	return string(tb.buf)
}

type mcpRPCMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  any             `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   json.RawMessage `json:"error,omitempty"`
}

type mcpStdioSession struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	reader *bufio.Reader
	stderr *tailBuffer
	cancel context.CancelFunc
	ctx    context.Context
}

func startMCPSession(parent context.Context, timeout time.Duration, dir, bin string, binArgs, env []string) (*mcpStdioSession, error) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	cmd := exec.CommandContext(ctx, bin, binArgs...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		cancel()
		return nil, fmt.Errorf("stdout pipe: %w", err)
	}
	stderrTail := newTailBuffer(mcpStderrTailCap)
	cmd.Stderr = stderrTail

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		cancel()
		return nil, fmt.Errorf("start %s: %w", bin, err)
	}

	return &mcpStdioSession{
		cmd:    cmd,
		stdin:  stdin,
		reader: bufio.NewReaderSize(stdout, 64*1024),
		stderr: stderrTail,
		cancel: cancel,
		ctx:    ctx,
	}, nil
}

func (s *mcpStdioSession) send(msg mcpRPCMessage) error {
	raw, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	_, err = s.stdin.Write(raw)
	return err
}

func (s *mcpStdioSession) recvID(wantID int) (mcpRPCMessage, error) {
	type readResult struct {
		msg mcpRPCMessage
		err error
	}
	ch := make(chan readResult, 1)
	go func() {
		for {
			line, err := s.reader.ReadBytes('\n')
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 {
				var msg mcpRPCMessage
				if json.Unmarshal(trimmed, &msg) == nil && matchesRPCID(msg.ID, wantID) {
					ch <- readResult{msg: msg}
					return
				}
			}
			if err != nil {
				ch <- readResult{err: err}
				return
			}
		}
	}()

	select {
	case <-s.ctx.Done():
		s.killGroup()
		return mcpRPCMessage{}, s.ctx.Err()
	case res := <-ch:
		return res.msg, res.err
	}
}

func matchesRPCID(raw any, want int) bool {
	switch v := raw.(type) {
	case float64:
		return int(v) == want
	case int:
		return v == want
	case json.Number:
		n, err := v.Int64()
		return err == nil && int(n) == want
	default:
		return false
	}
}

func (s *mcpStdioSession) killGroup() {
	if s.cmd != nil && s.cmd.Process != nil {
		_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGKILL)
	}
}

func (s *mcpStdioSession) Close() {
	if s.stdin != nil {
		_ = s.stdin.Close()
	}
	if s.cmd != nil && s.cmd.Process != nil {
		done := make(chan struct{}, 1)
		go func() {
			_ = s.cmd.Wait()
			close(done)
		}()
		_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			s.killGroup()
			select {
			case <-done:
			case <-time.After(1 * time.Second):
			}
		}
	}
	if s.cancel != nil {
		s.cancel()
	}
}

// RunCGExplore implements pure-Go `h2go vm cg-explore <dir> <query> [--raw]`
// (replaces the legacy embedded Node.js `cg-explore` script).
func RunCGExplore(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return runCGExploreWithTimeout(ctx, args, defaultCGExploreTimeout, stdout, stderr)
}

func runCGExploreWithTimeout(ctx context.Context, args []string, timeout time.Duration, stdout, stderr io.Writer) int {
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		_, _ = fmt.Fprintln(stdout, "Usage: cg-explore <repo-or-workspace-dir> <query> [--raw]")
		return 0
	}

	rawMode := false
	pos := make([]string, 0, len(args))
	for _, a := range args {
		if a == "--raw" && len(pos) >= 2 {
			rawMode = true
			continue
		}
		if a == "--raw" && len(pos) == 0 && len(args) >= 3 {
			rawMode = true
			continue
		}
		pos = append(pos, a)
	}
	if len(pos) < 2 {
		_, _ = fmt.Fprintln(stderr, "Usage: cg-explore <repo-or-workspace-dir> <query> [--raw]")
		return 2
	}

	targetDir, err := filepath.Abs(pos[0])
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "cg-explore: invalid directory %q: %v\n", pos[0], err)
		return 2
	}
	if st, sErr := os.Stat(targetDir); sErr != nil || !st.IsDir() {
		_, _ = fmt.Fprintf(stderr, "cg-explore: directory does not exist: %s\n", targetDir)
		return 2
	}
	query := pos[1]

	env := buildSpannerCGEnv(os.Environ())
	spannerBin := resolveToolOnPath("spannercg", env)
	if spannerBin == "" {
		_, _ = fmt.Fprintln(stderr, "cg-explore: spannercg binary not found on PATH")
		return 1
	}

	sess, err := startMCPSession(ctx, timeout, targetDir, spannerBin, []string{"serve", "--mcp"}, env)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "cg-explore: %v\n", err)
		return 1
	}
	defer sess.Close()

	if err := sess.send(mcpRPCMessage{
		JSONRPC: "2.0",
		ID:      1,
		Method:  "initialize",
		Params: map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "cg-explore", "version": "2.0.0"},
		},
	}); err != nil {
		_, _ = fmt.Fprintf(stderr, "cg-explore: send initialize: %v\n", err)
		return 1
	}
	if _, err := sess.recvID(1); err != nil {
		return reportMCPReadErr("cg-explore", err, sess.stderr.String(), timeout, stderr)
	}
	_ = sess.send(mcpRPCMessage{JSONRPC: "2.0", Method: "notifications/initialized"})
	if err := sess.send(mcpRPCMessage{JSONRPC: "2.0", ID: 2, Method: "tools/list", Params: map[string]any{}}); err != nil {
		_, _ = fmt.Fprintf(stderr, "cg-explore: send tools/list: %v\n", err)
		return 1
	}
	listResp, err := sess.recvID(2)
	if err != nil {
		return reportMCPReadErr("cg-explore", err, sess.stderr.String(), timeout, stderr)
	}

	var listParsed struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	_ = json.Unmarshal(listResp.Result, &listParsed)
	exploreTool := ""
	for _, t := range listParsed.Tools {
		if t.Name == "spannercg_explore" {
			exploreTool = t.Name
			break
		}
	}
	if exploreTool == "" && len(listParsed.Tools) > 0 {
		exploreTool = listParsed.Tools[0].Name
	}
	if exploreTool == "" {
		_, _ = fmt.Fprintln(stderr, "No MCP tools exposed by spannercg serve --mcp")
		return 1
	}

	if err := sess.send(mcpRPCMessage{
		JSONRPC: "2.0",
		ID:      3,
		Method:  "tools/call",
		Params: map[string]any{
			"name":      exploreTool,
			"arguments": map[string]any{"query": query},
		},
	}); err != nil {
		_, _ = fmt.Fprintf(stderr, "cg-explore: send tools/call: %v\n", err)
		return 1
	}
	callResp, err := sess.recvID(3)
	if err != nil {
		return reportMCPReadErr("cg-explore", err, sess.stderr.String(), timeout, stderr)
	}
	return renderMCPCallResponse("MCP error", callResp, rawMode, stdout, stderr)
}

// RunGoplsMCP implements pure-Go `h2go vm gopls-mcp` (1:1 replacement for the
// legacy embedded Python `gopls-mcp` one-shot CLI wrapper over `gopls mcp`).
func RunGoplsMCP(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return runGoplsMCPWithTimeout(ctx, args, defaultGoplsMCPTimeout, stdout, stderr)
}

func runGoplsMCPWithTimeout(ctx context.Context, args []string, timeout time.Duration, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		printGoplsMCPUsage(stdout)
		return 0
	}

	rawMode := false
	restArgs := args
	if len(restArgs) > 0 && restArgs[0] == "--raw" {
		rawMode = true
		restArgs = restArgs[1:]
	}
	if len(restArgs) < 2 {
		_, _ = fmt.Fprintln(stderr, "Usage: gopls-mcp [--raw] <diag|api|refs|context|search|rename|workspace|vulncheck|tools|call> <repo-dir> [args...] [--raw]")
		return 2
	}

	sub := restArgs[0]
	repoDir, err := filepath.Abs(restArgs[1])
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "gopls-mcp: invalid directory %q: %v\n", restArgs[1], err)
		return 2
	}
	rest := append([]string(nil), restArgs[2:]...)

	minRequired := map[string]int{
		"tools": 0, "diag": 0, "diagnostics": 0, "workspace": 0, "vulncheck": 0,
		"api": 1, "context": 1, "search": 1, "call": 1,
		"refs": 2, "rename": 3,
	}[sub]
	if len(rest) > 0 && rest[len(rest)-1] == "--raw" && len(rest) > minRequired {
		rawMode = true
		rest = rest[:len(rest)-1]
	}

	if st, sErr := os.Stat(repoDir); sErr != nil || !st.IsDir() {
		_, _ = fmt.Fprintf(stderr, "gopls-mcp: directory does not exist: %s\n", repoDir)
		return 2
	}

	resolveFile := func(p string) string {
		if filepath.IsAbs(p) {
			return p
		}
		if absCwd, cErr := filepath.Abs(p); cErr == nil {
			if _, sErr := os.Stat(absCwd); sErr == nil {
				return absCwd
			}
		}
		absRepo, _ := filepath.Abs(filepath.Join(repoDir, p))
		return absRepo
	}

	toolName := ""
	toolArgs := map[string]any{}

	switch sub {
	case "tools":
		toolName = "__list__"
	case "diag", "diagnostics":
		toolName = "go_diagnostics"
		if len(rest) > 0 {
			files := make([]string, 0, len(rest))
			for _, f := range rest {
				files = append(files, resolveFile(f))
			}
			toolArgs["files"] = files
		}
	case "api":
		if len(rest) < 1 {
			_, _ = fmt.Fprintln(stderr, "Usage: gopls-mcp api <repo-dir> <package-import-path>...")
			return 2
		}
		toolName = "go_package_api"
		toolArgs["packagePaths"] = rest
	case "refs":
		if len(rest) < 2 {
			_, _ = fmt.Fprintln(stderr, "Usage: gopls-mcp refs <repo-dir> <file> <symbol>")
			return 2
		}
		toolName = "go_symbol_references"
		toolArgs["file"] = resolveFile(rest[0])
		toolArgs["symbol"] = rest[1]
	case "context":
		if len(rest) < 1 {
			_, _ = fmt.Fprintln(stderr, "Usage: gopls-mcp context <repo-dir> <file>")
			return 2
		}
		toolName = "go_file_context"
		toolArgs["file"] = resolveFile(rest[0])
	case "search":
		if len(rest) < 1 {
			_, _ = fmt.Fprintln(stderr, "Usage: gopls-mcp search <repo-dir> <query>")
			return 2
		}
		toolName = "go_search"
		toolArgs["query"] = rest[0]
	case "rename":
		if len(rest) < 3 {
			_, _ = fmt.Fprintln(stderr, "Usage: gopls-mcp rename <repo-dir> <file> <symbol> <new-name>")
			return 2
		}
		toolName = "go_rename_symbol"
		toolArgs["file"] = resolveFile(rest[0])
		toolArgs["symbol"] = rest[1]
		toolArgs["new_name"] = rest[2]
	case "workspace":
		toolName = "go_workspace"
		toolArgs["dir"] = repoDir
	case "vulncheck":
		toolName = "go_vulncheck"
		pat := "./..."
		if len(rest) > 0 {
			pat = rest[0]
		}
		toolArgs["dir"] = repoDir
		toolArgs["pattern"] = pat
	case "call":
		if len(rest) < 1 {
			_, _ = fmt.Fprintln(stderr, "Usage: gopls-mcp call <repo-dir> <tool-name> ['{\"json\":\"args\"}']")
			return 2
		}
		toolName = rest[0]
		if len(rest) >= 2 && strings.TrimSpace(rest[1]) != "" {
			var parsed any
			if err := json.Unmarshal([]byte(rest[1]), &parsed); err != nil {
				_, _ = fmt.Fprintf(stderr, "gopls-mcp: invalid JSON arguments: %v\n", err)
				return 2
			}
			obj, ok := parsed.(map[string]any)
			if !ok {
				_, _ = fmt.Fprintln(stderr, "gopls-mcp: tool arguments must decode to a JSON object")
				return 2
			}
			toolArgs = obj
		}
	default:
		_, _ = fmt.Fprintf(stderr, "gopls-mcp: unknown subcommand %q\n", sub)
		return 2
	}

	env := buildGoplsEnv(os.Environ())
	goplsBin := resolveToolOnPath("gopls", env)
	if goplsBin == "" {
		_, _ = fmt.Fprintln(stderr, "gopls-mcp: gopls binary not found on PATH")
		return 1
	}

	sess, err := startMCPSession(ctx, timeout, repoDir, goplsBin, []string{"mcp"}, env)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "gopls-mcp: %v\n", err)
		return 1
	}
	defer sess.Close()

	if err := sess.send(mcpRPCMessage{
		JSONRPC: "2.0",
		ID:      1,
		Method:  "initialize",
		Params: map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "gopls-mcp-cli", "version": "2.0.0"},
		},
	}); err != nil {
		_, _ = fmt.Fprintf(stderr, "gopls-mcp: send initialize: %v\n", err)
		return 1
	}
	if _, err := sess.recvID(1); err != nil {
		return reportMCPReadErr("gopls-mcp", err, sess.stderr.String(), timeout, stderr)
	}
	_ = sess.send(mcpRPCMessage{JSONRPC: "2.0", Method: "notifications/initialized"})

	if toolName == "__list__" {
		if err := sess.send(mcpRPCMessage{JSONRPC: "2.0", ID: 2, Method: "tools/list", Params: map[string]any{}}); err != nil {
			_, _ = fmt.Fprintf(stderr, "gopls-mcp: send tools/list: %v\n", err)
			return 1
		}
		resp, err := sess.recvID(2)
		if err != nil {
			return reportMCPReadErr("gopls-mcp", err, sess.stderr.String(), timeout, stderr)
		}
		if rawMode {
			payload := resp.Result
			if len(payload) == 0 {
				payload, _ = json.Marshal(resp)
			}
			writePrettyJSON(stdout, payload)
			if len(resp.Error) > 0 {
				return 1
			}
			return 0
		}
		if len(resp.Error) > 0 {
			_, _ = fmt.Fprintf(stderr, "gopls MCP error: %s\n", string(resp.Error))
			return 1
		}
		var listParsed struct {
			Tools []struct {
				Name        string `json:"name"`
				Description string `json:"description"`
			} `json:"tools"`
		}
		_ = json.Unmarshal(resp.Result, &listParsed)
		for _, t := range listParsed.Tools {
			desc := strings.TrimSpace(t.Description)
			if nl := strings.IndexByte(desc, '\n'); nl >= 0 {
				desc = desc[:nl]
			}
			_, _ = fmt.Fprintf(stdout, "%-24s  %s\n", t.Name, desc)
		}
		return 0
	}

	if err := sess.send(mcpRPCMessage{
		JSONRPC: "2.0",
		ID:      3,
		Method:  "tools/call",
		Params: map[string]any{
			"name":      toolName,
			"arguments": toolArgs,
		},
	}); err != nil {
		_, _ = fmt.Fprintf(stderr, "gopls-mcp: send tools/call: %v\n", err)
		return 1
	}
	resp, err := sess.recvID(3)
	if err != nil {
		return reportMCPReadErr("gopls-mcp", err, sess.stderr.String(), timeout, stderr)
	}
	return renderMCPCallResponse("gopls MCP error", resp, rawMode, stdout, stderr)
}

func renderMCPCallResponse(errPrefix string, resp mcpRPCMessage, rawMode bool, stdout, stderr io.Writer) int {
	var resObj struct {
		IsError bool              `json:"isError"`
		Content []json.RawMessage `json:"content"`
	}
	if len(resp.Result) > 0 {
		_ = json.Unmarshal(resp.Result, &resObj)
	}
	if rawMode {
		payload := resp.Result
		if len(payload) == 0 {
			payload = resp.Error
		}
		writePrettyJSON(stdout, payload)
		if len(resp.Error) > 0 || resObj.IsError {
			return 1
		}
		return 0
	}
	if len(resp.Error) > 0 {
		_, _ = fmt.Fprintf(stderr, "%s: %s\n", errPrefix, string(resp.Error))
		return 1
	}
	for _, rawItem := range resObj.Content {
		var item struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(rawItem, &item) == nil && item.Type == "text" {
			if item.Text != "" {
				_, _ = io.WriteString(stdout, item.Text)
				if !strings.HasSuffix(item.Text, "\n") {
					_, _ = io.WriteString(stdout, "\n")
				}
			}
		} else {
			writePrettyJSON(stdout, rawItem)
		}
	}
	if resObj.IsError {
		return 1
	}
	return 0
}

func writePrettyJSON(w io.Writer, raw json.RawMessage) {
	var buf bytes.Buffer
	if json.Indent(&buf, raw, "", "  ") == nil {
		_, _ = w.Write(buf.Bytes())
		_, _ = io.WriteString(w, "\n")
		return
	}
	_, _ = w.Write(raw)
	_, _ = io.WriteString(w, "\n")
}

func reportMCPReadErr(tool string, err error, stderrTail string, timeout time.Duration, stderr io.Writer) int {
	if errors.Is(err, context.DeadlineExceeded) {
		_, _ = fmt.Fprintf(stderr, "%s: timed out after %ds\n", tool, int(timeout.Seconds()))
		if t := strings.TrimSpace(stderrTail); t != "" {
			_, _ = fmt.Fprintln(stderr, t)
		}
		return 124
	}
	_, _ = fmt.Fprintf(stderr, "%s: MCP server exited unexpectedly (%v)", tool, err)
	if t := strings.TrimSpace(stderrTail); t != "" {
		_, _ = fmt.Fprintf(stderr, ": %s", t)
	}
	_, _ = fmt.Fprintln(stderr)
	return 1
}

func printGoplsMCPUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "gopls-mcp — Pure-Go one-shot CLI wrapper around `gopls mcp`.")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Usage:")
	_, _ = fmt.Fprintln(w, "  gopls-mcp diag <repo-dir> [file...]            # Workspace build/type diagnostics")
	_, _ = fmt.Fprintln(w, "  gopls-mcp api <repo-dir> <pkg-path>...         # Public Go package API summary")
	_, _ = fmt.Fprintln(w, "  gopls-mcp refs <repo-dir> <file> <symbol>      # Compiler-exact references to symbol")
	_, _ = fmt.Fprintln(w, "  gopls-mcp context <repo-dir> <file>            # Cross-file dependency summary")
	_, _ = fmt.Fprintln(w, "  gopls-mcp search <repo-dir> <query>            # Fuzzy Go symbol search")
	_, _ = fmt.Fprintln(w, "  gopls-mcp rename <repo-dir> <file> <sym> <new> # Type-safe workspace rename diff preview")
	_, _ = fmt.Fprintln(w, "  gopls-mcp workspace <repo-dir>                 # Summarize Go modules & workspace layout")
	_, _ = fmt.Fprintln(w, "  gopls-mcp vulncheck <repo-dir> [pattern]       # Reachability vulnerability check")
	_, _ = fmt.Fprintln(w, "  gopls-mcp tools <repo-dir>                     # List available gopls MCP tool schemas")
	_, _ = fmt.Fprintln(w, "  gopls-mcp call <repo-dir> <tool> '<json-args>' # Raw MCP tool call")
}

func buildSpannerCGEnv(base []string) []string {
	rtDir := strings.TrimSpace(os.Getenv("SPANNERCG_RUNTIME_DIR"))
	if rtDir == "" {
		rtDir = DefaultRuntimeDir
	}
	extraPaths := []string{
		filepath.Join(rtDir, "node", "bin"),
		filepath.Join(rtDir, "spannercg", "node_modules", ".bin"),
		DefaultBinDir,
	}
	return appendEnvPath(base, extraPaths...)
}

func buildGoplsEnv(base []string) []string {
	extraPaths := []string{DefaultBinDir}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		extraPaths = append(extraPaths, filepath.Join(home, "go", "bin"))
	}
	extraPaths = append(extraPaths, "/usr/local/go/bin")
	if goBin := discoverSparkGoBin(); goBin != "" {
		extraPaths = append(extraPaths, goBin)
	}
	env := appendEnvPath(base, extraPaths...)
	if !hasEnvKey(env, "GOWORK") {
		env = append(env, "GOWORK=off")
	}
	return env
}

func appendEnvPath(base []string, dirs ...string) []string {
	var clean []string
	for _, d := range dirs {
		if strings.TrimSpace(d) == "" {
			continue
		}
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			clean = append(clean, d)
		}
	}
	if len(clean) == 0 {
		return append([]string(nil), base...)
	}
	suffix := strings.Join(clean, string(os.PathListSeparator))
	out := make([]string, 0, len(base)+1)
	found := false
	for _, kv := range base {
		if strings.HasPrefix(kv, "PATH=") {
			cur := strings.TrimPrefix(kv, "PATH=")
			if cur != "" {
				out = append(out, "PATH="+cur+string(os.PathListSeparator)+suffix)
			} else {
				out = append(out, "PATH="+suffix)
			}
			found = true
			continue
		}
		out = append(out, kv)
	}
	if !found {
		out = append(out, "PATH="+suffix)
	}
	return out
}

func prependEnvPath(base []string, dirs ...string) []string {
	var clean []string
	for _, d := range dirs {
		if strings.TrimSpace(d) == "" {
			continue
		}
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			clean = append(clean, d)
		}
	}
	if len(clean) == 0 {
		return append([]string(nil), base...)
	}
	prefix := strings.Join(clean, string(os.PathListSeparator))
	out := make([]string, 0, len(base)+1)
	found := false
	for _, kv := range base {
		if strings.HasPrefix(kv, "PATH=") {
			cur := strings.TrimPrefix(kv, "PATH=")
			if cur != "" {
				out = append(out, "PATH="+prefix+string(os.PathListSeparator)+cur)
			} else {
				out = append(out, "PATH="+prefix)
			}
			found = true
			continue
		}
		out = append(out, kv)
	}
	if !found {
		out = append(out, "PATH="+prefix)
	}
	return out
}

func hasEnvKey(env []string, key string) bool {
	prefix := key + "="
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			return true
		}
	}
	return false
}

func resolveToolOnPath(name string, env []string) string {
	for _, kv := range env {
		if !strings.HasPrefix(kv, "PATH=") {
			continue
		}
		for dir := range strings.SplitSeq(strings.TrimPrefix(kv, "PATH="), string(os.PathListSeparator)) {
			if dir == "" {
				continue
			}
			cand := filepath.Join(dir, name)
			if st, err := os.Stat(cand); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
				return cand
			}
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	return ""
}
