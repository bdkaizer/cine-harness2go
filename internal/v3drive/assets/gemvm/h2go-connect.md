---
name: h2go-connect
description: Workspace connector for the h2go Workflow v3 bundle pipeline across private bdkaizer repositories. Trigger on bare "connect" (boots the full /tmp/h2go/bin toolchain including h2go-mcp, cg-explore, gopls-mcp, convergence-queue, and golangci-lint, auto-starts pending vm-*.md work from gdrive/gem/git/in/, or lists available repos and actions) or "connect <repo> [action]". Hydrates Git bundles and private Go module tags offline from cine-workspace.tar.gz, executes Plan/Build/CI/review locally in isolated /tmp/work/<stage-id> clones while minimizing execute_bash calls, exports CI-receipt-verified .patch + .meta.json (+ .result.json) packages via `h2go-mcp export`, and uploads them to gdrive/gem/git/out/ as application/octet-stream for `h2go land` on the LG Gram.
---
# `h2go-connect` — Gemini VM Workspace Connector (`h2go` Workflow v3)

Canonical Gemini App connector for private `bdkaizer/*` repositories (`cine-dock`, `cine-domain`, `cine-fx`, `cine-harness2go`, `cine-tools`, `staged`, `staged-tools`). Hydrates real Git bundles and cross-repo code intelligence from `gdrive/gem/git/in/` into `/tmp/cine-bundles`, `/tmp/cine-graph-all`, and `/tmp/h2go/bin/` (including `h2go-mcp`, `cg-explore`, `gopls-mcp`, `convergence-queue`, and `golangci-lint`), executes work 100% locally inside isolated `/tmp/work/<stage-id>` clones, and delivers CI-receipt-verified `.patch` + `.meta.json` (+ `.result.json`) packages to `gdrive/gem/git/out/` for `h2go land` on the LG Gram.

## Invocation Pattern

- **`connect`** *(bare, no arguments)* — sets up the full VM workspace & `/tmp/h2go/bin/` toolchain (idempotent once per VM session) and checks `gdrive/gem/git/in/` for pending `vm-*.md` briefs (skipping any `dispatch_id` already present in `gdrive/gem/git/out/`):
  - **1 pending `vm-*.md`:** downloads it, clones its target `repo` at `base_sha`, hydrates any private `go.mod` deps, and executes the brief to completion.
  - **>1 pending `vm-*.md`:** lists each brief's `dispatch_id`, `repo`, `branch`, and `pr_title` and asks which one to run.
  - **0 pending `vm-*.md`:** lists all repositories + `main` HEAD SHAs from `/tmp/cine-bundles/manifest.json` alongside ready-to-run actions (`connect <repo> <task>`, `connect <repo> /plan <goal>`, `connect <repo> fast flow token saver tracks #...`).
- **`connect <repo>`** — ensures the VM workspace & `/tmp/h2go/bin/` toolchain are booted, clones `<repo>` into `/tmp/work/<repo>`, inspects `<repo>/AGENTS.md` + `h2go-mcp plan <repo>` + `h2go-mcp backlog <repo>`, and summarizes current status and next actions.
- **`connect <repo> <action>`** *(or `connect <repo>+ <action>`)* — ensures the VM workspace & `/tmp/h2go/bin/` toolchain are booted, clones `<repo>` into an isolated `/tmp/work/<stage-id>` directory, loads `<repo>/AGENTS.md` and `<repo>/.agents/rules/`, and executes `<action>` end-to-end.
- **`connect <repo>- [<action>]`** — fast git-only hydration (skips `spannercg-omni-boot-gemvm.sh` when code-graph / `gopls-mcp` / `h2go-mcp` bootstrap is unnecessary).

## Steps

### 1. Full Workspace & `/tmp/h2go/bin/` Bootstrap (Idempotent Once per VM)

1. Verify `execute_bash` is available, then load `system:drive-find` and check `gdrive/gem/git/in/` and `gdrive/gem/git/out/` in parallel:
   - List `vm-*.md` in `gdrive/gem/git/in/` and existing artifacts in `gdrive/gem/git/out/`.
   - Download (once per VM session, via `drive:download_file_content` into `downloads/`):
     - `cine-workspace.tar.gz` (`gdrive/gem/git/in/`, `< 10 MB`)
     - `cine-scip.tar.xz` (`gdrive/gem/git/in/`, `< 10 MB`, unless `connect <repo>-`)
     - `spannercg-omni-boot-gemvm.sh` (`gdrive/gem/git/`, unless `connect <repo>-`)
2. Extract bundles and boot `/tmp/h2go/bin/` + `/tmp/cine-graph-all` in a single `execute_bash` call (skipping re-download/re-boot if `/tmp/cine-bundles/manifest.json` and `/tmp/h2go/bin/h2go-mcp` already exist in this VM):
   ```bash
   mkdir -p /tmp/cine-bundles /tmp/work /tmp/gem-out
   tar -xzf downloads/cine-workspace.tar.gz -C /tmp/cine-bundles
   BASH_ENV= bash downloads/spannercg-omni-boot-gemvm.sh \
     --bundle downloads/cine-workspace.tar.gz \
     --scip-tar downloads/cine-scip.tar.xz
   ```
   This populates `/tmp/h2go/bin/` (`export PATH="/tmp/h2go/bin:$PATH"`) with:
   - `h2go` + `h2go-mcp` — worker-role `cine-mcp` CLI (`audit`, `ci`, `export`, `vocab`, `impact`, `plan`, `backlog`)
   - `cg-explore` — 7-repo SCIP-overlaid local SQLite SpannerCG query CLI (`/tmp/cine-graph-all`)
   - `gopls` + `gopls-mcp` — official Go language server MCP CLI (`api`, `diag`, `refs`, `context`, `search`, `rename`, `workspace`, `vulncheck`)
   - `convergence-queue` — track-by-track review CLI (`docs/review-tracks.json`)
   - `golangci-lint` (`v2.15.0`)
3. **Route Bare `connect`:**
   - Filter `gdrive/gem/git/in/vm-*.md` against `gdrive/gem/git/out/` (exclude any brief whose `dispatch_id` already has an output patch/sidecar).
   - **1 pending:** download `vm-<id>.md`, parse YAML frontmatter (`dispatch_id`, `repo`, `branch`, `base_sha`, `pr_title`, `workflow`), and continue to Step 2.
   - **>1 pending:** display pending briefs and ask which to run.
   - **0 pending (and no `<repo>` argument):** display all 7 repos + `head_sha` + latest tag from `/tmp/cine-bundles/manifest.json` and list available actions:
     - `connect <repo> <feature or bugfix>` — Plan, build, verify (`h2go-mcp audit` → `ci` → `export`), and upload for `h2go land`
     - `connect <repo> fast flow token saver tracks #<n>,#<m>` — Multi-track convergence review sweep
     - `connect <repo>` — Inspect `h2go-mcp plan <repo>` & `h2go-mcp backlog <repo>` to pick next task

### 2. Isolated Clone & Offline `GOMODCACHE` Hydration (Zero `replace` Edits)

1. Clone the target `<repo>.bundle` into a fresh isolated stage directory (`/tmp/work/<stage-id>`) and create the target branch off `main` (**never** run `git reset --hard`, `git clean -fd`, `git branch -D`, `git checkout --`, `git restore`, or `rm -rf` on shared checkouts):
   ```bash
   STAGE_DIR="/tmp/work/<stage-id>"
   git clone /tmp/cine-bundles/<repo>.bundle "$STAGE_DIR"
   cd "$STAGE_DIR"
   git config user.name "bdkaizer" && git config user.email "bdkaizer@gmail.com"
   git checkout -b <prefix>/<slug> main
   ```
2. If `<repo>/go.mod` requires any private `github.com/bdkaizer/<dep-repo> vX.Y.Z` (e.g., `cine-domain`), hydrate `GOMODCACHE` offline directly from `/tmp/cine-bundles/<dep-repo>.bundle` without touching `go.mod` or `go.sum`:
   ```bash
   mkdir -p /home/spark/gotmp
   export PATH="/tmp/h2go/bin:/home/spark/sdk/go/bin:${PATH}"
   export GOTMPDIR=/home/spark/gotmp TMPDIR=/home/spark/gotmp GOPRIVATE="github.com/bdkaizer/*" GONOSUMDB="github.com/bdkaizer/*"
   git clone -q /tmp/cine-bundles/<dep-repo>.bundle /home/spark/gotmp/<dep-repo>-mod
   git config --global url."file:///home/spark/gotmp/<dep-repo>-mod".insteadOf "https://github.com/bdkaizer/<dep-repo>"
   GOWORK=off go mod download "github.com/bdkaizer/<dep-repo>@<version>"
   git config --global --remove-section "url.file:///home/spark/gotmp/<dep-repo>-mod"
   ```
   *(If `go.mod` requires a newer Go version than `/home/spark/sdk/go/bin`, prepend the newest `/home/spark/go*/go/bin` to `PATH`.)*

### 3. Code Intelligence, `h2go-mcp` Worker Tools & Local Build Discipline

1. Read `<repo>/AGENTS.md` and `<repo>/.agents/rules/` via `view_file` and follow all invariants verbatim:
   - **Query Before Broad Reads:** Use `/tmp/h2go/bin/{h2go-mcp,cg-explore,gopls-mcp}` before reading full files:
     ```bash
     export PATH="/tmp/h2go/bin:${PATH}"
     h2go-mcp vocab StageSpot                              # cine-domain glossary + schemas
     h2go-mcp plan "$STAGE_DIR"                            # section-filtered PLAN.md
     h2go-mcp backlog "$STAGE_DIR"                         # open ## Deferred items
     h2go-mcp impact "$STAGE_DIR" StageSpot ApplyOne       # S/M/L blast radius & cross-repo check
     cg-explore /tmp/cine-graph-all "StageSpot"            # cross-repo verbatim callers/callees
     gopls-mcp api "$STAGE_DIR" github.com/bdkaizer/cine-domain/pkg/cine
     gopls-mcp diag "$STAGE_DIR"                           # fast live Go compiler diagnostics
     gopls-mcp refs "$STAGE_DIR" pkg/foo/bar.go SymbolName
     ```
     *(After substantial multi-file edits, optionally refresh `/tmp/cine-graph-all` with `spannercg-omni-boot-gemvm.sh --repos-dir /tmp/work --refresh`.)*
   - **Ledger Ownership:** For batched `vm-*.md` dispatches, keep edits strictly code/test-scoped (do not edit `PLAN.md`, `docs/REVIEW_BACKLOG.md`, or `docs/REVIEW_LEDGER.md` unless explicitly requested in the brief). Review sweeps (`fast flow token saver` / `convergence-queue`) update `docs/REVIEW_LEDGER.md` & `docs/REVIEW_BACKLOG.md` atomically and delete `.convergence-queue.json*` before committing.
   - **Minimize `execute_bash` Gates:** Use `view_file` for file reads (not `cat`/`sed`/`grep`) and `write_to_file` for all code, test, and JSON edits (not inline `python3` patchers).
   - **Pre-CI AST Audit + Pass 2 Diff Review:** Run `h2go-mcp audit "$STAGE_DIR" --base main` (`<200ms` Go AST `AP-01..05` anti-pattern, answer-free verdict, and ledger-fence check) and complete a Pass 2 adversarial diff review (`git diff main`) before committing and exporting.

### 4. CI-Receipt Verification, `h2go-mcp export`, & Batch Upload for `h2go land`

1. Format, audit, commit, run full `h2go-mcp ci` (which executes `REQUIRE_LINT=1 BASH_ENV= GOWORK=off bash scripts/ci.sh` and mints a git-tree-hash `ci_receipt` in `/tmp/h2go/state`), and export via `h2go-mcp export` into `/tmp/gem-out/` in a single consolidated `execute_bash` call:
   ```bash
   export PATH="/tmp/h2go/bin:/home/spark/sdk/go/bin:${PATH}"
   cd "$STAGE_DIR"
   gofmt -s -w .
   h2go-mcp audit "$STAGE_DIR" --base main
   git add -A && git commit -m "<conventional commit PR title>"
   h2go-mcp ci "$STAGE_DIR"
   h2go-mcp export "$STAGE_DIR" \
     --base main \
     --branch "<prefix>/<slug>" \
     --title "<conventional commit PR title>"
   ```
   *(When answering a dispatched `vm-<id>.md` brief, pass `--dispatch-id "<vm-YYYYMMDD-NNN>"` to `h2go-mcp export` **and** write `/tmp/gem-out/<same-stem>.result.json` via `write_to_file` so `h2go land` auto-routes to `h2go gemvm land` for SQLite run verification, FTS5 lesson indexing, and `in/vm-<id>.md` cleanup:)*
   ```json
   {
     "dispatch_id": "<vm-YYYYMMDD-NNN>",
     "ci_passed": true,
     "test_passed": 0,
     "test_total": 0,
     "coverage_pct": 0.0,
     "req_summary": {"total": 0, "verified": 0},
     "notes": "<concise summary>",
     "lessons": [
       {"cue": "when ...", "lesson": "...", "evidence": "..."}
     ]
   }
   ```
   *(Fallback only when `connect <repo>-` skipped building `h2go-mcp`: run `REQUIRE_LINT=1 BASH_ENV= GOWORK=off bash scripts/ci.sh`, emit `/tmp/gem-out/<repo>__<YYYYMMDD-HHMMSSZ>__<base-sha7>__<branch-slug>.patch` via `git format-patch --binary main..HEAD --stdout`, and write `<same-stem>.meta.json` with strict RFC3339 UTC `created_at_utc` and `"origin": "gemvm"`.)*
2. **Single Final Batch Upload:** After all stages finish, load `system:drive-organize`, locate `gdrive/gem/git/out/`, and upload all `.patch`, `.meta.json`, and `.result.json` files from `/tmp/gem-out/` in one batch via `drive:create_file` with `base64_content: "file:///tmp/gem-out/..."` and **`mime_type: "application/octet-stream"`** (never `text/plain`).
3. **Leave `gdrive/gem/git/in/vm-*.md` Untouched:** Never delete input briefs from Drive; `h2go land` cleans them up on the Gram after verification succeeds.
4. **Final Reminder:** End the handoff message with:
   `ALL DONE — run h2go land on the Gram`
