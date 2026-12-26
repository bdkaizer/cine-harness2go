Fix three edge/hardening bugs in `internal/health/monitor.go` and `internal/showapi/handler.go` in `github.com/bdkaizer/staged`:

### Defects to Fix
1. **Dual-source telemetry freshness (`internal/health/monitor.go`):** During `Monitor.Evaluate()`, newer `EventBus` telemetry (e.g. an E-Stop event) is currently ignored whenever `Registry.Telemetry` holds an older snapshot (`!hasRegistryTelemetry`). Compare `UpdatedAt` timestamps so newer `EventBus` telemetry supersedes stale `Registry` snapshots (and vice versa).
2. **Asymmetric debounce recovery trap (`internal/health/monitor.go`):** With `DebounceCount > 1`, when a unit clears `EmergencyHalted` (or comes back from `StateOffline`) while `MotorsAsleepLocked` (degraded), debounce currently holds it in `StateFaulted`/`StateOffline` instead of immediately transitioning to `StateDegraded`. Debounce must apply ONLY to escalations *out of* `StateHealthy`, never trapping recovery downgrades from higher-severity states.
3. **`int -> int32` upper-bound overflow (`internal/showapi/handler.go`):** `WithMaxSSE(n)` only rejects `n <= 0`, allowing `n > math.MaxInt32` on 64-bit platforms to silently overflow when narrowed to `int32`/`atomic.Int32`. Reject `n <= 0 || n > math.MaxInt32` with `ErrInvalidOption`.

### Verification
- Add fail-first `-race` regression tests in `internal/health/monitor_test.go` and `internal/showapi/handler_test.go`.
- Do NOT modify `internal/unit/` or `spec/`. Run `go test -race ./internal/health/... ./internal/showapi/...` and `go vet ./...` (`GOPROXY=off`).
