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

	"github.com/bdkaizer/cine-harness2go/internal/preflight"
)

func runNode(t *testing.T, args ...string) (string, int) {
	t.Helper()
	var out, errb bytes.Buffer
	code := dispatch(context.Background(), append([]string{"node"}, args...), nil, &out, &errb)
	return out.String() + errb.String(), code
}

func TestNodeLifecycleCLI(t *testing.T) {
	dir := t.TempDir()
	mbDir := filepath.Join(dir, "mb")
	db := filepath.Join(dir, "c.db")
	brief := filepath.Join(dir, "brief.md")
	if err := os.WriteFile(brief, []byte("# Fix S2-1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, code := runNode(t, "post", "--mailbox", mbDir, "--task-id", "s2-1", "--repo", "cine-tools", "--brief-file", brief); code != 0 {
		t.Fatalf("post: %d %s", code, out)
	}
	out, code := runNode(t, "claim", "--mailbox", mbDir, "--repo-dir", "/tmp/work/x")
	if code != 0 {
		t.Fatalf("claim: %d %s", code, out)
	}
	var claim struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal([]byte(out), &claim); err != nil || claim.SessionID == "" {
		t.Fatalf("claim output: %s", out)
	}
	if out, code := runNode(t, "beat", "--mailbox", mbDir, "--session", claim.SessionID, "--task-id", "s2-1", "--status", "tests green", "--window", "3"); code != 0 || !strings.Contains(out, "tests green") {
		t.Fatalf("beat: %d %s", code, out)
	}
	patch := filepath.Join(dir, "p.patch")
	if err := os.WriteFile(patch, []byte("From x\n\ndiff --git a/f b/f\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, code := runNode(t, "finish", "--mailbox", mbDir, "--session", claim.SessionID, "--task-id", "s2-1", "--patch", patch, "--ci-exit", "0"); code != 0 || !strings.Contains(out, `"completed"`) {
		t.Fatalf("finish: %d %s", code, out)
	}
	if out, code := runNode(t, "beat", "--mailbox", mbDir, "--session", claim.SessionID, "--task-id", "s2-1"); code != 3 {
		t.Fatalf("beat after finish must exit 3: %d %s", code, out)
	}
	if out, code := runNode(t, "status", "--mailbox", mbDir); code != 0 || !strings.Contains(out, `"released"`) {
		t.Fatalf("status: %d %s", code, out)
	}
	out, code = runNode(t, "ingest", "--mailbox", mbDir, "--db", db)
	if code != 0 || !strings.Contains(out, `"status": "completed"`) || strings.Contains(out, `"error"`) {
		t.Fatalf("ingest: %d %s", code, out)
	}
	if _, err := os.Stat(filepath.Join(mbDir, "sessions", claim.SessionID, "trajectories.atif.jsonl")); err != nil {
		t.Fatal("trajectories document not written")
	}
	if out, code := runNode(t, "messages", "--db", db); code != 0 {
		t.Fatalf("messages: %d %s", code, out)
	}
}

func TestNodeCLIErrors(t *testing.T) {
	if _, code := runNode(t, "bogus"); code != 2 {
		t.Fatal("unknown subcommand must exit 2")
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
	out, code := runNode(t, "claim", "--mailbox", mbDir, "--task-id", "t1")
	if code != 0 || !strings.Contains(out, "Pre-flight blast radius") || !strings.Contains(out, "r/b.go") {
		t.Fatalf("brief must carry the radius: %d %s", code, out)
	}
	// t1 is leased now, so it is excluded; t2 (c.go) and t3 (b.go) are disjoint parallel lanes.
	out, code = runNode(t, "plan", "--mailbox", mbDir)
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
	if strings.Join(got, " ") != "t2 t3" {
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
	if code != 0 || json.Unmarshal([]byte(out), &lanes) != nil || len(lanes) != 1 || strings.Join(lanes[0].Tasks, "+") != "t2+t3+t4+t5" {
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
	if out, code := runNode(t, "claim", "--mailbox", mbDir, "--task-id", "big-1"); code != 0 {
		t.Fatalf("claim big-1 failed: %d %s", code, out)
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
