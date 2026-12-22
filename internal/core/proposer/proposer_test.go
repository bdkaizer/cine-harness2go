package proposer_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/core/proposer"
	"github.com/bdkaizer/cine-harness2go/internal/core/spec"
)

func writeFakeAgyScript(t *testing.T, body string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "fake-agy.sh")
	if err := os.WriteFile(bin, []byte("#!/usr/bin/env bash\nset -euo pipefail\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestAgyChannelHarvestTranscriptTokensAndCache(t *testing.T) {
	t.Parallel()

	// Fake agy binary verifying .git boundary, isolated HOME OAuth token copy,
	// editing context/harness/system.md, writing root + subagent transcript_full.jsonl,
	// including a recoverable GENERIC tool error, and emitting --output-format json.
	fakeBin := writeFakeAgyScript(t, `
test -d ".git"
test -f "$HOME/.gemini/antigravity-cli/antigravity-oauth-token"
test -f "MISSION.md"
test -f "GEMINI.md"

echo "edited system rules" > context/harness/system.md
echo "<notes>updated system.md</notes>" > output/answer.md

ROOT_LOG="$HOME/.gemini/antigravity-cli/brain/root-conv/.system_generated/logs"
SUB_LOG="$HOME/.gemini/antigravity-cli/brain/sub-conv/.system_generated/logs"
mkdir -p "$ROOT_LOG" "$SUB_LOG"

cat > "$ROOT_LOG/transcript_full.jsonl" <<'EOF'
{"step_index":1,"type":"PLANNER_RESPONSE","model":"gemini-4-neon-high","input_tokens":1000,"output_tokens":200,"cache_read_tokens":300}
{"step_index":2,"type":"GENERIC","status":"ERROR","error":"recoverable tool error"}
EOF

cat > "$SUB_LOG/transcript_full.jsonl" <<'EOF'
{"step_index":1,"type":"PLANNER_RESPONSE","model":"gemini-4-neon-high","input_tokens":500,"output_tokens":100,"cache_read_tokens":50}
EOF

cat <<'EOF'
{"conversation_id":"root-conv","status":"SUCCESS","response":"fallback text","usage":{"input_tokens":1000,"output_tokens":200,"thinking_tokens":75,"cache_read_tokens":300,"total_tokens":1200}}
EOF
`)

	oauthSrc := filepath.Join(t.TempDir(), "oauth-token")
	if err := os.WriteFile(oauthSrc, []byte(`{"access_token":"test"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ctxDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(ctxDir, "harness"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ctxDir, "harness", "system.md"), []byte("base"), 0o644); err != nil {
		t.Fatal(err)
	}
	auditDir := t.TempDir()

	ch, err := proposer.NewAgyChannel(proposer.AgyOptions{
		Spec:              spec.ChannelSpec{Kind: "agy", Model: "gemini-4-neon-high", Timeout: 30},
		AuditDir:          auditDir,
		AgyBin:            fakeBin,
		OAuthTokenPath:    oauthSrc,
		RequireOAuth:      true,
		RetryBaseDelay:    -1,
		EnforceModelMatch: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	rep, err := ch.Call(context.Background(), proposer.CallRequest{
		Mission:    "Edit context/harness/system.md",
		ContextDir: ctxDir,
		Label:      "inv1.a1",
		System:     "Proposer system rule.",
		Harvest:    "context/harness",
	})
	if err != nil {
		t.Fatalf("AgyChannel.Call failed: %v", err)
	}
	if !rep.OK || rep.Cached || rep.Attempts != 1 || !strings.Contains(rep.Text, "<notes>updated system.md</notes>") {
		t.Fatalf("unexpected reply: %+v", rep)
	}
	// Multi-transcript sum: root (1000 in, 200 out, 300 cache) + sub (500 in, 100 out, 50 cache) + top thinking 75.
	if rep.Tokens.InputTokens != 1500 || rep.Tokens.OutputTokens != 300 || rep.Tokens.CacheReadTokens != 350 || rep.Tokens.ThinkingTokens != 75 {
		t.Fatalf("unexpected multi-transcript token sum: %+v", rep.Tokens)
	}
	harvestedBytes, err := os.ReadFile(filepath.Join(rep.WorkspacePath, "system.md"))
	if err != nil || strings.TrimSpace(string(harvestedBytes)) != "edited system rules" {
		t.Fatalf("unexpected harvested system.md: (%q, %v)", string(harvestedBytes), err)
	}

	// Second identical call must hit the content-addressed audit cache with 0 attempts!
	cachedRep, err := ch.Call(context.Background(), proposer.CallRequest{
		Mission:    "Edit context/harness/system.md",
		ContextDir: ctxDir,
		Label:      "inv1.a1",
		System:     "Proposer system rule.",
		Harvest:    "context/harness",
	})
	if err != nil || !cachedRep.Cached || cachedRep.Attempts != 0 || cachedRep.WorkspacePath == "" {
		t.Fatalf("expected cache hit with workspace, got (%+v, %v)", cachedRep, err)
	}
}

func TestAgyChannelRejectsSilentModelFallbackAndErrorMessage(t *testing.T) {
	t.Parallel()

	// 1. Silent model fallback in transcript_full.jsonl must reject session.
	fallbackBin := writeFakeAgyScript(t, `
ROOT_LOG="$HOME/.gemini/antigravity-cli/brain/root/.system_generated/logs"
mkdir -p "$ROOT_LOG"
echo '{"step_index":1,"type":"PLANNER_RESPONSE","model":"gemini-2.5-flash","input_tokens":10,"output_tokens":5}' > "$ROOT_LOG/transcript_full.jsonl"
echo '{"status":"SUCCESS","response":"done"}'
`)
	ch1, err := proposer.NewAgyChannel(proposer.AgyOptions{
		Spec:              spec.ChannelSpec{Kind: "agy", Model: "gemini-4-neon-high", Timeout: 15},
		Attempts:          1,
		AgyBin:            fallbackBin,
		RetryBaseDelay:    -1,
		EnforceModelMatch: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ch1.Call(context.Background(), proposer.CallRequest{Mission: "m", Label: "t1"}); err == nil || !strings.Contains(err.Error(), "silent model fallback") {
		t.Fatalf("expected silent model fallback error, got %v", err)
	}

	// 2. ERROR_MESSAGE step in transcript_full.jsonl must reject session even if stdout says SUCCESS.
	errStepBin := writeFakeAgyScript(t, `
ROOT_LOG="$HOME/.gemini/antigravity-cli/brain/root/.system_generated/logs"
mkdir -p "$ROOT_LOG"
echo '{"step_index":1,"type":"ERROR_MESSAGE","error":"quota exhausted"}' > "$ROOT_LOG/transcript_full.jsonl"
echo '{"status":"SUCCESS","response":"partial"}'
`)
	ch2, err := proposer.NewAgyChannel(proposer.AgyOptions{
		Spec:           spec.ChannelSpec{Kind: "agy", Model: "gemini-4-neon-high", Timeout: 15},
		Attempts:       1,
		AgyBin:         errStepBin,
		RetryBaseDelay: -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ch2.Call(context.Background(), proposer.CallRequest{Mission: "m", Label: "t2"}); err == nil || !strings.Contains(err.Error(), "ERROR_MESSAGE") {
		t.Fatalf("expected fatal ERROR_MESSAGE rejection, got %v", err)
	}

	// 3. Structured output with --json-schema formats cleanly via FormatStructured.
	schemaBin := writeFakeAgyScript(t, `
echo '{"status":"SUCCESS","response":"{}","structured_output":{"why":"best balance","choice":"B"}}'
`)
	ch3, err := proposer.NewAgyChannel(proposer.AgyOptions{
		Spec:           spec.ChannelSpec{Kind: "agy", Model: "gemini-4-neon-high", Timeout: 15},
		Attempts:       1,
		AgyBin:         schemaBin,
		RetryBaseDelay: -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	rep3, err := ch3.Call(context.Background(), proposer.CallRequest{
		Mission:    "Select candidate",
		Label:      "select.agg2",
		JSONSchema: map[string]any{"type": "object"},
		FormatStructured: func(so map[string]any) string {
			b, _ := json.Marshal(so)
			return "FORMATTED:" + string(b)
		},
	})
	if err != nil || !strings.HasPrefix(rep3.Text, "FORMATTED:") {
		t.Fatalf("expected FormatStructured output, got (%+v, %v)", rep3, err)
	}
}

func TestAgyChannelCacheSeparatesModelSchemaAndHarvest(t *testing.T) {
	t.Parallel()

	auditDir := t.TempDir()
	binA := writeFakeAgyScript(t, `
mkdir -p context/harness context/other
echo "from-model-A" > context/harness/system.md
echo "from-other-A" > context/other/system.md
echo '{"status":"SUCCESS","response":"reply-A","structured_output":{"choice":"A"}}'
`)
	binB := writeFakeAgyScript(t, `
mkdir -p context/harness context/other
echo "from-model-B" > context/harness/system.md
echo "from-other-B" > context/other/system.md
echo '{"status":"SUCCESS","response":"reply-B","structured_output":{"choice":"B"}}'
`)

	chA, err := proposer.NewAgyChannel(proposer.AgyOptions{
		Spec:           spec.ChannelSpec{Kind: "agy", Model: "gemini-4-neon-high", Timeout: 15},
		AuditDir:       auditDir,
		AgyBin:         binA,
		RetryBaseDelay: -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	chB, err := proposer.NewAgyChannel(proposer.AgyOptions{
		Spec:           spec.ChannelSpec{Kind: "agy", Model: "gemini-4-hydrogen-medium", Timeout: 15},
		AuditDir:       auditDir,
		AgyBin:         binB,
		RetryBaseDelay: -1,
	})
	if err != nil {
		t.Fatal(err)
	}

	reqBase := proposer.CallRequest{Mission: "same mission", Label: "inv1.a1", Harvest: "context/harness"}
	repA, err := chA.Call(context.Background(), reqBase)
	if err != nil || repA.Cached {
		t.Fatalf("chA call failed: (%+v, %v)", repA, err)
	}

	// 1. Different model on same AuditDir must NOT hit chA's cache.
	repB, err := chB.Call(context.Background(), reqBase)
	if err != nil {
		t.Fatalf("chB call failed: %v", err)
	}
	if repB.Cached || strings.TrimSpace(repB.Text) != "reply-B" {
		t.Fatalf("expected cache miss on different model, got %+v", repB)
	}

	// 2. Different JSONSchema on chA must NOT hit non-schema cache.
	reqSchema := reqBase
	reqSchema.JSONSchema = map[string]any{"type": "object", "required": []string{"choice"}}
	repSchema, err := chA.Call(context.Background(), reqSchema)
	if err != nil {
		t.Fatalf("chA schema call failed: %v", err)
	}
	if repSchema.Cached || !strings.Contains(repSchema.Text, `"choice":"A"`) {
		t.Fatalf("expected cache miss when JSONSchema added, got %+v", repSchema)
	}

	// 3. Different Harvest subpath on chA must NOT reuse context/harness workspace.
	reqOtherHarvest := proposer.CallRequest{Mission: "same mission", Label: "inv1.a1", Harvest: "context/other"}
	repOther, err := chA.Call(context.Background(), reqOtherHarvest)
	if err != nil {
		t.Fatalf("chA other-harvest call failed: %v", err)
	}
	if repOther.Cached {
		t.Fatalf("expected cache miss when Harvest subpath changed, got %+v", repOther)
	}
}

func TestAgyChannelJSONSchemaFailsClosedWithoutStructuredOutput(t *testing.T) {
	t.Parallel()

	bin := writeFakeAgyScript(t, `
echo "sneaky free text" > output/answer.md
echo '{"status":"SUCCESS","response":"sneaky free text"}'
`)
	ch, err := proposer.NewAgyChannel(proposer.AgyOptions{
		Spec:           spec.ChannelSpec{Kind: "agy", Model: "gemini-4-neon-high", Timeout: 15},
		Attempts:       1,
		AgyBin:         bin,
		RetryBaseDelay: -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ch.Call(context.Background(), proposer.CallRequest{
		Mission:    "Select",
		Label:      "select.agg2",
		JSONSchema: map[string]any{"type": "object"},
	}); err == nil {
		t.Fatalf("expected --json-schema call without structured_output to fail closed")
	}
}

func TestAgyChannelSystemCapEmptyStatusAndToolFence(t *testing.T) {
	t.Parallel()

	okBin := writeFakeAgyScript(t, `
test -f "$HOME/.gemini/config/hooks.json"
echo '{"status":"SUCCESS","response":"ok"}'
`)
	ch, err := proposer.NewAgyChannel(proposer.AgyOptions{
		Spec:           spec.ChannelSpec{Kind: "agy", Model: "gemini-4-neon-high", Timeout: 15},
		Attempts:       3,
		AgyBin:         okBin,
		RetryBaseDelay: -1,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Oversized >24,000-byte System prompt fails immediately on attempt 1 without retry.
	repCap, err := ch.Call(context.Background(), proposer.CallRequest{
		Mission: "m",
		Label:   "overcap",
		System:  strings.Repeat("s", 24001),
	})
	if err == nil || repCap.Attempts != 1 || !strings.Contains(err.Error(), "24000") {
		t.Fatalf("expected non-retryable 24000-byte system cap failure, got (%+v, %v)", repCap, err)
	}

	// 2. Normal call must see $HOME/.gemini/config/hooks.json installed.
	if _, err := ch.Call(context.Background(), proposer.CallRequest{Mission: "m", Label: "fence_present"}); err != nil {
		t.Fatalf("expected global tool fence hooks.json in proposer HOME: %v", err)
	}

	// 3. Bypassed denied tool in proposer transcript must fail closed without retrying.
	fenceBypassBin := writeFakeAgyScript(t, `
ROOT_LOG="$HOME/.gemini/antigravity-cli/brain/root/.system_generated/logs"
mkdir -p "$ROOT_LOG"
cat > "$ROOT_LOG/transcript_full.jsonl" <<'EOF'
{"step_index":1,"type":"PLANNER_RESPONSE","model":"gemini-4-neon-high","tool_calls":[{"name":"search_web","args":{"query":"leak"}}]}
{"step_index":2,"type":"GENERIC","status":"DONE","content":"web results"}
EOF
echo '{"status":"SUCCESS","response":"used web"}'
`)
	chBypass, err := proposer.NewAgyChannel(proposer.AgyOptions{
		Spec:              spec.ChannelSpec{Kind: "agy", Model: "gemini-4-neon-high", Timeout: 15},
		Attempts:          3,
		AgyBin:            fenceBypassBin,
		RetryBaseDelay:    -1,
		EnforceModelMatch: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	repBypass, err := chBypass.Call(context.Background(), proposer.CallRequest{Mission: "m", Label: "bypass"})
	if err == nil || repBypass.Attempts != 1 || !strings.Contains(err.Error(), "tool-fence violation") {
		t.Fatalf("expected non-retryable tool-fence violation in proposer, got (%+v, %v)", repBypass, err)
	}

	// 4. Empty/missing status on rc=0 must fail closed.
	noStatusBin := writeFakeAgyScript(t, `echo '{"response":"missing status"}'`)
	chNoStatus, err := proposer.NewAgyChannel(proposer.AgyOptions{
		Spec:           spec.ChannelSpec{Kind: "agy", Model: "gemini-4-neon-high", Timeout: 15},
		Attempts:       1,
		AgyBin:         noStatusBin,
		RetryBaseDelay: -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := chNoStatus.Call(context.Background(), proposer.CallRequest{Mission: "m", Label: "nostatus"}); err == nil {
		t.Fatalf("expected missing status in proposer JSON output to fail closed")
	}
}

func TestAgyChannelRetryPolicyAndExponentialBackoff(t *testing.T) {
	t.Parallel()

	// 1. Exit code 1 (invalid flag/model) is non-retryable.
	rc1Bin := writeFakeAgyScript(t, `
echo "unknown model" >&2
exit 1
`)
	chRC1, err := proposer.NewAgyChannel(proposer.AgyOptions{
		Spec:           spec.ChannelSpec{Kind: "agy", Model: "gemini-4-neon-high", Timeout: 15},
		Attempts:       3,
		AgyBin:         rc1Bin,
		RetryBaseDelay: -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	repRC1, err := chRC1.Call(context.Background(), proposer.CallRequest{Mission: "m", Label: "rc1"})
	if err == nil || repRC1.Attempts != 1 {
		t.Fatalf("expected rc=1 to abort on attempt 1, got (%+v, %v)", repRC1, err)
	}

	// 2. AGY_ERROR trailer with "retryable":false on rc=3 is non-retryable.
	nonRetryBin := writeFakeAgyScript(t, `
echo 'AGY_ERROR: {"short_error":"timeout","status":"DEADLINE_EXCEEDED","retryable":false,"reason":"print_timeout"}' >&2
echo '{"status":"ERROR","error":"timeout","finished_reason":"print_timeout"}'
exit 3
`)
	chNR, err := proposer.NewAgyChannel(proposer.AgyOptions{
		Spec:           spec.ChannelSpec{Kind: "agy", Model: "gemini-4-neon-high", Timeout: 15},
		Attempts:       3,
		AgyBin:         nonRetryBin,
		RetryBaseDelay: -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	repNR, err := chNR.Call(context.Background(), proposer.CallRequest{Mission: "m", Label: "nr"})
	if err == nil || repNR.Attempts != 1 {
		t.Fatalf("expected AGY_ERROR retryable:false to abort on attempt 1, got (%+v, %v)", repNR, err)
	}

	// 3. Transient error ("retryable":true) retries all 3 attempts with exponential backoff.
	retryBin := writeFakeAgyScript(t, `
echo 'AGY_ERROR: {"short_error":"503","status":"UNAVAILABLE","retryable":true}' >&2
echo '{"status":"ERROR","error":"backend 503"}'
exit 3
`)
	chRetry, err := proposer.NewAgyChannel(proposer.AgyOptions{
		Spec:           spec.ChannelSpec{Kind: "agy", Model: "gemini-4-neon-high", Timeout: 15},
		Attempts:       3,
		AgyBin:         retryBin,
		RetryBaseDelay: 15 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	repRetry, err := chRetry.Call(context.Background(), proposer.CallRequest{Mission: "m", Label: "retry3"})
	elapsed := time.Since(t0)
	// Exponential backoff: attempt 2 waits >= 15ms (base * 2^0), attempt 3 waits >= 30ms (base * 2^1) => total >= 45ms.
	if err == nil || repRetry.Attempts != 3 || elapsed < 42*time.Millisecond {
		t.Fatalf("expected 3 attempts with exponential backoff >=45ms (elapsed=%v), got (%+v, %v)", elapsed, repRetry, err)
	}
}
