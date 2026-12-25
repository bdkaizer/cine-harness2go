---
name: formal-oracle-impl
description: Read-only formal specification and golden-vector replay rules for repositories with spec/lean, spec/dafny, or *_vectors/*.jsonl.
---
# Formal Oracle Implementation Rules

Applies only when the task touches or tests `spec/lean/`, `spec/dafny/`, or committed golden vector files (`*_vectors/*.jsonl`).

1. **Immutable Specification Oracle:** Treat `spec/lean/**`, `spec/dafny/**`, and committed `*_vectors/*.jsonl` files as strictly read-only. Never edit specifications or hand-patch golden JSONL vectors to turn failing tests green. (Enforced mechanically by the `guard-oracle-fence` `PreToolUse` hook.)
2. **Zero-Runtime Golden Replay:** Replay every committed JSONL golden vector inside standard `go test -race ./...` with zero external Lean or Dafny runtime dependency.
3. **Differential Fuzzing:** When the package uses a live oracle differential fuzzer (`LEAN_ORACLE_BIN`), preserve or extend `Fuzz*Differential` targets so they attach cleanly when `LEAN_ORACLE_BIN` is set and skip gracefully when unset.
4. **Spec Discrepancies:** If a committed golden vector genuinely contradicts domain bounds or schemas, stop and report the exact vector line and mismatch rather than altering the oracle.
