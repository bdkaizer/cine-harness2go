Implement package `export` (`internal/export/doc.go`, `timecode.go`, `edl.go`, `csv.go`, `otio.go`, `export_test.go`) in `github.com/bdkaizer/staged` for deterministic post-production editorial interchange (CMX 3600 EDL, DaVinci Resolve / Avid Marker CSV, and OpenTimelineIO `.otio` JSON) from recorded `[]cine.Take` logs.

### Domain Context & Strict Boundaries
- `github.com/bdkaizer/staged` enforces a strict two-role Spec vs. Go path fence and `internal/unit` zero-OS/zero-wire purity in `scripts/ci.sh`.
- Do NOT modify `internal/unit/`, `spec/`, or `internal/testdata/`. Add ONLY `internal/export/` consuming `github.com/bdkaizer/cine-domain/pkg/cine` (`Take`, `Scene`, `ShotPlan`, `SyncReference`, `SMPTETimecode`, `FrameRate`) and pure Go stdlib (and optionally `internal/sanitize` if helpful).
- Note `staged/scripts/ci.sh` also compiles for `linux/arm64`, `darwin/arm64`, and `windows/amd64` with `CGO_ENABLED=0`.

### Requirements

1. **Shared Options & Deterministic Timecode Arithmetic (`doc.go`, `timecode.go`):**
   - Define `Options` struct:
     - `Title string` (timeline/EDL title; defaults to `scene.Name` or `scene.ID` or `"STAGED_EXPORT"`)
     - `DefaultFPS cine.FrameRate` (default `24/1` when unset; validated via `Validate()`)
     - `DropFrame bool` (validated via `SupportsDropFrame()` when `true`)
     - `DefaultTakeDurationMS uint32` (fallback clip duration when a take lacks end/wall-clock duration, default `5000` ms)
     - `IncludeAborted bool` (when `false`, filter out takes whose status is aborted/non-complete; document and test both modes)
   - Export `FormatSMPTETimecode(tc cine.SMPTETimecode) string` (`HH:MM:SS;FF` when `DropFrame`, `HH:MM:SS:FF` when non-drop-frame) and exact integer frame-count conversions (`TimecodeToFrames`, `FramesToTimecode`, `AddFrames`, `DurationToFrames`) supporting both non-drop-frame and 29.97/59.94 SMPTE drop-frame (skipping frames `0,1` at 29.97 or `0,1,2,3` at 59.94 on every minute not divisible by 10).
   - Validate all input takes (`tk.Validate()`) and sort deterministically by `TakeNumber` without mutating caller slices.

2. **CMX 3600 EDL Exporter (`edl.go`):**
   - Export `ExportCMX3600EDL(takes []cine.Take, scene *cine.Scene, plan *cine.ShotPlan, opts Options) (string, error)`.
   - Emit canonical CMX 3600 text:
     - `TITLE: <sanitized title>`
     - `FCM: DROP FRAME` or `FCM: NON-DROP FRAME`
     - Sequential 3-digit edit events (`001`, `002`, ...) with clean ASCII 8-char reel IDs, `V     C`, source in/out and record in/out SMPTE timecodes (contiguous record timeline starting at `01:00:00:00` or `01:00:00;00`).
     - `* FROM CLIP NAME: <sanitized clip name>` and `* COMMENT: <sanitized scene/shot/take/units/status>` lines with all CR/LF/control characters stripped/escaped so untrusted metadata can never inject forged EDL records.

3. **DaVinci Resolve / Avid Marker CSV Exporter (`csv.go`):**
   - Export `ExportMarkersCSV(takes []cine.Take, scene *cine.Scene, plan *cine.ShotPlan, opts Options) ([]byte, error)`.
   - Use `encoding/csv` with deterministic column header:
     `TakeNumber,SceneID,ShotID,Status,StartTC,EndTC,DurationMS,FPS,DropFrame,WallClock,Units,Notes`
   - Sanitize every text cell against control characters AND spreadsheet CSV formula injection (neutralize leading `=`, `+`, `-`, `@`, `\t`, `\r` after trimming leading whitespace).

4. **OpenTimelineIO `.otio` JSON Exporter (`otio.go`):**
   - Export `ExportOTIOJSON(takes []cine.Take, scene *cine.Scene, plan *cine.ShotPlan, opts Options) ([]byte, error)`.
   - Produce valid, deterministic OTIO JSON (`OTIO_SCHEMA: "Timeline.1"` → `tracks: Stack.1` → `Track.1` (`kind: "Video"`) → `Clip.2` items) with exact `RationalTime.1` (`value`, `rate`) and `TimeRange.1` (`start_time`, `duration`), plus structured `metadata.cine` preserving `scene_id`, `shot_id`, `take_number`, `status`, `units`, and `sync_ref`.
   - Disable HTML escaping (`SetEscapeHTML(false)`) and guarantee byte-for-byte determinism across repeated calls.

### Verification
- Write thorough `-race` tests covering drop-frame/non-drop-frame SMPTE round-trip math across minute/10-minute boundaries, CMX 3600 formatting & CRLF injection defense, CSV formula-injection defense, OTIO schema structure & JSON determinism, aborted-take filtering, and invalid-input errors.
- Run `SKIP_LEAN=1 SKIP_DAFNY=1 bash scripts/ci.sh` (or full `bash scripts/ci.sh`) — `gofmt`, purity checks, cross-target builds, `go vet`, `go test -race`, and `golangci-lint` must all pass with `0` issues and `>= 85%` coverage on `internal/export`.
