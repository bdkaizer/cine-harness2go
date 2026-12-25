Implement package `cesium` (`pkg/cesium/cesium.go`, `pkg/cesium/geojson.go`, `pkg/cesium/cesium_test.go`) in `github.com/bdkaizer/cine-fx` for deterministic Earth-to-Stage Cesium CZML 1.0 camera trajectory/orientation export and RFC 7946 GeoJSON floorplan/path export.

### Domain Context
This repository already implements `pkg/geopose` (`StageToENU`, `ENUToStage`, `GeodeticToECEF`, `ECEFToGeodetic`, `ENUCoord`, `ECEFCoord`), `pkg/coords` (`AttitudeToQuat`, `Quat`), `pkg/vcam` (`SampleTransition`, `SampleRigMove`, `FrameSample`), and `pkg/timeline` over `github.com/bdkaizer/cine-domain/pkg/cine` (`v0.3.2`).
Do NOT modify any existing packages; add only `pkg/cesium/`.

### Exact Exported API & Requirements
1. **Errors & Options (`cesium.go`):**
   - Export `ErrMissingGeoOrigin`, `ErrInvalidEpoch`, `ErrInvalidOptions`.
   - Export `Options{Epoch time.Time, FPS cine.FrameRate, DocumentName string, IncludeSubjects bool}` and `DefaultOptions(epoch time.Time) Options` (`FPS = 24/1`, `IncludeSubjects = true`).
   - Export `StageToWGS84(origin cine.GeoPose, c cine.StageCoord) (latDeg, lonDeg, elevM float64, ecef geopose.ECEFCoord, err error)`: converts `StageSpace` via `geopose.StageToENU`, rotates ENU into WGS-84 ECEF at `(origin.Latitude, origin.Longitude, origin.ElevationMeters)`, and derives geodetic coordinates via `geopose.ECEFToGeodetic`.
2. **CZML 1.0 Export (`cesium.go`):**
   - Export `Clock`, `Position`, `Orientation`, `PointGraphics`, `LabelGraphics`, `Packet`, `BuildCZML(scene cine.Scene, plan *cine.ShotPlan, opts Options) ([]Packet, error)`, and `MarshalCZMLJSON(packets []Packet) ([]byte, error)`.
   - Packet 0 is the CZML `document` packet (`id: "document"`, `version: "1.0"`, `clock` interval/currentTime/multiplier=1).
   - Camera packets (sorted deterministically) emit sampled ECEF `cartesian` positions and unit-quaternion `[dtSec, x, y, z, w, ...]` orientations plus `properties` (`scene_id`, `shot_id`, `slot_id`, `equivalent_focal_mm`), plus optional `subject/<id>` packets when `opts.IncludeSubjects` is true.
   - Normalize `-0.0` floats to `+0.0` and serialize deterministically with `SetEscapeHTML(false)`.
3. **GeoJSON Export (`geojson.go`):**
   - Export `Geometry`, `Feature`, `FeatureCollection`, `BuildGeoJSON(scene cine.Scene, plan *cine.ShotPlan, opts Options) (FeatureCollection, error)`, and `MarshalGeoJSON(fc FeatureCollection) ([]byte, error)`.
   - Emit RFC 7946 `Point` features (`[lon, lat, elevM]`) for `GeoOrigin`, every `Vantage`, `StageSpot`, and `Subject`, plus `LineString` features for every `Cue.RigMove` (`FromSpot` → `ToSpot`), sorted deterministically.

### Verification
- Pure Go stdlib + existing `cine-fx` / `cine-domain` packages only (`GOPROXY=off`).
- Run `go test -race ./pkg/cesium/...` and `go vet ./...` with `0` issues.
