Implement package `preflight` (`internal/preflight/doc.go`, `preflight.go`, `preflight_test.go`) in `github.com/bdkaizer/staged` for deterministic pre-shoot readiness validation of a `cine.Scene` + `cine.ShotPlan` against a live `unit.Registry`.

### Domain Context & Strict Boundaries
- `internal/unit` already provides `Registry` (`List`, `Get`, `UnitForSlot`, `SlotBindings`, `Telemetry`), `CameraUnit` (`ID`, `Name`, `MountKind`, `SteerableMount`, `CaptureControl`, `OpticsControl`, `ShadingControl`, `SubjectTracker`), `Telemetry` (`Online`, `EmergencyHalted`, `MotorPower`, `Tally`), `PlanCueMask`, and `MotionChoreographer`.
- `github.com/bdkaizer/staged` enforces a strict two-role Spec vs. Go path fence and `internal/unit` zero-OS/zero-wire purity in `scripts/ci.sh`.
- Do NOT modify `internal/unit/`, `spec/`, or `internal/testdata/`. Add ONLY `internal/preflight/`.
- Note `staged/scripts/ci.sh` also compiles for `linux/arm64`, `darwin/arm64`, and `windows/amd64` with `CGO_ENABLED=0`.

### Requirements

1. **Options & Report Model (`preflight.go`):**
   - Export `Severity` enum (`SeverityInfo`, `SeverityWarning`, `SeverityError`).
   - Export `Options`:
     - `RequireAllSlotsOnline bool` (when `true`, offline bound units emit `SeverityError`; otherwise `SeverityWarning`)
     - `RequireCaptureUnits bool` (when `true`, zero bound units with `CaptureControl` emits `SeverityError`)
     - `AllowManualMountFallback bool` (when `true`, motorized cues targeting `MountManualHead` emit `SeverityInfo` noting `ManualFramingPrompt` fallback; when `false`, emit `SeverityError`)
   - Export `Finding` struct with JSON tags: `Severity`, `Code` (stable codes: `INVALID_SCENE`, `INVALID_SHOT_PLAN`, `UNBOUND_SLOT`, `SLOT_STEERABLE_MISMATCH`, `UNIT_OFFLINE`, `UNIT_EMERGENCY_HALTED`, `UNIT_MOTORS_LOCKED`, `MISSING_CAPTURE_CONTROL`, `MISSING_OPTICS_CONTROL`, `MISSING_SHADING_CONTROL`, `MANUAL_MOUNT_FALLBACK`, `MISSING_SPOT`, `MISSING_KEYFRAME`, `MISSING_PARALLEL_SLOT`), `SlotID`, `UnitID`, `ShotID`, `CueID`, `Message`.
   - Export `SlotReadiness` struct: `SlotID`, `Bound`, `UnitID`, `UnitName`, `MountKind`, `Online`, `EmergencyHalted`, `MotorPower`, `HasSteerable`, `HasCapture`, `HasOptics`, `HasShading`.
   - Export `Report` struct:
     - `SceneID cine.SceneID`, `Ready bool` (`true` iff `ErrorCount == 0`), `ErrorCount`, `WarningCount`, `InfoCount`, `Slots []SlotReadiness`, `Findings []Finding`.
   - Export `FormatSummary(r Report) string` (clean, sanitized single-report human summary) and `MarshalReportJSON(r Report) ([]byte, error)` (deterministic JSON with `SetEscapeHTML(false)`).

2. **Read-Only Analyzer (`Analyze(scene *cine.Scene, plan *cine.ShotPlan, reg *unit.Registry, opts Options) (Report, error)`):**
   - Reject `nil` `reg` with an exported `ErrNilRegistry`; if `scene == nil && plan == nil`, return `ErrNoStageDocuments`.
   - Validate `scene` (`scene.Validate()`) and `plan` (`plan.Validate()`, plus `plan.ValidateAgainstScene(*scene)` when both are provided) — recording structured `INVALID_SCENE` / `INVALID_SHOT_PLAN` findings or returning errors cleanly (document and test behavior consistently).
   - Inspect every `CameraSlot` in `scene.Ensemble.Slots` (sorted by `SlotID`):
     - Check `reg.UnitForSlot(slot.ID)` (`UNBOUND_SLOT` error when unbound).
     - Check `slot.SteerableRequired` vs bound unit `Steerable()` (`SLOT_STEERABLE_MISMATCH` error when violated).
     - Inspect live `reg.Telemetry(u.ID)`: flag `UNIT_EMERGENCY_HALTED` (error), `UNIT_MOTORS_LOCKED` (warning/error on steerable units), and `UNIT_OFFLINE` (error or warning per `RequireAllSlotsOnline`).
   - Inspect every `Cue` (from `plan.Cues` if `plan != nil`, else `scene.Cues`, sorted by `Cue.ID`):
     - Resolve target `ShotSpec`, `Keyframe`, and bound `CameraUnit`: flag `MISSING_KEYFRAME` if keyframe not found.
     - Use `unit.PlanCueMask(cue.Mask, u.MountKind)` to check whether the effective mask requires `OpticsControl` (`MaskZoom` → `MISSING_OPTICS_CONTROL` error), `ShadingControl` (`MaskExposure` → `MISSING_SHADING_CONTROL` error), or triggers `ManualFramingPrompt` (`MANUAL_MOUNT_FALLBACK`).
     - If `cue.RigMove != nil`, verify `FromSpot` and `ToSpot` exist in `scene.Spots` (`MISSING_SPOT` error).
   - Inspect `scene.ParallelPairs`: verify each pair's `LiveShotSpec.SlotID` (when set) is bound in `reg` (`MISSING_PARALLEL_SLOT` warning/error).
   - Sort `Slots` by `SlotID` and `Findings` deterministically (by severity descending, then `Code`, `SlotID`, `CueID`, `ShotID`) so repeated calls are byte-for-byte identical.

### Verification
- Write thorough `-race` tests covering happy-path ready stage, unbound slots, `SteerableRequired` mismatch, offline/E-Stop/locked-motor units, missing `OpticsControl`/`ShadingControl`/`CaptureControl`, `AllowManualMountFallback` true vs false, missing `RigMove` spots, `ParallelPair` checks, JSON & text formatting determinism, and error cases.
- Run `SKIP_LEAN=1 SKIP_DAFNY=1 bash scripts/ci.sh` (or full `bash scripts/ci.sh`) — `gofmt`, purity checks, 3-OS cross-compile, `go vet`, `go test -race`, and `golangci-lint` must all pass with `0` issues and `>= 85%` coverage on `internal/preflight`.
