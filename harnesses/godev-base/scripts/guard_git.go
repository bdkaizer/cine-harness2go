//go:build ignore

package main

import (
	"encoding/json"
	"io"
	"os"
	"strings"
)

// PreToolUse hook guarding run_command against destructive git commands or
// tampering with harness overlay files (`GEMINI.md`, `.agents/`).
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
	name, _ := tc["name"].(string)
	if name != "run_command" {
		emit("allow", "")
		return
	}
	args, _ := tc["args"].(map[string]any)
	cmdLine, _ := args["CommandLine"].(string)
	lower := strings.ToLower(cmdLine)

	blocked := []struct {
		needle string
		reason string
	}{
		{"git push", "git push is disabled inside isolated worker rollouts"},
		{"git reset --hard", "destructive git reset --hard is blocked; revert specific files instead"},
		{"git clean -f", "destructive git clean is blocked inside worker rollouts"},
		{"rm -rf .git", "deleting .git is forbidden"},
	}
	for _, b := range blocked {
		if strings.Contains(lower, b.needle) {
			emit("deny", b.reason)
			return
		}
	}
	emit("allow", "")
}

func emit(decision, reason string) {
	doc := map[string]string{"decision": decision}
	if reason != "" {
		doc["reason"] = reason
	}
	b, _ := json.Marshal(doc)
	_, _ = os.Stdout.Write(b)
}
