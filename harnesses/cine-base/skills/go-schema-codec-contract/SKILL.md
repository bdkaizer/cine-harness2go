---
name: go-schema-codec-contract
description: Practitioner contract for Go strict JSON codecs (UnmarshalJSON/MarshalJSON), Draft 2020-12 JSON Schema parity, marshal-valid invariants, and lockstep/fuzz test verification.
---
# Go Strict JSON Codec & JSON Schema Parity Contract

Use this skill whenever implementing or modifying Go domain entities, custom `MarshalJSON`/`UnmarshalJSON` codecs, or Draft 2020-12 JSON Schema contract tests.

## 1. Analytic Move — Reconcile Structs, `Validate()`, and Schemas First

Before writing codec code or test payloads:
1. Read the target Go struct, every nested struct it references (including sibling files), and the corresponding JSON Schema (including `$defs`) — never guess wire tags or field names from memory.
2. Build a field matrix (`Go field` x `json tag` x `required/optional` x `JSON type` x `sentinel error`) and verify every property against `"required"`, `"properties"`, `"uniqueItems"`, and `"additionalProperties": false`.
3. Inspect existing schema contract tests (`schema_contract_test.go` or equivalent): note any closed JSON Schema keyword subset enforced by custom parsers (never emit unsupported keywords like `"format"` into a schema decoded with `DisallowUnknownFields()`), and remove any legacy external `dec.DisallowUnknownFields()` wrapper once an entity implements `UnmarshalJSON` directly so contract tests exercise `json.Unmarshal` directly.
4. Check repository import fences (e.g., pure-kernel packages forbidding `io` or `os` imports in non-test files).

## 2. Decision Rules — Strict Go `UnmarshalJSON` & Marshal-Valid Parity

- **Syntax and trailing tokens without `io`:** Check `if !json.Valid(data)` first and return `json.Unmarshal(data, &syntaxCheck)` (standard `*json.SyntaxError`). This rejects empty/whitespace input, malformed JSON, and trailing non-whitespace tokens while permitting trailing whitespace — with zero `io` import.
- **Top-level object streaming (`dec.Token()` + `for dec.More()`):** Do NOT decode a strict top-level object solely into a `wire` struct or `map[string]json.RawMessage`, because Go struct decoding silently treats top-level `null` as a no-op, matches keys case-insensitively, and lets duplicate keys overwrite an earlier `null` (`{"id":null,"id":"s1"}`).
  - Instead, stream top-level keys with `json.NewDecoder(strings.NewReader(string(data)))`:
    1. Require opening `json.Delim('{')`; reject top-level `null`, arrays, and primitives.
    2. Loop `for dec.More()`, read each string key and `json.RawMessage` value.
    3. Match `key` with an exact case-sensitive `switch`, rejecting unknown or wrong-case keys.
    4. Immediately reject `null` on every occurrence (returning the required sentinel for required keys, or an explicit error for non-null optional keys) so duplicate-key `null` cannot slip past.
    5. Verify the closing `json.Delim('}')`.
- **Bounded integers & `[]uint8` integer arrays:** Decode bounded integer fields through `int64` so overflow and out-of-range values both wrap the domain sentinel error; reject explicit `0` when the schema requires `minimum: 1`. For `[]uint8` fields specified as JSON integer arrays (not Base64), implement `MarshalJSON`/`UnmarshalJSON` via `[]uint16`/`[]int` bounds checks.
- **Nested structs and `[null]` array elements:** Decode nested structs with `DisallowUnknownFields()`. Decode optional slices of structs (`[]T`) via `[]*T` and reject any `nil` element so `[null]` never silently decodes into `[]T{{}}`.
- **Constrained optional strings:** When a schema constrains an optional string with `minLength: 1` or `pattern: "\\S"`, reject explicit `""` or whitespace-only values when the key is present in JSON (even when `Validate()` treats an omitted empty string as absent).
- **Marshal-valid guarantee (`omitzero` vs. required):** Every Go value where `Validate() == nil` MUST marshal via `json.Marshal` to JSON passing its schema. Whenever a nested value type `T` permits its zero value for an `omitzero` optional field, any parent embedding `T` as a *required* field must reject zero `T` in the parent's `Validate()`.
- **Atomic receiver preservation:** Decode into a fresh local `out` value and assign `*dst = out` ONLY as the final statement after all checks succeed.
- **Crash-resilient bounded NDJSON logs:** When reading append-only NDJSON journals/capture logs that may contain truncated or oversized corrupt lines, use a `bufio.Reader.ReadLine()` loop capped at `1 MiB` (not `bufio.Scanner`, which aborts the whole stream on `bufio.ErrTooLong`), recording oversized/corrupt 1-based line numbers in a `RecoveryReport` while continuing to recover subsequent valid records.

## 3. Verification Matrix

Before finishing, verify tests cover:
1. **Strict parity unit tests** (both `json.Unmarshal` and direct `v.UnmarshalJSON` against a pre-populated receiver asserting `reflect.DeepEqual` preservation on error):
   - Minimal & fully populated round-trip, empty/malformed/trailing tokens (**assert `*json.SyntaxError` via `errors.As`**), top-level `null`/array/primitive, missing & `null` required fields (**assert exact `errors.Is` sentinels**), explicit `null` optional fields, duplicate-key `null`, wrong-case/unknown top-level and nested keys, wrong types, numeric bounds/`int64` overflow, and `[null]` slice elements.
   - On every non-sentinel rejection case, assert the concrete failure reason (`strings.Contains(err.Error(), wantSubstr)`) rather than bare `err != nil`.
2. **Schema lockstep tests:** Reflection field/tag/required/`$defs` parity, `reflect.DeepEqual` identity on shared `$defs` (and standalone root vs embedded `$defs` `Properties`/`Required`), `uniqueItems: true` duplicate-element rejections, valid full-fixture marshal -> schema validation, and paired negative rejection cases tested against BOTH the schema validator and `json.Unmarshal`.
3. **Fuzzing (when fuzz tests exist):** Seed minimal, full, null-field, `[null]`, duplicate-key, and trailing-token cases; cover all target entities in the fuzz body; verify error receiver preservation and valid `Marshal` -> schema -> `Unmarshal` -> `Validate()` -> `bytes.Equal` re-marshal stability; run a bounded anchored smoke pass (`GOWORK=off go test -run=^$ -fuzz=^Fuzz<Name>$ -fuzztime=2s ./<pkg>`).
