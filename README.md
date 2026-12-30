# cine-harness2go (`h2go`)

Pure-Go implementation of **Harness²** recursive agent harnessing for Go software engineering, built around the Antigravity CLI (`agy`), formally verified core invariants (Quint, Lean 4, Dafny), SQLite run storage, a local web UI, and an offline Google Drive bundle pipeline (`gemvm`).

## Origin & Attribution

`cine-harness2go` is a proud Go port and domain-specialized extension of Google's original **[Harness²: Recursive Agent Harnessing for an Open World](https://harness2.github.io)** ([arXiv:2610.14224](https://arxiv.org/pdf/2610.14224), licensed under [Apache 2.0](LICENSE)).

The core two-level recursion architecture—**Propose–Probe–Compose** task-level refinement paired with **harnessing-level experience reflection** over an editable eight-component harness—originates directly from the Harness² paper and reference release. This repository re-implements that engine in idiomatic Go (`cmd/h2go` + `internal/core/*`), adds formal verification over the core state machine and validators, and extends it with Go-native judging, lesson promotion, SQLite persistence, and multi-repo delivery workflows.

## Architecture & Harness Components

`h2go` operates over an editable harness tree (`./harnesses/cine-base` or `./harnesses/godev-base`) exposing eight components:

- **Context & policy:** `system.md`, `guardrails.md`, `memory.md`, `skills/`
- **Tool interface:** `tool_guidance.md`, `scripts/` (`.go` / `.sh`)
- **Orchestration & middleware:** `agents/`, `hooks.json`

Core runtime guarantees are formally specified and cross-checked in [`spec/TRACEABILITY.md`](spec/TRACEABILITY.md):

- **`spec/quint/`** — Model-checked concurrency, budget (`R = 4k`, `P = 3k`), resume, causal library isolation, and answer-free taint isolation (`check_answer_free_lint.py`).
- **`spec/lean/`** — Unbounded Lean 4 algebraic proofs (`Harness2/Budget.lean`, `Tree.lean`, `AnonIds.lean`) with zero `sorry`.
- **`spec/dafny/`** — Verified path normalization, surface/hook validation, ledger, and selection kernels translated to build-tagged Go differential oracles (`internal/oracle/`, tested via `go test -tags oracle ./...`).

## Quick Start

Requires **Linux** and **Go 1.27+**. See [`docs/SETUP.md`](docs/SETUP.md) for `agy` CLI setup, `charness.json` configuration, and optional formal-verification toolchains.

```bash
# Build and install h2go + central charness.json config
bash tools/install.sh

# Validate configuration and verify agy, git, go, and bundle readiness
h2go config validate
h2go check --suite cine-replay
```

Run the full local CI gate (formatting, module verification, build, vet, race tests with coverage, Dafny oracle tests, Quint lint, Lean 4 proofs, and optional `dafny`/`quint`/`golangci-lint` checks):

```bash
BASH_ENV= GOWORK=off bash scripts/ci.sh
```

## CLI Commands

| Command | Purpose |
|---|---|
| `pack` | Create a verified standalone git bundle and optional task manifest entry |
| `run` (`run-sweep`) | Run recursive harness refinement (`Propose–Probe–Compose`) over bundled Go tasks |
| `judge` | Score selected patches (or `--bases`) post-hoc into `judged.json` (Go tests, static audit, optional fail-first LLM judge) |
| `report` | Render score and pick-provenance summaries from `judged.json` |
| `work` | Run single or parallel daily-driver Go issue workers sharing a domain library |
| `check` | Verify `agy` CLI, base harness, and manifest bundle readiness |
| `config` | Initialize, install, validate, inspect, or emit schema for `charness.json` |
| `eval` | Inspect runs, compare runs/batches, and extract library lessons |
| `promote` | Filter, stage, validate, apply, or rollback lesson promotions into a target harness |
| `pipeline` | Run end-to-end `check → run/work → judge → eval → promote → integrate → pack-workspace` |
| `integrate` | Merge verified work-batch branches onto one integration branch and run `scripts/ci.sh` |
| `pack-workspace` | Run `gem-pack` (bundles + SCIP) and refresh the local SQLite SpannerCG graph |
| `db` | Manage the SQLite source-of-truth DB (`migrate`, `status`, `backup`, `restore`, `lessons`) |
| `gemvm` | Pack, ingest/verify, land (`ingest + merge + pack`), inspect, and integrate Gemini VM runs |
| `gdrive` (`drive`) | Own & sync Workflow v3 Google Drive assets, bundles, SCIP, patches, and SQLite graph (`land`, `status`, `sync`, `pack`, `export`, `apply`, `graph-sync`) |
| `land` | Smart Workflow v3 land (routes GemVM dispatches to `gemvm land` and Gram patches to `gdrive land`) |
| `node` | Remote work sessions: post/plan/run/cancel tasks via a mailbox and ingest ATIF journals |
| `approve` | Grant, list, or reject out-of-band Tier 2 human approvals for `cine-mcp` |
| `mainline` | Mainline pilot (`cine-tools`): discover ledger tasks, pre-flight, broker dispatch, and merge-gated lesson reconcile |
| `web` | Launch the local web UI for config, jobs, eval comparison, and promotion |
| `help` | Show command list (`h2go help`) or parameter details (`h2go help <command> [subcommand]`) |

See [`docs/WORKLOADS.md`](docs/WORKLOADS.md) for suite definitions, recursion modes, layered judging, lesson promotion, and `gemvm` handoff workflows.

## Citation

If you build on the Harness² recursive harnessing framework, please cite the original paper:

```bibtex
@article{xu2026harness2,
  title   = {Harness$^2$: Recursive Agent Harnessing for an Open World},
  author  = {Xu, Ruiyao and Chen, Yanfei and CuiZhu, Zhongying and Dalvi Mishra, Bhavana and Ming, Yifei and Yu, Han and Han, Rujun and Lee, Chen-Yu and Pfister, Tomas},
  journal = {arXiv preprint arXiv:2610.14224},
  year    = {2026},
  url     = {https://arxiv.org/pdf/2610.14224}
}
```

## License

Licensed under [Apache 2.0](LICENSE), carrying forward the Apache 2.0 license of Google's original Harness² release.
