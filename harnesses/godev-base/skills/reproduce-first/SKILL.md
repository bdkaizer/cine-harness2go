---
name: reproduce-first
description: Reproduce a Go bug or regression with a focused failing test before editing production code.
---
# Reproduce First

1. Identify the smallest package and entry point affected by the reported bug.
2. Add a focused table-driven or targeted unit test in the package's `*_test.go` file that asserts the expected behavior.
3. Run `go test -race -count=1 ./<pkg> -run <TestName>` and confirm it fails for the expected reason.
4. Implement the minimal production fix, re-run the targeted test, then run `go test -race -count=1 ./...`.
