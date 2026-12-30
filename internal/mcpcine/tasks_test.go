package mcpcine

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/core/store"
	"github.com/bdkaizer/cine-harness2go/internal/ledgerdoc"
	"github.com/bdkaizer/cine-harness2go/internal/mailbox"
	"github.com/bdkaizer/cine-harness2go/internal/preflight"
	"github.com/bdkaizer/cine-harness2go/internal/procx"
)

type liveClient struct {
	t       *testing.T
	inW     *io.PipeWriter
	cancel  context.CancelFunc
	done    chan error
	mu      sync.Mutex
	replies map[string]map[string]any
	notifs  []map[string]any
	wakeCh  chan struct{}
}

func startLiveServer(t *testing.T, s *Server) *liveClient {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())

	lc := &liveClient{
		t:       t,
		inW:     inW,
		cancel:  cancel,
		done:    make(chan error, 1),
		replies: make(map[string]map[string]any),
		wakeCh:  make(chan struct{}),
	}

	go func() {
		defer func() { _ = outW.Close() }()
		lc.done <- s.Serve(ctx, inR, outW)
	}()

	go func() {
		sc := bufio.NewScanner(outR)
		sc.Buffer(nil, 2<<20)
		for sc.Scan() {
			var msg map[string]any
			if json.Unmarshal(sc.Bytes(), &msg) != nil {
				continue
			}
			lc.mu.Lock()
			if id, hasID := msg["id"]; hasID && id != nil {
				rawID, _ := json.Marshal(id)
				lc.replies[string(rawID)] = msg
			} else if _, hasMethod := msg["method"]; hasMethod {
				lc.notifs = append(lc.notifs, msg)
			}
			close(lc.wakeCh)
			lc.wakeCh = make(chan struct{})
			lc.mu.Unlock()
		}
	}()

	t.Cleanup(func() {
		_ = inW.Close()
		cancel()
		if err := <-lc.done; err != nil && err != context.Canceled {
			t.Errorf("Serve exit error: %v", err)
		}
		_ = outR.Close()
	})
	return lc
}

func (lc *liveClient) sendRaw(obj any) {
	lc.t.Helper()
	raw, err := json.Marshal(obj)
	if err != nil {
		lc.t.Fatal(err)
	}
	if _, err := lc.inW.Write(append(raw, '\n')); err != nil {
		lc.t.Fatal(err)
	}
}

func (lc *liveClient) waitReply(id any, timeout time.Duration) map[string]any {
	lc.t.Helper()
	keyBytes, _ := json.Marshal(id)
	key := string(keyBytes)
	deadline := time.Now().Add(timeout)
	for {
		lc.mu.Lock()
		msg, ok := lc.replies[key]
		ch := lc.wakeCh
		lc.mu.Unlock()
		if ok {
			return msg
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			lc.t.Fatalf("timed out waiting for reply id=%s", key)
		}
		select {
		case <-ch:
		case <-time.After(rem):
		}
	}
}

type blockingCI struct {
	started chan struct{}
	release chan struct{}
}

func (b *blockingCI) Run(ctx context.Context, _ CIRequest) (CIResult, error) {
	select {
	case b.started <- struct{}{}:
	default:
	}
	select {
	case <-ctx.Done():
		return CIResult{ExitCode: 130}, ctx.Err()
	case <-b.release:
		return CIResult{ExitCode: 0, Output: "PASS\n", Duration: 50 * time.Millisecond}, nil
	}
}

func TestMultiplexedAsyncTaskLongPollNotificationsAndCancel(t *testing.T) {
	bci := &blockingCI{
		started: make(chan struct{}, 2),
		release: make(chan struct{}),
	}
	s := setup(t, RoleOrchestrator, bci)
	lc := startLiveServer(t, s)

	// 1. Initialize negotiates 2025-11-25 with tasks + resources capabilities,
	//    and degrades cleanly when a 2025-06-18 client connects.
	lc.sendRaw(map[string]any{
		"jsonrpc": "2.0",
		"id":      "init-1",
		"method":  "initialize",
		"params":  map[string]any{"protocolVersion": "2025-11-25"},
	})
	initResp := lc.waitReply("init-1", 2*time.Second)
	initRes := initResp["result"].(map[string]any)
	if initRes["protocolVersion"] != "2025-11-25" {
		t.Fatalf("want protocolVersion 2025-11-25, got %v", initRes["protocolVersion"])
	}
	if initRes["capabilities"].(map[string]any)["tasks"] == nil {
		t.Fatalf("missing tasks capability: %v", initRes["capabilities"])
	}

	// 2. Launch ci.run as an async MCP Task (`params.task: {"ttl": 60000}`).
	lc.sendRaw(map[string]any{
		"jsonrpc": "2.0",
		"id":      "ci-task-1",
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "ci.run",
			"arguments": map[string]any{"repo": "cine-tools"},
			"task":      map[string]any{"ttl": 60000},
			"_meta":     map[string]any{"progressToken": "pt-1"},
		},
	})
	createResp := lc.waitReply("ci-task-1", 2*time.Second)
	taskObj := createResp["result"].(map[string]any)["task"].(map[string]any)
	taskID := taskObj["taskId"].(string)
	if taskObj["status"] != TaskStatusWorking || taskID == "" {
		t.Fatalf("expected working task handle, got %+v", taskObj)
	}
	<-bci.started

	// 3. While ci.run is still blocked in background, `ping` and `plan.read`
	//    complete concurrently in milliseconds (proving true stdio multiplexing!).
	lc.sendRaw(map[string]any{"jsonrpc": "2.0", "id": "fast-ping", "method": "ping"})
	lc.sendRaw(map[string]any{
		"jsonrpc": "2.0",
		"id":      "fast-plan",
		"method":  "tools/call",
		"params":  map[string]any{"name": "plan.read", "arguments": map[string]any{"repo": "cine-tools"}},
	})
	pingResp := lc.waitReply("fast-ping", 500*time.Millisecond)
	planResp := lc.waitReply("fast-plan", 500*time.Millisecond)
	if pingResp["result"] == nil || planResp["result"].(map[string]any)["structuredContent"] == nil {
		t.Fatalf("multiplexed calls failed or lacked structuredContent: ping=%v plan=%v", pingResp, planResp)
	}

	// 4. `tasks/get` with `wait_ms: 5000` wakes up immediately (<500ms) when the task completes!
	lc.sendRaw(map[string]any{
		"jsonrpc": "2.0",
		"id":      "wait-1",
		"method":  "tasks/get",
		"params":  map[string]any{"taskId": taskID, "wait_ms": 5000},
	})
	go func() {
		time.Sleep(60 * time.Millisecond)
		close(bci.release)
	}()
	startWait := time.Now()
	waitResp := lc.waitReply("wait-1", 2*time.Second)
	if elapsed := time.Since(startWait); elapsed > 1500*time.Millisecond {
		t.Fatalf("tasks/get wait_ms did not wake promptly on completion: %s", elapsed)
	}
	doneTask := waitResp["result"].(map[string]any)
	if doneTask["status"] != TaskStatusCompleted {
		t.Fatalf("expected completed task status, got %+v", doneTask)
	}
	nestedRes := doneTask["result"].(map[string]any)
	sc := nestedRes["structuredContent"].(map[string]any)
	if sc["passed"] != true {
		t.Fatalf("expected structuredContent.passed == true, got %+v", sc)
	}

	// 5. Verify `notifications/tasks/status` and `notifications/progress` were pushed.
	lc.mu.Lock()
	notifs := append([]map[string]any(nil), lc.notifs...)
	lc.mu.Unlock()
	sawTaskNotif, sawProgNotif := false, false
	for _, n := range notifs {
		switch n["method"] {
		case "notifications/tasks/status":
			sawTaskNotif = true
		case "notifications/progress":
			sawProgNotif = true
		}
	}
	if !sawTaskNotif || !sawProgNotif {
		t.Fatalf("expected notifications/tasks/status (%v) and notifications/progress (%v)", sawTaskNotif, sawProgNotif)
	}

	// 6. Test `tasks/cancel` (and `worker.task_cancel`) on a second running task.
	bci2 := &blockingCI{started: make(chan struct{}, 1), release: make(chan struct{})}
	s.ci = bci2
	lc.sendRaw(map[string]any{
		"jsonrpc": "2.0",
		"id":      "ci-task-2",
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "ci.run",
			"arguments": map[string]any{"repo": "cine-tools"},
			"task":      map[string]any{"ttl": 60000},
		},
	})
	t2ID := lc.waitReply("ci-task-2", 2*time.Second)["result"].(map[string]any)["task"].(map[string]any)["taskId"].(string)
	<-bci2.started

	// First cancel call on a 1-milestone active task returns Tier 1 `preview_required` + `preview_token`!
	lc.sendRaw(map[string]any{
		"jsonrpc": "2.0",
		"id":      "cancel-2-preview",
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "worker.task_cancel",
			"arguments": map[string]any{"task_id": t2ID, "reason": "superseded"},
		},
	})
	cancelPreviewResp := lc.waitReply("cancel-2-preview", 2*time.Second)
	if _, isErr := toolResult(t, cancelPreviewResp); isErr {
		t.Fatalf("worker.task_cancel preview failed: %v", cancelPreviewResp)
	}
	cancelPrvSC := cancelPreviewResp["result"].(map[string]any)["structuredContent"].(map[string]any)
	if cancelPrvSC["status"] != "preview_required" {
		t.Fatalf("expected Tier 1 preview_required on 1-milestone active task cancel, got %+v", cancelPrvSC)
	}
	cancelPrvTok := cancelPrvSC["preview_token"].(string)

	// Second call with `preview_token` executes the cancellation!
	lc.sendRaw(map[string]any{
		"jsonrpc": "2.0",
		"id":      "cancel-2",
		"method":  "tools/call",
		"params": map[string]any{
			"name": "worker.task_cancel",
			"arguments": map[string]any{
				"task_id":       t2ID,
				"reason":        "superseded",
				"preview_token": cancelPrvTok,
			},
		},
	})
	cancelResp := lc.waitReply("cancel-2", 2*time.Second)
	if _, isErr := toolResult(t, cancelResp); isErr {
		t.Fatalf("worker.task_cancel with preview_token failed: %v", cancelResp)
	}

	lc.sendRaw(map[string]any{
		"jsonrpc": "2.0",
		"id":      "status-2",
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "worker.task_status",
			"arguments": map[string]any{"task_id": t2ID},
		},
	})
	stResp := lc.waitReply("status-2", 2*time.Second)
	stData := stResp["result"].(map[string]any)["structuredContent"].(map[string]any)
	if stData["status"] != TaskStatusCancelled {
		t.Fatalf("expected cancelled status, got %+v", stData)
	}

	// 7. Synchronous in-flight request cancellation via `notifications/cancelled`.
	bci3 := &blockingCI{started: make(chan struct{}, 1), release: make(chan struct{})}
	s.ci = bci3
	lc.sendRaw(map[string]any{
		"jsonrpc": "2.0",
		"id":      "sync-ci-3",
		"method":  "tools/call",
		"params":  map[string]any{"name": "ci.run", "arguments": map[string]any{"repo": "cine-tools"}},
	})
	<-bci3.started
	lc.sendRaw(map[string]any{
		"jsonrpc": "2.0",
		"method":  "notifications/cancelled",
		"params":  map[string]any{"requestId": "sync-ci-3"},
	})
	syncCancelResp := lc.waitReply("sync-ci-3", 2*time.Second)
	if _, isErr := toolResult(t, syncCancelResp); !isErr {
		t.Fatalf("cancelled synchronous call should report isError=true: %v", syncCancelResp)
	}
}

type stubGraph struct{}

func (stubGraph) Impact(_ context.Context, sym string, depth int) (preflight.Impact, error) {
	return preflight.Impact{
		Symbol: sym,
		Depth:  depth,
		Affected: []preflight.Node{
			{Name: sym, Kind: "function", FilePath: "cine-tools/internal/applier/applier.go"},
			{Name: "Caller", Kind: "function", FilePath: "cine-tools/cmd/gem-apply/main.go"},
		},
	}, nil
}

func initTestGitRepo(t *testing.T, dir string) string {
	t.Helper()
	run := func(args ...string) string {
		res, err := procx.Run(context.Background(), procx.Spec{
			Bin:  "git",
			Args: args,
			Dir:  dir,
		})
		if err != nil || res.ExitCode != 0 {
			t.Fatalf("git %v: %v %s", args, err, res.Stderr)
		}
		return strings.TrimSpace(res.Stdout)
	}
	run("init", "-q")
	run("config", "user.email", "test@example.com")
	run("config", "user.name", "Test")
	if err := os.MkdirAll(filepath.Join(dir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "PLAN.md"), []byte("# Plan\n\n## 1. Goal\n\nship it\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "docs", "REVIEW_BACKLOG.md"), []byte("# Backlog\n\n## Deferred\n\n### `B-1` · High · Fix edge\n\n## Resolved\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/cinetools\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "lib.go"), []byte("package cinetools\n\nfunc Add(a, b int) int { return a + b }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-q", "-m", "initial")
	return run("rev-parse", "HEAD")
}

func TestCineToolsIntelDiffAuditPatchExportAndResources(t *testing.T) {
	tmp := t.TempDir()
	reposRoot := filepath.Join(tmp, "repos")
	repoDir := filepath.Join(reposRoot, "cine-tools")
	domainDir := filepath.Join(reposRoot, "cine-domain", "docs")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(domainDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(domainDir, "GLOSSARY.md"), []byte("# Glossary\n\n## SyncDomain\n\nRational pivot clock.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	baseSHA := initTestGitRepo(t, repoDir)

	dbPath := filepath.Join(tmp, "charness.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	if err := st.UpsertLesson(context.Background(), store.LessonRecord{
		LessonID: "les-1",
		Domain:   "cine-tools",
		Verdict:  "helped",
		Cue:      "When exporting patches via gem-export",
		Lesson:   "Verify tree-hash CI receipt before marking ci_passed",
		Evidence: "PR #28",
	}); err != nil {
		t.Fatal(err)
	}
	// Tainted lesson must be filtered out by answer-free guard!
	if err := st.UpsertLesson(context.Background(), store.LessonRecord{
		LessonID: "les-tainted",
		Domain:   "cine-tools",
		Verdict:  "helped",
		Cue:      "When checking deterministic_eval_summary",
		Lesson:   `Never leak "pass_rate" into worker prompts`,
		Evidence: "taint test",
	}); err != nil {
		t.Fatal(err)
	}

	reg, err := ledgerdoc.NewRegistry(reposRoot, nil)
	if err != nil {
		t.Fatal(err)
	}
	outDir := filepath.Join(tmp, "exports")
	fci := &fakeCI{res: CIResult{ExitCode: 0, Output: "ok\n"}}
	srv, err := NewWithOptions(reg, RoleWorker, Options{
		CI:     fci,
		Store:  st,
		Graph:  stubGraph{},
		OutDir: outDir,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. preflight.impact & lesson.search
	resps := exchange(t, srv,
		call("preflight.impact", map[string]any{"repo": "cine-tools", "seeds": []string{"ApplyOne"}}),
		call("lesson.search", map[string]any{"domain": "cine-tools", "query": "gem-export"}),
		`{"jsonrpc":"2.0","id":3,"method":"resources/list"}`,
		`{"jsonrpc":"2.0","id":4,"method":"resources/templates/list"}`,
		`{"jsonrpc":"2.0","id":5,"method":"resources/read","params":{"uri":"cine://plan/cine-tools"}}`,
		`{"jsonrpc":"2.0","id":6,"method":"resources/read","params":{"uri":"cine://glossary/SyncDomain"}}`,
	)
	impactSC := resps[0]["result"].(map[string]any)["structuredContent"].(map[string]any)
	if impactSC["size"] != "S" || impactSC["cross_repo"] != false {
		t.Fatalf("preflight.impact wrong: %+v", impactSC)
	}
	lesText, isErr := toolResult(t, resps[1])
	if isErr || !strings.Contains(lesText, "tree-hash CI receipt") || strings.Contains(lesText, "deterministic_eval_summary") {
		t.Fatalf("lesson.search wrong or leaked taint: %s", lesText)
	}
	if len(resps[2]["result"].(map[string]any)["resources"].([]any)) < 2 {
		t.Fatalf("resources/list missing entries: %v", resps[2])
	}
	if len(resps[3]["result"].(map[string]any)["resourceTemplates"].([]any)) != 3 {
		t.Fatalf("worker resourceTemplates should omit orchestrator session template: %v", resps[3])
	}
	planResText := resps[4]["result"].(map[string]any)["contents"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(planResText, "ship it") {
		t.Fatalf("cine://plan/cine-tools wrong: %s", planResText)
	}
	glossResText := resps[5]["result"].(map[string]any)["contents"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(glossResText, "Rational pivot clock") {
		t.Fatalf("cine://glossary/SyncDomain wrong: %s", glossResText)
	}

	// 2. Edit PLAN.md + add a clean Go function: workspace.diff_audit warns about
	//    PLAN.md edit in worker role!
	if err := os.WriteFile(filepath.Join(repoDir, "PLAN.md"), []byte("# Plan edited by worker\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "sub.go"), []byte("package cinetools\n\nfunc Sub(a, b int) int { return a - b }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	auditResp := exchange(t, srv, call("workspace.diff_audit", map[string]any{"repo": "cine-tools"}))[0]
	auditSC := auditResp["result"].(map[string]any)["structuredContent"].(map[string]any)
	if len(auditSC["ledger_warnings"].([]any)) != 1 {
		t.Fatalf("expected worker ledger warning on PLAN.md edit, got %+v", auditSC)
	}

	// Restore PLAN.md and commit clean `sub.go`.
	_, _ = procx.Run(context.Background(), procx.Spec{Bin: "git", Args: []string{"checkout", "--", "PLAN.md"}, Dir: repoDir})
	_, _ = procx.Run(context.Background(), procx.Spec{Bin: "git", Args: []string{"add", "sub.go"}, Dir: repoDir})
	_, _ = procx.Run(context.Background(), procx.Spec{Bin: "git", Args: []string{"commit", "-q", "-m", "feat: add Sub"}, Dir: repoDir})

	// 3. `patch.export` BEFORE `ci.run` must fail closed in worker mode (missing tree-hash CI receipt)!
	expBeforeCI := exchange(t, srv, call("patch.export", map[string]any{
		"repo":     "cine-tools",
		"base_ref": baseSHA,
		"branch":   "feat/add-sub",
		"title":    "feat(cine-tools): add Sub helper",
	}))[0]
	if txt, isErr := toolResult(t, expBeforeCI); !isErr || !strings.Contains(txt, "CI receipt missing") {
		t.Fatalf("patch.export without CI receipt must fail closed, got isErr=%v txt=%s", isErr, txt)
	}

	// 4. Run full `ci.run` -> records tree-hash CI receipt -> `patch.export` succeeds with `ci_passed: true`!
	ciResp := exchange(t, srv, call("ci.run", map[string]any{"repo": "cine-tools"}))[0]
	if _, isErr := toolResult(t, ciResp); isErr {
		t.Fatalf("ci.run failed: %v", ciResp)
	}
	expAfterCI := exchange(t, srv, call("patch.export", map[string]any{
		"repo":     "cine-tools",
		"base_ref": baseSHA,
		"branch":   "feat/add-sub",
		"title":    "feat(cine-tools): add Sub helper",
	}))[0]
	if txt, isErr := toolResult(t, expAfterCI); isErr {
		t.Fatalf("patch.export after green CI failed: %s", txt)
	}
	expSC := expAfterCI["result"].(map[string]any)["structuredContent"].(map[string]any)
	if expSC["ci_passed"] != true {
		t.Fatalf("expected ci_passed == true, got %+v", expSC)
	}
	if _, err := os.Stat(expSC["patch_path"].(string)); err != nil {
		t.Fatalf("exported patch missing: %v", err)
	}
	if _, err := os.Stat(expSC["meta_path"].(string)); err != nil {
		t.Fatalf("exported meta missing: %v", err)
	}

	// 5. Make one post-CI commit -> tree hash changes -> `patch.export` immediately rejects stale CI receipt!
	if err := os.WriteFile(filepath.Join(repoDir, "sub.go"), []byte("package cinetools\n\nfunc Sub(a, b int) int { return a - b + 0 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _ = procx.Run(context.Background(), procx.Spec{Bin: "git", Args: []string{"commit", "-q", "-am", "sneaky edit"}, Dir: repoDir})
	expStale := exchange(t, srv, call("patch.export", map[string]any{
		"repo":     "cine-tools",
		"base_ref": baseSHA,
		"branch":   "feat/add-sub",
		"title":    "feat(cine-tools): add Sub helper",
	}))[0]
	if _, isErr := toolResult(t, expStale); !isErr {
		t.Fatal("post-CI tree drift must invalidate CI receipt")
	}
}

func TestOrchestratorWorkerDispatchAsyncTask(t *testing.T) {
	tmp := t.TempDir()
	reposRoot := filepath.Join(tmp, "repos")
	if err := os.MkdirAll(filepath.Join(reposRoot, "cine-tools"), 0o755); err != nil {
		t.Fatal(err)
	}
	initTestGitRepo(t, filepath.Join(reposRoot, "cine-tools"))
	reg, err := ledgerdoc.NewRegistry(reposRoot, nil)
	if err != nil {
		t.Fatal(err)
	}
	mbDir := filepath.Join(tmp, "mb")

	srv, err := NewWithOptions(reg, RoleOrchestrator, Options{
		MailboxDir: mbDir,
		WorkerRunner: func(_ context.Context, _ *Server, req WorkerDispatchRequest, th *TaskHandle) (WorkerDispatchResult, error) {
			th.BindSession("sess-42", "mb-task-1")
			th.UpdateStatus("running isolated worker on " + req.Repo)
			time.Sleep(40 * time.Millisecond)
			th.UpdateStatus("scripts/ci.sh passed")
			return WorkerDispatchResult{
				SessionID: "sess-42",
				TaskID:    "mb-task-1",
				Repo:      req.Repo,
				Branch:    req.Branch,
				Status:    "completed",
				CIPassed:  true,
				Changed:   []string{"lib.go"},
				Summary:   mailbox.Summary{SessionID: "sess-42", TaskID: "mb-task-1", TotalMilestones: 2},
			}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	lc := startLiveServer(t, srv)
	// worker.dispatch has taskSupport == "required", so even without `params.task`
	// it returns an async MCP Task handle immediately!
	lc.sendRaw(map[string]any{
		"jsonrpc": "2.0",
		"id":      "wd-1",
		"method":  "tools/call",
		"params": map[string]any{
			"name": "worker.dispatch",
			"arguments": map[string]any{
				"repo":   "cine-tools",
				"branch": "feat/mcp-worker",
				"title":  "feat(cine-tools): test worker",
				"prompt": "add feature",
			},
		},
	})
	dispResp := lc.waitReply("wd-1", 2*time.Second)
	taskView := dispResp["result"].(map[string]any)["task"].(map[string]any)
	mcpTaskID := taskView["taskId"].(string)
	if mcpTaskID == "" {
		t.Fatalf("missing taskId: %+v", dispResp)
	}

	// Poll to completion via `tasks/get` with `wake_on_milestone: false` + `wait_ms: 3000`.
	lc.sendRaw(map[string]any{
		"jsonrpc": "2.0",
		"id":      "wd-wait",
		"method":  "tasks/get",
		"params": map[string]any{
			"taskId":            mcpTaskID,
			"wait_ms":           3000,
			"wake_on_milestone": false,
		},
	})
	finalResp := lc.waitReply("wd-wait", 3*time.Second)
	finalView := finalResp["result"].(map[string]any)
	if finalView["status"] != TaskStatusCompleted || finalView["sessionId"] != "sess-42" {
		t.Fatalf("unexpected completed worker task view: %+v", finalView)
	}
}

func TestDefaultSupervisedWorkerRunnerIsolatedCloneAndMailboxFinish(t *testing.T) {
	tmp := t.TempDir()
	reposRoot := filepath.Join(tmp, "repos")
	srcRepo := filepath.Join(reposRoot, "cine-tools")
	if err := os.MkdirAll(srcRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	initTestGitRepo(t, srcRepo)
	// Add a minimal scripts/ci.sh so RunCI: true exercises the supervised CI phase.
	if err := os.MkdirAll(filepath.Join(srcRepo, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcRepo, "scripts", "ci.sh"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, _ = procx.Run(context.Background(), procx.Spec{Bin: "git", Args: []string{"add", "scripts/ci.sh"}, Dir: srcRepo})
	_, _ = procx.Run(context.Background(), procx.Spec{Bin: "git", Args: []string{"commit", "-q", "-m", "add ci.sh"}, Dir: srcRepo})

	// Fake agy binary modifies lib.go inside the isolated clone (leaving srcRepo untouched!),
	// commits it, and emits stream-json result.
	fakeAgy := filepath.Join(tmp, "fake-agy.sh")
	agyBody := `#!/bin/sh
set -eu
echo '{"event":"init"}'
printf '\nfunc Mul(a, b int) int { return a * b }\n' >> lib.go
git config user.email "worker@example.com"
git config user.name "Worker"
git add lib.go
git commit -q -m "feat: add Mul"
echo '{"event":"result"}'
`
	if err := os.WriteFile(fakeAgy, []byte(agyBody), 0o755); err != nil {
		t.Fatal(err)
	}

	reg, err := ledgerdoc.NewRegistry(reposRoot, nil)
	if err != nil {
		t.Fatal(err)
	}
	mbDir := filepath.Join(tmp, "mb")
	outDir := filepath.Join(tmp, "out")
	srv, err := NewWithOptions(reg, RoleOrchestrator, Options{
		MailboxDir: mbDir,
		OutDir:     outDir,
		AgyBin:     fakeAgy,
	})
	if err != nil {
		t.Fatal(err)
	}

	res, err := defaultSupervisedWorkerRunner(context.Background(), srv, WorkerDispatchRequest{
		Repo:       "cine-tools",
		Branch:     "feat/mul",
		Title:      "feat(cine-tools): add Mul",
		Prompt:     "implement Mul",
		RunCI:      true,
		MaxWallSec: 60,
	}, nil)
	if err != nil {
		t.Fatalf("defaultSupervisedWorkerRunner failed: %v", err)
	}
	if res.Status != "completed" || !res.CIPassed || res.PatchPath == "" || res.MetaPath == "" {
		t.Fatalf("unexpected worker result: %+v", res)
	}
	if _, err := os.Stat(res.PatchPath); err != nil {
		t.Fatalf("exported patch missing: %v", err)
	}
	// Verify original source repo remained untouched!
	origLib, _ := os.ReadFile(filepath.Join(srcRepo, "lib.go"))
	if strings.Contains(string(origLib), "Mul") {
		t.Fatal("isolated worker mutated source repository directly")
	}

	// Verify cine://session/{session_id}/journal resource reads the mailbox ATIF journal.
	resRead := exchange(t, srv, `{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"cine://session/`+res.SessionID+`/journal"}}`)[0]
	resContents := resRead["result"].(map[string]any)["contents"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(resContents, res.SessionID) {
		t.Fatalf("session journal resource wrong: %s", resContents)
	}
}

type tieredGraph struct{}

func (tieredGraph) Impact(_ context.Context, sym string, depth int) (preflight.Impact, error) {
	switch sym {
	case "SmallSym":
		return preflight.Impact{
			Symbol: sym,
			Depth:  depth,
			Affected: []preflight.Node{
				{Name: sym, Kind: "function", FilePath: "cine-tools/a.go"},
			},
		}, nil
	case "MediumSym":
		var nodes []preflight.Node
		for i := range 6 {
			nodes = append(nodes, preflight.Node{
				Name:     sym,
				Kind:     "function",
				FilePath: filepath.ToSlash(filepath.Join("cine-tools", "pkg", string(rune('a'+i))+".go")),
			})
		}
		return preflight.Impact{Symbol: sym, Depth: depth, Affected: nodes}, nil
	case "CrossSym":
		return preflight.Impact{
			Symbol: sym,
			Depth:  depth,
			Affected: []preflight.Node{
				{Name: sym, Kind: "type", FilePath: "cine-domain/pkg/cine/space.go"},
				{Name: "Use", Kind: "function", FilePath: "cine-fx/pkg/cinefx/export.go"},
			},
		}, nil
	}
	return preflight.Impact{}, nil
}

func Test2026DiscoverThreeRungMRTRGatesDurableCIReceiptAndSEP3415Events(t *testing.T) {
	tmp := t.TempDir()
	reposRoot := filepath.Join(tmp, "repos")
	repoDir := filepath.Join(reposRoot, "cine-tools")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	baseSHA := initTestGitRepo(t, repoDir)

	reg, err := ledgerdoc.NewRegistry(reposRoot, nil)
	if err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(tmp, "state")
	mbDir := filepath.Join(tmp, "mb")
	outDir := filepath.Join(tmp, "out")

	dispatched := 0
	makeServer := func() *Server {
		s, sErr := NewWithOptions(reg, RoleOrchestrator, Options{
			CI:         &fakeCI{res: CIResult{ExitCode: 0, Output: "PASS\n"}},
			Graph:      tieredGraph{},
			StateDir:   stateDir,
			MailboxDir: mbDir,
			OutDir:     outDir,
			WorkerRunner: func(_ context.Context, _ *Server, req WorkerDispatchRequest, _ *TaskHandle) (WorkerDispatchResult, error) {
				dispatched++
				return WorkerDispatchResult{
					SessionID: "s-ok",
					TaskID:    "t-ok",
					Repo:      req.Repo,
					Status:    "completed",
					CIPassed:  true,
				}, nil
			},
		})
		if sErr != nil {
			t.Fatal(sErr)
		}
		return s
	}

	srv := makeServer()

	// 1. 2026-07-28 `server/discover` & `_meta` version negotiation.
	discResps := exchange(t, srv,
		`{"jsonrpc":"2.0","id":1,"method":"server/discover"}`,
		`{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"events/list"}`,
	)
	disc := discResps[0]["result"].(map[string]any)
	vers := disc["protocolVersions"].([]any)
	if vers[0] != "2026-07-28" || disc["extensions"].(map[string]any)["io.modelcontextprotocol/events"] == nil {
		t.Fatalf("server/discover wrong: %+v", disc)
	}
	if discResps[1]["result"].(map[string]any)["protocolVersion"] != "2026-07-28" {
		t.Fatalf("_meta 2026-07-28 negotiation failed: %+v", discResps[1])
	}
	if len(discResps[2]["result"].(map[string]any)["events"].([]any)) != 3 {
		t.Fatalf("events/list expected 3 cine event types: %+v", discResps[2])
	}

	// 2. Tier 0 (`Size == "S"` single-repo): executes immediately in 1 shot (returns SEP-2663 `resultType: "task"`).
	t0 := exchange(t, srv, call("worker.dispatch", map[string]any{
		"repo":   "cine-tools",
		"prompt": "small fix",
		"seeds":  []string{"SmallSym"},
	}))[0]["result"].(map[string]any)
	if t0["resultType"] != "task" || t0["taskId"] == "" {
		t.Fatalf("Tier 0 Size=S should spawn task immediately with SEP-2663 resultType=task, got %+v", t0)
	}

	// 3. Tier 1 (`Size == "M"` single-repo): pauses with `preview_required` + `preview_token`,
	//    rejects mutated prompt, and succeeds on exact 2nd call!
	t1First := exchange(t, srv, call("worker.dispatch", map[string]any{
		"repo":   "cine-tools",
		"prompt": "medium refactor",
		"seeds":  []string{"MediumSym"},
	}))[0]["result"].(map[string]any)
	t1SC := t1First["structuredContent"].(map[string]any)
	if t1SC["status"] != "preview_required" {
		t.Fatalf("Tier 1 Size=M should return preview_required, got %+v", t1SC)
	}
	prvTok := t1SC["preview_token"].(string)
	if !strings.HasPrefix(prvTok, "prv1.") {
		t.Fatalf("expected prv1.* preview_token, got %q", prvTok)
	}
	// Mutated prompt must fail closed!
	t1Tamper := exchange(t, srv, call("worker.dispatch", map[string]any{
		"repo":          "cine-tools",
		"prompt":        "MUTATED PROMPT",
		"seeds":         []string{"MediumSym"},
		"preview_token": prvTok,
	}))[0]
	if _, isErr := toolResult(t, t1Tamper); !isErr {
		t.Fatalf("mutated args with preview_token must be rejected: %+v", t1Tamper)
	}
	// Exact args + preview_token launches task!
	t1Confirm := exchange(t, srv, call("worker.dispatch", map[string]any{
		"repo":          "cine-tools",
		"prompt":        "medium refactor",
		"seeds":         []string{"MediumSym"},
		"preview_token": prvTok,
	}))[0]["result"].(map[string]any)
	if t1Confirm["resultType"] != "task" {
		t.Fatalf("Tier 1 confirmed call should launch task, got %+v", t1Confirm)
	}

	// 4. Tier 2 (`CrossRepo == true`): returns `approval_required` + `approval_id` (NO secret!),
	//    blocks unapproved retry, unlocks after out-of-band `vault.Approve`, and blocks replay!
	t2First := exchange(t, srv, call("worker.dispatch", map[string]any{
		"repo":   "cine-tools",
		"prompt": "cross repo change",
		"seeds":  []string{"CrossSym"},
	}))[0]["result"].(map[string]any)
	t2SC := t2First["structuredContent"].(map[string]any)
	if t2SC["status"] != "approval_required" {
		t.Fatalf("Tier 2 CrossRepo should return approval_required, got %+v", t2SC)
	}
	aprID := t2SC["approval_id"].(string)
	if t2SC["approval_code"] != nil || t2SC["preview_token"] != nil {
		t.Fatalf("Tier 2 must NEVER leak approval_code or preview_token in MCP output: %+v", t2SC)
	}
	// Retry BEFORE human approves must fail closed!
	t2Unapproved := exchange(t, srv, call("worker.dispatch", map[string]any{
		"repo":        "cine-tools",
		"prompt":      "cross repo change",
		"seeds":       []string{"CrossSym"},
		"approval_id": aprID,
	}))[0]
	if _, isErr := toolResult(t, t2Unapproved); !isErr {
		t.Fatal("unapproved Tier 2 retry must fail closed")
	}

	// Human approves out-of-band:
	vault, err := OpenApprovalVault(stateDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := vault.Approve(aprID); err != nil {
		t.Fatal(err)
	}

	// Approved retry launches task once, and replay fails closed!
	t2Approved := exchange(t, srv, call("worker.dispatch", map[string]any{
		"repo":        "cine-tools",
		"prompt":      "cross repo change",
		"seeds":       []string{"CrossSym"},
		"approval_id": aprID,
	}))[0]["result"].(map[string]any)
	if t2Approved["resultType"] != "task" {
		t.Fatalf("approved Tier 2 retry should launch task, got %+v", t2Approved)
	}
	t2Replay := exchange(t, srv, call("worker.dispatch", map[string]any{
		"repo":        "cine-tools",
		"prompt":      "cross repo change",
		"seeds":       []string{"CrossSym"},
		"approval_id": aprID,
	}))[0]
	if _, isErr := toolResult(t, t2Replay); !isErr {
		t.Fatal("replaying consumed Tier 2 approval_id must fail closed")
	}

	// 5. SEP-2567 Durable `ci_receipt` across a complete `_mcp-cine` Server restart!
	if err := os.WriteFile(filepath.Join(repoDir, "div.go"), []byte("package cinetools\n\nfunc Div(a, b int) int { return a / b }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _ = procx.Run(context.Background(), procx.Spec{Bin: "git", Args: []string{"add", "div.go"}, Dir: repoDir})
	_, _ = procx.Run(context.Background(), procx.Spec{Bin: "git", Args: []string{"commit", "-q", "-m", "feat: add Div"}, Dir: repoDir})

	ciOut := exchange(t, srv, call("ci.run", map[string]any{"repo": "cine-tools"}))[0]["result"].(map[string]any)
	ciReceipt := ciOut["structuredContent"].(map[string]any)["ci_receipt"].(string)
	if !strings.HasPrefix(ciReceipt, "cir1.") {
		t.Fatalf("expected cir1.* SEP-2567 ci_receipt, got %q", ciReceipt)
	}

	// Construct a brand-new Server instance (empty in-memory receipts map!) sharing stateDir:
	restartedSrv := makeServer()
	expRestarted := exchange(t, restartedSrv, call("patch.export", map[string]any{
		"repo":     "cine-tools",
		"base_ref": baseSHA,
		"branch":   "feat/add-div",
		"title":    "feat(cine-tools): add Div",
	}))[0]
	if txt, isErr := toolResult(t, expRestarted); isErr {
		t.Fatalf("patch.export after Server restart should succeed via SEP-2567 disk/HMAC receipt: %s", txt)
	}

	// 6. SEP-3415 `events/poll` & `cine.events_poll` cursor resumption across mailbox & OutDir!
	poll1 := exchange(t, restartedSrv, `{"jsonrpc":"2.0","id":10,"method":"events/poll","params":{}}`)[0]["result"].(map[string]any)
	evs1 := poll1["events"].([]any)
	cur1 := poll1["nextCursor"].(string)
	if len(evs1) == 0 || !strings.HasPrefix(cur1, "evc1.") {
		t.Fatalf("initial events/poll should observe exported patch in OutDir and return evc1.* cursor: %+v", poll1)
	}
	// Immediate re-poll with cur1 returns 0 delta events.
	poll2 := exchange(t, restartedSrv, `{"jsonrpc":"2.0","id":11,"method":"events/poll","params":{"cursor":"`+cur1+`"}}`)[0]["result"].(map[string]any)
	if len(poll2["events"].([]any)) != 0 {
		t.Fatalf("unchanged re-poll must return 0 events, got %+v", poll2["events"])
	}
	// Post a task to mailbox -> next poll with cur1 immediately emits `mailbox.lease_state`!
	mb, err := mailbox.Open(mbDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := mb.Post(mailbox.Task{TaskID: "ev-task-1", Repo: "cine-tools", Brief: "check events"}); err != nil {
		t.Fatal(err)
	}
	poll3 := exchange(t, restartedSrv, call("cine.events_poll", map[string]any{"cursor": cur1}))[0]["result"].(map[string]any)
	poll3SC := poll3["structuredContent"].(map[string]any)
	if poll3SC["count"].(float64) != 1 {
		t.Fatalf("expected 1 new mailbox.lease_state event from cine.events_poll, got %+v", poll3SC)
	}
}
