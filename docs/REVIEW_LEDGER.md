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

### S1 — Adversarial Review Sweep & Workflow Standardization (PR #14 – PR #22)
- **Baseline:** `main @ 0a24fcd` · **Date:** 2026-12-26 – 2026-12-27
- **Delivered:**
  - Merged CI script, Go-port cleanup, `PLAN.md`, `AGENTS.md`, `S1_REVIEW_SWEEP.md`, and `REVIEW_BACKLOG.md` (35 findings: 0 P0, 9 P1, 19 P2, 7 P3).
  - Merged GemVM CI diagnostics (#19), unified Workflow v3 + SQLite SpannerCG rule (#20), 14-track `convergence-queue` CI gate (#21), and orchestrator ledger ownership (#22).

### S2 — Full S1 Review Backlog Hardening (`fix/s1-review-backlog-hardening`)
- **Baseline:** `main @ 0a24fcd` · **Date:** 2026-12-28
- **Resolved:** All **35/35** S1 findings (`S1-1`–`S1-35`, 9 P1 + 19 P2 + 7 P3) plus `docs/PLAN.md` §4 and `docs/REVIEW_LEDGER.md` sync:
  - **Slice 1 (Web, CLI & SQLite Store — `S1-1`, `S1-2`, `S1-10`..`S1-18`, `S1-29`):** Loopback `Host`/Origin/`Sec-Fetch-Site`/`Content-Type: application/json` middleware, `containPath` on job `work_dir`/`baseline_run`, allowlisted dispatch ID + `--` separator, `http.MaxBytesReader` with 400/413 responses, `JobManager` bounded line reader (no >1 MiB pipe deadlock) + `WaitGroup` graceful shutdown + SSE terminal status guarantee, `store.RestoreFrom` atomic swap before WAL removal + fail-closed `.sha256`, WAL checkpoint before pre-migration backup, atomic `BEGIN IMMEDIATE` `AllocateAndInsertDispatch`, strict snapshot pruning regex, and surfaced DB/backup errors.
  - **Slice 2 (Core Engine, Taint & Promotion — `S1-3`..`S1-5`, `S1-19`..`S1-21`, `S1-30`..`S1-32`):** Verdict-taint guard before retry workspace writeback, fail-closed `FilterCandidates` (ungraded/nil `CIOK`/empty `LLMJudgeVerdict`/`SelectedIDs`), `ApplyProposal` `status == "staged"` + `AfterHarnessFP` tamper check + rollback on save failure + `RollbackProposal` off-surface check, expanded `markerScanSuffixes` (`.go`, `.ts`, `.tsx`, `.jsx`, `.sql`, `.rb`, `.rs`, `.c`, `.h`, `.cpp`), `library.Slug`/`Forget` & `evidence` path containment, `selection.json` metadata ordering before `ReflectAdoption`, `judge.Merge` non-empty identity check, `HasGrade`/`intPtrFromAny` validation, and deterministic `eval/utility.go` fallback.
  - **Slice 3 (Substrate, Fence, Bench, Quota, Procx, Traceability — `S1-6`..`S1-9`, `S1-22`..`S1-28`, `S1-33`..`S1-35`):** `RunFenceCLI` 1 MiB stdin cap, `EvaluateToolCall` `TrimSpace`, `VerifyTranscriptFence` fail-closed JSONL parsing, `verifyEnv` `config.ScrubEnv` + `GOPROXY=off` dedupe, fail-closed `quota.ParseUsageJSON`/`Check`, float64 `maxFiles` clamp, shared-budget UTF-8 rune-safe `TrimSpannerCGResponse`, `RunSpannerCGMCPProxy` scanner error reporting, `VerifyPatch` `--exclude=*_test.go` for `AbsTestFiles`, `os.CreateTemp` + streaming `VerifyStandaloneBundle`, `ExtractBundleFromWorkspaceTar` `tar.TypeReg` + bounded streaming, gated `procx` `defer` `SIGKILL`, `git apply --numstat -z` in `resetPatchTargetsToHEAD`, and `spec/TRACEABILITY.md` test names.
- **Open Backlog:** 0 open findings in `docs/REVIEW_BACKLOG.md`.

### S3 — Post-Hardening 14-Track Sweep (`review/s3-14-track-sweep`)
- **Baseline:** `main @ 8523792` (PR #25: CLI/eval/web coverage lifted to 68.7%, `PLAN.md` synced through PR #24) · **Date:** 2026-12-28
- **Mode:** Fast-Flow Token Saver (all 14 tracks in `docs/review-tracks.json` audited sequentially in Pass 1; single fresh read-only `research` Pass 2 reported **0 Blocking / 0 Actionable Minor** — early termination).
- **Resolved (`2/2` findings):**
  - `S3-1` (Track #13 — CI/Build): Routed `dafny test` build outputs in `scripts/ci.sh` into a trap-cleaned temp directory (`--output "$DAFNY_OUT/KernelsTest"`) so running CI leaves zero untracked C# artifacts in `spec/dafny/`.
  - `S3-2` (Track #3 — Security): Extended loopback `Host` enforcement in `internal/web/server.go` (`securityMiddleware`) to all HTTP methods (including `GET`/`HEAD`) when `!allowRemote`, blocking DNS-rebinding exfiltration of local config, runs, patches, and SQLite endpoints, with regression tests in `internal/web/hardening_test.go` and loopback `Host` updates in `internal/web/gemvm_db_test.go`.
- **Open Backlog:** 0 open findings in `docs/REVIEW_BACKLOG.md`.
