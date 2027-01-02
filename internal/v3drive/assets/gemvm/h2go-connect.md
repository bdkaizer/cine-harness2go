# `h2go-connect` — Gemini Sandbox VM Drive Bridge (Workflow v3)

## 1. Download & Boot (1 parallel Drive batch + 1 bash call)
Download `h2go-linux-amd64.xz`, `cine-workspace.tar.gz`, `cine-scip.tar.xz`, and any pending `vm-*.md` briefs from `gdrive/gem/git/in/` into `downloads/` while listing `gdrive/gem/git/out/` (`<out-csv>`). Unpack `h2go` and run `h2go vm boot`:
- **Case 1 (`connect` / `connect brief <id[,id2]>`):**
  ```bash
  mkdir -p /tmp/h2go/bin && xz -dc downloads/h2go-linux-amd64.xz > /tmp/h2go/bin/.h2go.tmp && chmod +x /tmp/h2go/bin/.h2go.tmp && mv -f /tmp/h2go/bin/.h2go.tmp /tmp/h2go/bin/h2go && /tmp/h2go/bin/h2go vm boot --bundle downloads/cine-workspace.tar.gz --scip-tar downloads/cine-scip.tar.xz && /tmp/h2go/bin/h2go-vm next --in-dir downloads --out-names "<out-csv>" # add --only <id[,id2]>
  ```
- **Case 2 (`connect <repo> [goal]`):**
  ```bash
  mkdir -p /tmp/h2go/bin && xz -dc downloads/h2go-linux-amd64.xz > /tmp/h2go/bin/.h2go.tmp && chmod +x /tmp/h2go/bin/.h2go.tmp && mv -f /tmp/h2go/bin/.h2go.tmp /tmp/h2go/bin/h2go && /tmp/h2go/bin/h2go vm boot --bundle downloads/cine-workspace.tar.gz --scip-tar downloads/cine-scip.tar.xz && /tmp/h2go/bin/h2go-vm start --repo <repo>
  ```
- **Case 3 (`connect+` — warm-standby all 9 repos):** Download `h2go-linux-amd64.xz`, `cine-workspace.tar.gz`, `cine-scip.tar.xz`, `goforge-workspace.tar.gz`, and `goforge-scip.tar.xz`, unpack `h2go`, run `/tmp/h2go/bin/h2go vm boot` with both `--bundle` + both `--scip-tar` flags into unified `/tmp/cine-graph-all`, run `/tmp/h2go/bin/h2go-vm status --in-names "<in-csv>" --out-names "<out-csv>"`, then pause for user instructions.
- **GoForge forks (`gosmt-cmplt` / `goplus-cmplt`):** Check pending `vm-*.md` `repo:` first — if it targets `gosmt-cmplt`/`goplus-cmplt`, download `goforge-workspace.tar.gz` + `goforge-scip.tar.xz` BEFORE booting, then pass `--bundle downloads/goforge-workspace.tar.gz --bundle downloads/cine-workspace.tar.gz --scip-tar downloads/goforge-scip.tar.xz --graph-dir /tmp/goforge-graph-all --repos goplus-cmplt,gosmt-cmplt` to `h2go vm boot` (auto-provisions pinned Z3 `4.16.0` and logs startup events to `/tmp/h2go/boot.events.log` + `/tmp/h2go/boot.log`). Never commit Workflow v3 files (`AGENTS.md`, `.agents/`, `scripts/ci.sh`) into fork history.

## 2. Work & Export
Follow the target repo's `AGENTS.md`, `.agents/rules/`, and `h2go-vm` (`vocab`, `impact`, `plan`, `backlog`, `audit`), `cg-explore`, and `gopls-mcp`. Never run `git reset --hard`, `git clean -fd`, or `git branch -D`.
- **Case 1:** `/tmp/h2go/bin/h2go-vm export "$STAGE_DIR" --next --in-dir downloads --out-names "<out-csv>" --notes "<summary>"` (repeat until `QUEUE_COMPLETE`).
- **Case 2 (when shipping git changes):** `/tmp/h2go/bin/h2go-vm export "$STAGE_DIR" --branch <prefix>/<slug> --title "<pr-title>"`.

## 3. Upload & Finish
Upload all printed files from `/tmp/gem-out/<stage-id>/` (`.patch`, `.meta.json`, `.result.json`, `.audit.log`) to `gdrive/gem/git/out/` in one batch with `mime_type: "application/octet-stream"`. Leave `gdrive/gem/git/in/vm-*.md` untouched. End with:
`ALL DONE — on Gram run h2go land`
