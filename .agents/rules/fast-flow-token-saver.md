---
trigger: always_on
description: Fast-Flow Token Saver multi-track review and hardening workflow (single warm session, 1 combined batch PR via gem-export -> gem-apply --merge --pack, single read-only research subagent Pass 2, stop after 0 Blocking, unified local SQLite SpannerCG graph).
---

# Fast-Flow Token Saver Mode

Applies whenever the user invokes **"fast flow token saver"** (e.g., *"run tracks #3, #4, #5, #6 in fast flow token saver"*). This is the preferred low-token multi-track review and hardening mode for `cine-harness2go` (strictly orthogonal to `h2go`'s own Harness² refinement engine).

## 1. Single-Session, Zero AGV GUI

- Do **NOT** invoke `/swarm`, spawn `workspace: "share"` copies, or run parallel track fixer workers.
- Do **NOT** call GitHub MCP PR-creation or merge dialogs (`create_pull_request`, `merge_pull_request`).
- Query cross-repo call paths and blast radius via the unified local SQLite SpannerCG graph (`spannercg_explore(projectPath: "/home/wdk/.local/share/cine-graph-all", ...)` on LG Gram; `/tmp/cine-graph-all` on GemVM).
- Deliver the batch through the unified Workflow v3 bundle pipeline (`~/cine/.bin/gem-export --branch review/<slug> --title "..." --paths <explicit-files> --ci-passed --clean` → `h2go land` / `h2go gdrive land` / `~/cine/.bin/gem-apply --merge --pack`, or `h2go gemvm land`). If exporting for manual GitHub review instead of `--merge`, run `~/cine/.bin/gem-apply` (push only) and run `h2go pack-workspace` (bundles + SCIP + `cine-graph-sync`) once merged.

## 2. One Combined Batch Branch & PR

- Run the requested tracks sequentially in one warm session on a single branch (`review/<slug>` off `main`) so overlapping files are edited cohesively with zero merge conflicts.
- Extend each package's canonical `*_test.go` files rather than creating session-named `*_sN_test.go` files.
- Use `convergence-queue` (shared binary from `bdkaizer/cine-tools` reading `docs/review-tracks.json`, when installed) strictly for local checkpointing during the run. Before exporting, record the session summary in `docs/REVIEW_LEDGER.md`, append any genuine design forks to `docs/REVIEW_BACKLOG.md` (`## Deferred`), log Pass 2/3 ROI & `h2go` gap telemetry via `~/cine/.bin/h2go crosscheck record --repo cine-harness2go --branch <branch> --subagents <pass2-id[,pass3-id]> ...`, and remove `.convergence-queue.json*`.
- Never weaken answer-free taint isolation, fail-closed judging, stdlib-first `depguard`, formal-spec hygiene, or hermetic test boundaries without explicit user sign-off.

## 3. 0-Blocking Early Termination (No Redundant Pass 3)

1. **Pass 1 (Warm session):** Audit all requested tracks against `main` (honoring `docs/REVIEW_BACKLOG.md` Ground Rule #10), auto-fix all unambiguous verified `Blocking` and `Actionable Minor` findings with regression tests, and pass full local CI (`BASH_ENV= GOWORK=off bash scripts/ci.sh`).
2. **Pass 2 (Single read-only `research` subagent):** Invoke **one** fresh read-only `research` subagent to audit `git diff main` plus touched callers, callees, and shared invariants.
3. **Termination rule:**
   - **If Pass 2 reports `0` Blocking findings:** Fix any unambiguous `Actionable Minor` findings reported by Pass 2 (with regression tests), re-run `BASH_ENV= GOWORK=off bash scripts/ci.sh` (must exit 0), and **STOP — do NOT run Pass 3**.
   - **Only if Pass 2 reports `>= 1` Blocking finding:** Fix all findings, re-run CI, and spawn one fresh read-only `research` subagent for **Pass 3**.
   - **Hard safety cap:** Maximum 3 passes. If Pass 3 still finds a `Blocking` issue, stop and escalate to the user instead of looping further.
