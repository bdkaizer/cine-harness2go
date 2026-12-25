Implement continuous multi-turn `PanSweep` waypoint decomposition, execution, joint-envelope admission, and cancellation in `github.com/bdkaizer/staged-tools` (`internal/scenesync`, `STOOLS-G15`).

### Context
`internal/arbitration` already exposes pre-TX `AdmitPanSweep` joint-envelope admission (from commit `1c7c7ae`). Previously, `internal/scenesync` rejected multi-turn `PanSweep` cues (`|DeltaDeciDeg| >= 1800`) with `ErrUnsupportedPanSweep` (`HTTP 400 ERR_INVALID_REQUEST`). Now `internal/scenesync` must execute multi-turn `PanSweep` cues continuously via safe intermediate waypoints.

### Requirements

1. **Multi-Turn Waypoint Decomposition & Execution (`internal/scenesync/pansweep.go`, `cues.go`, `engine.go`):**
   - Decompose any multi-turn `PanSweep` (`|DeltaDeciDeg| >= 1800`) into monotonic intermediate pan waypoints capped at `<= 120.0 deg` (`1200` deci-degrees, strictly below the `±180.0 deg` shortest-arc seam so every segment travels deterministically in the requested direction).
   - If the cue specifies a keyframe and the current gimbal attitude differs from the keyframe start attitude, prepend an alignment waypoint to the keyframe attitude before the sweep segments.
   - Allocate transition durations proportionally across waypoints for timed sweeps (`DurationMS > 0`), and handle synchronous sweeps (`DurationMS == 0`) directly so all waypoints execute in order with exact final unwrapped pan angle before returning.
   - For timed multi-turn sweeps (`DurationMS > 0`), execute waypoints asynchronously in a tracked background goroutine:
     - Gate subsequent waypoint dispatch on gimbal telemetry lag (`<= 50.0 deg` / `500` deci-degrees behind the previous target, ensuring `120 + 50 = 170 < 180 deg` so shortest-arc delta can never flip direction) with bounded wait timeout and context cancellation.
     - Stop cleanly without advancing further if higher-priority authority preempts the sweep (e.g., `arbitration.ErrSupersededByHigherPriority` from gamepad override) or if `Engine` is canceled/closed.
     - Do not interfere with sibling non-motion cue operations or other cues once a new cue starts.
   - Perform pre-TX joint-envelope admission (`Arbitrator.AdmitPanSweep`) before executing; if rejected by joint limits, return the error without moving the gimbal and map it to `ErrCodeJointLimitExceeded` over HTTP (`POST /v1/cues/{id}/trigger`).
   - Remove the old `ErrUnsupportedPanSweep` `400 ERR_INVALID_REQUEST` rejection in `handleTriggerCue` (`http.go`) so multi-turn `PanSweep` cues return `200 OK` when admitted.

2. **Cancellation & Clean Lifecycle (`engine.go`, `control.go`, `http.go`, `simui.go`):**
   - Export `func (e *Engine) CancelActiveSweep()` and `func (e *Engine) Close()` (ensuring no zombie sweep goroutines can survive or race with `Close()` or `EmergencyHalt`).
   - Cancel any active sweep when:
     - `Engine.Close()` or `Server.Close()` is called (wire `s.opts.Engine.Close()` in `Server.Close()`).
     - A new motion cue, `EmergencyHalt`, `jog`, `move_to_attitude`, `recenter`, or non-awake `motor_power` command arrives via `POST /v1/control` (`control.go`) or sim UI control (`simui.go`).
     - A valid `LoadScene` / `LoadShotPlan` succeeds (a **rejected/invalid** `LoadShotPlan` must NOT cancel an in-progress sweep!).

### Constraints
- Keep `go test -race ./internal/scenesync/...` completely race-free and leak-free.
- Update any existing `stage_spots_test.go` assertions if you touch tests, and add comprehensive `-race` tests covering synchronous unwrapped angles, timed telemetry-gated sweeps, envelope admission HTTP error mapping, gamepad preemption, `Close()`/`Halt` races, and rejected `LoadShotPlan` non-cancellation.
