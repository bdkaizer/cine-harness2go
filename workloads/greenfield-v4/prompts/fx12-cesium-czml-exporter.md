Implement package `cesium` (`pkg/cesium/cesium.go`, `pkg/cesium/geojson.go`, `pkg/cesium/cesium_test.go`) in `github.com/bdkaizer/cine-fx` for deterministic Earth-to-Stage Cesium CZML 1.0 camera trajectory/orientation export and GeoJSON floorplan/path export.

### Domain Context
This repository already implements `pkg/geopose` (`StageToENU`, `ENUToStage`, `GeodeticToECEF`, `ECEFToGeodetic`, `ENUCoord`, `ECEFCoord`), `pkg/coords` (`AttitudeToQuat`, `Quat`), `pkg/vcam` (`SampleTransition`, `SampleRigMove`, `FrameSample`), and `pkg/timeline` over `github.com/bdkaizer/cine-domain/pkg/cine` (`v0.3.2`).
Do NOT modify any existing packages; add only `pkg/cesium/`.

### Requirements

1. **Geospatial Conversion & Options (`cesium.go`):**
   - Export errors: `ErrMissingGeoOrigin`, `ErrInvalidEpoch`, `ErrInvalidOptions`.
   - Export `Options`:
     - `Epoch time.Time` (UTC start timestamp for CZML availability & sample offsets; required non-zero)
     - `FPS cine.FrameRate` (default `24/1` when zero; validated)
     - `DocumentName string` (defaults to `scene.Name` or `string(scene.ID)`)
     - `IncludeSubjects bool` (default `true`)
   - Export `StageToWGS84(origin cine.GeoPose, c cine.StageCoord) (latDeg, lonDeg, elevM float64, ecef geopose.ECEFCoord, err error)`:
     - Converts local `StageSpace` meters via `geopose.StageToENU(origin, c)`, rotates ENU offset into WGS-84 ECEF relative to `GeodeticToECEF(origin.Latitude, origin.Longitude, origin.ElevationMeters)` using the exact local tangent-plane ENU→ECEF rotation matrix at `(lat, lon)`, and converts back via `geopose.ECEFToGeodetic` for geodetic coordinates. Verify analytical round-trip accuracy and cardinal directions (`HeadingDeg = 0` → `+Y` moves North, `+X` moves East, `+Z` moves Up).

2. **Cesium CZML 1.0 Export (`cesium.go`):**
   - Export `BuildCZML(scene cine.Scene, plan *cine.ShotPlan, opts Options) ([]Packet, error)` and `MarshalCZMLJSON(packets []Packet) ([]byte, error)`:
     - Requires `scene.StageSpace.GeoOrigin != nil` (returning `ErrMissingGeoOrigin` otherwise) and validates `scene`, `plan` (if non-nil), and `opts`.
     - Packet 0: canonical CZML `document` packet (`id: "document"`, `name`, `version: "1.0"`, `clock` with `interval: "<start>/<end>"`, `currentTime`, `multiplier: 1`).
     - Camera packets (sorted deterministically by `ShotID` / `CueID`):
       - Sample transitions (`vcam.SampleTransition`) and optional `RigMove` trajectories (`vcam.SampleRigMove` against `scene.Spots`) at `opts.FPS`.
       - Emit sampled `position` (`epoch` RFC3339 UTC + flat `cartesian` array `[dtSec, X, Y, Z, ...]`) in WGS-84 ECEF meters and `orientation` (`epoch` + flat `unitQuaternion` array `[dtSec, x, y, z, w, ...]`) derived via `coords.AttitudeToQuat` normalized to unit length.
       - Include `properties` bag with `scene_id`, `shot_id`, `slot_id`, `equivalent_focal_mm`.
     - Optional subject packets (`id: "subject/<id>"`, `name`, static ECEF `position`, `point` & `label` descriptors) sorted by `Subject.ID`.
     - Normalize all `-0.0` floats to `+0.0`; deterministic JSON (`SetEscapeHTML(false)`).

3. **GeoJSON Floorplan & Camera Path Export (`geojson.go`):**
   - Export `BuildGeoJSON(scene cine.Scene, plan *cine.ShotPlan, opts Options) (FeatureCollection, error)` and `MarshalGeoJSON(fc FeatureCollection) ([]byte, error)`:
     - Produces a valid RFC 7946 `FeatureCollection` (`type: "FeatureCollection"`, `features: [...]`) containing:
       - `Point` features (`[lon, lat, elevM]`) for `GeoOrigin`, every `Vantage`, every `StageSpot`, and every `Subject` (sorted deterministically).
       - `LineString` features for every `Cue.RigMove` connecting `FromSpot` → `ToSpot` in WGS-84 `[lon, lat, elevM]`.

### Verification
- Pure Go stdlib + existing `cine-fx` / `cine-domain` packages (`GOPROXY=off`).
- Write thorough `-race` tests (including analytical ENU→ECEF cardinal-direction oracle checks, CZML packet schema & clock interval checks, unit-quaternion norm invariants, GeoJSON RFC 7946 `[lon, lat, elev]` ordering, determinism, and missing `GeoOrigin`/invalid input errors).
- Run `bash scripts/ci.sh` (`gofmt`, `go vet`, `go test -race`, `golangci-lint`) with `0` issues and `>= 85%` coverage on `pkg/cesium`.
