---
name: reproduce-first
description: Reproduce a Go bug or regression with a focused failing test before editing production code.
---
# Reproduce First

1. Identify the smallest package and entry point affected by the reported issue.
2. Add a focused table-driven or targeted unit test inside the package's canonical `*_test.go` file (never a session-named `*_sN_test.go` file).
3. Run `GOWORK=off go test -race -count=1 ./<pkg> -run <TestName>` and confirm it fails for the expected reason.
4. Implement the minimal production fix, re-run the targeted test, then run full `GOWORK=off BASH_ENV= bash scripts/ci.sh` (or `go test -race -count=1 ./...`).
