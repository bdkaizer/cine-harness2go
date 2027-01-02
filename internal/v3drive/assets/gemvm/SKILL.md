---
name: h2go-connect
description: Trigger immediately whenever the user types `connect`, `connect+`, `connect brief <id>`, or `connect <repo> [goal]`. Connects a Gemini/AGY workspace session to Git repository bundles in Google Drive under gdrive/gem/git/, boots h2go-vm from h2go-linux-amd64.xz, runs local Go development and test workflows, and uploads reviewed patch files to gdrive/gem/git/out/.
---
# `h2go-connect` — Workspace Connector (`h2go` Workflow v3)

Workspace connector for all 9 repositories: the 7 `cine`-family repos (`cine-dock`, `cine-domain`, `cine-fx`, `cine-harness2go`, `cine-tools`, `staged`, `staged-tools`) and the 2 GoForge forks (`goplus-cmplt`, `gosmt-cmplt`).

## 1. Setup & Routing

Check that bash execution is available, then list `gdrive/gem/git/in/` (`<in-csv>`) and `gdrive/gem/git/out/` (`<out-csv>`). Always include `h2go-linux-amd64.xz` in the parallel `gdrive/gem/git/in/` download batch; boot unpacks it directly into `/tmp/h2go/bin/h2go` and runs `h2go vm boot`.

### Mode A — `connect+` (Warm-Standby All-Repos Interactive Session)
Use when the user types `connect+`:
1. Download all 5 rolling artifacts from `gdrive/gem/git/in/` into `downloads/` in one parallel batch:
   - `h2go-linux-amd64.xz`, `cine-workspace.tar.gz`, `cine-scip.tar.xz`, `goforge-workspace.tar.gz`, `goforge-scip.tar.xz`
2. Unpack `h2go` and run `h2go vm boot` (hydrates all 9 repos into `/tmp/cine-gemvm-repos/`, builds unified `/tmp/cine-graph-all` SQLite SpannerCG index, installs `/tmp/h2go/bin/{h2go-vm,cg-explore,gopls-mcp,convergence-queue,golangci-lint,gopls}`, auto-provisions pinned Z3 `4.16.0`), then print the workspace status card:
   ```bash
   mkdir -p /tmp/h2go/bin && xz -dc downloads/h2go-linux-amd64.xz > /tmp/h2go/bin/.h2go.tmp && chmod +x /tmp/h2go/bin/.h2go.tmp && mv -f /tmp/h2go/bin/.h2go.tmp /tmp/h2go/bin/h2go && \
   /tmp/h2go/bin/h2go vm boot \
     --bundle downloads/cine-workspace.tar.gz \
     --bundle downloads/goforge-workspace.tar.gz \
     --scip-tar downloads/cine-scip.tar.xz \
     --scip-tar downloads/goforge-scip.tar.xz && \
   /tmp/h2go/bin/h2go-vm status --in-names "<in-csv>" --out-names "<out-csv>"
   ```
3. **Stop and wait for the user's instructions.** Do **not** auto-start a pending brief or edit any repo yet.
4. Once the user gives tasks:
   - Answer read-only questions directly from `/tmp/cine-gemvm-repos/`, `/tmp/cine-graph-all` (`cg-explore`), `gopls-mcp`, and `h2go-vm`.
   - Before editing any repo `<repo>`, lazily create an isolated stage via `/tmp/h2go/bin/h2go-vm start --repo <repo>` (one stage per edited repo; never edit `/tmp/cine-gemvm-repos/` directly).
   - Keep iterating in chat and **wait until the user explicitly asks to export/upload for `h2go land`** before running Section 3/4 export & upload.

### Mode B — `connect` / `connect brief <id>` / `connect <repo> [goal]` (Targeted Session)
1. For `connect` or `connect brief <id>`, inspect pending `vm-*.md` briefs in `gdrive/gem/git/in/` (excluding any already present in `gdrive/gem/git/out/`). If multiple briefs are pending and no ID was specified, list them and ask which one to run. Download the selected `vm-*.md` brief(s) into `downloads/` in the first Drive batch alongside `h2go-linux-amd64.xz`, `cine-workspace.tar.gz`, and `cine-scip.tar.xz`.
2. **Check GoForge bundles BEFORE booting:** If `<repo>` or the downloaded brief's `repo:` is `gosmt-cmplt` or `goplus-cmplt`, also download `goforge-workspace.tar.gz` and `goforge-scip.tar.xz` from `gdrive/gem/git/in/` into `downloads/` before booting.
3. Unpack `h2go` and boot once via `h2go vm boot`:
   - `cine`-family repos:
     ```bash
     mkdir -p /tmp/h2go/bin && xz -dc downloads/h2go-linux-amd64.xz > /tmp/h2go/bin/.h2go.tmp && chmod +x /tmp/h2go/bin/.h2go.tmp && mv -f /tmp/h2go/bin/.h2go.tmp /tmp/h2go/bin/h2go && \
     /tmp/h2go/bin/h2go vm boot \
       --bundle downloads/cine-workspace.tar.gz \
       --scip-tar downloads/cine-scip.tar.xz
     ```
   - GoForge forks (`gosmt-cmplt` / `goplus-cmplt`; auto-provisions pinned Z3 `4.16.0` into `/tmp/z3-4.16.0`):
     ```bash
     mkdir -p /tmp/h2go/bin && xz -dc downloads/h2go-linux-amd64.xz > /tmp/h2go/bin/.h2go.tmp && chmod +x /tmp/h2go/bin/.h2go.tmp && mv -f /tmp/h2go/bin/.h2go.tmp /tmp/h2go/bin/h2go && \
     /tmp/h2go/bin/h2go vm boot \
       --bundle downloads/goforge-workspace.tar.gz \
       --bundle downloads/cine-workspace.tar.gz \
       --scip-tar downloads/goforge-scip.tar.xz \
       --graph-dir /tmp/goforge-graph-all \
       --repos goplus-cmplt,gosmt-cmplt
     ```
4. Start the stage:
   - **Dispatched brief:** `/tmp/h2go/bin/h2go-vm next --in-dir downloads --out-names "<out-csv>" --only <id>`
   - **Interactive repo:** `/tmp/h2go/bin/h2go-vm start --repo <repo>`

## 2. Startup & Debug Logging

- `h2go vm boot` and `h2go-vm` (`start` / `next`) automatically log structured startup events (`BOOT_START`, `BOOT_STAGE1`, `BOOT_Z3`, `BOOT_DONE`, `BOOT_WARN`, `BOOT_FAIL`, `START_FAIL`) to `/tmp/h2go/boot.events.log` and full verbose logs to `/tmp/h2go/boot.log`.
- `h2go-vm export` automatically prepends `/tmp/h2go/boot.events.log` into `<stem>.audit.log` (uploaded in Section 4 and merged into `~/cine/.log/events.log` on Gram).
- If any setup/download/env command fails or needs a workaround before coding starts, append a 1-line breadcrumb:
  ```bash
  mkdir -p /tmp/h2go && printf '%s host=gemvm event=STARTUP_NOTE msg=%q\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "<what failed and how recovered>" >> /tmp/h2go/boot.events.log
  ```
- If startup fails unrecoverably before `h2go-vm export` can run, upload `/tmp/h2go/boot.log` and `/tmp/h2go/boot.events.log` to `gdrive/gem/git/out/` (`mime_type: "application/octet-stream"`) as `gemvm-boot-debug__<YYYYMMDD-HHMMSSZ>.log`.

## 3. Work & Export

- Read the repository's `AGENTS.md` and `.agents/rules/` (when present) before editing. Never run `git push`, GitHub Actions, GitHub PR creation, or destructive git commands (`git reset --hard`, `git clean -fd`, `git branch -D`).
- For GoForge forks (`gosmt-cmplt` / `goplus-cmplt`), never commit Workflow v3 files (`AGENTS.md`, `.agents/`, `scripts/ci.sh`, `.spannercg/`, `*.test`) into fork history.
- Use `/tmp/h2go/bin/h2go-vm` (`vocab`, `impact`, `plan`, `backlog`, `audit`), `cg-explore`, `gopls-mcp`, and `convergence-queue` for navigation and verification.
- Export each completed stage `$STAGE_DIR` via `h2go-vm export`:
  - **Dispatched brief:** `/tmp/h2go/bin/h2go-vm export "$STAGE_DIR" --notes "<summary>"`
  - **Interactive / `connect+` stage:** `/tmp/h2go/bin/h2go-vm export "$STAGE_DIR" --branch <prefix>/<slug> --title "<pr-title>"`

## 4. Save Outputs

1. Upload all generated files (`.patch`, `.meta.json`, `.result.json`, `.audit.log`) printed by `h2go-vm export` from `/tmp/gem-out/<stage-id>/` to `gdrive/gem/git/out/` with `mime_type: "application/octet-stream"`.
2. Leave `gdrive/gem/git/in/vm-*.md` unchanged (`h2go land` cleans it up locally after verification).
3. Finish with: `ALL DONE — on Gram run h2go land`
