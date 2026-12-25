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

## 2. Subprocess, Archive & Git State Invariants

Trace repository, filesystem, and subprocess state across every transition and partial failure:

1. **Capture branch-derived metadata before switching refs:** Resolve commit subjects (`git log -1 --format=%s HEAD`), SHAs, or branch metadata *before* checking out `main` or another ref.
2. **Reject degenerate PR refs before mutating or deleting inputs:** When PR merge mode is enabled and the resolved target branch is `"main"`, return an error before pushing or modifying inputs.
3. **Prune stale local branches after squash-merge:** After squash-merging a PR and fast-forwarding local `main` (`git fetch --prune origin`, `git checkout main`, `git merge --ff-only origin/main`), delete the local merged branch (`git branch -D <branch>` when `branch != "main"`, ignoring error if already removed).
4. **Parse external CLI stdout defensively:** When capturing a URL from an external CLI (such as `gh pr create`), scan trimmed non-empty lines from the end for an `http://` or `https://` URL (falling back to the last non-empty line). Never allow multi-line stdout to reach downstream commands or single-line TSV logs.
5. **Preserve partial-success diagnostics and keep inputs on failure:** If an early remote step succeeds (e.g., push or PR create) and a subsequent step fails (e.g., squash-merge fails), record partial state and audit logs as required before returning the wrapped error, and **never delete or consume input files before all required push/merge steps succeed**.
6. **Gate downstream batch stages atomically:** Trigger post-batch stages (such as workspace packing) **if and only if** the flag is set, not `--dry-run`, at least one item completed the prerequisite stage, and every item succeeded with `err == nil`.
7. **Normalize paths before setting `cmd.Dir`:** Whenever a subprocess runs with `cmd.Dir` set to a repo or subdirectory, resolve every path-valued flag (e.g., `--module-root`, `--output`), path-valued env var (e.g., `GOWORK`), and relative executable path containing a path separator (`strings.ContainsRune(bin, filepath.Separator)`) via `filepath.Abs` (or pass `.` when `cmd.Dir` is already the target root). Otherwise relative path arguments double after `chdir(cmd.Dir)` and fail with ENOENT.
8. **Resolve fallback Go tool binaries safely:** When falling back across explicit path -> `PATH` -> `$GOPATH/bin/<tool>` -> `~/go/bin/<tool>`, split `GOPATH` with `filepath.SplitList` (never `filepath.Join(gopath, ...)`, which breaks multi-entry `GOPATH`) and require a non-directory file with executable permission (`!info.IsDir() && info.Mode()&0o111 != 0`) so non-executable files cannot shadow valid fallbacks.
9. **Enforce atomic staging & size guards across multi-archive writes:** Trim optional output paths (`strings.TrimSpace`) once before use and reject identical primary/secondary destination paths (`filepath.Abs` + `filepath.Clean`). Stage every archive into a temp file inside its own destination directory (same filesystem for atomic `os.Rename`) with `defer` cleanup on error. Validate secondary-archive preconditions (e.g., required inputs exist; tool binary resolves when no generator hook is injected) and verify size limits on **all** staged temp archives *before* committing `os.Rename` over any destination path — so any failure leaves pre-existing destination files intact and leaves zero stray temp files. On oversize failure, wrap the size-limit sentinel error with `filepath.Base(dest)`, actual and limit byte sizes, and largest-entry diagnostics when required.
10. **Synchronize GoDoc comments:** Update package-level and exported GoDoc comments when adding lifecycle stages, options, result fields, or CLI flags.

## 3. Verification & Test Coverage Matrix

Before finishing, confirm tests cover:
- **Entrypoint wrapper coverage:** Include at least one direct test exercising the thin `run(args)` wrapper when split from `runWithDeps` so `run` is not left at `0.0%` coverage.
- **Default subprocess path, binary lookup & relative-path safety:** Whenever an options struct provides an injectable hook alongside a default CLI implementation—or when testing a non-fatal warning fallback on a secondary subcommand failure—exercise the `hook == nil` production path directly inside the owning package using a temporary executable shim in `t.TempDir()` (for forwarding shims, resolve the real binary with `exec.LookPath` first, intercept only the target subcommand, and prepend the shim dir to `PATH` via `t.Setenv("PATH", ...)` without `t.Parallel()`). Assert specific error/warning substrings (never generic `"[warn]"` or bare `err != nil`), cover every binary-lookup fallback (`explicit`, `PATH`, multi-entry `$GOPATH/bin`, `~/go/bin`, non-executable skipped, missing), and test a relative-path `cmd.Dir` invocation (relative repo/env/binary paths) so `t.TempDir()` absolute paths cannot hide path-doubling bugs.
- **Atomic archive guards & real-tool extraction:** Verify archive size guards preserve pre-existing destination files and leave zero stray temp files on both primary and secondary archive failures (asserting the size-limit sentinel, archive basename, byte sizes, and entry diagnostics), and verify compressed archives (e.g., `.tar.xz`) extract cleanly with real `tar -xf` and valid manifest content.
- **Flag validation & negative-guard assertions:** Assert expected error substrings (not merely `err != nil`) so unrelated parse errors cannot mask missing validation, and pair every conditional workflow path with its negative guards (opt-out flags, missing refs/preconditions, already-matched no-op state, and dirty-tree preservation).
- **Boundary & multi-item scenarios:** Incompatible flags, dry-run with workflow flags (0 side effects), metadata precedence, sequential branch reuse after squash-merge, partial batch failure suppressing downstream stages, empty inbox, and env/flag overrides (including both env fallback and explicit CLI override for every env-backed flag, plus delimiter/whitespace-only CSV env values like `" , "` alongside `""`).
