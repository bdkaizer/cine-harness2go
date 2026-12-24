Implement package `timeline` (`pkg/timeline/timeline.go` and `pkg/timeline/timeline_test.go`) in `github.com/bdkaizer/cine-fx` for exact rational musical-time cueing, overcrank/undercrank speed scaling, and deterministic procedural camera motion curves.

### Domain Context
This repository already has `github.com/bdkaizer/cine-domain/pkg/cine` (`v0.3.2`) and `pkg/vcam` (`SampleTransition`, `FrameSample`).
Do NOT modify existing packages; add only `pkg/timeline/` and import `pkg/vcam` and `cine` cleanly.

### Required Exported API (`package timeline`)
1. **Sentinel Errors**:
   - `ErrInvalidTempo`, `ErrInvalidMeter`, `ErrInvalidPosition`, `ErrInvalidSpeedRatio`, `ErrInvalidNoiseConfig`, `ErrInvalidSpringConfig`.
2. **Exact Rational Musical Grid (`math/big.Rat`)**:
   - `type Meter struct { BeatsPerBar uint16; BeatUnit uint16 }` (`BeatsPerBar >= 1`, `BeatUnit` power of 2 in `{1,2,4,8,16}`).
   - `type BeatPosition struct { Bar uint32; Beat uint16; Subdivision uint16; SubdivisionsPerBeat uint16 }` (1-based `Bar >= 1`, `1 <= Beat <= Meter.BeatsPerBar`, `0 <= Subdivision < SubdivisionsPerBeat` when `SubdivisionsPerBeat > 0`).
   - `type MusicalClock struct { BPM *big.Rat; Meter Meter }` with `NewMusicalClock(bpmNum, bpmDen int64, meter Meter) (MusicalClock, error)` (validates positive finite rational BPM in `[1, 999]` and valid meter).
   - `(c MusicalClock) PositionToSeconds(pos BeatPosition) (*big.Rat, error)` — exact rational seconds elapsed from `Bar=1, Beat=1, Subdivision=0` using `60 / BPM` seconds per beat.
   - `(c MusicalClock) DurationToNextBarMS(elapsedSec *big.Rat) (uint32, error)` — returns exact rounded milliseconds remaining until the next bar boundary (0 if already on an exact bar boundary; rejects negative `elapsedSec`).
3. **Overcrank / Undercrank Timing (`CaptureFPS` vs `PlaybackFPS`)**:
   - `type SpeedScale struct { CaptureFPS cine.FrameRate; PlaybackFPS cine.FrameRate }` with `Validate() error`.
   - `(s SpeedScale) Ratio() (*big.Rat, error)` — exact `CaptureFPS / PlaybackFPS` (e.g. `48/1` capture played at `24/1` = `2/1` slow-mo).
   - `(s SpeedScale) RealWorldDurationMS(deliveredScreenMS uint32) (uint32, error)` — exact rational scaling so a camera move completes in `deliveredScreenMS / Ratio` real-world milliseconds (overflow-safe, rounded half-to-even or nearest ms).
4. **Deterministic Procedural Motion & Beat-Snapped Sampling**:
   - `type HandheldNoise struct { Seed uint64; PanAmpDeci float64; TiltAmpDeci float64; RollAmpDeci float64; FreqHz float64 }`
   - `EvaluateHandheldNoise(cfg HandheldNoise, tSec float64) (dPan, dTilt, dRoll float64, err error)` — deterministic, continuous, zero-alloc smooth value-noise/trigonometric synthesis (bounded by `±AmpDeci`, pure function of `(cfg, tSec)`, no global RNG state!).
   - `SampleBeatTransition(clock MusicalClock, start, end cine.Attitude, sweep *cine.PanSweep, beats uint32, easing cine.EasingCurve, fps cine.FrameRate) ([]vcam.FrameSample, error)` — computes exact duration in milliseconds for `beats` beats and delegates to `vcam.SampleTransition`.

### Verification
Write thorough tests in `pkg/timeline/timeline_test.go` covering exact `big.Rat` identities (120 BPM 4/4 -> bar 2 beat 1 == 2s exact; reduced/unreduced BPM equivalence; 48/24 and 60000/1001 vs 24000/1001 overcrank ratios; determinism and amplitude bounds of `EvaluateHandheldNoise`; `SampleBeatTransition` integration with `pkg/vcam`; invalid/overflow/negative rejections) and verify `GOWORK=off BASH_ENV= bash scripts/ci.sh` passes cleanly.
