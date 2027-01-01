# `h2go-connect` — Gemini Sandbox VM Drive Bridge (Workflow v3)

## 1. Download & Boot (1 parallel Drive batch + 1 bash call)
Download `cine-workspace.tar.gz`, `cine-scip.tar.xz`, and any pending `vm-*.md` briefs from `gdrive/gem/git/in/` into `downloads/` while listing `gdrive/gem/git/out/` (`<out-csv>`). Then run:
- **Case 1 (`connect` / `connect brief <id[,id2]>`):**
  ```bash
  tar -xzOf downloads/cine-workspace.tar.gz boot.sh | BASH_ENV= bash -s -- --bundle downloads/cine-workspace.tar.gz --scip-tar downloads/cine-scip.tar.xz && /tmp/h2go/bin/h2go-vm next --in-dir downloads --out-names "<out-csv>" # add --only <id[,id2]> for multi-tab lane pinning
  ```
- **Case 2 (`connect <repo> [goal]`):**
  ```bash
  tar -xzOf downloads/cine-workspace.tar.gz boot.sh | BASH_ENV= bash -s -- --bundle downloads/cine-workspace.tar.gz --scip-tar downloads/cine-scip.tar.xz && /tmp/h2go/bin/h2go-vm start --repo <repo>
  ```

## 2. Work & Export
Follow the target repo's `AGENTS.md`, `.agents/rules/`, and the dynamic `h2go-vm` guidance printed on start (`vocab`, `impact`, `plan`, `backlog`, `audit`). Never run `git reset --hard`, `git clean -fd`, or `git branch -D`.
- **Case 1:** `/tmp/h2go/bin/h2go-vm export "$STAGE_DIR" --next --in-dir downloads --out-names "<out-csv>" --notes "<summary>"` (repeat until `QUEUE_COMPLETE`).
- **Case 2 (when shipping git changes):** `/tmp/h2go/bin/h2go-vm export "$STAGE_DIR" --branch <prefix>/<slug> --title "<pr-title>"`.

## 3. Upload & Finish
Upload all printed files from `/tmp/gem-out/<stage-id>/` (`.patch`, `.meta.json`, `.result.json`, `.audit.log`) to `gdrive/gem/git/out/` in one batch with `mime_type: "application/octet-stream"`. Leave `gdrive/gem/git/in/vm-*.md` untouched. End with:
`ALL DONE — on Gram run h2go land`
