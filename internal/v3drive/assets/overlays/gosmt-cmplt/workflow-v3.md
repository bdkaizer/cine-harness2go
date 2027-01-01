---
trigger: always_on
description: Segregated Workflow v3 rules for gosmt-cmplt (goforge profile; zero tracked v3 files in upstream fork).
---

# Workflow v3 — `gosmt-cmplt` (`goforge` Profile)

- **Zero Tracked Scaffolding:** This rule file and `AGENTS.md` are local-only overlays masked by `.git/info/exclude`. Never `git add -f` them or create `scripts/ci.sh` inside `gosmt-cmplt` so PRs back to `brain-fuel/gosmt` remain 100% clean.
- **Verify Locally:** Run `BASH_ENV= bash scripts/check-all.sh` (leave `GOWORK` unset so sibling `../goplus-cmplt/std` is wired automatically).
- **Deliver via Workflow v3 Patch Mailbox (no GitHub MCP PR dialogs):**
  ```bash
  ~/cine/.bin/gem-export \
    --repo ~/cine/gosmt-cmplt \
    --branch <prefix>/<slug> \
    --title "<pr-title>" \
    --paths <file1,file2> \
    --ci-passed \
    --clean
  ```
  Then land with `h2go land` (auto-routes to the `goforge` rolling bundle `goforge-workspace.tar.gz` + `goforge-scip.tar.xz` and refreshes `/home/wdk/.local/share/goforge-graph-all`).
- **SpannerCG Queries:** Pass `projectPath: "/home/wdk/.local/share/goforge-graph-all"` on LG Gram (or `/tmp/goforge-graph-all` on GemVM). Keep queries narrow (`maxFiles: 2`).
