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
