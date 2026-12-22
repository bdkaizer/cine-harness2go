/-
  Harness2.Labels: Canonical rollout and improvement-session label schedules
  for parallel ("agg") and sequential ("seq") recursion modes.
-/
namespace Harness2

/-- Rollout and improvement-stage labels in Harness². -/
inductive Label where
  | base (i : Nat)
  | inv (i : Nat)
  | dom (i : Nat)
  | agg (i : Nat)
  | c (i : Nat)
  deriving DecidableEq, Repr

/-- `rangeFrom s n` produces `[s, s+1, ..., s+n-1]`. -/
def rangeFrom : Nat → Nat → List Nat
  | _, 0 => []
  | s, n + 1 => s :: rangeFrom (s + 1) n

/-- 1-indexed budget indices `[1, 2, ..., k]`. -/
def range1 (k : Nat) : List Nat :=
  rangeFrom 1 k

/-- Version-independent `concatMap` over lists. -/
def concatMap (f : α → List β) : List α → List β
  | [] => []
  | x :: xs => f x ++ concatMap f xs

/-- Shared base rollout labels `[base 1, ..., base k]`. -/
def baseLabels (k : Nat) : List Label :=
  (range1 k).map Label.base

/-- Parallel candidate labels `[inv 1, dom 1, ..., inv k, dom k]`. -/
def aggCandLabels (k : Nat) : List Label :=
  concatMap (fun i => [Label.inv i, Label.dom i]) (range1 k)

/-- Parallel final aggregation labels `[agg 1, ..., agg k]`. -/
def aggFinalLabels (k : Nat) : List Label :=
  (range1 k).map Label.agg

/-- Complete rollout sequence for `agg` mode (`R = 4k`). -/
def aggRollouts (k : Nat) : List Label :=
  baseLabels k ++ (aggCandLabels k ++ aggFinalLabels k)

/-- Complete proposer-session sequence for `agg` mode (`P = 3k`). -/
def aggSessions (k : Nat) : List Label :=
  aggCandLabels k ++ aggFinalLabels k

/-- Sequential per-round labels `[inv 1, dom 1, c 1, ..., inv k, dom k, c k]`. -/
def seqRoundLabels (k : Nat) : List Label :=
  concatMap (fun t => [Label.inv t, Label.dom t, Label.c t]) (range1 k)

/-- Complete rollout sequence for `seq` mode (`R = 4k`). -/
def seqRollouts (k : Nat) : List Label :=
  baseLabels k ++ seqRoundLabels k

/-- Complete proposer-session sequence for `seq` mode (`P = 3k`). -/
def seqSessions (k : Nat) : List Label :=
  seqRoundLabels k

-- Compile-time sanity checks against the Python golden schedule at k = 2.
#guard aggRollouts 2 ==
  [.base 1, .base 2, .inv 1, .dom 1, .inv 2, .dom 2, .agg 1, .agg 2]
#guard aggSessions 2 ==
  [.inv 1, .dom 1, .inv 2, .dom 2, .agg 1, .agg 2]
#guard seqRollouts 2 ==
  [.base 1, .base 2, .inv 1, .dom 1, .c 1, .inv 2, .dom 2, .c 2]
#guard seqSessions 2 ==
  [.inv 1, .dom 1, .c 1, .inv 2, .dom 2, .c 2]

end Harness2
