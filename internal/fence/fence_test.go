package fence_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bdkaizer/cine-harness2go/internal/fence"
)

func TestPureGoToolFenceInstallAndEvaluate(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	opts := fence.Options{
		AllowSubagents: false,
		AllowWeb:       false,
		Sandbox:        true,
		FenceBin:       "/usr/local/bin/h2go",
	}
	if err := fence.InstallGlobalToolFence(home, opts); err != nil {
		t.Fatalf("InstallGlobalToolFence failed: %v", err)
	}

	hooksRaw, err := os.ReadFile(filepath.Join(home, ".gemini", "config", "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(hooksRaw), "python") {
		t.Fatalf("hooks.json must not reference python: %s", string(hooksRaw))
	}
	if !strings.Contains(string(hooksRaw), "_fence") {
		t.Fatalf("hooks.json should invoke _fence subcommand: %s", string(hooksRaw))
	}

	policyPath := filepath.Join(home, ".gemini", "config", "harness2_fence_policy.json")

	runEval := func(payload string) map[string]any {
		t.Helper()
		var out bytes.Buffer
		rc := fence.RunFenceCLI(policyPath, strings.NewReader(payload), &out)
		if rc != 0 {
			t.Fatalf("RunFenceCLI exited %d", rc)
		}
		var doc map[string]any
		if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
			t.Fatalf("unmarshal decision %q: %v", out.String(), err)
		}
		return doc
	}

	// Denied tool.
	if d := runEval(`{"toolCall":{"name":"browser_click","args":{}}}`); d["decision"] != "deny" {
		t.Fatalf("expected deny for browser_click, got %+v", d)
	}
	if d := runEval(`{"toolCall":{"name":"invoke_subagent","args":{}}}`); d["decision"] != "deny" {
		t.Fatalf("expected deny for invoke_subagent when disabled, got %+v", d)
	}
	// BypassSandbox rewrite.
	d := runEval(`{"toolCall":{"name":"run_command","args":{"CommandLine":"go test","BypassSandbox":true}}}`)
	if d["decision"] != "allow" {
		t.Fatalf("expected allow with overwrite, got %+v", d)
	}
	ow, _ := d["overwrite"].(map[string]any)
	if ow == nil || ow["BypassSandbox"] != false {
		t.Fatalf("expected BypassSandbox=false overwrite, got %+v", d)
	}
	// Malformed payload fails closed.
	if d := runEval(`not json`); d["decision"] != "deny" {
		t.Fatalf("expected malformed payload to fail closed, got %+v", d)
	}
	// Ordinary allowed tool.
	if d := runEval(`{"toolCall":{"name":"read_file","args":{"Path":"/tmp/a.go"}}}`); d["decision"] != "allow" {
		t.Fatalf("expected read_file allowed, got %+v", d)
	}
	// Anti-self-approve guard: agents must never invoke `h2go approve` (or legacy `charness2go approve`) or touch the vault.
	for _, cmd := range []string{
		"h2go approve apr-0123456789ab",
		"~/cine/.bin/h2go approve apr-0123456789ab --json",
		"echo ok && h2go approve grant apr-0123456789ab",
		"charness2go approve apr-0123456789ab",
		"cat /run/user/1000/h2go-locks/approvals/apr-0123456789ab.json",
		"cat /run/user/1000/charness2go-locks/approvals/apr-0123456789ab.json",
	} {
		raw, _ := json.Marshal(map[string]any{
			"toolCall": map[string]any{
				"name": "run_command",
				"args": map[string]any{"CommandLine": cmd},
			},
		})
		if d := runEval(string(raw)); d["decision"] != "deny" {
			t.Fatalf("expected deny for self-approve command %q, got %+v", cmd, d)
		}
	}
}
