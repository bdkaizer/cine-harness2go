package mcpcine

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/ledgerdoc"
)

type fakeCI struct {
	got CIRequest
	res CIResult
}

func (f *fakeCI) Run(_ context.Context, req CIRequest) (CIResult, error) {
	f.got = req
	return f.res, nil
}

func setup(t *testing.T, role Role, ci CIRunner) *Server {
	t.Helper()
	root := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("cine-tools/PLAN.md", "# Plan\n\n## 1. Status\n\nall good\n\n## 2. Roadmap\n\n- next\n")
	write("cine-tools/docs/REVIEW_BACKLOG.md", "# B\n\n## Deferred\n\n### `T-1` · Low · Old item\n\nbody\n\n## Resolved\n")
	write("cine-domain/docs/GLOSSARY.md", "# Glossary\n\n## StageSpace\n\nRight-handed meters.\n\n## Attitude\n\nZ-X'-Y'' DeciDegree.\n")
	write("cine-domain/schemas/scene.schema.json", `{"title":"Attitude holder"}`)
	reg, err := ledgerdoc.NewRegistry(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(reg, role, ci)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// exchange sends newline-delimited requests and returns decoded responses
// sorted by request order (ignoring server push notifications; see liveSession
// tests for streaming notification & multiplexed task assertions).
func exchange(t *testing.T, s *Server, reqs ...string) []map[string]any {
	t.Helper()
	// Ensure sequential requests in table tests have unique IDs when using call()
	// and execute in deterministic order for stateful ledger tests.
	var resps []map[string]any
	for _, req := range reqs {
		var out strings.Builder
		if err := s.Serve(context.Background(), strings.NewReader(req+"\n"), &out); err != nil {
			t.Fatal(err)
		}
		sc := bufio.NewScanner(strings.NewReader(out.String()))
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			var m map[string]any
			if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
				t.Fatalf("bad response %q: %v", sc.Text(), err)
			}
			if _, hasMethod := m["method"]; hasMethod && m["id"] == nil {
				continue // skip push notifications in synchronous helper
			}
			resps = append(resps, m)
		}
	}
	return resps
}

func call(name string, args any) string {
	raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
	return string(raw)
}

func toolResult(t *testing.T, resp map[string]any) (text string, isErr bool) {
	t.Helper()
	res, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result: %v", resp)
	}
	content := res["content"].([]any)[0].(map[string]any)
	return content["text"].(string), res["isError"].(bool)
}

func TestInitializeListAndNotifications(t *testing.T) {
	s := setup(t, RoleWorker, &fakeCI{})
	resps := exchange(t, s,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"nope"}`,
		`not json`,
	)
	if len(resps) != 4 {
		t.Fatalf("want 4 responses (notification silent), got %d: %v", len(resps), resps)
	}
	if resps[0]["result"].(map[string]any)["serverInfo"].(map[string]any)["name"] != "cine-mcp" {
		t.Fatalf("bad initialize: %v", resps[0])
	}
	names := map[string]bool{}
	for _, tl := range resps[1]["result"].(map[string]any)["tools"].([]any) {
		names[tl.(map[string]any)["name"].(string)] = true
	}
	if names["backlog.defer"] || names["backlog.resolve"] || !names["backlog.list"] || !names["ci.run"] {
		t.Fatalf("worker tool list wrong: %v", names)
	}
	if resps[2]["error"].(map[string]any)["code"].(float64) != codeMethodNotFound {
		t.Fatalf("want method not found: %v", resps[2])
	}
	if resps[3]["error"].(map[string]any)["code"].(float64) != codeParse {
		t.Fatalf("want parse error: %v", resps[3])
	}
}

func TestWorkerCannotWriteLedger(t *testing.T) {
	s := setup(t, RoleWorker, &fakeCI{})
	resps := exchange(t, s, call("backlog.defer", map[string]any{"repo": "cine-tools", "id": "X", "title": "t"}))
	if resps[0]["error"] == nil {
		t.Fatalf("worker defer must be rejected: %v", resps[0])
	}
}

func TestOrchestratorLedgerRoundTrip(t *testing.T) {
	s := setup(t, RoleOrchestrator, &fakeCI{})
	resps := exchange(t, s,
		call("backlog.defer", map[string]any{"repo": "cine-tools", "id": "T-2", "severity": "High", "title": "New", "body": "why"}),
		call("backlog.resolve", map[string]any{"repo": "cine-tools", "id": "T-1", "ref": "#30"}),
		call("backlog.list", map[string]any{"repo": "cine-tools"}),
		call("backlog.list", map[string]any{"repo": "cine-tools", "section": "resolved", "bodies": true}),
		call("backlog.defer", map[string]any{"repo": "cine-tools", "id": "T-2", "title": "dup"}),
		call("backlog.list", map[string]any{"repo": "../etc"}),
	)
	for i := range 4 {
		if txt, isErr := toolResult(t, resps[i]); isErr {
			t.Fatalf("call %d failed: %s", i, txt)
		}
	}
	txt, _ := toolResult(t, resps[2])
	if !strings.Contains(txt, `"id":"T-2"`) || strings.Contains(txt, `"id":"T-1"`) || strings.Contains(txt, "why") {
		t.Fatalf("deferred list wrong: %s", txt)
	}
	txt, _ = toolResult(t, resps[3])
	if !strings.Contains(txt, "T-1") || !strings.Contains(txt, "#30") {
		t.Fatalf("resolved list wrong: %s", txt)
	}
	if _, isErr := toolResult(t, resps[4]); !isErr {
		t.Fatal("duplicate defer must fail")
	}
	if txt, isErr := toolResult(t, resps[5]); !isErr || !strings.Contains(txt, "unknown repository") {
		t.Fatalf("traversal must fail: %s", txt)
	}
}

func TestPlanReadAndVocab(t *testing.T) {
	s := setup(t, RoleWorker, &fakeCI{})
	resps := exchange(t, s,
		call("plan.read", map[string]any{"repo": "cine-tools", "section": "roadmap"}),
		call("domain.vocab", map[string]any{"term": "attitude"}),
		call("domain.vocab", map[string]any{}),
		call("plan.read", map[string]any{"repo": "cine-tools", "extra": 1}),
	)
	txt, _ := toolResult(t, resps[0])
	if !strings.Contains(txt, "- next") || strings.Contains(txt, "all good") {
		t.Fatalf("plan section filter wrong: %s", txt)
	}
	txt, _ = toolResult(t, resps[1])
	if !strings.Contains(txt, "DeciDegree") || strings.Contains(txt, "Right-handed") || !strings.Contains(txt, "schemas/scene.schema.json") {
		t.Fatalf("vocab wrong: %s", txt)
	}
	txt, _ = toolResult(t, resps[2])
	if !strings.Contains(txt, "StageSpace") {
		t.Fatalf("headings wrong: %s", txt)
	}
	if _, isErr := toolResult(t, resps[3]); !isErr {
		t.Fatal("unknown argument must be rejected")
	}
}

func TestCIRunBuildsSafeCommand(t *testing.T) {
	f := &fakeCI{res: CIResult{ExitCode: 1, Output: "ok  \tpkg/a\n--- FAIL: TestX (0.0s)\n    x_test.go:12: boom\nFAIL\tpkg/b\n", Duration: time.Second}}
	s := setup(t, RoleWorker, f)
	resps := exchange(t, s,
		call("ci.run", map[string]any{"repo": "cine-tools", "pkgs": []string{"./internal/...", "./cmd/x"}, "timeout_sec": 999999}),
	)
	txt, isErr := toolResult(t, resps[0])
	if isErr {
		t.Fatal(txt)
	}
	if f.got.Bin != "go" || strings.Join(f.got.Args, " ") != "test -race -count=1 ./internal/... ./cmd/x" {
		t.Fatalf("bad command: %s %v", f.got.Bin, f.got.Args)
	}
	if f.got.Timeout != MaxCITimeout {
		t.Fatalf("timeout not clamped: %v", f.got.Timeout)
	}
	if !slices.Contains(f.got.Env, "GOWORK=off") || !slices.Contains(f.got.Env, "BASH_ENV=") {
		t.Fatalf("env missing CI vars")
	}
	if !strings.Contains(txt, `"passed":false`) || !strings.Contains(txt, "--- FAIL: TestX") || !strings.Contains(txt, "x_test.go:12") {
		t.Fatalf("summary wrong: %s", txt)
	}

	f.res = CIResult{ExitCode: 0, Output: "all ok\n"}
	resps = exchange(t, s, call("ci.run", map[string]any{"repo": "cine-tools"}))
	txt, _ = toolResult(t, resps[0])
	if f.got.Bin != "bash" || strings.Join(f.got.Args, " ") != "scripts/ci.sh" || !strings.Contains(txt, `"passed":true`) {
		t.Fatalf("full CI wrong: %v %s", f.got, txt)
	}
}

func TestCIRunRejectsBadPkgs(t *testing.T) {
	s := setup(t, RoleWorker, &fakeCI{})
	for _, p := range []string{"-exec=rm", "../x", "./../x", "/abs", "./.git", "./a;b", "pkg"} {
		resps := exchange(t, s, call("ci.run", map[string]any{"repo": "cine-tools", "pkgs": []string{p}}))
		if _, isErr := toolResult(t, resps[0]); !isErr {
			t.Errorf("pkg %q accepted", p)
		}
	}
	for _, p := range []string{"./...", "./internal/x/...", "./cmd/charness2go"} {
		if !validPkg(p) {
			t.Errorf("pkg %q rejected", p)
		}
	}
}

func TestOversizedRequestAndOutputCaps(t *testing.T) {
	s := setup(t, RoleWorker, &fakeCI{})
	big := `{"jsonrpc":"2.0","id":9,"method":"ping","params":"` + strings.Repeat("a", MaxRequestBytes) + `"}`
	resps := exchange(t, s, big, `{"jsonrpc":"2.0","id":10,"method":"ping"}`)
	if len(resps) != 2 || resps[0]["error"] == nil || resps[1]["result"] == nil {
		t.Fatalf("oversize handling wrong: %v", resps)
	}
	long := strings.Repeat("é", MaxToolTextBytes)
	got := capText(long, 100)
	if len(got) > 100 || !strings.HasSuffix(got, "[truncated]") {
		t.Fatalf("capText: len=%d %q", len(got), got)
	}
	sum := SummarizeCI(strings.Repeat("--- FAIL: TestY\n", 500)+strings.Repeat("x.go:1: e\n", 500), false)
	if len(sum) > MaxToolTextBytes/2 || strings.Count(sum, "\n") >= maxSummaryLines {
		t.Fatalf("summary not bounded: %d bytes", len(sum))
	}
}

func TestParseRoleAndNew(t *testing.T) {
	if _, err := ParseRole("admin"); err == nil {
		t.Fatal("expected error")
	}
	if _, err := New(nil, RoleWorker, nil); err == nil {
		t.Fatal("expected nil registry error")
	}
}

func TestLargeBacklogListStaysValidJSON(t *testing.T) {
	s := setup(t, RoleOrchestrator, &fakeCI{})
	var reqs []string
	for i := range 60 {
		reqs = append(reqs, call("backlog.defer", map[string]any{"repo": "cine-tools", "id": "L-" + strconv.Itoa(i), "title": strings.Repeat("t", 150), "body": strings.Repeat("b", 400)}))
	}
	reqs = append(reqs, call("backlog.list", map[string]any{"repo": "cine-tools", "bodies": true}))
	resps := exchange(t, s, reqs...)
	txt, isErr := toolResult(t, resps[len(resps)-1])
	if isErr || !json.Valid([]byte(txt)) || !strings.Contains(txt, `"truncated":true`) || !strings.Contains(txt, `"count":61`) {
		t.Fatalf("large list invalid or not truncated (len=%d): %.200s", len(txt), txt)
	}
}

func TestLongLineReassemblyAndObjectID(t *testing.T) {
	s := setup(t, RoleWorker, &fakeCI{})
	pad := strings.Repeat("x", 200<<10) // > 64 KiB reader buffer, < 1 MiB cap
	resps := exchange(t, s,
		`{"jsonrpc":"2.0","id":"p","method":"ping","params":{"pad":"`+pad+`"}}`,
		`{"jsonrpc":"2.0","id":{"a":1},"method":"ping"}`,
	)
	if resps[0]["result"] == nil || resps[0]["id"] != "p" {
		t.Fatalf("long line not reassembled: %v", resps[0]["error"])
	}
	if resps[1]["error"].(map[string]any)["code"].(float64) != codeInvalidRequest {
		t.Fatalf("object id must be rejected: %v", resps[1])
	}
}

func TestGDriveStatusToolAndResource(t *testing.T) {
	gemDir := filepath.Join(t.TempDir(), "gem")
	if err := os.MkdirAll(gemDir, 0o755); err != nil {
		t.Fatal(err)
	}
	s := setup(t, RoleWorker, &fakeCI{})
	s.opts.GemRoot = gemDir

	resps := exchange(t, s,
		call("gdrive.status", map[string]any{}),
		`{"jsonrpc":"2.0","id":22,"method":"resources/read","params":{"uri":"cine://gdrive/status"}}`,
	)
	if len(resps) != 2 {
		t.Fatalf("expected 2 responses, got %d", len(resps))
	}
	txt, isErr := toolResult(t, resps[0])
	if isErr || !strings.Contains(txt, "assets_in_sync=false") {
		t.Fatalf("unexpected gdrive.status output (isErr=%t): %s", isErr, txt)
	}
	rRes, ok := resps[1]["result"].(map[string]any)
	if !ok {
		t.Fatalf("expected cine://gdrive/status resource result, got %v", resps[1])
	}
	contents := rRes["contents"].([]any)[0].(map[string]any)
	if !strings.Contains(contents["text"].(string), `"mount_accessible":true`) {
		t.Fatalf("unexpected cine://gdrive/status payload: %v", contents["text"])
	}
}
