/-
  Harness2.AnonIds: Bijective base-26 candidate anonymization (`A..Z, AA..ZZ, AAA...`),
  `assignIds` bijection over duplicate-free candidate pools, and deterministic fallback
  pool-membership safety (selection.py).
-/
import Harness2.Budget

namespace Harness2

/-- 1-indexed bijective base-26 digit encoding (`0 ↦ []`, `1 ↦ [0] ("A")`, `26 ↦ [25] ("Z")`, `27 ↦ [0,0] ("AA")`). -/
def encodePos (m : Nat) : List (Fin 26) :=
  if _ : m = 0 then
    []
  else
    let q := (m - 1) / 26
    let r : Fin 26 := ⟨(m - 1) % 26, Nat.mod_lt _ (by decide)⟩
    encodePos q ++ [r]
termination_by m
decreasing_by
  omega

/-- Left-to-right inverse decoding a bijective base-26 digit list back to `m : Nat`. -/
def decodePos (ds : List (Fin 26)) : Nat :=
  ds.foldl (fun acc d => acc * 26 + (d.val + 1)) 0

theorem decodePos_append_singleton (ds : List (Fin 26)) (d : Fin 26) :
    decodePos (ds ++ [d]) = decodePos ds * 26 + (d.val + 1) := by
  simp [decodePos, List.foldl_append]

/-- `decodePos` is a strict left inverse of `encodePos` for all `m : Nat`. -/
theorem decodePos_encodePos (m : Nat) : decodePos (encodePos m) = m := by
  induction m using Nat.strongRecOn with
  | ind m ih =>
    unfold encodePos
    split
    · next h0 => subst h0; rfl
    · next hne =>
      rw [decodePos_append_singleton]
      have hlt : (m - 1) / 26 < m := by omega
      rw [ih ((m - 1) / 26) hlt]
      simp only
      omega

theorem foldl_pos_aux (ds : List (Fin 26)) (acc : Nat) (hacc : 0 < acc) :
    0 < ds.foldl (fun a d => a * 26 + (d.val + 1)) acc := by
  induction ds generalizing acc with
  | nil => exact hacc
  | cons d rest ih =>
    exact ih (acc * 26 + (d.val + 1)) (by omega)

theorem decodePos_pos {ds : List (Fin 26)} (h : ds ≠ []) : 0 < decodePos ds := by
  cases ds with
  | nil => contradiction
  | cons d rest =>
    unfold decodePos
    simp only [List.foldl]
    exact foldl_pos_aux rest (0 * 26 + (d.val + 1)) (by omega)

theorem encodePos_step (acc : Nat) (d : Fin 26) :
    encodePos (acc * 26 + (d.val + 1)) = encodePos acc ++ [d] := by
  have hd : d.val < 26 := d.isLt
  let m := acc * 26 + (d.val + 1)
  have hne : m ≠ 0 := by dsimp [m]; omega
  have hq : (m - 1) / 26 = acc := by dsimp [m]; omega
  have hr : (m - 1) % 26 = d.val := by dsimp [m]; omega
  conv =>
    lhs
    unfold encodePos
  split
  · omega
  · have hfin : (⟨(m - 1) % 26, Nat.mod_lt _ (by decide)⟩ : Fin 26) = d := by
      ext
      exact hr
    rw [hq, hfin]

theorem encodePos_foldl (ds : List (Fin 26)) (acc : Nat) :
    encodePos (ds.foldl (fun a d => a * 26 + (d.val + 1)) acc) = encodePos acc ++ ds := by
  induction ds generalizing acc with
  | nil => simp
  | cons d rest ih =>
    simp only [List.foldl]
    rw [ih (acc * 26 + (d.val + 1)), encodePos_step]
    simp [List.append_assoc]

/-- `encodePos` is also a right inverse of `decodePos` on all digit lists. -/
theorem encodePos_decodePos (ds : List (Fin 26)) : encodePos (decodePos ds) = ds := by
  unfold decodePos
  rw [encodePos_foldl ds 0]
  have h0 : encodePos 0 = [] := by unfold encodePos; rfl
  simp [h0]

/-- Map `0..25` to `'A'..'Z'`. -/
def digitToChar (d : Fin 26) : Char :=
  Char.ofNat (65 + d.val)

/-- Predicate characterizing uppercase ASCII characters `'A'..'Z'`. -/
def isUpperAscii (c : Char) : Prop :=
  65 ≤ c.toNat ∧ c.toNat ≤ 90

theorem digitToChar_toNat : ∀ d : Fin 26, (digitToChar d).toNat = 65 + d.val := by
  decide

theorem digitToChar_injective {d1 d2 : Fin 26} (h : digitToChar d1 = digitToChar d2) :
    d1 = d2 := by
  have hnat : (digitToChar d1).toNat = (digitToChar d2).toNat := congrArg Char.toNat h
  rw [digitToChar_toNat, digitToChar_toNat] at hnat
  ext
  omega

theorem map_injective_of_inj {f : α → β} (hinj : ∀ x y, f x = f y → x = y) :
    ∀ xs ys : List α, xs.map f = ys.map f → xs = ys
  | [], [], _ => rfl
  | [], _ :: _, h => by cases h
  | _ :: _, [], h => by cases h
  | x :: xs, y :: ys, h => by
    simp only [List.map, List.cons.injEq] at h
    rcases h with ⟨hxy, htail⟩
    rw [hinj x y hxy, map_injective_of_inj hinj xs ys htail]

/-- 0-indexed anonymous candidate ID matching `selection.py:_anon_id` (`0 ↦ "A", 25 ↦ "Z", 26 ↦ "AA"`). -/
def anonId (n : Nat) : String :=
  String.ofList ((encodePos (n + 1)).map digitToChar)

-- Compile-time checks against Python golden `_anon_id` values.
#guard anonId 0 == "A"
#guard anonId 25 == "Z"
#guard anonId 26 == "AA"
#guard anonId 27 == "AB"
#guard anonId 51 == "AZ"
#guard anonId 52 == "BA"
#guard anonId 701 == "ZZ"
#guard anonId 702 == "AAA"

/-- `anonId` is globally injective over all `Nat`. -/
theorem anonId_injective {i j : Nat} (h : anonId i = anonId j) : i = j := by
  unfold anonId at h
  have hlist : (String.ofList ((encodePos (i + 1)).map digitToChar)).toList =
      (String.ofList ((encodePos (j + 1)).map digitToChar)).toList :=
    congrArg String.toList h
  rw [String.toList_ofList, String.toList_ofList] at hlist
  have henc : encodePos (i + 1) = encodePos (j + 1) :=
    map_injective_of_inj (fun _ _ h => digitToChar_injective h) _ _ hlist
  have hdec : decodePos (encodePos (i + 1)) = decodePos (encodePos (j + 1)) :=
    congrArg decodePos henc
  rw [decodePos_encodePos, decodePos_encodePos] at hdec
  omega

theorem chars_to_digits_aux (cs : List Char) (hup : ∀ c ∈ cs, isUpperAscii c) :
    ∃ ds : List (Fin 26), ds.map digitToChar = cs ∧ (cs ≠ [] → ds ≠ []) := by
  induction cs with
  | nil => exact ⟨[], rfl, fun h => absurd rfl h⟩
  | cons c rest ih =>
    have hc : isUpperAscii c := hup c (List.mem_cons_self ..)
    rcases ih (fun c' hc' => hup c' (List.mem_cons_of_mem _ hc')) with ⟨ds, hmap, _⟩
    let d : Fin 26 := ⟨c.toNat - 65, by unfold isUpperAscii at hc; omega⟩
    have hdc : digitToChar d = c := by
      unfold digitToChar
      have h65 : 65 + d.val = c.toNat := by
        unfold isUpperAscii at hc
        dsimp [d]
        omega
      rw [h65, Char.ofNat_toNat]
    refine ⟨d :: ds, ?_, fun _ hnil => by cases hnil⟩
    simp [hdc, hmap]

/-- `anonId` surjects onto every non-empty `[A-Z]+` uppercase ASCII string. -/
theorem anonId_surj_nonempty_upper (s : String)
    (hne : s.toList ≠ []) (hup : ∀ c ∈ s.toList, isUpperAscii c) :
    ∃ n : Nat, anonId n = s := by
  rcases chars_to_digits_aux s.toList hup with ⟨ds, hmap, hdsne⟩
  have hneDs : ds ≠ [] := hdsne hne
  have hpos : 0 < decodePos ds := decodePos_pos hneDs
  refine ⟨decodePos ds - 1, ?_⟩
  unfold anonId
  have hm : decodePos ds - 1 + 1 = decodePos ds := by omega
  rw [hm, encodePos_decodePos, hmap, String.ofList_toList]

-- Pool anonymization (`assignIds`) bijection properties.

def assignIdsWithOffset (offset : Nat) : List α → List (String × α)
  | [] => []
  | x :: xs => (anonId offset, x) :: assignIdsWithOffset (offset + 1) xs

def assignIds (shuffled : List α) : List (String × α) :=
  assignIdsWithOffset 0 shuffled

theorem assignIdsWithOffset_fst (offset : Nat) (xs : List α) :
    (assignIdsWithOffset offset xs).map Prod.fst = (rangeFrom offset xs.length).map anonId := by
  induction xs generalizing offset with
  | nil => rfl
  | cons x xs ih =>
    simp [assignIdsWithOffset, rangeFrom, ih]

theorem assignIdsWithOffset_snd (offset : Nat) (xs : List α) :
    (assignIdsWithOffset offset xs).map Prod.snd = xs := by
  induction xs generalizing offset with
  | nil => rfl
  | cons x xs ih =>
    simp [assignIdsWithOffset, ih]

/-- Bijectivity of `assignIds` for any shuffled permutation of duplicate-free candidate labels. -/
theorem assignIds_bij {α : Type} {shuffled : List α} (hnd : Nodup shuffled) :
    (assignIds shuffled).length = shuffled.length ∧
    Nodup ((assignIds shuffled).map Prod.fst) ∧
    Nodup ((assignIds shuffled).map Prod.snd) ∧
    (assignIds shuffled).map Prod.fst = (rangeFrom 0 shuffled.length).map anonId ∧
    (assignIds shuffled).map Prod.snd = shuffled := by
  unfold assignIds
  have hfst := assignIdsWithOffset_fst 0 shuffled
  have hsnd := assignIdsWithOffset_snd 0 shuffled
  have hlen : (assignIdsWithOffset 0 shuffled).length = shuffled.length := by
    have := congrArg List.length hsnd
    simpa using this
  have hndKeys : Nodup ((assignIdsWithOffset 0 shuffled).map Prod.fst) := by
    rw [hfst]
    exact nodup_map_of_inj (fun _ _ h => anonId_injective h) (rangeFrom_nodup 0 shuffled.length)
  have hndVals : Nodup ((assignIdsWithOffset 0 shuffled).map Prod.snd) := by
    rw [hsnd]
    exact hnd
  exact ⟨hlen, hndKeys, hndVals, hfst, hsnd⟩

-- Deterministic fallback pool safety (`selection.py:_fallback`).

def lexMinAux (best : String) : List String → String
  | [] => best
  | x :: xs => lexMinAux (if x < best then x else best) xs

theorem lexMinAux_mem (best : String) (xs : List String) :
    lexMinAux best xs = best ∨ lexMinAux best xs ∈ xs := by
  induction xs generalizing best with
  | nil => exact Or.inl rfl
  | cons x xs ih =>
    unfold lexMinAux
    split
    · rcases ih x with h | h
      · exact Or.inr (by simp [h])
      · exact Or.inr (List.mem_cons_of_mem x h)
    · rcases ih best with h | h
      · exact Or.inl h
      · exact Or.inr (List.mem_cons_of_mem x h)

/-- Deterministic selection fallback matching `selection.py:_fallback`:
    prefers lexicographically first `base*` label if present; else if `poolKind == "finals"`,
    returns lexicographically first label in `pool`; otherwise returns `none`. -/
def fallbackChoice (pool : List String) (poolKind : String) (h : pool ≠ []) : Option String :=
  match pool.filter (fun s => s.startsWith "base") with
  | b :: bs => some (lexMinAux b bs)
  | [] =>
    if poolKind == "finals" then
      match pool with
      | x :: xs => some (lexMinAux x xs)
    else
      none

/-- Whenever `fallbackChoice` returns `some r`, `r` is guaranteed to be an element of `pool`. -/
theorem fallback_in_pool (pool : List String) (poolKind : String) (h : pool ≠ [])
    {r : String} (hsome : fallbackChoice pool poolKind h = some r) :
    r ∈ pool := by
  unfold fallbackChoice at hsome
  split at hsome
  · next b bs hfilt =>
    cases hsome
    have hmemFilt : lexMinAux b bs ∈ b :: bs := by
      rcases lexMinAux_mem b bs with hEq | hIn
      · simp [hEq]
      · exact List.mem_cons_of_mem b hIn
    rw [← hfilt] at hmemFilt
    exact (List.mem_filter.mp hmemFilt).1
  · split at hsome
    · cases pool with
      | nil => contradiction
      | cons x xs =>
        dsimp at hsome
        cases hsome
        rcases lexMinAux_mem x xs with hEq | hIn
        · simp [hEq]
        · exact List.mem_cons_of_mem x hIn
    · cases hsome

/-- `fallbackChoice` returns `none` iff `poolKind ≠ "finals"` and no `base*` label is in `pool`. -/
theorem fallback_none_iff (pool : List String) (poolKind : String) (h : pool ≠ []) :
    fallbackChoice pool poolKind h = none ↔
      poolKind ≠ "finals" ∧ pool.filter (fun s => s.startsWith "base") = [] := by
  unfold fallbackChoice
  split
  · next b bs hfilt =>
    simp [hfilt]
  · next hfilt =>
    by_cases hk : poolKind = "finals"
    · subst hk
      cases pool with
      | nil => contradiction
      | cons x xs => simp
    · simp [hk, hfilt]

end Harness2
