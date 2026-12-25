---
name: greenfield-req-eval
description: Explicit 4-phase greenfield Go workflow (Requirements & Design -> Build -> Test -> Eval w.r.t. Requirements) preventing self-correlated blind spots on new packages and multi-requirement features.
---
# Greenfield 4-Phase Engineering Workflow (`Req/Design -> Build -> Test -> Eval`)

Use this skill whenever implementing a greenfield Go package, new subsystem, or multi-requirement feature where no pre-existing test suite catches blind spots.

## Phase 1 — Requirements & Design (Before Writing Code)

Before creating or editing `.go` files, distill the task specification into an explicit **Requirements & Invariants Checklist** (`REQ-1..N`):
1. **Exported API & Wire Contracts:** Exact package path, exported types, method signatures, functional options (`With*`), sentinel errors (`Err*`), and JSON/binary wire layouts. Inspect sibling packages and pinned modules once via `spannercg_explore`, `go_package_api`, or a single batched `go doc` call to verify upstream types and `Validate()` behavior.
2. **State & Concurrency Invariants:** Lock ordering, channel ownership (`sync.Once` close), goroutine join on shutdown, state-machine transition rules (including asymmetric debounce: never trap `Faulted -> Degraded` recovery), and multi-source cache freshness (`UpdatedAt` timestamp comparison, never gating a secondary source behind `!hasPrimary`).
3. **Security & Bounds Invariants:** Upper AND lower bounds on every `int -> int32/int16/uint*` narrowing option (`math.MaxInt32`/`math.MaxUint*`), full C0 + DEL + Unicode C1 (`U+0080..U+009F`) sanitization on formatters/logs, deep-clone isolation across nested pointer/slice/map subfields, and callback option chaining (`WithOn*`).
4. **Negative & Boundary Cases:** Zero values, `nil` receivers/pointers, empty slices, 64-bit integer extremes, concurrent callers under `-race`, and context cancellation.

## Phase 2 — Build

- Implement cleanly and minimally against `REQ-1..N`, activating domain-specific skills from `guardrails.md` (`go-api-options-cloning`, `go-concurrency-shutdown`, `go-security-hardening`, `go-numeric-transforms`, etc.).
- Keep pure domain packages free of OS/network/transport imports and document non-obvious invariants (lock ordering, coordinate/unit math, error semantics) in GoDoc comments.

## Phase 3 — Test (Mapped to `REQ-1..N`)

- Extend or create canonical `*_test.go` files with table-driven, negative, 64-bit boundary, bidirectional mutation-isolation, wrapper-callback-chaining, and `-race` tests explicitly covering every `REQ-i`.
- Assert exact computed values and concrete error sentinels (`errors.Is`/`errors.As`), never presence-only (`!= nil` / `> 0`) or bare `err == nil` checks.
- Run `.agents/bin/scripts__diff_summary` and resolve every `PASS-1 ACTION REQUIRED` item and Layer 2 static anti-pattern advisory (`AP-01..AP-05`) before Pass 2.

## Phase 4 — Eval w.r.t. Requirements

- Before finishing, build an explicit **Requirements Traceability Matrix** verifying every `REQ-i` maps to:
  1. Concrete production implementation (`file:line`), AND
  2. Concrete executable test proof (`Test*` name in `*_test.go`) covering both positive and negative/edge paths.
- Delegate Pass 2 `diff-reviewer` to independently audit the diff + untracked files against `REQ-1..N`, state-machine recovery/freshness traps, and `AP-01..AP-05`.
- Fix all Blocking and unambiguous minor findings (running mandatory Pass 3 if Pass 2 reports `>= 1` Blocking), complete `go-diff-audit`, and pass full-repo `scripts/ci.sh` cleanly after the final edit.
