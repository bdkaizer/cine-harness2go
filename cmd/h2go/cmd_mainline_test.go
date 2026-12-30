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

func runMainline(t *testing.T, args ...string) (string, int) {
	t.Helper()
	var out, errb bytes.Buffer
	code := dispatch(context.Background(), append([]string{"mainline"}, args...), nil, &out, &errb)
	return out.String() + errb.String(), code
}

func TestMainlineCLIRepoFenceCandidatesMailboxAndReconcile(t *testing.T) {
	dir := t.TempDir()
	reposRoot := filepath.Join(dir, "repos")
	ctDir := filepath.Join(reposRoot, "cine-tools", "docs")
	if err := os.MkdirAll(ctDir, 0o755); err != nil {
		t.Fatal(err)
	}
	backlog := "## Deferred\n\n### `P-1` · Low · Tighten `ValidateRef` error message\n\nCheck `ValidateRef`.\n"
	if err := os.WriteFile(filepath.Join(ctDir, "REVIEW_BACKLOG.md"), []byte(backlog), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n" +
		`echo '{"symbol":"ValidateRef","depth":2,"affected":[{"name":"ValidateRef","kind":"function","filePath":"cine-tools/internal/patchpkg/patchpkg.go","startLine":1}]}'` + "\n"
	if err := os.WriteFile(filepath.Join(bin, "spannercg"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	// Usage & non-cine-tools repo rejection.
	if out, code := runMainline(t); code != 0 || !strings.Contains(out, "Usage:") {
		t.Fatalf("usage: %d %s", code, out)
	}
	if out, code := runMainline(t, "candidates", "--repo", "cine-fx", "--repos-root", reposRoot); code != 2 || !strings.Contains(out, "not allowed") {
		t.Fatalf("cine-fx must be blocked in pilot: %d %s", code, out)
	}
	if out, code := runMainline(t, "run", "--repo", "staged", "--repos-root", reposRoot); code != 2 || !strings.Contains(out, "not allowed") {
		t.Fatalf("staged must be blocked in pilot: %d %s", code, out)
	}

	// Candidates discovery + pre-flight lane output.
	out, code := runMainline(t, "candidates", "--repo", "cine-tools", "--repos-root", reposRoot, "--graph", dir)
	if code != 0 {
		t.Fatalf("candidates failed: %d %s", code, out)
	}
	var cand struct {
		Count int `json:"count"`
	}
	if err := json.Unmarshal([]byte(out), &cand); err != nil || cand.Count != 1 || !strings.Contains(out, "patchpkg.go") {
		t.Fatalf("unexpected candidates JSON: %s", out)
	}

	// Mailbox posting via `mainline run --mailbox`.
	mbDir := filepath.Join(dir, "mb")
	out, code = runMainline(t, "run", "--repo", "cine-tools", "--repos-root", reposRoot, "--mailbox", mbDir, "--graph", dir)
	if code != 0 || !strings.Contains(out, `"posted": 1`) {
		t.Fatalf("mainline run --mailbox failed: %d %s", code, out)
	}

	// Reconcile on empty run-dir succeeds cleanly.
	db := filepath.Join(dir, "c.db")
	out, code = runMainline(t, "reconcile", "--run-dir", filepath.Join(dir, "empty-run"), "--repos-root", reposRoot, "--db", db)
	if code != 0 || !strings.Contains(out, `"total": 0`) {
		t.Fatalf("empty reconcile failed: %d %s", code, out)
	}
}
