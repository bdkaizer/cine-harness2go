# Gemini Sandbox VM Workflow Specification (`h2go` Workflow v3)

> **Status:** Authoritative specification (v1) — defines the complete Case 1 (Gram-dispatched) and Case 2 (interactive) GemVM execution protocol, pure-Go `h2go-vm` state machine, machine-readable audit/heartbeat event log contract, ultra-thin `h2go-connect.md` Drive bridge invariant, and LG Gram `h2go land` / `h2go.db` integration.
> **Companion Spec:** [spec/simultaneous-jobs.md](simultaneous-jobs.md) (hard/soft selection constraints `SC-01..SC-11` for parallel batches).

---

## 1. Execution Boundary & Core Invariants

Inside a Gemini App Sandbox VM (unprivileged Linux container, no `sudo`, no Docker, no `agy` CLI or LLM API key), responsibility splits cleanly across the physical capability boundary:

| Layer | Owner | Responsibilities |
|---|---|---|
| **Drive Bridge + Coding Brain** | Gemini App LLM via ultra-thin `h2go-connect.md` (~20 lines) | 1. Initial parallel Drive download (`cine-workspace.tar.gz`, `cine-scip.tar.xz`, and pending `vm-*.md` briefs) + single boot/start command.<br>2. Editing code, tests, docs, or reports in `$STAGE_DIR` using repo `AGENTS.md` / `.agents/rules/` + dynamic tool guidance emitted once by `h2go-vm`.<br>3. Final batch Drive upload (`application/octet-stream`) to `gdrive/gem/git/out/` + `ALL DONE — on Gram run h2go land`. |
| **Workflow Engine & Toolchain** | Pure-Go `h2go-vm` (`h2go vm ...`) + embedded `boot.sh` | 1. `<1s` warm-boot idempotent toolchain setup (`boot.sh` packed inside `cine-workspace.tar.gz`) + offline private `GOMODCACHE` hydration.<br>2. Complete Case 1 queue progression (`[1/N]..[N/N]`), lane pinning (`--only`), isolated stage cloning, and stage bookkeeping (`/tmp/h2go/state/stages/`).<br>3. Pure-Go code/ledger intelligence (`vocab`, `impact`, `plan`, `backlog`, `audit`), retiring the legacy Python `h2go-mcp` wrapper inside GemVM.<br>4. Deterministic single-command export (`.convergence-queue.json*` cleanup, scoped `gofmt`, untracked-binary guard, auto-branching, AST/taint audit, commit, `REQUIRE_LINT=1` CI with 5-minute heartbeats, `ci_receipt` minting, `.patch`/`.meta.json`/`.result.json`/`.audit.log` emission). |
| **Landing & Persistence** | LG Gram (`h2go land`, `h2go.db`) | 1. Authoritative local `VerifyPatch` + SQLite persistence (`~/.local/share/cine-harness2go/h2go.db`, rolling Drive backups `h2go-latest.db` / `h2go-<YYYYMMDD-HHMMSSZ>.db`).<br>2. Append `.audit.log` streams into `~/cine/.log/events.log` + `git am --3way` + PR squash-merge + self-refresh + workspace repack + SpannerCG sync. |

### Non-Negotiable Invariants
1. **Minimal Prompt Footprint (`h2go-connect.md`):** Keep `docs/v3/h2go-connect.md` (and byte-identical `internal/v3drive/assets/gemvm/h2go-connect.md`) to ~20 lines. All repo-specific paths, pure-Go tool cheat-sheets, and ledger-fence reminders are emitted dynamically once by `h2go-vm start` / `h2go-vm next`.
2. **Self-Contained Archive Bootstrap (`boot.sh`):** `v3drive.Pack` embeds `boot.sh` (identical to `spannercg-omni-boot-gemvm.sh`) at the top level of `cine-workspace.tar.gz` (subject to the 10,000,000-byte `DefaultMaxArchiveBytes` guard). `gdrive/gem/git/spannercg-omni-boot-gemvm.sh` remains synced on Drive for backward compatibility during transition.
3. **Pure-Go GemVM Tooling:** Fold `vocab`, `impact`, `plan`, `backlog`, and `audit` into `h2go vm` (`h2go-vm`) so the 380-line Python `h2go-mcp` wrapper is retired from `boot.sh` (`h2go _mcp-cine` remains intact for LG Gram / `agy` MCP servers).
4. **Canonical Timestamp Convention:** Filenames use `YYYYMMDD-HHMMSSZ` (NTFS/DrvFS-safe UTC); JSON fields and event log lines use RFC 3339 UTC (`2026-12-31T15:00:00Z`).
5. **Non-Destructive Git & Per-Stage Isolation:** Every task runs in `/tmp/work/<stage-id>`, persists state outside git in `/tmp/h2go/state/stages/<stage-id>.json`, and writes outputs to `/tmp/gem-out/<stage-id>/`. Never run `git reset --hard`, `git clean -fd`, or `git branch -D`.

---

## 2. Operating Modes (Case 1 & Case 2)

```mermaid
flowchart LR
  DL["Drive Download\ncine-workspace.tar.gz\ncine-scip.tar.xz\n(+ vm-*.md for Case 1)"] --> BOOT["tar -xzOf cine-workspace.tar.gz boot.sh | bash\n(<1s warm stamp, offline GOMODCACHE, /tmp/h2go/bin/h2go-vm)"]

  BOOT --> C1S["Case 1 Single-Tab Drain\nh2go-vm next --in-dir downloads --out-names ..."]
  BOOT --> C1P["Case 1 Multi-Tab Simultaneous\nh2go-vm next --only <id[,id2]> --in-dir downloads --out-names ..."]
  BOOT --> C2["Case 2 Interactive\nh2go-vm start --repo <repo>"]

  C1S --> LOOP1["Code/Test [i/N]\n-> h2go-vm export $STAGE --next ...\n(auto-starts [i+1/N] until QUEUE_COMPLETE)"]
  C1P --> LOOP1
  C2 --> WORK2["Inspect / Plan / Review / Report / Code\n(governed by repo AGENTS.md + .agents/rules/)"]
  WORK2 -->|"when user ships git changes"| EXP2["h2go-vm export $STAGE --branch <p/s> --title \"...\""]

  LOOP1 --> OUT["/tmp/gem-out/<stage-id>/\n.patch + .meta.json + .result.json + .audit.log"]
  EXP2 --> OUT
  OUT --> UP["Single batch Drive upload -> gdrive/gem/git/out/\nALL DONE — on Gram run h2go land"]
```

### Case 1: Gram-Dispatched Work (`vm-*.md`)
- **Single-Tab Sequential Drain (`connect`):**
  1. Download `cine-workspace.tar.gz`, `cine-scip.tar.xz`, and pending `vm-*.md` briefs from `gdrive/gem/git/in/` into `downloads/` while listing `gdrive/gem/git/out/`.
  2. Boot and start `[1/N]` in one bash call:
     ```bash
     tar -xzOf downloads/cine-workspace.tar.gz boot.sh | BASH_ENV= bash -s -- \
       --bundle downloads/cine-workspace.tar.gz --scip-tar downloads/cine-scip.tar.xz && \
     /tmp/h2go/bin/h2go-vm next --in-dir downloads --out-names "<out-csv>"
     ```
     `h2go-vm next` filters answered briefs, clones `[1/N]` at exact `base_sha` onto `<branch>`, emits `event=START`, and prints the full brief body + dynamic tool/ledger guidance inline.
  3. Execute the task, then call:
     ```bash
     /tmp/h2go/bin/h2go-vm export "$STAGE_DIR" --next --in-dir downloads --out-names "<out-csv>" --notes "<summary>"
     ```
     `h2go-vm export --next` runs the export pipeline, writes outputs to `/tmp/gem-out/<vm-id>/`, and immediately auto-starts `[i+1/N]` until all pending briefs complete (`event=QUEUE_COMPLETE`), at which point it prints the combined list of all files to upload.
- **Multi-Tab Simultaneous Mode (`connect brief <id>` or lane list `connect brief <id1>,<id2>`):**
  - Each Gemini App chat tab runs in its own isolated Google-hosted VM container with its own independent LLM turn loop and clean context window.
  - Passing `--only <id[,id2]>` to `h2go-vm next` and `h2go-vm export --next` pins that tab strictly to its assigned brief(s) (matching a lane from [spec/simultaneous-jobs.md](simultaneous-jobs.md)), preventing Drive claim races across concurrent tabs.
  - Each tab uploads only its own exported files and prints `ALL DONE — on Gram run h2go land`.

### Case 2: Interactive / Ad-hoc Session (`connect <repo> [goal]`)
- Boots via the exact same `tar | bash` command and runs `/tmp/h2go/bin/h2go-vm start --repo <repo>` (collision-free `<repo>-<YYYYMMDD-HHMMSSZ>-<4hex>` stage ID, printing `AGENTS.md`, `.agents/rules/`, and pure-Go `h2go-vm` commands once).
- Supports read-only code inspection, reports, planning, fast-flow reviews, or implementation governed by each repo's own rules.
- When the user finishes and has git edits to ship, runs a single command:
  ```bash
  /tmp/h2go/bin/h2go-vm export "$STAGE_DIR" --branch <prefix>/<slug> --title "<pr-title>"
  ```
- No standalone Case 2 `__audit.log` is emitted when no git patch is exported.

---

## 3. Pure-Go `h2go-vm` Command Surface

| Command | Purpose |
|---|---|
| `h2go-vm next [--in-dir DIR] [--out-names CSV] [--only ID1,ID2]` | Case 1 queue driver: selects next pending `vm-*.md`, clones & starts it, prints brief body + dynamic guidance inline, or emits `QUEUE_COMPLETE` / idle status. |
| `h2go-vm status [--in-dir DIR] [--in-names CSV] [--out-names CSV] [--out-dir DIR]` | Compact 7-repo snapshot + backlog deferred counts + pending briefs + local stage states. |
| `h2go-vm start (--brief FILE \| --repo REPO) [--branch B] [--stage ID]` | Clones isolated `/tmp/work/<stage-id>`, records `/tmp/h2go/state/stages/<stage-id>.json`, prints dynamic guidance card. |
| `h2go-vm export <stage-dir> [--next ...] [--only ...] [--branch B] [--title T] [--notes S] [--lesson L] [--heartbeat-sec 300]` | Single-command deterministic export (alias: `pack`): clean, `gofmt`, binary guard, auto-branch, AST/taint audit, commit, `REQUIRE_LINT=1` CI + 5-min heartbeats, `ci_receipt`, emit `.patch` + `.meta.json` + `.result.json` + `.audit.log`; if `--next`, advances queue. |
| `h2go-vm vocab [term]` | Pure-Go `cine-domain` glossary & schema lookup (replaces Python `h2go-mcp vocab`). |
| `h2go-vm impact <stage-or-repo> <Symbol...> [--depth 2]` | Pure-Go SpannerCG blast-radius analysis (replaces Python `h2go-mcp impact`). |
| `h2go-vm plan <stage-or-repo> [section]` | Pure-Go section-filtered `PLAN.md` reader (replaces Python `h2go-mcp plan`). |
| `h2go-vm backlog <stage-or-repo> [deferred\|resolved] [--bodies]` | Pure-Go `REVIEW_BACKLOG.md` reader (replaces Python `h2go-mcp backlog`). |
| `h2go-vm audit <stage-or-repo> [--base main] [--mode blocking\|advisory]` | Pure-Go `AP-01..05` AST + taint + ledger diff audit (replaces Python `h2go-mcp audit`). |

---

## 4. Machine-Readable Audit & Proof-of-Life Event Log Contract

Every `h2go-vm` lifecycle transition emits a single-line, `egrep`-friendly, RFC 3339 UTC `key=value` record (no multiline payloads, safe for `tail -f | grep -E ... | <notifier>`):

```text
2026-12-31T15:00:01Z host=gemvm stage=vm-20261231-001 repo=cine-fx branch=feat/foo event=START queue=1/2 base=abc1234
2026-12-31T15:04:10Z host=gemvm stage=vm-20261231-001 repo=cine-fx branch=feat/foo event=AUDIT status=OK blocking=0 advisory=0 taint=clean
2026-12-31T15:09:10Z host=gemvm stage=vm-20261231-001 repo=cine-fx branch=feat/foo event=HEARTBEAT phase=ci elapsed_s=300
2026-12-31T15:10:02Z host=gemvm stage=vm-20261231-001 repo=cine-fx branch=feat/foo event=CI status=PASS cov=74.2 tests=18/18 elapsed_s=352
2026-12-31T15:10:03Z host=gemvm stage=vm-20261231-001 repo=cine-fx branch=feat/foo event=EXPORT status=OK files=4 patch=cine-fx__20261231-151003Z__abc1234__feat-foo.patch
2026-12-31T15:10:03Z host=gemvm stage=vm-20261231-001 repo=cine-fx branch=feat/foo event=QUEUE_COMPLETE completed=2 failed=0
```

### Persistence & Gram Integration
1. **Heartbeat interval:** Default `300s` (5 minutes) during `scripts/ci.sh` execution (overrideable via `--heartbeat-sec` for tests).
2. **Per-stage log:** `h2go-vm` appends all events for a stage to `/tmp/h2go/state/stages/<stage-id>.audit.log` and copies it atomically on export to `/tmp/gem-out/<stage-id>/<same-stem>.audit.log`.
3. **Structured telemetry:** `<same-stem>.result.json` carries machine-readable `host`, `ci_passed`, `coverage_pct`, `test_passed`, `test_total`, `duration_sec`, `ast_blocking`, `ast_advisory`, `verdict_clean`, `notes`, and `lessons` for SQLite cross-machine balancing.
4. **Gram `h2go land` ingestion:** `godev.LandVMOutputs` appends each landed `<same-stem>.audit.log` (plus a `host=gram ... event=LAND status=OK` line) to `~/cine/.log/events.log` (`O_APPEND`), persists `.result.json` into `~/.local/share/cine-harness2go/h2go.db`, and removes `.result.json` and `.audit.log` from `gdrive/gem/git/out/` once landed.

---

## 5. LG Gram SQLite Store (`h2go.db`)

- **Live SSD path:** `~/.local/share/cine-harness2go/h2go.db` (renamed from legacy `charness.db`).
- **Rolling Drive backups (`~/gdrive/gem/git/state/`):**
  - `h2go-latest.db`
  - `h2go-latest.db.sha256`
  - `h2go-<YYYYMMDD-HHMMSSZ>.db` (strict prune regex `^h2go-\d{8}-\d{6}Z\.db$`)
- **Zero-loss migration:** When `h2go.db` does not exist yet and legacy `charness.db` exists in the same directory, `h2go` performs an atomic `VACUUM INTO` copy into `h2go.db` (preserving all WAL frames) while leaving legacy `charness.db` intact as a fallback; `h2go db restore` falls back to `charness-latest.db` if `h2go-latest.db` is absent.
