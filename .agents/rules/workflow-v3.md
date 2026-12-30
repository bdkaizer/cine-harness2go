---
trigger: always_on
description: Unified Workflow v3 (git bundles via gem-export -> gem-apply --merge --pack) and zero-Docker local SQLite SpannerCG code graph parity across LG Gram (agv) and Gemini VM (gemvm).
---

# Workflow v3 — Unified Git Bundles & Local SQLite SpannerCG (Gram + GemVM)

Both **LG Gram (`agv`)** and **Gemini VM (`gemvm`)** use the exact same Git bundle/patch pipeline and zero-Docker local SQLite SpannerCG code graph across all 7 `cine`-family repositories (`cine-dock`, `cine-domain`, `cine-fx`, `cine-harness2go`, `cine-tools`, `staged`, `staged-tools`).

## 1. Unified Git Bundle & Patch Delivery (`gem-export` → `gem-apply`)

- Do **NOT** call GitHub MCP PR-creation or merge dialogs (`create_pull_request`, `merge_pull_request`).
- Verify changes locally first with `BASH_ENV= GOWORK=off bash scripts/ci.sh` (must exit `0`).
- Deliver every branch through the Workflow v3 patch mailbox (`~/gdrive/gem/git/out/`), never writing directly to `<repo>/.git` inside read-only-`.git` sandboxes:
  - **On LG Gram (`agv`):** Export edits with explicit repo-relative paths via `gem-export`, which clones into a temp workspace to emit native `git format-patch --binary` + `.meta.json` and restores the working tree cleanly:
    ```bash
    ~/cine/.bin/gem-export \
      --repo ~/cine/<repo> \
      --branch <prefix>/<slug> \
      --title "<pr-title>" \
      --paths <file1,file2> \
      --ci-passed \
      --clean
    ```
    Then land pending packages via `h2go land` (which routes Gram patches to `h2go gdrive land` / `~/cine/.bin/gem-apply --merge --pack` and Gemini VM dispatches to `h2go gemvm land` when full local re-verification and SQLite run logging are present).
  - **On Gemini VM (`gemvm`):** Clone from `/tmp/cine-bundles/<repo>.bundle` into `/tmp/work/<id>`, verify with `REQUIRE_LINT=1 GOWORK=off BASH_ENV= bash scripts/ci.sh` (`spannercg-omni-boot-gemvm.sh` populates `/tmp/h2go/bin/` with `cg-explore`, `gopls` + `gopls-mcp`, `convergence-queue`, and `golangci-lint` v2.15.0, and `scripts/ci.sh` auto-bootstraps `golangci-lint` into `/tmp/h2go/bin/` if missing), commit cleanly on `<prefix>/<slug>`, and upload `<repo>__<YYYYMMDD-HHMMSSZ>__<sha7>__<slug>.patch` + `.meta.json` (with `mime_type: "application/octet-stream"`) to `gdrive/gem/git/out/`.
- **Post-Merge Workspace Pack & Graph Sync:** `gem-apply --merge --pack` (and `h2go pack-workspace` after any manual GitHub merge) fast-forwards clean `main` checkouts across `~/cine/*`, refreshes `~/gdrive/gem/git/in/cine-workspace.tar.gz` + `cine-scip.tar.xz` (`<= 10 MB` each), and rebuilds the unified SQLite SpannerCG graph via `~/cine/.bin/cine-graph-sync`.

## 2. Unified Zero-Docker Local SQLite SpannerCG Code Graph

Both Gram and GemVM query the unified 7-repo SCIP-overlaid SQLite SpannerCG index (no Docker or Spanner Omni daemon required):

- **On LG Gram (`agv`):** Always pass `projectPath: "/home/wdk/.local/share/cine-graph-all"` to `spannercg_explore` (or run `spannercg explore -p ~/.local/share/cine-graph-all "<query>"`). Do **not** rely on legacy Omni `spannercg.json` endpoints (`127.0.0.1:15000`).
- **On Gemini VM (`gemvm`):** Query `/tmp/cine-graph-all` (`cg-explore /tmp/cine-graph-all "<query>"`).
- Keep queries narrow (`maxFiles: 2`, 1–3 symbols, scoped by repo/package) for call flows and blast radius before broad file reads; treat returned verbatim source as already read.

## 3. Shared `convergence-queue` Review CLI (Gram + GemVM, Orthogonal to `h2go`)

`convergence-queue` (reading each repository's `docs/review-tracks.json` + `docs/CODE_REVIEW_PROMPTS.md`) is strictly orthogonal to `h2go` and works identically on LG Gram and Gemini VM:

- **On LG Gram (`agv`):** Installed at `~/cine/.bin/convergence-queue` (on `PATH`).
- **On Gemini VM (`gemvm`):** Installed at `/tmp/h2go/bin/convergence-queue` (built automatically by `spannercg-omni-boot-gemvm.sh` and `scripts/ci.sh`, with `/tmp/cine-bin -> /tmp/h2go/bin` symlinked for compatibility). If not yet built in a fresh VM shell, compile it offline in `< 1s` from the bundled pure-stdlib `cine-tools` source:
  ```bash
  if [ ! -x /tmp/h2go/bin/convergence-queue ] && [ -f /tmp/cine-bundles/cine-tools.bundle ]; then
    tmp_cq="$(mktemp -d /tmp/cine-tools-cq.XXXXXX)" && git clone -q /tmp/cine-bundles/cine-tools.bundle "$tmp_cq" && mkdir -p /tmp/h2go/bin && (cd "$tmp_cq" && GOWORK=off go build -o /tmp/h2go/bin/convergence-queue ./cmd/convergence-queue) && rm -rf "$tmp_cq"
  fi
  ```
- Remove temporary `.convergence-queue.json*` checkpoint files before exporting patches.

## 4. Shared Project Ledgers & Mutual Exclusion (`h2go` vs. `convergence-queue`)

`h2go` (`work` / `pipeline` / `gemvm`) and `convergence-queue` / `fast-flow-token-saver` are orthogonal workflows that share each repository's `PLAN.md` (or `docs/PLAN.md`) and `docs/REVIEW_BACKLOG.md`:

- **Never run concurrently on the same repository:** Finish and land one tool's run before starting the other so branches, `PLAN.md`, and `docs/REVIEW_BACKLOG.md` updates never collide.
- **Orchestrator owns ledgers for `h2go`:** When populating a `h2go` greenfield/work batch, the interactive orchestrating session reads the target repo's `PLAN.md` and `docs/REVIEW_BACKLOG.md` (`## Deferred`) to select items, keeps parallel worker prompts strictly code/test-scoped (never have parallel workers edit `PLAN.md`, `docs/REVIEW_BACKLOG.md`, or `docs/REVIEW_LEDGER.md` so `integrate` cherry-picks and benchmarks stay conflict-free), and updates `PLAN.md` / `docs/REVIEW_BACKLOG.md` (`## Deferred` → `## Resolved`, citing PR/commit) once the work lands. *(A single-task, non-batched `gemvm pack` dispatch may explicitly include the ledger update in its prompt when desired.)*
- **Review sessions own `docs/REVIEW_LEDGER.md`:** `convergence-queue` / `fast-flow-token-saver` reads `PLAN.md` & `docs/REVIEW_BACKLOG.md` up front and updates `docs/REVIEW_LEDGER.md` & `docs/REVIEW_BACKLOG.md` atomically in its review PR.
