Harden `rigd`, `sim`, `middlecontrol`, `native`, `unit.Orchestrator`, `cmd/staged`, and `cmd/stagesim` across `github.com/bdkaizer/staged` and deduplicate control-character sanitization into a shared `internal/sanitize` package (S7 hardening: Tracks #4, #13, #19, #20, #25).

### Requirements

1. **Shared Sanitizer Package (`internal/sanitize/sanitize.go`):**
   - Export:
     - `func IsControl(r rune) bool`: returns true for ASCII C0 (`r < 0x20`), DEL (`r == 0x7f`), and C1 (`r >= 0x80 && r <= 0x9f`).
     - `func Control(s string, maxBytes int) string`: escapes `\n` → `\n`, `\r` → `\r`, `\t` → space, other control runes (`IsControl`) → `\x%02x`, capping output to `<= maxBytes` bytes when `maxBytes > 0` without splitting multi-byte UTF-8 runes or escape sequences.
     - `func TrimmedControl(s string, maxBytes int) string`: trims surrounding whitespace before applying `Control`.
     - `func WireLine(s string, maxBytes int) string`: trims leading/trailing whitespace, flattens `\n`, `\r`, `\t` into single spaces, escapes remaining control runes as `\x%02x`, and caps at `<= maxBytes` UTF-8-safely (e.g., `"denied\nOK\r\n\t\x1b[31m..."` → prefix ``denied OK   \x1b[31m``).
   - Migrate duplicate local sanitizers in `cmd/staged`, `cmd/stagesim`, `internal/surface/middlecontrol`, and `internal/transport/rigd` onto `internal/sanitize`, and sanitize unknown command/action echoes (`sanitize.WireLine(fields[0], 64)`, `sanitize.WireLine(action, 64)`) in `middlecontrol`.

2. **`internal/transport/rigd` (`types.go`, `client.go`):**
   - Reject empty `200 OK` bodies AND literal `null` JSON bodies on non-void JSON endpoints (`GetTelemetry`, `GetHealth`, `GetReadiness`, `GetRigConfig`, etc.) with `ErrInvalidRequest` (while keeping empty `200 OK` allowed on void control RPCs).
   - Reject invalid `OperatingMode` values returned by `GetMode` / `SetMode` with `ErrInvalidOperatingMode`, and in `SetMode(staged)` return `ErrNotInStagedMode` when edge returns `passthrough` (or `ErrInvalidOperatingMode` on mismatched mode).
   - Map legacy status codes without an error code: `501` → `unit.ErrMissingSteerableMount`, `400` → `ErrInvalidRequest`.
   - Validate telemetry enums in `MotorPower` (`unit.ErrInvalidMotorPowerState`) and `CaptureState` (`ErrInvalidRequest`).
   - Sanitize `RigName` and `ActiveAuthority` in `StageTelemetry.ToUnitTelemetry()`, and reject control characters (including C1 `0x80..0x9f`) in `RigConfig.Validate()` (`ErrInvalidRigConfig`).
   - Harden `StreamTelemetry` and `StreamLogs`: bound stalled non-2xx error body reads (`decodeBoundedSSEError`), reject `data: null` telemetry SSE frames, ignore intra-stream backwards `seq`, clear malformed `id:` headers, while still allowing cursor reset on daemon restart (unnumbered boot entry followed by `seq: 1`).
   - Export/define overflow-safe `safeScaleDuration(d time.Duration, factor int64) time.Duration` (in `package rigd`) and guard `nextBackoff(cur, maxBackoff)` so huge durations (`1<<62 - 1`) never overflow negative.

3. **`internal/surface/native` (`http.go`):**
   - Map all missing-capability sentinels (`ErrMissingSteerableMount`, `ErrMissingCaptureControl`, `ErrMissingOpticsControl`, `ErrMissingShadingControl`, `ErrMissingSubjectTracker`) consistently to `501 Not Implemented`, and map `ErrNoCaptureUnits` / `ErrKeyframeNotFound` cleanly in `writeDomainError`.

4. **`internal/transport/sim` (`rig.go`) & `internal/unit` (`orchestrator.go`):**
   - In `sim`, guard `MotorizedRig.Step(dt)` against negative or huge clock jumps (`dt <= 0` no-op; clamp huge `dt` safely).
   - In `unit.Orchestrator.StartTake`, require either a loaded `Scene` or `ShotPlan`, returning `ErrNoPlanLoaded` when neither is loaded.

5. **`cmd/staged` (`main.go`):**
   - In `connectRigs`, fail with `rigd.ErrRigUnconfigured` when `PutRigConfig` returns `Configured: false`, and if a unit fails validation *after* `SetMode(OperatingModeStaged)` succeeded, roll back the failing unit itself to `OperatingModePassthrough` instead of leaving it stranded in `staged` mode.

### Constraints
- Preserve `internal/unit` zero-OS/zero-wire purity.
- Write thorough `-race` tests across all modified packages.
