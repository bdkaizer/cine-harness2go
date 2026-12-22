// Verified blind-selection pool builder, choice fence parser, and deterministic fallback (selection.py).
module SelectionSpec {
  datatype Option<T> = None | Some(val: T)

  datatype EvidenceKind = EvDeliverable | EvTrajectory

  datatype CandidateInput = CandidateInput(
    lbl: string,
    ok: bool,
    delivered: bool,
    textNonBlank: bool,
    trajNonBlank: bool
  )

  predicate EligibleDeliverable(c: CandidateInput) {
    c.ok && c.delivered && c.textNonBlank
  }

  predicate EligibleTrajectory(c: CandidateInput) {
    c.ok && c.trajNonBlank
  }

  predicate Eligible(c: CandidateInput) {
    EligibleDeliverable(c)
  }

  function CandLabels(cands: seq<CandidateInput>): seq<string>
    ensures |CandLabels(cands)| == |cands|
    ensures forall i :: 0 <= i < |cands| ==> CandLabels(cands)[i] == cands[i].lbl
    decreases |cands|
  {
    if |cands| == 0 then []
    else CandLabels(cands[..|cands| - 1]) + [cands[|cands| - 1].lbl]
  }

  predicate NoDupStrings(xs: seq<string>) {
    forall i, j :: 0 <= i < j < |xs| ==> xs[i] != xs[j]
  }

  // Partition candidates into eligible pool labels and dropped labels (selection.py:_render_pool).
  // When no deliverable candidate survives and `stateDeliverable` is true, falls back to ok
  // candidates with non-blank trajectories (`EvTrajectory`) and removes them from `dropped`.
  method BuildPool(cands: seq<CandidateInput>, stateDeliverable: bool)
    returns (pool: seq<string>, dropped: seq<string>, evidence: EvidenceKind)
    requires NoDupStrings(CandLabels(cands))
    ensures |pool| + |dropped| == |cands|
    ensures forall lbl :: !(lbl in pool && lbl in dropped)
    ensures evidence.EvDeliverable? ==> (
      (forall idx :: 0 <= idx < |cands| ==> (EligibleDeliverable(cands[idx]) <==> cands[idx].lbl in pool))
      && (forall idx :: 0 <= idx < |cands| ==> (!EligibleDeliverable(cands[idx]) <==> cands[idx].lbl in dropped))
    )
    ensures evidence.EvTrajectory? ==> (
      stateDeliverable
      && |pool| > 0
      && (forall idx :: 0 <= idx < |cands| ==> !EligibleDeliverable(cands[idx]))
      && (forall idx :: 0 <= idx < |cands| ==> (EligibleTrajectory(cands[idx]) <==> cands[idx].lbl in pool))
      && (forall idx :: 0 <= idx < |cands| ==> (!EligibleTrajectory(cands[idx]) <==> cands[idx].lbl in dropped))
    )
  {
    pool := [];
    dropped := [];
    evidence := EvDeliverable;
    var i := 0;
    while i < |cands|
      invariant 0 <= i <= |cands|
      invariant |pool| + |dropped| == i
      invariant forall lbl :: lbl in pool ==>
        (exists idx :: 0 <= idx < i && cands[idx].lbl == lbl && EligibleDeliverable(cands[idx]))
      invariant forall lbl :: lbl in dropped ==>
        (exists idx :: 0 <= idx < i && cands[idx].lbl == lbl && !EligibleDeliverable(cands[idx]))
      invariant forall idx :: 0 <= idx < i ==>
        (EligibleDeliverable(cands[idx]) ==> cands[idx].lbl in pool)
      invariant forall idx :: 0 <= idx < i ==>
        (!EligibleDeliverable(cands[idx]) ==> cands[idx].lbl in dropped)
    {
      var c := cands[i];
      assert forall idx :: 0 <= idx < i ==> CandLabels(cands)[idx] != CandLabels(cands)[i];
      if EligibleDeliverable(c) {
        pool := pool + [c.lbl];
      } else {
        dropped := dropped + [c.lbl];
      }
      i := i + 1;
    }

    if |pool| == 0 && |cands| > 0 && stateDeliverable {
      assert forall idx :: 0 <= idx < |cands| ==> !EligibleDeliverable(cands[idx]);
      var tPool: seq<string> := [];
      var tDropped: seq<string> := [];
      var j := 0;
      while j < |cands|
        invariant 0 <= j <= |cands|
        invariant |tPool| + |tDropped| == j
        invariant forall lbl :: lbl in tPool ==>
          (exists idx :: 0 <= idx < j && cands[idx].lbl == lbl && EligibleTrajectory(cands[idx]))
        invariant forall lbl :: lbl in tDropped ==>
          (exists idx :: 0 <= idx < j && cands[idx].lbl == lbl && !EligibleTrajectory(cands[idx]))
        invariant forall idx :: 0 <= idx < j ==>
          (EligibleTrajectory(cands[idx]) ==> cands[idx].lbl in tPool)
        invariant forall idx :: 0 <= idx < j ==>
          (!EligibleTrajectory(cands[idx]) ==> cands[idx].lbl in tDropped)
      {
        var c := cands[j];
        assert forall idx :: 0 <= idx < j ==> CandLabels(cands)[idx] != CandLabels(cands)[j];
        if EligibleTrajectory(c) {
          tPool := tPool + [c.lbl];
        } else {
          tDropped := tDropped + [c.lbl];
        }
        j := j + 1;
      }
      if |tPool| > 0 {
        pool := tPool;
        dropped := tDropped;
        evidence := EvTrajectory;
      }
    }
  }

  // Character classes for ```choice <ID> ``` fence scanner.
  predicate IsWs(c: char) {
    c == ' ' || c == '\t' || c == '\n' || c == '\r'
  }

  predicate IsIdChar(c: char) {
    ('A' <= c <= 'Z') || ('a' <= c <= 'z') || ('0' <= c <= '9') || c == '_' || c == '-'
  }

  function SkipWs(s: string, pos: nat): nat
    requires pos <= |s|
    ensures pos <= SkipWs(s, pos) <= |s|
    decreases |s| - pos
  {
    if pos < |s| && IsWs(s[pos]) then SkipWs(s, pos + 1) else pos
  }

  function ScanIdEnd(s: string, pos: nat): nat
    requires pos <= |s|
    ensures pos <= ScanIdEnd(s, pos) <= |s|
    ensures forall k :: pos <= k < ScanIdEnd(s, pos) ==> IsIdChar(s[k])
    decreases |s| - pos
  {
    if pos < |s| && IsIdChar(s[pos]) then ScanIdEnd(s, pos + 1) else pos
  }

  // Scan reply for the FIRST well-formed ```choice <ID> ``` block (selection.py:_CHOICE).
  function ExtractFirstChoiceId(reply: string, pos: nat): Option<string>
    requires pos <= |reply|
    ensures ExtractFirstChoiceId(reply, pos).Some? ==>
      |ExtractFirstChoiceId(reply, pos).val| > 0
      && (forall k :: 0 <= k < |ExtractFirstChoiceId(reply, pos).val| ==>
            IsIdChar(ExtractFirstChoiceId(reply, pos).val[k]))
    decreases |reply| - pos
  {
    if pos + 9 > |reply| then None
    else if reply[pos .. pos + 9] == "```choice" then
      var idStart := SkipWs(reply, pos + 9);
      var idEnd := ScanIdEnd(reply, idStart);
      var closePos := SkipWs(reply, idEnd);
      if idEnd > idStart && closePos + 3 <= |reply| && reply[closePos .. closePos + 3] == "```" then
        Some(reply[idStart .. idEnd])
      else
        ExtractFirstChoiceId(reply, pos + 1)
    else
      ExtractFirstChoiceId(reply, pos + 1)
  }

  // Parse and dereference anonymous candidate choice against `idMap`.
  // Core verified guarantee: NEVER returns an unmapped candidate ID or out-of-map label!
  method ParseChoice(reply: string, idMap: map<string, string>) returns (res: Option<string>)
    ensures res.Some? ==> (exists anonId :: anonId in idMap && idMap[anonId] == res.val)
    ensures res.Some? ==> res.val in idMap.Values
  {
    var tok := ExtractFirstChoiceId(reply, 0);
    match tok
    case None =>
      res := None;
    case Some(anonId) =>
      if anonId in idMap {
        res := Some(idMap[anonId]);
      } else {
        res := None;
      }
  }

  // Lexicographic string comparison (`a < b`).
  predicate StrLess(a: string, b: string)
    decreases |a| + |b|
  {
    if |b| == 0 then false
    else if |a| == 0 then true
    else if a[0] != b[0] then a[0] < b[0]
    else StrLess(a[1..], b[1..])
  }

  predicate StartsWithBase(s: string) {
    |s| >= 4 && s[..4] == "base"
  }

  method LexMin(xs: seq<string>) returns (best: string)
    requires |xs| > 0
    ensures best in xs
  {
    best := xs[0];
    var i := 1;
    while i < |xs|
      invariant 1 <= i <= |xs|
      invariant best in xs
    {
      if StrLess(xs[i], best) {
        best := xs[i];
      }
      i := i + 1;
    }
  }

  // Deterministic fallback matching selection.py:_fallback:
  // prefers lexicographically first `base*` candidate if present; else if `poolKind == "finals"`,
  // returns lexicographically first in `pool`; otherwise returns `None` (no neutral fallback).
  method Fallback(pool: seq<string>, poolKind: string) returns (chosen: Option<string>)
    requires |pool| > 0
    ensures chosen.Some? ==> chosen.val in pool
    ensures chosen.None? <==> (poolKind != "finals" && (forall b :: b in pool ==> !StartsWithBase(b)))
  {
    var bases: seq<string> := [];
    var i := 0;
    while i < |pool|
      invariant 0 <= i <= |pool|
      invariant forall b :: b in bases ==> (b in pool && StartsWithBase(b))
      invariant |bases| == 0 ==> (forall k :: 0 <= k < i ==> !StartsWithBase(pool[k]))
    {
      if StartsWithBase(pool[i]) {
        bases := bases + [pool[i]];
      }
      i := i + 1;
    }
    if |bases| > 0 {
      var b := LexMin(bases);
      chosen := Some(b);
    } else if poolKind == "finals" {
      var f := LexMin(pool);
      chosen := Some(f);
    } else {
      chosen := None;
    }
  }
}
