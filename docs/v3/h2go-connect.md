---
name: h2go-connect
description: Workspace connector for the h2go Workflow v3 bundle pipeline across private bdkaizer repositories. Supports Case 1 (Gram-dispatched vm-*.md briefs run one at a time via bare "connect" or "connect brief <vm-id>") and Case 2 (interactive/ad-hoc sessions via "connect <repo> [goal]"), using idempotent spannercg-omni-boot-gemvm.sh + pure-Go h2go-vm start/export and uploading verified .patch/.meta.json/.result.json outputs to gdrive/gem/git/out/ as application/octet-stream for `h2go land` on the LG Gram.
---
# `h2go-connect` — Gemini VM Workspace Connector (`h2go` Workflow v3)

Canonical Gemini App connector for all 7 `bdkaizer/*` repositories (`cine-dock`, `cine-domain`, `cine-fx`, `cine-harness2go`, `cine-tools`, `staged`, `staged-tools`).

## 1. Boot & Start (Case 1 & Case 2)

1. Verify `execute_bash` is available, load `system:drive-find`, and in parallel list `gdrive/gem/git/in/` + `gdrive/gem/git/out/` and download (once per VM, into `downloads/`):
   - `cine-workspace.tar.gz` (`gdrive/gem/git/in/`, `<10 MB`)
   - `cine-scip.tar.xz` (`gdrive/gem/git/in/`, `<10 MB`)
   - `spannercg-omni-boot-gemvm.sh` (`gdrive/gem/git/`)
2. Boot `/tmp/h2go/bin/`, `/tmp/cine-graph-all`, and offline private `GOMODCACHE` (idempotent `<1s` once warm via `/tmp/h2go/.boot-stamp`):
   ```bash
   BASH_ENV= bash downloads/spannercg-omni-boot-gemvm.sh \
     --bundle downloads/cine-workspace.tar.gz \
     --scip-tar downloads/cine-scip.tar.xz
   ```
3. Route the session:
   - **Case 1 — Dispatched from Gram (`connect` or `connect brief <vm-id>`):**
     Run `/tmp/h2go/bin/h2go-vm status --in-names "<comma-separated in/ files>" --out-names "<comma-separated out/ files>"`:
     - **1 pending `vm-*.md`** (or explicit `connect brief <vm-id>`): download `vm-<id>.md` into `downloads/`, start the isolated clone, and execute the brief to completion:
       ```bash
       /tmp/h2go/bin/h2go-vm start --brief downloads/vm-<id>.md
       ```
     - **>1 pending `vm-*.md`:** list the pending briefs from `h2go-vm status` and ask which **one** to run next (strictly one at a time per VM tab; for simultaneous tabs, invoke `connect brief <vm-id>` per tab).
     - **0 pending `vm-*.md`:** display `h2go-vm status` (repos, SHAs, open deferred counts, active stages) and wait for direction.
   - **Case 2 — Interactive / Ad-hoc (`connect <repo> [goal]`):**
     Initialize the isolated stage clone (optional `--branch <prefix>/<slug>`) and work interactively:
     ```bash
     /tmp/h2go/bin/h2go-vm start --repo <repo>
     ```

## 2. Work & Query Discipline

- Read `<repo>/AGENTS.md` and `<repo>/.agents/rules/` via `view_file`; use `view_file` / `write_to_file` for all reads and edits (never `cat`/`sed` readers or inline `python3` patchers, and never run destructive `git reset --hard`, `git clean -fd`, or `git branch -D`).
- Query before broad reads using `/tmp/h2go/bin/` (`export PATH="/tmp/h2go/bin:$PATH"`):
  - `cg-explore /tmp/cine-graph-all "<1-3 symbols>"` — cross-repo callers/callees
  - `gopls-mcp <api|diag|refs|context|search> "$STAGE_DIR" ...` — compiler-exact Go MCP
  - `h2go-mcp <vocab|impact|plan|backlog|audit> "$STAGE_DIR" ...` — `cine-mcp` worker tools
  - `convergence-queue` — multi-track review sweeps (`docs/review-tracks.json`)
- **Ledger ownership:** Parallel/dispatched jobs stay strictly code/test-scoped (do not edit `PLAN.md`, `docs/REVIEW_BACKLOG.md`, or `docs/REVIEW_LEDGER.md` unless explicitly instructed in the brief). Review sweeps update `REVIEW_LEDGER.md` & `REVIEW_BACKLOG.md` atomically.

## 3. Single-Command Export & Upload

1. When work in `$STAGE_DIR` is complete (after a Pass 2 diff review), run **one** export command (`h2go-vm export`, alias `h2go-vm pack`), which cleans `.convergence-queue.json*`, formats touched `.go` files, auto-branches off `main` if needed, runs `AP-01..05` AST + taint audit, commits, runs `REQUIRE_LINT=1 bash scripts/ci.sh` + `ci_receipt`, and writes `.patch` + `.meta.json` + `.result.json` into `/tmp/gem-out/<stage-id>/`:
   ```bash
   # Case 1 (inherits repo, branch, base SHA, title, dispatch_id from stage state):
   /tmp/h2go/bin/h2go-vm export "$STAGE_DIR" --notes "<concise summary>"

   # Case 2 (interactive — supply branch + title at export time; repeatable --lesson "cue|lesson|evidence"):
   /tmp/h2go/bin/h2go-vm export "$STAGE_DIR" --branch <prefix>/<slug> --title "<pr-title>"
   ```
2. Load `system:drive-organize` and upload **only** the files printed by `h2go-vm export` (from `/tmp/gem-out/<stage-id>/`) in one batch to `gdrive/gem/git/out/` via `drive:create_file` with `base64_content: "file:///tmp/gem-out/..."` and **`mime_type: "application/octet-stream"`**.
3. Leave `gdrive/gem/git/in/vm-*.md` untouched (`h2go land` removes it on the Gram after verification).
4. End the handoff message with: `ALL DONE — run h2go land on the Gram`
