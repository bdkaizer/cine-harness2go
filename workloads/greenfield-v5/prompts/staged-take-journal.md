Implement package `journal` (`internal/journal/doc.go`, `internal/journal/store.go`, `internal/journal/recorder.go`, `internal/journal/journal_test.go`) in `github.com/bdkaizer/staged` for crash-resilient, SHA-256-checksummed NDJSON `cine.Take` persistence, corrupt-tail recovery, filtered querying, and `internal/export` bridge helpers.

### Domain Context & Strict Boundaries
- `internal/unit` provides `EventBus` (`Subscribe`), `TakeChangedEvent{Take cine.Take, Active bool}`.
- `internal/export` already provides `ExportCMX3600EDL`, `ExportMarkersCSV`, `ExportOTIOJSON`, and `Options`.
- `github.com/bdkaizer/staged` enforces a strict two-role Spec vs. Go path fence and `internal/unit` zero-OS/zero-wire purity in `scripts/ci.sh`.
- Do NOT modify `internal/unit/`, `internal/export/`, `spec/`, or `internal/testdata/`. Add ONLY `internal/journal/`.
- Must cross-compile cleanly for `linux/arm64`, `darwin/arm64`, and `windows/amd64` with `CGO_ENABLED=0` (avoid Unix-only syscalls like `flock`).

### Requirements

1. **Checksummed NDJSON Journal Store (`store.go`):**
   - Export errors: `ErrEmptyPath`, `ErrInvalidTake`, `ErrRecordTooLarge`, `ErrStoreClosed`.
   - Export `Entry` JSON struct (one line per NDJSON record):
     - `SchemaVersion int` (`1`), `Sequence uint64` (monotonic 1-based), `RecordedAt time.Time` (UTC RFC3339Nano), `Active bool`, `Take cine.Take`, `SHA256 string` (lowercase hex SHA-256 of canonical JSON of `{schema_version, sequence, recorded_at, active, take}` — verified on load!).
   - Export `RecoveryReport` struct: `Loaded int`, `CorruptLines []int` (1-based line numbers of truncated or checksum-mismatched lines skipped on open), `LastSequence uint64`.
   - Export `Query` struct: `SceneID cine.SceneID`, `ShotID cine.ShotID`, `SelectedOnly bool` (`Take.Selected`), `CompletedOnly bool` (`!Active`), `Limit int`.
   - Export `Store` (`Open(path string) (*Store, RecoveryReport, error)`):
     - Rejects empty path; creates parent directories (`0o755`) and opens/creates NDJSON file (`0o600`).
     - Reads existing lines with a bounded line limit (`MaxLineBytes = 1 << 20`, 1 MiB) — validates JSON, `SHA256` integrity, and `Take.Validate()`. Any truncated/corrupt line is recorded in `RecoveryReport.CorruptLines` without aborting startup.
     - `Append(take cine.Take, active bool) (Entry, error)`: thread-safe (`sync.RWMutex`), validates `take.Validate()`, assigns next `Sequence`, computes `SHA256`, appends a single newline-terminated JSON line and calls `f.Sync()` so completed takes survive sudden power loss.
     - `LatestTakes(q Query) []cine.Take`: deduplicates by `(SceneID, TakeNumber)` keeping the latest entry (so an active take later followed by a completed/updated take returns the latest state), applies `Query` filters, and returns a deterministic slice sorted by `(SceneID, TakeNumber)`.
     - `Entries() []Entry` (defensive copy in sequence order), `Compact() error` (atomically rewrites the journal via temp file + `Sync` + `Rename` containing only the latest valid entry per `(SceneID, TakeNumber)` and removing any corrupt lines), `Close() error` (idempotent).
   - **Export Bridge Helpers (`store.go`):**
     - `ExportEDL(q Query, scene *cine.Scene, plan *cine.ShotPlan, opts export.Options) (string, error)`
     - `ExportCSV(q Query, scene *cine.Scene, plan *cine.ShotPlan, opts export.Options) ([]byte, error)`
     - `ExportOTIO(q Query, scene *cine.Scene, plan *cine.ShotPlan, opts export.Options) ([]byte, error)`
     delegating cleanly to `internal/export` over `LatestTakes(q)`.

2. **Live `EventBus` Take Recorder (`recorder.go`):**
   - Export `Recorder` (`NewRecorder(store *Store, bus *unit.EventBus, onErr func(error)) (*Recorder, error)`):
     - `Run(ctx context.Context) error`: subscribes to `bus` and appends every `unit.TakeChangedEvent` to `store` (reporting any append error to `onErr` without terminating the loop), exiting cleanly when `ctx` is cancelled.
     - `Stats() RecorderStats` (`Appended uint64`, `Errors uint64`).

### Verification
- Write thorough `-race` tests covering append + reload round-trip, power-loss truncated-tail & tampered-checksum recovery (`RecoveryReport`), `Compact()` cleanup, deduplication of active→completed takes, `Query` filtering (`SceneID`, `ShotID`, `SelectedOnly`, `CompletedOnly`, `Limit`), `ExportEDL`/`ExportCSV`/`ExportOTIO` integration, concurrent `Recorder` + `LatestTakes` reads under `-race`, and error/closed-store cases.
- Run `SKIP_LEAN=1 SKIP_DAFNY=1 bash scripts/ci.sh` — `gofmt`, purity checks, 3-OS cross-compile, `go vet`, `go test -race`, and `golangci-lint` must all pass with `0` issues and `>= 85%` coverage on `internal/journal`.
