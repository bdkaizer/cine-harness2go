Add `--merge` and `--pack` support to `gem-apply` (`internal/applier` and `cmd/gem-apply`):

Requirements:
1. In `internal/applier/applier.go`:
   - Export `type MergePRFunc func(ctx context.Context, repoDir, owner, repo, branch, title string) (string, error)`.
   - Add `Merge bool` and `MergePRFunc MergePRFunc` to `Options`, and `Merged bool` to `Result`.
   - Reject `Merge: true` combined with `NoPush: true` in `New`.
   - When `Merge` is true and push succeeded, create and squash-merge the PR (using `MergePRFunc` when provided, else `gh pr create` + `gh pr merge --squash --delete-branch`), update `Result.PRURL` and `Result.Merged`, fast-forward local `main`, and record the result in `HistoryLogPath`.
   - If `MergePRFunc` fails after the branch has already been pushed, still record the pushed branch in `HistoryLogPath` and return `(res, err)` with `res.Pushed == true` and `res.Merged == false`.
2. In `cmd/gem-apply/main.go`:
   - Add `--merge`, `--pack`, `--pack-out`, and `--pack-repos-list`.
   - Enforce flag validation with clear errors: `--pack` without `--merge` (`"--pack requires --merge"`), `--merge` with `--no-push` (`"--merge cannot be used with --no-push"`), and `--run-ci` with `--skip-ci` (`"--run-ci and --skip-ci cannot both be set"`). Note: `--dry-run` combined with `--merge --pack` is allowed and performs a dry run with zero merges and zero packs.
   - Trigger `bundle.Pack` after applying pending patches **if and only if** `--pack` is set, not `--dry-run`, at least one patch was merged, and all merges succeeded without error.
   - Structure `cmd/gem-apply/main.go` with an in-package dependency-injection seam:
     ```go
     type runDeps struct {
         cloneURLFunc func(owner, repo string) string
         mergePRFunc  applier.MergePRFunc
         packFunc     func(ctx context.Context, opts bundle.PackOptions) (bundle.Manifest, error)
         out          io.Writer
     }
     func runWithDeps(args []string, deps runDeps) error
     ```
     (falling back to production defaults whenever fields in `deps` are nil).
3. Add comprehensive unit tests in `internal/applier/applier_test.go` and `cmd/gem-apply/main_test.go` and pass `GOWORK=off BASH_ENV= bash scripts/ci.sh`.
