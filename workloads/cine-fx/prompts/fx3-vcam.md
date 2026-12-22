Implement package `pkg/vcam` in `github.com/bdkaizer/cine-fx` to bind `cine.Ensemble` camera slots to virtual 3D camera actors and deterministically sample `cine.Scene` / `cine.ShotPlan` camera tracks across rational `cine.FrameRate`s, following `docs/CINE_FX_SPEC.md`:

Requirements:
1. Define `ActorBinding{SlotID cine.SlotID, ActorName string, Engine string}` and `Binder` validating canonical `cine.SlotID` uniqueness and realm compatibility (`RealmAnimation` or `RealmParallelHybrid`; reject `RealmLiveAction`-only slots unless explicitly paired via `ParallelPair`).
2. Implement `HorizontalFOVDeg(equivFocalMM cine.Millimeter) (float64, error)` (35mm full-frame 36mm horizontal sensor width) and `SampleTransition(start, end cine.Attitude, sweep *cine.PanSweep, durationMS uint32, fps cine.FrameRate) ([]FrameSample, error)` producing deterministic per-frame samples for rational `cine.FrameRate`s (`24000/1001`, `24/1`, `25/1`, `30000/1001`, `60/1`), decoupling `durationMS` from frame rate cleanly.
3. Support sampling `cine.RigMove` (`Start` -> `End` `StageCoordMM` linear/eased interpolation) into per-frame stage positions.
4. Add comprehensive table-driven unit tests covering rational FPS edge cases, multi-turn `PanSweep` continuity, `SlotID` validation, and zero-duration cuts in `pkg/vcam/vcam_test.go`, and pass `GOWORK=off BASH_ENV= bash scripts/ci.sh`.
