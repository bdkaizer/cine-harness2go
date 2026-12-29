# Vendored ATIF v2.0 specification (pinned)

Pinned copy of Harbor RFC 0004 "Agent Trajectory Interchange Format v2.0" (`ATIF-v2.0`, status **Draft**), from
`harbor-framework/harbor` `rfcs/0004-trajectory-format-v2*` as merged in PR #4134 (2026-12-11).

| File | Purpose |
|---|---|
| `0004-trajectory-format-v2.md` | Main RFC (records, events, consolidation, metrics, extensions) |
| `0004a-canonical-actions.md` | Canonical actions catalog (`shell_command`, `message_send`, `subagent`, ...) |
| `session.atif-e.jsonl` | RFC example events document — decode fixture for `internal/atif` |
| `session.atif.jsonl` | RFC example trajectories document — golden output for linear consolidation |

`internal/atif` implements a documented subset (events journal, linear consolidation; no branches, compaction, blobs,
or projections). Updating this copy is a deliberate PR: re-run `go test ./internal/atif/` against the new fixtures.
