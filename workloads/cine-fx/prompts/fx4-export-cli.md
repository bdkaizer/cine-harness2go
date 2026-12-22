Implement a schema-strict export package and CLI (`cmd/cine-fx-export`) in `github.com/bdkaizer/cine-fx` that reads validated `cine-domain` `Scene` JSON and emits a deterministic engine-neutral virtual camera manifest JSON for Blender / Unreal Engine 5 consumers, following `docs/CINE_FX_SPEC.md`:

Requirements:
1. Strictly decode input `cine.Scene` JSON using `cine-domain`'s strict `UnmarshalJSON` + `Scene.Validate()` (failing cleanly on unknown fields, invalid `SlotID`s, or malformed inputs).
2. Convert each virtual camera slot's `Vantage` coordinates into both Blender (Z-up meters) and UE5 (left-handed cm) coordinates, resolve `ParallelPair` live-to-animation links, and emit a deterministic sorted JSON manifest (`--engine blender|ue5|both`, `--in <scene.json>`, `--out <manifest.json>` or stdout).
3. Enforce strict integer safety (no NaN/Inf, clean error exit codes) and atomic output writes when `--out` is set.
4. Add unit tests covering valid scenes, `ParallelPair` coupling, invalid/unknown-field JSON rejection, and CLI flags in `cmd/cine-fx-export/main_test.go`, and pass `GOWORK=off BASH_ENV= bash scripts/ci.sh`.
