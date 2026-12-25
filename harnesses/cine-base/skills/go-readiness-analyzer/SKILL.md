---
name: go-readiness-analyzer
description: Practitioner rules and -race verification matrix for deterministic read-only Go preflight/readiness analyzers validating domain documents against a live state registry.
---
# Go Read-Only Preflight & Readiness Analyzer Practitioner Guide

Use this skill whenever implementing or modifying a deterministic, read-only Go preflight or readiness analyzer that validates domain documents against a live state/device registry and renders structured JSON and sanitized text reports.

## 1. Analytic Move — Reconcile Validators, Capability Predicates & Runtime Parity First

Before writing analyzer code or test fixtures:
1. **Inspect domain validators' source implementations (`go doc -src` / `read_file`):** Read the actual single-document and cross-document `Validate()` bodies rather than only their signatures. Check whether cross-document validation re-runs single-document `Validate()` internally, which empty/zero-value documents pass `Validate()`, and whether a validator returns on the first error while iterating caller-ordered slices.
2. **Match live runtime orchestrator/dispatcher resolution:** Read the execution/dispatch layer alongside the registry so lookup chains (action -> target spec -> sub-item -> bound entity -> effective capability/mask) in preflight match runtime semantics instead of diverging.
3. **Reuse shared domain capability and mask helpers:** Delegate capability predicates and mask/fallback planning to existing domain helpers rather than re-implementing mode switches or bitmask defaults.
4. **Build a Finding Contract table:** Map every required finding code to its trigger condition, option-controlled severity (`Info`/`Warning`/`Error`), populated identifier fields, and whether it flips `Ready` (`ErrorCount == 0`).

## 2. Decision Rules — Analyzer & Report Invariants

1. **Isolate document validation findings and keep validation order-independent:**
   - Reject missing required inputs with the specified exported sentinel errors before reading registry state.
   - Validate each provided document independently into its own finding code. When single-document `Validate()` iterates caller slices and returns on the first failure, validate a shallow copy with canonically sorted slices so the emitted validation message is independent of caller slice order.
   - Run cross-document validation **only when both documents are non-nil and both individual validations succeeded**, preventing errors in one document from being misattributed to the other.
2. **Preserve read-only non-mutation and handle partial-document modes accurately:**
   - Never sort or modify caller-owned slices or registry state in place; clone slices before sorting.
   - Populate report identity fields from the primary document when present, falling back to the secondary document when the primary is `nil`.
   - For global bound-capability policies (e.g., requiring at least one bound entity with a capability): evaluate against the primary document's bindings when present, and against live registry bindings when running in partial-document mode (primary `nil`). Never silently disable the policy in partial mode, and never emit a false failure when matching bound entities exist in the registry.
3. **Evaluate entity readiness, telemetry, and runtime fallback chains consistently:**
   - Use domain capability predicates rather than ad-hoc kind checks for readiness flags and mismatch findings.
   - Treat missing live state/telemetry (`ok == false`) under the same option-controlled severity as explicit offline state.
   - Gate hardware/capability-specific telemetry checks (e.g., fault/lock flags) on the applicable capability predicate.
   - Validate standalone references even when optional target IDs on an action/item are empty.
   - Mirror runtime lookup fallbacks: prefer active-plan specs over base-document specs (falling back to the base spec when a referenced sub-item is absent from the plan), resolve explicit bindings first or fall back to the registry's default/focus target when unset, and check capability requirements strictly against the effective planned mask returned by the shared domain helper.
4. **Guarantee byte-for-byte determinism, JSON cleanliness, and full terminal sanitization:**
   - Sort readiness rows by primary ID ascending and findings by severity descending (`error > warning > info`), then code, identifier fields, and message ascending; derive `ErrorCount`, `WarningCount`, `InfoCount`, and `Ready = ErrorCount == 0` from the final list.
   - In JSON report marshalers, normalize `nil` slices to empty slices (`[]`, never `null` or omitted) and configure `json.NewEncoder` with `SetEscapeHTML(false)` and deterministic indentation.
   - In human-readable text summaries, sanitize **every** interpolated string field by replacing ASCII C0 controls (`< 0x20`), DEL (`0x7f`), **and C1 controls (`0x80..0x9f`, e.g., `\u0085`, `\u009b`)** with spaces so untrusted names, IDs, or error messages cannot inject newlines or 7-bit/8-bit terminal escape sequences.
5. **Respect package purity and cross-compilation boundaries:**
   - Keep pure analyzer packages free of OS, network, wire, transport, and surface imports (stdlib + domain + registry packages only) so `CGO_ENABLED=0` multi-OS builds and repo purity checks pass cleanly.

## 3. Verification Matrix (Cover in Pass 1 with `-race`)

Confirm `-race` table-driven tests verify every contract branch:
- **Sentinels & document validation isolation:** Missing-dependency sentinels; invalid primary + genuinely invalid secondary document (using a field that actually fails single-document `Validate()`) emitting both codes; invalid primary + valid secondary emitting **only** the primary error; valid primary + cross-document mismatch emitting the secondary error.
- **Bindings, telemetry & capability policies:** Happy-path ready state; unbound targets; capability mismatches; global bound-capability policies enabled/disabled in both full-document and partial-document modes (with and without matching live registry bindings); fault/halt flags on capable vs non-capable entities; missing telemetry vs explicit offline state under strict vs non-strict options.
- **Actions, references, fallbacks & masks:** Default/full vs selective masks (confirming unrelated capability findings are not emitted); fallback option enabled (`Info`) vs disabled (`Error`); missing sub-item and secondary-to-primary spec fallback; unset explicit binding resolving via registry default/focus target; missing standalone references even without a primary target ID; partial-document mode with non-empty actions.
- **Determinism, non-mutation & live-registry `-race` safety:**
  - Call the analyzer with 2+ unsorted input slices and tie-breaking findings (same severity/code differing by each identifier field); assert caller slices retain original order and shuffled/repeated calls produce byte-for-byte identical JSON and text output (including when validation errors are present).
  - Run concurrent analyzer goroutines against a shared live registry undergoing concurrent telemetry, binding, and state updates under `-race`.
- **Formatting & sanitization:** Text summary for both `READY` (including empty document ID) and `NOT READY` states verifying `\r`, `\n`, `\x1b[31m`, `\x7f`, `\u0085`, `\u009b` are stripped across all interpolated fields; JSON marshaling preserving `<`, `>`, `&` (`SetEscapeHTML(false)`) and encoding `nil` slices as `[]`.
