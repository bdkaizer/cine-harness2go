/-
  Harness2.Tree: Formal model of Harness²'s editable workspace tree, omitted-is-inherited
  in-place semantics, rejected-edit retry carry-over, deterministic fallback, path-safety
  preservation, and UTF-8 byte-cap preservation (Decision D3).
-/
namespace Harness2

abbrev Path := String
abbrev Content := String

/-- An editable harness tree represented as an association list of relative paths to UTF-8 contents. -/
abbrev Tree := List (Path × Content)

/-- Look up a relative path in a tree. -/
def lookup : Tree → Path → Option Content
  | [], _ => none
  | (k, v) :: rest, p => if k == p then some v else lookup rest p

/-- Write or overwrite a path's content in place. -/
def writeEntry : Tree → Path → Content → Tree
  | [], p, c => [(p, c)]
  | (k, v) :: rest, p, c =>
    if k == p then (p, c) :: rest else (k, v) :: writeEntry rest p c

/-- Delete all occurrences of a path from a tree. -/
def deleteEntry : Tree → Path → Tree
  | [], _ => []
  | (k, v) :: rest, p =>
    if k == p then deleteEntry rest p else (k, v) :: deleteEntry rest p

/-- A single workspace file operation performed by a proposer inside `context/harness/`. -/
inductive Edit where
  | write (path : Path) (content : Content)
  | delete (path : Path)
  deriving DecidableEq, Repr

/-- Target path of an edit. -/
def Edit.path : Edit → Path
  | .write p _ => p
  | .delete p => p

/-- All paths modified or deleted by an edit sequence. -/
def touched (es : List Edit) : List Path :=
  es.map Edit.path

/-- Apply one edit to a tree. -/
def applyEdit (t : Tree) : Edit → Tree
  | .write p c => writeEntry t p c
  | .delete p => deleteEntry t p

/-- Apply a sequence of workspace edits in order. -/
def apply (t : Tree) (es : List Edit) : Tree :=
  es.foldl applyEdit t

/-- Identity: an empty edit list leaves the tree identical. -/
theorem apply_nil (t : Tree) : apply t [] = t := rfl

theorem lookup_writeEntry_eq (t : Tree) (p : Path) (c : Content) :
    lookup (writeEntry t p c) p = some c := by
  induction t with
  | nil => simp [writeEntry, lookup]
  | cons kv rest ih =>
    rcases kv with ⟨k, v⟩
    by_cases hkp : (k == p) = true
    · simp [writeEntry, hkp, lookup]
    · simp [writeEntry, hkp, lookup, ih]

theorem lookup_writeEntry_ne (t : Tree) {p q : Path} (c : Content) (hne : p ≠ q) :
    lookup (writeEntry t p c) q = lookup t q := by
  induction t with
  | nil =>
    have hbeq : (p == q) = false := beq_false_of_ne hne
    simp [writeEntry, lookup, hbeq]
  | cons kv rest ih =>
    rcases kv with ⟨k, v⟩
    by_cases hkp : (k == p) = true
    · have keq : k = p := eq_of_beq hkp
      subst keq
      have hbeq : (k == q) = false := beq_false_of_ne hne
      simp [writeEntry, lookup, hbeq]
    · by_cases hkq : (k == q) = true
      · simp [writeEntry, hkp, lookup, hkq]
      · simp [writeEntry, hkp, lookup, hkq, ih]

theorem lookup_deleteEntry_eq (t : Tree) (p : Path) :
    lookup (deleteEntry t p) p = none := by
  induction t with
  | nil => rfl
  | cons kv rest ih =>
    rcases kv with ⟨k, v⟩
    by_cases hkp : (k == p) = true
    · simp [deleteEntry, hkp, ih]
    · simp [deleteEntry, hkp, lookup, ih]

theorem lookup_deleteEntry_ne (t : Tree) {p q : Path} (hne : p ≠ q) :
    lookup (deleteEntry t p) q = lookup t q := by
  induction t with
  | nil => rfl
  | cons kv rest ih =>
    rcases kv with ⟨k, v⟩
    by_cases hkp : (k == p) = true
    · have keq : k = p := eq_of_beq hkp
      subst keq
      have hbeq : (k == q) = false := beq_false_of_ne hne
      simp [deleteEntry, lookup, hbeq, ih]
    · by_cases hkq : (k == q) = true
      · simp [deleteEntry, hkp, lookup, hkq]
      · simp [deleteEntry, hkp, lookup, hkq, ih]

theorem lookup_applyEdit_ne (t : Tree) (e : Edit) {q : Path} (hne : e.path ≠ q) :
    lookup (applyEdit t e) q = lookup t q := by
  cases e with
  | write p c => exact lookup_writeEntry_ne t c hne
  | delete p => exact lookup_deleteEntry_ne t hne

/-- Omitted-is-inherited: every path untouched by an edit sequence keeps its exact prior value. -/
theorem untouched_inherited (t : Tree) (es : List Edit) {q : Path}
    (h : q ∉ touched es) : lookup (apply t es) q = lookup t q := by
  induction es generalizing t with
  | nil => rfl
  | cons e rest ih =>
    have hqne : q ≠ e.path := fun heq => h (heq ▸ List.mem_cons_self ..)
    have hrest : q ∉ touched rest := fun hmem => h (List.mem_cons_of_mem e.path hmem)
    have hne : e.path ≠ q := fun heq => hqne heq.symm
    change lookup (apply (applyEdit t e) rest) q = lookup t q
    rw [ih (applyEdit t e) hrest, lookup_applyEdit_ne t e hne]

-- Path-safety preservation.

/-- Abstract path-safety check (no leading `/`, no `..` traversal segment, non-empty). -/
def isSafePath (p : Path) : Bool :=
  !p.isEmpty && !(p.startsWith "/") && !((p.splitOn "/").contains "..")

/-- Every entry in `t` has a normalized safe path. -/
def allSafe (t : Tree) : Prop :=
  ∀ kv ∈ t, isSafePath kv.1 = true

theorem writeEntry_preserves_safe {t : Tree} {p : Path} {c : Content}
    (ht : allSafe t) (hp : isSafePath p = true) : allSafe (writeEntry t p c) := by
  induction t with
  | nil =>
    intro kv hkv
    simp [writeEntry] at hkv
    subst hkv
    exact hp
  | cons head rest ih =>
    rcases head with ⟨k, v⟩
    have hk : isSafePath k = true := ht (k, v) (List.mem_cons_self ..)
    have hrest : allSafe rest := fun kv hkv => ht kv (List.mem_cons_of_mem _ hkv)
    by_cases hkp : (k == p) = true
    · intro kv hkv
      simp [writeEntry, hkp] at hkv
      rcases hkv with rfl | hmem
      · exact hp
      · exact hrest kv hmem
    · intro kv hkv
      simp [writeEntry, hkp] at hkv
      rcases hkv with rfl | hmem
      · exact hk
      · exact ih hrest kv hmem

theorem deleteEntry_preserves_safe {t : Tree} {p : Path}
    (ht : allSafe t) : allSafe (deleteEntry t p) := by
  induction t with
  | nil => intro kv hkv; cases hkv
  | cons head rest ih =>
    rcases head with ⟨k, v⟩
    have hk : isSafePath k = true := ht (k, v) (List.mem_cons_self ..)
    have hrest : allSafe rest := fun kv hkv => ht kv (List.mem_cons_of_mem _ hkv)
    by_cases hkp : (k == p) = true
    · simpa [deleteEntry, hkp] using ih hrest
    · intro kv hkv
      simp [deleteEntry, hkp] at hkv
      rcases hkv with rfl | hmem
      · exact hk
      · exact ih hrest kv hmem

/-- Path safety is preserved across arbitrary workspace edit sequences with safe paths. -/
theorem safe_preserved {t : Tree} {es : List Edit}
    (ht : allSafe t) (hes : ∀ e ∈ es, isSafePath e.path = true) :
    allSafe (apply t es) := by
  induction es generalizing t with
  | nil => exact ht
  | cons e rest ih =>
    have he : isSafePath e.path = true := hes e (List.mem_cons_self ..)
    have hstep : allSafe (applyEdit t e) := by
      cases e with
      | write p c => exact writeEntry_preserves_safe ht he
      | delete p => exact deleteEntry_preserves_safe ht
    exact ih hstep (fun e' he' => hes e' (List.mem_cons_of_mem _ he'))

-- Always-on UTF-8 byte cap & stage retry/fallback model (Decision D3).

/-- Join strings with an explicit separator. -/
def joinSep (sep : String) : List String → String
  | [] => ""
  | [x] => x
  | x :: y :: rest => x ++ sep ++ joinSep sep (y :: rest)

/-- Always-on text formed by joining `alwaysOn` files in order with `"\n\n"`. -/
def alwaysOnBody (alwaysOn : List Path) (t : Tree) : String :=
  joinSep "\n\n" (alwaysOn.map (fun p => (lookup t p).getD ""))

/-- Decision D3 UTF-8 byte cap predicate on the joined always-on body. -/
def capOk (alwaysOn : List Path) (cap : Nat) (t : Tree) : Prop :=
  (alwaysOnBody alwaysOn t).utf8ByteSize ≤ cap

/-- Outcome of one proposer transport call inside `_run_stage`. -/
inductive StageAttempt where
  | harvested (edits : List Edit)
  | emptyHarvest
  | transportFail
  deriving DecidableEq, Repr

/-- Final outcome of `_run_stage` after at most 2 stage attempts. -/
structure StageOutcome where
  tree : Tree
  attempt2Base : Option Tree
  fellBack : Bool
  executionFailed : Bool
  deriving DecidableEq, Repr

/-- Pure model of `recursion.py:_run_stage` including fix #33 (retry edits start from
    attempt 1's rejected tree) and fix #110 (transport failure aborts immediately). -/
def runStage (accept : Tree → Bool) (fallback : Tree)
    (a1 a2 : StageAttempt) : StageOutcome :=
  match a1 with
  | .transportFail =>
    { tree := fallback, attempt2Base := none, fellBack := true, executionFailed := true }
  | .emptyHarvest =>
    match a2 with
    | .transportFail =>
      { tree := fallback, attempt2Base := some fallback, fellBack := true, executionFailed := true }
    | .emptyHarvest =>
      { tree := fallback, attempt2Base := some fallback, fellBack := true, executionFailed := false }
    | .harvested es2 =>
      let t2 := apply fallback es2
      if accept t2 then
        { tree := t2, attempt2Base := some fallback, fellBack := false, executionFailed := false }
      else
        { tree := fallback, attempt2Base := some fallback, fellBack := true, executionFailed := false }
  | .harvested es1 =>
    let t1 := apply fallback es1
    if accept t1 then
      { tree := t1, attempt2Base := none, fellBack := false, executionFailed := false }
    else
      match a2 with
      | .transportFail =>
        { tree := fallback, attempt2Base := some t1, fellBack := true, executionFailed := true }
      | .emptyHarvest =>
        { tree := fallback, attempt2Base := some t1, fellBack := true, executionFailed := false }
      | .harvested es2 =>
        let t2 := apply t1 es2
        if accept t2 then
          { tree := t2, attempt2Base := some t1, fellBack := false, executionFailed := false }
        else
          { tree := fallback, attempt2Base := some t1, fellBack := true, executionFailed := false }

/-- Determinism: identical `(accept, fallback, a1, a2)` inputs produce a unique stage result. -/
theorem stage_deterministic (accept : Tree → Bool) (fallback : Tree) (a1 a2 : StageAttempt)
    (out1 out2 : StageOutcome)
    (h1 : out1 = runStage accept fallback a1 a2)
    (h2 : out2 = runStage accept fallback a1 a2) :
    out1 = out2 :=
  h1.trans h2.symm

/-- Fallback identity: whenever `fellBack` is true, the returned tree equals `fallback`. -/
theorem fallback_identity (accept : Tree → Bool) (fallback : Tree) (a1 a2 : StageAttempt)
    (hfb : (runStage accept fallback a1 a2).fellBack = true) :
    (runStage accept fallback a1 a2).tree = fallback := by
  cases a1 with
  | transportFail => rfl
  | emptyHarvest =>
    cases a2 with
    | transportFail => rfl
    | emptyHarvest => rfl
    | harvested es2 =>
      simp only [runStage] at hfb ⊢
      split at hfb
      · cases hfb
      · next hacc => simp [hacc]
  | harvested es1 =>
    simp only [runStage] at hfb ⊢
    split at hfb
    · cases hfb
    · next hacc1 =>
      simp only [hacc1]
      cases a2 with
      | transportFail => rfl
      | emptyHarvest => rfl
      | harvested es2 =>
        simp only at hfb ⊢
        split at hfb
        · cases hfb
        · next hacc2 => simp [hacc2]

/-- Retry carry-over: if attempt 1 produces a rejected harvest `es1`, attempt 2 sees `apply fallback es1`. -/
theorem retry_sees_rejected (accept : Tree → Bool) (fallback : Tree)
    (es1 : List Edit) (a2 : StageAttempt)
    (hrej : accept (apply fallback es1) = false) :
    (runStage accept fallback (.harvested es1) a2).attempt2Base = some (apply fallback es1) := by
  cases a2 with
  | transportFail => simp [runStage, hrej]
  | emptyHarvest => simp [runStage, hrej]
  | harvested es2 =>
    simp [runStage, hrej]
    split <;> rfl

/-- UTF-8 byte-cap preservation across all stage branches (accepted attempt 1, accepted attempt 2,
    validation fallback, or transport failure). -/
theorem cap_preserved (alwaysOn : List Path) (cap : Nat) (accept : Tree → Bool)
    (haccept : ∀ cand, accept cand = true → capOk alwaysOn cap cand)
    (fallback : Tree) (hfbCap : capOk alwaysOn cap fallback)
    (a1 a2 : StageAttempt) :
    capOk alwaysOn cap (runStage accept fallback a1 a2).tree := by
  cases a1 with
  | transportFail => exact hfbCap
  | emptyHarvest =>
    cases a2 with
    | transportFail => exact hfbCap
    | emptyHarvest => exact hfbCap
    | harvested es2 =>
      simp only [runStage]
      split
      · next h2 => exact haccept _ h2
      · exact hfbCap
  | harvested es1 =>
    simp only [runStage]
    split
    · next h1 => exact haccept _ h1
    · cases a2 with
      | transportFail => exact hfbCap
      | emptyHarvest => exact hfbCap
      | harvested es2 =>
        simp only
        split
        · next h2 => exact haccept _ h2
        · exact hfbCap

end Harness2
