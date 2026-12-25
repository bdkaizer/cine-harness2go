---
name: reproduce-first
description: Reproduce a Go bug or regression with a focused failing test before editing production code.
---
# Reproduce First

1. Identify the smallest affected package(s) and entry points. Before writing tests, read sibling type/helper files (e.g., `types.go`) and directly called collaborator methods so test fixtures match actual field types and runtime semantics.
2. Add focused table-driven or targeted reproducing tests inside each package's canonical `*_test.go` file (never a session-named `*_sN_test.go` file). For state-generation or concurrency guards, include a subtest for every state-invalidating entrypoint, including idle/early-return paths.
3. For single-bug or multi-bug tasks, run one batched targeted command `GOWORK=off go test -race -count=1 -run '<TestRegex>' <pkgs...>` to confirm the new tests fail (or race) for the expected reason before editing production code.
4. Implement the minimal production fixes, re-run the targeted `-race` tests, then proceed to Pass 1 `.agents/bin/scripts__diff_summary` and Pass 2 `diff-reviewer` (defer full `GOWORK=off BASH_ENV= bash scripts/ci.sh` to Final Gate after Pass 2/3 edits).
