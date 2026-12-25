Implement package `receiver` (`pkg/receiver/receiver.go`, `pkg/receiver/receiver_test.go`) and CLI `cmd/cine-fx-bridge` (`main.go`, `main_test.go`) in `github.com/bdkaizer/cine-fx` to close the live `ParallelPair` bridge loop with `staged` (ADR 008).

### Domain Context
This repository already implements `pkg/coords` (`StageToBlender`, `StageToUE5`, `AttitudeToQuat`), `pkg/geopose` (`StageToENU`, `GeodeticToECEF`), `pkg/optics` (`SensorFullFrame`, `ComputeFOV`, `ComputeDOF`), and `pkg/vcam` (`HorizontalFOVDeg`) over `github.com/bdkaizer/cine-domain/pkg/cine` (`v0.3.2`).
Do NOT modify existing packages (`pkg/coords`, `pkg/geopose`, `pkg/vcam`, `pkg/cinefx`, `pkg/optics`, `pkg/framing`, `pkg/timeline`, `pkg/emit`, `cmd/cine-fx-export`, `cmd/cine-fx-emit`). Add only `pkg/receiver/` and `cmd/cine-fx-bridge/`.

### Requirements

1. **Wire Payload Contract (`pkg/receiver`):**
   - Define `ParallelSyncPayload` matching `staged`'s `unit.ParallelSyncPayload` JSON contract:
     - `SceneID cine.SceneID` (`json:"scene_id"`)
     - `PairIndex int` (`json:"pair_index"`)
     - `Pair cine.ParallelPair` (`json:"pair"`)
     - `LiveUnitID uint8` (`json:"live_unit_id"`)
     - `LiveSlotID cine.SlotID` (`json:"live_slot_id,omitempty"`)
     - `LiveAttitude cine.Attitude` (`json:"live_attitude"`)
     - `EquivalentFocalMM cine.EquivalentFocalMM` (`json:"equivalent_focal_mm,omitempty"`)
     - `SyncRef *cine.SyncReference` (`json:"sync_ref,omitempty"`)
   - Implement `Validate() error` checking non-empty valid `SceneID`, `PairIndex >= 0`, `LiveUnitID > 0`, `LiveAttitude.Validate()`, optional `LiveSlotID.Validate()`, optional `SyncRef.Validate()`, and `Pair.Validate()`.
   - Define `EngineTransform` translating a `ParallelSyncPayload` (plus optional `GeoOrigin *cine.GeoPose` and optional `Vantage *cine.StageCoord`) into deterministic Blender and Unreal Engine 5 live camera state:
     - `BlenderPos coords.BlenderCoord`, `UE5Pos coords.UE5Coord`, `Quat coords.Quat`, `HorizontalFOVDeg float64`, `VerticalFOVDeg float64`, `GeoENU *geopose.ENUCoord`, `GeoECEF *geopose.ECEFCoord`, `ReceivedAt time.Time`, plus `Payload ParallelSyncPayload`.
     - Provide `Translate(payload ParallelSyncPayload, vantage *cine.StageCoord, geoOrigin *cine.GeoPose, now time.Time) (EngineTransform, error)` normalizing `-0.0` floats to `+0.0`.

2. **Hardened HTTP + SSE Server (`pkg/receiver`):**
   - Provide `Server` (`NewServer(opts ...Option) (*Server, error)`) with functional options: `WithBearerToken(string)` (reject ASCII control chars), `WithMaxBodyBytes(int64)` (default `1 MiB`), `WithMaxSSE(int)` (default `32`), `WithClock(func() time.Time)`, `WithGeoOrigin(*cine.GeoPose)`, `WithVantageResolver(func(cine.SceneID, cine.SlotID) (cine.StageCoord, bool))`.
   - Expose `Handler() http.Handler` with routes:
     - `POST /v1/parallel-sync`: enforces optional constant-time `Authorization: Bearer <token>` auth (`401` on mismatch), `http.MaxBytesReader` (`413` on oversize), strict `json.Decoder` with `DisallowUnknownFields` and trailing-token rejection (`400`), payload validation (`422` or `400`), stores latest `EngineTransform` (keyed by `SceneID` + `PairIndex` and overall latest), broadcasts to SSE subscribers without blocking, and returns `200 OK` JSON `EngineTransform`.
     - `GET /v1/state`: returns deterministic JSON snapshot of latest transform and sorted active pairs (`404` or empty list cleanly documented and consistent).
     - `GET /v1/events`: `text/event-stream` SSE endpoint enforcing `maxSSE` (`503` when full), rejecting cross-origin requests (`403` on cross-site `Sec-Fetch-Site` or foreign `Origin`), and streaming `event: parallel_sync\ndata: <json>\n\n` frames cleanly until client disconnect.
     - `GET /healthz`: `200 OK` `{"ok":true}`.
   - Set security headers (`X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Cache-Control: no-store`).

3. **CLI (`cmd/cine-fx-bridge`):**
   - Flags: `--listen` (default `127.0.0.1:9090`), `--bearer-token-env` (env var name for Bearer token, never printing token values), `--out-jsonl` (optional append-only JSONL log path for received transforms), `--max-sse` (default `32`).
   - Clean `SIGINT`/`SIGTERM` graceful shutdown and `run(ctx, args, stdout, stderr)` testable entry point.

### Verification
- Pure Go stdlib + existing `cine-fx` / `cine-domain` packages only (`GOPROXY=off`).
- Run `bash scripts/ci.sh` (`gofmt`, `go vet`, `go test -race`, `golangci-lint`) with `0` issues and `>= 85%` coverage on all new packages.
