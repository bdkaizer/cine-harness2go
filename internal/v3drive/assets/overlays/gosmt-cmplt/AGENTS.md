# Local Overlay — `gosmt-cmplt` (Segregated Workflow v3)

> **Untracked local overlay** masked via `.git/info/exclude` (managed by `cine-harness2go`). Never add `AGENTS.md`, `.agents/`, `scripts/ci.sh`, or `.spannercg/` to Git so PRs to `upstream` (`brain-fuel/gosmt`) stay 100% free of Workflow v3 scaffolding.

## Remotes & Upstream PR Segregation

- `origin`: `https://github.com/bdkaizer/gosmt-cmplt.git` (fork landing target for Workflow v3).
- `upstream`: `https://github.com/brain-fuel/gosmt.git` (push `DISABLED`).
- Never commit Workflow v3 helper files; keep every feature/fix commit clean and self-contained so it cherry-picks or opens cleanly against `upstream/main`.

## Build, Test & Verify

- **Full verification suite (uses sibling `../goplus-cmplt/std` automatically when `GOWORK` is unset):**
  ```bash
  BASH_ENV= bash scripts/check-all.sh
  ```
- **With pinned Z3 4.16.0 oracle:** set `GOSMT_Z3` and `GOSMT_REQUIRE_Z3=1` before running `scripts/check-all.sh`.
- **Total-allocation gate:** `(cd benchmarks/z3api && GOWORK=off go test -count=1 ./cmd/totalalloc)`

## Code Graph & Delivery (Workflow v3 `goforge` Profile)

- **Local SQLite SpannerCG (LG Gram):** `spannercg_explore(projectPath: "/home/wdk/.local/share/goforge-graph-all", ...)`
- **Export & Land to `origin` (`bdkaizer/gosmt-cmplt`):**
  ```bash
  ~/cine/.bin/gem-export \
    --repo ~/cine/gosmt-cmplt \
    --branch <prefix>/<slug> \
    --title "<pr-title>" \
    --paths <explicit-files> \
    --ci-passed \
    --clean
  h2go land
  ```
  `h2go land` automatically verifies via `scripts/check-all.sh`, merges to `origin/main`, repacks `goforge-workspace.tar.gz` + `goforge-scip.tar.xz`, and refreshes `~/.local/share/goforge-graph-all`.
