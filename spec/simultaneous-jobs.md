# Simultaneous Job Selection Constraints Specification (`h2go` Workflow v3)

> **Status:** Authoritative specification (v1) — read on demand when selecting/dispatching concurrent jobs and as the contract for future automated batch planning (`internal/preflight`, `h2go gemvm plan-batch`, and Quint lane-safety invariants).
> **Scope:** All 7 `cine`-family repositories (`cine-dock`, `cine-domain`, `cine-fx`, `cine-harness2go`, `cine-tools`, `staged`, `staged-tools`) across multi-tab Gemini VMs, concurrent single-VM stages (`h2go-vm`), `h2go work`, and `h2go mainline`.

---

## 1. Core Principle: Fail-Closed Partitioning

Given a candidate set of jobs $J = \{j_1, \dots, j_n\}$, two jobs $(j_a, j_b)$ may execute **simultaneously** (in parallel lanes) **if and only if** every Hard Constraint (`SC-01` through `SC-08`) is positively verified.

- **Fail-Closed Default:** Any missing graph data (`preflight.Report.Degraded`), truncated blast radius (`TruncatedFiles > 0` or `TruncatedTestFiles > 0`), unknown file scope (exploratory or greenfield design without concrete target paths/seeds), or uncertain cross-repo dependency **MUST** force serialization into a single ordered lane rather than risking a parallel collision.
- **Priority Order:** Maximize parallelism across **different repositories** first (1 job per repo), and schedule multiple concurrent jobs on the **same repository** only when `SC-02`, `SC-03`, `SC-05`, `SC-07`, and `SC-08` are all explicitly satisfied.

---

## 2. Hard Constraints (MUST Satisfy for Parallel Execution)

### `SC-01` — Workflow Mutual Exclusion per Repository
- Never run a `h2go` implementation/fix job concurrently with a `convergence-queue` / `fast-flow-token-saver` review sweep on the **same repository**.
- Never run two `convergence-queue` review sweeps concurrently on the **same repository** (both rewrite `docs/REVIEW_LEDGER.md` and `docs/REVIEW_BACKLOG.md`).
- Concurrent `h2go` and `convergence-queue` runs on **different repositories** are permitted.

### `SC-02` — Disjoint Production and Test File Blast Radius (Same Repo, Fail-Closed)
- For every pair of same-repo jobs $(j_a, j_b)$, compute each job's blast radius via SpannerCG (`spannercg impact -d 2` / `internal/preflight.Analyze` over seed symbols) unioned with its declared target production and test files:
  $$F(j) = F_{\text{prod}}(j) \cup F_{\text{test}}(j)$$
- Parallel execution requires:
  $$F(j_a) \cap F(j_b) = \emptyset$$
- **Important (Current `preflight.Plan` Gap):** Today `internal/preflight.Plan` joins lanes on non-test `Files` only. Simultaneous jobs MUST additionally verify disjointness over `TestFiles` (`*_test.go` and `testdata/`), because two jobs appending regression tests to the same canonical `*_test.go` file will cause `git am --3way` context conflicts during `h2go land`.
- **Fail-Closed:** If `Degraded == true`, `TruncatedFiles > 0`, `TruncatedTestFiles > 0`, or a job has empty `seeds` and empty `target_files`, all jobs targeting that repo MUST serialize into one lane.

### `SC-03` — Disjoint Shared "Hub" & Registration Files (Same Repo)
Even when symbol impact graphs look disjoint, two jobs targeting the **same repository** MUST NOT run simultaneously if both touch any shared hub, build, routing, or manifest file:
- Dependency & lint configs: `go.mod`, `go.sum`, `.golangci.yml`, `scripts/ci.sh`, `.github/workflows/**`
- CLI / command routers: `cmd/*/main.go`, `cmd/*/cmd_help*.go`
- Shared configs & catalogs: `charness.json`, `docs/review-tracks.json`, `docs/CODE_REVIEW_PROMPTS.md`
- Synced asset registries & mirrored docs: `internal/v3drive/assets/sync-manifest.json`, `internal/v3drive/assets/**`, `docs/v3/**`
- Same Go package rule: Two simultaneous jobs may touch different files inside the **same Go package** *only* if they declare disjoint files (both `.go` and `*_test.go`), do not modify or rename exported/package-level types, interfaces, or function signatures used by the other job, and do not touch shared `init()` or registration tables.

### `SC-04` — Cross-Repo Dependency DAG Ordering
Respect the upstream-to-downstream dependency DAG across the 7 repositories:
1. **`cine-domain` → `{cine-fx, staged, staged-tools}`:** Any job modifying exported vocabulary, types, error sentinels, or JSON schemas in `cine-domain` MUST land, tag `v0.x.y`, and refresh `cine-workspace.tar.gz` (`h2go pack-workspace`) **before** any downstream job in `cine-fx`, `staged`, or `staged-tools` that consumes those changes runs.
2. **`cine-harness2go` → all GemVM jobs:** Any job changing Workflow v3 boot, `h2go-vm`, `h2go-mcp`, or `.patch`/`.meta.json`/`.result.json` contracts in `cine-harness2go` MUST land and sync (`tools/install.sh` + `h2go pack-workspace`) before dispatching GemVM jobs that rely on the new contract.
3. **Independent subgraphs:** Jobs across unrelated repos (e.g., `cine-fx` + `cine-tools` + `cine-dock`), or across `cine-fx` + `staged` + `staged-tools` pinned to an unchanged `cine-domain` tag, have zero DAG edge and may run freely in parallel.

### `SC-05` — Shared Ledger Fence (Same Repo)
- Simultaneous jobs targeting the **same repository** MUST be strictly code/test-scoped: **zero** edits to:
  - `PLAN.md` / `docs/PLAN.md`
  - `docs/REVIEW_BACKLOG.md`
  - `docs/REVIEW_LEDGER.md`
- The orchestrator owns updating `PLAN.md` and `docs/REVIEW_BACKLOG.md` (`## Deferred` → `## Resolved`, citing PR/commit) once the batch lands.
- When running **1 job per repository** across different repositories, each single-repo job *may* explicitly include its own repo's ledger update in its brief if desired.

### `SC-06` — Fresh Base Snapshot & Outbox Non-Overlap
- Run `h2go pack-workspace` before dispatching a simultaneous batch so every target repo's `manifest.json` `head_sha` matches local `origin/main`.
- Check `gdrive/gem/git/out/` before dispatching: if unlanded `.patch` files already exist for repo $R$, either run `h2go land` first (preferred) or verify `SC-02`, `SC-03`, and `SC-05` against every queued patch for repo $R$ so `h2go land` will not conflict on `git am --3way`.

### `SC-07` — Unique Identifiers, Branches, Stage Isolation & Explicit Tab Claim
Every job in a simultaneous batch MUST have:
1. A unique `dispatch_id` (`vm-YYYYMMDD-NNN`, allocated atomically via SQLite `h2go gemvm pack`).
2. A unique `(repo, branch)` pair — never two concurrent jobs on the same branch (`IngestVMOutputs` calls `MarkSupersededDispatches` on matching `(repo, branch)`).
3. An isolated stage working directory (`/tmp/work/<stage-id>`), stage state file (`/tmp/h2go/state/stages/<stage-id>.json`), and per-stage output directory (`/tmp/gem-out/<stage-id>/`).
4. **Explicit tab pinning for Case 1 across multiple Gemini VM tabs:** Launch each concurrent tab with `connect brief <dispatch_id>` (never bare `connect` simultaneously in two tabs, since Google Drive has no atomic compare-and-swap claim lock).

### `SC-08` — Formal Verification & Codegen Isolation (Same Repo)
At most **one** simultaneous job per repository may modify any of:
- `spec/lean/**` (shares `lakefile.lean` and `.lake` build graph)
- `spec/dafny/**` or `internal/oracle/**` (Dafny oracle regeneration rewrites shared Go files)
- `spec/quint/**` or `spec/TRACEABILITY.md` (shared formal model & traceability matrix)

---

## 3. Soft / Operational Constraints (SHOULD Satisfy)

- **`SC-09` — Blast-Radius Size Cap:** Prefer `preflight.Size ∈ {"S", "M"}` (`<= 20` non-test files) for simultaneous jobs. Run `L` (`> 20` files) or repo-wide refactors solo to avoid hidden merge churn and stale-base rebases.
- **`SC-10` — Execution Topology & Resource Cap:** Prefer **1 job per Gemini VM tab** so each `-race` + `golangci-lint` run gets its own container CPU/RAM. If running multiple stages inside one VM, execute `h2go-vm export` (which runs `scripts/ci.sh`) sequentially to avoid OOM/CPU contention.
- **`SC-11` — Self-Contained Acceptance Criteria:** Only include jobs with unambiguous requirements and hermetic local verification (no unresolved architectural forks that require mid-flight human decisions).

---

## 4. Batch Selection Output Schema (For Sessions & Future Automation)

When a session reads this spec to propose or dispatch simultaneous jobs, emit a batch manifest matching this schema before calling `h2go gemvm pack`:

```json
{
  "schema_version": 1,
  "snapshot_manifest_utc": "2026-12-31T08:00:00Z",
  "outbox_pending_checked": true,
  "lanes": [
    {
      "lane_id": 1,
      "parallel_safe": true,
      "jobs": [
        {
          "id": "job-1",
          "repo": "cine-fx",
          "branch": "fix/example-a",
          "base_sha": "abc1234",
          "workflow": "standard",
          "seeds": ["TargetFunc"],
          "target_files": ["pkg/foo/bar.go", "pkg/foo/bar_test.go"],
          "blast_radius_size": "S",
          "touches_hub_files": false,
          "touches_ledgers": false,
          "touches_formal_specs": false,
          "depends_on": [],
          "dispatch_id": "vm-20261231-001",
          "connect_cmd": "connect brief vm-20261231-001"
        }
      ]
    }
  ],
  "serialized_reasons": [
    "job-3 shares pkg/foo/bar_test.go with job-1 (SC-02) -> placed in lane 1 after job-1"
  ],
  "constraints_verified": [
    "SC-01", "SC-02", "SC-03", "SC-04", "SC-05", "SC-06", "SC-07", "SC-08",
    "SC-09", "SC-10", "SC-11"
  ]
}
```

### Dispatch Procedure (Human / Orchestrator Session)
1. Confirm `h2go gdrive status` shows fresh `cine-workspace.tar.gz` and no conflicting patches in `gdrive/gem/git/out/` (`SC-06`).
2. Read target repos' `PLAN.md` and `docs/REVIEW_BACKLOG.md` (`## Deferred`) and run SpannerCG impact queries (`spannercg_explore` / `preflight.Analyze`) for each candidate (`SC-02`).
3. Partition candidates into lanes using `SC-01` through `SC-11` and present the batch manifest above.
4. For each approved job in a parallel wave, run `h2go gemvm pack --repo <repo> --branch <branch> --pr-title "<title>" --prompt "..."` (keeping parallel same-repo prompts strictly code/test-scoped per `SC-05`).
5. Launch one Gemini VM tab per parallel job using its explicit `connect brief <dispatch_id>` command (`SC-07`).
6. Once tabs complete, run `h2go land` on the LG Gram and update `PLAN.md` / `docs/REVIEW_BACKLOG.md` once in the orchestrator.

---

## 5. Future Development Roadmap (Phase 2 Automation Targets)

This spec is designed to map 1-to-1 into automated Go + formal verification enforcement in a subsequent phase:
1. **`internal/preflight` upgrade:** Extend `preflight.Plan` to union `TestFiles`, check `TruncatedTestFiles > 0`, classify hub files (`SC-03`), validate formal-spec exclusivity (`SC-08`), and accept cross-repo DAG edges (`SC-04`).
2. **`h2go gemvm plan-batch` / `pack --batch`:** Accept a batch JSON file, evaluate `SC-01..SC-08` automatically against SpannerCG + `gdrive/gem/git/out/` + SQLite active dispatches, reject/serialize violations fail-closed, and emit all `vm-*.md` briefs + tab launch commands atomically.
3. **Formal specification (`spec/quint/`):** Prove the lane-partition safety invariant (`forall l1 != l2, j1 in l1, j2 in l2: disjoint(F(j1), F(j2)) && no_hub_collision && no_dag_edge && unique_repo_branch`) and add conformance tests alongside `spec/TRACEABILITY.md`.
