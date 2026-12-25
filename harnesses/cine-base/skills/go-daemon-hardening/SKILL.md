---
name: go-daemon-hardening
description: Practitioner rules and verification matrix for Go per-entity concurrency gates, TCP line-protocol framing and connection caps, and durable atomic JSON file persistence in daemons.
---
# Go Daemon Concurrency, TCP Framing & Atomic Persistence Guide

Use this skill whenever implementing or modifying Go per-entity concurrency gates, TCP line-protocol framing or connection/rate limits, or durable atomic file persistence and reload in a daemon.

## 1. Analytic Move — Reconcile Invariants Across Domain, Surface, and Persistence Layers First

Before editing code, trace the full call graph across all three layers so validation, locking, and lifecycle invariants stay aligned:

1. **Concurrency gate coverage & bypass boundaries:** Enumerate every non-emergency entrypoint (including shared private helpers called by composite operations) versus emergency/override paths that must remain lock-free. Run cheap preconditions (unknown ID, capability/mount lookup, input validation) *before* allocating or blocking on a per-entity gate, and check repository domain-purity import fences (`scripts/ci.sh` / `.golangci.yml` `depguard`) so pure domain packages stay free of `os`/`io`/`net` imports.
2. **Loader <-> domain validation parity:** Reconcile every validation rule between the file loader and the domain aggregate's loader (entity `Validate()`, duplicates, integer overflow/ceiling checks such as `math.MaxUint32`, non-regular files, size caps) so pre-bind CLI startup validation rejects the exact same bad inputs as the domain layer before binding listeners or touching hardware.
3. **Lifecycle & shutdown ordering:** Map every goroutine that mutates domain state or writes persistence files against context cancellation and `wg.Wait()` so the final shutdown flush runs strictly *after* all event-loop and surface-handler goroutines exit (and before teardown policy execution).

## 2. Decision Rules — Concurrency, TCP Framing & Atomic File Persistence

1. **Context-aware per-entity gate with lock-free emergency bypass:**
   - Guard the `map[EntityID]chan struct{}` lookup with a short-lived mutex; release the map mutex *before* selecting on the 1-buffered channel so slow I/O on one entity never blocks another entity.
   - Check `if err := ctx.Err(); err != nil` before `select` so an already-canceled context fails deterministically even when the channel slot is free.
   - Never acquire the per-entity gate in emergency/override paths (e.g., E-Stop / clear-E-Stop) so emergency commands execute immediately while normal operations are blocked.
2. **Atomic domain history replacement & integer overflow ceiling:**
   - Reject loads while an entity/record is active or a state transition is in flight (returning the respective domain sentinels).
   - Validate and defensively clone every element (slices, pointer fields) into a fresh local slice *before* mutating receiver fields so any validation, duplicate, or overflow error leaves existing history and counters intact.
   - Keep load and creation overflow bounds consistent: reject the ceiling value (e.g., `math.MaxUint32`) on load (since `max + 1` wraps), and guard creation against `next == 0 || next == math.MaxUint32` so no emitted record can wrap or fail reload on restart. Reset the counter to `1` when loading an empty/nil history.
3. **Hardened TCP line framing & global/per-IP connection caps:**
   - Keep `NewServer(..., opts ...Option)` backward-compatible for zero-option callers; ignore `<= 0` option values (preserving defaults) and skip `nil` options.
   - At clean line boundaries, clear the read deadline (`conn.SetReadDeadline(time.Time{})`) and call `reader.Peek(1)` so idle persistent clients remain connected indefinitely. Once the first byte arrives, set `conn.SetReadDeadline(time.Now().Add(partialLineTimeout))` once for the full line (defeating slow-loris trickle feeds).
   - Read bounded lines with `ReadSlice('\n')`, copying fragments before the next read (never retaining aliased `bufio.Reader` buffers), handling `bufio.ErrBufferFull`, `io.EOF` (returning a final non-empty unterminated line within bounds, rejecting overlong unterminated EOF, or returning `io.EOF` when empty), and `\r\n` trimming before enforcing `maxBytes`. On `tooLong` or `net.Error` timeout, write a bounded protocol error reply under a write deadline and close cleanly.
   - Track `conns map[net.Conn]string` and `connsByIP map[string]int` under a single mutex; extract peer IP via `net.SplitHostPort` with safe fallbacks for `nil` conn/addr or non-host:port `net.Addr`; enforce both global and per-IP caps atomically in `tryTrackConn`; decrement and delete zero-count `connsByIP` entries in `untrackConn` so transient IPs never leak map entries.
4. **Durable atomic JSON array persistence:**
   - **Load:** Return `(nil, nil)` on `os.ErrNotExist`. Open and `f.Stat()` to reject non-regular files (`!info.Mode().IsRegular()`) and files `> limit` (returning the size-limit sentinel), then read via `io.LimitReader(f, limit+1)` checking `len(data) > limit`. Require a trimmed `[`-prefixed JSON array, decode with `DisallowUnknownFields()` into `[]*T` rejecting any `nil` element (`[null]`) and any trailing non-EOF token (returning the expected parse error substring), then run every domain validation, duplicate, and overflow ceiling check matching the domain loader.
   - **Save:** Encode nil/empty slices as `[]` (never `null`), `os.MkdirAll(filepath.Dir(path), 0o750)`, `os.CreateTemp(dir, ".state-*.tmp")` (or domain-appropriate pattern) in the *same* directory for atomic same-filesystem rename, `defer` removal of the temp file on any error path, and execute `Write` -> `Sync()` -> `Close()` -> `os.Rename(tmpPath, path)`.

## 3. Verification Matrix (Cover in Pass 1)

Confirm `-race` unit and integration tests assert exact error sentinels or concrete substrings (never bare `err != nil`):
- **Per-entity operation gate:** Same-entity serialization (`maxInFlight == 1`); cross-entity parallelism while entity 1 is blocked; `ctx` deadline/cancellation waiting on the gate across **every** gated entrypoint plus pre-canceled `ctx` on an idle entity; lock-free emergency/override entrypoints succeeding immediately while normal operations are blocked on the same entity.
- **Domain history load & overflow:** Rejection of invalid records, duplicate IDs/numbers, ceiling value (`math.MaxUint32`), active-state sentinel, and **concurrent in-flight transition sentinel** (blocking a hook mid-transition); atomic preservation of previously loaded history and counters when a subsequent load fails; defensive cloning of caller slices/pointers; empty/nil load resetting counter to `1`; creation overflow guard after loading `max - 1`.
- **TCP framing & connection caps:** Idle persistent client surviving past `partialLineTimeout`; partial line without `\n` timing out with protocol error reply and releasing both global and per-IP slots (poll briefly after client `Close()` or timeout when redialing to avoid async server teardown races); global cap and per-IP cap **including distinct-IP isolation** (a second remote IP still connects while IP #1 is at its per-IP cap) and `untrackConn` decrement-vs-delete (`cap >= 2`); `<= 0` and `nil` options ignored; direct white-box unit tests for line-reader boundaries (empty EOF, EOF without `\n`, exact `maxBytes` + `\r\n`, `maxBytes+1` with and without `\n`, multi-buffer `> 2*maxBytes` without `\n`) and peer-IP extraction (`nil` conn/addr, raw `net.Addr`, `TCPAddr`).
- **Atomic persistence & daemon lifecycle:** Missing file -> `(nil, nil)`; nil/empty slice -> `[]` with nested parent dirs and zero stray temp files; rename-failure temp cleanup (e.g., target path is a directory) and error logging; directory rejection on load; `> limit` size sentinel; non-array (`{}`/`null`/empty), `[null]`, corrupt, unknown-field, and trailing JSON; invalid record, duplicate, and overflow ceiling failing fast both in pre-bind CLI `run()` and in server startup; full daemon lifecycle (startup load/log, real event-driven persistence on state transitions, reload advancing counters, and post-`wg.Wait()` shutdown flush).
