---
name: go-diff-audit
description: Verify formatting, go vet, coverage, and git diff cleanliness strictly after all Pass 2/3 edits before completing a Go coding task.
---
# Go Diff Audit

Run this checklist strictly **after** all implementation and Pass 2/3 review edits are complete (never concurrently with `diff-reviewer`; wait for any in-flight CI task first). Always run Step 2 **before** Step 5 — never invoke slow `scripts/ci.sh` before `.agents/bin/scripts__diff_summary` passes with 0 issues.

1. If any `Fuzz*` test was added or modified, run a bounded anchored fuzz smoke pass (`GOWORK=off go test -run=^$ -fuzz=^Fuzz<Name>$ -fuzztime=2s ./<pkg>`) and verify no stray `testdata/fuzz/` corpus files remain.
2. Run `.agents/bin/scripts__diff_summary` to inspect `git status --short -uall`, `git diff --stat`, untracked file sizes, `gofmt -s -l`, `go vet ./...`, JSON syntax, scoped `golangci-lint`, and changed-package `-race` / diff-scoped coverage (no need to run a separate `git status --short` or duplicate `go vet ./...`; note that its `-race` pass covers only changed packages, not `./...`).
3. If any changed `.go` file is unformatted, fails scoped `golangci-lint`, or violates `.golangci.yml` `goimports` grouping, fix only modified files and re-run Step 2 until it exits `0`.
4. Confirm only intentional source/test/schema edits are present, zero non-`main` touched production functions with executable statements are left at `0.0% [UNCOVERED]`, and no multi-statement (`>= 3` stmts) uncovered DIFF-CHANGED feature/wiring blocks or newly added safety, cancellation, timeout, or Pass-2/3 fix branches remain untested — add the missing test (making long wall-clock timeout constants test-overridable inside the package if needed) instead of deferring it to a "Follow-Up" note.
5. Run full-repo verification **strictly after the final file edit**: `GOWORK=off BASH_ENV= bash scripts/ci.sh` (or `GOWORK=off go test -race -count=1 ./... && GOWORK=off go vet ./...` when `scripts/ci.sh` is absent) and confirm `exit 0`. If Step 5 fails and requires any edit, fix it, re-run Step 2, and re-run Step 5 until `exit 0` — never stop by citing an earlier failed or pre-edit CI run. If `scripts/ci.sh` fails (or already failed in Pass 1 after passing all other build/test/spec stages, with no formal spec/vector files changed) solely on pre-existing lint issues in untouched files outside task scope, do not edit untouched files or re-run slow `scripts/ci.sh` — confirm `GOWORK=off go test -race -count=1 ./... && GOWORK=off golangci-lint run --new-from-rev=HEAD` exits `0`.
