//go:build ignore

package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// PreToolUse hook mechanically enforcing the immutable formal-specification
// oracle fence: blocks file edits targeting `spec/lean/`, `spec/dafny/`, or
// `*_vectors/*.jsonl` without spending always-on prompt tokens.
func main() {
	raw, err := io.ReadAll(os.Stdin)
	if err != nil {
		emit("allow", "")
		return
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		emit("allow", "")
		return
	}
	tc, _ := payload["toolCall"].(map[string]any)
	args, _ := tc["args"].(map[string]any)
	if args == nil {
		emit("allow", "")
		return
	}

	var candidates []string
	for _, key := range []string{"Path", "TargetFile", "path", "target_file", "file_path"} {
		if v, ok := args[key].(string); ok && strings.TrimSpace(v) != "" {
			candidates = append(candidates, v)
		}
	}
	for _, p := range candidates {
		norm := filepath.ToSlash(filepath.Clean(p))
		if isProtectedOraclePath(norm) {
			emit("deny", "immutable formal oracle path cannot be edited by Go implementation workers: "+norm)
			return
		}
	}
	emit("allow", "")
}

func isProtectedOraclePath(norm string) bool {
	if strings.HasPrefix(norm, "spec/lean/") || strings.Contains(norm, "/spec/lean/") {
		return true
	}
	if strings.HasPrefix(norm, "spec/dafny/") || strings.Contains(norm, "/spec/dafny/") {
		return true
	}
	if strings.HasSuffix(norm, ".jsonl") && strings.Contains(norm, "_vectors/") {
		return true
	}
	return false
}

func emit(decision, reason string) {
	doc := map[string]string{"decision": decision}
	if reason != "" {
		doc["reason"] = reason
	}
	b, _ := json.Marshal(doc)
	_, _ = os.Stdout.Write(b)
}
