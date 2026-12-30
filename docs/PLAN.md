# cine-harness2go — Architecture, Status & Roadmap (`PLAN.md`)

**Baseline:** `main` @ `f2e3f3d` (PR #29, 2026-12-29)  
**Module:** `github.com/bdkaizer/cine-harness2go` (`go 1.27`)  
**Origin:** Pure-Go port and domain-specialized extension of Google's [Harness²](https://harness2.github.io) ([arXiv:2610.14224](https://arxiv.org/pdf/2610.14224), Apache 2.0).

---

## 1. Current Architecture & Package Layout

`cine-harness2go` comprises **39 non-generated Go packages** (plus build-tagged Dafny differential oracles under `internal/oracle/`):

| Layer | Packages | Responsibility |
|---|---|---|
| **CLI Entrypoint** | `cmd/charness2go` | 19 user-facing commands (`pack`, `run`/`run-sweep`, `judge`, `report`, `work`, `check`, `config`, `eval`, `promote`, `pipeline`, `integrate`, `pack-workspace`, `db`, `gemvm`, `gdrive`, `node`, `approve`, `mainline`, `web`) plus 3 internal helpers (`_fence`, `_mcp-spannercg`, `_mcp-cine`) |
| **Workflow v3 Drive Engine** | `internal/v3drive` | Native pure-Go Google Drive (`~/gdrive/gem/`) ownership: `Pack` (`cine-workspace.tar.gz` + `cine-scip.tar.xz` with 10 MB hard guard), read-only-`.git`-safe `ExportWorkingTree`, FIFO `Applier` + self-reinstall hook, `RunGraphSync`, embedded version-controlled GemVM/Gram scripts & skills (`internal/v3drive/assets/`, `docs/v3/`), SHA-256 `SyncAssets`/`InspectStatus`, and non-destructive `_archive/` quarantine |
| **Core Engine** | `internal/core/{recursion,schedule,selection,proposer,prompts,evidence,ledger,library,runmark,spec,tree}` | Two-level Harness² recursion (`Propose–Probe–Compose` + causal domain library), deterministic ledger, tamper-evident runmarks, answer-free evidence/verdict tripwires, and editable surface validation |
| **Judging, Eval & Promotion** | `internal/core/{judge,eval,promote,report}` | Layered judging (`go test -race`, `go vet`, `golangci-lint`, `scripts/ci.sh`, AST static audit, opt-in fail-first LLM judge), batch comparison, lesson promotion, and component/lesson utility tracking |
| **Persistence & Migration** | `internal/core/{store,migrate}` | Pure-Go SQLite (`modernc.org/sqlite`) source-of-truth database (`charness.db`), schema migrations, rolling backups, and lesson/utility queries |
| **Benchmarks & Workloads** | `internal/bench`, `internal/bench/godev`, `internal/bench/testfixture` | Benchmark adapter interface, offline Go replay/greenfield runner, and hermetic test fixture |
| **Substrate & Tooling** | `internal/substrate`, `internal/substrate/agy`, `internal/fence`, `internal/quota` | Antigravity CLI (`agy`) integration, pure-Go `PreToolUse` tool fence (`charness2go _fence`), SpannerCG MCP proxy with response guard, transcript auditing, and 5h/weekly quota polling |
| **Project Assets & Worker MCP** | `internal/{ledgerdoc,mcpcine}` | Repo-confined `PLAN.md` / `docs/REVIEW_BACKLOG.md` parsing and atomic locked rewrites, and the multiplexed `cine-mcp` stdio server (`2025-11-25` MCP Tasks `tasks/get`+`wait_ms`/`tasks/cancel`, `outputSchema`+`structuredContent`, `cine://` resources, `plan.read`, `backlog.*`, `domain.vocab`, `preflight.impact`, `lesson.search`, `workspace.diff_audit`, `ci.run`, `patch.export`, orchestrator-only async `worker.dispatch`, and `CHARNESS_SUPERVISOR_SOCK` lease coupling) |
| **Agent Comms & Trajectories** | `internal/{atif,broker,mailbox}` | ATIF v2.0 (Draft, pinned in `spec/atif/`) events journal + linear consolidation; star-topology channel broker with static taint-safe route table, back-pressure, and SQLite/ATIF message logs; file mailbox with exclusive leases, activity-gated client-context lease supervision (`mailbox.Supervisor`), coordinator lease cancellation, and the `charness2go node` runner |
| **Dispatch Pre-flight** | `internal/preflight` | SpannerCG `impact --json` blast radius per task (files, repos, size, ambiguity), overlap-aware dispatch lanes, patch symbol extraction, and caller context for the LLM judge (`context/impact.md`) |
| **Mainline Orchestration** | `internal/mainline` | Mainline pilot (`cine-tools`-fenced): ledger/issues task discovery, SpannerCG pre-flight lane dispatch via `broker`, worker-role `_mcp-cine` workspace override, 3-layer CI/AST/LLM-judge gate, `gem-export` patch emission (no auto-merge), and `Reconcile` (`git patch-id` human-merge-gated lesson promotion) |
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

## 2. Delivered Milestones (PR #1 – PR #29)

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
| #14 | `d6a0e52` | Added `scripts/ci.sh` with Go, `-tags oracle`, Quint, Lean 4, and Dafny checks |
| #15 | `ba1ede4` | Finalized Go-port documentation and removed legacy Python references |
| #16 | `7a02af1` | Added `docs/PLAN.md` architecture, milestone ledger, and roadmap (Loop 1) |
| #17 | `2a2ccf7` | Added `AGENTS.md` and initialized `docs/REVIEW_LEDGER.md` at S0 (Loop 2) |
| #18 | `c3d0ee9` | Added `docs/S1_REVIEW_SWEEP.md` and prioritized `docs/REVIEW_BACKLOG.md` (Loop 3) |
| #19 | `e2acf54` | GemVM env-gated skipped tests, `dotnet` PATH, and CI failure diagnostics |
| #20 | `9c9b288` | Adopted unified Workflow v3 + SQLite SpannerCG rule and removed legacy Omni `spannercg.json` |
| #21 | `072d736` | Added orthogonal 14-track review catalog (`docs/review-tracks.json`, `docs/CODE_REVIEW_PROMPTS.md`), fast-flow rule, and GemVM-aware `convergence-queue` CI gate |
| #22 | `0a24fcd` | Formalized orchestrator ledger ownership and mutual exclusion with `convergence-queue` |
| #23 | `72a108c` | Resolved all 35/35 S1 review backlog hardening findings and synced docs |
| #24 | `43195a1` | Enforced `REQUIRE_LINT=1` and GemVM `golangci-lint` auto-bootstrap in CI |
| #25 | `8523792` | Lifted hermetic CLI/eval/web coverage to 68.7% (`cmd/charness2go` 58.0%, `eval` 84.8%, `web` 63.2%) and synced `PLAN.md` milestones |
| #26 | `1cc4d8a` | Post-hardening S3 14-track review sweep (`S3-1` Dafny CI temp isolation, `S3-2` web `GET`/`HEAD` loopback Host guard) |
| #27 | `6bba44e` | Phase 1 mainline extension: `cine-mcp` project-assets server (`_mcp-cine`, `ledgerdoc`, `mcpcine`) |
| #28 | `8b6eee6` | Phase 2 mainline extension: ATIF v2.0 trajectories, taint-safe `broker`, SQLite `broker_messages` (v4), `mailbox` + `node` runner, and Quint `broker.qnt` |
| #29 | `f2e3f3d` | Phase 3 mainline extension: SpannerCG `preflight` blast-radius sizing, overlap-aware lanes, and 30s judge caller context |

*(Note: `charness.json` currently configures 11 suites: `cine-replay` through `cine-replay-v6`, `cine-fx`, `cine-fx-v2`, and `cine-greenfield-v3`–`v5`.)*

---

## 3. Verification Baseline

- **Go build & race tests:** `go test -race ./...` passes across all packages (68.7% total statement coverage; `cmd/charness2go` 57.9%, `internal/core/eval` 84.8%, `internal/web` 62.5%).
- **Dafny differential oracles:** `go test -tags oracle ./...` passes across all packages.
- **Formal spec gates:** `python3 spec/quint/check_answer_free_lint.py` passes (7 refinement modules + `answer_free.qnt` verified score-free); Lean 4 `lake build` passes (13/13 jobs, zero escape hatches); Dafny spec hygiene audit passes across all 6 `.dfy` files.
- **Linter config:** `.golangci.yml` (v2) enforces `depguard` (`stdlib_first`), `errcheck`, `govet`, `ineffassign`, `misspell`, `revive`, `staticcheck`, `unused`, and `gofmt -s` (excluding `internal/oracle` and `runs`).

---

## 4. Roadmap & Next Steps

1. **Completed S3 14-Track Sweep:** Post-PR #23/#25 sweep resolved Dafny CI artifact isolation (`S3-1`) and web `GET`/`HEAD` DNS-rebinding Host enforcement (`S3-2`), with Pass 2 read-only verification reporting 0 Blocking / 0 Actionable Minor findings (recorded in `docs/REVIEW_LEDGER.md`).
2. **Ongoing Hardening & Coverage:** Continue raising coverage on secondary operational packages (`internal/core/selection`, `internal/core/store`) as new workloads are added, and track future sweeps in `docs/REVIEW_LEDGER.md`.
3. **Mainline Development Extension:**
   - **Phase 1 (`feat/cine-mcp`):** `cine-mcp` stdio server (`charness2go _mcp-cine`, `charness2go config mcp-snippet`) with role-gated ledger tools (`backlog.defer`/`backlog.resolve` orchestrator-only), failure-only `ci.run` summaries, `plan.read`, and `domain.vocab`. Never injected into benchmark rollouts (replay leak risk).
   - **Phase 1 landed** as PR #27.
   - **Phase 2 (`feat/agent-broker`):** ATIF v2.0 adopted as the internal trajectory model (`internal/atif`: events journal, crash-tolerant reader, linear consolidation verified against the RFC example); `internal/broker` star-topology router (taint-safe routes, log-before-deliver, back-pressure) with SQLite `broker_messages` (schema v4) and ATIF `message_send` logs plus idempotent journal ingest; `internal/mailbox` + `charness2go node post|claim|beat|finish|status|ingest|messages` (exclusive leases, batched heartbeats, exit code 3 on lost lease); Quint `broker.qnt` invariants + CI simulation. Follow-ups: route `gemvm pack/ingest` through the mailbox, and ATIF branch/compaction support if needed.
   - **Phase 2 landed** as PR #28.
   - **Phase 3 (`feat/spannercg-preflight`):** `internal/preflight` + `charness2go node post --seeds` (bounded blast-radius report stored on `mailbox.Task.Preflight` and appended to the brief; legacy task JSON without `preflight` decodes cleanly, while tasks carrying `preflight` require a Phase 3+ binary due to strict `DisallowUnknownFields`), `node plan` (overlap-aware lanes; degraded or truncated-radius batches fail closed into one serial lane), and bounded 30s judge caller context via `LLMJudgeOptions.Impact` on live GemVM dispatches (never replay benchmarks).
   - **Phase 3 landed** as PR #29.
   - **Phase 4 (`feat/mainline-mode`):** `internal/mainline` + `charness2go mainline <candidates|run|reconcile>` (strictly fenced to `--repo cine-tools`), worker-scoped `_mcp-cine --role worker --repo-override cine-tools=<wsDir>`, star-topology `broker` + ATIF/SQLite logging, 3-layer CI/AST/fail-first LLM judge gate, normalized `gem-export` patch emission (no auto-merge), and `Reconcile` (`git patch-id --stable` + squash-PR subject verification on `main` before promoting any lesson or resolving backlog items). Validated end-to-end on the 2-task `cine-tools` pilot (`workloads/mainline-pilot/cine-tools-pilot.json`, lifting `cine-tools/internal/applier` 55.9% → 66.3% and `cmd/gem-export` 70.2% → 71.7%; recorded in `docs/REVIEW_LEDGER.md` §S4).
   - **Next Steps:** Review `cine-tools` pilot results before expanding `mainline.AllowedRepos` to additional `cine`-family repositories; evaluate `lean-smt` only if arithmetic proof obligations in `spec/lean/` expand.
