# WSL 2 (`gram`) & Gemini Sandbox VM (`gemvm`) Setup + Local SQLite SpannerCG Guide

> **Canonical Source of Truth:** `bdkaizer/cine-harness2go` (`docs/v3/WSL2_AND_GEMVM_SETUP.md` / `internal/v3drive/assets/docs/WSL2_AND_GEMVM_SETUP.md`), synced automatically to `~/gdrive/gem/docs/WSL2_AND_GEMVM_SETUP.md` and `~/gdrive/gem/git/README_WSL2_SETUP.md` (replacing legacy `.gdoc` pointer stubs).

## 1. LG Gram (WSL 2 Ubuntu) Layout & Mounts

1. **Google Drive for Desktop DrvFS Mount (`~/gdrive`):**
   - Mount Windows Google Drive (`G:\My Drive`) into WSL 2 at `/mnt/g/My Drive` and symlink `~/gdrive -> "/mnt/g/My Drive"` (with `metadata` enabled in `/etc/wsl.conf` under `[automount]` so POSIX permissions and atomic renames work cleanly).
   - Verify the mount:
     ```bash
     ls -la ~/gdrive/gem/git/{in,out,state}
     ```
2. **Flat Sibling Workspace (`~/cine/`):**
   - Clone all 7 canonical `cine`-family repositories as flat siblings under `~/cine/<repo>` over SSH (`git@github.com:bdkaizer/<repo>.git`):
     `cine-dock`, `cine-domain`, `cine-fx`, `cine-harness2go`, `cine-tools`, `staged`, `staged-tools`.
   - Configure private Go module resolution in `~/.bashrc` / `~/.profile`:
     ```bash
     export GOPRIVATE="github.com/bdkaizer/*"
     export PATH="$HOME/cine/.bin:$HOME/go/bin:$PATH"
     ```
3. **One-Command Tooling & Google Drive Bootstrap (`cine-harness2go`):**
   - Inside `~/cine/cine-harness2go`, run:
     ```bash
     bash tools/install.sh
     ```
   - This builds `h2go`, links `~/cine/.bin/h2go` and `~/cine/.config/charness.json`, installs the Workflow v3 CLI shims (`gem-pack`, `gem-export`, `gem-apply`, `cine-graph-sync`) into `~/cine/.bin/`, and runs `h2go gdrive sync` to push all version-controlled scripts, skills, and Markdown guides to `~/gdrive/gem/`.
   - Also build `convergence-queue` once from `~/cine/cine-tools`:
     ```bash
     (cd ~/cine/cine-tools && GOWORK=off go build -o ~/cine/.bin/convergence-queue ./cmd/convergence-queue)
     ```

---

## 2. Zero-Docker Local SQLite SpannerCG (Gram & GemVM)

Legacy Docker / Spanner Omni (`127.0.0.1:15000` and per-repo `spannercg.json`) is **retired**. Both LG Gram and Gemini Sandbox VM use a unified 7-repo SCIP-overlaid local SQLite code graph:

### On LG Gram (`agv`)
- **Build / Refresh:** Runs automatically on `gem-apply --merge --pack`, `h2go gemvm land`, and `h2go pack-workspace`, or manually via:
  ```bash
  h2go gdrive graph-sync
  # (or ~/cine/.bin/cine-graph-sync)
  ```
- **Graph Location:** `/home/wdk/.local/share/cine-graph-all` (`.spannercg/spannercg.db`).
- **Querying from Antigravity MCP:**
  ```text
  spannercg_explore(projectPath: "/home/wdk/.local/share/cine-graph-all", maxFiles: 2, query: "<1-3 symbols>")
  ```
- **Querying from CLI:**
  ```bash
  spannercg explore -p ~/.local/share/cine-graph-all "What calls StageSpot?"
  ```
- **Prerequisites on Gram:** Node 22+ (`@google-cloud/spannercg` installed globally via `npm i -g @google-cloud/spannercg`), `scip-go` (`go install github.com/scip-code/scip-go/cmd/scip-go@latest`), and `xz-utils`.

### On Gemini Sandbox VM (`gemvm`)
- **Bootstrap:** Handled automatically by `connect` (`h2go-connect.md`), which invokes `gdrive/gem/git/spannercg-omni-boot-gemvm.sh`:
  ```bash
  bash spannercg-omni-boot-gemvm.sh \
    --bundle /tmp/cine-in/cine-workspace.tar.gz \
    --scip-tar /tmp/cine-in/cine-scip.tar.xz
  ```
- **What It Installs into `/tmp/h2go/bin/` (No `sudo`, Zero Docker; `/tmp/cine-bin` symlinked for compatibility):**
  1. Node 22 LTS + `@google-cloud/spannercg` (`/tmp/spannercg-runtime/`, linked into `/tmp/h2go/bin/{node,spannercg}`)
  2. One-shot SpannerCG MCP query helper `/tmp/h2go/bin/cg-explore`
  3. Unified 7-repo SCIP-overlaid SQLite graph at `/tmp/cine-graph-all`
  4. Offline-compiled `/tmp/h2go/bin/convergence-queue` (from `cine-tools.bundle` in `< 1s`)
  5. Verified `/tmp/h2go/bin/golangci-lint` `v2.15.0`
  6. Official Go language MCP server `/tmp/h2go/bin/gopls` + `/tmp/h2go/bin/gopls-mcp` (`diag`, `api`, `refs`, `context`, `search`, `rename`, `workspace`, `vulncheck`)
  7. Native `/tmp/h2go/bin/h2go`, `/tmp/h2go/bin/h2go-vm` (`h2go vm <status|start|export>` lifecycle helper), and `/tmp/h2go/bin/h2go-mcp` worker-role `cine-mcp` wrapper (`audit`, `ci`, `export`, `vocab`, `impact`, `plan`, `backlog`)
  8. Automatic offline private `github.com/bdkaizer/*` `GOMODCACHE` hydration + `<1s` warm-boot SHA-256 stamp (`/tmp/h2go/.boot-stamp`)
- **Querying SpannerCG, `gopls-mcp`, `h2go-mcp`, & `h2go-vm` on GemVM:**
  ```bash
  export PATH="/tmp/h2go/bin:$PATH"
  h2go-vm status
  h2go-vm start --repo cine-fx          # Case 2 interactive (or --brief downloads/vm-<id>.md for Case 1)
  cg-explore /tmp/cine-graph-all "Mailbox.Renew Supervisor"
  gopls-mcp api "$WORKDIR/cine-fx" github.com/bdkaizer/cine-domain/pkg/cine
  gopls-mcp diag "$WORKDIR/cine-fx"
  h2go-vm export "$STAGE_DIR" --branch feat/my-change --title "feat: ..."
  ```
- **Refreshing After Edits in `$WORKDIR`:**
  ```bash
  bash spannercg-omni-boot-gemvm.sh --repos-dir "$WORKDIR" --refresh
  ```

---

## 3. Verifying & Cleaning Google Drive State

- **Inspect Full Drive Status & Checksum Drift:**
  ```bash
  h2go gdrive status
  ```
- **Push Any Updated Assets/Docs & Quarantine Legacy Clutter into `~/gdrive/gem/_archive/<YYYYMMDD>/`:**
  ```bash
  h2go gdrive sync --archive-legacy
  ```
- **Back Up or Restore the `charness.db` SQLite Experience Store:**
  ```bash
  h2go db backup
  h2go db restore
  ```
