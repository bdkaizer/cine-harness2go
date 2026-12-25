Implement package `plate` (`pkg/plate/plate.go`, `pkg/plate/plate_test.go`) and CLI `cmd/cine-fx-plate` (`main.go`, `main_test.go`) in `github.com/bdkaizer/cine-fx` for deterministic cross-medium slate-plate & look-twinning compositing manifests.

### Domain Context
This repository already implements `pkg/coords` (`StageToBlender`, `StageToUE5`, `AttitudeToQuat`), `pkg/geopose` (`StageToENU`, `GeodeticToECEF`), `pkg/optics` (`SensorFormat`, `SensorFullFrame`, `SensorSuper35`, `SensorOneInch`, `PhysicalFocalLength`, `TwinApertureForDOF`, `ComputeFOV`, `ComputeDOF`, `ShutterAngleToExposureSec`), `pkg/vcam` (`HorizontalFOVDeg`), and `pkg/cinefx` (`DecodeScene`) over `github.com/bdkaizer/cine-domain/pkg/cine` (`v0.3.2`).
Do NOT modify any existing packages; add only `pkg/plate/` and `cmd/cine-fx-plate/`.

### Requirements

1. **Plate Types & Sensor/Engine Parsing (`pkg/plate`):**
   - Define `PlateKind` enum with `IsValid()`: `PlateCleanBackdrop`, `PlateHDRISphere`, `PlateFocusChart`, `PlateLiveAction`.
   - Define `SensorPreset` lookup (`ParseSensorPreset(name string) (optics.SensorFormat, error)` supporting `"fullframe"`, `"super35"`, `"apsc"`, `"1inch"`).
   - Define `BuildOptions`:
     - `SourceSensor optics.SensorFormat` (default `optics.SensorFullFrame`)
     - `TargetSensor optics.SensorFormat` (default `optics.SensorFullFrame`)
     - `SourceFStop float64` (default `2.8`, must be finite `> 0`)
     - `FocusDistanceMM float64` (default `3000.0`, finite `> 0`)
     - `FPS cine.FrameRate` (default `24000/1001`, validated)
     - `DefaultPlateKind PlateKind` (default `PlateCleanBackdrop`)
   - Define `OpticalTwin` JSON struct: `SourceSensorName`, `TargetSensorName`, `EquivalentFocalMM`, `SourcePhysicalFocalMM`, `TargetPhysicalFocalMM`, `SourceFStop`, `TwinnedFStop`, `HorizontalFOVDeg`, `VerticalFOVDeg`, `ExposureSec`, `DOF optics.DOFResult`.
   - Define `PlateRecord` JSON struct capturing a single plate/take entry:
     - `PlateID string`, `Kind PlateKind`, `SceneID cine.SceneID`, `ShotID cine.ShotID`, `TakeNumber uint32`, `SlotID cine.SlotID`, `VantageID cine.VantageID`, `Role cine.ShotRole`, `Realm cine.Realm`, `Look *cine.LookProfile`, `SyncRef *cine.SyncReference`, `Attitude cine.Attitude`, `BlenderPos coords.BlenderCoord`, `UE5Pos coords.UE5Coord`, `Quat coords.Quat`, `GeoENU *geopose.ENUCoord`, `GeoECEF *geopose.ECEFCoord`, `Optical OpticalTwin`, `HorizonLocked bool` (`Roll == 0`).
   - Define `PlateManifest` JSON struct: `SchemaVersion int` (`1`), `SceneID cine.SceneID`, `SceneName string`, `FPS cine.FrameRate`, `Plates []PlateRecord`.

2. **Manifest Builder & Deterministic Serialization (`pkg/plate`):**
   - `BuildManifest(scene cine.Scene, takes []cine.Take, opts BuildOptions) (PlateManifest, error)`:
     - Validates `scene`, every take (`tk.Validate()`), and `opts`.
     - Synthesizes deterministic `PlateRecord`s: when `takes` is non-empty, correlates each take (sorted by `TakeNumber`) with its `ShotSpec` (and `RolePlateCapture` / `ParallelPair` metadata, `LookProfile`, `Vantage`, `Keyframes[0]`, and `StageSpace.GeoOrigin`); when `takes` is empty, synthesizes plate specs for every `RolePlateCapture` shot (or all shots if none are tagged `RolePlateCapture`), sorted deterministically by `ShotID`.
     - Computes `OpticalTwin` via `pkg/optics` (`PhysicalFocalLength`, `TwinApertureForDOF`, `ComputeFOV`, `ComputeDOF`, and `ShutterAngleToExposureSec` when `Look.ShutterAngleDeg > 0`), transforms pose via `pkg/coords` (and `pkg/geopose` when `GeoOrigin != nil`), and normalizes `-0.0` floats to `+0.0`.
   - `MarshalManifestJSON(m PlateManifest) ([]byte, error)`: deterministic indented JSON with `SetEscapeHTML(false)`.

3. **CLI (`cmd/cine-fx-plate`):**
   - Flags: `--scene <path>` (required), `--takes <path>` (optional JSON array of `cine.Take`), `--src-sensor` (default `"fullframe"`), `--dst-sensor` (default `"fullframe"`), `--fstop` (default `2.8`), `--focus-mm` (default `3000`), `--fps` (default `"24000/1001"`), `--out <path>` (default stdout; atomic write when file path given).
   - Separate `run(args []string, stdout, stderr io.Writer) error` for clean `-race` testing.

### Verification
- Pure Go stdlib + existing `cine-fx` / `cine-domain` packages (`GOPROXY=off`).
- Run `bash scripts/ci.sh` (`gofmt`, `go vet`, `go test -race`, `golangci-lint`) with `0` issues and `>= 85%` coverage on all new packages.
