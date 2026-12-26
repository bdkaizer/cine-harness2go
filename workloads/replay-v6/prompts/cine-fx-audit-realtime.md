Resolve the deep-audit security, concurrency, deep-clone, numerical, and recovery defects across real-time packages in `github.com/bdkaizer/cine-fx` (`pkg/receiver`, `pkg/freed`, `pkg/capture`, `pkg/syncalign`, `cmd/cine-fx-bridge`, `cmd/cine-fx-capture`):

### Defects to Fix
1. **`pkg/receiver/receiver.go`:**
   - Enforce same-origin (`Sec-Fetch-Site`/`Origin`) CSRF checks and `application/json` `Content-Type` validation on `POST /v1/parallel-sync` (rejecting cross-origin and `text/plain` simple POSTs).
   - Deep-clone nested slices/pointers inside embedded `ParallelSyncPayload.Pair` (`LiveShotSpec.Keyframes`, `ExposureOverride`, etc.) in `cloneTransform` and `Translate` so mutating caller or snapshot slices never aliases internal state.
   - Chain non-nil callbacks in `WithOnTransform` (ignoring `nil`).
2. **`cmd/cine-fx-bridge/main.go`:**
   - Fail closed when `--bearer-token-env` is specified but the named environment variable is unset or empty (return an error instead of serving unauthenticated).
   - Synchronize concurrent `stderr` writes inside the `onTransform` callback with a mutex.
3. **`pkg/freed/smoother.go` & `pkg/freed/listener.go`:**
   - Reject/ignore non-finite `StagePos`/`GeoENU` updates in `Smoother.Smooth` so a single `NaN`/`Inf` packet cannot permanently poison `state[cameraID]`.
   - Clamp or reject `WithMaxPacketBytes` values below `PacketSize` (`29`) so valid FreeD D1 packets are never silently truncated.
   - Chain non-nil callbacks in `WithOnUpdate` and `WithOnError` (ignoring `nil`).
4. **`pkg/syncalign/align.go`:**
   - Guard OLS sums, slope, offset, drift, and residuals in `EstimateDriftPPM` against overflow/non-finite results (returning an error instead of `(0,0,0,nil)` or `NaN`/`Inf`).
5. **`pkg/capture/log.go`, `pkg/capture/replayer.go` & `cmd/cine-fx-capture/main.go`:**
   - Clean up `.compact.tmp` and keep store state consistent (closed/safe) if `os.Rename` or reopen fails in `Compact()`.
   - Format `ExportCZML` clock intervals with `time.RFC3339Nano` so sub-second captures preserve non-zero intervals.
   - Emit a warning to `stderr` in `cmd/cine-fx-capture` when `RecoveryReport.CorruptLines` is non-empty instead of silently discarding the report.

### Verification
- Add fail-first `-race` regression tests covering every defect above.
- Run `go test -race ./pkg/receiver/... ./pkg/freed/... ./pkg/capture/... ./pkg/syncalign/... ./cmd/cine-fx-bridge/... ./cmd/cine-fx-capture/...` and `go vet ./...` (`GOPROXY=off`).
