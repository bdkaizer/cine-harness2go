package mcpcine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/mailbox"
)

// SEP-3415 (`io.modelcontextprotocol/events`) event type names.
const (
	EventGemPatchReady       = "gem.patch_ready"
	EventMailboxLeaseState   = "mailbox.lease_state"
	EventWorkerTaskLifecycle = "worker.task_lifecycle"
)

// EventOccurrence is one occurrence emitted by `events/poll`, `events/stream`,
// or `cine.events_poll`.
type EventOccurrence struct {
	EventID   string         `json:"eventId"`
	Type      string         `json:"type"`
	Timestamp string         `json:"timestamp"`
	Payload   map[string]any `json:"payload"`
}

// eventCursor is serialized into an opaque `evc1.<base64url>` cursor token so
// clients can resume event polling across disconnects or server restarts
// without losing cross-machine Google Drive / mailbox transitions.
type eventCursor struct {
	TaskSeq map[string]int    `json:"ts,omitempty"` // mcpTaskId -> milestoneSeq
	Leases  map[string]string `json:"ls,omitempty"` // mbTaskId  -> state|session|beats|expires
	Patches map[string]int64  `json:"ps,omitempty"` // metaFilename -> mtimeUnixNano
}

func encodeEventCursor(c eventCursor) string {
	raw, _ := json.Marshal(c)
	return "evc1." + base64.RawURLEncoding.EncodeToString(raw)
}

func decodeEventCursor(tok string) (eventCursor, error) {
	trimmed := strings.TrimSpace(tok)
	if trimmed == "" {
		return eventCursor{
			TaskSeq: map[string]int{},
			Leases:  map[string]string{},
			Patches: map[string]int64{},
		}, nil
	}
	body, ok := strings.CutPrefix(trimmed, "evc1.")
	if !ok {
		return eventCursor{}, fmt.Errorf("invalid event cursor format")
	}
	raw, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		return eventCursor{}, fmt.Errorf("invalid event cursor encoding: %w", err)
	}
	var c eventCursor
	if err := json.Unmarshal(raw, &c); err != nil {
		return eventCursor{}, fmt.Errorf("invalid event cursor payload: %w", err)
	}
	if c.TaskSeq == nil {
		c.TaskSeq = map[string]int{}
	}
	if c.Leases == nil {
		c.Leases = map[string]string{}
	}
	if c.Patches == nil {
		c.Patches = map[string]int64{}
	}
	return c, nil
}

func (s *Server) listEventDefs() []map[string]any {
	return []map[string]any{
		{
			"name":          EventGemPatchReady,
			"description":   "Fired when a new Workflow v3 `.patch` + `.meta.json` package lands in OutDir (e.g. synced from GemVM).",
			"deliveryModes": []string{"poll", "push"},
			"inputSchema":   openObj(map[string]any{"repo": strProp}),
			"payloadSchema": openObj(map[string]any{
				"repo":       strProp,
				"branch":     strProp,
				"ci_passed":  boolProp,
				"patch_path": strProp,
				"meta_path":  strProp,
			}, "patch_path", "meta_path"),
		},
		{
			"name":          EventMailboxLeaseState,
			"description":   "Fired when a mailbox task transitions lease state (`open`, `leased`, `released`, `expired`, `canceled`) or advances beats.",
			"deliveryModes": []string{"poll", "push"},
			"inputSchema":   openObj(map[string]any{"task_id": strProp}),
			"payloadSchema": openObj(map[string]any{
				"task_id":    strProp,
				"repo":       strProp,
				"state":      strProp,
				"session_id": strProp,
				"beats":      intProp,
			}, "task_id", "state"),
		},
		{
			"name":          EventWorkerTaskLifecycle,
			"description":   "Fired when an async MCP Task (`worker.dispatch` or async `ci.run`) changes phase milestone or reaches a terminal status.",
			"deliveryModes": []string{"poll", "push"},
			"inputSchema":   openObj(map[string]any{"task_id": strProp}),
			"payloadSchema": openObj(map[string]any{
				"taskId":        strProp,
				"toolName":      strProp,
				"status":        strProp,
				"statusMessage": strProp,
			}, "taskId", "status"),
		},
	}
}

// collectEventsDelta compares current server/mailbox/OutDir state against prev
// and returns new occurrences (filtered by allowedTypes when non-empty) plus
// the updated cursor.
func (s *Server) collectEventsDelta(prev eventCursor, allowedTypes []string) ([]EventOccurrence, eventCursor) {
	allow := func(typ string) bool {
		return len(allowedTypes) == 0 || slices.Contains(allowedTypes, typ)
	}
	next := eventCursor{
		TaskSeq: make(map[string]int, len(prev.TaskSeq)),
		Leases:  make(map[string]string, len(prev.Leases)),
		Patches: make(map[string]int64, len(prev.Patches)),
	}
	var events []EventOccurrence
	nowStr := s.now().UTC().Format(time.RFC3339Nano)

	// 1. Local async MCP Tasks (`worker.task_lifecycle`).
	for _, snap := range s.tasks.listWithSeq() {
		next.TaskSeq[snap.view.TaskID] = snap.seq
		oldSeq, seen := prev.TaskSeq[snap.view.TaskID]
		if (!seen || snap.seq > oldSeq) && allow(EventWorkerTaskLifecycle) {
			events = append(events, EventOccurrence{
				EventID:   fmt.Sprintf("evt-task-%s-%d", snap.view.TaskID, snap.seq),
				Type:      EventWorkerTaskLifecycle,
				Timestamp: snap.view.LastUpdatedAt,
				Payload: map[string]any{
					"taskId":        snap.view.TaskID,
					"toolName":      snap.view.ToolName,
					"status":        snap.view.Status,
					"statusMessage": snap.view.StatusMessage,
					"sessionId":     snap.view.SessionID,
					"mailboxTaskId": snap.view.MailboxTaskID,
				},
			})
		}
	}

	// 2. Mailbox lease states (`mailbox.lease_state`).
	if mbRoot := strings.TrimSpace(s.opts.MailboxDir); mbRoot != "" {
		if mb, err := mailbox.Open(mbRoot, s.now); err == nil {
			if sts, sErr := mb.Statuses(); sErr == nil {
				for _, st := range sts {
					sid, beats, exp := "", 0, ""
					if st.Lease != nil {
						sid = st.Lease.SessionID
						beats = st.Lease.Beats
						exp = st.Lease.ExpiresAt
					}
					fp := fmt.Sprintf("%s|%s|%d|%s", st.State, sid, beats, exp)
					next.Leases[st.Task.TaskID] = fp
					if prev.Leases[st.Task.TaskID] != fp && allow(EventMailboxLeaseState) {
						events = append(events, EventOccurrence{
							EventID:   fmt.Sprintf("evt-mb-%s-%s-%d", st.Task.TaskID, st.State, beats),
							Type:      EventMailboxLeaseState,
							Timestamp: nowStr,
							Payload: map[string]any{
								"task_id":    st.Task.TaskID,
								"repo":       st.Task.Repo,
								"state":      st.State,
								"session_id": sid,
								"beats":      beats,
								"expires_at": exp,
							},
						})
					}
				}
			}
		}
	}

	// 3. Workflow v3 `.patch` + `.meta.json` packages in OutDir (`gem.patch_ready`).
	if outDir := strings.TrimSpace(s.opts.OutDir); outDir != "" {
		if entries, err := os.ReadDir(outDir); err == nil {
			for _, e := range entries {
				name := e.Name()
				stem, ok := strings.CutSuffix(name, ".meta.json")
				if !ok || !e.Type().IsRegular() {
					continue
				}
				patchPath := filepath.Join(outDir, stem+".patch")
				pSt, pErr := os.Lstat(patchPath)
				if pErr != nil || !pSt.Mode().IsRegular() {
					continue
				}
				metaPath := filepath.Join(outDir, name)
				mSt, mErr := e.Info()
				if mErr != nil {
					continue
				}
				mtime := max(mSt.ModTime().UnixNano(), pSt.ModTime().UnixNano())
				next.Patches[name] = mtime
				if oldMtime, seen := prev.Patches[name]; (!seen || mtime > oldMtime) && allow(EventGemPatchReady) {
					payload := map[string]any{
						"stem":       stem,
						"patch_path": patchPath,
						"meta_path":  metaPath,
					}
					if rawMeta, rErr := os.ReadFile(metaPath); rErr == nil && len(rawMeta) <= 64<<10 {
						var metaDoc map[string]any
						if json.Unmarshal(rawMeta, &metaDoc) == nil {
							for _, k := range []string{"repo", "branch", "base_sha", "pr_title", "ci_passed"} {
								if v, exists := metaDoc[k]; exists {
									payload[k] = v
								}
							}
						}
					}
					events = append(events, EventOccurrence{
						EventID:   fmt.Sprintf("evt-patch-%s-%d", stem, mtime),
						Type:      EventGemPatchReady,
						Timestamp: mSt.ModTime().UTC().Format(time.RFC3339Nano),
						Payload:   payload,
					})
				}
			}
		}
	}

	return events, next
}

// PollEvents implements SEP-3415 `events/poll` with optional `wait_ms` long-poll
// (clamped to `0..30000`). When cursorTok is empty, it returns current active
// snapshot items plus a `nextCursor` ready for subsequent incremental polling.
func (s *Server) PollEvents(ctx context.Context, cursorTok string, types []string, waitMS int) (events []EventOccurrence, nextCursor string, err error) {
	prev, err := decodeEventCursor(cursorTok)
	if err != nil {
		return nil, "", err
	}
	for _, t := range types {
		switch t {
		case EventGemPatchReady, EventMailboxLeaseState, EventWorkerTaskLifecycle:
		default:
			return nil, "", fmt.Errorf("unknown event type %q", t)
		}
	}

	evs, next := s.collectEventsDelta(prev, types)
	if len(evs) > 0 || waitMS <= 0 {
		return capEvents(evs), encodeEventCursor(next), nil
	}
	if waitMS > maxTaskWaitMS {
		waitMS = maxTaskWaitMS
	}

	deadline := time.Now().Add(time.Duration(waitMS) * time.Millisecond)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return []EventOccurrence{}, encodeEventCursor(next), ctx.Err()
		case <-ticker.C:
			evs, next = s.collectEventsDelta(prev, types)
			if len(evs) > 0 || !time.Now().Before(deadline) {
				return capEvents(evs), encodeEventCursor(next), nil
			}
		}
	}
}

func capEvents(evs []EventOccurrence) []EventOccurrence {
	if evs == nil {
		return []EventOccurrence{}
	}
	if len(evs) > 32 {
		return evs[:32]
	}
	return evs
}

func (s *Server) handleEventsPoll(ctx context.Context, raw json.RawMessage) (any, *rpcError) {
	if s.role != RoleOrchestrator {
		return nil, &rpcError{Code: codeInvalidParams, Message: "events/poll requires orchestrator role"}
	}
	var p struct {
		Cursor string   `json:"cursor"`
		Types  []string `json:"types"`
		WaitMS int      `json:"wait_ms"`
	}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "invalid events/poll params"}
		}
	}
	evs, nextCur, err := s.PollEvents(ctx, p.Cursor, p.Types, p.WaitMS)
	if err != nil {
		return nil, &rpcError{Code: codeInvalidParams, Message: err.Error()}
	}
	return map[string]any{
		"events":     evs,
		"nextCursor": nextCur,
		"hasMore":    false,
	}, nil
}

func (s *Server) handleEventsStream(ctx context.Context, raw json.RawMessage) (any, *rpcError) {
	if s.role != RoleOrchestrator {
		return nil, &rpcError{Code: codeInvalidParams, Message: "events/stream requires orchestrator role"}
	}
	var p struct {
		Cursor     string   `json:"cursor"`
		Types      []string `json:"types"`
		DurationMS int      `json:"duration_ms"`
	}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "invalid events/stream params"}
		}
	}
	cur, err := decodeEventCursor(p.Cursor)
	if err != nil {
		return nil, &rpcError{Code: codeInvalidParams, Message: err.Error()}
	}
	dur := 5 * time.Second
	if p.DurationMS > 0 {
		dur = min(time.Duration(p.DurationMS)*time.Millisecond, 30*time.Second)
	}
	timer := time.NewTimer(dur)
	defer timer.Stop()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	emitted := 0
	emitBatch := func() {
		var evs []EventOccurrence
		evs, cur = s.collectEventsDelta(cur, p.Types)
		nextTok := encodeEventCursor(cur)
		for _, ev := range evs {
			emitted++
			s.sendNotification("notifications/events/event", map[string]any{
				"event":  ev,
				"cursor": nextTok,
			})
		}
	}
	emitBatch()
	for {
		select {
		case <-ctx.Done():
			return map[string]any{"emitted": emitted, "nextCursor": encodeEventCursor(cur)}, nil
		case <-timer.C:
			emitBatch()
			return map[string]any{"emitted": emitted, "nextCursor": encodeEventCursor(cur)}, nil
		case <-ticker.C:
			emitBatch()
		}
	}
}

func runCineEventsPoll(ctx context.Context, s *Server, args json.RawMessage, _ *TaskHandle) (toolOutput, error) {
	if s.role != RoleOrchestrator {
		return toolOutput{}, ErrForbidden
	}
	var a struct {
		Cursor string   `json:"cursor"`
		Types  []string `json:"types"`
		WaitMS int      `json:"wait_ms"`
	}
	if err := decode(args, &a); err != nil {
		return toolOutput{}, err
	}
	evs, nextCur, err := s.PollEvents(ctx, a.Cursor, a.Types, a.WaitMS)
	if err != nil {
		return toolOutput{}, err
	}
	data := map[string]any{
		"count":       len(evs),
		"events":      evs,
		"next_cursor": nextCur,
	}
	summary := fmt.Sprintf("Polled %d event(s); next cursor `%s`.", len(evs), capText(nextCur, 48))
	return toolOutput{Summary: summary, Data: data}, nil
}
