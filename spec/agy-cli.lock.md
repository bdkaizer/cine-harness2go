# Antigravity CLI (`agy`) Lock Specification

- **Pinned binary:** `/home/wdk/.local/bin/agy`
- **Pinned version:** `1.5.22` (`agy --version`)
- **Verified date:** `2026-12-19` / `2026-12-20` (live headless probes on Linux `x86_64`)

This document locks the empirical CLI flags, exit codes, JSON schemas, discovery paths, hook payloads, subagent frontmatter, sandbox semantics, and accounting rules verified in Task 0.0 before Phase 1 implementation. `charness2go check` enforces `agy --version` compatibility against this specification.

---

## 1. Invocation & Exit Codes

### Headless print mode
```text
agy -p "<prompt>" \
    --output-format <json|stream-json> \
    --model <model-id> \
    --dangerously-skip-permissions \
    --print-timeout <duration> \
    [--json-schema <path-or-json>] \
    [--sandbox] \
    [--settings <json-or-path>]
```

- **Isolation contract:** Every `agy` invocation runs with:
  - `cwd` set to an isolated directory containing an initialized `.git/` directory so hierarchical upward rule/skill/agent discovery terminates at `cwd`.
  - `HOME` set to a per-session directory `<session_tmp>/.home` containing a `0600` copy of `~/.gemini/antigravity-cli/antigravity-oauth-token`. This isolates session logs/brains and hides global `~/.gemini/config/` plugins and MCP servers.
- **Verified exit codes:**
  - `0`: Turn completed with `status == "SUCCESS"`.
  - `1`: CLI configuration / invalid flag / unrecognized `--model` (`finished_reason == "error"`, zero tokens). Non-retryable.
  - `3`: Execution error (`PreInvocation` termination, turn error) or `--print-timeout` deadline exceeded (`finished_reason == "error"` or `"print_timeout"`).
- **Machine-readable stderr trailer on failure:**
  ```text
  AGY_ERROR: {"short_error":"...","status":"DEADLINE_EXCEEDED","retryable":false,"reason":"print_timeout"}
  ```

---

## 2. Output Schemas

### 2.1 `--output-format json` (and final `result` event of `stream-json`)

Standard response:
```json
{
  "conversation_id": "7dbd774c-1539-4309-b9c1-114b64f92a6d",
  "status": "SUCCESS",
  "response": "...",
  "duration_seconds": 11.191282096,
  "num_turns": 1,
  "usage": {
    "input_tokens": 21343,
    "output_tokens": 431,
    "thinking_tokens": 230,
    "cache_read_tokens": 41417,
    "total_tokens": 21774
  }
}
```

With `--json-schema <file>` (enforced via an automatic `finish` tool call):
```json
{
  "conversation_id": "b7743153-fd26-4cd5-ba91-0fcd08eeaf37",
  "status": "SUCCESS",
  "response": "{\"choice\":\"A\",\"why\":\"...\"}\n",
  "structured_output": {
    "choice": "A",
    "why": "..."
  },
  "json_schema": { "...": "..." },
  "duration_seconds": 8.9866,
  "num_turns": 1,
  "usage": { "...": 0 }
}
```
- **Precedence rule:** When `--json-schema` is used (`select.*`, `experience.*`), `structured_output` is authoritative. Without `--json-schema`, non-empty `output/answer.md` takes precedence over `response`.

Error response (`rc != 0` or `status != "SUCCESS"`):
```json
{
  "conversation_id": "bee44814-cbc0-429a-9d54-32c46b24631d",
  "status": "ERROR",
  "response": "",
  "error": "print timeout after 1ms with the turn still in progress; the response is partial",
  "duration_seconds": 0,
  "num_turns": 1,
  "usage": { "input_tokens": 0, "output_tokens": 0, "thinking_tokens": 0, "cache_read_tokens": 0, "total_tokens": 0 },
  "finished_reason": "print_timeout"
}
```

### 2.2 `--output-format stream-json` (NDJSON)

Each line has `{"event": "<kind>", "<kind>": {...}}`:
1. `init`: `{"event":"init","conversation_id":"...","init":{"model":"gemini-4-hydrogen-low","cwd":"...","tools":[...],"permission_mode":"always-proceed"}}`
2. `step_update`:
   - `step_type`: `"user_input" | "agent_response" | "tool" | "error_message"`
   - `state`: `"ACTIVE" | "DONE"`
   - Optional fields: `tool_name`, `tool_info: {name, parameters, output?}`, `text_delta`, `duration_seconds`, `usage`.
   - Note: `stream-json` summarizes some file tool outputs (e.g. `"5 lines, 175 bytes"` for `read_file`), so `transcript_full.jsonl` is the primary trajectory source.
3. `result`: wraps the §2.1 object under `"result"`.

---

## 3. Full Transcript Schema & Multi-Agent Accounting

Path inside isolated `HOME`:
```text
$HOME/.gemini/antigravity-cli/brain/<conversation_id>/.system_generated/logs/transcript_full.jsonl
```

### 3.1 Verified step record types
- **User prompt:**
  `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"...","content":"<USER_REQUEST>\n...\n</USER_REQUEST>\n<ADDITIONAL_METADATA>..."}`
- **Model turn / tool invocation:**
  `{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"...","model":"gemini-4-hydrogen-low","input_tokens":12206,"cache_read_tokens":0,"output_tokens":127,"content":"...","tool_calls":[{"name":"run_command","args":{...}}]}`
- **Tool result (normal or non-zero command exit):**
  `{"step_index":4,"source":"MODEL","type":"GENERIC","status":"DONE","exit_code":7,"created_at":"...","content":"Created At: ...\nCompleted At: ...\nCommand exited with code 7.\n\nCommand output:\n..."}`
  *(Note: non-zero shell commands still have `"status":"DONE"`; failure is indicated by `"exit_code": <n != 0>`.)*
- **Tool error / hook denial (recoverable within turn):**
  `{"step_index":2,"source":"MODEL","type":"GENERIC","status":"ERROR","error":"tool call denied by pre-tool hook: ...","created_at":"...","content":"..."}`
- **Subagent/system wakeup message:**
  `{"step_index":8,"source":"SYSTEM","type":"SYSTEM_MESSAGE","status":"DONE","created_at":"...","content":"..."}`
- **Fatal session error:**
  `{"step_index":1,"source":"SYSTEM_SDK","type":"ERROR_MESSAGE","status":"DONE","error":"...","created_at":"..."}`

### 3.2 Session-error vs tool-error boundary
- **Session rejection trigger:** `rc != 0`, `result.status != "SUCCESS"`, or any transcript record with `type == "ERROR_MESSAGE"`.
- **Non-trigger:** `type == "GENERIC"` with `status == "ERROR"` or non-zero `exit_code` is a recoverable tool-call failure (e.g. missing file or denied tool) and MUST NOT invalidate a session that finishes with `status == "SUCCESS"`.

### 3.3 Subagent token & model-guard accounting
- Top-level `result.usage` **excludes tokens consumed by spawned subagents**.
- Each spawned subagent writes its own `brain/<sub_conversation_id>/.system_generated/logs/transcript_full.jsonl` inside the session's isolated `HOME`.
- Therefore, `charness2go` MUST glob `$HOME/.gemini/antigravity-cli/brain/*/.system_generated/logs/transcript_full.jsonl` after every session to:
  1. Sum `input_tokens`, `output_tokens`, and `cache_read_tokens` across root + all child conversations (`thinking_tokens` comes from `result.usage` plus any per-step fields).
  2. Verify every `PLANNER_RESPONSE.model` across root and child transcripts matches the requested model (unless a custom subagent explicitly sets an allowed tier).

---

## 4. Workspace Customizations (`AGY_SURFACE` Installed Layout)

| Surface role | Installed workspace path | Verified behavior |
|---|---|---|
| Always-on rules (`c1,c3,c4,c6`) | `GEMINI.md` | Auto-loaded unconditionally up to **24,000 bytes** (truncated on line boundaries above 24,000 bytes; shares 20,000-token rules budget). Editable tree cap is `22,000` bytes; `Materialise` hard-fails if composed `GEMINI.md` > `24,000` bytes. |
| Skills (`c6`) | `.agents/skills/<name>/SKILL.md` | Progressive disclosure (name + description injected; body read on demand). Frontmatter requires `name: <name>` and non-empty `description`. |
| Subagents (`c5`) | `.agents/agents/<name>.md` | Discovered dynamically by `invoke_subagent` (`agy agents` CLI does not list workspace agents in non-TUI mode). Frontmatter schema below. |
| Scripts (`c7`) | `scripts/<snake>.py` | Executed via `run_command`. |
| Lifecycle hooks (`c8`) | `.agents/hooks.json` | Executed synchronously with `cwd = <ws>/.agents`. |

### Verified subagent `.agents/agents/<name>.md` format
```markdown
---
name: helper-name
description: "When and why the parent agent should invoke this subagent."
tools:
  - view_file
  - list_dir
  - grep_search
  - find_by_name
  - write_to_file
  - replace_file_content
  - multi_replace_file_content
  - run_command
subagent: true
mainAgent: false
---

System prompt body for the subagent...
```
- Built-in agent names reserved (must be rejected by validator): `self`, `research`, `browser`, `image-generator`, `firestore-rules-author`.
- Documented tool aliases (`read_file`, `edit_file`, `write_file`, `manage_task`, `search_web`) and `init.tools` canonical names are both accepted by `agy`.

---

## 5. Tool Fence & `--sandbox` Semantics

### 5.1 Global `PreToolUse` tool fence
- Installed by `charness2go` at `$HOME/.gemini/config/hooks.json` under reserved hook name `"harness2-tool-fence"`.
- Verified `PreToolUse` stdin payload (camelCase protojson):
  ```json
  {
    "conversationId": "...",
    "rootConversationId": "...",
    "cwd": "/path/to/ws",
    "hookEventName": "PreToolUse",
    "modelName": "gemini-4-hydrogen-low",
    "stepIdx": 2,
    "toolCall": {
      "id": "call_...",
      "name": "search_web",
      "args": { "query": "probe" }
    },
    "transcriptPath": "...",
    "workspacePaths": ["/path/to/ws"]
  }
  ```
- Returning `{"decision":"deny","reason":"..."}` on stdout with exit code `0` hard-blocks the tool call even under `--dangerously-skip-permissions`.
- When `--agy-sandbox` is active, the `PreToolUse` fence also matches `run_command` and either denies `BypassSandbox: true` or rewrites it via `{"decision":"allow","overwrite":{"BypassSandbox":false}}`.
- **Post-hoc audit:** Because user/global `PreToolUse` hooks fail open on hook script crash/malformed JSON, `charness2go` audits all `brain/*/transcript_full.jsonl` files after each rollout: any `PLANNER_RESPONSE.tool_calls` entry matching a denied tool whose subsequent `GENERIC` step has `status == "DONE"` (rather than `status == "ERROR"` with `"tool call denied by pre-tool hook"`) invalidates the rollout.

### 5.2 Empirical `--sandbox` restrictions
- Uses Linux mount namespaces (no Docker daemon required; ~0s startup overhead).
- **Writes:** Allowed inside workspace `cwd`, `/tmp`, and `$HOME/.gemini/antigravity-cli/brain/`; blocked elsewhere (e.g. `/var/tmp` returns `Read-only file system`).
- **Reads:** Host filesystem remains readable.
- **Network:** Outbound network is **not** blocked when combined with `--dangerously-skip-permissions`.
- Consequently, benchmark ground-truth isolation MUST rely on stripping `leak_globs` before staging workspace files and denying web/browser tools via `harness2-tool-fence`, never on `--sandbox` alone.

---

## 6. Models & Quota Telemetry

- `agy models` returns `id\tDisplay Name` lines (`gemini-4-{neon,carbon,hydrogen}-{low,medium,high[,xhigh]}`, `gemini-helium-*`, `gemini-pro-orchestrator[-neon]`, `claude-{opus,sonnet}-5-5-{low,medium,high}`). Note that invalid-model errors list display names, while `--model` accepts the slug IDs.
- `agy usage --json` returns `command.data.groups[].buckets[]` with `id` (`gemini-weekly`, `gemini-5h`, `3p-weekly`, `3p-5h`), `remaining_fraction` (`float64` in `[0,1]`), and RFC3339 `reset_time`.
