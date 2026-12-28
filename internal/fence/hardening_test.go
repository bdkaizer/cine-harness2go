package fence

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEvaluateToolCallTrimsWhitespace(t *testing.T) {
	pol := BuildPolicy(Options{AllowWeb: false})
	dec := EvaluateToolCall([]byte(`{"toolCall":{"name":"  search_web\t","args":{}}}`), pol)
	if dec["decision"] != "deny" {
		t.Fatalf("expected deny for whitespace-padded denied tool, got %+v", dec)
	}
}

func TestRunFenceCLICapsOversizedStdin(t *testing.T) {
	tmp := t.TempDir()
	polPath := filepath.Join(tmp, "policy.json")
	rawPol, _ := json.Marshal(BuildPolicy(Options{}))
	if err := os.WriteFile(polPath, rawPol, 0o600); err != nil {
		t.Fatal(err)
	}

	oversized := bytes.NewReader(bytes.Repeat([]byte("a"), maxFencePayloadBytes+128))
	var out bytes.Buffer
	code := RunFenceCLI(polPath, oversized, &out)
	if code != 0 {
		t.Fatalf("RunFenceCLI exit = %d, want 0", code)
	}
	if !strings.Contains(out.String(), `"decision":"deny"`) || !strings.Contains(out.String(), "too large") {
		t.Fatalf("expected deny/too large, got %s", out.String())
	}
}

func TestVerifyTranscriptFenceFailsClosedOnMalformedJSONL(t *testing.T) {
	tmp := t.TempDir()
	tr := filepath.Join(tmp, "transcript_full.jsonl")
	body := `{"type":"PLANNER_RESPONSE","tool_calls":[{"name":"search_web"}]}` + "\n" +
		`{"type":"GENERIC", broken json` + "\n"
	if err := os.WriteFile(tr, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := VerifyTranscriptFence(tr, Options{}); err == nil {
		t.Fatalf("expected error on malformed JSONL line, got nil")
	}
}
