Unify `gem-pack --scip-out` and `cine-graph-sync` in `github.com/bdkaizer/cine-harness2go` so `pack-workspace`, `integrate --pack-workspace`, and `pipeline --stages pack-workspace` build `cine-scip.tar.xz` and refresh the local unified SQLite SpannerCG graph in one step.

### Requirements
1. **`internal/bench/godev/cinetools.go`:**
   - Add `ScipOutPath string` to `GemPackOptions`; when non-empty, pass `--scip-out <trimmed>` to `gem-pack` right after `--out`.
   - Add `GraphSyncOptions`:
     ```go
     type GraphSyncOptions struct {
         Bin        string
         ReposRoot  string
         ScipTar    string
         ReposList  string
         GraphDir   string
         TimeoutSec int
     }
     ```
   - Export `ResolveGraphSyncBin(explicit string) string` (checking explicit path, `exec.LookPath("cine-graph-sync")`, then `~/cine/.bin/cine-graph-sync`, else `"cine-graph-sync"`).
   - Export `RunGraphSync(ctx context.Context, opts GraphSyncOptions) (string, error)` invoking `procx.Run` with `--repos-dir`, `--scip-tar`, `--repos`, and `--graph-dir` (for each non-empty option) and default 3-minute timeout.
2. **`internal/config/file.go`:**
   - Add `GemPackScipOut string` (`json:"gem_pack_scip_out,omitempty"`) and `GraphSyncBin string` (`json:"graph_sync_bin,omitempty"`) to `DeliveryConfig` and `ProjectConfigJSONSchema()`.
3. **`cmd/charness2go/cmd_integrate.go` & `cmd/charness2go/cmd_pipeline.go`:**
   - Wire `--scip-out`, `--graph-sync-bin`, and `--no-graph-sync` flags in `runPackWorkspaceCmd` (inheriting from `DeliveryConfig` when not passed explicitly), and invoke `godev.RunGraphSync` after `godev.RunGemPack` in `pack-workspace`, `integrate --pack-workspace`, and `pipeline` stage `pack-workspace` (passing `rt.SpannerCGProjectPath` as `GraphDir`).
4. **Verification:**
   - Add unit tests in `internal/bench/godev/cinetools_test.go` covering `RunGemPack` with `ScipOutPath` and `RunGraphSync` argument formatting.
   - Run `go test -race ./internal/bench/godev/... ./internal/config/... ./cmd/charness2go/...` and `go vet ./...` with `GOPROXY=off`.
