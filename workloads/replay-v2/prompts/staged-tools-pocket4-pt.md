Fix the DJI Osmo Pocket 4P UVC pan/tilt clobbering bug in `internal/adapters/pocket4/` (`transport.go`, `v4l2_linux.go`, `adapter.go`, and tests) by sending Pan and Tilt atomically via a single `VIDIOC_S_EXT_CTRLS` ioctl.

### Root Cause
`Adapter.applyPosition` currently sends `ControlPanAbsolute` and `ControlTiltAbsolute` as two sequential `SetControl` (`VIDIOC_S_CTRL`) calls. On `uvcvideo`, back-to-back single-axis writes clobber each other mid-slew because UVC packs both axes into one 8-byte `CT_PANTILT_ABSOLUTE_CONTROL` transfer.

### Required Changes
1. **`internal/adapters/pocket4/transport.go`**:
   - Add `SetPanTilt(panRaw, tiltRaw int32) error` to the `UVCTransport` interface.
   - Implement `(*SimTransport).SetPanTilt(panRaw, tiltRaw int32) error` validating closed/ioErr, both `ControlPanAbsolute` and `ControlTiltAbsolute` supported flags, and both min/max bounds BEFORE updating either value (atomic update incrementing both `setCalls` and a new `panTiltCalls` counter).
   - Add `(*SimTransport).PanTiltCalls() int` for tests.
2. **`internal/adapters/pocket4/v4l2_linux.go`**:
   - Define `v4l2CtrlClassCamera uint32 = 0x009a0000`.
   - Define Linux kernel ABI structs with exact layout:
     - `v4l2ExtControl` (20 bytes on all archs: `ID uint32`, `Size uint32`, `Reserved2 uint32`, `Value int32`, `ValueHi int32`)
     - `v4l2ExtControls` (32 bytes on 64-bit, 24 bytes on 32-bit: `Which uint32`, `Count uint32`, `ErrorIdx uint32`, `RequestFD int32`, `Reserved uint32`, `Controls *v4l2ExtControl`)
   - Implement `vidiocSExtCtrls() uintptr` computing `_IOWR('V', 72, struct v4l2_ext_controls)` (`0xC0205648` on 64-bit, `0xC0185648` on 32-bit).
   - Implement `(*V4L2Transport).SetPanTilt(panRaw, tiltRaw int32) error` issuing a single `VIDIOC_S_EXT_CTRLS` ioctl with `[2]v4l2ExtControl` for `v4l2CIDPanAbsolute` and `v4l2CIDTiltAbsolute`, keeping `&ctrls` alive across the ioctl via `runtime.KeepAlive(&ctrls)`, and mapping `syscall.EINVAL` / `syscall.ENOTTY` to `ErrControlUnsupported`.
3. **`internal/adapters/pocket4/adapter.go`**:
   - Update `applyPosition` so whenever `writePan || writeTilt` holds, it invokes `a.transport.SetPanTilt(panRaw, tiltRaw)` once and marks both `panWritten` and `tiltWritten` true on success.

### Verification
Add unit tests in `internal/adapters/pocket4/v4l2_linux_test.go` (verifying `unsafe.Sizeof(v4l2ExtControl{}) == 20`, `unsafe.Sizeof(v4l2ExtControls{})`, and `vidiocSExtCtrls()`) and `internal/adapters/pocket4/adapter_test.go` (verifying `sim.PanTiltCalls() > 0` on diagonal `MoveToAttitude`), and verify `go test -race ./internal/adapters/pocket4/...` passes cleanly.
