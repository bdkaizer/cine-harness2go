Implement package `emit` (`pkg/emit/emit.go`, `pkg/emit/emit_test.go`) and CLI `cmd/cine-fx-emit` (`main.go`, `main_test.go`) in `github.com/bdkaizer/cine-fx` to compose `pkg/coords`, `pkg/geopose`, `pkg/vcam`, and `pkg/cinefx` into deterministic Blender and Unreal Engine 5 / Cesium animation-ready payloads.

### Domain Context
Do NOT modify existing packages (`pkg/coords`, `pkg/geopose`, `pkg/vcam`, `pkg/cinefx`, `cmd/cine-fx-export`). Add only `pkg/emit/` and `cmd/cine-fx-emit/`.

### Required Exported API (`package emit`)
1. **Types & Constants**:
   - `const BundleSchemaVersion = "1.0.0"`
   - `type TargetEngine string` with `TargetBlender TargetEngine = "blender"`, `TargetUE5 TargetEngine = "ue5"` and `ParseTargetEngine(raw string) (TargetEngine, error)`.
   - `type CameraTrack struct { SlotID string; ActorName string; HorizontalFOVDeg float64; Samples []TrackSample }`
   - `type TrackSample struct { Frame int; TimeSec float64; Location [3]float64; QuatXYZW [4]float64; ENU *[3]float64; ECEF *[3]float64 }`
   - `type EmitBundle struct { SchemaVersion string; Engine TargetEngine; SceneID string; FPSNum uint32; FPSDen uint32; Tracks []CameraTrack }`
2. **Core Functions**:
   - `BuildBundle(scene cine.Scene, engine TargetEngine, fps cine.FrameRate, bindings []vcam.ActorBinding) (EmitBundle, error)`:
     - Validates `scene` (`scene.Validate()`), `engine`, and `fps` (`fps.Validate()`).
     - Uses `vcam.NewSceneBinder(scene, bindings)` (if `bindings` is empty, auto-generates deterministic default bindings mapping each `CameraSlot.ID` to `ActorName = "Cam_" + string(slot.ID)` in sorted `SlotID` order).
     - For each bound camera, transforms its `Vantage` location using `coords.StageToBlender` or `coords.StageToUE5` (and if `scene.Stage.GeoOrigin != nil`, also computes `ENU` via `geopose.StageToENU` and `ECEF` via `geopose.StageToECEF`!), converts `Attitude` via `coords.AttitudeToQuat` into normalized `[X, Y, Z, W]` with `-0.0` normalized to `0.0`, and includes `HorizontalFOVDeg` via `vcam.HorizontalFOVDeg`.
     - Sorts `Tracks` deterministically by `SlotID`.
   - `MarshalBundleJSON(b EmitBundle) ([]byte, error)` — deterministic pretty-printed JSON (`SetEscapeHTML(false)`, trailing newline).
   - `RenderBlenderPython(b EmitBundle) (string, error)` — emits a clean, deterministic, self-contained Blender `bpy` Python snippet creating/positioning the camera actors, setting focal/FOV and quaternion rotation (`rotation_mode = 'QUATERNION'`) keyframes (rejecting non-Blender engine or invalid bundle; escaping all identifiers safely).
3. **CLI (`cmd/cine-fx-emit/main.go`)**:
   - Flags: `--in <scene.json>` (or `-` for stdin), `--engine <blender|ue5>` (required), `--format <json|bpy>` (default `json`; `bpy` valid only with `--engine blender`), `--fps <num/den>` (default `24/1`, supports e.g. `24000/1001`, `24/1`, `25/1`, `30/1`, `60/1`), `--out <file>` (optional; atomic temp-file + `Chmod(0o644)` + rename write, or stdout when empty).
   - Clean `run(args []string, stdin io.Reader, stdout, stderr io.Writer) int` entry point handling `-h`/`--help` with exit code `0`, invalid flags/inputs with exit code `2`, runtime/validation errors with exit code `1`.

### Verification
Write thorough unit tests in `pkg/emit/emit_test.go` and `cmd/cine-fx-emit/main_test.go` (Blender JSON, UE5 JSON with `GeoOrigin` ENU+ECEF, Blender `bpy` output determinism, `-0.0` cleanup, flag/format error paths, atomic file write, `run()` wrapper coverage) and verify `GOWORK=off BASH_ENV= bash scripts/ci.sh` passes cleanly with 0 lint issues.
