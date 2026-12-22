Update `gem-pack` (`internal/bundle` and `cmd/gem-pack`) so `--repos-list` defaults to the canonical sorted `cine`-family repository list rather than scanning every directory under `--repos`:

Requirements:
1. Export `bundle.DefaultCineFamilyRepos() []string` in `internal/bundle/bundle.go` returning a fresh sorted slice `["cine-dock", "cine-domain", "cine-fx", "cine-tools", "staged", "staged-tools"]` so caller mutations cannot corrupt subsequent calls.
2. In `cmd/gem-pack/main.go` (using a testable `run(args []string) error` entrypoint):
   - When `--repos-list` is NOT explicitly passed on the command line: use `GEM_REPOS_LIST` if it is non-empty; when `GEM_REPOS_LIST` is unset or empty (`""`), default to `bundle.DefaultCineFamilyRepos()`.
   - When `--repos-list` IS explicitly passed: use its comma-separated repo names, overriding `GEM_REPOS_LIST`; passing an explicit empty `--repos-list ""` opts into discovering all git repositories under `--repos`.
   - Fail fast if any requested repo in `--repos-list` / `GEM_REPOS_LIST` does not exist under `--repos`.
3. Add unit tests in `internal/bundle/bundle_test.go` and `cmd/gem-pack/main_test.go` and pass `GOWORK=off BASH_ENV= bash scripts/ci.sh`.
