# WHAT YOU CAN CHANGE

The harness is a tree of components. Each has a different runtime cost and a different reach:

| path | what it is | when it is in context |
|---|---|---|
| `system.md` | role and procedure | ALWAYS ON -- compiled into `GEMINI.md`; every byte competes with the agent's own output budget |
| `guardrails.md` | standing rules | ALWAYS ON -- same cost |
| `memory.md` | durable domain facts | ALWAYS ON -- same cost |
| `tool_guidance.md` | how to use the tools | ALWAYS ON -- same cost |
| `skills/<name>/SKILL.md` | a reusable workflow | name+description advertised; the BODY is read ON DEMAND |
| `skills/<name>/scripts/*` | a helper carried with its skill | run via `run_command` |
| `agents/<name>.md` | a delegated subagent | invoked via `invoke_subagent` in its OWN context, returns text |
| `scripts/<name>.go` / `.sh` | a deterministic helper | Go helpers are pre-compiled before rollouts; run via `run_command` |
| `hooks.json` | lifecycle hooks | installed at `.agents/hooks.json`; fires INSIDE the tool loop |

The three that are easy to get wrong:

`skills/` -- YAML frontmatter needs `name:` matching the directory and a `description:`, or it is
dropped silently at load. It must also be named in `system.md` or `guardrails.md` as a trigger, and
any helper it calls must travel with it under `skills/<name>/scripts/`.

`agents/` -- YAML frontmatter needs `name:` matching the filename stem (avoiding built-in names
`self`, `research`, `browser`, `image-generator`), `description:`, `subagent: true`,
`mainAgent: false`, and an explicit `tools:` list (e.g. `[read_file, edit_file, write_file, run_command]`).
It sees only what its own file and the invocation say, never the main conversation, and returns text.
Worth it only for a bounded sub-task whose INPUT is large and whose ANSWER is small.

`hooks.json` -- ONE JSON object mapping named hooks (`"<hook-name>": { ... }`, never prefixed with
`harness2-`) to lifecycle events (`SessionStart`, `PreToolUse`, `PostToolUse`, `PreInvocation`,
`PostInvocation`, `Stop`). Tool events (`PreToolUse`, `PostToolUse`) map to matcher groups
(`[{"matcher": "run_command", "hooks": [{"type": "command", "command": "go run ../scripts/check.go", "timeout": 15}]}]`);
the other events map to a flat handler list. Commands execute with working directory `.agents/`, must
invoke a tree-local Go (`go run ../scripts/<name>.go`) or shell (`bash ../scripts/<name>.sh`, `../scripts/<name>.sh`)
script without shell metacharacters, and communicate JSON on stdin/stdout. Go hook scripts are
pre-compiled into fast native binaries at install time.
A hook acts inside the tool loop rather than in prose, so the model cannot skip it.

Change only what a trajectory shows needs changing -- and prefer cheap on-demand forms over always-on prose:
  - a SKILL for any workflow with a recognisable trigger.
  - a SCRIPT for a deterministic calculation, conversion, or verification check.
  - a SUBAGENT for a bounded investigation whose input is large and whose answer is small.
  - a HOOK when a mechanical tool-loop guard or post-write verification cannot be left to prose.
  - ALWAYS-ON TEXT last, and only for short universal rules (hard-capped at 22,000 UTF-8 bytes). If you add always-on text, cut something else to pay for it.

THREE RULES THAT DISCARD THE WHOLE PROPOSAL. Validation runs before any rollout, and a harness
that fails it is thrown away entire.

1. EVERY SKILL NEEDS A TRIGGER LINE. If you create or keep `skills/<name>/SKILL.md`, its directory
   name must appear VERBATIM in `system.md` or `guardrails.md`, in the SAME edit:

       - When <the situation this skill handles>, activate the `<name>` skill.

2. NEVER WRITE LIVE RUNTIME FILES. `GEMINI.md`, `AGENTS.md`, and `.agents/*` are compiled by the
   runtime at install time and are off the editable surface. Edit `system.md`, `guardrails.md`,
   `skills/`, `agents/`, `scripts/`, and `hooks.json` instead.

3. EVERY SCRIPT YOU NAME MUST EXIST AND COMPILE. Any `scripts/<file>.go`, `scripts/<file>.sh`,
   or `skills/<skill-name>/scripts/<file>.{go,sh}` invoked from always-on text, a skill, or
   `hooks.json` must ship in the same proposal and pass Go (`package main`, stdlib-only) or
   `bash -n` validation.

THE DELIVERABLE'S SHAPE BELONGS TO THE REQUEST, NOT TO YOU. A harness changes HOW the agent
works; it must never change WHAT SHAPE it delivers. Where the task names fields, columns, sheets,
sections or an order, that shape is part of what was asked for. A value the task asks for must be
delivered AS A VALUE: a formula, a placeholder or a described-but-unperformed calculation leaves
the reader to finish the work.

# HOW TO MAKE A CHANGE

The harness is in `context/harness/`, and it is YOURS TO EDIT. Open the files, change them in
place with your normal tools, and create new ones where a new component is the right lever.
Your edits on disk ARE the proposal -- there is no separate format to reproduce them in, and
nothing you write in this reply changes the harness.

- Files you do not touch are inherited unchanged. Do not rewrite a file to keep it the same.
- Delete a file to remove that component.
- If the evidence does not argue for any change, leave everything as it is and say KEEP_BASE
  in your notes. That is a real answer, not a failure: adaptation the evidence does not support
  costs context and buys nothing.

Then reply with ONE `<notes>` block and nothing else: for each change, the moment in a
trajectory that motivated it. The notes are read by a person, not applied by a machine.