Add optional `StageSpot` configuration and runtime propagation to `internal/rigcfg` and `cmd/rs5-rigd/manager.go`, and implement `StageSpot` `RigMove` resolution, single-segment `PanSweep`, deep cloning, and telemetry fields in `internal/scenesync` (`github.com/bdkaizer/staged-tools`, `STOOLS-G4`).

### Requirements

1. **`internal/rigcfg` (`rigcfg.go`):**
   - Add optional field `Spot *cine.StageSpot` (`json:"spot,omitempty"`) to `rigcfg.Config`.
   - Validate `Spot` when non-nil (`Spot.Validate()`), normalize/clone defensively (so callers cannot alias internal `Spot` state), compare `Spot` in `Config.Equal` (handling nil/non-nil and field equality), and persist/reload `spot` cleanly in JSON config store round-trips.

2. **`cmd/rs5-rigd` (`manager.go`):**
   - Propagate `cfg.Spot` into the `scenesync.Engine` during `RigManager` apply/startup (using `SetRigSpotQuiet` / `SetRigSpot` as appropriate) including removing the spot when a subsequent config sets `Spot: nil`.

3. **`internal/scenesync` (`clone.go`, `cues.go`, `engine.go`, `pubsub.go`):**
   - Add deep-cloning helpers in `clone.go` (`cloneScene`, `cloneCue`, `cloneCues`, `cloneShotSpec`, `cloneStageSpace`, `cloneStageSpot`, `cloneStageCoordMM`, `clonePanSweep`, `cloneTransitionSpec`, `cloneRigMove`, `cloneSyncReference`) so `Scene`, `ShotPlan`, `RigSpot`, and published telemetry snapshots never alias mutable slices or pointers.
   - Extend `StageTelemetry` in `engine.go` with JSON fields:
     - `RigSpot *cine.StageSpot` (`json:"rig_spot,omitempty"`)
     - `ActiveRigMove *cine.RigMove` (`json:"active_rig_move,omitempty"`)
     - `SpotDisplacement *cine.StageCoordMM` (`json:"spot_displacement,omitempty"`)
     - `ActiveSyncRef *cine.SyncReference` (`json:"active_sync_ref,omitempty"`)
   - Export `Engine` methods:
     - `func (e *Engine) RigSpot() *cine.StageSpot` (returns defensive clone)
     - `func (e *Engine) SetRigSpotQuiet(spot *cine.StageSpot) error` (validates non-nil spot, updates without publishing)
     - `func (e *Engine) SetRigSpot(spot *cine.StageSpot) error` (validates, updates, and publishes updated telemetry)
   - In `cues.go` / `engine.go`:
     - Resolve `Cue.RigMove` against `Scene.Spots` (calculating exact integer-mm `SpotDisplacement = to - from`, returning `ErrSpotNotFound` if a referenced spot is missing from `Scene.Spots`).
     - Support single-segment `PanSweep` (`|DeltaDeciDeg| < 1800`) on cues (rejecting multi-turn `|DeltaDeciDeg| >= 1800` cleanly with `ErrUnsupportedPanSweep` / `HTTP 400` in this pre-STOOLS-G15 commit).
     - Record deep-cloned `ActiveRigMove`, `SpotDisplacement`, and `ActiveSyncRef` into `StageTelemetry` and publish cleanly via `pubsub.go`.

### Constraints
- Keep `go test -race ./cmd/rs5-rigd/... ./internal/rigcfg/... ./internal/scenesync/...` completely green and race-free.
- Add thorough tests covering `rigcfg` `Spot` validation/normalization/equality/persistence, `RigManager` spot propagation & removal, and `scenesync` `RigMove` / `SpotDisplacement` / `RigSpot` telemetry.
