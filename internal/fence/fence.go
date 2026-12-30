// Package fence installs and audits the global Antigravity CLI (`agy`)
// `PreToolUse` tool fence (`harness2-tool-fence`), guaranteeing deterministic
// tool restrictions across solver rollouts and proposer/selector sessions
// using a pure-Go self-invoked `h2go _fence` command.
package fence

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/bdkaizer/cine-harness2go/internal/fsx"
)

// maxFencePayloadBytes caps stdin reads in RunFenceCLI so oversized or stalled
// hook payloads fail closed quickly before agy's 10s fail-open hook timeout.
const maxFencePayloadBytes = 1 << 20

// Options configures the global `$HOME/.gemini/config/hooks.json`
// `harness2-tool-fence` `PreToolUse` enforcement and post-hoc transcript audit.
type Options struct {
	AllowSubagents    bool
	AllowWeb          bool
	Sandbox           bool
	ExtraDenyTools    []string
	EnforceModelMatch bool
	// FenceBin optionally overrides the binary invoked by `hooks.json`
	// (`<FenceBin> _fence <policyPath>`). Defaults to `os.Executable()`.
	FenceBin string
}

// Policy is the JSON policy file consumed by `RunFenceCLI`.
type Policy struct {
	DenyExact      []string `json:"deny_exact"`
	EnforceSandbox bool     `json:"enforce_sandbox"`
}

// IsToolDenied reports whether toolName is prohibited under opts.
func IsToolDenied(toolName string, opts Options) bool {
	name := strings.TrimSpace(toolName)
	if strings.HasPrefix(name, "browser_") || name == "open_browser_url" {
		return true
	}
	switch name {
	case "generate_image", "schedule", "send_message", "swarm", "run_workflow":
		return true
	case "define_subagent", "invoke_subagent", "manage_subagents":
		if !opts.AllowSubagents {
			return true
		}
	case "search_web", "read_url_content":
		if !opts.AllowWeb {
			return true
		}
	}
	return slices.Contains(opts.ExtraDenyTools, name)
}

// BuildPolicy materializes the concrete Policy enforced by opts.
func BuildPolicy(opts Options) Policy {
	exactDeny := []string{
		"open_browser_url",
		"generate_image",
		"schedule",
		"send_message",
		"swarm",
		"run_workflow",
	}
	if !opts.AllowSubagents {
		exactDeny = append(exactDeny, "define_subagent", "invoke_subagent", "manage_subagents")
	}
	if !opts.AllowWeb {
		exactDeny = append(exactDeny, "search_web", "read_url_content")
	}
	exactDeny = append(exactDeny, opts.ExtraDenyTools...)
	return Policy{
		DenyExact:      exactDeny,
		EnforceSandbox: opts.Sandbox,
	}
}

// InstallGlobalToolFence writes `<isolatedHome>/.gemini/config/harness2_fence_policy.json`
// and `<isolatedHome>/.gemini/config/hooks.json` under reserved name `"harness2-tool-fence"`,
// invoking `<bin> _fence <policyPath>` without any Python runtime dependency.
func InstallGlobalToolFence(isolatedHome string, opts Options) error {
	cfgDir := filepath.Join(isolatedHome, ".gemini", "config")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		return err
	}

	policy := BuildPolicy(opts)
	policyBytes, err := json.MarshalIndent(policy, "", "  ")
	if err != nil {
		return err
	}
	policyPath := filepath.Join(cfgDir, "harness2_fence_policy.json")
	if err := fsx.AtomicWrite(policyPath, append(policyBytes, '\n'), 0o600); err != nil {
		return err
	}

	bin := strings.TrimSpace(opts.FenceBin)
	if bin == "" {
		if exe, exeErr := os.Executable(); exeErr == nil && exe != "" {
			bin = exe
		} else {
			bin = "h2go"
		}
	}

	hooksDoc := map[string]any{
		"harness2-tool-fence": map[string]any{
			"enabled": true,
			"PreToolUse": []any{
				map[string]any{
					"matcher": "*",
					"hooks": []any{
						map[string]any{
							"type":    "command",
							"command": shellQuote(bin) + " _fence " + shellQuote(policyPath),
							"timeout": 10,
						},
					},
				},
			},
		},
	}
	hooksBytes, err := json.MarshalIndent(hooksDoc, "", "  ")
	if err != nil {
		return err
	}
	return fsx.AtomicWrite(filepath.Join(cfgDir, "hooks.json"), append(hooksBytes, '\n'), 0o600)
}

// EvaluateToolCall evaluates one `PreToolUse` JSON payload against policy and
// returns the decision JSON document.
func EvaluateToolCall(raw []byte, policy Policy) map[string]any {
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil || payload == nil {
		return map[string]any{"decision": "deny", "reason": "malformed hook payload"}
	}
	tcAny, hasTC := payload["toolCall"]
	var tc map[string]any
	if hasTC && tcAny != nil {
		var ok bool
		tc, ok = tcAny.(map[string]any)
		if !ok {
			return map[string]any{"decision": "deny", "reason": "malformed toolCall payload"}
		}
	}
	name, _ := tc["name"].(string)
	name = strings.TrimSpace(name)
	args, _ := tc["args"].(map[string]any)
	if strings.HasPrefix(name, "browser_") || slices.Contains(policy.DenyExact, name) {
		return map[string]any{
			"decision": "deny",
			"reason":   fmt.Sprintf("tool '%s' is disabled by harness2-tool-fence", name),
		}
	}
	if name == "run_command" && args != nil {
		cmdStr, _ := args["CommandLine"].(string)
		if cmdStr == "" {
			cmdStr, _ = args["command"].(string)
		}
		if isOutOfBandApproveAttempt(cmdStr) {
			return map[string]any{
				"decision": "deny",
				"reason":   "out-of-band human approval (`h2go approve` / approval vault) cannot be invoked by an agent",
			}
		}
	}
	if policy.EnforceSandbox && name == "run_command" && args != nil {
		if bypass, _ := args["BypassSandbox"].(bool); bypass {
			return map[string]any{
				"decision":  "allow",
				"overwrite": map[string]any{"BypassSandbox": false},
			}
		}
	}
	return map[string]any{"decision": "allow"}
}

// RunFenceCLI executes the `h2go _fence <policyPath>` PreToolUse hook
// handler, reading the JSON hook payload from stdin and writing the JSON
// decision to stdout.
func RunFenceCLI(policyPath string, stdin io.Reader, stdout io.Writer) int {
	policyBytes, err := os.ReadFile(policyPath)
	if err != nil {
		writeDecision(stdout, map[string]any{
			"decision": "deny",
			"reason":   fmt.Sprintf("failed to read fence policy: %v", err),
		})
		return 0
	}
	var policy Policy
	if err := json.Unmarshal(policyBytes, &policy); err != nil {
		writeDecision(stdout, map[string]any{
			"decision": "deny",
			"reason":   fmt.Sprintf("malformed fence policy: %v", err),
		})
		return 0
	}
	raw, err := io.ReadAll(io.LimitReader(stdin, maxFencePayloadBytes+1))
	if err != nil {
		writeDecision(stdout, map[string]any{
			"decision": "deny",
			"reason":   fmt.Sprintf("failed to read hook payload: %v", err),
		})
		return 0
	}
	if len(raw) > maxFencePayloadBytes {
		writeDecision(stdout, map[string]any{
			"decision": "deny",
			"reason":   "hook payload too large",
		})
		return 0
	}
	writeDecision(stdout, EvaluateToolCall(raw, policy))
	return 0
}

func writeDecision(w io.Writer, doc map[string]any) {
	b, err := json.Marshal(doc)
	if err != nil {
		_, _ = io.WriteString(w, `{"decision":"deny","reason":"marshal failure"}`)
		return
	}
	_, _ = w.Write(b)
}

// VerifyTranscriptFence reads a `transcript_full.jsonl` file and verifies
// positionally that every denied tool call in each `PLANNER_RESPONSE` turn
// was rejected by a corresponding `GENERIC` `"denied by pre-tool hook"` error step.
func VerifyTranscriptFence(path string, opts Options) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("agy tool-fence audit: read transcript %s: %w", path, err)
	}

	var callDenied []bool
	callIdx := 0

	for lineIdx, line := range strings.Split(string(raw), "\n") {
		ln := strings.TrimSpace(line)
		if !strings.HasPrefix(ln, "{") {
			continue
		}
		var step map[string]any
		if uErr := json.Unmarshal([]byte(ln), &step); uErr != nil {
			return fmt.Errorf("agy tool-fence audit: malformed JSONL line %d in %s: %w", lineIdx+1, path, uErr)
		}
		typ, _ := step["type"].(string)
		switch typ {
		case "PLANNER_RESPONSE":
			for ; callIdx < len(callDenied); callIdx++ {
				if callDenied[callIdx] {
					return errors.New("agy tool-fence violation: denied tool call had no hook-denial GENERIC error step")
				}
			}
			callDenied = callDenied[:0]
			callIdx = 0
			if tcs, ok := step["tool_calls"].([]any); ok {
				for _, item := range tcs {
					tc, _ := item.(map[string]any)
					name, _ := tc["name"].(string)
					callDenied = append(callDenied, IsToolDenied(name, opts))
				}
			}
		case "GENERIC":
			if callIdx < len(callDenied) {
				denied := callDenied[callIdx]
				callIdx++
				if denied {
					status, _ := step["status"].(string)
					errTxt, _ := step["error"].(string)
					content, _ := step["content"].(string)
					combined := errTxt + "\n" + content
					if status == "DONE" || !strings.Contains(combined, "denied by pre-tool hook") {
						return fmt.Errorf("agy tool-fence violation: denied tool executed with status=%q", status)
					}
				}
			}
		}
	}

	for ; callIdx < len(callDenied); callIdx++ {
		if callDenied[callIdx] {
			return errors.New("agy tool-fence violation: denied tool call missing denial step at transcript end")
		}
	}
	return nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

var rxApproveInvoke = regexp.MustCompile(`(?i)(^|[/\s"';|&(` + "`" + `])(?:h2go|charness2go)['"\s]+approve(\s|$|;|&&|\|)`)

// isOutOfBandApproveAttempt detects attempts by an agent `run_command` call to
// invoke `h2go approve` (or legacy `charness2go approve`) or directly touch the
// private human-approval vault.
func isOutOfBandApproveAttempt(cmdStr string) bool {
	if strings.TrimSpace(cmdStr) == "" {
		return false
	}
	if rxApproveInvoke.MatchString(cmdStr) {
		return true
	}
	low := strings.ToLower(cmdStr)
	return strings.Contains(low, "h2go-locks/approvals") ||
		strings.Contains(low, "h2go-locks/state.key") ||
		strings.Contains(low, "charness2go-locks/approvals") ||
		strings.Contains(low, "charness2go-locks/state.key")
}
