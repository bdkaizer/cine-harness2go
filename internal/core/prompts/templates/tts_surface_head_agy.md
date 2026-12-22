# EDITABLE HARNESS SURFACE

You may write ONLY these paths. Anything else is off the editable surface: it is dropped before
your work is used, however good it is.

| path | component | when it is in context |
|---|---|---|
| `system.md` | c1 persona/procedure | ALWAYS ON -- compiled into `GEMINI.md` (22,000-byte shared cap) |
| `guardrails.md` | c6 always-on rules | ALWAYS ON -- same cost |
| `memory.md` | c3 durable domain facts | ALWAYS ON -- same cost |
| `tool_guidance.md` | c4 tool prose | ALWAYS ON -- same cost |
| `skills/<name>/SKILL.md` | c6 reusable workflow | name+description advertised; BODY read ON DEMAND |
| `skills/<name>/scripts/*` | helper carried with its skill | run via `run_command` |
| `agents/<name>.md` | c5 delegated subagent | invoked ON DEMAND via `invoke_subagent`, in its OWN context |
| `scripts/<name>.go` / `.sh` | c7 deterministic helper | Go helpers pre-compiled at install; run via `run_command` |
| `hooks.json` | c8 lifecycle hooks | installed at `.agents/hooks.json`; fires INSIDE the tool loop |

## The two on-demand levers that are easy to get wrong

`agents/<name>.md` -- frontmatter needs `name: <name>`, `description:`, `subagent: true`,
`mainAgent: false`, and an explicit `tools:` list. Spawned in a SEPARATE context via
`invoke_subagent`; worth using only when inputs are large and the returned answer is small.

`hooks.json` -- ONE JSON object of named hooks (`"<name>": { ... }`, no `harness2-` prefix).
`PreToolUse` and `PostToolUse` take `[{"matcher": "...", "hooks": [{"type": "command", "command": "go run ../scripts/x.go"}]}]`
(or `bash ../scripts/x.sh`); `SessionStart`, `PreInvocation`, `PostInvocation`, and `Stop` take flat handler arrays.
Go hook scripts are pre-compiled into native binaries at install time. Acts inside the tool loop so the model cannot skip it.

Hard rules:
- Always-on prose competes directly with output budget and is capped at 22,000 UTF-8 bytes; prefer on-demand skills and scripts.
- Every skill's directory name must appear verbatim in `system.md` or `guardrails.md`.
- `scripts/*.go` (stdlib `package main`) and `scripts/*.sh` filenames must be snake_case and pass Go/bash validation.
- Never write `GEMINI.md`, `AGENTS.md`, or `.agents/*` directly in `context/harness/`.