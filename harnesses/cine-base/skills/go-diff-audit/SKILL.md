---
name: go-diff-audit
description: Verify formatting, go vet, coverage, and git diff cleanliness strictly after all Pass 2/3 edits before completing a Go coding task.
---
# Go Diff Audit

Run this checklist strictly **after** all implementation and Pass 2/3 review edits are complete (never concurrently with `diff-reviewer`; wait for any in-flight CI task first).

1. If any `Fuzz*` test was added or modified, run a bounded anchored fuzz smoke pass (`GOWORK=off go test -run=^$ -fuzz=^Fuzz<Name>$ -fuzztime=2s ./<pkg>`) and verify no stray `testdata/fuzz/` corpus files remain.
2. Run `.agents/bin/scripts__diff_summary` to inspect `git status --short -uall`, `git diff --stat`, untracked file sizes, `gofmt -s -l`, `go vet`, JSON syntax, and `<100%` per-function / uncovered line ranges (no need to run a separate `git status --short`).
3. If any changed `.go` file is unformatted or violates `.golangci.yml` `goimports` grouping, fix only modified files.
4. Confirm only intentional source/test/schema edits are present and no non-`main` production functions are unexpectedly left at `0.0% [UNCOVERED]`.
5. Run `GOWORK=off BASH_ENV= bash scripts/ci.sh` (or `GOWORK=off go test -race -count=1 ./... && GOWORK=off go vet ./...` when `scripts/ci.sh` is absent) as the final command after any edit. If `scripts/ci.sh` fails solely on pre-existing lint issues in untouched files outside task scope, do not edit untouched files — confirm `golangci-lint run --new-from-rev=HEAD` plus `go test -race -count=1 ./...` and `go vet ./...` exit 0.
