// Package mcpcine implements the `charness2go _mcp-cine` Model Context
// Protocol stdio server and cine-family Go MCP worker wrapper.
//
// Protocol & Standards (`2025-11-25` / `2026` Tasks-enabled, backward-compatible
// with `2025-06-18` clients):
//   - Multiplexed concurrent JSON-RPC 2.0 dispatch with per-request cancellation
//     (`notifications/cancelled`) and thread-safe outbound push notifications
//     (`notifications/tasks/status`, `notifications/progress`).
//   - Native MCP Tasks (`io.modelcontextprotocol/tasks`): `execution.taskSupport`
//     on tools, async `tools/call` (`params.task`), `tasks/get` (extended with
//     `wait_ms` long-poll waking immediately on milestone or completion),
//     `tasks/list`, and `tasks/cancel` (process-group teardown).
//   - Typed `outputSchema` + dual `structuredContent` and concise `content`
//     jointly bounded under Antigravity CLI's ~10 KB MCP wire ceiling.
//   - Tool `annotations` (`readOnlyHint`, `destructiveHint`, `idempotentHint`,
//     `openWorldHint`) and `cine://` MCP resources (`resources/list`,
//     `resources/templates/list`, `resources/read`).
//   - Automatic zero-turn forwarding of tool phases, child PGIDs, and output
//     activity into an owning [mailbox.Supervisor] (either in-process or over
//     `CHARNESS_SUPERVISOR_SOCK`).
//
// Ledger mutation tools (`backlog.defer`, `backlog.resolve`) and worker
// orchestration tools (`worker.dispatch`, `worker.task_status`,
// `worker.task_cancel`) are strictly gated to [RoleOrchestrator]. The server is
// never injected into replay benchmark rollouts.
package mcpcine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/bdkaizer/cine-harness2go/internal/core/store"
	"github.com/bdkaizer/cine-harness2go/internal/ledgerdoc"
	"github.com/bdkaizer/cine-harness2go/internal/mailbox"
	"github.com/bdkaizer/cine-harness2go/internal/preflight"
	"github.com/bdkaizer/cine-harness2go/internal/substrate/agy"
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
	// MaxToolTextBytes keeps each tool response (including dual content +
	// structuredContent) comfortably below agy's ~10 KB MCP wire ceiling.
	MaxToolTextBytes        = 9000
	latestProtocolVersion   = "2026-07-28"
	defaultProtocolVersion  = "2025-11-25"
	fallbackProtocolVersion = "2025-06-18"
	serverName              = "cine-mcp"
	serverVersion           = "0.3.0"
)

// WorkerDispatchRequest describes one background worker run launched via
// `worker.dispatch`.
type WorkerDispatchRequest struct {
	MailboxTaskID string
	Repo          string
	Branch        string
	Title         string
	Prompt        string
	Seeds         []string
	Command       []string // optional custom command override (for tests or deterministic scripts)
	RunCI         bool
	MaxWallSec    int
}

// WorkerDispatchResult summarizes a completed `worker.dispatch` task.
type WorkerDispatchResult struct {
	SessionID string          `json:"session_id"`
	TaskID    string          `json:"task_id"`
	Repo      string          `json:"repo"`
	Branch    string          `json:"branch,omitempty"`
	Status    string          `json:"status"`
	PatchPath string          `json:"patch_path,omitempty"`
	MetaPath  string          `json:"meta_path,omitempty"`
	CIPassed  bool            `json:"ci_passed"`
	Changed   []string        `json:"changed_files,omitempty"`
	Summary   mailbox.Summary `json:"summary"`
}

// WorkerRunner executes a dispatched worker request under ctx, reporting phase
// transitions via th. When nil on [Options], [Server] uses its built-in
// isolated `/tmp/work` + [mailbox.Supervisor] runner.
type WorkerRunner func(ctx context.Context, s *Server, req WorkerDispatchRequest, th *TaskHandle) (WorkerDispatchResult, error)

// Options configures optional cine-family integrations on [NewWithOptions].
type Options struct {
	CI               CIRunner
	Store            *store.Store             // optional read-only SQLite store for `lesson.search`
	Graph            preflight.Graph          // optional SpannerCG graph for `preflight.impact` (auto-detected when nil)
	GraphPath        string                   // optional SQLite SpannerCG project path override
	MailboxDir       string                   // optional mailbox root for `worker.dispatch` & `cine://session/*`
	BundlesDir       string                   // optional `/tmp/cine-bundles` fallback when cloning isolated worker checkouts
	OutDir           string                   // optional output directory for `patch.export` & `gem.patch_ready` events
	GemRoot          string                   // optional Google Drive `gem` root for `gdrive.status` & `cine://gdrive/status`
	StateDir         string                   // optional 0700 state/approval vault directory (defaults to DefaultStateDir)
	AutoApproveRisky bool                     // optional CLI-only bypass of Tier 2 human approvals for unattended pipelines
	AgyBin           string                   // optional `agy` binary path for `worker.dispatch`
	SolverModel      string                   // optional solver model for `worker.dispatch`
	Activity         mailbox.ActivityReporter // optional lease supervisor reporter (auto-dials CHARNESS_SUPERVISOR_SOCK when nil)
	WorkerRunner     WorkerRunner
	Now              func() time.Time
}

type ciReceipt struct {
	HeadSHA  string
	TreeHash string
	PassedAt time.Time
}

// Server is a multiplexed cine-mcp stdio server. Construct with [New] or
// [NewWithOptions]; a Server must not be shared across concurrent Serve calls.
type Server struct {
	reg  *ledgerdoc.Registry
	role Role
	ci   CIRunner
	opts Options
	now  func() time.Time

	writeMu sync.Mutex
	bw      *bufio.Writer

	reqMu    sync.Mutex
	inflight map[string]context.CancelFunc

	receiptMu sync.Mutex
	receipts  map[string]ciReceipt // repo -> last passing full-CI tree receipt

	vault *ApprovalVault
	tasks *TaskManager
}

// New returns a server over reg for role with default options. A nil ci uses
// [ExecCIRunner].
func New(reg *ledgerdoc.Registry, role Role, ci CIRunner) (*Server, error) {
	return NewWithOptions(reg, role, Options{CI: ci})
}

// NewWithOptions returns a server over reg for role configured with opts.
func NewWithOptions(reg *ledgerdoc.Registry, role Role, opts Options) (*Server, error) {
	if reg == nil {
		return nil, errors.New("mcpcine: nil registry")
	}
	if _, err := ParseRole(string(role)); err != nil {
		return nil, err
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	if opts.Activity == nil {
		if sb := mailbox.DialSidebandFromEnv(); sb != nil {
			opts.Activity = sb
		}
	}
	ci := opts.CI
	if ci == nil {
		ci = ExecCIRunner{Activity: opts.Activity}
	} else if execCI, ok := ci.(ExecCIRunner); ok && execCI.Activity == nil && opts.Activity != nil {
		ci = ExecCIRunner{Activity: opts.Activity}
	}
	vault, err := OpenApprovalVault(opts.StateDir, nowFn)
	if err != nil {
		return nil, err
	}
	s := &Server{
		reg:      reg,
		role:     role,
		ci:       ci,
		opts:     opts,
		now:      nowFn,
		inflight: make(map[string]context.CancelFunc),
		receipts: make(map[string]ciReceipt),
		vault:    vault,
	}
	s.tasks = newTaskManager(nowFn, s.sendNotification)
	return s, nil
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

type rpcNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

// JSON-RPC error codes.
const (
	codeParse          = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
)

// Serve reads requests from in and dispatches them concurrently until EOF or
// ctx is cancelled, waiting for all in-flight request handlers and background
// MCP Tasks to terminate cleanly before returning. It returns nil on clean EOF.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	srvCtx, cancelSrv := context.WithCancel(ctx)
	defer cancelSrv()

	br := bufio.NewReaderSize(in, 64<<10)
	s.writeMu.Lock()
	s.bw = bufio.NewWriter(out)
	s.writeMu.Unlock()

	var reqWG sync.WaitGroup
	defer func() {
		reqWG.Wait()
		s.tasks.CancelAllAndWait()
		s.writeMu.Lock()
		s.bw = nil
		s.writeMu.Unlock()
		if sb, ok := s.opts.Activity.(*mailbox.SidebandClient); ok && sb != nil {
			_ = sb.Close()
		}
	}()

	var writeFailure error
	var wfMu sync.Mutex
	recordWriteErr := func(err error) {
		if err == nil {
			return
		}
		wfMu.Lock()
		if writeFailure == nil {
			writeFailure = err
		}
		wfMu.Unlock()
		cancelSrv()
	}

	for {
		if err := srvCtx.Err(); err != nil {
			wfMu.Lock()
			wErr := writeFailure
			wfMu.Unlock()
			if wErr != nil {
				return wErr
			}
			return ctx.Err()
		}
		line, tooLong, err := readLine(br, MaxRequestBytes)
		if tooLong {
			if wErr := s.writeMessage(errResp(nil, codeInvalidRequest, fmt.Sprintf("request exceeds %d bytes", MaxRequestBytes))); wErr != nil {
				return wErr
			}
		} else if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
			lineCopy := bytes.Clone(trimmed)
			// Fast synchronous path for notifications/cancelled so it cancels
			// in-flight requests immediately even under burst load, and for
			// malformed/header frames to preserve deterministic error ordering.
			var probe rpcRequest
			if uErr := json.Unmarshal(lineCopy, &probe); uErr != nil {
				if wErr := s.writeMessage(errResp(nil, codeParse, "parse error")); wErr != nil {
					return wErr
				}
			} else if len(probe.ID) == 0 {
				s.handleNotification(probe)
			} else if probe.ID[0] == '{' || probe.ID[0] == '[' || probe.JSONRPC != "2.0" || probe.Method == "" {
				msg := "invalid request"
				if probe.ID[0] == '{' || probe.ID[0] == '[' {
					msg = "id must be a string, number, or null"
				}
				if wErr := s.writeMessage(errResp(probe.ID, codeInvalidRequest, msg)); wErr != nil {
					return wErr
				}
			} else {
				reqKey := string(bytes.TrimSpace(probe.ID))
				reqCtx, reqCancel := context.WithCancel(srvCtx)
				s.registerInflight(reqKey, reqCancel)
				reqWG.Go(func() {
					defer func() {
						s.unregisterInflight(reqKey)
						reqCancel()
					}()
					resp := s.dispatchRequest(reqCtx, srvCtx, probe)
					if resp != nil {
						if wErr := s.writeMessage(resp); wErr != nil {
							recordWriteErr(wErr)
						}
					}
				})
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				// Wait for all dispatched requests (and any tasks if EOF closes
				// the stdio session) before returning nil.
				reqWG.Wait()
				wfMu.Lock()
				wErr := writeFailure
				wfMu.Unlock()
				return wErr
			}
			return fmt.Errorf("mcpcine: read: %w", err)
		}
	}
}

func (s *Server) registerInflight(key string, cancel context.CancelFunc) {
	if key == "" || key == "null" {
		return
	}
	s.reqMu.Lock()
	s.inflight[key] = cancel
	s.reqMu.Unlock()
}

func (s *Server) unregisterInflight(key string) {
	if key == "" || key == "null" {
		return
	}
	s.reqMu.Lock()
	delete(s.inflight, key)
	s.reqMu.Unlock()
}

func (s *Server) cancelInflight(idRaw json.RawMessage) {
	key := string(bytes.TrimSpace(idRaw))
	if key == "" || key == "null" {
		return
	}
	s.reqMu.Lock()
	cancel, ok := s.inflight[key]
	s.reqMu.Unlock()
	if ok && cancel != nil {
		cancel()
	}
}

func (s *Server) writeMessage(msg any) error {
	raw, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("mcpcine: marshal message: %w", err)
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.bw == nil {
		return nil
	}
	if _, err := s.bw.Write(append(raw, '\n')); err != nil {
		return fmt.Errorf("mcpcine: write: %w", err)
	}
	if err := s.bw.Flush(); err != nil {
		return fmt.Errorf("mcpcine: flush: %w", err)
	}
	return nil
}

func (s *Server) sendNotification(method string, params any) {
	_ = s.writeMessage(rpcNotification{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	})
}

func (s *Server) sendProgress(token json.RawMessage, progress float64, message string) {
	if len(token) == 0 || string(token) == "null" {
		return
	}
	s.sendNotification("notifications/progress", map[string]any{
		"progressToken": token,
		"progress":      progress,
		"message":       capText(message, 200),
	})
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

func errResp(id json.RawMessage, code int, msg string) *rpcResponse {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return &rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: msg}}
}

func (s *Server) handleNotification(req rpcRequest) {
	switch req.Method {
	case "notifications/cancelled":
		var p struct {
			RequestID json.RawMessage `json:"requestId"`
		}
		if json.Unmarshal(req.Params, &p) == nil && len(p.RequestID) > 0 {
			s.cancelInflight(p.RequestID)
		}
	}
}

func (s *Server) dispatchRequest(reqCtx, srvCtx context.Context, req rpcRequest) *rpcResponse {
	var result any
	var rerr *rpcError

	switch req.Method {
	case "server/discover":
		result = s.discoverPayload()
	case "initialize":
		proto := negotiateProtocolVersion(req.Params)
		result = map[string]any{
			"protocolVersion": proto,
			"capabilities": map[string]any{
				"tools":     map[string]any{},
				"resources": map[string]any{},
				"tasks": map[string]any{
					"list":   map[string]any{},
					"cancel": map[string]any{},
					"requests": map[string]any{
						"tools": map[string]any{"call": map[string]any{}},
					},
				},
				"extensions": s.extensionsCapabilities(),
			},
			"extensions": s.extensionsCapabilities(),
			"serverInfo": map[string]any{"name": serverName, "version": serverVersion},
		}
	case "ping":
		result = map[string]any{}
	case "tools/list":
		result = map[string]any{"tools": s.toolDefs()}
	case "tools/call":
		result, rerr = s.callTool(reqCtx, srvCtx, req.Params)
	case "tasks/get":
		result, rerr = s.handleTasksGet(reqCtx, req.Params)
	case "tasks/list":
		result = map[string]any{"tasks": s.tasks.List()}
	case "tasks/cancel":
		result, rerr = s.handleTasksCancel(req.Params)
	case "events/list":
		result = map[string]any{"events": s.listEventDefs()}
	case "events/poll":
		result, rerr = s.handleEventsPoll(reqCtx, req.Params)
	case "events/stream":
		result, rerr = s.handleEventsStream(reqCtx, req.Params)
	case "resources/list":
		result = map[string]any{"resources": s.listResources()}
	case "resources/templates/list":
		result = map[string]any{"resourceTemplates": s.listResourceTemplates()}
	case "resources/read":
		result, rerr = s.readResource(reqCtx, req.Params)
	default:
		rerr = &rpcError{Code: codeMethodNotFound, Message: "method not found: " + req.Method}
	}

	if rerr != nil {
		return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: rerr}
	}
	return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: result}
}

func (s *Server) extensionsCapabilities() map[string]any {
	ext := map[string]any{
		"io.modelcontextprotocol/tasks": map[string]any{"version": latestProtocolVersion},
	}
	if s.role == RoleOrchestrator {
		ext["io.modelcontextprotocol/events"] = map[string]any{"version": "2026-10-01"}
	}
	return ext
}

func (s *Server) discoverPayload() map[string]any {
	return map[string]any{
		"protocolVersions": []string{latestProtocolVersion, defaultProtocolVersion, fallbackProtocolVersion},
		"serverInfo":       map[string]any{"name": serverName, "version": serverVersion},
		"capabilities": map[string]any{
			"tools":     map[string]any{},
			"resources": map[string]any{},
		},
		"extensions": s.extensionsCapabilities(),
	}
}

func negotiateProtocolVersion(raw json.RawMessage) string {
	var p struct {
		ProtocolVersion string            `json:"protocolVersion"`
		Meta            map[string]string `json:"_meta"`
	}
	if len(raw) > 0 && json.Unmarshal(raw, &p) == nil {
		ver := strings.TrimSpace(p.ProtocolVersion)
		if ver == "" && p.Meta != nil {
			ver = strings.TrimSpace(p.Meta["io.modelcontextprotocol/protocolVersion"])
		}
		switch ver {
		case latestProtocolVersion:
			return latestProtocolVersion
		case fallbackProtocolVersion, "2025-03-26", "2024-11-05":
			return fallbackProtocolVersion
		}
	}
	return defaultProtocolVersion
}

func (s *Server) handleTasksGet(ctx context.Context, raw json.RawMessage) (any, *rpcError) {
	var p struct {
		TaskID          string `json:"taskId"`
		WaitMS          int    `json:"wait_ms"`
		WakeOnMilestone *bool  `json:"wake_on_milestone"`
	}
	if err := json.Unmarshal(raw, &p); err != nil || strings.TrimSpace(p.TaskID) == "" {
		return nil, &rpcError{Code: codeInvalidParams, Message: "tasks/get requires taskId"}
	}
	wakeMS := true
	if p.WakeOnMilestone != nil {
		wakeMS = *p.WakeOnMilestone
	}
	v, err := s.tasks.Get(ctx, strings.TrimSpace(p.TaskID), p.WaitMS, wakeMS)
	if err != nil {
		if errors.Is(err, ErrTaskNotFound) {
			return nil, &rpcError{Code: codeInvalidParams, Message: err.Error()}
		}
		return nil, &rpcError{Code: codeInvalidParams, Message: err.Error()}
	}
	return v, nil
}

func (s *Server) handleTasksCancel(raw json.RawMessage) (any, *rpcError) {
	var p struct {
		TaskID string `json:"taskId"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(raw, &p); err != nil || strings.TrimSpace(p.TaskID) == "" {
		return nil, &rpcError{Code: codeInvalidParams, Message: "tasks/cancel requires taskId"}
	}
	v, err := s.tasks.Cancel(strings.TrimSpace(p.TaskID), strings.TrimSpace(p.Reason))
	if err != nil {
		return nil, &rpcError{Code: codeInvalidParams, Message: err.Error()}
	}
	return v, nil
}

type callParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
	Task      *struct {
		TTL json.RawMessage `json:"ttl"`
	} `json:"task,omitempty"`
	Meta *struct {
		ProgressToken json.RawMessage `json:"progressToken,omitempty"`
	} `json:"_meta,omitempty"`
}

// toolOutput carries both a compact human/LLM text digest (`Summary`) and
// typed JSON data (`Data`, exposed as `structuredContent`). When Summary is
// empty, encodeToolCallResult renders a compact JSON representation of Data so
// existing callers parsing `content[0].text` as JSON continue working seamlessly.
type toolOutput struct {
	Summary string
	Data    any
	IsError bool
}

func (s *Server) callTool(reqCtx, srvCtx context.Context, raw json.RawMessage) (any, *rpcError) {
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

	support := t.taskSupport
	if support == "" {
		support = TaskSupportForbidden
	}
	wantsTask := p.Task != nil || support == TaskSupportRequired
	if p.Task != nil && support == TaskSupportForbidden {
		return nil, &rpcError{Code: codeInvalidParams, Message: fmt.Sprintf("tool %s does not support async task execution", p.Name)}
	}

	if wantsTask {
		// Pre-evaluate synchronous Dual-Tier safety gates on worker.dispatch so
		// `preview_required` (`preview_token`) and `approval_required` (`approval_id`)
		// return immediately without spawning orphan background tasks.
		if p.Name == "worker.dispatch" {
			gateOut, gErr := evaluateWorkerDispatchGate(reqCtx, s, args)
			if gErr != nil {
				return toolText(gErr.Error(), true), nil
			}
			if gateOut != nil {
				return encodeToolCallResult(*gateOut, gateOut.IsError), nil
			}
		}

		var ttl int64
		if p.Task != nil {
			ttl = parseInt64Flexible(p.Task.TTL)
		}
		var progTok json.RawMessage
		if p.Meta != nil {
			progTok = p.Meta.ProgressToken
		}
		tv := s.tasks.Spawn(srvCtx, p.Name, ttl, func(tctx context.Context, th *TaskHandle) (toolOutput, error) {
			s.reportToolEnter(p.Name)
			defer s.reportToolExit(p.Name)
			if len(progTok) > 0 {
				s.sendProgress(progTok, 0.1, "running "+p.Name)
			}
			out, err := t.run(tctx, s, args, th)
			if len(progTok) > 0 && err == nil {
				s.sendProgress(progTok, 1.0, "completed "+p.Name)
			}
			return out, err
		})
		// Dual-emit SEP-2663 (`resultType: "task"`, top-level `taskId`/`status`/`ttlMs`/`pollIntervalMs`)
		// alongside `2025-11-25` nested `task: TaskView` so both client generations work seamlessly.
		return map[string]any{
			"resultType":     "task",
			"taskId":         tv.TaskID,
			"status":         tv.Status,
			"createdAt":      tv.CreatedAt,
			"lastUpdatedAt":  tv.LastUpdatedAt,
			"ttlMs":          tv.TTLMS,
			"pollIntervalMs": tv.PollIntervalMS,
			"task":           tv,
		}, nil
	}

	var progTok json.RawMessage
	if p.Meta != nil {
		progTok = p.Meta.ProgressToken
	}
	s.reportToolEnter(p.Name)
	if len(progTok) > 0 {
		s.sendProgress(progTok, 0.1, "running "+p.Name)
	}
	out, err := t.run(reqCtx, s, args, nil)
	s.reportToolExit(p.Name)
	if err != nil {
		return toolText(err.Error(), true), nil
	}
	if len(progTok) > 0 {
		s.sendProgress(progTok, 1.0, "completed "+p.Name)
	}
	return encodeToolCallResult(out, out.IsError), nil
}

func (s *Server) reportToolEnter(name string) {
	if s.opts.Activity != nil && name != "ci.run" {
		s.opts.Activity.TouchModel("mcp:" + name)
	}
}

func (s *Server) reportToolExit(name string) {
	if s.opts.Activity != nil && name != "ci.run" {
		s.opts.Activity.TouchModel("")
	}
}

// encodeToolCallResult builds an MCP `CallToolResult` containing both
// `content[0].text` and `structuredContent` (when Data is a map/struct),
// adaptively keeping the combined payload within [MaxToolTextBytes] so
// Antigravity CLI's ~10 KB MCP wire cap is never exceeded.
func encodeToolCallResult(out toolOutput, isErr bool) map[string]any {
	if out.Data == nil {
		return toolText(out.Summary, isErr)
	}
	dataRaw, err := json.Marshal(out.Data)
	if err != nil {
		return toolText("marshal result: "+err.Error(), true)
	}

	text := out.Summary
	if text == "" {
		text = string(dataRaw)
	}

	// Only objects satisfy MCP structuredContent schema expectations cleanly.
	includeStructured := len(dataRaw) > 0 && dataRaw[0] == '{' && len(dataRaw) <= MaxToolTextBytes*2/3
	textBudget := MaxToolTextBytes
	if includeStructured {
		textBudget = max(1200, MaxToolTextBytes-len(dataRaw)-256)
	}
	res := map[string]any{
		"content": []map[string]any{{"type": "text", "text": capText(text, textBudget)}},
		"isError": isErr,
	}
	if includeStructured {
		var structured any
		if json.Unmarshal(dataRaw, &structured) == nil {
			res["structuredContent"] = structured
		}
	}
	return res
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

func (s *Server) resolveGraph() (preflight.Graph, string) {
	if s.opts.Graph != nil {
		return s.opts.Graph, s.opts.GraphPath
	}
	p := strings.TrimSpace(s.opts.GraphPath)
	if p == "" {
		// Auto-detect GemVM (/tmp/cine-graph-all) vs LG Gram (~/.local/share/cine-graph-all).
		if st, err := os.Stat("/tmp/cine-graph-all/.spannercg"); err == nil && st.IsDir() {
			p = "/tmp/cine-graph-all"
		} else if home, hErr := os.UserHomeDir(); hErr == nil && home != "" {
			p = filepath.Join(home, ".local", "share", "cine-graph-all")
		}
	}
	bin, _ := agy.ResolveSpannerCGBin("")
	return preflight.CLIGraph{Bin: bin, ProjectPath: p}, p
}

func (s *Server) recordCIReceipt(repo, headSHA, treeHash string) string {
	if repo == "" || headSHA == "" {
		return ""
	}
	s.receiptMu.Lock()
	s.receipts[repo] = ciReceipt{
		HeadSHA:  headSHA,
		TreeHash: treeHash,
		PassedAt: s.now().UTC(),
	}
	s.receiptMu.Unlock()
	if s.vault != nil {
		tok, err := s.vault.MintCIReceipt(repo, headSHA, treeHash, DefaultCIReceiptTTL)
		if err == nil {
			return tok
		}
	}
	return ""
}

func (s *Server) verifyCIReceipt(explicitToken, repo, headSHA, treeHash string) (string, bool) {
	if s.vault != nil {
		if tok, ok := s.vault.VerifyCIReceipt(explicitToken, repo, headSHA, treeHash); ok {
			return tok, true
		}
		// If caller supplied an explicit non-empty token that failed verification, fail closed!
		if strings.TrimSpace(explicitToken) != "" {
			return "", false
		}
	}
	s.receiptMu.Lock()
	rec, ok := s.receipts[repo]
	s.receiptMu.Unlock()
	if !ok || rec.HeadSHA != headSHA || rec.TreeHash != treeHash {
		return "", false
	}
	return "", true
}

func (s *Server) issuePreviewToken(toolName, message, argsDigest string, preview map[string]any) (toolOutput, error) {
	tok, exp, err := s.vault.MintPreviewToken(toolName, argsDigest, DefaultPreviewTokenTTL)
	if err != nil {
		return toolOutput{}, err
	}
	data := map[string]any{
		"status":        "preview_required",
		"tier":          "preview_token",
		"tool":          toolName,
		"preview_token": tok,
		"expires_at":    exp.Format(time.RFC3339),
		"preview":       preview,
	}
	md := fmt.Sprintf("**2-Phase Self-Check (`preview_required`)** — %s\nRe-call `%s` with identical arguments plus `\"preview_token\": %q` after verifying the preview.",
		message, toolName, tok)
	return toolOutput{Summary: md, Data: data}, nil
}

func (s *Server) stageHumanApproval(toolName, repo, summary, argsDigest string, preview map[string]any) (toolOutput, error) {
	rec, err := s.vault.Stage(toolName, repo, summary, argsDigest, preview, DefaultApprovalTTL)
	if err != nil {
		return toolOutput{}, err
	}
	data := map[string]any{
		"status":      "approval_required",
		"tier":        "human_gate",
		"tool":        toolName,
		"approval_id": rec.ApprovalID,
		"expires_at":  rec.ExpiresAt,
		"preview":     preview,
	}
	md := fmt.Sprintf("**Out-of-Band Human Approval Required (`%s`)** — %s\n"+
		"STOP and ask the human operator to run:\n"+
		"```bash\ncharness2go approve %s\n```\n"+
		"Then retry `%s` with identical arguments and `\"approval_id\": %q`.",
		rec.ApprovalID, summary, rec.ApprovalID, toolName, rec.ApprovalID)
	return toolOutput{Summary: md, Data: data}, nil
}
