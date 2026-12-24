Implement package `optics` (`pkg/optics/optics.go` and `pkg/optics/optics_test.go`) in `github.com/bdkaizer/cine-fx` for cross-medium optical, field-of-view, depth-of-field, and look-twinning calculations across Full-Frame, APS-C/Super35, 1-inch, and virtual 3D cameras.

### Domain Context
This repository already has `github.com/bdkaizer/cine-domain/pkg/cine` (`v0.3.2`) and `pkg/vcam` (`FullFrameSensorWidthMM = 36.0`). Do NOT modify existing packages; add only `pkg/optics/`.

### Required Exported API (`package optics`)
1. **Sensor & Preset Definitions**:
   - `type SensorFormat struct { Name string; WidthMM float64; HeightMM float64; CoCMM float64 }` with `Validate() error` (rejects non-finite, `<= 0` width/height/CoC, or empty name) and `CropFactor() float64` (diagonal ratio relative to 36×24 mm full frame: `math.Hypot(36, 24) / math.Hypot(WidthMM, HeightMM)`).
   - Built-in presets: `SensorFullFrame` (36×24 mm, CoC 0.030 mm), `SensorSuper35` (24.89×14.0 mm, CoC 0.019 mm), `SensorOneInch` (13.2×8.8 mm, CoC 0.011 mm).
2. **Field-of-View & Equivalence**:
   - `type FOV struct { HorizontalDeg float64; VerticalDeg float64; DiagonalDeg float64 }`
   - `ComputeFOV(sensor SensorFormat, focalMM float64) (FOV, error)` — exact `2 * atan(dim / (2 * focalMM))` in degrees; validates finite positive `focalMM` and valid `sensor`.
   - `EquivalentFocalLength(sensor SensorFormat, physicalFocalMM float64) (float64, error)` and `PhysicalFocalLength(sensor SensorFormat, equivFocalMM float64) (float64, error)` using diagonal crop factor.
   - `TwinApertureForDOF(src SensorFormat, srcFStop float64, dst SensorFormat) (float64, error)` — returns the destination f-stop that matches background bokeh / depth-of-field across sensors (`srcFStop * src.CropFactor() / dst.CropFactor()`), rejecting non-finite or `<= 0` f-stops.
3. **Depth of Field & Exposure**:
   - `type DOFResult struct { HyperfocalMM float64; NearLimitMM float64; FarLimitMM float64; InfiniteFar bool; TotalDOFMM float64 }`
   - `ComputeDOF(sensor SensorFormat, focalMM, fStop, focusDistMM float64) (DOFResult, error)`:
     - Hyperfocal distance: $H = \frac{f^2}{N \cdot c} + f$
     - Near limit: $D_n = \frac{s \cdot (H - f)}{H + s - 2f}$ (for $s > f$; reject $s \le f$ with sentinel error `ErrFocusInsideFocalLength`)
     - Far limit: when $s \ge H$, set `InfiniteFar = true`, `FarLimitMM = math.Inf(1)`, `TotalDOFMM = math.Inf(1)`; otherwise $D_f = \frac{s \cdot (H - f)}{H - s}$ and `TotalDOFMM = D_f - D_n`.
   - `ShutterAngleToExposureSec(shutterAngleDeg float64, fps cine.FrameRate) (float64, error)` and `ExposureSecToShutterAngle(exposureSec float64, fps cine.FrameRate) (float64, error)` validating `0 < shutterAngleDeg <= 360`, valid `fps`, and positive finite `exposureSec`.
4. **Sentinel Errors**:
   - `ErrInvalidSensor`, `ErrInvalidFocalLength`, `ErrInvalidAperture`, `ErrFocusInsideFocalLength`, `ErrInvalidShutter`, `ErrNonFinite`.

### Verification
Write thorough unit and analytical-oracle tests in `pkg/optics/optics_test.go` (full-frame 50mm f/2.8 hyperfocal & near/far analytical checks, focus >= hyperfocal infinite-far boundary, focus <= focal length rejection, crop-factor & aperture-twinning reciprocity, 180° @ 24fps = 1/48s exact check, NaN/Inf/negative input rejections) and ensure `GOWORK=off BASH_ENV= bash scripts/ci.sh` passes with 0 lint issues and high coverage.
