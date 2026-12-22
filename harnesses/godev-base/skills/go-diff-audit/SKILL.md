---
name: go-diff-audit
description: Verify formatting, go vet, and git diff cleanliness before completing a Go coding task.
---
# Go Diff Audit

1. Run `.agents/bin/scripts__diff_summary` to inspect changed files, formatting (`gofmt -l`), and `go vet ./...`.
2. If any changed `.go` file is unformatted, run `gofmt -w` on the modified files only.
3. Ensure `git status --short` lists only intentional source/test edits and no stray artifacts.
4. Re-run `go test -race -count=1 ./...` after any final formatting or cleanup edit.
