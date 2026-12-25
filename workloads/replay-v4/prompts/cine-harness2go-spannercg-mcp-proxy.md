Wire a warm SpannerCG MCP server into `cine-harness2go`'s `agy` rollout substrate with auto-seeded `repoId`, `maxFiles` clamping, and a `9.4 KB` UTF-8/code-fence-aware response trimmer (`github.com/bdkaizer/cine-harness2go`).

### Requirements

1. **MCP Injection, Seeding & Stdio Proxy (`internal/substrate/agy/mcp.go`):**
   - Export `const DefaultSpannerCGMaxResponseChars = 9400`.
   - Export `type SpannerCGOptions struct` with fields: `Enabled bool`, `Backend string` (`"omni"` default or `"cloud"`), `Endpoint string` (default `"127.0.0.1:15000"` when `"omni"`), `Bin string`, `MaxFiles int` (default `2`), `ProxyBin string`.
   - Define JSON config structs (`agyMCPConfig` with `MCPServers map[string]agyMCPServer`, `agyMCPServer` with `Command`, `Args`, `Disabled`, `Env`, `Tools map[string]agyMCPToolCfg` where `agyMCPToolCfg` has `Eager bool`).
   - Export `ResolveSpannerCGBin(explicit string) (string, error)` locating `spannercg` without network `npx` lookups.
   - Export `InstallSpannerCGMCP(isolatedHome string, cfg SpannerCGOptions) error`:
     - No-op (writes nothing) when `!cfg.Enabled`.
     - Writes `<isolatedHome>/.gemini/config/mcp_config.json` with `mcpServers["spannercg"]`: when `ProxyBin != ""` launches `ProxyBin _mcp-spannercg ...`, otherwise launches `<bin> serve --mcp --no-watch`; sets `Disabled: false`, `Env` with `SPANNERCG_SPANNER_BACKEND`, `SPANNERCG_SPANNER_ENDPOINT` (for omni), and `PATH` containing `filepath.Dir(bin)`, and `Tools["spannercg_explore"].Eager = true`.
   - Export `SeedWorkspaceSpannerCG(wsDir string, cfg SpannerCGOptions) error`:
     - No-op when `!cfg.Enabled`.
     - Reads `go.mod` in `wsDir` to infer `repoId` (e.g., `module github.com/bdkaizer/cine-fx` → `"bdkaizer/cine-fx"`), writes `spannercg.json` with `"repoId"` (if not already present), and appends `spannercg.json` to `.git/info/exclude` so `git diff` stays clean.
   - Export `ClampSpannerCGExploreRequest(line []byte, maxFiles int) []byte`:
     - Inspects JSON-RPC 2.0 `tools/call` lines where `params.name == "spannercg_explore"`: sets `arguments.maxFiles = maxFiles` when omitted or `> maxFiles`, preserves smaller positive values, and passes other tools/non-JSON lines through untouched.
   - Export `TrimSpannerCGResponse(line []byte, maxChars int) []byte`:
     - Inspects JSON-RPC 2.0 `result.content[*].text` payloads: strips SpannerCG's boilerplate line (`> The code below is the **verbatim source** ...`), and if `len(text) > maxChars`, trims safely at UTF-8/line boundaries, closes any unclosed markdown triple-backtick code fence (`strings.Count(out, "```") % 2 == 0`), appends a concise footer containing `"trimmed to fit 10 KB inline cap"`, and guarantees `len(out) <= maxChars`.
   - Export `RunSpannerCGMCPProxy(maxFiles int, spannercgBin string, stdin io.Reader, stdout, stderr io.Writer) int`: stdio JSON-RPC proxy spawning `spannercg serve --mcp --no-watch`, applying `ClampSpannerCGExploreRequest` on stdin lines and `TrimSpannerCGResponse(..., DefaultSpannerCGMaxResponseChars)` on stdout lines.

2. **Config, Rollout & CLI Wiring (`internal/config/{config.go,file.go}`, `internal/substrate/agy/agy.go`, `cmd/charness2go/{main.go,cmd_config.go,cmd_pipeline.go}`, `charness.json`, `harnesses/cine-base/tool_guidance.md`):**
   - Add `SpannerCGConfig` (`enabled`, `backend`, `endpoint`, `bin`, `max_files`) to `runtime.spannercg` in `internal/config/file.go` (and schema/validation), `SpannerCG *bool` override on `SuiteConfig`, and corresponding runtime fields in `internal/config/config.go` (`Enabled` defaults to `false` to prevent replay leakage).
   - Wire `InstallSpannerCGMCP` and `SeedWorkspaceSpannerCG` into `agy` rollouts (`agy.go`).
   - Add hidden `_mcp-spannercg` subcommand and `--spannercg` opt-in flag across `cmd/charness2go/{main.go,cmd_pipeline.go,cmd_config.go}`, add default disabled `spannercg` stanza to `charness.json`, and add a 1-line SpannerCG note in `harnesses/cine-base/tool_guidance.md`.

### Constraints
- Pure Go stdlib only (`go.mod` must remain zero external dependencies).
- Write thorough `-race` tests in `internal/substrate/agy/mcp_test.go` covering disabled no-op, warm stdio config writing, `go.mod` `repoId` seeding + `.git/info/exclude`, `ClampSpannerCGExploreRequest`, and `TrimSpannerCGResponse` fence balancing & cap enforcement.
