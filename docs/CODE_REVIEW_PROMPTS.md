# Reusable Code Review Prompts (`cine-harness2go`)

A catalog of the 14 tailored review and adversarial engineering styles for `cine-harness2go` (`charness2go`). This review catalog is strictly orthogonal to `charness2go`'s own Harness² refinement/judging engine and serves as an independent adversarial check on `cine-harness2go` itself.

## Reviewer Ground Rules

Every prompt below ends with "Apply the Reviewer Ground Rules." These rules apply to all prompts (#1–#14), to Convergence Loop reviewers, and to fixer workers.

1. **Severity scale.**
   - **Blocking** — Real correctness or safety bug, crash/panic, data race, answer-free taint leak, tool-fence bypass, fail-open judge error, formal-spec/oracle divergence, SQLite corruption, or stdlib-first `depguard` violation.
   - **Actionable Minor** — Concrete edge-case hardening, weak test assertion or missing error-path test, resilience issue, or maintainability/doc drift worth fixing.
   - **Trivial / Cosmetic** — Minor polish or style observation (does not block Convergence Loop termination).
2. **Baseline.** Start every report with the branch and commit SHA reviewed (`git rev-parse --short HEAD`). Every `file:line` cites that commit.
3. **Evidence.** Every finding cites exact file paths and line numbers, plus the repro input, interleaving trace, or failing invariant.
4. **Verified only, with mitigation check.** Report only issues backed by files you read; name the existing guard/test checked and why it missed the case.
5. **Proof status.** Tag findings either **proven in code** or **needs external verification** (with safe verification steps).
6. **Fix and fail-first test.** Every Blocking fix ships with a regression test that fails before the fix and passes after.
7. **Finding format.** `ID` · `Severity` · `Proof status` · `file:line` · `Evidence` · `Repro` · `Fix` · `Test`
8. **Coverage statement.** End every report with inspected clean areas or `"No Blocking or Actionable Minor issues found."`
9. **Hermetic tests only.** Never add tests requiring live model calls, network access, or destructive git commands on shared checkouts.
10. **Review backlog.** Check [`docs/REVIEW_BACKLOG.md`](REVIEW_BACKLOG.md) and [`docs/PLAN.md`](PLAN.md) before reporting. Do not duplicate deferred items unless invalidated.

## Review Modes & Review Ledger

- **Interactive Triage Mode (default):** Present verified findings one at a time (`Fix now` / `Defer` / `Won't fix` / `Discuss`), record decisions in [`docs/REVIEW_BACKLOG.md`](REVIEW_BACKLOG.md), and log sessions in [`docs/REVIEW_LEDGER.md`](REVIEW_LEDGER.md).
- **Fast-Flow Mode:** Auto-fix unambiguous findings with regression tests, append design forks to `docs/REVIEW_BACKLOG.md` (`## Deferred`), verify `BASH_ENV= GOWORK=off bash scripts/ci.sh`, and record in `docs/REVIEW_LEDGER.md`.
- **Fast-Flow Token Saver Mode** ([`.agents/rules/fast-flow-token-saver.md`](../.agents/rules/fast-flow-token-saver.md)): Single session on one `review/<slug>` branch, explicit `--paths` via `gem-export` → `gem-apply --merge --pack`, single read-only `research` Pass 2 stopping early at `0` Blocking.

## Quick Reference

| # | Review Type | Best Run When | Primary Lens |
|---|---|---|---|
| 1 | [General Full Code Review](#1-general-full-code-review) | After any feature PR | Correctness, edge cases, error handling, tests |
| 2 | [Completeness & Testability Deep Pass](#2-completeness--testability-deep-pass) | Before a milestone or release | Low-coverage packages, error paths, hermetic seams |
| 3 | [Security, Tool Fence & Environment Scrubbing Audit](#3-security-tool-fence--environment-scrubbing-audit) | After changing `fence`, `agy`, `web`, or `_mcp-spannercg` | PreToolUse bypass, token scrubbing, web CSRF/XSS, path safety |
| 4 | [Answer-Free Taint Isolation & Judging Integrity](#4-answer-free-taint-isolation--judging-integrity) | After changing `recursion`, `selection`, `judge`, or `library` | Zero grader leaks, fail-closed judge, ungraded `nil` semantics |
| 5 | [Concurrency, SQLite Store & Subprocess Lifecycle Safety](#5-concurrency-sqlite-store--subprocess-lifecycle-safety) | After changing `store`, `procx`, `web`, `schedule`, or `quota` | Races, SQLite WAL/backup safety, subprocess kill/join |
| 6 | [Formal Spec & Oracle Parity Audit](#6-formal-spec--oracle-parity-audit) | After changing `spec/*` or core invariants | Quint/Lean/Dafny parity, `TRACEABILITY.md`, `-tags oracle` |
| 7 | [Harness Surface, Promotion & Budget Cap Invariants](#7-harness-surface-promotion--budget-cap-invariants) | After changing `tree`, `promote`, `library`, or `harnesses/*` | 22,000-byte UTF-8 cap, `NormalizeRel`, admission rules |
| 8 | [GemVM Handoff, Verification & Bundle Integrity](#8-gemvm-handoff-verification--bundle-integrity) | After changing `godev` (`gemvm`, `adapter`, `work`, `integrate`) | Patch verify/scoring, skip semantics, bundle/sidecar safety |
| 9 | [Operational Readiness & CLI/Config UX Review](#9-operational-readiness--cliconfig-ux-review) | After changing `cmd/charness2go` or `internal/config` | 15 CLI commands, `charness.json` validation, exit codes |
| 10 | [Performance, Allocation & Scalability Review](#10-performance-allocation--scalability-review) | On large sweeps, SQLite queries, or MCP proxy | Bounded logs/buffers, query indexes, response trimming |
| 11 | [Maintainability, Modularity & Stdlib-First Boundary](#11-maintainability-modularity--stdlib-first-boundary) | Periodically or before adding packages | `.golangci.yml` `depguard`, clean package boundaries |
| 12 | [Focused Branch Diff Review](#12-focused-branch-diff-review) | Before exporting a branch | Branch diff regressions, race/edge cases, determinism |
| 13 | [Build, Portability & Lint-Blind-Spot Audit](#13-build-portability--lint-blind-spot-audit) | After changing `scripts/ci.sh`, `tools/`, or `.golangci.yml` | Full CI gates, oracle/Quint/Lean/Dafny checks, lint gaps |
| 14 | [Operator Cold-Start, Docs Drift & Devil's Advocate](#14-operator-cold-start-docs-drift--devils-advocate) | Before release or major refactors | Docs/CLI drift, hidden coupling, hardening debt |

---

## 1. General Full Code Review

```text
Perform a thorough general code review of `cine-harness2go`.

Audit:
- Logic correctness, boundary conditions, and error wrapping across `cmd/charness2go` and `internal/*`
- Concurrency safety, context propagation, and hermetic test determinism under `-race`
- Adherence to all Hard Architectural Invariants in `AGENTS.md`

Apply the Reviewer Ground Rules (top of `docs/CODE_REVIEW_PROMPTS.md`).
```

---

## 2. Completeness & Testability Deep Pass

```text
Take a deep pass through `cine-harness2go` focusing on completeness and testability.

Audit:
- Lower-coverage operational packages (`cmd/charness2go`, `internal/fence`, `internal/core/eval`, `internal/web`, `internal/core/store`, `internal/core/selection`)
- Partially wired config fields, CLI flags, error branches, or silent fallbacks
- Missing hermetic unit/regression tests using `internal/bench/testfixture`

Apply the Reviewer Ground Rules (top of `docs/CODE_REVIEW_PROMPTS.md`).
```

---

## 3. Security, Tool Fence & Environment Scrubbing Audit

```text
Perform a Security & Adversarial Threat-Model review of `cine-harness2go`.

Audit:
- Pure-Go `PreToolUse` tool fence (`internal/fence`, `charness2go _fence`) for bypasses, path normalization gaps, or shell-quoting evasions
- Environment secret scrubbing before spawning `agy` or judge subprocesses (`internal/substrate/agy`)
- Local web UI (`internal/web`) CSRF, origin checks, input bounds, and job-log injection; `_mcp-spannercg` proxy bounds

Apply the Reviewer Ground Rules (top of `docs/CODE_REVIEW_PROMPTS.md`).
```

---

## 4. Answer-Free Taint Isolation & Judging Integrity

```text
Audit answer-free taint isolation and fail-closed judging invariants in `cine-harness2go`.

Audit:
- Zero grader scores, rubrics, or verdict markers leaking into refinement, selection, reflection, or experience library (`AssertNoLeakPaths`, `AssertNoGraderVerdicts`, `spec/quint/answer_free.qnt`)
- Failed selections never judged; ungraded/errored evaluations remain `nil` (never silently coerced to `0.0`)
- Fail-closed LLM judge gate (`llm_judge_gate: "fail_first_blocking"`, 600s timeout) and anti-gaming skip rules on hidden tests

Apply the Reviewer Ground Rules (top of `docs/CODE_REVIEW_PROMPTS.md`).
```

---

## 5. Concurrency, SQLite Store & Subprocess Lifecycle Safety

```text
Audit concurrency, SQLite persistence, and subprocess lifecycles across `cine-harness2go`.

Audit:
- SQLite store (`internal/core/store`), WAL concurrency, migrations, and atomic `VACUUM INTO` backups/restores
- Subprocess process-group teardown, timeouts, and stdin/stdout deadlock freedom (`internal/procx`, `internal/substrate/agy`)
- Worker pool cancellation, web job goroutine lifecycles (`internal/web`), and `internal/quota` polling under `-race`

Apply the Reviewer Ground Rules (top of `docs/CODE_REVIEW_PROMPTS.md`).
```

---

## 6. Formal Spec & Oracle Parity Audit

```text
Audit formal specifications and generated Go oracles across `cine-harness2go`.

Audit:
- Parity between `spec/quint/`, `spec/lean/`, `spec/dafny/`, `spec/TRACEABILITY.md`, `internal/oracle/` (`go test -tags oracle ./...`), and production Go packages
- Zero escape hatches (`sorry`, `admit`, `axiom`, `{:axiom}`, `{:extern}`, `{:verify false}`, `assume`, `decreases *`)
- No hand edits to generated `internal/oracle/` files; `check_answer_free_lint.py` coverage

Apply the Reviewer Ground Rules (top of `docs/CODE_REVIEW_PROMPTS.md`).
```

---

## 7. Harness Surface, Promotion & Budget Cap Invariants

```text
Audit editable harness surface rules, lesson promotion, and budget invariants in `cine-harness2go`.

Audit:
- 22,000-byte UTF-8 always-on cap (`AGY_SURFACE`), `NormalizeRel` fixpoint idempotence, and off-surface path rejection (`internal/core/tree`)
- `Library` admission (`modeSucceeded && selSucceeded`) and causal domain isolation (`internal/core/library`, `internal/core/schedule`)
- Promotion filters, rollback safety, and utility tracking (`internal/core/promote`, `internal/core/eval`, `harnesses/*`)

Apply the Reviewer Ground Rules (top of `docs/CODE_REVIEW_PROMPTS.md`).
```

---

## 8. GemVM Handoff, Verification & Bundle Integrity

```text
Audit the `gemvm`, `work`, and `integrate` pipelines in `internal/bench/godev`.

Audit:
- `PackVMDispatch`, `IngestVMOutputs`, `LandVMOutputs`, `VerifyPatch`, and `RunWorkBatch` edge cases
- Bundle unpacking, hidden test patch reset/exclusion, env-gated skip handling vs strict hidden-test scoring, and CI failure diagnostics
- Clean rollback / non-destructive git invariants and `.result.json`/brief cleanup rules

Apply the Reviewer Ground Rules (top of `docs/CODE_REVIEW_PROMPTS.md`).
```

---

## 9. Operational Readiness & CLI/Config UX Review

```text
Review all 15 user commands in `cmd/charness2go` and `internal/config`.

Audit:
- `charness.json` loading, validation, schema parity, and central config install (`~/cine/.config/charness.json`)
- Flag precedence, `--dry-run`, `--json`, `--help`, exit codes, and actionable operator error messages

Apply the Reviewer Ground Rules (top of `docs/CODE_REVIEW_PROMPTS.md`).
```

---

## 10. Performance, Allocation & Scalability Review

```text
Review performance, memory bounds, and SQLite/IO scalability in `cine-harness2go`.

Audit:
- Bounded transcript/log readers, JSON-RPC proxy response trimming, and FTS5 lesson queries
- Unbounded slice growth or quadratic loops across multi-suite eval comparisons and run discovery

Apply the Reviewer Ground Rules (top of `docs/CODE_REVIEW_PROMPTS.md`).
```

---

## 11. Maintainability, Modularity & Stdlib-First Boundary

```text
Review modularity, package boundaries, and dependency hygiene in `cine-harness2go`.

Audit:
- Strict `.golangci.yml` `depguard` compliance (`$gostd`, `golang.org/x/sync`, `modernc.org/sqlite`, self only)
- Clean separation across `cmd/charness2go`, `internal/core/*`, `internal/bench/*`, `internal/substrate/*`, and `internal/web`

Apply the Reviewer Ground Rules (top of `docs/CODE_REVIEW_PROMPTS.md`).
```

---

## 12. Focused Branch Diff Review

```text
Perform a focused review of `git diff main...HEAD` plus all touched callers, callees, and shared invariants in `cine-harness2go`.

Audit:
- Newly introduced regressions, taint leaks, race conditions, or CLI/config drift
- Hermetic regression tests covering every changed path

Apply the Reviewer Ground Rules (top of `docs/CODE_REVIEW_PROMPTS.md`).
```

---

## 13. Build, Portability & Lint-Blind-Spot Audit

```text
Audit build repeatability, `scripts/ci.sh`, `tools/install.sh`, and `.golangci.yml` in `cine-harness2go`.

Audit:
- Full `scripts/ci.sh` coverage (Go build/vet/`-race`, `-tags oracle`, Quint lint/tests, Lean 4, Dafny verify/test, `convergence-queue verify`, `golangci-lint`)
- Environment assumptions (`PATH`, `DOTNET_ROOT`, `GOWORK=off`, `BASH_ENV=`) and lint blind spots

Apply the Reviewer Ground Rules (top of `docs/CODE_REVIEW_PROMPTS.md`).
```

---

## 14. Operator Cold-Start, Docs Drift & Devil's Advocate

```text
Audit cold-start docs (`README.md`, `AGENTS.md`, `docs/PLAN.md`, `docs/SETUP.md`, `docs/WORKLOADS.md`) and run a devil's-advocate design review across `cine-harness2go`.

Audit:
- Docs-to-code drift across CLI commands, `charness.json` keys, suite counts, and formal-spec gates
- Hidden coupling, schema migration risks, and over-defensive dead code

Apply the Reviewer Ground Rules (top of `docs/CODE_REVIEW_PROMPTS.md`).
```

---

## Repeatable Multi-Track Workflow: Convergence Loop (`/swarm`)

Use **Convergence Loop** inside `/swarm` with `convergence-queue` (shared binary from `bdkaizer/cine-tools` reading `docs/review-tracks.json`) to converge selected tracks with **1 dedicated PR per track**.

### Model Tiering (`Neon Medium` + `Hydrogen High`)

| Role | Model | Workspace | Why |
|---|---|---|---|
| **Coordinator** | **`Neon Medium`** | `inherit` | Orchestrates tracks, enforces termination rules, opens wrap-up ledger PR |
| **Track Fixer workers** | **`Neon Medium`** | `share` | Implements fixes + regression tests in isolated working copy |
| **Deep Pass 1 Reviewers** (#3 Security/Fence, #4 Taint/Judge, #5 Concurrency/SQLite, #6 Formal Specs/Oracle, #7 Surface/Promotion, #14 Docs/Devil's Advocate; plus complex escalations) | **`Neon Medium`** | `inherit` (read-only) | Deep cross-file reasoning for taint isolation, tool-fence security, concurrency, and formal-spec parity |
| **Lower-Order Reviewers** (All Pass 2+ convergence checks; Pass 1 of #1 General, #2 Completeness, #8 GemVM/Bundles, #9 CLI/Config, #10 Perf/Alloc, #11 Maintainability, #12 Branch Diff, #13 Build/Portability) | **`Hydrogen High`** | `inherit` (read-only) | Fast, lower-quota verification, test coverage, and pattern/lint checks |

### Execution Modes

| Mode | Concurrency | Best For |
|---|---|---|
| **`standard`** *(default)* | Parallel Pass 1 reviewers and track fixers | Fast multi-PR convergence on disjoint tracks |
| **`quota-saver`** | Sequential (1 active track at a time) | Tight quota budgets or overlapping files |

### Resumable Track Queue (`.convergence-queue.json`)

```bash
# Browse all 14 tracks with default branches and Pass 1 model tiers
convergence-queue list

# Initialize queue, inspect progress, checkpoint updates, or emit ledger wrap-up
convergence-queue init --mode quota-saver 3 4 5
convergence-queue status
convergence-queue next
convergence-queue ledger --session S2 --baseline "main @ <short-sha>"
```

### How to Invoke (Start a New `/swarm` Turn)

```text
/swarm Run a Convergence Loop (mode: standard | quota-saver; optional: fast-flow) on tracks [#X, #Y] from docs/CODE_REVIEW_PROMPTS.md:

1. Pin models cleanly:
   - Coordinator, track fixers (`workspace: "share"`), and Pass 1 deep reviewers (#3, #4, #5, #6, #7, #14; plus complex escalations): `Neon Medium`
   - Lower-order reviewers (all Pass 2+ verification passes, and Pass 1 of #1, #2, #8, #9, #10, #11, #12, #13): `Hydrogen High`
2. Run Pass 1 read-only audits against `main`, then fix verified findings on `review/<slug>` branches, run `BASH_ENV= GOWORK=off bash scripts/ci.sh`, and re-verify via fresh `Hydrogen High` Pass k+1 reviewers until converged (max 5 passes).
3. Consolidate `docs/REVIEW_LEDGER.md` & `docs/REVIEW_BACKLOG.md` once at `ALL_DONE`.
```
