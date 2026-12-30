---
name: github-vm-sync
description: Hydrate real Git bundles and zero-Docker local SQLite SpannerCG inside Gemini Sandbox VM (`gemvm`) from Google Drive (`gdrive/gem/git/in/`), auto-dispatch `vm-*.md` briefs, hydrate private Go modules offline, and export verified `.patch` + `.meta.json` packages to `gdrive/gem/git/out/` with `application/octet-stream`.
---

# `github-vm-sync` — Gemini Sandbox VM Workflow v3 Skill

> **Canonical Source of Truth:** `bdkaizer/cine-harness2go` (`internal/v3drive/assets/gemvm/github-vm-sync/SKILL.md`), synced automatically to `~/gdrive/gem/git/github-vm-sync/SKILL.md` by `h2go gdrive sync`.

## 1. Trigger Commands

| User Prompt | Action |
|---|---|
| `connect` (bare) | List `gdrive/gem/git/in/vm-*.md` briefs (excluding any `dispatch_id` already present in `gdrive/gem/git/out/*.result.json` or landed). If **exactly 1** brief is pending, hydrate its target repo and begin executing it automatically; if **> 1**, list the pending briefs and ask which to run; if **0**, display the 7 repositories and HEAD SHAs from `cine-workspace.tar.gz` (`manifest.json`). |
| `connect <repo>` | Hydrate `<repo>.bundle` from `gdrive/gem/git/in/cine-workspace.tar.gz` into `/tmp/work/<stage-id>/<repo>`, hydrate private `github.com/bdkaizer/*` `go.mod` tags into `GOMODCACHE` offline, read `<repo>/AGENTS.md`, and await instructions. |
| `connect <repo>+ [task...]` | Same as `connect <repo>`, **plus** download `gdrive/gem/git/in/cine-scip.tar.xz` and `gdrive/gem/git/spannercg-omni-boot-gemvm.sh` and boot `/tmp/cine-graph-all` (7-repo SCIP-overlaid SQLite SpannerCG graph) and `/tmp/h2go/bin/` (`cg-explore`, `gopls` + `gopls-mcp`, `convergence-queue`, and `golangci-lint` v2.15.0). If `[task...]` is provided, enter Stage 1 Plan & Discuss immediately. |

---

## 2. Step-by-Step Hydration Procedure (`gemvm`)

1. **Download Rolling Archives from `gdrive/gem/git/in/`:**
   - Download `cine-workspace.tar.gz` (`<= 10 MB`) into `/tmp/cine-in/cine-workspace.tar.gz` and extract into `/tmp/cine-bundles/`:
     ```bash
     mkdir -p /tmp/cine-in /tmp/cine-bundles /tmp/work /tmp/gem-out
     tar -xzf /tmp/cine-in/cine-workspace.tar.gz -C /tmp/cine-bundles
     ```
   - Inspect `/tmp/cine-bundles/manifest.json` to confirm exact `head_sha` and `tags` for all 7 `cine`-family repositories (`cine-dock`, `cine-domain`, `cine-fx`, `cine-harness2go`, `cine-tools`, `staged`, `staged-tools`).

2. **Clone Target Repository into an Isolated Stage Directory:**
   - Never mutate shared checkouts in place or run destructive git commands (`git reset --hard`, `git clean -fd`, `rm -rf` on live trees). Clone a fresh workspace per task/stage:
     ```bash
     STAGE_DIR="/tmp/work/stage-1"
     mkdir -p "$STAGE_DIR"
     git clone /tmp/cine-bundles/<repo>.bundle "$STAGE_DIR/<repo>"
     cd "$STAGE_DIR/<repo>"
     git checkout -b <prefix>/<slug> main
     ```

3. **Hydrate Private `github.com/bdkaizer/cine-domain` Tag into `GOMODCACHE` (Offline, Zero GitHub API):**
   - Whenever `<repo>/go.mod` requires `github.com/bdkaizer/cine-domain@v0.x.y`, synthesize the tagged module zip/cache entry directly from `/tmp/cine-bundles/cine-domain.bundle` (never add local `replace` directives to `go.mod`).

4. **Boot Unified SQLite SpannerCG, `gopls-mcp`, `convergence-queue`, & `golangci-lint` (`+` suffix):**
   - Download `gdrive/gem/git/in/cine-scip.tar.xz` and `gdrive/gem/git/spannercg-omni-boot-gemvm.sh` into `/tmp/cine-in/`, then run:
     ```bash
     bash /tmp/cine-in/spannercg-omni-boot-gemvm.sh \
       --bundle /tmp/cine-in/cine-workspace.tar.gz \
       --scip-tar /tmp/cine-in/cine-scip.tar.xz
     export PATH="/tmp/h2go/bin:${PATH}"
     ```
   - Query cross-repo call paths and blast radius before broad file reads (`maxFiles: 2`, 1–3 symbols):
     ```bash
     /tmp/h2go/bin/cg-explore /tmp/cine-graph-all "<symbol or call-flow query>"
     ```
   - Query compiler-exact Go package APIs (including `GOMODCACHE`), live uncommitted type diagnostics, symbol references, or file context via `gopls-mcp`:
     ```bash
     /tmp/h2go/bin/gopls-mcp api "$STAGE_DIR/<repo>" github.com/bdkaizer/cine-domain/pkg/cine
     /tmp/h2go/bin/gopls-mcp diag "$STAGE_DIR/<repo>"
     /tmp/h2go/bin/gopls-mcp refs "$STAGE_DIR/<repo>" pkg/foo/bar.go BarType.Method
     ```

---

## 3. Verification & Outbox Export Contract (`gdrive/gem/git/out/`)

1. **Mandatory Verification Before Export:**
   - Run Pass 2 adversarial diff review against `docs/review-tracks.json` + `docs/CODE_REVIEW_PROMPTS.md` using `/tmp/h2go/bin/convergence-queue` (remove any `.convergence-queue.json*` checkpoint files before committing!).
   - Run the full repository CI gate with linting enforced:
     ```bash
     REQUIRE_LINT=1 GOWORK=off BASH_ENV= bash scripts/ci.sh
     ```
     Must exit `0`.

2. **Stage Sortable Patch Package + Sidecar in `/tmp/gem-out/`:**
   - Naming convention:
     ```text
     <repo>__<YYYYMMDD-HHMMSSZ>__<base-sha7>__<branch-slug>.patch
     <repo>__<YYYYMMDD-HHMMSSZ>__<base-sha7>__<branch-slug>.meta.json
     ```
     (plus optional `<same-stem>.result.json` when answering a `h2go gemvm pack` `vm-<id>.md` brief).
   - Generate native binary patch from `<base-sha>` (`main`):
     ```bash
     BASE_SHA7="$(git rev-parse --short=7 main)"
     BASE_FULL="$(git rev-parse main)"
     TS="$(date -u +%Y%m%d-%H%M%SZ)"
     STEM="<repo>__${TS}__${BASE_SHA7}__<branch-slug>"
     git format-patch --binary main..HEAD --stdout > "/tmp/gem-out/${STEM}.patch"
     ```
   - Emit matching `.meta.json` (strict RFC3339 `created_at_utc`):
     ```json
     {
       "version": 1,
       "repo": "<repo>",
       "branch": "<prefix>/<slug>",
       "base_sha": "<40-char-main-sha>",
       "pr_title": "<conventional commit / PR title>",
       "ci_passed": true,
       "created_at_utc": "2026-12-30T12:00:00Z"
     }
     ```

3. **Single Batch Upload with `application/octet-stream`:**
   - Upload `/tmp/gem-out/${STEM}.meta.json` and `/tmp/gem-out/${STEM}.patch` (and optional `.result.json`) to `gdrive/gem/git/out/` with **`mime_type: "application/octet-stream"`** so Google Drive never auto-converts `.patch` or `.json` files into Google Docs.
   - Conclude with the Ready-to-Merge signal:
     > *"All N commits ready for `bdkaizer/<repo>` (`<branch>` off `main @ <sha7>`) — exported to `gdrive/gem/git/out/`, ready to land via `gem-apply --merge --pack` (or `h2go gemvm land`)."*
