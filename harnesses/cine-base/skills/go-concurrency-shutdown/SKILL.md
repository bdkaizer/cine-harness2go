---
name: go-concurrency-shutdown
description: Practitioner rules and -race verification matrix for Go concurrency races, generation-guarded async state transitions, multi-subscriber pub-sub fan-out isolation, HTTP/SSE shutdown & stall timeouts, and concurrent rollback/fan-out.
---
# Go Concurrency, Shutdown & Stall-Hardening Practitioner Guide

Use this skill whenever fixing or hardening Go concurrency races, shutdown/cancellation lifecycles, generation-guarded async dispatch, multi-subscriber pub-sub state fan-out, HTTP/SSE client transport/stall timeouts, synchronized log writers, or concurrent multi-entity rollback and stop fan-out.

## 1. Analytic Move — Map Shared State, Cancellation & Blocking Boundaries First

Before editing code, trace every goroutine, lock, blocking I/O call, and context boundary across the touched packages:
1. **Shared non-thread-safe sinks:** Identify every `io.Writer` (e.g., startup, event-loop, and HTTP server log sinks) shared across goroutines; wrap once at the top of the orchestration entrypoint (`lockedWriter` with `sync.Mutex`) so callers passing `*bytes.Buffer` never data-race.
2. **In-flight I/O vs. state-machine transitions:** Whenever a mutex is released around blocking dispatch I/O, list **every** state-clearing or superseding path (target switch, idle release including already-idle early returns, emergency halt, completion/error) that can interleave while I/O is in flight.
3. **Pub-sub & snapshot aliasing boundaries:** Map every ingress, commit, reset, and egress (`Snapshot`, `Publish`) path for structs holding nested pointers or slices. Verify isolation not only between the state owner and one caller, but across **multiple concurrent typed subscribers, wire/SSE serialization, and `Publish()`'s return value**.
4. **HTTP server & client timeout boundaries:** Separate short-timeout RPC clients, streaming/SSE clients (`Timeout: 0`, bounded `ResponseHeaderTimeout`), and long-running operation clients (`Timeout: 0`, `ResponseHeaderTimeout: 0`, governed by `ctx`). Map every phase of a streaming HTTP call (pre-header `Do`, non-2xx error body read, 2xx stream scan) against stall cancellation.
5. **Detached rollback vs. caller cancellation & pure-domain fences:** Trace what happens when a caller's `ctx` is already canceled mid-operation (rollback must still reach already-started resources under `context.WithoutCancel(ctx)` with a bounded timeout) and verify pure domain packages remain free of OS/network/wire imports.

## 2. Decision Rules — Concurrency & Shutdown Invariants

1. **Monotonic generation counter across ALL superseding paths (including early-return idle branches):**
   - Guard a monotonic `stateGen uint64` with the state mutex. Increment `stateGen++` on **every** state transition or superseding event: target switch, post-I/O state update, emergency halt, AND idle release — **including early-return branches when state is already idle (`if !moving`)**. If an initial I/O operation is in flight from idle and a concurrent idle-release or target switch runs before I/O returns, omitting `stateGen++` on the early-return branch lets the stale return observe `stateGen == gen` and orphan active state.
   - Capture `gen := stateGen` under the mutex before blocking I/O. After I/O returns, re-lock: if `stateGen != gen`, do NOT overwrite active state; compute whether the stale in-flight target was superseded, unlock, and issue best-effort halt/cleanup outside the lock (commenting intentionally ignored errors) only when superseded.
2. **Multi-subscriber pub-sub deep-clone isolation & serialize-before-fanout:**
   - Cloning inside `Snapshot()` only isolates the engine from a single caller; fanning out one struct containing nested pointers or slices to multiple typed subscriber channels and a serializer causes cross-subscriber pointer aliasing and `-race` data races if any subscriber mutates a received field.
   - In `Publish()`:
     1. Marshal any wire/SSE frame from the snapshot *before* sending to typed subscriber channels.
     2. Push a fresh deep clone of the snapshot (cloning all nested pointers and slices) to each typed subscriber channel, leaving the original snapshot unshared for the caller of `Publish()`.
   - Clear transient operation-scoped pointers on every lifecycle reset that clears active operation IDs, while keeping persistent entity-level configuration intact.
3. **HTTP server `BaseContext` + forced `Close()` fallback:**
   - Wire `BaseContext: func(net.Listener) context.Context { return ctx }` on `http.Server` so canceling `ctx` immediately cancels active SSE/streaming request contexts.
   - On `<-ctx.Done()`, run bounded `srv.Shutdown(shutdownCtx)` and if it returns a non-nil error, fall back to `_ = srv.Close()` (commenting the fallback) before returning `<-errCh`.
4. **Separate long-op vs. streaming HTTP clients & three-phase stream stall hardening:**
   - Give long-op clients their own cloned `*http.Transport` with `ResponseHeaderTimeout = 0` and `http.Client{Timeout: 0}` while streaming/SSE clients keep a bounded `ResponseHeaderTimeout`. In `WithHTTPClient(hc)`, shallow-clone `*hc` with `Timeout = 0` for streaming and long-op clients (never mutate `*hc`).
   - In SSE/stream consumers, arm an idle timer (`time.AfterFunc`) backed by an `atomic.Bool` (`stalled`) that cancels a per-attempt child `attemptCtx` (`defer cancelAttempt()`, `defer idleTimer.Stop()`), and bound **all three phases**:
     1. **Pre-header `Do(req)`:** On error, if `stalled.Load() && ctx.Err() == nil`, return the wrapped unavailable/timeout sentinel.
     2. **Non-2xx error body:** Wrap `resp.Body` in an activity-tracking reader (resetting the idle timer on reads) **before** checking `resp.StatusCode < 200 || resp.StatusCode >= 300`. Read with `data, readErr := io.ReadAll(io.LimitReader(body, maxBytes))`. Check `if readErr != nil && stalled.Load() && ctx.Err() == nil` to return the stall error (gating on `readErr != nil` avoids misclassifying a completed non-2xx error read as a stall and avoids discarding `readErr`); otherwise decode the HTTP error bytes.
     3. **2xx stream body:** Scan the wrapped `activityReader`; after scanning ends, check `if stalled.Load() && ctx.Err() == nil` before inspecting `scanner.Err()` / `io.EOF`.
5. **Concurrent detached rollback & concurrent stop fan-out:**
   - In multi-resource rollback, return early if zero resources started; otherwise derive `stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackTimeout)` (`defer cancel()`) and fan out best-effort stops concurrently with `sync.WaitGroup` (commenting intentionally ignored errors).
   - In multi-resource completion/stop fan-out, launch one goroutine per resource under `sync.WaitGroup` and guard shared error recording with a local `sync.Mutex` so one hung or failing resource never starves healthy resources and error capture is race-free.

## 3. `-race` Verification Matrix (Cover in Pass 1)

Confirm `-race` regression tests cover every concurrency invariant and diff-changed branch:
- **Synchronized writer:** Pass an unsynchronized `*bytes.Buffer` into the top-level runner with concurrent server/event-loop logging active and verify clean shutdown with zero races.
- **Generation-guarded async dispatch:** Test (a) target switch + new dispatch superseding in-flight I/O (halts stale target, keeps new target active), (b) idle release / target switch alone superseding an in-flight dispatch started from idle (proves `stateGen++` on the already-idle early-return path), and (c) emergency halt superseding in-flight I/O without restoring active/moving state.
- **Multi-subscriber pub-sub fan-out:** Register >= 2 typed subscriber channels plus a serialized/SSE subscriber under `-race`; mutate nested pointer/slice fields on subscriber 1 and assert subscriber 2, the serialized frame, `Publish()`'s return value, and `Snapshot()` remain intact and race-free.
- **HTTP server shutdown:** Connect an active SSE/streaming client, read the initial event, cancel `ctx`, and assert server shutdown exits promptly well before the forced-close timeout.
- **Client transport separation & three-phase stream stalls:** Verify long-op calls succeed when `WithHTTPClient` has a short `Timeout` while short RPC calls fail with `errors.Is(err, context.DeadlineExceeded)`. Table-test **all three** stream stall phases — (1) stalled pre-header response, (2) stalled non-2xx error body, and (3) stalled 200 OK stream — asserting the expected sentinel error and reconnect recovery (declare `defer srv.Close()` before `defer close(releaseStalled)` so LIFO unblocks handlers before closing the server).
- **Concurrent detached rollback & stop fan-out:** Test (a) empty rollback when the first resource fails, (b) mid-batch failure with caller `ctx` already canceled (asserting rollback receives `ctx.Err() == nil` and `_, hasDeadline := ctx.Deadline()`), (c) concurrent multi-resource rollback and stop fan-out using a **channel rendezvous barrier** inside the stop callback (so sequential execution would deadlock), and (d) partial stop failure returning the wrapped sentinel while all healthy resources still receive stop calls.
- **Injectable clocks & async callback ordering:** For SLA watchdogs, debouncers, and timed cue runners, inject a `Clock` interface/func and expose a deterministic `Evaluate()` / tick entry point with sorted entity IDs so `-race` tests verify staleness and timeouts with zero wall-clock sleeps. Never assume a status callback fired from an `EventBus` interlock goroutine (`WithOnStatus`) runs after the main loop finishes logging an in-flight step — synchronize on deterministic channels/barriers. Never guard `close(ch)` across concurrent goroutines with `select { case <-ch: default: close(ch) }` (two goroutines can both take `default:` and panic with `close of closed channel`) — always use `sync.Once`.
