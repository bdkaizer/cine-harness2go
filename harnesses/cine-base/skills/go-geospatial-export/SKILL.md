---
name: go-geospatial-export
description: Practitioner contract and non-degenerate verification matrix for Go Cesium CZML 1.0, RFC 7946 GeoJSON, and WGS-84 geospatial trajectory/floorplan exporters.
---
# Go Geospatial Export Practitioner Guide (CZML 1.0 & RFC 7946 GeoJSON)

Use this skill whenever implementing or modifying Go exporters that map local coordinates, orientations, or trajectories into WGS-84 geodetic/ECEF coordinates, Cesium CZML 1.0 packets, or RFC 7946 GeoJSON feature collections.

## 1. Analytic Move — Reconcile Upstream Domain Types, Validators & Helpers First

Before writing exporter code or test fixtures:
1. **Verify exact scalar types, units, and enum constants** for every referenced domain struct (`go doc` on every named ID type, unit type, and enum, not only the parent struct) — never guess whether an ID is `string` vs integer, whether coordinates are meters vs integer millimeters, or which enum constants exist.
2. **Inspect upstream `Validate()` and cross-document validator implementations (`go doc -src`)** before writing local validation or fallback branches: know which invariants upstream validation already enforces (and what errors/sentinels it returns) so you neither introduce unreachable dead error/fallback branches nor fall back to bare `err != nil` assertions.
3. **Reuse sibling coordinate/quaternion helpers:** Check existing coordinate and rotation packages before re-implementing ENU→ECEF matrices or redundant normalization calls whose error paths become unreachable.
4. **Reconcile `omitzero` nested structs and fallback bindings:** When a child entity embeds an optional/zeroable pose or vantage struct (`omitzero`) that also exists on a parent/slot binding, check sibling packages for fallback resolution so exports do not silently emit zero coordinates or drop bound entries.

## 2. Artifact Contract & Decision Rules

### A. Cesium CZML 1.0 Contract
1. **Sub-second RFC 3339 UTC timestamps (`time.RFC3339Nano`):**
   - Format all UTC CZML timestamps (`epoch`, `clock.currentTime`, `clock.interval` `<start>/<end>`, and packet `availability`) using `time.RFC3339Nano`, **never** `time.RFC3339`.
   - `time.RFC3339Nano` emits identical clean output for whole seconds (`2026-12-25T12:00:00Z`) while preserving sub-second durations and fractional-FPS endpoints (`500ms` -> `2026-12-25T12:00:00.5Z`). `time.RFC3339` silently truncates fractional seconds and collapses sub-second spans into degenerate zero-length `start/start` intervals.
   - Normalize epoch timestamps to `.UTC()` before formatting or computing `end = epoch.Add(duration)`.
2. **Quaternion component order (`[x, y, z, w]`):**
   - CZML 1.0 `orientation.unitQuaternion` uses **scalar-last `[x, y, z, w]`** (sampled `[dtSec, x, y, z, w, ...]`), opposite to Go scalar-first `{W, X, Y, Z}` structs. Always emit `q.X, q.Y, q.Z, q.W`.
3. **Deterministic ordering & multi-track span:**
   - Packet 0 is always `"document"` (`version: "1.0"`, `clock` with `interval`, `currentTime`, `multiplier: 1`).
   - Clone caller slices before sorting; sort entity packets deterministically by canonical IDs.
   - When a packet combines multiple time-sampled tracks (e.g., orientation plus translation), compute the packet's span as the maximum duration across all active tracks so both packet `availability` and document `clock.interval` cover the longest track.
4. **Negative-zero & non-null JSON array guards:**
   - Normalize `-0.0` to `+0.0` (`if v == 0 { return 0 }`) on all emitted coordinates, time offsets, quaternion components, and angles, and guard against `NaN`/`±Inf`.
   - In JSON array marshalers, treat a `nil` packet slice as `[]Packet{}` so output is always `[]` (never `null`), and encode deterministically with `SetEscapeHTML(false)`.

### B. RFC 7946 GeoJSON Contract
1. **Strict `[lon, lat, elevM]` coordinate order:** RFC 7946 positions are `[longitude, latitude, elevationMeters]` (never `[lat, lon, elevM]`).
2. **Deterministic features & non-null `"features"` array:** Emit `Point` and `LineString` features in deterministic canonical-ID order without mutating caller slices, including fallback-resolved poses/bindings.
3. **Marshal safety:** Ensure a `nil` `Features` slice marshals as `"features": []` (never `null` per RFC 7946 §3.3), normalize `-0.0`, and disable HTML escaping (`SetEscapeHTML(false)`).

### C. Options & Error Semantics
- Preserve exact exported `Options` field types, apply documented zero-value defaults (e.g., default FPS), validate non-zero required options (e.g., non-zero `Epoch`), wrap upstream validation errors with `%w`, and return exported package sentinels for exporter-owned checks.

## 3. Verification Matrix (Non-Degenerate Oracles)

Before finishing, confirm tests cover:
1. **Non-degenerate ENU→ECEF analytical oracles:** Do NOT rely only on `(lat=0°, lon=0°)` (where `sinLat=0` and `sinLon=0` zero out 5 of 8 non-zero ENU→ECEF matrix entries) or round-trips alone. Include independent basis checks at non-zero `(lat, lon)` (e.g., `(0°, 90°)` where `+East -> -X`, `+North -> +Z`, `+Up -> +Y`, plus mid-latitude cardinal checks and non-zero heading), inverse round-trips, `-0.0` normalization, and invalid/overflow (`NaN`, out-of-range lat/lon, `math.MaxFloat64`) errors.
2. **CZML temporal, trajectory & quaternion component oracles:**
   - Assert packet `Availability` and `Clock.Interval` on **sub-second** durations (e.g., `500ms`) and when a secondary motion track outlasts the primary duration.
   - Assert sampled `orientation.unitQuaternion` **component-by-component** in `[x, y, z, w]` order against an independent quaternion oracle on non-trivial orientations (never merely unit norm `||q|| == 1` or `!= nil`).
   - Assert trajectory `position.cartesian` start and end ECEF triples match direct coordinate conversion of the endpoints (for non-zero local positions, proving records are not pinned to the origin).
   - Assert `-0.0` absence via a JSON number-token boundary regex (e.g., `(?:^|[\s,\[:])-0(?:\.0+)?(?:$|[\s,\]}])`), never bare `strings.Contains(raw, "-0")` (which false-positives on negative decimals like `-0.123`).
   - Assert marshaling a `nil` packet slice produces `[]` and a `nil` `Features` slice produces `"features": []`.
3. **GeoJSON, positive optional modes & precise error assertions:**
   - Assert RFC 7946 `[lon, lat, elevM]` order with distinct `lon != lat`, `LineString` endpoint equality, fallback binding resolution, valid non-nil optional pointer/config inputs (not only `nil` and invalid cases), and byte-for-byte determinism across reversed input slices.
   - Assert exported package and upstream sentinel errors via `errors.Is` (or concrete substrings via `strings.Contains(err.Error(), ...)` when no sentinel exists), never bare `err != nil`.
