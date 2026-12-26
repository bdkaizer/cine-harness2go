Resolve the deep-audit escaping, frame-cap, exporter-parity, and CLI-hardening defects across exporter packages in `github.com/bdkaizer/cine-fx` (`pkg/emit`, `pkg/vcam`, `pkg/usda`, `pkg/cesium`, `pkg/vfxtrack`, `cmd/cine-fx-usda`, `cmd/cine-fx-chan`):

### Defects to Fix
1. **`pkg/emit/emit.go` (`RenderBlenderPython`):**
   - Sanitize EVERY interpolated field including `SchemaVersion` (preventing newline/Python code injection), stripping C0 (`0x00-0x1F`), DEL (`0x7F`), C1 (`0x80-0x9F`), and Unicode line/paragraph separators (`U+2028`, `U+2029`).
   - Emit Blender-safe rational `fps` / `fps_base` within Blender's int16 `fps` bounds (e.g. `60000/1001` → `fps = 60`, `fps_base = 1.001` instead of `fps = 60000`).
2. **`pkg/vcam/sample.go` (`buildFrameTicks`):**
   - Check `totalIntervals.IsInt64()` and enforce an explicit upper frame-count cap (`1_000_000`) before allocating slices so extreme `DurationMS * FPS` values return an error instead of OOM or negative `makeslice` panic.
3. **`pkg/usda/usda.go` (`escapeUSDString`):**
   - Strip Unicode C1 controls (`0x80-0x9F`) and Unicode line/paragraph separators (`U+2028`, `U+2029`) in addition to C0/DEL.
4. **`pkg/vfxtrack/chan.go`, `pkg/cesium/cesium.go`, `pkg/usda/usda.go`:**
   - Apply `shot.Vantage.StageAttitude(...)` (`BaseHeading`) in `vfxtrack.BuildFromScene`.
   - Guard `vfxtrack.formatFixed` against `v * math.Pow10(precision)` overflowing to `+Inf`.
   - Align `PanSweep` precedence (`Transition.PanSweep` → `RigMove.PanSweep`) consistently across `cesium`, `usda`, and `vfxtrack`.
   - Enforce monotonic `Frame` numbers and `VFOVDeg` in `(0, 180)` inside `vfxtrack.FormatChan` (matching `ParseChan`).
5. **`cmd/cine-fx-usda/main.go` & `cmd/cine-fx-chan/main.go`:**
   - Reject non-positive/non-finite `--clip-near` / `--clip-far` explicitly in `cine-fx-usda` instead of silently falling back to defaults.
   - Reject unexpected positional arguments (`fs.NArg() > 0`) in both CLIs, and call `tmp.Sync()` before atomic rename in `cine-fx-chan`.

### Verification
- Add fail-first `-race` regression tests covering every defect above.
- Run `go test -race ./pkg/emit/... ./pkg/vcam/... ./pkg/usda/... ./pkg/cesium/... ./pkg/vfxtrack/... ./cmd/cine-fx-usda/... ./cmd/cine-fx-chan/...` and `go vet ./...` (`GOPROXY=off`).
