Implement package `freed` (`pkg/freed/doc.go`, `pkg/freed/packet.go`, `pkg/freed/smoother.go`, `pkg/freed/listener.go`, `pkg/freed/freed_test.go`) in `github.com/bdkaizer/cine-fx` for inbound 29-byte FreeD D1 camera-tracking packet decoding, quaternion/position smoothing, and hardened UDP ingest into Blender/UE5/ENU transforms.

### Domain Context
This repository already implements `pkg/coords` (`StageToBlender`, `StageToUE5`, `AttitudeToQuat`, `Slerp`, `Quat`, `BlenderCoord`, `UE5Coord`), `pkg/geopose` (`StageToENU`, `ENUCoord`), and `pkg/optics` over `github.com/bdkaizer/cine-domain/pkg/cine` (`v0.3.2`).
`staged` emits standard 29-byte FreeD D1 packets (`0xD1`, CameraID, signed 24-bit big-endian Pan/Tilt/Roll scaled by `32768` per degree, signed 24-bit big-endian X/Y/Z scaled by `64` per mm, unsigned 24-bit Zoom & Focus, 2-byte Spare, and checksum `(0x40 - sum(bytes[0:28])) & 0xFF`).
Do NOT modify any existing packages; add ONLY `pkg/freed/`.

### Requirements

1. **FreeD D1 Wire Codec (`packet.go`):**
   - Export constants: `MessageTypeD1 byte = 0xD1`, `PacketSize = 29`.
   - Export errors: `ErrInvalidPacketLength`, `ErrInvalidMessageType`, `ErrChecksumMismatch`, `ErrOutOfRange`, `ErrInvalidAlpha`, `ErrInvalidAddr`.
   - Export `Packet`: `CameraID uint8`, `PanDeg`, `TiltDeg`, `RollDeg float64`, `PosXMM`, `PosYMM`, `PosZMM float64`, `Zoom`, `Focus uint32`, `Spare uint16`.
   - Export `EncodeD1(p Packet) ([PacketSize]byte, error)` and `DecodeD1(buf []byte) (Packet, error)`:
     - Exact 24-bit signed two's-complement big-endian encoding/decoding (`Pan/Tilt/Roll` in `[-180, 180]` deg with scale `32768`; `PosX/PosY/PosZ` in `[-131072, 131071.984375]` mm with scale `64`; `Zoom`/`Focus` in `[0, 0xFFFFFF]`; reject `NaN`/`Inf` and out-of-range values with `ErrOutOfRange`).
     - Validate packet length (`29`), message type (`0xD1`), and checksum `(0x40 - sum(buf[0:28])) & 0xFF`.
   - Export `PacketToStageTransform(p Packet, geoOrigin *cine.GeoPose) (FrameUpdate, error)`:
     - Projects `(PosXMM/1000, PosYMM/1000, PosZMM/1000)` as `cine.StageCoord`, converts `Pan/Tilt/Roll` to `cine.Attitude` (rounded to `DeciDegree`, clamped cleanly) and exact `coords.Quat`, computes `coords.StageToBlender`, `coords.StageToUE5`, and optional `*geopose.ENUCoord` when `geoOrigin != nil`.
     - Export `FrameUpdate` JSON struct: `CameraID uint8`, `ReceivedAt time.Time`, `StagePos cine.StageCoord`, `BlenderPos coords.BlenderCoord`, `UE5Pos coords.UE5Coord`, `Quat coords.Quat`, `GeoENU *geopose.ENUCoord`, `Zoom uint32`, `Focus uint32`, `Smoothed bool`.

2. **Per-Camera Exponential + SLERP Tracking Smoother (`smoother.go`):**
   - Export `Smoother` (`NewSmoother(alpha float64) (*Smoother, error)` where `alpha` must be finite in `(0, 1]`; `alpha == 1.0` is pass-through).
   - `Smooth(update FrameUpdate) FrameUpdate`:
     - Race-safe per-`CameraID` state.
     - First packet for a camera initializes state verbatim (`Smoothed: false`).
     - Subsequent packets blend `StagePos` linearly by `alpha`, blend orientation via `coords.Slerp(prevQuat, nextQuat, alpha)` (shortest arc, normalized), recompute `BlenderPos`, `UE5Pos`, and `GeoENU` (if present), and set `Smoothed: alpha < 1.0`.
   - `Reset(cameraID uint8)` and `ResetAll()`.

3. **Hardened UDP Ingest Listener (`listener.go`):**
   - Export `ListenerOption`: `WithGeoOrigin(*cine.GeoPose)`, `WithSmootherAlpha(float64)`, `WithClock(func() time.Time)`, `WithMaxPacketBytes(int)` (default `64`), `WithOnUpdate(func(FrameUpdate))`, `WithOnError(func(error))`.
   - Export `ListenerStats` JSON struct: `PacketsReceived`, `PacketsDecoded`, `PacketsDropped`, `ActiveCameras int`, `LastPacketAt time.Time`.
   - Export `Listener` (`NewListener(listenAddr string, opts ...ListenerOption) (*Listener, error)` supporting `"127.0.0.1:0"` for ephemeral test ports):
     - `Addr() net.Addr` (returns bound UDP address).
     - `Run(ctx context.Context) error` (reads UDP datagrams using bounded read deadlines so `ctx` cancellation exits promptly without goroutine leaks; malformed/checksum-failed packets increment `PacketsDropped` and notify `onError` without crashing the loop).
     - `Latest(cameraID uint8) (FrameUpdate, bool)`, `Snapshot() []FrameUpdate` (sorted by `CameraID`), `Stats() ListenerStats`, `Close() error` (idempotent).

### Verification
- Pure Go stdlib + existing `cine-fx` / `cine-domain` packages only (`GOPROXY=off`).
- Write thorough `-race` tests covering D1 golden vectors, signed 24-bit boundaries, checksum & range errors, SLERP wraparound smoothing across `±180°` pan, live loopback UDP ingest (`127.0.0.1:0`), malformed packet resilience, concurrent `Snapshot()`/`Stats()` reads, and clean context shutdown.
- Run `bash scripts/ci.sh` (`gofmt`, `go vet`, `go test -race`, `golangci-lint`) with `0` issues and `>= 85%` coverage on `pkg/freed`.
