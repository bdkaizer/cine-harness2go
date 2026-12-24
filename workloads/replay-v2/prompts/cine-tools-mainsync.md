Add automatic `main` branch synchronization across `internal/applier/applier.go` (`gem-apply`) and `internal/bundle/bundle.go` (`gem-pack`) so local checkouts never stay stranded on pushed PR branches or pack stale `main` commits.

### Required Changes
1. **`internal/applier/applier.go`**:
   - In `(*Applier).ApplyOne`, immediately after a successful `git push` (`res.Pushed = true`): if the pushed `branch != "main"` and `refs/heads/main` exists (`git show-ref --verify --quiet refs/heads/main`), automatically check out `main` (`git checkout main`). If checkout fails, log a warning to `a.opts.Out` without failing the already-succeeded push.
2. **`internal/bundle/bundle.go`**:
   - In `Pack(ctx, opts)`:
     - Check working-tree cleanliness via `git status --porcelain` before fetching/syncing; if dirty, log a warning to `out` and skip syncing `main` (still packing committed refs).
     - When `!opts.NoFetch` and the repo has an `origin` remote:
       - Fetch `origin` (`git fetch --prune --tags origin`).
       - When the working tree is clean (`!dirty`) and `refs/remotes/origin/main` exists, check out `main` (creating/tracking `origin/main` if local `main` does not exist) and fast-forward it cleanly (`git merge --ff-only origin/main`), logging a warning (not failing) if fast-forward is not possible (e.g. diverged local `main`), so bundled repositories open directly on the latest merged `origin/main` and `manifest.Repos[i].HeadSHA` reflects that commit.

### Verification
Add unit tests in `internal/applier/applier_test.go` (verifying local checkout returns to `main` after `ApplyOne` pushes a feature branch) and `internal/bundle/bundle_test.go` (verifying `Pack` with `NoFetch: false` checks out `main`, fast-forwards to new commits on `origin/main`, records the updated `HeadSHA` in `manifest.json`, and produces a bundle whose fresh `git clone` lands on that exact `HEAD`), and verify `go test -race ./...` and `scripts/ci.sh` pass cleanly.
