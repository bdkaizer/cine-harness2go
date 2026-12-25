Implement package `usda` (`pkg/usda/doc.go`, `pkg/usda/usda.go`, `pkg/usda/usda_test.go`) and CLI `cmd/cine-fx-usda` (`main.go`, `main_test.go`) in `github.com/bdkaizer/cine-fx` for deterministic OpenUSD ASCII (`.usda`) stage and animated camera export.

### Domain Context
This repository already implements `pkg/coords` (`AttitudeToQuat`, `Quat`), `pkg/optics` (`SensorFormat`, `SensorFullFrame`, `SensorSuper35`, `PhysicalFocalLength`, `ShutterAngleToExposureSec`), `pkg/vcam` (`SampleTransition`, `SampleRigMove`, `FrameSample`, `RigMoveSample`), and `pkg/cinefx` (`DecodeScene`) over `github.com/bdkaizer/cine-domain/pkg/cine` (`v0.3.2`).
Do NOT modify any existing packages; add ONLY `pkg/usda/` and `cmd/cine-fx-usda/`.

### Requirements

1. **Options & Validation (`pkg/usda`):**
   - Export errors: `ErrInvalidOptions`, `ErrInvalidSensor`.
   - Export `Options`:
     - `FPS cine.FrameRate` (default `24/1` when zero; validated)
     - `Sensor optics.SensorFormat` (default `optics.SensorFullFrame`; validated)
     - `ClipNearM float64` (default `0.1`, finite `> 0`)
     - `ClipFarM float64` (default `10000.0`, finite `> ClipNearM`)
     - `IncludeSpots bool` (default `true`: emit `Xform` marker prims under `/Stage/Spots/<id>`)
     - `IncludeSubjects bool` (default `true`: emit `Xform` marker prims under `/Stage/Subjects/<id>`)
   - Export `DefaultOptions() Options`.

2. **Deterministic OpenUSD ASCII Renderer (`pkg/usda`):**
   - Export `BuildStage(scene cine.Scene, plan *cine.ShotPlan, opts Options) (string, error)`:
     - Validates `scene` (`scene.Validate()`), optional `plan` (`plan.ValidateAgainstScene(scene)`), and `opts`.
     - Emits a valid `#usda 1.0` stage header with:
       - `defaultPrim = "Stage"`
       - `upAxis = "Z"`
       - `metersPerUnit = 1`
       - `timeCodesPerSecond = <exact float fps>`
       - `framesPerSecond = <exact float fps>`
       - `startTimeCode = 0` and `endTimeCode = <max frame index across all sampled shots/cues>`
     - Defines root `def Xform "Stage"` containing:
       - `def Scope "Cameras"`: one `def Camera "<SanitizedPrimName>"` per shot (from `plan.Shots` if `plan != nil`, else `scene.Shots`, sorted deterministically by `ShotID`).
         - Static camera optical attributes: `float focalLength = <physical focal mm via optics.PhysicalFocalLength>`, `float horizontalAperture = <Sensor.WidthMM>`, `float verticalAperture = <Sensor.HeightMM>`, `float2 clippingRange = (<ClipNearM>, <ClipFarM>)`.
         - Transform stack: `uniform token[] xformOpOrder = ["xformOp:translate", "xformOp:orient"]`.
         - Time-sampled `double3 xformOp:translate.timeSamples = { ... }` (meters in `StageSpace`, sampling `RigMove` via `vcam.SampleRigMove` when a cue targeting the shot includes `RigMove`, else vantage position) and `quatf xformOp:orient.timeSamples = { ... }` (USD quaternion order `(w, x, y, z)` from `coords.AttitudeToQuat`, sampling transitions via `vcam.SampleTransition`).
         - Custom metadata string attributes (`custom string cine:sceneId`, `custom string cine:shotId`, `custom string cine:slotId`) with proper USD string escaping (and control characters stripped/escaped).
       - Optional `def Scope "Spots"` and `def Scope "Subjects"` with deterministic sorted `def Xform` prims carrying `double3 xformOp:translate`.
     - Normalize all `-0.0` floats to `+0.0` and sanitize prim identifiers to valid USD tokens (`[A-Za-z_][A-Za-z0-9_]*`).
     - Repeated calls on the same input must be byte-for-byte identical.

3. **CLI (`cmd/cine-fx-usda`):**
   - Flags: `--scene <path>` (required), `--plan <path>` (optional `cine.ShotPlan` JSON), `--fps` (default `"24/1"`), `--sensor` (default `"fullframe"`, supporting `"fullframe"`, `"super35"`, `"1inch"`), `--clip-near` (default `0.1`), `--clip-far` (default `10000`), `--out <path>` (default stdout; atomic file write when set).
   - Separate `run(args []string, stdout, stderr io.Writer) error` for clean `-race` tests.

### Verification
- Pure Go stdlib + existing `cine-fx` / `cine-domain` packages only (`GOPROXY=off`).
- Write thorough `-race` tests covering `#usda 1.0` header metadata, USD `(w, x, y, z)` quaternion convention & unit-norm checks, focal/aperture scaling for FullFrame vs Super35, `RigMove` + `TransitionSpec` timeSamples, `-0.0` elimination, identifier sanitization, determinism, invalid inputs, and CLI stdout/file output.
- Run `bash scripts/ci.sh` (`gofmt`, `go vet`, `go test -race`, `golangci-lint`) with `0` issues and `>= 85%` coverage on `pkg/usda` and `cmd/cine-fx-usda`.
