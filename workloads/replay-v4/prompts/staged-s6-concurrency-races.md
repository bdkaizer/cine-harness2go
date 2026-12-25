Fix five Track #5 concurrency and shutdown race bugs across `github.com/bdkaizer/staged` (`cmd/stagesim`, `internal/surface/gamepad`, `internal/surface/native`, `internal/transport/rigd`, `internal/unit`).

### Requirements

1. **`cmd/stagesim` (`main.go`):**
   - Protect `out io.Writer` in `runWithListener` with a mutex-backed `lockedWriter` so concurrent startup/event/HTTP log goroutines never data-race on non-synchronized writers (such as `*bytes.Buffer` in tests).

2. **`internal/surface/gamepad` (`surface.go`):**
   - Prevent superseded `ApplyAxes` calls from orphaning an `activeUnit` or overwriting newer state: track a monotonic `stateGen uint64` guarded by `s.mu` (incremented on `ApplyAxes` focus switch / state changes, `handleIdleRelease`, and `EmergencyHalt`).
   - Capture `gen := s.stateGen` before invoking `s.dispatcher.JogAxes(...)`; after `JogAxes` returns, if `s.stateGen != gen` and `err == nil && target != s.activeUnit`, do NOT overwrite `moving`/`activeUnit` and issue `s.dispatcher.HaltMotion(ctx, target, unit.PriorityManualOverride)` so the superseded unit stops cleanly.

3. **`internal/surface/native` (`http.go`):**
   - Wire `BaseContext: func(net.Listener) context.Context { return ctx }` on the `http.Server` in `ServeHTTPServer(ctx, addr)` so canceling `ctx` immediately cancels active SSE request contexts (`/api/events`), and if `srv.Shutdown(shutdownCtx)` returns a non-nil error fall back to `srv.Close()` so shutdown completes promptly.

4. **`internal/transport/rigd` (`client.go`):**
   - Separate a dedicated `longOpClient *http.Client` field on `Client` (and `clientConfig`) for long-running changeover RPCs (`PutRigConfig`), with `Timeout: 0` and a cloned `*http.Transport` whose `ResponseHeaderTimeout` is `0` (governed by `PutRigConfig`'s `applyCtx`), while `sseClient`'s transport retains `ResponseHeaderTimeout: defaultRequestTimeout`. In `WithHTTPClient(hc)`, clone `*hc` with `Timeout = 0` for both `sseClient` and `longOpClient`.
   - Harden `StreamLogs` (`consumeLogSSEOnce`) against both stalled non-2xx error bodies (e.g., a stalled `503` that flushes headers and never closes) and stalled `200 OK` SSE streams: bound both error-body reads and stream reads with `logTimeout` (derived from `3 * sseIdleTimeout`), using an activity-resetting reader/timer that cancels the attempt context on stall and returns a wrapped `ErrServiceUnavailable` when `stalled && ctx.Err() == nil` so `StreamLogs` reconnects and recovers cleanly.

5. **`internal/unit` (`orchestrator.go`):**
   - In `StartTake`, if a later unit fails `StartCapture` or `syncProvider.CurrentSyncRef` fails, roll back already-started units concurrently under a detached bounded context (`context.WithoutCancel(ctx)` with a `3s` timeout) so even if the caller's `ctx` is already canceled, started units still receive `StopCapture`.
   - In `CompleteTake`, fan out `StopCapture` concurrently across all participating units (`sync.WaitGroup`) so one hung unit never starves healthy units from stopping.

### Constraints
- Preserve `internal/unit` zero-OS/zero-wire purity.
- Add thorough `-race` regression tests covering all five concurrency fixes.
