package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
