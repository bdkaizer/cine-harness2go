Adopt `cine-domain` Phase-2 `SyncDomain` (`ClockSyncProvider`), `CD-G3` trajectories (`PanSweep`, `StageCoord`, `RigMove`, `SpotDisplacement`), and the outbound `ParallelPair` 3D virtual-camera bridge (`unit.ParallelBridge` + `internal/transport/vcam.HTTPBridge`) across `github.com/bdkaizer/staged` (`ST-G5`).

### Requirements

1. **`internal/unit` — Sync Providers (`sync.go`) & Pure-Domain Bridge Contract (`bridge.go`, `events.go`):**
   - Export `var ErrFrameRateExceedsSMPTE = errors.New("unit: sync frame_rate nominal fps exceeds uint8 SMPTE frame range (256)")`.
   - Upgrade `UTCSyncProvider` (`NewUTCSyncProvider(nowFn func() time.Time) *UTCSyncProvider`) so `CurrentSyncRef` populates both `WallClock` (RFC3339Nano UTC) and `Opaque` (`"utc:" + ts`).
   - Add `ClockSyncConfig` struct (`FrameRate cine.FrameRate`, `DropFrame bool`, `SpeedRatio *cine.SpeedRatio`, `AudioSampleRateHz uint32`, `NowFn func() time.Time`) with `Validate() error` (validates `FrameRate`, checks `DropFrame` against `FrameRate.SupportsDropFrame()` returning `cine.ErrUnsupportedDropFrame`, validates nominal fps `<= 256` returning `ErrFrameRateExceedsSMPTE`, validates optional `SpeedRatio`).
   - Add `ClockSyncProvider` + `NewClockSyncProvider(cfg ClockSyncConfig) (*ClockSyncProvider, error)` implementing `SyncProvider`: synthesizes validated `cine.SyncReference` with exact integer `SMPTETimecode` (including 29.97/59.94 drop-frame minute-boundary frame skipping), `WallClock`, optional cloned `SpeedRatio`, and overflow-safe `AudioSampleClock`.
   - In `bridge.go`, export:
     - `var ErrParallelBridgeFailed = errors.New("unit: outbound parallel bridge delivery failed")`
     - `type ParallelSyncPayload struct` with JSON tags: `SceneID cine.SceneID` (`scene_id`), `PairIndex int` (`pair_index`), `Pair cine.ParallelPair` (`pair`), `LiveUnitID UnitID` (`live_unit_id`), `LiveSlotID cine.SlotID` (`live_slot_id,omitempty`), `LiveAttitude cine.Attitude` (`live_attitude`), `EquivalentFocalMM cine.EquivalentFocalMM` (`equivalent_focal_mm,omitempty`), `SyncRef *cine.SyncReference` (`sync_ref,omitempty`), plus `Clone() ParallelSyncPayload`.
     - `type ParallelBridge interface { PublishParallelSync(ctx context.Context, payload ParallelSyncPayload) error }`
     - `type ParallelPairSyncedEvent struct { Payload ParallelSyncPayload }` implementing `Event`.
   - Extend `CueTriggeredEvent` in `events.go` with `RigMove *cine.RigMove` and `SpotDisplacement *cine.StageCoordMM`.

2. **`internal/unit` — Trajectories & Orchestrator (`choreographer.go`, `orchestrator.go`):**
   - Export `InterpolatePanSweep(from cine.Attitude, sweep cine.PanSweep, curve cine.EasingCurve, progress float64) (cine.Attitude, error)` and `InterpolateStageCoord(from, to cine.StageCoordMM, curve cine.EasingCurve, progress float64) (cine.StageCoordMM, error)`.
   - Update `MotionChoreographer.SampleTransition` to honor `TransitionSpec.PanSweep` when present.
   - Add `func (o *Orchestrator) CurrentSyncRef(ctx context.Context) (*cine.SyncReference, error)` returning a validated deep-cloned `*cine.SyncReference` (or `nil, nil` when no provider).
   - In `StartTake`, validate any returned `SyncRef` and roll back capture/active-take state cleanly if `SyncRef` is invalid.
   - In `TriggerCue`, resolve `Cue.RigMove` against `Scene.Spots` to compute `SpotDisplacement` (`to - from`), attach deep-cloned `RigMove` and `SpotDisplacement` to `CueTriggeredEvent`, and ensure deep-clone isolation across `Scene`/`ShotPlan` cues.

3. **`internal/transport/vcam` (`doc.go`, `bridge.go`):**
   - Export errors: `ErrInvalidEndpointURL`, `ErrInvalidBearerToken`, `ErrBridgeHTTPStatus`.
   - Export functional options: `type Option func(*HTTPBridge)`, `WithHTTPClient(*http.Client)`, `WithTimeout(time.Duration)`, `WithBearerToken(string)`.
   - Export `HTTPBridge` + `NewHTTPBridge(endpointURL string, opts ...Option) (*HTTPBridge, error)`:
     - Validate clean `http://` or `https://` URL with non-empty hostname and no userinfo, query, or fragment (`ErrInvalidEndpointURL`), and reject control characters in bearer tokens (`ErrInvalidBearerToken`).
     - Disable HTTP redirects (`http.ErrUseLastResponse`) even when `WithHTTPClient` is supplied; default timeout `2s`.
     - `EndpointURL() string`
     - `PublishParallelSync(ctx context.Context, payload unit.ParallelSyncPayload) error`: POSTs canonical JSON (`application/json`), sets `Authorization: Bearer <token>` if configured, drains up to `4096` bytes, wraps errors with `unit.ErrParallelBridgeFailed` (and `ErrBridgeHTTPStatus` on non-2xx).
     - `Run(ctx context.Context, bus *unit.EventBus, onErr func(error))`: subscribes to `bus` and forwards `unit.ParallelPairSyncedEvent` payloads until `ctx` is canceled, invoking `onErr` on delivery failures.

4. **`internal/surface/native` (`surface.go`) & `cmd/staged` (`config.go`, `main.go`):**
   - Extend `native.PanelState` with `Spots []cine.StageSpot` (`json:"spots,omitempty"`) and `CurrentSync *cine.SyncReference` (`json:"current_sync,omitempty"`), populated in `Snapshot()`.
   - Add `func (s *Surface) SetParallelBridge(bridge unit.ParallelBridge)` and update `SyncParallelPair` to build a `unit.ParallelSyncPayload` (with post-alignment `CurrentSyncRef`), publish `unit.ParallelPairSyncedEvent`, and call `bridge.PublishParallelSync(ctx, payload)` when attached.
   - In `cmd/staged/config.go`, add `SyncConfig` (`frame_rate`, `drop_frame`, `speed_ratio`, `audio_sample_rate_hz` + `ToUnitConfig() unit.ClockSyncConfig`) and `Config` fields `ParallelBridgeURL string` (`json:"parallel_bridge_url,omitempty"`) and `Sync *SyncConfig` (`json:"sync,omitempty"`), validated in `Config.Validate()` (returning `cine.ErrInvalidFrameRate` / `cine.ErrUnsupportedDropFrame` / `vcam.ErrInvalidEndpointURL` on bad inputs).
   - In `cmd/staged/main.go`, wire `unit.NewClockSyncProvider` when `cfg.Sync != nil` and attach `vcam.NewHTTPBridge` to `native.Surface` when `cfg.ParallelBridgeURL != ""`.

### Constraints
- `internal/unit` MUST remain 100% pure Go with zero `net`, `os`, `io`, or transport imports.
- Write thorough `-race` tests across `internal/unit`, `internal/transport/vcam`, `internal/surface/native`, and `cmd/staged`.
