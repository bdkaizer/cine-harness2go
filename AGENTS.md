# AGENTS.md — `cine-harness2go` (`charness2go`)

Pure-Go implementation of **Harness²** recursive agent harnessing for Go software engineering, built around the Antigravity CLI (`agy`), formally verified core invariants (Quint, Lean 4, Dafny), pure-Go SQLite persistence (`modernc.org/sqlite`), a local web UI, and the offline Google Drive bundle pipeline (`gemvm`). Proudly ported and extended from Google's original [Harness²](https://harness2.github.io) ([arXiv:2610.14224](https://arxiv.org/pdf/2610.14224), Apache 2.0).

---

## 1. Build, Test & Verify Commands

- **Configure private module resolution:** `export GOPRIVATE=github.com/bdkaizer/*`
- **Build binary locally:** `GOWORK=off go build -o ./charness2go ./cmd/charness2go`
- **Install binary + central config (`~/cine/.bin/charness2go`, `~/cine/.config/charness.json`):** `bash tools/install.sh`
- **Run full local CI gate (`gofmt -s`, `go mod verify`, `go build`, `go vet`, `-race` tests + coverage, `-tags oracle`, Quint lint/checks, Lean 4 audit + `lake build`, Dafny audit + optional `dafny`, optional `golangci-lint`):**
  ```bash
  BASH_ENV= GOWORK=off bash scripts/ci.sh
  ```
- **Run race detector tests only:** `GOWORK=off go test -race ./...`
- **Run Dafny differential oracle tests:** `GOWORK=off go test -tags oracle ./...`
- **Regenerate `internal/oracle/` from `spec/dafny/*.dfy` (when Dafny is installed):** `bash tools/gen_dafny_oracle.sh`
- **Run Quint answer-free structural lint:** `python3 spec/quint/check_answer_free_lint.py`
- **Build Lean 4 proofs:** `(cd spec/lean && lake build)`
- **Validate config and suite readiness:** `charness2go config validate && charness2go check --suite cine-replay`

---

## 2. Hard Architectural Invariants

1. **Stdlib-First Dependency Boundary (`.golangci.yml` `depguard`):** Only `$gostd`, `golang.org/x/sync`, `modernc.org/sqlite`, and `github.com/bdkaizer/cine-harness2go` are allowed imports. Do not add third-party dependencies without explicit approval and a matching `.golangci.yml` update.
2. **Answer-Free Taint Isolation (`spec/quint/answer_free.qnt`):** Zero grader scores, rubrics, or verdict markers may reach refinement, selection, reflection, or the persistent experience library. Keep `AssertNoLeakPaths` and `AssertNoGraderVerdicts` intact, and keep `python3 spec/quint/check_answer_free_lint.py` green.
3. **Pure-Go Runtime & Tool Fence (`internal/fence`):** Runtime execution and the global `PreToolUse` tool fence (`charness2go _fence`) MUST have zero Python runtime dependency. Top-level `.py` scripts are rejected on the editable Go/shell surface (`scripts/*.go`, `scripts/*.sh`). Python 3 is permitted solely for `spec/quint/check_answer_free_lint.py` and CI hygiene scanners in `scripts/ci.sh`.
4. **Formal Spec & Oracle Parity (`spec/TRACEABILITY.md`):**
   - Budget identity (`R = 4k`, `P = 3k`), canonical ledger order independence, `NormalizeRel` fixpoint idempotence, UTF-8 22,000-byte always-on cap (`AGY_SURFACE`), and `Library` admission (`modeSucceeded && selSucceeded`) are formally proven across `spec/quint/`, `spec/lean/`, and `spec/dafny/`.
   - Never introduce `sorry`, `sorryAx`, `admit`, `axiom`, `unsafe`, `implemented_by`, or `extern` in `spec/lean/`, or `{:axiom}`, `{:extern}`, `{:verify false}`, `assume`, `decreases *`, or `@Attribute` in `spec/dafny/` (`{:trigger ...}` is allowed; `{:test}` and `expect` are allowed only in `*Test.dfy`).
   - Do not hand-edit generated files under `internal/oracle/`; regenerate via `tools/gen_dafny_oracle.sh`.
5. **Fail-Closed Judge & Ungraded Semantics (`internal/core/judge`):** Failed selections are never judged; ungraded/errored evaluations remain `nil` (never silently coerced to `0.0`); LLM judge errors fail the gate (`llm_judge_gate: "fail_first_blocking"`, 600s timeout).
6. **Hermetic Tests Only:** All `go test` suites must run offline without live model/API calls, using `internal/bench/testfixture` and local stubs/fakes.
7. **Isolated Clones & Non-Destructive Git:** Never run `git reset --hard`, `git clean -fd`, `git branch -D`, `git checkout --`, `git restore`, or `rm -rf` on shared checkouts. For multi-stage or multi-loop work, clone fresh isolated directories under `/tmp/work/<stage-id>`.

---

## 3. Repository Layout

- **`cmd/charness2go/`** — CLI entrypoint (19 user commands incl. `gdrive`, + `_fence`, `_mcp-spannercg`, `_mcp-cine`).
- **`internal/v3drive/`** — Native pure-Go Workflow v3 Google Drive engine (`pack`, `export`, `apply`, `graph-sync`, embedded `assets/` + SHA-256 `SyncAssets`/`InspectStatus`, and non-destructive `_archive/` quarantine) + `docs/v3/` reference guides.
- **`internal/mainline/`** — Mainline development orchestrator (`cine-tools` pilot fence, ledger discovery, SpannerCG pre-flight lane dispatch via `broker`, 3-layer CI/AST/LLM-judge gate, and human-merge-gated lesson `Reconcile`).
- **`internal/core/`** — 17 core packages: `eval`, `evidence`, `judge`, `ledger`, `library`, `migrate`, `promote`, `prompts`, `proposer`, `recursion`, `report`, `runmark`, `schedule`, `selection`, `spec`, `store`, `tree`.
- **`internal/bench/`** — Benchmark adapter interface, `godev` offline Go runner, and `testfixture`.
- **`internal/substrate/agy/`** — Antigravity CLI runner, transcript auditor, and SpannerCG MCP proxy (`_mcp-spannercg`).
- **`internal/preflight/`** — SpannerCG blast-radius pre-flight, overlap-aware dispatch lanes, and judge caller context.
- **`internal/{atif,broker,mailbox}/`** — ATIF v2.0 trajectory journal/consolidation (pinned spec in `spec/atif/`), taint-safe channel broker with message logs, and the lease/heartbeat mailbox behind `charness2go node`.
- **`internal/{ledgerdoc,mcpcine}/`** — Repo-confined ledger parsing/rewrites and the role-gated `cine-mcp` stdio server (`_mcp-cine`).
- **`internal/{config,conformance,detrand,fence,fsx,procx,quota,syncx,web}/`** — Config, Quint ITF conformance tests, deterministic RNG, tool fence, atomic FS/process helpers, quota polling, concurrency utilities, and local web UI.
- **`harnesses/{cine-base,godev-base}/`** — Editable 8-component harness trees (`system.md`, `guardrails.md`, `memory.md`, `tool_guidance.md`, `skills/`, `agents/`, `scripts/`, `hooks.json`).
- **`spec/{quint,lean,dafny}/`, `spec/TRACEABILITY.md`, `spec/agy-cli.lock.md`** — Formal specifications and locked CLI contract.
- **`workloads/`** — Replay (Suites A–A6) and greenfield (Suites B–B5) task manifests, prompts, issues, and hidden tests.

---

## 4. Branch, PR & Review Workflow

- **One branch per Plan & Run:** Use conventional prefixes (`feat/`, `fix/`, `ci/`, `docs/`, `refactor/`, `test/`, `spec/`).
- **Mandatory CI before staging:** Run `BASH_ENV= GOWORK=off bash scripts/ci.sh` and complete an adversarial self-review of the diff before committing or staging `.patch` + `.meta.json` packages.
- **Review tracking:** Session history is recorded in [`docs/REVIEW_LEDGER.md`](docs/REVIEW_LEDGER.md); open/deferred findings live in `docs/REVIEW_BACKLOG.md` (created in S1 Loop 3). Keep Loop 1 (`docs/PLAN.md`), Loop 2 (`AGENTS.md`, `docs/REVIEW_LEDGER.md`), and Loop 3 (`docs/S<N>_REVIEW_SWEEP.md`, `docs/REVIEW_BACKLOG.md`) file scopes strictly disjoint.
- **Orchestrator ledger ownership & mutual exclusion:** `charness2go` (`work` / `pipeline` / `gemvm`) and `convergence-queue` / `fast-flow-token-saver` are orthogonal and MUST NOT run concurrently on the same repository (finish and land one before starting the other). When populating a `charness2go` greenfield/work batch, the interactive orchestrating session reads the target repo's `PLAN.md` (or `docs/PLAN.md`) and `docs/REVIEW_BACKLOG.md` (`## Deferred`) to pick tasks, keeps parallel worker prompts strictly code/test-scoped (never editing `PLAN.md`, `docs/REVIEW_BACKLOG.md`, or `docs/REVIEW_LEDGER.md` inside parallel workers so `integrate` and benchmarks stay conflict-free), and updates `PLAN.md` / `docs/REVIEW_BACKLOG.md` (`## Deferred` → `## Resolved`, citing PR/commit) once the batch lands. Single-task, non-batched `gemvm pack` dispatches may explicitly include the ledger update in the prompt; `docs/REVIEW_LEDGER.md` remains dedicated to code-review sessions.
