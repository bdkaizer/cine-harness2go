# Workflow v3 — Google Drive Build, Bundle & Sync Technical Reference

> **Canonical Source of Truth:** `bdkaizer/cine-harness2go` (`docs/v3/WORKFLOW_V3_REFERENCE.md` / `internal/v3drive/assets/docs/WORKFLOW_V3_REFERENCE.md`), embedded in `h2go` and synced automatically to `~/gdrive/gem/docs/WORKFLOW_V3_REFERENCE.md`.

## 1. Ownership & Unified Architecture

`cine-harness2go` (`h2go`) owns and version-controls **all Google Drive (`~/gdrive/gem/`) operational scripts, skill specifications, Markdown setup guides, and pure-Go build/transport engines** for Workflow v3 across all 7 `cine`-family repositories:

- `cine-dock`
- `cine-domain`
- `cine-fx`
- `cine-harness2go`
- `cine-tools`
- `staged`
- `staged-tools`

*(Note: Formal LaTeX `.tex` → `.pdf` architecture publications remain managed by `cine-dock` via `./scripts/dock docs publish`, and `convergence-queue` remains standalone in `cine-tools` so track-based code review stays strictly orthogonal to `h2go`.)*

### Managed Google Drive Layout (`~/gdrive/gem/`)

```text
~/gdrive/gem/
├── docs/
│   ├── WORKFLOW_V3_REFERENCE.md          # Synced from cine-harness2go/docs/v3/WORKFLOW_V3_REFERENCE.md
│   └── WSL2_AND_GEMVM_SETUP.md           # Synced from cine-harness2go/docs/v3/WSL2_AND_GEMVM_SETUP.md
├── cine/dock/docs/                       # Published .tex -> .pdf architecture docs from cine-dock
├── git/
│   ├── .v3-sync-manifest.json            # Provenance receipt (git commit, UTC timestamp, SHA-256 per file)
│   ├── README_WSL2_SETUP.md              # Synced POSIX-readable setup & SpannerCG guide
│   ├── spannercg-omni-boot-gemvm.sh      # Thin compat shim unpacking h2go-linux-amd64.xz and delegating to `h2go vm boot`
│   ├── h2go-connect.md                   # Synced GemVM `connect` / `connect+` / `connect <repo>` compact reference
│   ├── scripts/
│   │   └── cine-graph-sync.sh            # Synced LG Gram 7-repo SQLite SpannerCG builder backup
│   ├── in/
│   │   ├── h2go-linux-amd64.xz           # Prebuilt static linux/amd64 h2go binary (~5.4 MB, hard cap <= 10,000,000 bytes)
│   │   ├── cine-workspace.tar.gz         # Rolling 7-repo Git bundles + manifest.json (hard cap <= 10,000,000 bytes)
│   │   ├── cine-scip.tar.xz              # Rolling 7-repo scip-go cross-repo index archive (hard cap <= 10,000,000 bytes)
│   │   └── vm-<YYYYMMDD-NNN>.md          # Optional GemVM task dispatch briefs (`h2go gemvm pack`)
│   ├── out/
│   │   ├── <repo>__<ts>__<sha7>__<slug>.patch
│   │   ├── <repo>__<ts>__<sha7>__<slug>.meta.json
│   │   └── <repo>__<ts>__<sha7>__<slug>.result.json   # Optional GemVM structured run telemetry
│   └── state/
│       ├── h2go-latest.db                # Atomic VACUUM INTO SQLite backup of h2go.db
│       ├── h2go-latest.db.sha256         # SHA-256 integrity receipt
│       └── charness-<YYYYMMDD-HHMMSSZ>.db
└── _archive/<YYYYMMDD>/                  # Non-destructive quarantine for retired v1/v2/prev files
```

---

## 2. Automatic Push-on-Revision Lifecycle

Every revision to Workflow v3 scripts, skills, or Markdown docs inside `cine-harness2go` reaches `~/gdrive/gem/` automatically without manual file copying:

1. **Install Hook (`bash tools/install.sh`):**
   - Compiles `h2go`, installs `~/cine/.bin/h2go` and `~/cine/.config/charness.json`, installs compatibility shims in `~/cine/.bin/{gem-pack,gem-export,gem-apply,cine-graph-sync}`, and runs `h2go gdrive sync`.
2. **Pack Hook (`h2go pack-workspace` / `h2go gdrive pack` / `gem-pack`):**
   - Fetches `origin`, fast-forwards clean `main` checkouts, builds `cine-workspace.tar.gz` + `cine-scip.tar.xz` (enforcing the 10,000,000-byte hard ceiling), refreshes `/home/wdk/.local/share/cine-graph-all`, **and** runs `v3drive.SyncAssets` so `~/gdrive/gem/` never drifts behind Git.
3. **Self-Updating Land Hook (`h2go gdrive apply --merge --pack` / `gem-apply --merge --pack` / `h2go gemvm land`):**
   - Applies queued `.patch` packages in FIFO order (`git am --3way`), runs Smart Conditional CI when `origin/main` moved or `ci_passed == false`, pushes via SSH, and squash-merges via `gh`.
   - **Self-Refresh:** Whenever a merged patch touches `cine-harness2go`, `apply` automatically invokes `bash tools/install.sh` on the newly fast-forwarded `~/cine/cine-harness2go` checkout *before* running `--pack` and `SyncAssets`, so new `assets/` or `docs/v3/` revisions push to `~/gdrive/gem/` in the same command.
4. **Drift Audit (`h2go gdrive status` & `cine-mcp` `gdrive.status`):**
   - Verifies SHA-256 checksums of every managed file on `~/gdrive/gem/` against `cine-harness2go`, checks archive sizes against the 10 MB cap, checks repo HEAD freshness against `manifest.json`, and reports pending briefs/patches or untracked clutter.

---

## 3. Command Reference (Native `h2go gdrive` + `~/cine/.bin/` Shims)

| Operation | `h2go` Command | Equivalent `~/cine/.bin/` Shim |
|---|---|---|
| Smart land (auto-routes Gram vs. GemVM) | `h2go land` | — |
| Land Gram outbox (`apply --merge --pack`) | `h2go gdrive land` (or `h2go drive land`) | `~/cine/.bin/gem-apply --merge --pack` |
| Land GemVM run + SQLite telemetry | `h2go gemvm land` | — |
| Check Drive sync health & drift | `h2go gdrive status [--json]` | — (`cine-mcp`: `gdrive.status`) |
| Push versioned scripts/docs to Drive | `h2go gdrive sync [--archive-legacy] [--dry-run]` | — (runs auto on install/pack/land) |
| Export Gram edits (read-only-`.git` safe) | `h2go gdrive export --repo ~/cine/<repo> --branch <b> --title "<t>" --paths <f1,f2> --ci-passed --clean` | `~/cine/.bin/gem-export ...` |
| Apply pending outbox patches | `h2go gdrive apply [--merge --pack]` | `~/cine/.bin/gem-apply ...` |
| Pack bundles + SCIP + sync Drive | `h2go pack-workspace` (or `h2go gdrive pack --scip-out ...`) | `~/cine/.bin/gem-pack ...` |
| Rebuild local SQLite SpannerCG | `h2go gdrive graph-sync` | `~/cine/.bin/cine-graph-sync` |
| Parameter reference for any command | `h2go help [<command> [subcommand]]` | — |

---

## 4. Non-Negotiable Safeguards

1. **10,000,000-Byte Hard Archive Guard (`DefaultMaxArchiveBytes`):** Both `cine-workspace.tar.gz` and `cine-scip.tar.xz` are staged to same-directory temp files and verified `<= 10,000,000` bytes before atomic rename (`ErrArchiveTooLarge` aborts without clobbering the prior archive).
2. **Delete-Only-After-Push:** `.patch` and `.meta.json` files in `~/gdrive/gem/git/out/` are never removed until **both** `git am --3way` and `git push -u origin <branch>` exit `0`.
3. **LF-Normalized Atomic Drive Writes:** All shell scripts and Markdown assets pushed to `~/gdrive/gem/` are normalized to LF (`\n`) and written via atomic same-directory temp file + `fsync` + `rename` so WSL/Windows Google Drive mounts never corrupt shebangs with CRLF or upload half-written files.
4. **Zero-Conversion Upload MIME Type (`gemvm`):** All uploads from Gemini Sandbox VM to `gdrive/gem/git/out/` must specify `mime_type: "application/octet-stream"`.
