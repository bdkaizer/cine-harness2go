---
name: go-numeric-transforms
description: Numerical invariants and non-degenerate verification matrix for Go coordinate transforms, quaternions, geodesy (ENU/ECEF), and rational-FPS sampling.
---
# Go Numerical Transforms & Sampling Practitioner Guide

Use this skill whenever implementing or modifying invertible floating-point mathematical/coordinate transforms (forward/inverse pairs), quaternion rotations, geodetic conversions, easing curves, or rational frame-rate samplers.

## 1. Numerical & Domain Invariants

1. **Singular & polar-axis branches:** Never assume a forward transform hits an exact singular input (e.g., IEEE-754 `math.Cos(math.Pi/2) != 0`, so forward-transformed poles produce tiny nonzero `p ≈ 1e-10` instead of `p == 0`). Guard singular branches explicitly (both exact zero and near-singular tolerance where needed) and keep elevation/angle splits symmetric.
2. **Overflow-safe intermediate scaling & finite-output guards:** Avoid multiplying large magnitudes (`math.MaxFloat64`) by large constants before `math.Atan2` or `math.Hypot`; scale by dimensionless ratios (e.g., `1 - f`) and guard all inputs and outputs with `math.IsNaN`/`math.IsInf` checks before returning.
3. **Iterative refinement & analytical Jacobians:** For non-linear geodetic inversions (such as Bowring's method), run 1–3 refinement iterations so mid-latitude and high-altitude (LEO/GEO) inputs converge within strict angular/linear tolerances. For smooth 2D/3D nonlinear inversions (e.g., 5-parameter Brown-Conrady lens undistortion), use an analytical Jacobian Newton-Raphson loop with explicit near-singular determinant guards to achieve `< 1e-12` round-trip accuracy and deterministic non-convergence errors.
4. **Exact rational time stepping:** When sampling at a rational `FrameRate` (`Num/Den`), reduce the fraction and compute frame timestamps / normalized progress via exact `math/big.Rat` (or exact integer cross-multiplication) before converting to `float64` once, avoiding accumulated drift and double-rounding.
5. **Composed `Validate()` & `omitzero` traps:** Check whether upstream structs treat zero-value fields as omitted (`omitzero`) vs required, and verify cross-entity references (such as partner slots or fallback defaults when a nested field is zero).
6. **JSON-safe floats (`±Inf`, `NaN`, `-0.0`) & quaternion wire order:** Sanitize `math.IsInf`/`math.IsNaN` values (e.g., hyperfocal far-limit `+Inf` -> `0` with an explicit boolean flag) before `encoding/json` marshaling, and normalize `-0.0` to `+0.0` (`if v == 0 { return 0 }`) across all emitted floats so serialized JSON never emits `-0`. Verify whether wire formats expect scalar-last `[x, y, z, w]` vs Go scalar-first `{W, X, Y, Z}` quaternion component order.

## 2. Verification Matrix (Avoid Degenerate Tests)

Round-trip tests (`f⁻¹(f(x)) ≈ x`) and presence-only checks (`!= nil`, `> 0`, `||q|| == 1`) can mask symmetric sign/axis bugs, component swaps, and exact singular branches. Always include:
1. **Direct singular-input tests in the inverse domain:** Construct exact singular inputs directly (e.g., `{0, 0, ±R}` polar axis, antipodal quaternions `dot ≈ -1`, zero-duration transitions) so floating-point rounding in the forward transform cannot bypass the singular branch.
2. **Independent non-round-trip analytical oracles:** Verify exact basis-vector mappings at **non-zero `(lat, lon)`** (e.g., `(0°, 90°)` and mid-latitudes — `(0°, 0°)` alone zeros out 5 of 8 ENU→ECEF matrix entries), component-by-component quaternion values and axis-rotation signs on known unit vectors, exact optical/exposure formulas within tight epsilon, and directional perturbation signs.
3. **Non-midpoint curve checks & isometry:** Test easing curves (e.g., `EasingInOut`) at `t = 0.25` and `t = 0.75` (not just `t = 0.5`, where linear and S-curves coincide), check unreduced vs reduced rational FPS equivalence, and assert 3D Euclidean distance/norm isometry across rigid transforms.
4. **Extreme-magnitude, `-0.0`, & invalid-input tests:** Exercise `NaN`, `±Inf`, and `math.MaxFloat64` overflow inputs so every overflow/validation guard branch is reachable and covered. Verify `-0.0` absence in marshaled JSON using a JSON number-token boundary regex (e.g., `(?:^|[\s,\[:])-0(?:\.0+)?(?:$|[\s,\]}])`), never bare `strings.Contains(raw, "-0")` (which false-positives on negative decimals like `-0.08`).
