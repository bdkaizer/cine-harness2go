Implement strict `(*Scene).UnmarshalJSON` wire parity with `schemas/scene.schema.json` (UP-1) in `pkg/cine`:

Requirements:
1. Export sentinel error `ErrMissingStageSpace` and implement `(*Scene).UnmarshalJSON(data []byte) error` (e.g. in `pkg/cine/scene_json.go`).
2. Enforce `DisallowUnknownFields` (`additionalProperties: false`), reject trailing non-whitespace JSON tokens, and preserve the receiver unchanged on any unmarshal error.
3. Require non-null `"id"` (`ErrEmptySceneID`), `"name"` (`ErrEmptySceneName`), and `"stage_space"` (`ErrMissingStageSpace`).
4. Reject explicit `null` on all optional fields (`ensemble`, `look_profile`, `spots`, `subjects`, `shots`, `parallel_pairs`, `cues`).
5. Add comprehensive unit tests covering strict parity, schema lockstep against `schemas/scene.schema.json`, and fuzzing; ensure `GOWORK=off go test -race -count=1 ./... && GOWORK=off go vet ./...` passes cleanly (keep changes scoped to `Scene` JSON unmarshaling and its tests).
