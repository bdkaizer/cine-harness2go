package agy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
)

const truncSuffixFmt = "…(+%d chars — render truncation)"

var (
	rxAdditionalMeta = regexp.MustCompile(`(?s)<ADDITIONAL_METADATA>.*?</ADDITIONAL_METADATA>`)
	rxUserReqTags    = regexp.MustCompile(`(?s)^\s*<USER_REQUEST>\s*(.*?)\s*</USER_REQUEST>\s*$`)
	rxCmdTimestamp   = regexp.MustCompile(`(?m)^(?:Created At|Completed At):[^\n]*\n`)
)

// ClipTrajectoryText strips NUL bytes and clips s at n Unicode characters
// (runes), appending the standard Harness² renderer truncation suffix.
func ClipTrajectoryText(s string, n int) string {
	clean := strings.ReplaceAll(s, "\x00", "")
	if n <= 0 {
		return clean
	}
	runes := []rune(clean)
	if len(runes) <= n {
		return clean
	}
	return string(runes[:n]) + fmt.Sprintf(truncSuffixFmt, len(runes)-n)
}

// ReadTrajectory renders an Antigravity `trajectory.full.jsonl` (or fallback
// `trajectory.stream.jsonl` / OpenCode JSONL stream) into the shared
// `[USER]/[THINKING]/[ASSISTANT]/[ACTION]/[OBSERVATION]/[OBSERVATION ERROR]/[ERROR]/[HARNESS]`
// grammar (`spec/agy-cli.lock.md` §3.1 and §2.6 of the plan).
func ReadTrajectory(path string, obsTrunc, maxChars, argsTrunc int) (string, error) {
	if argsTrunc <= 0 {
		argsTrunc = 400
	}
	if obsTrunc <= 0 {
		obsTrunc = 50000
	}
	rawBytes, err := os.ReadFile(path)
	if err != nil {
		return fmt.Sprintf("(failed to read trajectory: %v)", err), err
	}
	return RenderTrajectoryText(string(rawBytes), obsTrunc, maxChars, argsTrunc), nil
}

// RenderTrajectoryText auto-detects `transcript_full.jsonl`, `stream-json`, or
// legacy OpenCode JSONL events and renders them into the shared trajectory grammar.
func RenderTrajectoryText(raw string, obsTrunc, maxChars, argsTrunc int) string {
	if argsTrunc <= 0 {
		argsTrunc = 400
	}
	var lines []string
	sawUser := false

	for _, rawLine := range strings.Split(raw, "\n") {
		ln := strings.TrimSpace(rawLine)
		if !strings.HasPrefix(ln, "{") {
			continue
		}
		var ev map[string]any
		if err := json.Unmarshal([]byte(ln), &ev); err != nil || ev == nil {
			continue
		}

		// 1. Synthetic RunnerExit record appended on non-zero exit or timeout.
		if reReason, ok := ev["runner_exit"].(string); ok && reReason != "" {
			lines = append(lines, "[ERROR] RunnerExit: "+ClipTrajectoryText(reReason, 300))
			continue
		}

		// 2. Native agy transcript_full.jsonl record (`step_index` + `type`).
		if stepType, ok := ev["type"].(string); ok && isAgyTranscriptType(stepType) {
			renderAgyTranscriptStep(ev, stepType, &sawUser, obsTrunc, argsTrunc, &lines)
			continue
		}

		// 3. agy `--output-format stream-json` NDJSON fallback (`event` key).
		if streamEv, ok := ev["event"].(string); ok {
			renderAgyStreamEvent(ev, streamEv, obsTrunc, argsTrunc, &lines)
			continue
		}

		// 4. Legacy OpenCode JSONL event grammar (`testdata/golden/trajectories.json`).
		renderOpenCodeEvent(ev, obsTrunc, argsTrunc, &lines)
	}

	rendered := strings.TrimSpace(strings.Join(lines, "\n"))
	if rendered == "" {
		return "(no parseable events in trajectory)"
	}
	if maxChars > 0 {
		runes := []rune(rendered)
		if len(runes) > maxChars {
			dropped := len(runes) - maxChars
			rendered = string(runes[:maxChars]) + "\n" + fmt.Sprintf(truncSuffixFmt, dropped)
		}
	}
	return rendered
}

func isAgyTranscriptType(t string) bool {
	switch t {
	case "USER_INPUT", "PLANNER_RESPONSE", "GENERIC", "SYSTEM_MESSAGE", "ERROR_MESSAGE":
		return true
	default:
		return false
	}
}

func renderAgyTranscriptStep(
	ev map[string]any,
	stepType string,
	sawUser *bool,
	obsTrunc, argsTrunc int,
	lines *[]string,
) {
	switch stepType {
	case "USER_INPUT":
		if *sawUser {
			return
		}
		*sawUser = true
		content, _ := ev["content"].(string)
		cleaned := strings.TrimSpace(rxAdditionalMeta.ReplaceAllString(content, ""))
		if m := rxUserReqTags.FindStringSubmatch(cleaned); len(m) == 2 {
			cleaned = m[1]
		}
		if cleaned != "" {
			*lines = append(*lines, "[USER] "+ClipTrajectoryText(cleaned, obsTrunc))
		}

	case "PLANNER_RESPONSE":
		if thought, _ := ev["thought"].(string); strings.TrimSpace(thought) != "" {
			*lines = append(*lines, "[THINKING] "+ClipTrajectoryText(strings.TrimSpace(thought), obsTrunc))
		}
		if content, _ := ev["content"].(string); strings.TrimSpace(content) != "" {
			*lines = append(*lines, "[ASSISTANT] "+ClipTrajectoryText(strings.TrimSpace(content), obsTrunc))
		}
		if tcs, ok := ev["tool_calls"].([]any); ok {
			for _, rawTC := range tcs {
				tc, okM := rawTC.(map[string]any)
				if !okM {
					continue
				}
				name, _ := tc["name"].(string)
				if name == "" {
					name = "tool"
				}
				argsStr := marshalPythonStyleJSON(tc["args"])
				*lines = append(*lines, fmt.Sprintf("[ACTION] %s(%s)", name, ClipTrajectoryText(argsStr, argsTrunc)))
			}
		}

	case "GENERIC":
		status, _ := ev["status"].(string)
		exitCode, hasExit := floatField(ev, "exit_code")
		content, _ := ev["content"].(string)
		content = strings.TrimSpace(rxCmdTimestamp.ReplaceAllString(content, ""))
		errTxt, _ := ev["error"].(string)
		if status == "ERROR" || (hasExit && int(exitCode) != 0) {
			msg := content
			if errTxt != "" && msg != "" {
				msg = errTxt + "\n" + msg
			} else if errTxt != "" {
				msg = errTxt
			}
			*lines = append(*lines, "[OBSERVATION ERROR] "+ClipTrajectoryText(msg, obsTrunc))
		} else if content != "" {
			*lines = append(*lines, "[OBSERVATION] "+ClipTrajectoryText(content, obsTrunc))
		}

	case "ERROR_MESSAGE":
		errTxt, _ := ev["error"].(string)
		if errTxt == "" {
			errTxt, _ = ev["content"].(string)
		}
		if strings.TrimSpace(errTxt) != "" {
			*lines = append(*lines, "[ERROR] "+ClipTrajectoryText(strings.TrimSpace(errTxt), 300))
		}

	case "SYSTEM_MESSAGE":
		content, _ := ev["content"].(string)
		if strings.TrimSpace(content) != "" {
			*lines = append(*lines, "[HARNESS] "+ClipTrajectoryText(strings.TrimSpace(content), obsTrunc))
		}
	}
}

func renderAgyStreamEvent(ev map[string]any, kind string, obsTrunc, argsTrunc int, lines *[]string) {
	switch kind {
	case "step_update":
		su, _ := ev["step_update"].(map[string]any)
		if su == nil {
			return
		}
		state, _ := su["state"].(string)
		if state != "" && state != "DONE" {
			return
		}
		stType, _ := su["step_type"].(string)
		switch stType {
		case "agent_response":
			if txt, _ := su["text_delta"].(string); strings.TrimSpace(txt) != "" {
				*lines = append(*lines, "[ASSISTANT] "+ClipTrajectoryText(strings.TrimSpace(txt), obsTrunc))
			}
		case "tool":
			ti, _ := su["tool_info"].(map[string]any)
			name, _ := su["tool_name"].(string)
			if name == "" && ti != nil {
				name, _ = ti["name"].(string)
			}
			if name == "" {
				name = "tool"
			}
			var params any
			var out any
			if ti != nil {
				params = ti["parameters"]
				out = ti["output"]
			}
			*lines = append(*lines, fmt.Sprintf("[ACTION] %s(%s)", name, ClipTrajectoryText(marshalPythonStyleJSON(params), argsTrunc)))
			if outStr, ok := out.(string); ok && strings.TrimSpace(outStr) != "" {
				*lines = append(*lines, "[OBSERVATION] "+ClipTrajectoryText(outStr, obsTrunc))
			}
		case "error_message":
			if eTxt, _ := su["error"].(string); eTxt != "" {
				*lines = append(*lines, "[ERROR] "+ClipTrajectoryText(eTxt, 300))
			}
		}

	case "result":
		res, _ := ev["result"].(map[string]any)
		if res == nil {
			return
		}
		status, _ := res["status"].(string)
		turns, _ := floatField(res, "num_turns")
		u, _ := res["usage"].(map[string]any)
		inT, _ := floatField(u, "input_tokens")
		outT, _ := floatField(u, "output_tokens")
		thT, _ := floatField(u, "thinking_tokens")
		caT, _ := floatField(u, "cache_read_tokens")
		*lines = append(*lines, fmt.Sprintf(
			"[HARNESS] result status=%s turns=%d tokens in=%d out=%d thinking=%d cached=%d",
			status, int(turns), int(inT), int(outT), int(thT), int(caT),
		))
	}
}

func renderOpenCodeEvent(ev map[string]any, obsTrunc, argsTrunc int, lines *[]string) {
	if errObj, ok := ev["error"].(map[string]any); ok {
		var msg string
		if dataObj, okD := errObj["data"].(map[string]any); okD {
			msg, _ = dataObj["message"].(string)
		}
		if msg == "" {
			msg, _ = errObj["message"].(string)
		}
		if msg == "" {
			b, _ := json.Marshal(errObj)
			msg = ClipTrajectoryText(string(b), 300)
		}
		*lines = append(*lines, "[ERROR] "+ClipTrajectoryText(msg, 300))
		return
	}

	part := ev
	if pObj, ok := ev["part"].(map[string]any); ok {
		part = pObj
	}
	ptype, _ := part["type"].(string)
	if ptype == "" {
		ptype, _ = ev["type"].(string)
	}

	switch ptype {
	case "text", "reasoning":
		tag := "ASSISTANT"
		if ptype == "reasoning" {
			tag = "THINKING"
		}
		txt, _ := part["text"].(string)
		if txt == "" {
			txt, _ = part["content"].(string)
		}
		if strings.TrimSpace(txt) != "" {
			*lines = append(*lines, fmt.Sprintf("[%s] %s", tag, ClipTrajectoryText(txt, obsTrunc)))
		}

	case "tool", "tool_use", "tool_call", "tool-invocation":
		name := firstNonEmptyString(part["tool"], ev["tool"], part["name"])
		if name == "" {
			if ti, ok := part["toolInvocation"].(map[string]any); ok {
				name, _ = ti["toolName"].(string)
			}
		}
		if name == "" {
			name = "tool"
		}
		state := part
		if stObj, ok := part["state"].(map[string]any); ok {
			state = stObj
		}
		status, _ := state["status"].(string)
		tin := firstNonNil(state["input"], part["input"], part["args"])
		tout := firstNonNil(state["output"], state["result"], part["output"])
		argsStr := ""
		if tin != nil {
			argsStr = marshalPythonStyleJSON(tin)
		}
		*lines = append(*lines, fmt.Sprintf("[ACTION] %s(%s)", name, ClipTrajectoryText(argsStr, argsTrunc)))
		if status == "error" {
			errVal := fmt.Sprint(firstNonNil(state["error"], ""))
			*lines = append(*lines, "[OBSERVATION ERROR] "+ClipTrajectoryText(errVal, obsTrunc))
		} else if tout != nil {
			*lines = append(*lines, "[OBSERVATION] "+ClipTrajectoryText(fmt.Sprint(tout), obsTrunc))
		}
	}
}

func firstNonEmptyString(vals ...any) string {
	for _, v := range vals {
		if s, ok := v.(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func firstNonNil(vals ...any) any {
	for _, v := range vals {
		if v != nil {
			return v
		}
	}
	return nil
}

func floatField(m map[string]any, k string) (float64, bool) {
	if m == nil {
		return 0, false
	}
	v, ok := m[k].(float64)
	return v, ok
}

// marshalPythonStyleJSON serializes v without HTML escaping and inserts spaces
// after `:` and `,` outside string literals so JSON args match Python's `json.dumps`.
func marshalPythonStyleJSON(v any) string {
	if v == nil {
		return ""
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return fmt.Sprint(v)
	}
	compact := strings.TrimSuffix(buf.String(), "\n")
	var out strings.Builder
	inStr := false
	escaped := false
	for i := 0; i < len(compact); i++ {
		ch := compact[i]
		out.WriteByte(ch)
		if inStr {
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inStr = false
			}
			continue
		}
		switch ch {
		case '"':
			inStr = true
		case ':', ',':
			out.WriteByte(' ')
		}
	}
	return out.String()
}
