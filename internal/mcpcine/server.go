// Package mcpcine implements the `charness2go _mcp-cine` Model Context
// Protocol stdio server exposing token-cheap, structured access to cine-family
// project assets: plan and backlog ledgers, summarised CI runs, and the
// cine-domain glossary.
//
// The server speaks newline-delimited JSON-RPC 2.0 and processes requests
// sequentially on the goroutine calling [Server.Serve]; a long `ci.run`
// therefore delays later requests. Ledger mutation tools (`backlog.defer`,
// `backlog.resolve`) are only listed and callable for [RoleOrchestrator],
// encoding the rule that parallel workers never edit ledgers.
//
// The server is never injected into benchmark rollouts: replay workloads
// must not see the target repository's plan or backlog.
package mcpcine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"

	"github.com/bdkaizer/cine-harness2go/internal/ledgerdoc"
)

// Role selects which tools a server exposes.
type Role string

// Supported roles.
const (
	RoleWorker       Role = "worker"
	RoleOrchestrator Role = "orchestrator"
)

// ParseRole validates s as a [Role].
func ParseRole(s string) (Role, error) {
	switch Role(s) {
	case RoleWorker, RoleOrchestrator:
		return Role(s), nil
	}
	return "", fmt.Errorf("mcpcine: unknown role %q (want worker or orchestrator)", s)
}

// Limits for the stdio transport and tool output.
const (
	MaxRequestBytes = 1 << 20
	// MaxToolTextBytes keeps each tool response under agy's ~10 KB MCP cap.
	MaxToolTextBytes = 9000
	protocolVersion  = "2025-06-18"
	serverName       = "cine-mcp"
	serverVersion    = "0.1.0"
)

// Server is a cine-mcp server. Construct with [New]; a Server must not be
// shared across concurrent Serve calls.
type Server struct {
	reg  *ledgerdoc.Registry
	role Role
	ci   CIRunner
}

// New returns a server over reg for role. A nil ci uses [ExecCIRunner].
func New(reg *ledgerdoc.Registry, role Role, ci CIRunner) (*Server, error) {
	if reg == nil {
		return nil, errors.New("mcpcine: nil registry")
	}
	if _, err := ParseRole(string(role)); err != nil {
		return nil, err
	}
	if ci == nil {
		ci = ExecCIRunner{}
	}
	return &Server{reg: reg, role: role, ci: ci}, nil
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// JSON-RPC error codes.
const (
	codeParse          = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
)

// Serve reads requests from in and writes responses to out until EOF or ctx
// is cancelled. It returns nil on clean EOF. Cancellation is observed between
// requests (and inside long-running tools such as ci.run); shutdown of an
// idle server is driven by the client closing stdin, as is standard for MCP
// stdio servers.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	br := bufio.NewReaderSize(in, 64<<10)
	bw := bufio.NewWriter(out)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		line, tooLong, err := readLine(br, MaxRequestBytes)
		if len(bytes.TrimSpace(line)) > 0 || tooLong {
			var resp *rpcResponse
			if tooLong {
				resp = errResp(nil, codeInvalidRequest, fmt.Sprintf("request exceeds %d bytes", MaxRequestBytes))
			} else {
				resp = s.handle(ctx, line)
			}
			if resp != nil {
				if wErr := writeResp(bw, resp); wErr != nil {
					return wErr
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("mcpcine: read: %w", err)
		}
	}
}

// readLine reads one '\n'-terminated line of at most limit bytes. Longer
// lines are drained and reported via tooLong.
func readLine(br *bufio.Reader, limit int) (line []byte, tooLong bool, err error) {
	var buf []byte
	for {
		chunk, rErr := br.ReadSlice('\n')
		if len(buf)+len(chunk) > limit {
			tooLong = true
		} else {
			buf = append(buf, chunk...)
		}
		if errors.Is(rErr, bufio.ErrBufferFull) {
			continue
		}
		if tooLong {
			buf = nil
		}
		return buf, tooLong, rErr
	}
}

func writeResp(bw *bufio.Writer, resp *rpcResponse) error {
	raw, err := json.Marshal(resp)
	if err != nil {
		return fmt.Errorf("mcpcine: marshal response: %w", err)
	}
	if _, err := bw.Write(append(raw, '\n')); err != nil {
		return fmt.Errorf("mcpcine: write: %w", err)
	}
	if err := bw.Flush(); err != nil {
		return fmt.Errorf("mcpcine: flush: %w", err)
	}
	return nil
}

func errResp(id json.RawMessage, code int, msg string) *rpcResponse {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return &rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: msg}}
}

func (s *Server) handle(ctx context.Context, line []byte) *rpcResponse {
	var req rpcRequest
	if err := json.Unmarshal(line, &req); err != nil {
		return errResp(nil, codeParse, "parse error")
	}
	isNotification := len(req.ID) == 0
	if len(req.ID) > 0 && (req.ID[0] == '{' || req.ID[0] == '[') {
		return errResp(nil, codeInvalidRequest, "id must be a string, number, or null")
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		if isNotification {
			return nil
		}
		return errResp(req.ID, codeInvalidRequest, "invalid request")
	}
	var result any
	var rerr *rpcError
	switch req.Method {
	case "initialize":
		result = map[string]any{
			"protocolVersion": protocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": serverName, "version": serverVersion},
		}
	case "ping":
		result = map[string]any{}
	case "tools/list":
		result = map[string]any{"tools": s.toolDefs()}
	case "tools/call":
		result, rerr = s.callTool(ctx, req.Params)
	default:
		if isNotification {
			return nil // e.g. notifications/initialized
		}
		rerr = &rpcError{Code: codeMethodNotFound, Message: "method not found: " + req.Method}
	}
	if isNotification {
		return nil
	}
	if rerr != nil {
		return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: rerr}
	}
	return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: result}
}

type callParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

func (s *Server) callTool(ctx context.Context, raw json.RawMessage) (any, *rpcError) {
	var p callParams
	if err := json.Unmarshal(raw, &p); err != nil || p.Name == "" {
		return nil, &rpcError{Code: codeInvalidParams, Message: "tools/call requires a tool name"}
	}
	t, ok := s.lookup(p.Name)
	if !ok {
		return nil, &rpcError{Code: codeInvalidParams, Message: "unknown or unauthorised tool: " + p.Name}
	}
	args := p.Arguments
	if len(args) == 0 || string(args) == "null" {
		args = json.RawMessage("{}")
	}
	out, err := t.run(ctx, s, args)
	if err != nil {
		return toolText(err.Error(), true), nil
	}
	raw2, mErr := json.Marshal(out)
	if mErr != nil {
		return toolText("marshal result: "+mErr.Error(), true), nil
	}
	return toolText(string(raw2), false), nil
}

func toolText(text string, isErr bool) map[string]any {
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": capText(text, MaxToolTextBytes)}},
		"isError": isErr,
	}
}

// capText truncates s to at most limit bytes on a UTF-8 boundary, appending a
// marker when truncated.
func capText(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	const marker = "\n…[truncated]"
	cut := limit - len(marker)
	if cut < 0 {
		cut = 0
	}
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + marker
}
