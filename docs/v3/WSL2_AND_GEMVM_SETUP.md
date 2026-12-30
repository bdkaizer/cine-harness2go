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
   - This builds `charness2go`, links `~/cine/.bin/charness2go` and `~/cine/.config/charness.json`, installs the Workflow v3 CLI shims (`gem-pack`, `gem-export`, `gem-apply`, `cine-graph-sync`) into `~/cine/.bin/`, and runs `charness2go gdrive sync` to push all version-controlled scripts, skills, and Markdown guides to `~/gdrive/gem/`.
   - Also build `convergence-queue` once from `~/cine/cine-tools`:
     ```bash
     (cd ~/cine/cine-tools && GOWORK=off go build -o ~/cine/.bin/convergence-queue ./cmd/convergence-queue)
     ```

---

## 2. Zero-Docker Local SQLite SpannerCG (Gram & GemVM)

Legacy Docker / Spanner Omni (`127.0.0.1:15000` and per-repo `spannercg.json`) is **retired**. Both LG Gram and Gemini Sandbox VM use a unified 7-repo SCIP-overlaid local SQLite code graph:

### On LG Gram (`agv`)
- **Build / Refresh:** Runs automatically on `gem-apply --merge --pack`, `charness2go gemvm land`, and `charness2go pack-workspace`, or manually via:
  ```bash
  charness2go gdrive graph-sync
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
- **Bootstrap:** Handled automatically by `connect <repo>+` (`github-vm-sync/SKILL.md`), which invokes `gdrive/gem/git/spannercg-omni-boot-gemvm.sh`:
  ```bash
  bash spannercg-omni-boot-gemvm.sh \
    --bundle /tmp/cine-in/cine-workspace.tar.gz \
    --scip-tar /tmp/cine-in/cine-scip.tar.xz
  ```
- **What It Installs (No `sudo`, Zero Docker):**
  1. Node 22 LTS + `@google-cloud/spannercg` under `/tmp/spannercg-runtime/`
  2. One-shot MCP query helper `/tmp/spannercg-runtime/bin/cg-explore`
  3. Unified 7-repo SCIP-overlaid SQLite graph at `/tmp/cine-graph-all`
  4. Offline-compiled `/tmp/cine-bin/convergence-queue` (from `cine-tools.bundle` in `< 1s`)
  5. Verified `/tmp/cine-bin/golangci-lint` `v2.15.0`
- **Querying on GemVM:**
  ```bash
  /tmp/spannercg-runtime/bin/cg-explore /tmp/cine-graph-all "Mailbox.Renew Supervisor"
  ```
- **Refreshing After Edits in `$WORKDIR`:**
  ```bash
  bash spannercg-omni-boot-gemvm.sh --repos-dir "$WORKDIR" --refresh
  ```

---

## 3. Verifying & Cleaning Google Drive State

- **Inspect Full Drive Status & Checksum Drift:**
  ```bash
  charness2go gdrive status
  ```
- **Push Any Updated Assets/Docs & Quarantine Legacy Clutter into `~/gdrive/gem/_archive/<YYYYMMDD>/`:**
  ```bash
  charness2go gdrive sync --archive-legacy
  ```
- **Back Up or Restore the `charness.db` SQLite Experience Store:**
  ```bash
  charness2go db backup
  charness2go db restore
  ```
