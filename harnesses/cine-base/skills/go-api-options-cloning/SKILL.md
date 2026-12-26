---
name: go-api-options-cloning
description: Hardening patterns for Go functional options (callback chaining, integer narrowing bounds), deep-clone isolation of structs with nested pointers, and dual-source telemetry / asymmetric debounce state machines.
---
# Go Functional Options, Deep Cloning & Telemetry State-Machine Guide

Use this skill whenever implementing `With*` functional options, struct clone helpers, dual-source telemetry caches, or health/readiness debounce state machines.

## 1. Functional Option Callback Chaining (`WithOn*`, `With*Handler`, `With*Callback`)

- **Hazard:** If a functional option directly assigns `cfg.onStatus = fn`, any higher-level wrapper/controller that appends its own internal `WithOnStatus(internalHook)` after caller options silently overwrites and drops the caller's callback.
- **Rule:** Chain non-nil callbacks in registration order:
  ```go
  func WithOnStatus(fn func(Status)) Option {
      return func(c *config) {
          if fn == nil {
              return
          }
          prev := c.onStatus
          if prev == nil {
              c.onStatus = fn
              return
          }
          c.onStatus = func(s Status) {
              prev(s)
              fn(s)
          }
      }
  }
  ```
- **Pass-1 Test:** Always test registering two callbacks (e.g., caller option followed by wrapper option) and assert both fire in registration order.

## 2. Integer Narrowing Bounds in Options & Constructors (`int -> int32/int16/uint*`)

- **Hazard:** Accepting `n int` and casting `int32(n)` / `uint16(n)` / `atomic.Int32.Store(int32(n))` after checking only `n <= 0` silently wraps on 64-bit hosts when `n > math.MaxInt32` (producing negative or truncated limits).
- **Rule:** Validate **both** lower and upper bounds at constructor/option time (`if n <= 0 || n > math.MaxInt32 { return ErrInvalidOption }`). For wire/protocol buffer size options (e.g., `WithMaxPacketBytes`), clamp or reject values below the protocol minimum `PacketSize` so valid datagrams are never silently truncated.
- **Pass-1 Test:** Add a 64-bit boundary test passing `math.MaxInt32 + 1` (guarded cleanly or using `int64` / `^uint(0)>>1` check when 32-bit targets exist) asserting `errors.Is(err, ErrInvalidOption)`.

## 3. Deep-Clone Isolation Across Nested Pointer, Slice & Map Subfields

- **Hazard:** Shallow dereference `cp := *src` copies top-level value fields while leaving nested pointer fields (e.g., `*cine.SyncReference` containing `*Timecode`), slices, and maps aliased to caller memory.
- **Rule:** Recursively deep-clone every nested pointer, slice, and map field — including fields inside embedded cross-repo domain value structs (such as `cine.ParallelPair.LiveShotSpec.Keyframes` and `ExposureOverride`, or `cine.SyncReference.{Timecode,SpeedRatio,AudioSample,Beat}`) — in `clone*`/`Clone*` helpers on both ingest (storing caller input) and egress (returning snapshots).
- **Pass-1 Test:** Add a bidirectional mutation-isolation test that mutates nested pointer/slice/map subfields on (a) the caller's input struct after passing it in, and (b) the returned snapshot after reading it out, asserting stored state is unchanged.

## 4. Dual-Source Telemetry Freshness & Asymmetric Debounce State Machines

- **Dual-source freshness:** When merging state from two telemetry sources (e.g., Registry snapshot + EventBus updates), resolve precedence by comparing `UpdatedAt` timestamps—never gate the secondary source behind `!hasPrimaryTelemetry`, which causes stale primary snapshots to mask newer fault/E-Stop events.
- **Asymmetric debounce:** Debounce counters (`DebounceCount > 1`) smooth transient escalations *out of* `StateHealthy`, but MUST NEVER trap recovery transitions out of `StateFaulted` / `StateOffline` into `StateDegraded` (or vice versa on immediate fault clearance).
- **Pass-1 Test:** Cover (a) primary `Healthy` at `t0` superseded by newer EventBus `Faulted` at `t1 > t0`, and (b) `Faulted -> Degraded -> Healthy` recovery sequence with `DebounceCount >= 2`.
