---
name: go-cli-git-workflow
description: Practitioner rules and verification matrix for Go CLI flag/env parity, git/gh subprocess workflows, post-merge repository state invariants, and PATH-shimmed subprocess tests.
---
# Go CLI & Git/Subprocess Workflow Practitioner Guide

Use this skill when adding or modifying CLI flags, external subprocess orchestration (`git`, `gh`), or multi-step repository pipelines (apply/push/merge/pack).

## 1. CLI Flag & Sibling Parity

Before writing CLI code, reconcile every new flag and environment variable against sibling commands in `cmd/*`:
- Match env var names, fallback paths, CSV trimming, and empty-string semantics: use `flag.FlagSet.Visit` to distinguish an explicitly passed `--flag ""` from an omitted flag, and for omitted-flag CSV env fallbacks parse trimmed non-empty tokens *before* checking emptiness (`if items := parseCSV(os.Getenv(...)); len(items) > 0`) rather than guarding with `strings.TrimSpace(raw) != ""`, so delimiter-only values like `" , "` do not parse to `nil` and activate an empty-slice sentinel.
- **Validate all incompatible and prerequisite flag combinations before scanning inputs or mutating state**, so invalid CLI invocations fail fast even when the input queue/inbox is empty.
- Separate `run(args []string) error` from an internal `runWithDeps(args []string, deps runDeps) error` seam (injecting `io.Writer` and external-command/network hooks) rather than mutating package-level globals, keeping tests race-safe.

## 2. Subprocess & Git State Invariants

Trace repository state across every ref transition and partial failure:

1. **Capture branch-derived metadata before switching refs:** Resolve commit subjects (`git log -1 --format=%s HEAD`), SHAs, or branch metadata *before* checking out `main` or another ref.
2. **Reject degenerate PR refs before mutating or deleting inputs:** When PR merge mode is enabled and the resolved target branch is `"main"`, return an error before pushing or modifying inputs.
3. **Prune stale local branches after squash-merge:** After squash-merging a PR and fast-forwarding local `main` (`git fetch --prune origin`, `git checkout main`, `git merge --ff-only origin/main`), delete the local merged branch (`git branch -D <branch>` when `branch != "main"`, ignoring error if already removed).
4. **Parse external CLI stdout defensively:** When capturing a URL from an external CLI (such as `gh pr create`), scan trimmed non-empty lines from the end for an `http://` or `https://` URL (falling back to the last non-empty line). Never allow multi-line stdout to reach downstream commands or single-line TSV logs.
5. **Preserve partial-success diagnostics and keep inputs on failure:** If an early remote step succeeds (e.g., push or PR create) and a subsequent step fails (e.g., squash-merge fails), record partial state and audit logs as required before returning the wrapped error, and **never delete or consume input files before all required push/merge steps succeed**.
6. **Gate downstream batch stages atomically:** Trigger post-batch stages (such as workspace packing) **if and only if** the flag is set, not `--dry-run`, at least one item completed the prerequisite stage, and every item succeeded with `err == nil`.
7. **Synchronize GoDoc comments:** Update package-level and exported GoDoc comments when adding lifecycle stages, options, result fields, or CLI flags.

## 3. Verification & Test Coverage Matrix

Before finishing, confirm tests cover:
- **Entrypoint wrapper coverage:** Include at least one direct test exercising the thin `run(args)` wrapper when split from `runWithDeps` so `run` is not left at `0.0%` coverage.
- **Default subprocess path & warning fallbacks:** Whenever an options struct provides an injectable hook alongside a default CLI implementation—or when testing a non-fatal warning fallback on a secondary subcommand failure—use a temporary forwarding executable shim in `t.TempDir()` (resolve the real binary with `exec.LookPath` first, intercept only the target subcommand, and prepend the shim dir to `PATH` via `t.Setenv("PATH", ...)` without `t.Parallel()`). Assert both the **specific warning substring** (never a generic prefix like `"[warn]"`) and preserved downstream parent side effects.
- **Flag validation & negative-guard assertions:** Assert expected error substrings (not merely `err != nil`) so unrelated parse errors cannot mask missing validation, and pair every conditional workflow path with its negative guards (opt-out flags, missing refs/preconditions, already-matched no-op state, and dirty-tree preservation).
- **Boundary & multi-item scenarios:** Incompatible flags, dry-run with workflow flags (0 side effects), metadata precedence, sequential branch reuse after squash-merge, partial batch failure suppressing downstream stages, empty inbox, and env/flag overrides (including delimiter/whitespace-only CSV env values like `" , "` alongside `""` when an empty slice triggers a distinct behavior such as discovery).
