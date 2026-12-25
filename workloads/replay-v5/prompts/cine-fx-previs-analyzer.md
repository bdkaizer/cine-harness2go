Implement package `previs` (`pkg/previs/previs.go`, `pkg/previs/previs_test.go`) in `github.com/bdkaizer/cine-fx` for deterministic pre-shoot `Scene` + `ShotPlan` feasibility validation and kinematic/framing diagnostics.

### Domain Context
This repository already implements `pkg/coords`, `pkg/framing` (`LookAtAttitude`, `ForwardRightUp`, `ProjectPoint`, `VerifySubjectFraming`, `FramingCheck`), `pkg/optics` (`SensorFormat`, `SensorFullFrame`, `ComputeFOV`, `ComputeDOF`, `DOFResult`), `pkg/vcam` (`SampleTransition`, `FrameSample`), and `pkg/timeline` (`SpeedScale`, `SampleBeatTransition`) over `github.com/bdkaizer/cine-domain/pkg/cine` (`v0.3.2`).
Do NOT modify existing packages; add only `pkg/previs/`.

### Exact Exported API & Requirements
1. **Constants & Errors:**
   - Diagnostic code constants: `CodeUnboundVantage = "UNBOUND_VANTAGE"`, `CodeSubjectBehindCamera = "SUBJECT_BEHIND_CAMERA"`, `CodeLookAtMismatch = "LOOKAT_MISMATCH"`, `CodeFramingMismatch = "FRAMING_MISMATCH"`, `CodeTiltLimitExceeded = "TILT_LIMIT_EXCEEDED"`, `CodeSlewRateExceeded = "SLEW_RATE_EXCEEDED"`, `CodeUnresolvedKeyframe = "UNRESOLVED_KEYFRAME"`.
   - Error: `ErrInvalidConstraints = errors.New("previs: invalid constraints")`.
   - `type Severity string` with `SeverityInfo = "info"`, `SeverityWarning = "warning"`, `SeverityError = "error"`.
2. **Configuration (`Constraints`):**
   - Fields: `FPS cine.FrameRate` (default `24000/1001`), `AspectRatio float64` (default `16.0/9.0`, finite `> 0`), `Sensor optics.SensorFormat` (default `optics.SensorFullFrame`), `DefaultFStop float64` (default `2.8`, finite `> 0`), `MaxPanSpeedDPS float64` (default `180.0`), `MaxTiltSpeedDPS float64` (default `120.0`), `MaxRollSpeedDPS float64` (default `90.0`), `MinTiltDeciDeg cine.DeciDegree` (default `-900`), `MaxTiltDeciDeg cine.DeciDegree` (default `+900`, `>= MinTiltDeciDeg`), `MaxLookAtErrorDeg float64` (default `15.0`), `DefaultSubjectHeightM float64` (default `1.70`), `Speed *timeline.SpeedScale`.
   - Export `DefaultConstraints() Constraints` and `(c Constraints) Validate() error`.
3. **Report Types & Serialization:**
   - `Diagnostic{Severity, Code, ShotID, CueID, SlotID, Message}`.
   - `ShotReport{ShotID, SlotID, VantageID string, SubjectID, EquivalentFocalMM, LookAtErrorDeg, Framing *framing.FramingCheck, DOF *optics.DOFResult, Diagnostics []Diagnostic}`.
   - `CueReport{CueID, ShotID, KeyframeID, SampleCount, DurationMS, PeakPanDPS, PeakTiltDPS, PeakRollDPS, MinTiltDeciDeg, MaxTiltDeciDeg, Diagnostics []Diagnostic}`.
   - `PrevisReport{SceneID, Passed bool, ErrorCount, WarningCount, Shots []ShotReport, Cues []CueReport, Diagnostics []Diagnostic}`.
   - `MarshalReportJSON(r PrevisReport) ([]byte, error)` with `SetEscapeHTML(false)` and `-0.0` normalized to `+0.0`.
4. **Analyzer (`Analyze(scene cine.Scene, plan *cine.ShotPlan, cfg Constraints) (PrevisReport, error)`):**
   - Validate `scene`, `plan.ValidateAgainstScene(scene)` (when `plan != nil`), and `cfg.Validate()`.
   - Resolve shots and cues deterministically sorted by ID; analyze shot look-at error, subject framing, DOF, and cue transition slew rates / tilt bounds (applying `cfg.Speed` physical-rate scaling when configured).

### Verification
- Pure Go stdlib + existing `cine-fx` / `cine-domain` packages only (`GOPROXY=off`).
- Run `go test -race ./pkg/previs/...` and `go vet ./...` with `0` issues.
