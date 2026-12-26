# cine-harness2go Review Ledger

Append-only history of code-review sessions for `cine-harness2go`. Live deferred and won't-fix items are tracked in `docs/REVIEW_BACKLOG.md` (initialized in S1). Architecture and milestone status live in [`docs/PLAN.md`](PLAN.md); agent invariants live in [`AGENTS.md`](../AGENTS.md).

**Status key:** 🔍 open · 🔧 fixed (commit) · 📌 deferred (`docs/REVIEW_BACKLOG.md`) · ✖ won't fix

---

## Sessions

### S0 — Go Port Completion & Pre-Review Baseline (PR #1 – PR #13)
- **Baseline:** `main @ 9829794` · **Date:** 2026-12-26
- **Landed PRs through baseline:**
  - **PR #1 (`1593703` / `e9baee7`):** Pure-Go Harness² CLI (`charness2go`), JSON config, `eval`/`promote` workflow, and web console.
  - **PR #2 (`fb4f1ce`):** Zero-dep stdlib `syncx`, workflow stats, Suites A2/B2, curated skills, and `spannercg.json`.
  - **PR #3 (`a662340`):** Warm SpannerCG MCP server proxy (`_mcp-spannercg`) with auto-seeded `repoId` and 9.4 KB response guard.
  - **PR #4 (`bab06a8`):** Promoted curated A3 lessons, curator harvest path fix, and Suites A3/B3.
  - **PR #5 (`3ea5c3b`):** Promoted curated A4/B4 SpannerCG lessons and Suites A4/B4.
  - **PR #6 (`7da58c6`):** Pure-Go SQLite store (`db`), `gemvm` pack/ingest/land, Web UI tab, opt-in `gopls` MCP, `~/cine/.config` install, and Suites A5/B5.
  - **PR #7 (`45486bc`):** Promoted B5/B6/B7 VM lessons (`nolintlint`, NDJSON recovery, analytical Jacobian, `sync.Once` channel close).
  - **PR #8 (`b92eb28`):** `gemvm` isolated `/tmp/work` clones, batched `/tmp/gem-out` uploads, and `failed_tests` reporting on verify failure.
  - **PR #9 (`05c2dae`):** Default solver bumped to `gemini-4-neon-low`; promoted Loop 1 `staged` audit lessons.
  - **PR #10 (`397e2e4`):** Layered judging (AST anti-patterns + opt-in fail-first LLM judge) and 4-phase greenfield workflow.
  - **PR #11 (`af25640`):** Judge model set to `gemini-4-neon-high`; promoted Loop 2 `cine-fx` lessons; added Suite A6 (`cine-replay-v6`).
  - **PR #12 (`940d5b6`):** LLM judge timeout bumped to 600s, fail gates on judge errors, promoted B5 A/B causal lessons.
  - **PR #13 (`9829794`):** Harness component and promoted lesson usage and usefulness tracking.
- **Pre-S1 Hygiene & Review-Loop Prep Branches (staged off `9829794`):**
  - `ci/add-ci-script`: Added `scripts/ci.sh` (`gofmt -s`, `go mod verify`, `go build`, `go vet`, `go test -race` + coverage, `-tags oracle`, Quint lint/checks, Lean 4 audit + `lake build`, Dafny audit + optional `dafny`, optional `golangci-lint`).
  - `docs/finalize-go-port-cleanup`: Removed legacy Python docs/config (`CONTRIBUTING.md`, `.env.example`, `docs/BENCHMARKS.md`, `docs/EXPERIMENTS.md`), rewrote `README.md` (with Harness² attribution & citation), `docs/SETUP.md`, `docs/WORKLOADS.md`, and `spec/TRACEABILITY.md` §5, and cleaned stale Python references across 27 Go files.
  - `docs/update-plan-and-workflow` (Loop 1): Added `docs/PLAN.md` synced to `main @ 9829794`.
  - `docs/ledger-and-agents-sync` (Loop 2): Added `AGENTS.md` and initialized this ledger at `S0`.
- **Verification Baseline:** `go test -race ./...` (60.9% total statement coverage), `go test -tags oracle ./...`, `python3 spec/quint/check_answer_free_lint.py`, Lean 4 `lake build` (13/13 jobs), and Dafny spec hygiene audit all green.
- **Next Session:** **S1** (Loop 3 — `adversarial-review-backlog`) to audit `cmd/charness2go`, `internal/core/*`, `internal/web`, `internal/substrate/agy`, and `internal/{fence,fsx,procx,quota}` and publish `docs/S1_REVIEW_SWEEP.md` + `docs/REVIEW_BACKLOG.md`.
