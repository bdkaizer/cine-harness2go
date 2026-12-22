// Verified append-only budget ledger and R=4k, P=3k identity kernel (ledger.py).
module LedgerSpec {
  datatype EntryKind = RolloutKind | SessionKind

  datatype Entry = Entry(kind: EntryKind, lbl: string, attempts: nat)

  function ExpectedRollouts(k: nat): nat {
    4 * k
  }

  function ExpectedSessions(k: nat): nat {
    3 * k
  }

  function FilterLabels(entries: seq<Entry>, target: EntryKind): seq<string>
    decreases |entries|
  {
    if |entries| == 0 then []
    else
      var rest := FilterLabels(entries[..|entries| - 1], target);
      if entries[|entries| - 1].kind == target then
        rest + [entries[|entries| - 1].lbl]
      else
        rest
  }

  predicate NoDupStrings(xs: seq<string>) {
    forall i, j :: 0 <= i < j < |xs| ==> xs[i] != xs[j]
  }

  function CheckNoDup(xs: seq<string>): bool
    ensures CheckNoDup(xs) <==> NoDupStrings(xs)
  {
    CheckNoDupFrom(xs, 0)
  }

  function CheckNoDupFrom(xs: seq<string>, i: nat): bool
    requires i <= |xs|
    ensures CheckNoDupFrom(xs, i) <==> (forall a, b :: i <= a < b < |xs| ==> xs[a] != xs[b])
    decreases |xs| - i
  {
    if i == |xs| then true
    else !ContainsFrom(xs, xs[i], i + 1) && CheckNoDupFrom(xs, i + 1)
  }

  function ContainsFrom(xs: seq<string>, needle: string, j: nat): bool
    requires j <= |xs|
    ensures ContainsFrom(xs, needle, j) <==> (exists b :: j <= b < |xs| && xs[b] == needle)
    decreases |xs| - j
  {
    if j == |xs| then false
    else (xs[j] == needle) || ContainsFrom(xs, needle, j + 1)
  }

  function SumSessionAttempts(entries: seq<Entry>): nat
    decreases |entries|
  {
    if |entries| == 0 then 0
    else
      var prev := SumSessionAttempts(entries[..|entries| - 1]);
      var last := entries[|entries| - 1];
      if last.kind == SessionKind then prev + last.attempts else prev
  }

  predicate ValidIdentity(entries: seq<Entry>, k: nat) {
    var r := FilterLabels(entries, RolloutKind);
    var s := FilterLabels(entries, SessionKind);
    NoDupStrings(r)
      && NoDupStrings(s)
      && |r| == ExpectedRollouts(k)
      && |s| == ExpectedSessions(k)
  }

  class Ledger {
    const mode: string
    const taskId: string
    const k: nat
    var entries: seq<Entry>

    constructor (mode: string, taskId: string, k: nat)
      requires k >= 1
      ensures this.mode == mode && this.taskId == taskId && this.k == k
      ensures this.entries == []
    {
      this.mode := mode;
      this.taskId := taskId;
      this.k := k;
      this.entries := [];
    }

    method Rollout(lbl: string)
      modifies this
      ensures entries == old(entries) + [Entry(RolloutKind, lbl, 1)]
      ensures FilterLabels(entries, RolloutKind) == FilterLabels(old(entries), RolloutKind) + [lbl]
      ensures FilterLabels(entries, SessionKind) == FilterLabels(old(entries), SessionKind)
    {
      entries := entries + [Entry(RolloutKind, lbl, 1)];
      assert entries[..|entries| - 1] == old(entries);
    }

    // `attempts` records non-cached transport calls (spent_calls in recursion.py:205,210),
    // which is 0 for cached sessions or evidence-build failures and >= 1 otherwise.
    method Session(lbl: string, attempts: nat)
      modifies this
      ensures entries == old(entries) + [Entry(SessionKind, lbl, attempts)]
      ensures FilterLabels(entries, SessionKind) == FilterLabels(old(entries), SessionKind) + [lbl]
      ensures FilterLabels(entries, RolloutKind) == FilterLabels(old(entries), RolloutKind)
    {
      entries := entries + [Entry(SessionKind, lbl, attempts)];
      assert entries[..|entries| - 1] == old(entries);
    }

    method AssertIdentity() returns (ok: bool)
      ensures ok <==> ValidIdentity(entries, k)
    {
      var r := FilterLabels(entries, RolloutKind);
      var s := FilterLabels(entries, SessionKind);
      var rNoDup := CheckNoDup(r);
      var sNoDup := CheckNoDup(s);
      ok := rNoDup && sNoDup && (|r| == 4 * k) && (|s| == 3 * k);
    }
  }
}
