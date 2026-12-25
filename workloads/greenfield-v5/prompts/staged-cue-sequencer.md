Implement package `sequencer` (`internal/sequencer/doc.go`, `internal/sequencer/sequencer.go`, `internal/sequencer/sequencer_test.go`) in `github.com/bdkaizer/staged` for a deterministic, race-safe automated `cine.ShotPlan` cue-list show runner with authority-preemption and E-Stop safety interlocks.

### Domain Context & Strict Boundaries
- `internal/unit` provides `Dispatcher` (`RecallKeyframe`, `Registry`, `Events`, `Arbitrator`), `Registry` (`UnitForSlot`, `Telemetry`), `EventBus` (`Subscribe`, `Publish`), `RecallRequest`, `AuthorityPriority` (`PriorityChoreographed`), `AuthorityChangedEvent`, `TelemetryUpdatedEvent`, `CueTriggeredEvent`, and `ZoomMechanism`.
- `github.com/bdkaizer/staged` enforces a strict two-role Spec vs. Go path fence and `internal/unit` zero-OS/zero-wire purity in `scripts/ci.sh`.
- Do NOT modify `internal/unit/`, `spec/`, or `internal/testdata/`. Add ONLY `internal/sequencer/`.
- Must cross-compile cleanly for `linux/arm64`, `darwin/arm64`, and `windows/amd64` with `CGO_ENABLED=0`.

### Requirements

1. **State Machine, Options & Audit Log (`sequencer.go`):**
   - Export `State` enum: `StateIdle`, `StateRunning`, `StatePaused`, `StateCompleted`, `StateAborted`, `StateFaulted`.
   - Export errors: `ErrNilDispatcher`, `ErrInvalidScene`, `ErrInvalidShotPlan`, `ErrEmptyCueList`, `ErrAlreadyRunning`, `ErrNotPaused`, `ErrCueNotFound`, `ErrSafetyInterlock`.
   - Export `CueOutcome` struct (JSON-tagged): `CueID cine.CueID`, `ShotID cine.ShotID`, `SlotID cine.SlotID`, `UnitID unit.UnitID`, `StartedAt time.Time`, `FinishedAt time.Time`, `DurationMS uint32`, `DryRun bool`, `Skipped bool`, `Error string`.
   - Export `Status` struct (JSON-tagged): `SceneID cine.SceneID`, `State State`, `CurrentIndex int`, `TotalCues int`, `ActiveCueID cine.CueID`, `PauseReason string`, `CompletedCues int`, `LastError string`, `UpdatedAt time.Time`.
   - Export `Clock` interface (`Now() time.Time`, `Sleep(ctx context.Context, d time.Duration) error`) with a real default wall clock so unit tests can inject a deterministic instant/controllable fake clock with zero wall-clock sleeps.
   - Export functional options: `WithClock(Clock)`, `WithPriority(unit.AuthorityPriority)` (default `unit.PriorityChoreographed`), `WithZoomMechanism(unit.ZoomMechanism)`, `WithDryRun(bool)`, `WithDefaultHold(time.Duration)` (inter-cue dwell when `DurationMS == 0`), `WithOnStatus(func(Status))`.

2. **Automated Cue-List Runner (`Runner`):**
   - `NewRunner(disp *unit.Dispatcher, scene cine.Scene, plan cine.ShotPlan, opts ...Option) (*Runner, error)`:
     - Validates `disp != nil`, `scene.Validate()`, `plan.ValidateAgainstScene(scene)`, and non-empty `plan.Cues`.
     - Resolves each cue's target `ShotSpec` and `Keyframe` upfront (failing cleanly if a cue references a missing shot or keyframe).
   - Execution controls (all thread-safe):
     - `Start(ctx context.Context) error`: runs the cue list asynchronously or synchronously until completion, pause/abort, or context cancellation (document clearly; provide `Run(ctx context.Context) error` blocking until terminal state + `Pause(reason string)`, `Resume() error`, `JumpTo(cueID cine.CueID) error`, `StepNext(ctx context.Context) (CueOutcome, error)`, `Abort()`).
     - On each cue:
       - Looks up the bound `CameraUnit` via `disp.Registry().UnitForSlot(shot.SlotID)`.
       - Checks live `disp.Registry().Telemetry(u.ID)` — if `EmergencyHalted`, immediately trips the safety interlock (`StatePaused`, `PauseReason: "emergency_halt"`) without dispatching motion!
       - Unless `DryRun` is true, dispatches `disp.RecallKeyframe(ctx, unit.RecallRequest{...})` and waits for the cue's `Transition.DurationMS` (or `DefaultHold`) via `Clock.Sleep(ctx, ...)`.
       - Records a `CueOutcome` in the runner's `Log() []CueOutcome` (defensive copy).
   - **Live `EventBus` Safety Interlock:**
     - While `Run` is active, subscribe to `disp.Events()`:
       - If any `unit.AuthorityChangedEvent` preempts an active unit above the runner's priority (`ev.Current > priority`), or any `unit.TelemetryUpdatedEvent` reports `EmergencyHalted == true`, automatically transition to `StatePaused` with a clear `PauseReason` and halt further cue progression until the operator explicitly calls `Resume()` or `Abort()`.
   - Export `Status() Status` and `Log() []CueOutcome` (both returning race-free snapshots).

### Verification
- Write thorough `-race` tests using a fake `Clock` covering full sequential cue-list execution, `Pause`/`Resume`, `StepNext`, `JumpTo`, `Abort`, `DryRun`, live `AuthorityChangedEvent` preemption auto-pause, `EmergencyHalted` interlock, context cancellation cleanup (zero leaked goroutines), and validation errors.
- Run `SKIP_LEAN=1 SKIP_DAFNY=1 bash scripts/ci.sh` — `gofmt`, purity checks, 3-OS cross-compile, `go vet`, `go test -race`, and `golangci-lint` must all pass with `0` issues and `>= 85%` coverage on `internal/sequencer`.
