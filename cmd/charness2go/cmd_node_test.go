package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/preflight"
)

func runNode(t *testing.T, args ...string) (string, int) {
	t.Helper()
	var out, errb bytes.Buffer
	code := dispatch(context.Background(), append([]string{"node"}, args...), nil, &out, &errb)
	return out.String() + errb.String(), code
}

func TestNodeSupervisedRunAndIngestCLI(t *testing.T) {
	dir := t.TempDir()
	mbDir := filepath.Join(dir, "mb")
	db := filepath.Join(dir, "c.db")
	brief := filepath.Join(dir, "brief.md")
	patchOut := filepath.Join(dir, "out.patch")
	if err := os.WriteFile(brief, []byte("# Fix S2-1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, code := runNode(t, "post", "--mailbox", mbDir, "--task-id", "s2-1", "--repo", "cine-tools", "--brief-file", brief, "--lease-sec", "2"); code != 0 {
		t.Fatalf("post: %d %s", code, out)
	}

	// Fake worker emits stream-json activity, runs across a renewal tick, and writes CHARNESS_PATCH_FILE.
	workerScript := filepath.Join(dir, "worker.sh")
	scriptBody := `#!/bin/sh
set -eu
echo '{"event":"init"}'
echo '{"event":"step_update","step_update":{"step_type":"tool","state":"ACTIVE","tool_name":"edit_file","tool_info":{"name":"edit_file","parameters":{"Path":"a.go"}}}}'
sleep 0.15
echo '{"event":"step_update","step_update":{"step_type":"tool","state":"DONE","tool_name":"edit_file"}}'
printf 'From abc\n\ndiff --git a/f b/f\n' > "$CHARNESS_PATCH_FILE"
echo '{"event":"result"}'
`
	if err := os.WriteFile(workerScript, []byte(scriptBody), 0o755); err != nil {
		t.Fatal(err)
	}

	out, code := runNode(
		t, "run",
		"--mailbox", mbDir,
		"--task-id", "s2-1",
		"--patch-file", patchOut,
		"--renew-interval", "60ms",
		"--", workerScript,
	)
	if code != 0 {
		t.Fatalf("node run: %d %s", code, out)
	}
	var res struct {
		SessionID string `json:"session_id"`
		Status    string `json:"status"`
		Patch     string `json:"patch"`
		Summary   struct {
			TotalBeats      int `json:"total_beats"`
			TotalMilestones int `json:"total_milestones"`
		} `json:"summary"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil || res.SessionID == "" || res.Status != "completed" {
		t.Fatalf("run output: %s (err=%v)", out, err)
	}
	if res.Summary.TotalBeats < 1 || res.Summary.TotalMilestones < 2 {
		t.Fatalf("expected automatic client-context lease beat & ATIF milestones, got %+v", res.Summary)
	}
	if _, err := os.Stat(res.Patch); err != nil {
		t.Fatalf("stored patch missing at %s: %v", res.Patch, err)
	}

	if out, code := runNode(t, "status", "--mailbox", mbDir); code != 0 || !strings.Contains(out, `"released"`) {
		t.Fatalf("status: %d %s", code, out)
	}
	out, code = runNode(t, "ingest", "--mailbox", mbDir, "--db", db)
	if code != 0 || !strings.Contains(out, `"status": "completed"`) || strings.Contains(out, `"error"`) {
		t.Fatalf("ingest: %d %s", code, out)
	}
	if _, err := os.Stat(filepath.Join(mbDir, "sessions", res.SessionID, "trajectories.atif.jsonl")); err != nil {
		t.Fatal("trajectories document not written")
	}
	if out, code := runNode(t, "messages", "--db", db); code != 0 {
		t.Fatalf("messages: %d %s", code, out)
	}
}

func TestNodeCoordinatorCancelExits3AndTerminatesWorker(t *testing.T) {
	dir := t.TempDir()
	mbDir := filepath.Join(dir, "mb")
	brief := filepath.Join(dir, "brief.md")
	readyFile := filepath.Join(dir, "ready")
	if err := os.WriteFile(brief, []byte("# Long task\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, code := runNode(t, "post", "--mailbox", mbDir, "--task-id", "long-1", "--repo", "cine-tools", "--brief-file", brief); code != 0 {
		t.Fatalf("post: %d %s", code, out)
	}

	workerScript := filepath.Join(dir, "long_worker.sh")
	scriptBody := fmt.Sprintf("#!/bin/sh\necho started > %s\nwhile :; do echo working; sleep 0.05; done\n", readyFile)
	if err := os.WriteFile(workerScript, []byte(scriptBody), 0o755); err != nil {
		t.Fatal(err)
	}

	type runOut struct {
		text string
		code int
	}
	done := make(chan runOut, 1)
	go func() {
		var out, errb bytes.Buffer
		c := dispatch(context.Background(), []string{
			"node", "run",
			"--mailbox", mbDir,
			"--task-id", "long-1",
			"--renew-interval", "60ms",
			"--", workerScript,
		}, nil, &out, &errb)
		done <- runOut{text: out.String() + errb.String(), code: c}
	}()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(readyFile); err == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if _, err := os.Stat(readyFile); err != nil {
		t.Fatal("worker never started")
	}

	if out, code := runNode(t, "cancel", "--mailbox", mbDir, "--task-id", "long-1", "--reason", "operator abort"); code != 0 || !strings.Contains(out, `"canceled": "long-1"`) {
		t.Fatalf("node cancel: %d %s", code, out)
	}

	select {
	case res := <-done:
		if res.code != 3 {
			t.Fatalf("canceled node run must exit 3, got %d: %s", res.code, res.text)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("node run did not terminate promptly after coordinator cancel")
	}

	if out, code := runNode(t, "status", "--mailbox", mbDir); code != 0 || !strings.Contains(out, `"canceled"`) {
		t.Fatalf("status after cancel: %d %s", code, out)
	}
}

func TestNodeCLIErrors(t *testing.T) {
	for _, legacy := range []string{"claim", "beat", "finish", "bogus"} {
		if _, code := runNode(t, legacy); code != 2 {
			t.Fatalf("unknown/removed subcommand %q must exit 2, got %d", legacy, code)
		}
	}
	if _, code := runNode(t, "status"); code != 2 {
		t.Fatal("missing --mailbox must exit 2")
	}
	if _, code := runNode(t, "post", "--mailbox", t.TempDir(), "--task-id", "x", "--repo", "cine-tools"); code != 1 {
		t.Fatal("missing brief must exit 1")
	}
	if out, code := runNode(t); code != 0 || !strings.Contains(out, "Usage") {
		t.Fatal("bare node must print usage")
	}
}

func TestNodePostPreflightAndPlan(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	// Fake spannercg: Shared touches a.go+b.go, Other touches b.go, Solo touches c.go.
	script := `#!/bin/sh
for last; do :; done
case "$last" in
Shared) f='"r/a.go"},{"name":"x","kind":"function","filePath":"r/b.go"' ;;
Other) f='"r/b.go"' ;;
Solo) f='"r/c.go"' ;;
*) echo "unknown symbol" >&2; exit 2 ;;
esac
echo "{\"symbol\":\"$last\",\"depth\":2,\"affected\":[{\"name\":\"$last\",\"kind\":\"function\",\"filePath\":$f}]}"
`
	if err := os.WriteFile(filepath.Join(bin, "spannercg"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	mbDir := filepath.Join(dir, "mb")
	brief := filepath.Join(dir, "brief.md")
	if err := os.WriteFile(brief, []byte("# Task\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range [][2]string{{"t1", "Shared"}, {"t2", "Solo"}, {"t3", "Other"}} {
		out, code := runNode(t, "post", "--mailbox", mbDir, "--task-id", c[0], "--repo", "r", "--brief-file", brief, "--seeds", c[1], "--graph", dir)
		if code != 0 {
			t.Fatalf("post %s: %d %s", c[0], code, out)
		}
	}
	// Verify posted task JSON carries the pre-flight blast radius in its brief.
	rawT1, err := os.ReadFile(filepath.Join(mbDir, "tasks", "t1.json"))
	if err != nil || !strings.Contains(string(rawT1), "Pre-flight blast radius") || !strings.Contains(string(rawT1), "r/b.go") {
		t.Fatalf("brief must carry the radius: %s %v", string(rawT1), err)
	}
	// t1 (a.go+b.go) conflicts with t3 (b.go) while t2 (c.go) runs in its own parallel lane.
	out, code := runNode(t, "plan", "--mailbox", mbDir)
	if code != 0 {
		t.Fatalf("plan: %d %s", code, out)
	}
	var lanes []struct {
		Tasks []string `json:"tasks"`
	}
	if err := json.Unmarshal([]byte(out), &lanes); err != nil {
		t.Fatalf("plan output: %s", out)
	}
	got := make([]string, 0, len(lanes))
	for _, l := range lanes {
		got = append(got, strings.Join(l.Tasks, "+"))
	}
	if strings.Join(got, " ") != "t1+t3 t2" {
		t.Fatalf("disjoint lanes: %v", got)
	}
	// Posting a degraded task (t4 graph error, t5 no seeds) fails closed into 1 serial lane.
	if out, code := runNode(t, "post", "--mailbox", mbDir, "--task-id", "t4", "--repo", "r", "--brief-file", brief, "--seeds", "Missing", "--graph", dir); code != 0 {
		t.Fatalf("post t4: %d %s", code, out)
	}
	if _, code := runNode(t, "post", "--mailbox", mbDir, "--task-id", "t5", "--repo", "r", "--brief-file", brief); code != 0 {
		t.Fatal("post without seeds must succeed")
	}
	out, code = runNode(t, "plan", "--mailbox", mbDir)
	if code != 0 || json.Unmarshal([]byte(out), &lanes) != nil || len(lanes) != 1 || strings.Join(lanes[0].Tasks, "+") != "t1+t2+t3+t4+t5" {
		t.Fatalf("degraded batch must fail closed into 1 serial lane: %s", out)
	}
	if _, code := runNode(t, "post", "--mailbox", mbDir, "--task-id", "t6", "--repo", "r", "--brief-file", brief, "--seeds", "-rf"); code != 1 {
		t.Fatal("flag-like seed must be rejected")
	}
}

func TestNodePostLargeRadiusAnd60KiBBriefRemainsClaimable(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	var items strings.Builder
	for i := range 500 {
		if i > 0 {
			items.WriteByte(',')
		}
		fmt.Fprintf(&items, `{"name":"f%d","kind":"function","filePath":"cine-tools/internal/pkg%03d/file_%03d.go","startLine":1}`, i, i%20, i)
	}
	jsonPath := filepath.Join(dir, "big.json")
	if err := os.WriteFile(jsonPath, []byte(`{"symbol":"Big","depth":2,"affected":[`+items.String()+`]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ncat " + jsonPath + "\n"
	if err := os.WriteFile(filepath.Join(bin, "spannercg"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	mbDir := filepath.Join(dir, "mb")
	brief := filepath.Join(dir, "brief.md")
	if err := os.WriteFile(brief, []byte("# Big\n\n"+strings.Repeat("line of text\n", 4800)), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, code := runNode(t, "post", "--mailbox", mbDir, "--task-id", "big-1", "--repo", "cine-tools", "--brief-file", brief, "--seeds", "Big", "--graph", dir); code != 0 {
		t.Fatalf("post big-1 failed: %d %s", code, out)
	}
	if out, code := runNode(t, "plan", "--mailbox", mbDir); code != 0 || !strings.Contains(out, "big-1") {
		t.Fatalf("plan big-1 failed: %d %s", code, out)
	}
	if out, code := runNode(t, "run", "--mailbox", mbDir, "--task-id", "big-1", "--", "true"); code != 0 {
		t.Fatalf("run big-1 failed: %d %s", code, out)
	}
}

func TestAppendRadiusRespectsLimit(t *testing.T) {
	var files []string
	for i := range 500 {
		files = append(files, fmt.Sprintf("repo/pkg%03d/file.go", i))
	}
	rep := preflight.Report{Size: "L", Files: files, Repos: []string{"repo"}}
	out := appendRadius(strings.Repeat("b", 1000), rep, 4000)
	if len(out) > 4000 || !strings.Contains(out, "more") {
		t.Fatalf("radius not bounded: %d bytes", len(out))
	}
	if appendRadius(strings.Repeat("b", 4000), rep, 4000) != strings.Repeat("b", 4000) {
		t.Fatal("full brief must be left untouched")
	}
	// When head fits but file lines don't, head summary is still preserved.
	tight := appendRadius(strings.Repeat("b", 3860), rep, 4000)
	if len(tight) > 4000 || !strings.Contains(tight, "Size L; 500 files") {
		t.Fatalf("near-limit brief should preserve blast-radius header: len=%d out=%q", len(tight), tight[3850:])
	}
}
