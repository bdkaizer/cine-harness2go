Implement package `display` (`internal/surface/display/doc.go`, `supervisor.go`, `supervisor_test.go`) in `github.com/bdkaizer/staged` to automatically drive studio displays (`unit.StudioBlanker` and `unit.TVLauncher`) in response to live `unit.EventBus` take lifecycle events (ADR 006).

### Domain Context & Strict Boundaries
- `internal/unit/display.go` already defines pure-domain `unit.TVLauncher`, `unit.StudioBlanker`, `unit.DisplayApp`, `unit.DisplayEvent`, `unit.ValidateHDMIPort`, `unit.ArmStudioBlank`, and `unit.RestoreStudioBlank`, and `internal/unit/events.go` defines `unit.EventBus` and `unit.TakeChangedEvent`.
- `github.com/bdkaizer/staged` enforces a strict two-role Spec vs. Go path fence and `internal/unit` zero-OS/zero-wire purity in `scripts/ci.sh`.
- Do NOT modify `internal/unit/`, `spec/`, or `internal/testdata/`. Add ONLY `internal/surface/display/`.
- Note `staged/scripts/ci.sh` also compiles for `linux/arm64`, `darwin/arm64`, and `windows/amd64` with `CGO_ENABLED=0`.

### Requirements

1. **Managed Display Registration & Configuration (`supervisor.go`):**
   - Export sentinel errors: `ErrInvalidDisplayID`, `ErrDuplicateDisplay`, `ErrDisplayNotFound`, `ErrNilEventBus`.
   - Define `ManagedDisplay`:
     - `ID string` (non-empty, trimmed, no ASCII control chars)
     - `Name string`
     - `Launcher unit.TVLauncher` (optional)
     - `Blanker unit.StudioBlanker` (optional; at least one of `Launcher` or `Blanker` must be non-nil)
     - `AutoBlankOnTake bool` (when `true` and `Blanker != nil`, arm on take start and restore on take completion/shutdown)
   - Define `Option`s for `NewSupervisor(bus *unit.EventBus, opts ...Option) (*Supervisor, error)`:
     - `WithActionTimeout(d time.Duration)` (default `2s`, bounds each `ArmStudioBlank`/`RestoreStudioBlank` call)
     - `WithEventHistoryLimit(n int)` (default `32`, bounded ring/slice of recent `unit.DisplayEvent` records per display)
     - `WithErrorHandler(fn func(displayID string, err error))` (invoked non-blockingly on blank/restore failures)
   - Export `Register(d ManagedDisplay) error` and `Unregister(id string) error`.

2. **Take-Lifecycle Blank/Restore Automation (`Run(ctx context.Context)`):**
   - Subscribe to `bus` and handle `unit.TakeChangedEvent`:
     - When `ev.Active == true`: concurrently arm (`unit.ArmStudioBlank`) every registered display with `AutoBlankOnTake && Blanker != nil` under a bounded `actionTimeout` child context, recording per-display `BlankArmed`, `LastAction`, `LastError`, and `UpdatedAt`.
     - When `ev.Active == false`: concurrently restore (`unit.RestoreStudioBlank`) every display that was armed (or has `AutoBlankOnTake`), updating status cleanly even if one display fails (one failing display must NOT block healthy displays).
   - **Fail-safe shutdown restore:** When `ctx` is canceled while any display is blank-armed, perform a bounded detached-context (`context.WithoutCancel(ctx)` + `actionTimeout`) `RestoreStudioBlank` pass before `Run` returns so studio monitors are not left permanently blanked on daemon exit.
   - **Manual operator pass-through helpers (thread-safe):**
     - `SetPower(ctx, id, on)`, `SetHDMI(ctx, id, port)` (validating port via `unit.ValidateHDMIPort`), `ListApps(ctx, id)` (validating returned apps), `LaunchApp(ctx, id, uri)` (validating non-empty control-free URI), `ArmBlank(ctx, id)`, `RestoreBlank(ctx, id)`.
     - `RecordDisplayEvent(id string, ev unit.DisplayEvent) error` (validates `ev.Validate()` and appends to bounded history).
   - **Immutable read model:** `Snapshot() SupervisorState` returning sorted `[]DisplayStatus` (defensively cloned `RecentEvents`, `BlankArmed`, `ActiveTakeNumber`, `LastError` sanitized).

### Verification
- Write thorough `-race` tests covering multi-display concurrent arm/restore on `TakeChangedEvent`, partial failure isolation (failing display doesn't starve healthy display; `ArmStudioBlank` preserves audio mute on picture-mute failure), shutdown detached-context restore, operator `TVLauncher` helpers + validation errors, bounded `DisplayEvent` history, and concurrent `Snapshot()` stress tests.
- Run `SKIP_LEAN=1 SKIP_DAFNY=1 bash scripts/ci.sh` (or full `bash scripts/ci.sh`) — `gofmt`, purity checks, 3-OS cross-compile, `go vet`, `go test -race`, and `golangci-lint` must all pass with `0` issues and `>= 85%` coverage on `internal/surface/display`.
