Implement three coordinated hardening and durability upgrades in `github.com/bdkaizer/staged`: per-unit motion serialization (`ST-G7`), MiddleControl TCP partial-line timeout and per-IP connection limits (`ST-G8`), and durable atomic `Take` log persistence (`ST-G4`).

### Requirements

1. **`internal/unit` — Per-Unit Motion Gate (`dispatcher.go`, `ST-G7`):**
   - Serialize non-emergency motion commands (`JogAxes`, `MoveToAttitude`, `Recenter`, `HaltMotion`) per `UnitID` across `ControlArbitrator` acquisition and outbound `SteerableMount` delivery using a context-aware per-`UnitID` motion gate.
   - Respect `ctx` cancellation/deadline while waiting for a unit's motion gate (returning `ctx.Err()`, e.g. `context.DeadlineExceeded`).
   - Preserve full cross-unit parallelism (a blocked command on unit 1 must not block unit 2).
   - Keep `EmergencyHalt` and `ClearEmergencyHalt` completely lock-free and non-blocking so an E-Stop immediately executes even while another motion call is in flight on the same unit.

2. **`internal/unit` — `Orchestrator.LoadTakes` (`orchestrator.go`, `ST-G4`):**
   - Export sentinel errors:
     - `ErrDuplicateTakeNumber = errors.New("unit: duplicate take number")`
     - `ErrTakeNumberOverflow = errors.New("unit: take number overflow")`
   - Guard `StartTake` against `uint32` take number wrap-around (return `ErrTakeNumberOverflow`).
   - Add `func (o *Orchestrator) LoadTakes(takes []cine.Take) error`:
     - Reject with `ErrTakeAlreadyActive` if a take is currently rolling (and `ErrTakeTransitionInFlight` if a transition is in flight).
     - Validate every take (`tk.Validate()`), reject duplicate `TakeNumber` values with `ErrDuplicateTakeNumber`, and reject `math.MaxUint32` take numbers with `ErrTakeNumberOverflow` (since subsequent `StartTake` would overflow).
     - Defensively clone the loaded takes, replace stored history, and advance `nextTakeNo` to `maxTakeNumber + 1` (or `1` if empty).

3. **`internal/surface/middlecontrol` — Hardened TCP Framing & Per-IP Cap (`server.go`, `ST-G8`):**
   - Add functional `Option` type `type Option func(*Server)` and update `NewServer(dispatcher *unit.Dispatcher, opts ...Option) (*Server, error)` (keeping zero-option calls backward-compatible).
   - Export options:
     - `WithMaxConns(n int) Option` (global concurrent TCP cap, default 128)
     - `WithMaxConnsPerIP(n int) Option` (per-remote-IP concurrent TCP cap, default 16)
     - `WithPartialLineTimeout(d time.Duration) Option` (deadline to finish a command line once the first byte arrives, default `5s`)
   - Replace `bufio.Scanner` with `bufio.Reader` + `Peek(1)` at clean line boundaries so idle persistent Companion clients remain connected indefinitely, while a client that sends a partial line without `\n` times out after the partial-line timeout, receives `ERR ERR_INVALID_COMMAND ...`, and closes cleanly releasing both its global and per-IP slots.
   - Enforce both global and per-IP caps and release slots cleanly on disconnect/timeout.

4. **`cmd/staged` — Durable Atomic `Take` Persistence (`takes_store.go`, `config.go`, `main.go`, `ST-G4`):**
   - Add `TakesOutputPath string` (`json:"takes_output_path,omitempty"`) to `Config` and `--takes-output-path` CLI flag override in `run(...)`.
   - Export in `package main` (`takes_store.go`):
     - `var ErrTakesFileTooLarge = errors.New("staged: takes file exceeds 16 MiB limit")` (16 MiB limit)
     - `func LoadTakesFile(path string) ([]cine.Take, error)`: returns `(nil, nil)` if file does not exist (`os.ErrNotExist`); rejects non-regular files (e.g. directories), files `> 16 MiB` (`ErrTakesFileTooLarge`), non-array/corrupt/trailing JSON (error containing `"parse takes"`), invalid takes, and duplicate `TakeNumber` (`unit.ErrDuplicateTakeNumber`).
     - `func SaveTakesFileAtomic(path string, takes []cine.Take) error`: creates parent directories as needed, encodes `[]` (not `null`) for nil/empty slices, writes to a same-directory temp file, calls `Sync()` + `Close()`, and atomically `os.Rename`s into place.
   - Wire startup loading (`loadConfiguredTakes` → `orch.LoadTakes`, failing fast on corrupt takes files before listening), event-driven persistence on `unit.TakeChangedEvent`, and a final shutdown flush.

### Constraints
- Preserve `internal/unit` zero-OS/zero-wire purity (no `os`/`io`/`net` imports in `internal/unit`).
- Write thorough `-race` unit and integration tests for all four components.
