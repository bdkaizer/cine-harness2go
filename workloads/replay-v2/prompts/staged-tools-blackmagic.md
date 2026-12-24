Add the Blackmagic Camera Control REST API v1 camera backend (`blackmagic-rest`) across `internal/adapters/camera/`, `internal/rigcfg/`, and `cmd/rs5-rigd/`, decoupled from gimbal protocols.

### Required Implementation
1. **`internal/rigcfg/rigcfg.go`**:
   - Add `CameraBlackmagicREST CameraBackend = "blackmagic-rest"` and `BlackmagicCameraConfig` (`Addr string` json `"addr,omitempty"`, `PollIntervalMS int` json `"poll_interval_ms,omitempty"`) on `CameraConfig` (`Blackmagic *BlackmagicCameraConfig` json `"blackmagic,omitempty"`).
   - Validate `camera.blackmagic.addr` when non-empty: accept `host`, `host:port`, or `http(s)://host[:port]` (rejecting non-http(s) schemes, userinfo, missing host, query/fragment, or port outside `1..65535`). Validate `camera.blackmagic.poll_interval_ms` in `[0, 60000]`.
   - Support `CameraBlackmagicREST` (including `Addr` and `PollIntervalMS`) in `Normalize()`, `Validate()`, and `Equal()`.
2. **`internal/adapters/camera/blackmagic.go`**:
   - Define `BlackmagicOptions` (`Addr string`, `HTTPClient *http.Client`, `RequestTimeout time.Duration`, `PollInterval time.Duration`, `AllowOfflineStart bool`, `BaseFocalMM cine.EquivalentFocalMM`, `Logger *slog.Logger`).
   - Define package constant `maxBlackmagicFocusMM cine.Millimeter = 10000` (and defaults: 2s request timeout, 2s poll interval, 64 KiB max response cap, base path `/control/api/v1`, default `BaseFocalMM = 35`).
   - Implement `normalizeBlackmagicBaseURL(raw string) (string, error)` accepting `host`, `host:port`, `http(s)://host[:port]`, stripping trailing slashes and any existing `/control/api/v1` suffix so normalized URLs end cleanly in `/control/api/v1` (rejecting unsupported schemes, userinfo, missing host, queries/fragments, or invalid ports).
   - Implement `BlackmagicRESTCamera` satisfying `ports.CameraPort`, `ports.CameraCapabilityProvider`, and `ports.CustomKeyTrigger`, constructed via `NewBlackmagicRESTCamera(ctx context.Context, opts BlackmagicOptions) (*BlackmagicRESTCamera, error)`:
     - Empty `Addr` runs non-blocking local dry-run mode.
     - Non-empty `Addr` uses a bounded-timeout `http.Client` that **refuses HTTP redirects** (`CheckRedirect` returns error -> mapped to `ports.ErrCameraTransport`).
     - Probes `GET /control/api/v1/transports/0/record` (`{"recording": bool}`) via `(c *BlackmagicRESTCamera) probeAndSync(ctx context.Context) error`. With `AllowOfflineStart: true`, transport probe failures leave the camera constructed in `Connected=false` / `CaptureOffline` (while still failing fast on invalid `Addr` or caller `ctx.Err()`).
     - Background polling runs when `PollInterval >= 0` (0 defaults to 2s; negative disables background polling). Track a monotonic `captureGen` counter so an in-flight stale `probeAndSync` result or error never clobbers a newer `StartCapture`/`StopCapture` state transition!
     - Caller `context.Canceled` / `context.DeadlineExceeded` must NOT mark the camera offline; transport failures and HTTP 5xx (other than 501) map to `ports.ErrCameraTransport`; HTTP `404`/`405`/`501` map to `ports.ErrCapabilityUnsupported` while keeping `Connected=true`; other 4xx return an error that is neither `ErrCameraTransport` nor `ErrCapabilityUnsupported`.
     - REST endpoints & JSON payloads:
       - `StartCapture` / `StopCapture`: `PUT /control/api/v1/transports/0/record` with `{"recording": true|false}`
       - `PulseAutofocus`: `PUT /control/api/v1/lens/focus/doAutoFocus` with `{}`
       - `DriveFocus`: `PUT /control/api/v1/lens/focus` with `{"focus": float64}` normalized linearly from `[ports.MinFocusDistanceMM, maxBlackmagicFocusMM]` into `[0.0, 1.0]`
       - `DriveZoom`: `PUT /control/api/v1/lens/zoom` with `{"focalLength": int}`
       - `SetISO`: `PUT /control/api/v1/video/iso` with `{"iso": uint32}`
       - `SetShutterAngle`: `PUT /control/api/v1/video/shutter` with `{"shutterAngle": int}` in hundredths of a degree (e.g. `180` -> `18000`)
       - `SetIris`: `PUT /control/api/v1/lens/iris` with `{"apertureStop": float64}` (tenths to f-stop float)
       - `SetWhiteBalance`: `PUT /control/api/v1/video/whiteBalance` with `{"whiteBalance": int}`
       - `TriggerCustomKey`: fail closed with `ports.ErrCapabilityUnsupported`
       - `Telemetry()`: non-blocking cached `ports.CameraTelemetry` snapshot
       - `Close()`: stops background polling, attempts a bounded stop-record flush ONLY if currently rolling (no flush when in standby), and marks closed.
3. **`cmd/rs5-rigd/config.go` & `cmd/rs5-rigd/manager.go`**:
   - Wire `CameraBlackmagicREST`, `BlackmagicAddr` (`--blackmagic-addr` / `RS5_BLACKMAGIC_ADDR`), `ToRigConfig()`, and `manager.go` backend construction for `rigcfg.CameraBlackmagicREST` (forwarding `rc.Camera.Blackmagic.PollIntervalMS` as `time.Duration(ms)*time.Millisecond` when `> 0`, and `AllowOfflineStart: bmAddr != ""`).

### Verification
Add unit tests using `httptest.NewServer` across `internal/adapters/camera`, `internal/rigcfg`, and `cmd/rs5-rigd`, and ensure `go test -race ./...` and `scripts/ci.sh` pass cleanly.
