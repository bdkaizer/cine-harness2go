# Workloads, Judging & Pipelines

This guide covers running suites, recursive refinement modes, layered judging, lesson promotion, and the `gemvm` pipeline in `charness2go`. Complete [`docs/SETUP.md`](SETUP.md) first.

## Configured Suites (`charness.json`)

Suites are declared under `suites` in `charness.json` and fall into two families:

### Replay Suites (Suite A)
Time-travel commits packed as offline git bundles with judge-only hidden tests:
- **`cine-replay`** — Replay tasks from `cine-domain` and `cine-tools`
- **`cine-replay-v2`** — 5 commits across binary protocols, HTTP adapters, device drivers, and CLI tools
- **`cine-replay-v3`** — 5 commits across `staged` security/concurrency/sync-bridge, `staged-tools` `PanSweep`, and `cine-tools` SCIP/10 MB guard
- **`cine-replay-v4`** — 5 commits across `staged` concurrency/resilience, `staged-tools` `StageSpot`/`rigcfg`, `cine-tools` `gem-export`, and `cine-harness2go` SpannerCG MCP proxy
- **`cine-replay-v5`** — 5 commits across `cine-tools`, `cine-harness2go` (`pack-workspace`), `cine-fx`, and `staged`
- **`cine-replay-v6`** — 6 Loop 1 (`staged`) and Loop 2 (`cine-fx`) deep-audit bug-fix commits covering 32 fail-first verified bugs

### Greenfield Suites (Suite B)
Offline Go package generation against pinned private modules (`go_proxy_off: true`, `spannercg: true`):
- **`cine-fx` / `cine-fx-v2`** — Greenfield `cine-fx` Go packages built offline against `cine-domain@v0.3.2`
- **`cine-greenfield-v3` / `v4` / `v5`** — Multi-repo greenfield packages across `cine-fx` and `staged`

## Running Refinement, Judging & Reporting

```bash
# 1. Verify suite readiness
charness2go check --suite cine-replay-v6

# 2. Run recursive refinement (parallel or sequential)
charness2go run --suite cine-replay-v6 --k 1 --mode parallel

# 3. Score selected patches (or --bases for base-harness comparison)
charness2go judge --suite cine-replay-v6 --k 1 --mode parallel
charness2go judge --suite cine-replay-v6 --k 1 --mode parallel --bases

# 4. Render summary report
charness2go report --suite cine-replay-v6 --k 1 --mode parallel
```

### Recursion Modes
- **`--mode parallel` (`agg`):** Probes `k` invariant and `k` domain candidates, then produces `k` compositions from shared execution evidence (`R = 4k` rollouts, `P = 3k` proposer sessions).
- **`--mode sequential` (`seq`):** Runs `k` sequential Propose–Probe–Compose rounds carrying the refined harness and monotonic evidence pool forward.
- **Resume & tamper safety:** Re-running the same command resumes completed stages; input or harness tampering invalidates cached runmarks automatically (`spec/quint/runmark.qnt`).

## Layered Judging

Post-hoc evaluation (`charness2go judge`) is strictly isolated from refinement and selection (`answer_free.qnt`):
1. **Deterministic Go verification:** `go test -race`, `go vet`, optional `golangci-lint`, `scripts/ci.sh`, and statement coverage collection.
2. **AST static audit (`static_audit`):** Flags Go anti-patterns (advisory or blocking via `static_audit_mode`).
3. **Optional fail-first LLM judge (`llm_judge` / `fail_first_judge`):** Uses `models.judge` (default `gemini-4-neon-high`, 600s timeout) with `llm_judge_gate: "fail_first_blocking"`; judge errors fail the gate rather than silently passing.

## Evaluation, Promotion & Daily-Driver Pipelines

- **Eval & compare:** `charness2go eval` inspects runs, compares batches against coverage (`min_coverage_pct`) and regression (`max_score_regression_pct`) gates, and extracts candidate lessons.
- **Lesson promotion:** `charness2go promote` filters lessons (`min_score_frac`, `require_ci_pass`, `allowed_verdicts: ["helped"]`, `min_confidence`), enforces the `always_on_budget_bytes` (22,000-byte UTF-8) cap on `./harnesses/cine-base`, and tracks promoted component/lesson utility.
- **Daily-driver workers:** `charness2go work` executes issue batches across target repos, and `charness2go integrate` merges verified branches onto an integration branch and runs `scripts/ci.sh`.
- **End-to-end pipeline:** `charness2go pipeline` chains `check → run/work → judge → eval → promote → integrate → pack-workspace`.

## SQLite Store, `gemvm` & Web UI

- **SQLite (`charness2go db`):** Manages `~/.local/share/cine-harness2go/charness.db` (`migrate`, `status`, `backup`, `restore`, `lessons`), with rolling backups to `db_backup_dir`.
- **Gemini VM handoff (`charness2go gemvm`):** Packs workspace bundles (`pack-workspace`), ingests/verifies `.patch` + `.meta.json` packages from `gemvm.out_dir`, and lands verified branches (`charness2go gemvm land`).
- **Web UI (`charness2go web`):** Launches a local browser UI for inspecting `charness.json`, launching jobs, comparing evals, reviewing `gemvm` runs, and managing promotions.

## Shared Project Ledgers & Mutual Exclusion (`convergence-queue`)

`charness2go` (`work` / `pipeline` / `gemvm`) and `convergence-queue` / `fast-flow-token-saver` are strictly orthogonal and are expected to **never run concurrently on the same repository** — complete and land one before starting the other so branches and project ledgers never collide:

- **Populate (orchestrator):** When preparing a `charness2go` greenfield/work batch, the interactive session reads the target repo's `PLAN.md` (or `docs/PLAN.md`) and `docs/REVIEW_BACKLOG.md` (`## Deferred`) to select work items and verify constraints.
- **Execute (parallel workers):** Keep parallel worker prompts strictly code/test-scoped. Do not instruct parallel `charness2go` workers to edit `PLAN.md`, `docs/REVIEW_BACKLOG.md`, or `docs/REVIEW_LEDGER.md`, avoiding merge conflicts during `charness2go integrate` and keeping replay/eval benchmark diffs clean.
- **Close out (orchestrator):** After `integrate` or `gemvm land`, update the target repo's `PLAN.md` and move resolved backlog items in `docs/REVIEW_BACKLOG.md` to `## Resolved` (citing PR/commit), appending any newly deferred forks to `## Deferred`. *(Single-task, non-batched `gemvm pack` dispatches may explicitly include the ledger update in their prompt when desired.)*
- **Review sessions:** `docs/REVIEW_LEDGER.md` stays dedicated to code-review sessions (`convergence-queue` / `fast-flow-token-saver`), which read the same `PLAN.md` and `docs/REVIEW_BACKLOG.md` files and update `docs/REVIEW_LEDGER.md` & `docs/REVIEW_BACKLOG.md` atomically in their review PRs.
