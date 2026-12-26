# Setup Guide

This guide covers building, installing, configuring, and verifying `cine-harness2go` (`charness2go`) on Linux.

## Prerequisites

### Required
- **Go 1.27+** (`go.mod` targets `go 1.27`; `modernc.org/sqlite` is pure Go, so no C SQLite library is required)
- **Git** (for bundle creation, isolated worktrees, and `gemvm` patch application)
- **Antigravity CLI (`agy`)** on `PATH` for model-backed `run`, `work`, `judge` (LLM judge), and `promote` sessions (see [`spec/agy-cli.lock.md`](../spec/agy-cli.lock.md) for the locked CLI contract)
- **Python 3** (used solely for the Quint answer-free structural linter `spec/quint/check_answer_free_lint.py` and the Lean/Dafny escape-hatch scanners in `scripts/ci.sh`)

### Optional Toolchains
- **`golangci-lint` v2** — enforces `.golangci.yml` (`depguard`, `errcheck`, `govet`, `ineffassign`, `misspell`, `revive`, `staticcheck`, `unused`, `gofmt -s`)
- **Lean 4 (`lake` / `elan`)** — builds unbounded algebraic proofs in `spec/lean/`
- **Dafny** — verifies `spec/dafny/*.dfy` kernels and regenerates `internal/oracle/` via `tools/gen_dafny_oracle.sh`
- **Quint** — runs `quint typecheck` and `quint test` over `spec/quint/harness2_test.qnt`
- **SpannerCG / `gem-pack` / `cine-graph-sync`** — optional cross-repo code-graph indexing and workspace bundle packing configured under `charness.json`

## Build & Install

To build `./charness2go` locally without installing globally:

```bash
GOWORK=off go build -o ./charness2go ./cmd/charness2go
```

To build and install both the binary (`~/cine/.bin/charness2go`) and central config (`~/cine/.config/charness.json`) so `charness2go` can be invoked from any repository:

```bash
bash tools/install.sh
# Optional flags: --copy --bin-dir DIR --config-dir DIR
```

## Configuration (`charness.json`)

All runtime paths, models, suites, verification gates, promotion thresholds, `gemvm` directories, and web UI settings live in `charness.json` (repo root or `~/cine/.config/charness.json`):

```bash
charness2go config validate
charness2go config show
```

Key sections in `charness.json`:
- **`runtime`**: `runs_dir`, SQLite `db_path` (`~/.local/share/cine-harness2go/charness.db`), `db_backup_dir`, `max_concurrency`, `go_proxy_off`, `base_harness`, `models` (`solver`, `proposer`, `selector`, `judge`), and optional `spannercg` / `gopls` settings.
- **`suites`**: Named replay and greenfield Go task suites (see [`docs/WORKLOADS.md`](WORKLOADS.md)).
- **`verify`**: Post-hoc judging gates (`race`, `vet`, `lint`, `ci_script`, `collect_coverage`, `static_audit`, `llm_judge`, `fail_first_judge`, `llm_judge_gate`, `llm_judge_timeout_sec`).
- **`work` & `gemvm`**: Daily-driver worker defaults, `gem-pack` paths, and Google Drive `in_dir`/`out_dir` handoff directories.
- **`eval` & `promote`**: Coverage/regression thresholds and automated lesson-promotion guardrails (`always_on_budget_bytes: 22000`).

> **Environment scrubbing:** Subprocess rollouts and judges strip sensitive host/provider tokens before spawning `agy`, and `charness2go _fence` enforces the pure-Go `PreToolUse` tool fence with zero external interpreter dependencies.

## Verification & Local CI

Run the full CI gate before opening a PR:

```bash
BASH_ENV= GOWORK=off bash scripts/ci.sh
```

Individual optional stages can be toggled via environment variables:
- `SKIP_ORACLE=1` — skip `go test -tags oracle ./...`
- `SKIP_QUINT=1` — skip Quint answer-free lint and `quint` CLI checks
- `SKIP_LEAN=1` — skip Lean 4 escape-hatch audit and `lake build`
- `SKIP_DAFNY=1` — skip Dafny escape-hatch audit and `dafny verify`/`test`
- `SKIP_LINT=1` — skip `golangci-lint`

To check readiness for a specific suite before spending model calls:

```bash
charness2go check --suite cine-replay
```
