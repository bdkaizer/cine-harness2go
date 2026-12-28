package agy

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestClampSpannerCGExploreRequestOverflowAndTrimUTF8(t *testing.T) {
	// S1-22: 1e20 overflows int64 on conversion; must still clamp to maxFiles.
	req := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"spannercg_explore","arguments":{"query":"foo","maxFiles":1e20}}}`)
	out := ClampSpannerCGExploreRequest(req, 6, "")
	var parsed map[string]any
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatal(err)
	}
	args := parsed["params"].(map[string]any)["arguments"].(map[string]any)
	if got := args["maxFiles"].(float64); got != 6 {
		t.Fatalf("maxFiles = %v, want 6", got)
	}

	// S1-23: Multiple content items must share total budget and stay valid UTF-8.
	multi := map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"result": map[string]any{
			"content": []any{
				map[string]any{"type": "text", "text": strings.Repeat("界", 200)},
				map[string]any{"type": "text", "text": strings.Repeat("α", 200)},
			},
		},
	}
	rawMulti, _ := json.Marshal(multi)
	trimmed := TrimSpannerCGResponse(rawMulti, 400)
	var trimmedDoc map[string]any
	if err := json.Unmarshal(trimmed, &trimmedDoc); err != nil {
		t.Fatal(err)
	}
	content := trimmedDoc["result"].(map[string]any)["content"].([]any)
	totalLen := 0
	for _, it := range content {
		txt := it.(map[string]any)["text"].(string)
		if !utf8.ValidString(txt) {
			t.Fatalf("trimmed text contains invalid UTF-8: %q", txt)
		}
		totalLen += len(txt)
	}
	if totalLen > 400 {
		t.Fatalf("combined trimmed text len = %d, want <= 400", totalLen)
	}
}
