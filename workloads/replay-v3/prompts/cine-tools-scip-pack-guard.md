Add separate `--scip-out` `tar.xz` SCIP index archive packing and a hard `10 MB` oversize archive guard to `gem-pack` and `gem-apply` in `github.com/bdkaizer/cine-tools`.

### Requirements

1. **`internal/bundle` (`bundle.go`, `scip.go`):**
   - Export constant `const DefaultMaxArchiveBytes int64 = 10_000_000` (10 MB cap for Google Drive MCP downloads).
   - Export sentinel `var ErrArchiveTooLarge = errors.New("archive exceeds maximum size limit")`.
   - Extend `PackOptions` with:
     - `SCIPOutputPath string` — optional separate `.tar.xz` output path for `<repo>.scip` indexes.
     - `SCIPBin string` — optional path to `scip-go` binary (defaults to `PATH` or `$GOPATH/bin/scip-go` / `~/go/bin/scip-go`).
     - `MaxArchiveBytes int64` — if `> 0`, fail without overwriting the destination file when the workspace `.tar.gz` or SCIP `.tar.xz` archive exceeds this byte limit.
     - `SCIPGenerator func(ctx context.Context, repoDir, goWorkPath, outSCIP string) error` — optional test hook overriding `scip-go` execution.
   - Export `SCIPManifest` and `SCIPEntry` structs for `scip_manifest.json` written inside the `.tar.xz` archive:
     - `SCIPManifest`: `Version int` (`version`), `GeneratedUTC time.Time` (`generated_utc`), `Host string` (`host,omitempty`), `Repos []SCIPEntry` (`repos`).
     - `SCIPEntry`: `Name string` (`name`), `SCIPFile string` (`scip_file`), `HeadSHA string` (`head_sha,omitempty`), `SHA256 string` (`sha256`), `SizeBytes int64` (`size_bytes`).
   - Enforce `MaxArchiveBytes` atomically *before* renaming the temporary archive over `OutputPath` (or `SCIPOutputPath`) so an existing archive is never overwritten on failure; include `ErrArchiveTooLarge`, the archive basename, byte sizes, and a breakdown of the largest entries (e.g. `cine-tools.bundle=...`) in the error message.
   - When `SCIPOutputPath` is set:
     - Select only repos containing `go.mod` (fail cleanly if none have `go.mod`).
     - Generate `<repo>.scip` per Go repo (using `SCIPGenerator` if set, otherwise invoking `scip-go`) and write `scip_manifest.json`.
     - Pack `<repo>.scip` files + `scip_manifest.json` into a `.tar.xz` archive extractable with `tar -xf` (using `xz` binary via temp file, verifying `MaxArchiveBytes` before atomic rename).

2. **`cmd/gem-pack` (`main.go`):**
   - Add flags:
     - `--scip-out` (default from env `GEM_SCIP_OUT`)
     - `--scip-bin` (default `""`)
     - `--max-bytes` (int64, default `bundle.DefaultMaxArchiveBytes`; `0` disables; reject `< 0`)
   - Pass `SCIPOutputPath`, `SCIPBin`, and `MaxArchiveBytes` into `bundle.PackOptions`.

3. **`cmd/gem-apply` (`main.go`):**
   - Add flags:
     - `--pack-scip-out` (default from env `GEM_SCIP_OUT`)
     - `--pack-max-bytes` (int64, default `bundle.DefaultMaxArchiveBytes`; `0` disables; reject `< 0`)
   - Pass `SCIPOutputPath` and `MaxArchiveBytes` into `bundle.PackOptions` during `--pack`.

### Constraints
- Keep all existing `cine-tools` tests green and write `-race` tests covering `MaxArchiveBytes` atomic non-overwrite with largest-entry diagnostics, `.tar.xz` SCIP packing & `scip_manifest.json` extraction, and `--max-bytes` CLI validation.
