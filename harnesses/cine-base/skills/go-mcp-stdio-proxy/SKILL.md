---
name: go-mcp-stdio-proxy
description: Practitioner rules and verification matrix for Go MCP config injection, git-excluded workspace seeding, JSON-RPC 2.0 stdio proxies, UTF-8/code-fence-aware response trimmers, and config/schema/CLI wiring.
---
# Go MCP Config Injection, Workspace Seeding & JSON-RPC Stdio Proxy Guide

Use this skill whenever implementing or modifying Go MCP server config injection (`mcp_config.json`), git-excluded workspace config seeding, JSON-RPC 2.0 stdio proxies, UTF-8/markdown response trimmers, or their config/schema/CLI wiring.

## 1. Analytic Move — Reconcile Config, Schema, Wiring, and CLI Call Sites First

Before writing code, trace the complete data flow from config defaults to execution so no layer drifts out of sync:

1. **Config <-> Validator <-> Schema parity:** Reconcile the config struct, default constructor, runtime conversion, semantic validator, and JSON Schema as one unit. Every allowed enum, empty-value, and numeric minimum must match identically between the Go validator and JSON Schema, and backend-specific defaults must never leak into another backend mode.
2. **All wiring and CLI call sites:** Enumerate every constructor call and every orchestrator command that spawns subcommands so none drops new options or ignores explicit boolean opt-out flags (`--flag=false`).
3. **Workspace git-exclusion vs. diff harvest:** Confirm how downstream runners harvest git diffs (e.g., `git add -A` / `git diff --cached`) so seeded workspace config files are excluded via `.git/info/exclude` without polluting harvested patches or creating `.git/` directories in non-git workspaces.

## 2. Decision Rules — MCP Injection, Seeding, Filtering & Stdio Proxy

1. **Local binary resolution & non-destructive MCP config merge:**
   - Never invoke network package runners (`npx`) or remote lookups. Check `!st.IsDir() && st.Mode()&0o111 != 0` on every candidate so directories and non-executable files cannot shadow valid binaries.
   - Search order: explicit path (resolved via `filepath.Abs` when directly executable, or `exec.LookPath`) -> `exec.LookPath(<bin>)` -> `$HOME/.local/bin`, `$HOME/go/bin`, every non-empty entry in `filepath.SplitList(os.Getenv("GOPATH"))` + `/bin`, `/usr/local/bin`, `/usr/bin`.
   - When `!cfg.Enabled`, return `nil` immediately with zero filesystem writes.
   - When merging into an existing JSON config (e.g., `mcp_config.json`), decode the top-level document into `map[string]any` (handling empty/`null` cleanly) so unknown top-level keys and extra fields on unrelated server entries are preserved; **return wrapped errors** on non-`os.IsNotExist` read errors, malformed existing JSON, or a non-object, non-null `"mcpServers"` value (never silently overwrite corrupt config). Deduplicate `PATH` prepending via `filepath.SplitList` + `filepath.Clean`, and set backend-specific endpoint env vars **only** for the matching backend.
2. **Idempotent workspace seeding & `go.mod` module parsing:**
   - When `!cfg.Enabled`, return `nil` immediately with zero filesystem writes.
   - Never overwrite an existing seeded config file; treat a missing `go.mod` softly.
   - Parse the `module` directive using `strings.Fields` (handling both spaces and tabs after `module`), stripping inline `//` comments and surrounding quotes, and stripping a dot-containing host prefix when inferring repo IDs (`len(parts) >= 3 && strings.Contains(parts[0], ".")` -> `strings.Join(parts[1:], "/")`).
   - Before touching `<wsDir>/.git/info/exclude`, check `st, err := os.Stat(filepath.Join(wsDir, ".git"))` and return `nil` when `os.IsNotExist(err)` or `!st.IsDir()` (wrapping unexpected stat errors) so non-git workspaces never get a stray `.git/` directory and git-worktree `.git` files do not fail with `ENOTDIR`. Append the exclusion entry idempotently (skipping if `<name>` or `/<name>` is already present, and inserting a separating `\n` when existing content lacks a trailing newline).
3. **JSON-RPC 2.0 request clamping & UTF-8 / code-fence-aware response trimming:**
   - Pass non-JSON lines, non-matching JSON-RPC methods/tools, and already-compliant lines through **unchanged** (preserving trailing `\n` semantics).
   - Decode JSON-RPC objects with `dec.UseNumber()` so large integer JSON-RPC `id`s never lose precision through `float64`, and marshal rewritten JSON-RPC lines via `json.Encoder` with `enc.SetEscapeHTML(false)` so source operators (`<`, `>`, `&`) are not escaped into `\u003c`/`\u003e`/`\u0026`.
   - When clamping numeric tool arguments (e.g., `params.arguments.maxFiles`): accept positive `json.Number`/`float64` values `<= limit` unchanged; clamp omitted, `null`, `<= 0`, non-numeric, or `> limit` values to `limit` (allocating `params["arguments"]` if omitted or `nil`).
   - When trimming text responses (e.g., `result.content[*].text`):
     1. Strip any configured boilerplate header/lines **first**; if `len(out) <= maxChars` after stripping, return without trimming or adding a truncation footer.
     2. Reserve exact byte space for both the closing code fence (`"\n```"`) and the trim footer before slicing so `len(res) <= maxChars` holds unconditionally (handling `maxChars <= len(footer)` via UTF-8-safe truncation).
     3. Truncate on a valid UTF-8 rune start (`for cut > 0 && !utf8.RuneStart(s[cut]) { cut-- }`), snap back to the last `\n` when `idx > 0` to keep line boundaries intact, and append `"\n```"` whenever `strings.Count(prefix, "```")%2 != 0` so `strings.Count(out, "```")%2 == 0` always holds.
4. **Deadlock-free stdio JSON-RPC proxy:**
   - Read newline-delimited JSON-RPC frames with `bufio.NewReader(...).ReadBytes('\n')` on both `stdin` and `childOut` — **never** `bufio.Scanner`, which fails with `bufio.ErrTooLong` on payloads exceeding 64 KB.
   - **Never block `cmd.Wait()` or proxy return on an unbounded `wg.Wait()` of the `stdin`-forwarding goroutine:** if the child exits early while `stdin` stays open, `stdin.Read` will hang forever. Close `childIn` promptly once the `childOut` loop ends (commenting intentionally ignored close errors), close `childOut` (and terminate the child via `cmd.Process.Kill()` if `stdout.Write` fails so a blocked child writer cannot stall `cmd.Wait()`), run `cmd.Wait()`, join the `stdin` goroutine with a bounded timeout (`select` + `time.After`), and propagate `*exec.ExitError` exit codes via `errors.As`.
5. **CLI opt-out flag forwarding:**
   - In orchestrator commands forwarding config-backed boolean flags to subcommands, inspect `visited["<flag>"]` via `fs.Visit` and pass `fmt.Sprintf("--<flag>=%t", *flagPtr)` so an explicit `--<flag>=false` overrides a `true` value in config files or suite stanzas.

## 3. Verification Matrix (Cover in Pass 1)

Confirm `-race` tests cover every requirement and edge case (avoid external interpreters like `python3` in fake scripts and avoid nesting triple backticks inside Go raw string literals):
- **Disabled no-op:** Both MCP config injection and workspace seeding write zero files when `!cfg.Enabled`.
- **Binary resolution:** Cover `explicit` executable, `explicit` missing, `PATH`, `$HOME/.local/bin`, multi-entry `$GOPATH/bin`, skipping a non-executable candidate file, and total not-found error (omit `t.Parallel()` when using `t.Setenv`).
- **MCP config injection & merge:** Cover direct mode (default backend env vars, `PATH` containing `filepath.Dir(bin)`, preserving unknown top-level keys and extra fields on unrelated server entries), proxy mode (omitting incompatible backend defaults), and malformed JSON or non-object `"mcpServers"` returning an error without overwriting.
- **Workspace seeding:** Cover `go.mod` module inference (space and tab after `module`), idempotent second call (single `.git/info/exclude` line), non-git workspace (no stray `.git/` created) and git-worktree `.git` file, preserving pre-existing config file, and missing `go.mod` soft no-op.
- **Clamp & trim:** Table-driven tests covering omitted/`0`/negative/`> limit` clamped, smaller positive values (int and float) preserved, large integer JSON-RPC `id` preserved, other tools and non-JSON untouched; boilerplate stripping (both under-cap without footer and over-cap with footer), multi-byte UTF-8 boundary safety (`utf8.ValidString`), balanced code fences, required trim footer, `len(out) <= maxChars` (including tight caps), and non-JSON passthrough.
- **Stdio proxy & CLI dispatch:** Test the stdio proxy end-to-end covering request clamping, oversized fenced response trimming, missing binary / `cmd.Start()` failure, non-zero child exit code propagation, early child exit with an unclosed `io.Pipe` stdin returning promptly without hanging, and broken-`stdout` writer teardown killing a looping child promptly. Test CLI dispatch routing (`--help` -> `0`, invalid flag -> `2`, end-to-end clamping).
- **Config, schema, & wiring:** Test defaults / `FromEnv` / runtime conversion (backend-specific defaults cleared for other backends, schema minimum/enum parity), invalid enum and negative limit rejections, explicit `--flag=false` CLI override and subcommand forwarding, and an end-to-end enabled wiring test verifying both `mcp_config.json` and seeded workspace config are materialized.
