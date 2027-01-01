---
trigger: always_on
description: Segregated Workflow v3 rules for goplus-cmplt (goforge profile; zero tracked v3 files in upstream fork).
---

# Workflow v3 — `goplus-cmplt` (`goforge` Profile)

- **Zero Tracked Scaffolding:** This rule file and `AGENTS.md` are local-only overlays masked by `.git/info/exclude`. Never `git add -f` them or create `scripts/ci.sh` inside `goplus-cmplt` so PRs back to `brain-fuel/goplus` remain 100% clean.
- **Verify Locally:** Run root `go vet ./...`, `go build ./...`, `go test ./...`, plus nested `std` (`goplus gen -check ./...`, `go vet ./...`, `go test ./...`) and `std/algebra/lawtest` (`go test ./...`). Remove any temporary compiled `goplus` binary before exporting.
- **Deliver via Workflow v3 Patch Mailbox (no GitHub MCP PR dialogs):**
  ```bash
  ~/cine/.bin/gem-export \
    --repo ~/cine/goplus-cmplt \
    --branch <prefix>/<slug> \
    --title "<pr-title>" \
    --paths <file1,file2> \
    --ci-passed \
    --clean
  ```
  Then land with `h2go land` (auto-routes to the `goforge` rolling bundle `goforge-workspace.tar.gz` + `goforge-scip.tar.xz` and refreshes `/home/wdk/.local/share/goforge-graph-all`).
- **SpannerCG Queries:** Pass `projectPath: "/home/wdk/.local/share/goforge-graph-all"` on LG Gram (or `/tmp/goforge-graph-all` on GemVM). Keep queries narrow (`maxFiles: 2`).
