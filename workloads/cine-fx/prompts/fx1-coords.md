Implement package `pkg/coords` in `github.com/bdkaizer/cine-fx` for coordinate-frame and attitude translations between `cine-domain` (`StageSpace`) and 3D virtual-production engines (Unreal Engine 5 and Blender), following `docs/CINE_FX_SPEC.md`:

Requirements:
1. Define typed engine coordinate structs (`UE5Coord` in centimeters, `BlenderCoord` in meters) and exact finite-checked conversion functions:
   - `StageToUE5(c cine.StageCoord) (UE5Coord, error)` and `UE5ToStage(c UE5Coord) (cine.StageCoord, error)` implementing `(X_ue, Y_ue, Z_ue) = (Y_stage * 100, X_stage * 100, Z_stage * 100)`.
   - `StageMMToUE5(c cine.StageCoordMM) (UE5Coord, error)` converting millimeter stage coordinates cleanly.
   - `StageToBlender(c cine.StageCoord) (BlenderCoord, error)` and `BlenderToStage(c BlenderCoord) (cine.StageCoord, error)` preserving right-handed Z-up meters cleanly.
   - Reject NaN/Inf inputs with a sentinel error `ErrNonFiniteCoord`.
2. Define unit quaternion `Quat{W, X, Y, Z float64}` with `Normalize()`, `Validate()`, `Slerp(a, b Quat, t float64) (Quat, error)` (shortest-arc spherical linear interpolation handling antipodal double-cover), and `AttitudeToQuat(a cine.Attitude) (Quat, error)` / `QuatToAttitude(q Quat) (cine.Attitude, error)` for intrinsic `Z-X'-Y''` (`Pan`, `Tilt`, `Roll` in `cine.DeciDegree`), preserving horizon-lock when `Roll == 0` and handling near `±90°` tilt without NaNs.
3. Keep `pkg/coords` pure Go (stdlib + `github.com/bdkaizer/cine-domain/pkg/cine` only). Add thorough table-driven unit tests and round-trip/fuzz tests in `pkg/coords/coords_test.go`, and pass `GOWORK=off BASH_ENV= bash scripts/ci.sh`.
