Fix the functional-option callback overwrite bug in `internal/sequencer/sequencer.go` in `github.com/bdkaizer/staged` so wrapper controllers like `internal/show.Controller` preserve caller-supplied `sequencer.WithOnStatus` hooks.

### Bug Summary
When a caller passes `sequencer.WithOnStatus(callerFn)` inside `show.Config.SequencerOpts`, `show.Controller` appends its own internal `sequencer.WithOnStatus(internalHook)` after caller options. Currently `sequencer.WithOnStatus` overwrites the callback field instead of chaining, silently dropping the caller's hook (and a `nil` callback overwrites a prior non-nil hook).

### Requirements
1. Update `sequencer.WithOnStatus` so non-nil callbacks chain in registration order (ignoring `nil` callbacks rather than wiping previously registered hooks).
2. Add a `-race` regression test in `internal/show` verifying that when a caller supplies `sequencer.WithOnStatus` in `show.Config.SequencerOpts`, BOTH the caller hook and `show.Controller`'s internal state updates fire during `Run()`.
3. Do NOT modify `internal/unit/` or `spec/`. Run `go test -race ./internal/sequencer/... ./internal/show/...` and `go vet ./...` (`GOPROXY=off`).
