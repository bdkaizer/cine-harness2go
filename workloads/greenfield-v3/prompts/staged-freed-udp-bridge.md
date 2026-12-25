Implement package `freed` (`internal/transport/freed/doc.go`, `packet.go`, `bridge.go`, `freed_test.go`) in `github.com/bdkaizer/staged` to provide the 29-byte FreeD D1 binary camera-tracking wire codec and an outbound UDP telemetry/ParallelPair bridge (per ADR 008).

### Domain Context & Strict Boundaries
- `github.com/bdkaizer/staged` enforces a strict two-role Spec vs. Go path fence and `internal/unit` zero-OS/zero-wire purity in `scripts/ci.sh`.
- Do NOT modify `internal/unit/`, `spec/`, or `internal/testdata/`. Add ONLY `internal/transport/freed/` and consume `internal/unit` (`unit.ParallelBridge`, `unit.ParallelSyncPayload`, `unit.EventBus`, `unit.TelemetryUpdatedEvent`, `unit.ParallelPairSyncedEvent`, `unit.Telemetry`, `unit.ErrParallelBridgeFailed`) and `github.com/bdkaizer/cine-domain/pkg/cine`.
- Note `staged/scripts/ci.sh` also compiles for `linux/arm64`, `darwin/arm64`, and `windows/amd64` with `CGO_ENABLED=0`.

### Requirements

1. **FreeD D1 29-Byte Binary Codec (`packet.go`):**
   - Export `const PacketSize = 29` and `const MessageTypeD1 byte = 0xD1`.
   - Export errors: `ErrInvalidPacketLength`, `ErrInvalidMessageType`, `ErrChecksumMismatch`, `ErrOutOfRange`.
   - Define `Packet` struct:
     - `CameraID uint8`
     - `PanDeg, TiltDeg, RollDeg float64` (degrees; FreeD D1 signed 24-bit fixed-point with scale `32768`, i.e., `1/32768°`, range `[-180, +180]`)
     - `PosXMM, PosYMM, PosZMM float64` (millimeters; FreeD D1 signed 24-bit fixed-point with scale `64`, i.e., `1/64 mm`, range `[-131072, +131071.984375] mm`)
     - `Zoom uint32` (unsigned 24-bit `0..0xFFFFFF`)
     - `Focus uint32` (unsigned 24-bit `0..0xFFFFFF`)
     - `Spare uint16` (2-byte spare/user field, big-endian, default `0`)
   - Implement exact wire layout:
     - Byte `0`: `0xD1`
     - Byte `1`: `CameraID`
     - Bytes `2..4`: Pan (signed 24-bit big-endian two's complement, `round(PanDeg * 32768)`)
     - Bytes `5..7`: Tilt (signed 24-bit big-endian)
     - Bytes `8..10`: Roll (signed 24-bit big-endian)
     - Bytes `11..13`: PosX (signed 24-bit big-endian, `round(PosXMM * 64)`)
     - Bytes `14..16`: PosY (signed 24-bit big-endian)
     - Bytes `17..19`: PosZ (signed 24-bit big-endian)
     - Bytes `20..22`: Zoom (unsigned 24-bit big-endian)
     - Bytes `23..25`: Focus (unsigned 24-bit big-endian)
     - Bytes `26..27`: Spare (uint16 big-endian)
     - Byte `28`: Checksum = `(0x40 - sum(bytes[0..27])) & 0xFF`
   - Export `EncodeD1(p Packet) ([PacketSize]byte, error)` (rejecting `NaN`/`Inf` or out-of-range values with `ErrOutOfRange`) and `DecodeD1(buf []byte) (Packet, error)` (validating length `29`, header `0xD1`, and checksum).
   - Export conversion helpers:
     - `PacketFromTelemetry(tel unit.Telemetry, posMM cine.StageCoordMM) (Packet, error)` (mapping `cine.DeciDegree` `Attitude` to degrees, `UnitID` to `CameraID`, `EquivalentFocalMM` → `Zoom`, `FocusDistanceMM` → `Focus`)
     - `PacketFromParallelSync(payload unit.ParallelSyncPayload, posMM cine.StageCoordMM) (Packet, error)`

2. **Outbound UDP Bridge (`bridge.go`):**
   - Compile-time check: `var _ unit.ParallelBridge = (*UDPBridge)(nil)`.
   - Export `ErrInvalidTargetAddr`, `ErrBridgeClosed`, and functional `Option`s: `WithMinInterval(time.Duration)` (per-unit telemetry rate limit, default `16ms` ~60 Hz), `WithWriteTimeout(time.Duration)` (default `100ms`), `WithPositionResolver(func(unit.UnitID) cine.StageCoordMM)`.
   - Export `NewUDPBridge(targetAddr string, opts ...Option) (*UDPBridge, error)`: validates `host:port` target (`net.ResolveUDPAddr`), opens UDP socket, safe for concurrent use.
   - `SendPacket(ctx context.Context, p Packet) error`: encodes and writes 29-byte datagram with write deadline respecting `ctx`.
   - `PublishParallelSync(ctx context.Context, payload unit.ParallelSyncPayload) error`: converts and sends immediately (wrapping errors with `unit.ErrParallelBridgeFailed`).
   - `Run(ctx context.Context, bus *unit.EventBus, onErr func(error))`: subscribes to `bus`, forwards `unit.TelemetryUpdatedEvent` (honoring per-unit `minInterval` rate limiting) and `unit.ParallelPairSyncedEvent` until `ctx` is canceled.
   - `Close() error`: idempotent socket shutdown with zero goroutine leaks.

### Verification
- Write thorough `-race` tests (including codec golden vectors, sign-extension negative round-trips, checksum/length/range error cases, Go fuzz test `FuzzD1RoundTrip`, and loopback UDP `PublishParallelSync` + `Run` rate-limit & clean shutdown tests).
- Run `SKIP_LEAN=1 SKIP_DAFNY=1 bash scripts/ci.sh` (or full `bash scripts/ci.sh` if Lean/Dafny are quick) — `gofmt`, purity checks, cross-target builds, `go vet`, `go test -race`, and `golangci-lint` must all pass with `0` issues and `>= 85%` coverage on `internal/transport/freed`.
