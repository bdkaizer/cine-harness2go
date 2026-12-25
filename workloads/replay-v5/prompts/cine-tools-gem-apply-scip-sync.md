Update `cmd/gem-apply/main.go` (and unit tests in `cmd/gem-apply/main_test.go`) in `github.com/bdkaizer/cine-tools` so `gem-apply --merge --pack` defaults `--pack-scip-out` to `~/gdrive/gem/git/in/cine-scip.tar.xz` and automatically refreshes the local unified SQLite SpannerCG graph via `cine-graph-sync` after repacking.

### Requirements
1. **Default `--pack-scip-out`:**
   - When `GEM_SCIP_OUT` is unset/empty, default `--pack-scip-out` to `filepath.Join(home, "gdrive", "gem", "git", "in", "cine-scip.tar.xz")` (or `/home/wdk/gdrive/gem/git/in/cine-scip.tar.xz` if `os.UserHomeDir()` is empty). Passing `--pack-scip-out ""` still disables SCIP output.
2. **Post-pack `cine-graph-sync` hook:**
   - Add `graphSyncFunc func(ctx context.Context, bin, reposRoot, scipTar, reposCSV string, out io.Writer) error` to `runDeps` (defaulting to a real `runGraphSync` helper invoking `exec.CommandContext` with `--repos-dir`, `--scip-tar`, and `--repos` when non-empty).
   - Add CLI flags:
     - `--graph-sync-bin` (env `GEM_GRAPH_SYNC_BIN`; auto-detects `~/cine/.bin/cine-graph-sync` if present as a non-directory file).
     - `--no-graph-sync` (`bool`, default `false`): skips invoking `graphSyncFunc` after `--pack`.
   - After `packFn` succeeds (when `--pack && !--dry-run && mergedCount > 0`), if `!--no-graph-sync` and `strings.TrimSpace(*graphSyncBin) != ""`, invoke `graphSyncFn(ctx, strings.TrimSpace(*graphSyncBin), *repos, strings.TrimSpace(*packSCIPOut), strings.TrimSpace(*packReposCSV), out)` and propagate any error cleanly.
3. **Verification:**
   - Update `cmd/gem-apply/main_test.go` to cover default SCIP output, `graphSyncFunc` invocation on merge+pack, and `--no-graph-sync` suppression.
   - Run `bash scripts/ci.sh` (`gofmt`, `go vet`, `go test -race`, `golangci-lint`) with `GOPROXY=off`.
