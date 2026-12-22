/-
  Harness2.Budget: Exact rollout/session counts (R = 4k, P = 3k), duplicate-freedom
  (Nodup), and retry-attempt independence for arbitrary k ≥ 1.
-/
import Harness2.Labels

namespace Harness2

/-- A list has no duplicate elements (`List.Pairwise (· ≠ ·)`). -/
abbrev Nodup (xs : List α) : Prop :=
  List.Pairwise (· ≠ ·) xs

theorem rangeFrom_length (s n : Nat) : (rangeFrom s n).length = n := by
  induction n generalizing s with
  | zero => rfl
  | succ n ih =>
    simp [rangeFrom, ih]

theorem range1_length (k : Nat) : (range1 k).length = k :=
  rangeFrom_length 1 k

theorem concatMap_pair_length (f g : α → β) (xs : List α) :
    (concatMap (fun x => [f x, g x]) xs).length = 2 * xs.length := by
  induction xs with
  | nil => rfl
  | cons x xs ih =>
    simp [concatMap, ih]
    omega

theorem concatMap_triple_length (f g h : α → β) (xs : List α) :
    (concatMap (fun x => [f x, g x, h x]) xs).length = 3 * xs.length := by
  induction xs with
  | nil => rfl
  | cons x xs ih =>
    simp [concatMap, ih]
    omega

/-- Parallel ("agg") mode records exactly `3k` proposer sessions for all `k`. -/
theorem agg_P (k : Nat) : (aggSessions k).length = 3 * k := by
  simp [aggSessions, aggCandLabels, aggFinalLabels, concatMap_pair_length, range1_length]
  omega

/-- Parallel ("agg") mode records exactly `4k` rollouts for all `k`. -/
theorem agg_R (k : Nat) : (aggRollouts k).length = 4 * k := by
  simp [aggRollouts, baseLabels, aggCandLabels, aggFinalLabels, concatMap_pair_length, range1_length]
  omega

/-- Sequential ("seq") mode records exactly `3k` proposer sessions for all `k`. -/
theorem seq_P (k : Nat) : (seqSessions k).length = 3 * k := by
  simp [seqSessions, seqRoundLabels, concatMap_triple_length, range1_length]

/-- Sequential ("seq") mode records exactly `4k` rollouts for all `k`. -/
theorem seq_R (k : Nat) : (seqRollouts k).length = 4 * k := by
  simp [seqRollouts, baseLabels, seqRoundLabels, concatMap_triple_length, range1_length]
  omega

-- Membership and Nodup helper lemmas.

theorem mem_rangeFrom {s n x : Nat} (h : x ∈ rangeFrom s n) : s ≤ x := by
  induction n generalizing s with
  | zero => cases h
  | succ n ih =>
    simp [rangeFrom] at h
    rcases h with rfl | htail
    · exact Nat.le_refl _
    · exact Nat.le_trans (Nat.le_succ s) (ih htail)

theorem rangeFrom_nodup (s n : Nat) : Nodup (rangeFrom s n) := by
  induction n generalizing s with
  | zero => exact List.Pairwise.nil
  | succ n ih =>
    unfold rangeFrom Nodup
    rw [List.pairwise_cons]
    refine ⟨?_, ih (s + 1)⟩
    intro y hy heq
    have hle : s + 1 ≤ y := mem_rangeFrom hy
    omega

theorem range1_nodup (k : Nat) : Nodup (range1 k) :=
  rangeFrom_nodup 1 k

theorem nodup_map_of_inj {f : α → β} (hinj : ∀ x y, f x = f y → x = y)
    {xs : List α} (hnd : Nodup xs) : Nodup (xs.map f) := by
  induction hnd with
  | nil => exact List.Pairwise.nil
  | @cons a as hrel htail ih =>
    simp only [List.map, List.pairwise_cons, List.mem_map]
    refine ⟨?_, ih⟩
    intro b ⟨a', ha', hfa⟩ heq
    subst hfa
    exact hrel a' ha' (hinj a a' heq)

theorem nodup_append {xs ys : List α}
    (hx : Nodup xs) (hy : Nodup ys) (hdisj : ∀ x ∈ xs, ∀ y ∈ ys, x ≠ y) :
    Nodup (xs ++ ys) := by
  induction hx with
  | nil => simpa using hy
  | @cons a as hrel htail ih =>
    simp only [List.cons_append, List.pairwise_cons, List.mem_append]
    refine ⟨?_, ih (fun x hx y hy => hdisj x (List.mem_cons_of_mem a hx) y hy)⟩
    intro b hb
    rcases hb with hba | hby
    · exact hrel b hba
    · exact hdisj a (List.mem_cons_self ..) b hby

theorem mem_aggCandLabels {l : Label} {xs : List Nat}
    (h : l ∈ concatMap (fun x => [Label.inv x, Label.dom x]) xs) :
    (∃ j ∈ xs, l = Label.inv j ∨ l = Label.dom j) := by
  induction xs with
  | nil => cases h
  | cons x xs ih =>
    simp [concatMap] at h
    rcases h with rfl | rfl | hrest
    · exact ⟨x, List.mem_cons_self .., Or.inl rfl⟩
    · exact ⟨x, List.mem_cons_self .., Or.inr rfl⟩
    · rcases ih hrest with ⟨j, hj, hform⟩
      exact ⟨j, List.mem_cons_of_mem x hj, hform⟩

theorem aggCand_nodup_aux {xs : List Nat} (hnd : Nodup xs) :
    Nodup (concatMap (fun x => [Label.inv x, Label.dom x]) xs) := by
  induction hnd with
  | nil => exact List.Pairwise.nil
  | @cons a as hrel htail ih =>
    unfold concatMap
    have hpair : Nodup [Label.inv a, Label.dom a] := by
      simp [Nodup]
    refine nodup_append hpair ih ?_
    intro x hx y hy hxy
    rcases mem_aggCandLabels hy with ⟨j, hj, hjform⟩
    have hne : a ≠ j := hrel j hj
    simp at hx
    rcases hx with rfl | rfl <;> rcases hjform with rfl | rfl <;> cases hxy <;> exact hne rfl

theorem mem_seqRoundLabels {l : Label} {xs : List Nat}
    (h : l ∈ concatMap (fun t => [Label.inv t, Label.dom t, Label.c t]) xs) :
    (∃ j ∈ xs, l = Label.inv j ∨ l = Label.dom j ∨ l = Label.c j) := by
  induction xs with
  | nil => cases h
  | cons x xs ih =>
    simp [concatMap] at h
    rcases h with rfl | rfl | rfl | hrest
    · exact ⟨x, List.mem_cons_self .., Or.inl rfl⟩
    · exact ⟨x, List.mem_cons_self .., Or.inr (Or.inl rfl)⟩
    · exact ⟨x, List.mem_cons_self .., Or.inr (Or.inr rfl)⟩
    · rcases ih hrest with ⟨j, hj, hform⟩
      exact ⟨j, List.mem_cons_of_mem x hj, hform⟩

theorem seqRound_nodup_aux {xs : List Nat} (hnd : Nodup xs) :
    Nodup (concatMap (fun t => [Label.inv t, Label.dom t, Label.c t]) xs) := by
  induction hnd with
  | nil => exact List.Pairwise.nil
  | @cons a as hrel htail ih =>
    unfold concatMap
    have htriple : Nodup [Label.inv a, Label.dom a, Label.c a] := by
      simp [Nodup]
    refine nodup_append htriple ih ?_
    intro x hx y hy hxy
    rcases mem_seqRoundLabels hy with ⟨j, hj, hjform⟩
    have hne : a ≠ j := hrel j hj
    simp at hx
    rcases hx with rfl | rfl | rfl <;> rcases hjform with rfl | rfl | rfl <;> cases hxy <;> exact hne rfl

theorem baseLabels_nodup (k : Nat) : Nodup (baseLabels k) :=
  nodup_map_of_inj (fun _ _ h => by cases h; rfl) (range1_nodup k)

theorem aggFinalLabels_nodup (k : Nat) : Nodup (aggFinalLabels k) :=
  nodup_map_of_inj (fun _ _ h => by cases h; rfl) (range1_nodup k)

theorem aggSessions_nodup (k : Nat) : Nodup (aggSessions k) := by
  refine nodup_append (aggCand_nodup_aux (range1_nodup k)) (aggFinalLabels_nodup k) ?_
  intro x hx y hy hxy
  rcases mem_aggCandLabels hx with ⟨i, _, hiform⟩
  simp [aggFinalLabels] at hy
  rcases hy with ⟨j, _, rfl⟩
  rcases hiform with rfl | rfl <;> cases hxy

/-- Parallel ("agg") mode produces strictly duplicate-free rollout and session label lists. -/
theorem agg_nodup (k : Nat) : Nodup (aggRollouts k) ∧ Nodup (aggSessions k) := by
  refine ⟨?_, aggSessions_nodup k⟩
  refine nodup_append (baseLabels_nodup k) (aggSessions_nodup k) ?_
  intro x hx y hy hxy
  simp [baseLabels] at hx
  rcases hx with ⟨i, _, rfl⟩
  simp [aggFinalLabels] at hy
  rcases hy with hcand | ⟨j, _, rfl⟩
  · rcases mem_aggCandLabels hcand with ⟨j, _, rfl | rfl⟩ <;> cases hxy
  · cases hxy

theorem seqSessions_nodup (k : Nat) : Nodup (seqSessions k) :=
  seqRound_nodup_aux (range1_nodup k)

/-- Sequential ("seq") mode produces strictly duplicate-free rollout and session label lists. -/
theorem seq_nodup (k : Nat) : Nodup (seqRollouts k) ∧ Nodup (seqSessions k) := by
  refine ⟨?_, seqSessions_nodup k⟩
  refine nodup_append (baseLabels_nodup k) (seqSessions_nodup k) ?_
  intro x hx y hy hxy
  simp [baseLabels] at hx
  rcases hx with ⟨i, _, rfl⟩
  rcases mem_seqRoundLabels hy with ⟨j, _, rfl | rfl | rfl⟩ <;> cases hxy

/-- Recorded session ledger entry tracking retries separately from stage count `P`. -/
structure SessionLedgerEntry where
  label : Label
  attempts : Nat
  deriving DecidableEq, Repr

def recordSessions (labels : List Label) (attemptsOf : Label → Nat) : List SessionLedgerEntry :=
  labels.map (fun l => { label := l, attempts := attemptsOf l })

/-- Stage retries (`attemptsOf l ∈ {1, 2}`) never alter session count `P = 3k`. -/
theorem attempts_not_counted (k : Nat) (attemptsOf : Label → Nat) :
    (recordSessions (aggSessions k) attemptsOf).length = 3 * k ∧
    (recordSessions (seqSessions k) attemptsOf).length = 3 * k := by
  simp [recordSessions, agg_P, seq_P]

end Harness2
