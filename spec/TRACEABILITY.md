# Phase 0 Formal Verification Traceability Matrix

This matrix maps every Phase 0 formal specification, model-checked invariant, Lean 4 theorem, and Dafny kernel contract to its target Go package and verification test in Phases 1–3.

---

## 1. Quint State-Machine & Concurrency Invariants (`spec/quint/`)

| Invariant / Check | Formal Location | Guarantee | Go Package | Go Test / Conformance Target |
|---|---|---|---|---|
| `BudgetIdentityAgg` | `recursion_agg.qnt`, `harness2.qnt` | Completed `agg` run records `R = 4k`, `P = 3k`, distinct labels per kind, and `totalTransportCalls` (`spentCalls`) `∈ [0, 12k]` (`0` allowed for cached runs). | `internal/core/recursion`, `internal/core/ledger` | `TestRunParallelBudgetIdentity` (Phase 2), `TestQuintITFConformance` (Phase 2) |
| `LedgerOrderIndependent` | `recursion_agg.qnt`, `harness2.qnt` | Arbitrary out-of-order width-2 completion drains into the identical canonical ledger sequence. | `internal/core/recursion` | `TestParallelDrainDeterminismStress` (`-race`, Phase 2) |
| `PhaseOrdering` & `WidthBoundAgg` | `recursion_agg.qnt`, `harness2.qnt` | At most `PHASE_WIDTH = 2` workers active per phase; no `agg` composition starts before all `2k` candidate rollouts finish. | `internal/core/recursion` | `TestPhaseBarrierAndConcurrencyCap` (Phase 2) |
| `BudgetIdentitySeq` | `recursion_seq.qnt`, `harness2.qnt` | Completed `seq` run records `R = 4k`, `P = 3k`, distinct canonical labels `[inv_t, dom_t, c_t]`. | `internal/core/recursion` | `TestRunSequentialBudgetIdentity` (Phase 2) |
| `CheckpointChain` & `EvidenceMonotone` | `recursion_seq.qnt`, `harness2.qnt` | Round `t` proposals/composition inherit fallback `tree(c_{t-1})` (`base` at `t=1`) and pool grows monotonically by 3 per round. | `internal/core/recursion` | `TestSequentialCheckpointInheritanceAndPool` (Phase 2) |
| `stageRetryBoundInv` & `stageFallbackDeterministicInv` | `stage.qnt` | At most 2 stage attempts × 2 transport tries; `stageAttempts ∈ [1, 2]` tracked separately from `totalTransportCalls ∈ [0, 4]` (0 if cached); double validation failure inherits `fallbackTree` with `executionFailed = false`. | `internal/core/recursion` | `TestStageValidationRetryAndFallback` (Phase 2) |
| `stageRetrySeesRejectedInv` | `stage.qnt` | Attempt 1's rejected on-surface edits remain in `context/harness/` for attempt 2 (parity with #33). | `internal/core/recursion` | `TestStageRetryPreservesRejectedEdits` (Phase 2) |
| `stageTransportFailMarksInv` | `stage.qnt` | Exhausting transport attempts aborts stage immediately, inherits fallback, and sets `executionFailed = true` (#110). | `internal/core/recursion`, `internal/core/proposer` | `TestProposerTransportOutageMarksPartial` (Phase 2) |
| `ModeIsolation` & `CausalIsolation` | `schedule.qnt`, `harness2.qnt` | `library/<mode>/<domain>` never shares entries across modes/domains; `Retain` prunes library to tasks `< t` before task `t` runs. | `internal/core/library`, `internal/core/schedule` | `TestLibraryCausalPrefixAndModeIsolation` (Phase 1 & 2) |
| `ExperienceGate` | `schedule.qnt`, `harness2.qnt` | `NO_ENTRY` or failed selection/reflection never writes to `Library`, including across resume replay. | `internal/core/library`, `internal/core/schedule` | `TestNoEntryExcludedFromLibraryOnResume` (Phase 2) |
| `StaleSelectionCleared` & `StatusSound` | `schedule.qnt`, `harness2.qnt` | Re-run mode failure or `base-failed` clears stale `selections[mode].ok` (#82); `status == "ok"` iff every requested mode & selection succeeded. | `internal/core/schedule` | `TestFailedRerunClearsStaleSelections` (Phase 2) |
| `TrivialSelection` | `schedule.qnt`, `harness2.qnt` | At `k = 1`, single delivered final uses `TrivialSelection` without invoking selector CLI session. | `internal/core/selection`, `internal/core/schedule` | `TestTrivialSelectionAtK1NoSelectorCall` (Phase 1 & 2) |
| `RunmarkSound` & `ScheduleResumeSound` | `runmark.qnt`, `schedule.qnt` | Mid-run crashes, missing artifacts, version mismatches, input edits (#76), or harness tampering invalidate reuse. | `internal/core/runmark`, `internal/core/schedule` | `TestRunmarkTamperInvalidation`, `TestDemoResumeAndTamper` (Phase 1 & 2) |
| `AnswerFree` & `judgeAfterSelectionInv` | `answer_free.qnt`, `check_answer_free_lint.py` | Zero grader taint reaches refinement/selection/reflection/library; failed selections are never judged; new selection generation invalidates old grade (#45). | `internal/core/evidence`, `internal/core/judge` | `TestTripwireRejectsGraderVerdicts`, `TestFailedSelectionNeverJudged`, `TestJudgeMergeSameSelectionOnly` (Phase 2 & 3) |

---

## 2. Lean 4 Unbounded Algebraic & Combinatorial Proofs (`spec/lean/`)

| Theorem | File | Proven Statement (all `k ≥ 1`, zero `sorry`) | Go Package | Go Property / Unit Test |
|---|---|---|---|---|
| `agg_R`, `agg_P`, `seq_R`, `seq_P` | `Harness2/Budget.lean` | `(aggRollouts k).length = 4*k`, `(aggSessions k).length = 3*k`, `(seqRollouts k).length = 4*k`, `(seqSessions k).length = 3*k`. | `internal/core/ledger` | `TestCanonicalSchedulesAllK` (`k = 1..64`, Phase 1) |
| `agg_nodup`, `seq_nodup` | `Harness2/Budget.lean` | Rollout and session label lists have no duplicates for arbitrary `k`. | `internal/core/ledger` | `TestCanonicalSchedulesNoDup` (Phase 1) |
| `attempts_not_counted` | `Harness2/Budget.lean` | Per-stage retry counts `a_i ∈ {1,2}` do not change session count `P = 3k`. | `internal/core/ledger` | `TestLedgerAttemptsSeparateFromSessionCount` (Phase 1) |
| `apply_nil`, `untouched_inherited` | `Harness2/Tree.lean` | Empty edit sequence is identity; any path `q ∉ touched es` retains `lookup t q` after `apply t es`. | `internal/core/tree` | `TestWriteReadTreePreservesUntouched` (Phase 1) |
| `stage_deterministic`, `fallback_identity`, `retry_sees_rejected` | `Harness2/Tree.lean` | Pure stage transitions are deterministic, return `fallback` iff `fellBack`, and pass rejected `t1` into attempt 2. | `internal/core/recursion` | `TestStageDeterminismAndRetryCarryOver` (Phase 2) |
| `safe_preserved`, `cap_preserved` | `Harness2/Tree.lean` | Path safety holds across safe edits; UTF-8 byte cap (`≤ cap`, Decision D3) is preserved across accepted edits and fallbacks. | `internal/core/tree` | `TestTreeByteCapAndPathSafetyProperty` (Phase 1) |
| `anonId_injective`, `anonId_surj_nonempty_upper` | `Harness2/AnonIds.lean` | Bijective base-26 `anonId : Nat → [A-Z]+` (`0 ↦ A, 25 ↦ Z, 26 ↦ AA`) is a total bijection onto non-empty uppercase ASCII strings. | `internal/core/selection` | `TestAnonIDGoldenAndBijectionProperty` (Phase 1) |
| `assignIds_bij` | `Harness2/AnonIds.lean` | Pairing `anonId 0..n-1` with any permutation of `Nodup` candidate labels produces duplicate-free keys and values of size `n`. | `internal/core/selection` | `TestAssignIDsBijectivity` (Phase 1) |
| `fallback_in_pool` | `Harness2/AnonIds.lean` | Deterministic lexicographic fallback always returns an element of `pool` when `pool ≠ []`. | `internal/core/selection` | `TestSelectionFallbackInPoolProperty` (Phase 1) |

---

## 3. Dafny Verified Kernels & Differential Oracles (`spec/dafny/`)

| Verified Method / Function | File | Postcondition Contract (`ensures`) | Go Package | Go Test & Fuzz Target (`-tags oracle`) |
|---|---|---|---|---|
| `PathNorm.NormalizeRel` & `NormalizeRelIdempotent` | `PathNorm.dfy` | Rejects iff leading `/` or `..` segment after `\`→`/` + trim; output has no `\`, no outer `/`, no `..` segment, and is idempotent on canonical paths. | `internal/core/tree` | `TestNormalizeRelGolden`, `FuzzNormalizeRelVsDafnyOracle` (Phase 1) |
| `SurfaceSpecMod.IsAllowed` & `ValidateTree` | `Surface.dfy` | `errs == []` guarantees `IsAllowedNormalized`, UTF-8 byte cap (`22,000` on `AGY_SURFACE`), skill frontmatter + always-on trigger, subagent frontmatter + reserved-name exclusion, Python syntax ok, and script-ref existence. | `internal/core/tree`, `internal/substrate/agy` | `TestValidateTreeGolden`, `TestAgySurfaceValidator`, `FuzzValidateTreeVsDafnyOracle` (Phase 1 & 3) |
| `HooksSpec.ValidateAgyHooks` | `Hooks.dfy` | `errs == []` guarantees unique valid hook names, no `harness2-` reserved prefix, known `agy` events, grouped tool matchers vs flat lifecycle handlers, timeout `∈ [1,600]`, and existing tree-local Python script targets. | `internal/substrate/agy` | `TestValidateAgyHooks`, `FuzzValidateAgyHooksVsDafnyOracle` (Phase 3) |
| `LedgerSpec.Ledger.AssertIdentity` | `Ledger.dfy` | Append-only `Rollout`/`Session` transitions; `AssertIdentity() <==> NoDup(R) ∧ NoDup(P) ∧ |R| == 4k ∧ |P| == 3k`. | `internal/core/ledger` | `TestLedgerIdentity`, `FuzzLedgerVsDafnyOracle` (Phase 1) |
| `SelectionSpec.BuildPool`, `ParseChoice`, `Fallback` | `Selection.dfy` | `BuildPool` partitions candidates disjointly; `ParseChoice` **never** returns an unmapped ID (`Some(v) ==> v ∈ idMap.Values`); `Fallback(pool) ∈ pool`. | `internal/core/selection` | `TestParseChoiceNeverUnmapped`, `FuzzParseChoiceVsDafnyOracle` (Phase 1) |

---

## 4. Empirical CLI Contract Lock (`spec/agy-cli.lock.md`)

| Locked Contract | Section in `agy-cli.lock.md` | Go Package | Go Test Target |
|---|---|---|---|
| Headless flags, exit codes (`0, 1, 3`), `AGY_ERROR` stderr trailer | §1 | `internal/substrate/agy`, `internal/core/proposer` | `TestAgyRunnerExitCodesAndErrors` (Phase 2 & 3) |
| `--output-format json` + `--json-schema` `structured_output` precedence | §2.1 | `internal/core/proposer` | `TestAgyChannelStructuredSelection` (Phase 2) |
| Multi-transcript subagent token sum & `PLANNER_RESPONSE.model` guard | §3.1–3.3 | `internal/substrate/agy`, `internal/core/proposer` | `TestMultiTranscriptUsageAndModelGuard` (Phase 2 & 3) |
| Recoverable `GENERIC` tool errors vs fatal `ERROR_MESSAGE` session errors | §3.2 | `internal/core/proposer` | `TestAgySessionErrorBoundary` (Phase 2) |
| `GEMINI.md` 24,000-byte hard install check & `.agents/` mapping | §4 | `internal/substrate/agy` | `TestAgyMaterialiseByteCapAndLayout` (Phase 3) |
| Global `harness2-tool-fence` `PreToolUse` deny, `BypassSandbox` rewrite, and post-hoc transcript audit | §5.1–5.2 | `internal/substrate/agy` | `TestAgyToolFenceAndPostHocAudit` (Phase 3) |
| `agy usage --json` 5-hour pause & weekly clean-stop quota policy | §6 | `internal/quota` | `TestQuotaPollerPauseAndCleanStop` (Phase 3) |

---

## 5. Intentional Divergences from Python Reference

Where the Go specs deliberately tighten or diverge from the Python reference implementation, the decision is recorded below so parity tests do not misclassify intentional differences as regressions:

| Topic | Python Reference | Formal Spec / Go Contract | Rationale |
|---|---|---|---|
| **Always-on cap units** | `tree.py:350` checks `len(body) <= cap` (Unicode code points / chars). | `Surface.dfy` and `Harness2/Tree.lean` check **UTF-8 byte size** (`≤ 22,000` on `AGY_SURFACE`, `24,000` on OpenCode, `8,000` on Codex). | Decision D3: `agy`'s hard rule limit (`GEMINI.md` 24,000 bytes) is measured in UTF-8 bytes, not characters. |
| **`Library` admission gating** | `schedule.py:578,608` gates `reflect_adoption()` and `mode_lib.add()` on `sel.ok` only (even if `r.ok == False` due to `execution_failed`). | `schedule.qnt` (`experienceGateInv`) requires **`modeSucceeded && selSucceeded`** before writing to `Library`. | Prevents partial/failed-execution modes from polluting the persistent cross-task experience library. |
| **Legacy `inputs=None` / missing `harness_fingerprint` resume** | `runmark.py:149-159` and `schedule.py:409,452-454` allow resuming markers with no `inputs` key or summaries with no `harness_fingerprint`. | `runmark.qnt` and `schedule.qnt` require strict non-empty equality of `inputsFp` and `harnessFp` on reuse. | Greenfield Go runs always write both fingerprints; dropping legacy bypasses closes silent stale-reuse windows. |
| **Hooks schema** | `tree.py:216-251` validates the Claude-Code/Codex nested `{"hooks": {"<Event>": [...]}}` schema. | `Hooks.dfy` validates the `agy` flat named-hook schema (`hooks.json`), rejects shell metacharacters, and strips trailing CLI args before script lookup. | `agy` is the primary Go target substrate; Codex hooks parity is out of scope for `Hooks.dfy`. |
| **Answer-free enforcement** | `context.py:429-518` is a best-effort substring tripwire restricted to `_MARKER_SCAN_SUFFIXES`. | `answer_free.qnt` models an exact information-flow taint lattice. | The Go port keeps both architectural separation (never reading grader outputs) and the substring tripwire as defense-in-depth. |
| **`attempts` in ledger** | `recursion.py:205,210` sums non-cached transport calls (`spent_calls ∈ [0, 4]`, `0` when cached) into `Stage.attempts` and records that in the ledger. | Reconciled in `stage.qnt`, `recursion_agg.qnt`, `recursion_seq.qnt`, and `Ledger.dfy`: `stageAttempts ∈ [1, 2]` is separate from `totalTransportCalls ∈ [0, 4]`, ledger records `totalTransportCalls`, and `Ledger.Session` allows `attempts == 0`. | Matches Python's actual `session_attempts` ledger accounting while preserving the stage retry bound invariant. |
| **`normalize_rel` fixpoint** | `tree.py:82-89` (HEAD, unmodified) checks for `/`-prefix and `..` once, *before* stripping `./` and `/`, so `"./ /etc/passwd"` → `" /etc/passwd"` and `"./ ./foo/"` → `" ./foo"` (not idempotent). Uses Unicode `str.strip()`. | `PathNorm.dfy` / `tree.go:NormalizeRel` iterate trim → escape-check → strip until fixpoint: `"./ /etc/passwd"` is rejected, `"./ ./foo/"` → `"foo"`, and output is provably idempotent. Trims ASCII whitespace only (`" \t\n\r"`). | Required for the Dafny idempotence/no-escape proof. Python reference left pristine (a Phase 0 back-port to `tree.py` was reverted 2026-12-20). Goldens regenerated from pristine Python are byte-identical (no golden input exercises the divergence); the Go-only cases are asserted explicitly in `TestNormalizeRelGolden`. |
| **Fail-closed `WriteTree` & `Validate` on off-surface keys (M1)** | `tree.py:write_tree` and `tree.py:validate` write or ignore off-surface dictionary keys once loaded in memory (relying on `read_tree` to strip them earlier). | `tree.go:WriteTree` pre-validates every key with `NormalizeRel` + `IsAllowed` before touching `dest`, and `tree.go:Validate` rejects off-surface keys directly. | Defense-in-depth so programmatic callers can never materialize or validate off-surface paths on disk. |
| **Summary error deduplication (M2)** | `schedule.py:_write_summary` preserves duplicate error strings across multi-mode partial updates. | `schedule.go:writeSummary` deduplicates `Errors` while preserving insertion order. | Keeps `summary.json` diagnostics concise across resumed/retried mode runs. |
| **Leak-glob `./` prefix stripping (M3)** | `context.py` uses `pat.lstrip("./")`, which strips any leading combination of `.` and `/` characters (e.g. `".hidden"` → `"hidden"`). | `evidence.go:MatchesLeakGlob` uses `strings.TrimPrefix(..., "./")`. | Avoids corrupting dotfile leak globs like `".env"` or `".secret*"` while preserving Python `fnmatchcase` semantics. |
| **Extra `AssertNoLeakPaths` in `RunSelection` & path containment** | `selection.py:run_selection` runs `assert_no_grader_verdicts` on `root` and copies `deliverable_assets` by basename. | `selection/orchestrate.go:RunSelection` runs both `AssertNoLeakPaths` and `AssertNoGraderVerdicts`, and validates `DeliverableImages`/`DeliverableAssets` containment inside `EvalSymlinks(runDir)` against `LeakGlobs` before basename flattening. | Prevents symlink or directory-scoped answer-key escapes via deliverable asset/image lists. |
| **Strict string `command` in Codex/Claude hooks & minor polish (L2, L5–L8)** | `tree.py` coerces non-string `command` values via `str(...)` in nested `{"hooks": ...}` blocks and differs slightly in minor diagnostic phrasing / float rounding helpers. | `tree.go` requires `command` in hook entries to be a JSON string with non-whitespace content, uses idiomatic Go formatting/CLI flag aliases (`--modes`/`--mode`), and clips strings on UTF-8 rune boundaries. | Idiomatic Go type safety (Decision D5) without affecting canonical prompt, trajectory, or schedule semantics. |
