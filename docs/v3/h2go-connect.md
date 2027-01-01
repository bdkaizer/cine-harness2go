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
- **GoForge forks (`gosmt-cmplt` / `goplus-cmplt`):** Also download `goforge-workspace.tar.gz` and `goforge-scip.tar.xz`, then pass `--bundle downloads/goforge-workspace.tar.gz --bundle downloads/cine-workspace.tar.gz --scip-tar downloads/goforge-scip.tar.xz --graph-dir /tmp/goforge-graph-all --repos goplus-cmplt,gosmt-cmplt` to `boot.sh` before running `h2go-vm next` or `h2go-vm start --repo <repo>`. `boot.sh` auto-provisions pinned Z3 `4.16.0` into `/tmp/z3-4.16.0` when `gosmt-cmplt` is hydrated, and `h2go-vm export` auto-enables `GOSMT_Z3` + `GOSMT_REQUIRE_Z3=1`. Never commit Workflow v3 files (`AGENTS.md`, `.agents/`, `scripts/ci.sh`) into fork history.

## 2. Work & Export
Follow the target repo's `AGENTS.md`, `.agents/rules/`, and the dynamic `h2go-vm` guidance printed on start (`vocab`, `impact`, `plan`, `backlog`, `audit`). Never run `git reset --hard`, `git clean -fd`, or `git branch -D`.
- **Case 1:** `/tmp/h2go/bin/h2go-vm export "$STAGE_DIR" --next --in-dir downloads --out-names "<out-csv>" --notes "<summary>"` (repeat until `QUEUE_COMPLETE`).
- **Case 2 (when shipping git changes):** `/tmp/h2go/bin/h2go-vm export "$STAGE_DIR" --branch <prefix>/<slug> --title "<pr-title>"`.

## 3. Upload & Finish
Upload all printed files from `/tmp/gem-out/<stage-id>/` (`.patch`, `.meta.json`, `.result.json`, `.audit.log`) to `gdrive/gem/git/out/` in one batch with `mime_type: "application/octet-stream"`. Leave `gdrive/gem/git/in/vm-*.md` untouched. End with:
`ALL DONE — on Gram run h2go land`
