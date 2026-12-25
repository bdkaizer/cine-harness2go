Implement package `previs` (`pkg/previs/previs.go`, `pkg/previs/previs_test.go`) in `github.com/bdkaizer/cine-fx` for deterministic pre-shoot `Scene` + `ShotPlan` feasibility validation and kinematic/framing diagnostics.

### Domain Context
This repository already implements `pkg/coords` (`AttitudeToQuat`, `QuatToAttitude`), `pkg/framing` (`LookAtAttitude`, `ForwardRightUp`, `ProjectPoint`, `VerifySubjectFraming`, `FramingCheck`), `pkg/optics` (`SensorFormat`, `SensorFullFrame`, `ComputeFOV`, `ComputeDOF`, `DOFResult`), `pkg/vcam` (`SampleTransition`, `FrameSample`), and `pkg/timeline` (`SpeedScale`, `SampleBeatTransition`) over `github.com/bdkaizer/cine-domain/pkg/cine` (`v0.3.2`).
Do NOT modify existing packages; add only `pkg/previs/`.

### Requirements

1. **Configuration & Limits (`Constraints`):**
   - Define `Constraints` struct with validation (`Validate() error`) and `DefaultConstraints() Constraints`:
     - `FPS cine.FrameRate` (default `24000/1001`)
     - `AspectRatio float64` (width/height, default `16.0/9.0`, must be finite `> 0`)
     - `Sensor optics.SensorFormat` (default `optics.SensorFullFrame`)
     - `DefaultFStop float64` (default `2.8`, finite `> 0`)
     - `MaxPanSpeedDPS float64` (default `180.0`, finite `> 0`)
     - `MaxTiltSpeedDPS float64` (default `120.0`, finite `> 0`)
     - `MaxRollSpeedDPS float64` (default `90.0`, finite `> 0`)
     - `MinTiltDeciDeg cine.DeciDegree` (default `-900` = `-90°`)
     - `MaxTiltDeciDeg cine.DeciDegree` (default `+900` = `+90°`, must be `>= MinTiltDeciDeg`)
     - `MaxLookAtErrorDeg float64` (default `15.0`, finite `> 0`)
     - `DefaultSubjectHeightM float64` (default `1.70`, finite `> 0`)
     - `Speed *timeline.SpeedScale` (optional overcrank/undercrank scaling; when set, physical capture angular velocity scales accordingly!)

2. **Report Types (`PrevisReport`, `Diagnostic`, `ShotReport`, `CueReport`):**
   - `Severity` enum: `SeverityInfo`, `SeverityWarning`, `SeverityError`.
   - `Diagnostic`: `Severity`, `Code` (stable machine-readable string e.g. `UNBOUND_VANTAGE`, `SUBJECT_BEHIND_CAMERA`, `LOOKAT_MISMATCH`, `FRAMING_MISMATCH`, `TILT_LIMIT_EXCEEDED`, `SLEW_RATE_EXCEEDED`, `UNRESOLVED_KEYFRAME`), `ShotID`, `CueID`, `SlotID`, `Message`.
   - `ShotReport`: `ShotID`, `SlotID`, `VantageID`, `SubjectID`, `EquivalentFocalMM`, `LookAtErrorDeg`, `Framing *framing.FramingCheck`, `DOF *optics.DOFResult`, `Diagnostics []Diagnostic`.
   - `CueReport`: `CueID`, `ShotID`, `KeyframeID`, `SampleCount`, `DurationMS`, `PeakPanDPS`, `PeakTiltDPS`, `PeakRollDPS`, `MinTiltDeciDeg`, `MaxTiltDeciDeg`, `Diagnostics []Diagnostic`.
   - `PrevisReport`: `SceneID`, `Passed bool` (`true` iff zero `SeverityError` diagnostics), `ErrorCount`, `WarningCount`, `Shots []ShotReport`, `Cues []CueReport`, `Diagnostics []Diagnostic`.
   - `MarshalReportJSON(r PrevisReport) ([]byte, error)` producing deterministic, non-HTML-escaped JSON with `-0.0` normalized to `+0.0`.

3. **Analyzer (`Analyze(scene cine.Scene, plan *cine.ShotPlan, cfg Constraints) (PrevisReport, error)`):**
   - Validate `scene` (and `plan.ValidateAgainstScene(scene)` when `plan != nil`) and `cfg.Validate()`.
   - Resolve shots from `plan.Shots` (or `scene.Shots` when `plan == nil`) and cues from `plan.Cues` (or `scene.Cues` when `plan == nil`), sorted deterministically by ID.
   - For each shot with a resolved `Vantage` and primary `Subject` (when present):
     - Compute `framing.LookAtAttitude(vantagePos, subjectPos)` and shortest 3D angular error against the shot's primary keyframe attitude (flagging `LOOKAT_MISMATCH` warning when `> MaxLookAtErrorDeg`).
     - Compute `framing.VerifySubjectFraming(...)` (flagging `SUBJECT_BEHIND_CAMERA` error if behind camera, or `FRAMING_MISMATCH` warning if framing does not match `ShotSpec.Framing`).
     - Compute `optics.ComputeDOF` at the camera-to-subject distance (converted to mm) using `cfg.Sensor` and `cfg.DefaultFStop`.
   - For each cue with a motion transition (`DurationMS > 0` or `PanSweep != nil`):
     - Sample the transition via `vcam.SampleTransition` using `cfg.FPS` (and apply `cfg.Speed` physical-rate scaling when configured).
     - Compute exact peak per-axis angular velocity (`deg/s`, using shortest angular delta on pan/roll) and min/max tilt across all samples; emit `SLEW_RATE_EXCEEDED` error if any axis exceeds `Max*SpeedDPS`, and `TILT_LIMIT_EXCEEDED` error if tilt leaves `[MinTiltDeciDeg, MaxTiltDeciDeg]`.

### Verification
- Pure Go stdlib + existing `cine-fx` / `cine-domain` packages only (`GOPROXY=off`).
- Run `bash scripts/ci.sh` (`gofmt`, `go vet`, `go test -race`, `golangci-lint`) with `0` issues and `>= 85%` coverage on `pkg/previs`.
