# Local Overlay — `goplus-cmplt` (Segregated Workflow v3)

> **Untracked local overlay** masked via `.git/info/exclude` (managed by `cine-harness2go`). Never add `AGENTS.md`, `.agents/`, `scripts/ci.sh`, or `.spannercg/` to Git so PRs to `upstream` (`brain-fuel/goplus`) stay 100% free of Workflow v3 scaffolding.

## Remotes & Upstream PR Segregation

- `origin`: `https://github.com/bdkaizer/goplus-cmplt.git` (fork landing target for Workflow v3).
- `upstream`: `https://github.com/brain-fuel/goplus.git` (push `DISABLED`).
- Never commit Workflow v3 helper files; keep every feature/fix commit clean and self-contained so it cherry-picks or opens cleanly against `upstream/main`.
- Remember: emitted `*_gp.go` files are committed artifacts (never gitignore or leave stale generated Go).

## Build, Test & Verify (Upstream `.github/workflows/ci.yml` Parity)

```bash
GOWORK=off go vet ./...
GOWORK=off go build ./...
GOWORK=off go test -timeout 20m .
GOWORK=off go test -timeout 10m ./cmd/... ./internal/...
tmp_bin="$(mktemp /tmp/goplus-ci-XXXXXX)" && GOWORK=off go build -o "$tmp_bin" ./cmd/goplus
(cd std && "$tmp_bin" gen -check ./... && GOWORK=off go vet ./... && GOWORK=off go test ./...)
(cd std/algebra/lawtest && GOWORK=off go test ./...)
rm -f "$tmp_bin"
```

## Code Graph & Delivery (Workflow v3 `goforge` Profile)

- **Local SQLite SpannerCG (LG Gram):** `spannercg_explore(projectPath: "/home/wdk/.local/share/goforge-graph-all", ...)`
- **Export & Land to `origin` (`bdkaizer/goplus-cmplt`):**
  ```bash
  ~/cine/.bin/gem-export \
    --repo ~/cine/goplus-cmplt \
    --branch <prefix>/<slug> \
    --title "<pr-title>" \
    --paths <explicit-files> \
    --ci-passed \
    --clean
  h2go land
  ```
  `h2go land` automatically verifies against the multi-module Go+ CI sequence, merges to `origin/main`, repacks `goforge-workspace.tar.gz` + `goforge-scip.tar.xz`, and refreshes `~/.local/share/goforge-graph-all`.
