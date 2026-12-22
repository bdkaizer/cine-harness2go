Implement package `pkg/geopose` in `github.com/bdkaizer/cine-fx` for Earth-to-Stage (`cine.GeoPose` / Cesium local ENU / WGS-84 ECEF) coordinate conversions, following `docs/CINE_FX_SPEC.md`:

Requirements:
1. Define `ENUCoord{East, North, Up float64}` (meters) and `ECEFCoord{X, Y, Z float64}` (meters on WGS-84 ellipsoid).
2. Implement `StageToENU(origin cine.GeoPose, c cine.StageCoord) (ENUCoord, error)` and `ENUToStage(origin cine.GeoPose, c ENUCoord) (cine.StageCoord, error)`:
   - Validate `origin.Validate()` and `c.Validate()`.
   - `+Y` Forward in `StageSpace` aligns with `origin.HeadingDeg` clockwise from True North (`0°` = True North, matching Cesium local ENU when `HeadingDeg == 0`).
3. Implement `GeodeticToECEF(latDeg, lonDeg, elevM float64) (ECEFCoord, error)`, `ECEFToGeodetic(c ECEFCoord) (latDeg, lonDeg, elevM float64, err error)`, and `StageToECEF` / `ECEFToStage` via the local tangent ENU frame at `origin`.
4. Add accurate round-trip unit tests (equator, mid-latitudes, heading rotations `0°/90°/180°/270°`, elevation offsets, invalid NaN/Inf/out-of-range inputs) in `pkg/geopose/geopose_test.go`, and pass `GOWORK=off BASH_ENV= bash scripts/ci.sh`.
