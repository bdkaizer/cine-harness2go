Implement package `preflight` (`internal/preflight/doc.go`, `preflight.go`, `preflight_test.go`) in `github.com/bdkaizer/staged` for deterministic, read-only pre-shoot readiness validation of a `cine.Scene` + `cine.ShotPlan` against a live `unit.Registry`.

### Domain Context & Strict Boundaries
- `internal/unit` provides `Registry`, `CameraUnit`, `Telemetry`, `PlanCueMask`, and `MotionChoreographer`.
- Do NOT modify `internal/unit/`, `spec/`, or `internal/testdata/`. Add ONLY `internal/preflight/`.
- Must remain 3-OS cross-compile safe (`CGO_ENABLED=0`).

### Exact Exported API & Requirements
1. **Constants, Errors & Model (`preflight.go`):**
   - Finding code constants: `CodeInvalidScene = "INVALID_SCENE"`, `CodeInvalidShotPlan = "INVALID_SHOT_PLAN"`, `CodeUnboundSlot = "UNBOUND_SLOT"`, `CodeSlotSteerableMismatch = "SLOT_STEERABLE_MISMATCH"`, `CodeUnitOffline = "UNIT_OFFLINE"`, `CodeUnitEmergencyHalted = "UNIT_EMERGENCY_HALTED"`, `CodeUnitMotorsLocked = "UNIT_MOTORS_LOCKED"`, `CodeMissingCaptureControl = "MISSING_CAPTURE_CONTROL"`, `CodeMissingOpticsControl = "MISSING_OPTICS_CONTROL"`, `CodeMissingShadingControl = "MISSING_SHADING_CONTROL"`, `CodeManualMountFallback = "MANUAL_MOUNT_FALLBACK"`, `CodeMissingSpot = "MISSING_SPOT"`, `CodeMissingKeyframe = "MISSING_KEYFRAME"`, `CodeMissingParallelSlot = "MISSING_PARALLEL_SLOT"`.
   - Exported errors: `ErrNilRegistry`, `ErrNoStageDocuments`.
   - `type Severity string` with `SeverityInfo = "info"`, `SeverityWarning = "warning"`, `SeverityError = "error"`.
   - `Options{RequireAllSlotsOnline, RequireCaptureUnits, AllowManualMountFallback bool}`.
   - `Finding{Severity, Code, SlotID, UnitID, ShotID, CueID, Message}`.
   - `SlotReadiness{SlotID, Bound, UnitID, UnitName, MountKind, Online, EmergencyHalted, MotorPower, HasSteerable, HasCapture, HasOptics, HasShading}`.
   - `Report{SceneID, Ready bool, ErrorCount, WarningCount, InfoCount, Slots []SlotReadiness, Findings []Finding}`.
   - `FormatSummary(r Report) string` and `MarshalReportJSON(r Report) ([]byte, error)` (`SetEscapeHTML(false)`).
2. **Analyzer (`Analyze(scene *cine.Scene, plan *cine.ShotPlan, reg *unit.Registry, opts Options) (Report, error)`):**
   - Return `ErrNilRegistry` when `reg == nil`, and `ErrNoStageDocuments` when `scene == nil && plan == nil`.
   - Validate `scene`, `plan`, and `plan.ValidateAgainstScene(*scene)` (recording structured `INVALID_SCENE` / `INVALID_SHOT_PLAN` findings rather than failing hard when possible).
   - Audit every `CameraSlot` (sorted by `SlotID`), bound `CameraUnit` capabilities and live `Telemetry`, every `Cue` (`unit.PlanCueMask`, missing keyframes, missing `RigMove` spots), and `scene.ParallelPairs` bindings.
   - Sort `Slots` by `SlotID` and `Findings` deterministically (severity descending, then `Code`, `SlotID`, `CueID`, `ShotID`).

### Verification
- Run `go test -race ./internal/preflight/...` and `go vet ./...` with `GOPROXY=off`.
