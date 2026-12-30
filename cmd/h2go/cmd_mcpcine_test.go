package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bdkaizer/cine-harness2go/internal/mcpcine"
)

func lookupOrOpenTestVault(dir string) (*mcpcine.ApprovalVault, error) {
	return mcpcine.OpenApprovalVault(dir, nil)
}

func TestMCPCineCmdServesAndValidatesFlags(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "cine-tools", "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "cine-tools", "docs", "REVIEW_BACKLOG.md"), []byte("## Deferred\n\n### `A-1` · Low · x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"backlog.list","arguments":{"repo":"cine-tools"}}}` + "\n")
	var out, errb bytes.Buffer
	if code := dispatch(context.Background(), []string{"_mcp-cine", "--repos-root", root}, in, &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	if !strings.Contains(out.String(), `A-1`) {
		t.Fatalf("unexpected output: %s", out.String())
	}
	if code := dispatch(context.Background(), []string{"_mcp-cine", "--role", "root"}, strings.NewReader(""), &out, &errb); code != 2 {
		t.Fatalf("bad role should exit 2, got %d", code)
	}
}

func TestConfigMCPSnippet(t *testing.T) {
	var out, errb bytes.Buffer
	if code := dispatch(context.Background(), []string{"config", "mcp-snippet", "--role", "worker", "--repos-root", "/r"}, nil, &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	var doc struct {
		MCPServers map[string]struct {
			Args []string `json:"args"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(doc.MCPServers["cine"].Args, " "); got != "_mcp-cine --role worker --repos-root /r" {
		t.Fatalf("args = %q", got)
	}
	if code := dispatch(context.Background(), []string{"config", "mcp-snippet", "--role", "x"}, nil, &out, &errb); code != 2 {
		t.Fatalf("bad role should exit 2, got %d", code)
	}
}

func TestApproveCLIListGrantAndReject(t *testing.T) {
	stateDir := t.TempDir()
	vault, err := lookupOrOpenTestVault(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := vault.Stage("worker.dispatch", "cine-fx", "Cross-repo blast radius", "deadbeef", map[string]any{"size": "L"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	rec2, err := vault.Stage("patch.export", "cine-tools", "Unverified export", "cafebabe", nil, 0)
	if err != nil {
		t.Fatal(err)
	}

	var out, errb bytes.Buffer
	if code := dispatch(context.Background(), []string{"approve", "list", "--state-dir", stateDir}, nil, &out, &errb); code != 0 || !strings.Contains(out.String(), rec.ApprovalID) {
		t.Fatalf("approve list failed: code=%d out=%s err=%s", code, out.String(), errb.String())
	}

	out.Reset()
	errb.Reset()
	if code := dispatch(context.Background(), []string{"approve", rec.ApprovalID, "--state-dir", stateDir, "--json"}, nil, &out, &errb); code != 0 {
		t.Fatalf("approve grant failed: code=%d err=%s", code, errb.String())
	}
	var granted struct {
		ApprovalID   string `json:"approval_id"`
		Status       string `json:"status"`
		ApprovalCode string `json:"approval_code"`
	}
	if err := json.Unmarshal(out.Bytes(), &granted); err != nil || granted.Status != "approved" || len(granted.ApprovalCode) != 6 {
		t.Fatalf("unexpected grant payload: %s (err=%v)", out.String(), err)
	}
	if err := vault.VerifyAndConsume(rec.ApprovalID, granted.ApprovalCode, "worker.dispatch", "deadbeef"); err != nil {
		t.Fatalf("VerifyAndConsume after CLI approve failed: %v", err)
	}

	out.Reset()
	errb.Reset()
	if code := dispatch(context.Background(), []string{"approve", "reject", rec2.ApprovalID, "--state-dir", stateDir}, nil, &out, &errb); code != 0 {
		t.Fatalf("approve reject failed: code=%d err=%s", code, errb.String())
	}
	if err := vault.VerifyAndConsume(rec2.ApprovalID, "", "patch.export", "cafebabe"); err == nil {
		t.Fatal("rejected approval must fail VerifyAndConsume")
	}
}
