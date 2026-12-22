// Verified path normalization and escape-rejection kernel (tree.py:normalize_rel).
module PathNorm {
  datatype NormResult = NormOk(val: string) | NormErr(msg: string)

  predicate IsWs(c: char) {
    c == ' ' || c == '\t' || c == '\n' || c == '\r'
  }

  predicate NoOuterWs(s: string) {
    |s| == 0 || (!IsWs(s[0]) && !IsWs(s[|s| - 1]))
  }

  predicate NoBackslash(s: string) {
    forall i :: 0 <= i < |s| ==> s[i] != '\\'
  }

  predicate NoLeadingOrTrailingSlash(s: string) {
    |s| == 0 || (s[0] != '/' && s[|s| - 1] != '/')
  }

  predicate StartsWithDotSlash(s: string) {
    |s| >= 2 && s[..2] == "./"
  }

  function TrimLeftWs(s: string): string
    ensures NoOuterWs(s) ==> TrimLeftWs(s) == s
    ensures NoBackslash(s) ==> NoBackslash(TrimLeftWs(s))
    ensures |TrimLeftWs(s)| <= |s|
    ensures TrimLeftWs(s) != s ==> |TrimLeftWs(s)| < |s|
    ensures |TrimLeftWs(s)| == 0 || !IsWs(TrimLeftWs(s)[0])
    decreases |s|
  {
    if |s| > 0 && IsWs(s[0]) then TrimLeftWs(s[1..]) else s
  }

  function TrimRightWs(s: string): string
    ensures NoOuterWs(s) ==> TrimRightWs(s) == s
    ensures NoBackslash(s) ==> NoBackslash(TrimRightWs(s))
    ensures |TrimRightWs(s)| <= |s|
    ensures TrimRightWs(s) != s ==> |TrimRightWs(s)| < |s|
    ensures |TrimRightWs(s)| == 0 || !IsWs(TrimRightWs(s)[|TrimRightWs(s)| - 1])
    ensures (|s| == 0 || !IsWs(s[0])) ==> (|TrimRightWs(s)| == 0 || !IsWs(TrimRightWs(s)[0]))
    decreases |s|
  {
    if |s| > 0 && IsWs(s[|s| - 1]) then TrimRightWs(s[..|s| - 1]) else s
  }

  function TrimWs(s: string): string
    ensures NoOuterWs(TrimWs(s))
    ensures NoOuterWs(s) ==> TrimWs(s) == s
    ensures NoBackslash(s) ==> NoBackslash(TrimWs(s))
    ensures |TrimWs(s)| <= |s|
    ensures TrimWs(s) != s ==> |TrimWs(s)| < |s|
  {
    TrimRightWs(TrimLeftWs(s))
  }

  function BackslashToSlash(s: string): string
    ensures |BackslashToSlash(s)| == |s|
    ensures forall i :: 0 <= i < |s| ==>
      BackslashToSlash(s)[i] == (if s[i] == '\\' then '/' else s[i])
    ensures NoBackslash(BackslashToSlash(s))
    ensures NoBackslash(s) ==> BackslashToSlash(s) == s
    decreases |s|
  {
    if |s| == 0 then ""
    else
      var head := if s[0] == '\\' then '/' else s[0];
      [head] + BackslashToSlash(s[1..])
  }

  predicate DotDotAt(s: string, i: int) {
    0 <= i && i + 2 <= |s|
      && s[i] == '.' && s[i + 1] == '.'
      && (i == 0 || s[i - 1] == '/')
      && (i + 2 == |s| || s[i + 2] == '/')
  }

  // True iff `".."` is one of the `/`-delimited path segments of `s`.
  predicate HasDotDotSegment(s: string) {
    exists i {:trigger DotDotAt(s, i)} :: 0 <= i <= |s| && DotDotAt(s, i)
  }

  function HasDotDotCheck(s: string, i: nat): bool
    requires i <= |s|
    ensures HasDotDotCheck(s, i) <==>
      (exists k {:trigger DotDotAt(s, k)} :: i <= k <= |s| && DotDotAt(s, k))
    decreases |s| - i
  {
    if i + 2 > |s| then false
    else DotDotAt(s, i) || HasDotDotCheck(s, i + 1)
  }

  lemma LemmaDropDotSlashNoDotDot(s: string)
    requires |s| >= 2 && s[..2] == "./"
    ensures HasDotDotSegment(s[2..]) ==> HasDotDotSegment(s)
  {
    var t := s[2..];
    if HasDotDotSegment(t) {
      var k :| 0 <= k <= |t| && DotDotAt(t, k);
      var j := k + 2;
      assert DotDotAt(s, j);
    }
  }

  lemma LemmaDropLeftSlashNoDotDot(s: string)
    requires |s| > 0 && s[0] == '/'
    ensures HasDotDotSegment(s[1..]) ==> HasDotDotSegment(s)
  {
    var t := s[1..];
    if HasDotDotSegment(t) {
      var k :| 0 <= k <= |t| && DotDotAt(t, k);
      var j := k + 1;
      assert DotDotAt(s, j);
    }
  }

  lemma LemmaDropRightSlashNoDotDot(s: string)
    requires |s| > 0 && s[|s| - 1] == '/'
    ensures HasDotDotSegment(s[..|s| - 1]) ==> HasDotDotSegment(s)
  {
    var t := s[..|s| - 1];
    if HasDotDotSegment(t) {
      var k :| 0 <= k <= |t| && DotDotAt(t, k);
      assert DotDotAt(s, k);
    }
  }

  function StripLeadingDotSlash(s: string): string
    ensures !StartsWithDotSlash(StripLeadingDotSlash(s))
    ensures NoBackslash(s) ==> NoBackslash(StripLeadingDotSlash(s))
    ensures !HasDotDotSegment(s) ==> !HasDotDotSegment(StripLeadingDotSlash(s))
    ensures !StartsWithDotSlash(s) ==> StripLeadingDotSlash(s) == s
    ensures |StripLeadingDotSlash(s)| <= |s|
    ensures StripLeadingDotSlash(s) != s ==> |StripLeadingDotSlash(s)| < |s|
    decreases |s|
  {
    if |s| >= 2 && s[..2] == "./" then
      LemmaDropDotSlashNoDotDot(s);
      StripLeadingDotSlash(s[2..])
    else s
  }

  function TrimLeftSlash(s: string): string
    ensures |TrimLeftSlash(s)| == 0 || TrimLeftSlash(s)[0] != '/'
    ensures NoBackslash(s) ==> NoBackslash(TrimLeftSlash(s))
    ensures !HasDotDotSegment(s) ==> !HasDotDotSegment(TrimLeftSlash(s))
    ensures (|s| == 0 || s[0] != '/') ==> TrimLeftSlash(s) == s
    ensures |TrimLeftSlash(s)| <= |s|
    ensures TrimLeftSlash(s) != s ==> |TrimLeftSlash(s)| < |s|
    decreases |s|
  {
    if |s| > 0 && s[0] == '/' then
      LemmaDropLeftSlashNoDotDot(s);
      TrimLeftSlash(s[1..])
    else s
  }

  function TrimRightSlash(s: string): string
    ensures |TrimRightSlash(s)| == 0 || TrimRightSlash(s)[|TrimRightSlash(s)| - 1] != '/'
    ensures (|s| == 0 || s[0] != '/') ==> (|TrimRightSlash(s)| == 0 || TrimRightSlash(s)[0] != '/')
    ensures NoBackslash(s) ==> NoBackslash(TrimRightSlash(s))
    ensures !HasDotDotSegment(s) ==> !HasDotDotSegment(TrimRightSlash(s))
    ensures (|s| == 0 || s[|s| - 1] != '/') ==> TrimRightSlash(s) == s
    ensures |TrimRightSlash(s)| <= |s|
    ensures TrimRightSlash(s) != s ==> |TrimRightSlash(s)| < |s|
    decreases |s|
  {
    if |s| > 0 && s[|s| - 1] == '/' then
      LemmaDropRightSlashNoDotDot(s);
      TrimRightSlash(s[..|s| - 1])
    else s
  }

  function TrimSlashes(s: string): string
    ensures NoLeadingOrTrailingSlash(TrimSlashes(s))
    ensures NoBackslash(s) ==> NoBackslash(TrimSlashes(s))
    ensures !HasDotDotSegment(s) ==> !HasDotDotSegment(TrimSlashes(s))
    ensures NoLeadingOrTrailingSlash(s) ==> TrimSlashes(s) == s
    ensures |TrimSlashes(s)| <= |s|
    ensures TrimSlashes(s) != s ==> |TrimSlashes(s)| < |s|
  {
    TrimRightSlash(TrimLeftSlash(s))
  }

  function PreClean(raw: string): string
    ensures NoBackslash(PreClean(raw))
  {
    BackslashToSlash(TrimWs(raw))
  }

  // Fixpoint normalization loop over a backslash-free path: repeats TrimWs, escape check,
  // StripLeadingDotSlash, and TrimSlashes until unchanged so inputs like `"./ /etc/passwd"`
  // are rejected on the first call and every NormOk result is unconditionally idempotent.
  function NormalizeRelLoop(r: string): NormResult
    requires NoBackslash(r)
    ensures NormalizeRelLoop(r).NormOk? ==>
      NoBackslash(NormalizeRelLoop(r).val)
      && NoOuterWs(NormalizeRelLoop(r).val)
      && !StartsWithDotSlash(NormalizeRelLoop(r).val)
      && NoLeadingOrTrailingSlash(NormalizeRelLoop(r).val)
      && !HasDotDotSegment(NormalizeRelLoop(r).val)
    decreases |r|
  {
    var r0 := TrimWs(r);
    if (|r0| > 0 && r0[0] == '/') || HasDotDotCheck(r0, 0) then
      NormErr("path escapes the harness: " + r)
    else
      var r1 := StripLeadingDotSlash(r0);
      var r2 := TrimSlashes(r1);
      if r2 == r then
        NormOk(r2)
      else
        NormalizeRelLoop(r2)
  }

  function NormalizeRelPure(raw: string): NormResult
    ensures NormalizeRelPure(raw).NormOk? ==>
      NoBackslash(NormalizeRelPure(raw).val)
      && NoOuterWs(NormalizeRelPure(raw).val)
      && !StartsWithDotSlash(NormalizeRelPure(raw).val)
      && NoLeadingOrTrailingSlash(NormalizeRelPure(raw).val)
      && !HasDotDotSegment(NormalizeRelPure(raw).val)
  {
    NormalizeRelLoop(BackslashToSlash(raw))
  }

  method NormalizeRel(raw: string) returns (res: NormResult)
    ensures res == NormalizeRelPure(raw)
    ensures res.NormOk? ==>
      NoBackslash(res.val)
      && NoOuterWs(res.val)
      && !StartsWithDotSlash(res.val)
      && NoLeadingOrTrailingSlash(res.val)
      && !HasDotDotSegment(res.val)
  {
    res := NormalizeRelPure(raw);
  }

  // Unconditional idempotence: every accepted output normalizes to itself.
  lemma NormalizeRelIdempotent(raw: string)
    ensures var res := NormalizeRelPure(raw);
      res.NormOk? ==> NormalizeRelPure(res.val) == NormOk(res.val)
  {
    var res := NormalizeRelPure(raw);
    if res.NormOk? {
      var v := res.val;
      assert BackslashToSlash(v) == v;
      assert TrimWs(v) == v;
      assert !(|v| > 0 && v[0] == '/');
      assert !HasDotDotSegment(v);
      assert !HasDotDotCheck(v, 0);
      assert StripLeadingDotSlash(v) == v;
      assert TrimSlashes(v) == v;
    }
  }
}
