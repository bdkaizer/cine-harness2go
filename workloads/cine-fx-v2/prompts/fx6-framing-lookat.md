Implement package `framing` (`pkg/framing/framing.go` and `pkg/framing/framing_test.go`) in `github.com/bdkaizer/cine-fx` for StageSpace Look-At solving, camera frustum projection, and `FramingSize` verification.

### Domain Context
This repository already implements `pkg/coords` (`AttitudeToQuat`, `QuatToAttitude`, `StageToUE5`, `StageToBlender`, `Quat`) and `pkg/vcam` (`HorizontalFOVDeg`) over `github.com/bdkaizer/cine-domain/pkg/cine` (`v0.3.2`).
Canonical `StageSpace` axes: `+X` Right, `+Y` Forward, `+Z` Up (meters). `cine.Attitude` uses integer `DeciDegree` (`Pan`, `Tilt`, `Roll`, intrinsic `Z-X′-Y″`, `Pan=0, Tilt=0, Roll=0` looks along `+Y` with `+Z` up).
Do NOT modify existing packages; add only `pkg/framing/` and import `pkg/coords` and `cine` directly.

### Required Exported API (`package framing`)
1. **Sentinel Errors**:
   - `ErrCoincidentPoints`, `ErrInvalidSubject`, `ErrInvalidCamera`, `ErrSubjectBehindCamera`, `ErrInvalidAspectRatio`.
2. **Look-At Solver**:
   - `LookAtAttitude(cameraPos, targetPos cine.StageCoord) (cine.Attitude, error)`:
     - Validates finite coordinates and rejects coincident points (`distance < 1e-9` -> `ErrCoincidentPoints`).
     - Computes exact horizon-locked (`Roll == 0`) `cine.Attitude` aiming the camera's forward axis (`+Y` rotated by `AttitudeToQuat(att)`) directly toward `targetPos - cameraPos`, handling straight-up (`+Z`, `Tilt = +900`) and straight-down (`-Z`, `Tilt = -900`) singular zenith/nadir targets cleanly without NaN.
   - `ForwardRightUp(att cine.Attitude) (forward, right, up [3]float64, err error)` — returns orthonormal camera basis vectors in `StageSpace` derived consistently with `coords.AttitudeToQuat(att)`.
3. **Frustum Projection & Framing Verification**:
   - `type Projection struct { NDCX float64; NDCY float64; DepthM float64; InFrustum bool }` (where `NDCX, NDCY in [-1, 1]` and `DepthM > 0` means inside the camera frustum).
   - `ProjectPoint(cameraPos cine.StageCoord, att cine.Attitude, equivFocalMM cine.Millimeter, aspectRatio float64, worldPt cine.StageCoord) (Projection, error)` — validates finite inputs, positive `aspectRatio` (e.g. `16.0/9.0`), valid `att`, and `equivFocalMM` (using `vcam.HorizontalFOVDeg`), returns `ErrSubjectBehindCamera` when `DepthM <= 0` (while still populating `DepthM`).
   - `type FramingCheck struct { Center Projection; VerticalFillFrac float64; SuggestedSize cine.FramingSize; HorizonLocked bool; AngularErrorDeg float64 }`
   - `VerifySubjectFraming(cameraPos cine.StageCoord, att cine.Attitude, equivFocalMM cine.Millimeter, aspectRatio float64, subjectCenter cine.StageCoord, subjectHeightM float64) (FramingCheck, error)`:
     - Projects `subjectCenter`, computes angular error between the camera's forward vector and unit vector to `subjectCenter`, computes `VerticalFillFrac = subjectHeightM / (2 * DepthM * tan(vFOV/2))`, classifies `SuggestedSize` into `cine.FramingSize` buckets (`FrameExtremeCloseUp` >= 0.85, `FrameCloseUp` >= 0.55, `FrameMedium` >= 0.30, `FrameWide` >= 0.12, else `FrameExtremeWide` — check exact `cine.FramingSize` constants via `go doc github.com/bdkaizer/cine-domain/pkg/cine`), and sets `HorizonLocked = (att.Roll == 0)`.

### Verification
Write thorough tests in `pkg/framing/framing_test.go` using independent analytical basis/isometry checks (cardinal axes `+Y`, `+X`, `-X`, `-Y`, `+Z` zenith, `-Z` nadir, compound off-axis targets verifying `LookAtAttitude` produces `< 0.15°` angular error after `DeciDegree` quantization, behind-camera rejection, off-frustum NDC bounds, vertical fill classification, NaN/Inf/zero-height rejections) and ensure `GOWORK=off BASH_ENV= bash scripts/ci.sh` passes cleanly.
