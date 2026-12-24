Implement the pure-Go DJI DUML v1 binary protocol codec package at `internal/protocol/duml/` (`doc.go`, `crc.go`, `frame.go`, and unit/fuzz tests in `duml_test.go`).

### Protocol & Wire Specification
Classic DJI DUML v1 frames use a `0x55` start-of-frame delimiter with a fixed 11-byte header and a 2-byte little-endian CRC-16 trailer:
- Byte `0`: `SOF` (`0x55`)
- Bytes `1..2` (little-endian `uint16`): bits `0..9` = 10-bit total frame length (`MinFrameLen` 13 .. `MaxFrameLen` 1023), bits `10..15` = 6-bit protocol version (`0..63`, `DefaultVersion = 1`)
- Byte `3`: CRC-8 header checksum over bytes `0..2` (reflected polynomial `0x8C`, initial seed `0x77`)
- Byte `4`: `Sender` (`uint8`)
- Byte `5`: `Receiver` (`uint8`)
- Bytes `6..7` (little-endian `uint16`): `SeqNum`
- Byte `8`: `CmdType` (`uint8`)
- Byte `9`: `CmdSet` (`uint8`)
- Byte `10`: `CmdID` (`uint8`)
- Bytes `11..len-3`: `Payload` (`0..MaxPayloadLen` bytes)
- Bytes `len-2..len-1` (little-endian `uint16`): CRC-16 frame checksum over bytes `0..len-3` (reflected polynomial `0x8408`, initial seed `0x3692`)

### Required Exported API (`package duml`)
- Constants:
  - `SOF byte = 0x55`, `HeaderLen = 11`, `TrailerLen = 2`, `MinFrameLen = 13`, `MaxFrameLen = 0x03FF`, `MaxPayloadLen = MaxFrameLen - MinFrameLen`, `DefaultVersion uint8 = 1`, `MaxVersion uint8 = 0x3F`
  - Command sets: `CmdSetGeneral = 0x00`, `CmdSetCamera = 0x02`, `CmdSetGimbal = 0x04`, `CmdSetBattery = 0x05`, `CmdSetWiFiBLE = 0x07`, `CmdSetLiveView = 0x09`
- Sentinel errors:
  - `ErrFrameTooShort`, `ErrFrameTooLong`, `ErrInvalidSOF`, `ErrInvalidVersion`, `ErrLengthMismatch`, `ErrHeaderCRC8Invalid`, `ErrFrameCRC16Invalid`
- Struct `Frame`:
  - `Version uint8`, `Sender uint8`, `Receiver uint8`, `SeqNum uint16`, `CmdType uint8`, `CmdSet uint8`, `CmdID uint8`, `Payload []byte`
- Functions:
  - `ChecksumCRC8(data []byte) byte`
  - `ChecksumCRC16(data []byte) uint16`
  - `Encode(f Frame) ([]byte, error)` — defaults `Version == 0` to `DefaultVersion`; rejects `Version > MaxVersion` with `ErrInvalidVersion` and `len(Payload) > MaxPayloadLen` with `ErrFrameTooLong`.
  - `Decode(raw []byte) (Frame, error)` — enforces minimum/maximum length, `SOF`, header CRC-8, declared length bounds & exact slice length match, and frame CRC-16; returns a fresh defensive copy of `Payload` (nil when empty).
  - `ExtractFrames(buf []byte) (frames []Frame, remaining []byte)` — scans an arbitrary byte stream for CRC-valid DUML v1 frames, skipping non-DUML prefix/wrapper or corrupt bytes, returning all decoded frames plus an independent copy of any trailing partial prefix that could complete a frame once more bytes arrive (nil when none).

### Verification
Write thorough unit and fuzz tests in `internal/protocol/duml/duml_test.go` (round-trip, CRC corruption, max/empty payload, defensive payload copy, noisy/split stream reassembly, fuzzing) and run `go test -race ./internal/protocol/duml/...` and `scripts/ci.sh`.
