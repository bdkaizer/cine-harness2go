# cine-harness2go — Architecture, Status & Roadmap (`PLAN.md`)

**Baseline:** `main` @ `0a24fcd` (PR #22, 2026-12-28; S2 hardening on `fix/s1-review-backlog-hardening`)  
**Module:** `github.com/bdkaizer/cine-harness2go` (`go 1.27`)  
**Origin:** Pure-Go port and domain-specialized extension of Google's [Harness²](https://harness2.github.io) ([arXiv:2610.14224](https://arxiv.org/pdf/2610.14224), Apache 2.0).

---

## 1. Current Architecture & Package Layout

`cine-harness2go` comprises **32 non-generated Go packages** (plus build-tagged Dafny differential oracles under `internal/oracle/`):

| Layer | Packages | Responsibility |
|---|---|---|
| **CLI Entrypoint** | `cmd/charness2go` | 15 user-facing commands (`pack`, `run`/`run-sweep`, `judge`, `report`, `work`, `check`, `config`, `eval`, `promote`, `pipeline`, `integrate`, `pack-workspace`, `db`, `gemvm`, `web`) plus 2 internal helpers (`_fence`, `_mcp-spannercg`) |
| **Core Engine** | `internal/core/{recursion,schedule,selection,proposer,prompts,evidence,ledger,library,runmark,spec,tree}` | Two-level Harness² recursion (`Propose–Probe–Compose` + causal domain library), deterministic ledger, tamper-evident runmarks, answer-free evidence/verdict tripwires, and editable surface validation |
| **Judging, Eval & Promotion** | `internal/core/{judge,eval,promote,report}` | Layered judging (`go test -race`, `go vet`, `golangci-lint`, `scripts/ci.sh`, AST static audit, opt-in fail-first LLM judge), batch comparison, lesson promotion, and component/lesson utility tracking |
| **Persistence & Migration** | `internal/core/{store,migrate}` | Pure-Go SQLite (`modernc.org/sqlite`) source-of-truth database (`charness.db`), schema migrations, rolling backups, and lesson/utility queries |
| **Benchmarks & Workloads** | `internal/bench`, `internal/bench/godev`, `internal/bench/testfixture` | Benchmark adapter interface, offline Go replay/greenfield runner, and hermetic test fixture |
| **Substrate & Tooling** | `internal/substrate`, `internal/substrate/agy`, `internal/fence`, `internal/quota` | Antigravity CLI (`agy`) integration, pure-Go `PreToolUse` tool fence (`charness2go _fence`), SpannerCG MCP proxy with response guard, transcript auditing, and 5h/weekly quota polling |
| **Infrastructure & UI** | `internal/{config,detrand,fsx,procx,syncx,web}`, `internal/conformance` | `charness.json` config loader, deterministic RNG, atomic FS/process helpers, stdlib concurrency helpers, local web UI, and Quint ITF conformance tests |

### Editable Harnesses & Formal Specifications

- **Base harnesses (`harnesses/`):**
  - `harnesses/cine-base`: 4 Go scripts (`cover_changed.go`, `diff_summary.go`, `guard_git.go`, `guard_oracle_fence.go`), 3 subagents (`diff-reviewer.md`, `repo-explorer.md`, `test-runner.md`), curated skills, `hooks.json`, `system.md`, `guardrails.md`, `memory.md`, `tool_guidance.md` (22,000-byte UTF-8 always-on budget).
  - `harnesses/godev-base`: Minimal Go development baseline (2 Go scripts, 3 subagents).
- **Formal verification (`spec/`):**
  - **Quint (`spec/quint/`):** 9 specification/test modules + `check_answer_free_lint.py` (verifies 7 refinement modules + `answer_free.qnt` transitions remain score-free).
  - **Lean 4 (`spec/lean/`):** 5 modules (`Harness2.lean`, `AnonIds.lean`, `Budget.lean`, `Labels.lean`, `Tree.lean`) with zero `sorry` (`lake build` passes 13/13 jobs).
  - **Dafny (`spec/dafny/`):** 5 verified kernels (`Hooks.dfy`, `Ledger.dfy`, `PathNorm.dfy`, `Selection.dfy`, `Surface.dfy`) + `KernelsTest.dfy`, compiled to `//go:build oracle` Go reference packages under `internal/oracle/`.
  - **Contracts:** `spec/TRACEABILITY.md` (cross-spec traceability matrix) and `spec/agy-cli.lock.md` (empirical `agy` CLI lock).

---

## 2. Delivered Milestones (PR #1 – PR #13)

| PR | Commit | Delivered Capability |
|---|---|---|
| #1 | `1593703` / `e9baee7` | Pure-Go Harness² CLI (`charness2go`), `charness.json` config, `eval`/`promote` workflow, and web console |
| #2 | `fb4f1ce` | Zero-dep stdlib `syncx`, workflow stats, Suites A2/B2, curated skills, and `spannercg.json` |
| #3 | `a662340` | Warm SpannerCG MCP server proxy (`_mcp-spannercg`) with auto-seeded `repoId` and 9.4 KB response guard |
| #4 | `bab06a8` | Promoted curated A3 lessons, curator harvest path fix, and Suites A3/B3 |
| #5 | `3ea5c3b` | Promoted curated A4/B4 SpannerCG lessons and Suites A4/B4 |
| #6 | `7da58c6` | SQLite store (`db`), `gemvm` pack/ingest/land, Web UI tab, opt-in `gopls` MCP, `~/cine/.config` install, and Suites A5/B5 |
| #7 | `45486bc` | Promoted B5/B6/B7 VM lessons (`nolintlint`, NDJSON recovery, analytical Jacobian, `sync.Once` channel close) |
| #8 | `b92eb28` | `gemvm` isolated `/tmp/work` clones, batched `/tmp/gem-out` uploads, and `failed_tests` reporting on verify failure |
| #9 | `05c2dae` | Default solver bumped to `gemini-4-neon-low`; promoted Loop 1 `staged` audit lessons |
| #10 | `397e2e4` | Layered judging (AST anti-patterns + opt-in fail-first LLM judge) and 4-phase greenfield workflow |
| #11 | `af25640` | Judge model set to `gemini-4-neon-high`; promoted Loop 2 `cine-fx` lessons; added Suite A6 (`cine-replay-v6`) |
| #12 | `940d5b6` | LLM judge timeout bumped to 600s, fail gates on judge errors, promoted B5 A/B causal lessons |
| #13 | `9829794` | Harness component and promoted lesson usage and usefulness tracking |

*(Note: `charness.json` currently configures 11 suites: `cine-replay` through `cine-replay-v6`, `cine-fx`, `cine-fx-v2`, and `cine-greenfield-v3`–`v5`.)*

---

## 3. Verification Baseline

- **Go build & race tests:** `go test -race ./...` passes across all packages (60.9% total statement coverage at `9829794`).
- **Dafny differential oracles:** `go test -tags oracle ./...` passes across all packages.
- **Formal spec gates:** `python3 spec/quint/check_answer_free_lint.py` passes (7 refinement modules + `answer_free.qnt` verified score-free); Lean 4 `lake build` passes (13/13 jobs, zero escape hatches); Dafny spec hygiene audit passes across all 6 `.dfy` files.
- **Linter config:** `.golangci.yml` (v2) enforces `depguard` (`stdlib_first`), `errcheck`, `govet`, `ineffassign`, `misspell`, `revive`, `staticcheck`, `unused`, and `gofmt -s` (excluding `internal/oracle` and `runs`).

---

## 4. Roadmap & Next Steps

1. **Completed Milestones (PR #14 – PR #22):**
   - Landed `scripts/ci.sh`, Go-port doc & legacy Python cleanup, Loops 1–3 (`docs/PLAN.md`, `AGENTS.md`, `docs/REVIEW_LEDGER.md`, `docs/S1_REVIEW_SWEEP.md`, `docs/REVIEW_BACKLOG.md`), GemVM CI diagnostics (#19), unified Workflow v3 + SQLite SpannerCG rule (#20), 14-track `convergence-queue` CI verification (#21), and orchestrator ledger ownership (#22).
2. **S2 Review Backlog Hardening (`fix/s1-review-backlog-hardening`):**
   - Resolved all **35/35** S1 findings (`S1-1`–`S1-35`): web CSRF/Host/Origin/Content-Type middleware, path/flag containment, `MaxBytesReader`, `JobManager` >1 MiB line & graceful shutdown & SSE terminal status, SQLite WAL/sidecar/atomic-dispatch/pruning hardening, recursion retry taint guard, fail-closed promotion gates & tamper/rollback checks, `.go`/`.ts` verdict scanning, `library`/`evidence` path containment, `selection.json` metadata ordering, `_fence` stdin cap/trim/fail-closed JSONL, `verifyEnv` scrub + `GOPROXY=off` dedupe, fail-closed `quota.ParseUsageJSON`, MCP overflow/UTF-8/scanner hardening, streaming bundle pack/extract, `procx`/`godev`/`judge`/`eval` edge fixes, `spec/TRACEABILITY.md` test names, and targeted regression tests.
3. **Next Focus:**
   - Continue raising coverage on lower-coverage CLI/eval packages as new workloads are added, and track future sweeps in `docs/REVIEW_LEDGER.md`.
