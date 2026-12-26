Fix two data-isolation and output-sanitization bugs in `internal/journal/store.go` and `internal/rehearsal/diff.go` in `github.com/bdkaizer/staged`:

### Defects to Fix
1. **Shallow `SyncRef` clone (`internal/journal/store.go`):** `cloneTake` copies `*t.SyncRef` at the top level while leaving nested pointer subfields (`Timecode`, `SpeedRatio`, `AudioSample`, `Beat`) aliased to caller memory. Deep-clone every non-nil nested pointer subfield inside `SyncRef` on both `Append` and snapshot reads.
2. **Unicode C1 control leakage (`internal/rehearsal/diff.go`):** `sanitizeMarkdown` hand-rolls an ASCII-only control check (`r < 0x20 || r == 0x7f`), allowing Unicode C1 control characters (`U+0080..U+009F`, including `U+0085` NEL and `U+009B` CSI) to leak into Markdown output. Reuse `internal/sanitize.IsControl(r)` so C0, DEL, and C1 control characters are stripped uniformly.

### Verification
- Add fail-first `-race` regression tests in `internal/journal/journal_test.go` (mutating nested `SyncRef` pointer subfields on both caller input and returned takes) and `internal/rehearsal/rehearsal_test.go` (asserting `\u0085` and `\u009b` are stripped).
- Do NOT modify `internal/unit/` or `spec/`. Run `go test -race ./internal/journal/... ./internal/rehearsal/...` and `go vet ./...` (`GOPROXY=off`).
