Implement the sandbox-safe `cmd/gem-export` CLI (`cmd/gem-export/main.go`, `cmd/gem-export/main_test.go`) in `github.com/bdkaizer/cine-tools` to export local working-tree changes as a Workflow v3 `.patch` + `.meta.json` package ready for `gem-apply`.

### Context
In sandboxed agent environments, writing directly to a repository's `.git/` directory can be blocked, while cloning into `/tmp` and writing to `/home/wdk/gdrive/gem/git/out` works cleanly. `internal/patchpkg` already defines `Metadata`, `ScanDir`, filename conventions (`<repo>__<YYYYMMDD-HHMMSSZ>__<base7>__<slug>.{patch,meta.json}`), and validation.

### Requirements

1. **CLI Entrypoint & Flags (`cmd/gem-export/main.go`):**
   - Separate `main()` from `func run(args []string, out io.Writer) error` so unit tests in `package main` can invoke `run(args, &buf)` directly in parallel.
   - Support flags:
     - `--repo` (default `"."`): path to local Git repo with changes to export.
     - `--repo-name` (default directory basename of `--repo`): optional repository name override.
     - `--out-dir` (default from env `GEM_GIT_OUT_DIR`, `GEM_GIT_DIR` + `/out`, or `~/gdrive/gem/git/out`): destination directory for `.patch` and `.meta.json`.
     - `--branch` (required): target Git branch name (e.g., `feat/demo-export`); return error mentioning `--branch` when omitted.
     - `--title` (required): commit subject and PR title; return error mentioning `--title` when omitted.
     - `--body` (optional): commit/PR body text.
     - `--paths` (optional): comma-separated repo-relative paths to export (default: all dirty/untracked files).
     - `--ci-passed` (bool): set `CIPassed: true` in `.meta.json`.
     - `--clean` (bool): restore exported tracked files back to `HEAD` and remove exported untracked files (pruning empty newly-created parent directories) in `--repo` WITHOUT writing to `--repo/.git/`.

2. **Zero-`.git`-Write Export Pipeline:**
   - Inspect `--repo` read-only (`git rev-parse HEAD`, `git status --porcelain=v1 -z`) to identify modified, deleted, and untracked files (respecting `--paths` filter when provided; fail if nothing to export).
   - Clone `--repo` into a temporary directory under `os.TempDir()` (cleaned up via `defer`), mirror the selected tracked modifications/deletions and untracked additions into the temp clone, commit with `--title` (and optional `--body`), and emit a native `git format-patch -1 --binary --stdout` patch.
   - Generate canonical `<repo>__<utc-stamp>__<shortSHA>__<branch-slug>.patch` and matching `.meta.json` (`patchpkg.Metadata` with `Repo`, `Branch`, `BaseSHA`, `PRTitle`, `PRBody`, `CIPassed`, `CreatedUTC`) into `--out-dir` atomically, and self-validate that `patchpkg.ScanDir` parses the generated package cleanly.
   - When `--clean` is set: restore modified/deleted tracked files by reading their exact blobs from `HEAD` (`git show HEAD:<path>`) and restoring mode bits, remove exported untracked files, and prune empty parent directories up to the repo root — leaving `git status --porcelain` completely empty without ever modifying `--repo/.git/`.

### Constraints
- Pure Go stdlib + existing `cine-tools/internal/patchpkg` (`GOPROXY=off`).
- Write thorough `-race` tests covering tracked edits, tracked deletions, nested untracked files, `--clean` directory pruning, `patchpkg.ScanDir` sidecar validation, `git am --3way` round-trip verification, and required-flag validation errors.
