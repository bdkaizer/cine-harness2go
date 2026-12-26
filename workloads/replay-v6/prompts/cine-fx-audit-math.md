Fix five numerical overflow, precision, and LUT-validation bugs in `pkg/optics/optics.go` and `pkg/lenscal/profile.go` in `github.com/bdkaizer/cine-fx`:

### Defects to Fix
1. **`optics.TwinApertureForDOF` tiny-sensor overflow (`pkg/optics/optics.go`):** Computing `dst.CropFactor() / src.CropFactor()` overflows to `+Inf / +Inf = NaN` on tiny finite sensors (e.g. `1e-310`). Compute the dimensionless diagonal ratio directly from primitive sensor dimensions (`dstDiag / srcDiag` scaled safely) and guard finite output.
2. **`optics.EquivalentFocalLength` huge-sensor diagonal overflow (`pkg/optics/optics.go`):** When `math.Hypot(w, h)` overflows to `+Inf`, returning `0.0, nil` silently masks overflow. Scale safely or return a non-finite error rather than `(0, nil)`.
3. **`optics.ComputeDOF` intermediate overflow & cancellation (`pkg/optics/optics.go`):** Guard `f*f/(N*c)` against intermediate `f*f` overflow by factoring `(f/N)*(f/c)`, avoid catastrophic cancellation in `hyperfocal - focalMM`, and verify finite results.
4. **`lenscal.ToOpenCVParams` intrinsics overflow (`pkg/lenscal/profile.go`):** Avoid premature `effFocal * widthPx` overflow (compute `effFocal * (float64(widthPx) / sensor.WidthMM)`) and return an error if any resulting camera matrix element is non-finite instead of returning `+Inf` with `err == nil`.
5. **`lenscal.Profile.Validate` duplicate knots & deterministic sort (`pkg/lenscal/profile.go`):** Reject duplicate `(FocalMM, FocusDistMM)` coordinate knots with `ErrInvalidProfile` and use deterministic full-key tie-breaking in sample sorting.

### Verification
- Add fail-first `-race` regression tests in `pkg/optics` and `pkg/lenscal` covering all five bugs.
- Run `go test -race ./pkg/optics/... ./pkg/lenscal/...` and `go vet ./...` (`GOPROXY=off`).
