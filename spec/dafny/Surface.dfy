// Verified editable-surface path whitelist and static tree validator (AGY_SURFACE).
// Enforces Decision D3 UTF-8 byte cap (`seq<bv8>`), skill frontmatter & always-on triggers,
// subagent frontmatter & reserved built-in protection, Go/shell script syntax, and script reference resolution.
include "PathNorm.dfy"

module SurfaceSpecMod {
  import PathNorm

  datatype SurfaceConfig = SurfaceConfig(
    name: string,
    alwaysOn: seq<string>,
    alwaysOnMaxBytes: nat,
    skillDir: string,
    skillNameMustMatch: bool,
    subagentDir: string,
    subagentFlatMd: bool,       // true on agy (`agents/<n>.md`)
    subagentRequiresMode: bool, // true on agy (`subagent: true` & `mainAgent: false`)
    subagentRequiresTools: bool,
    reservedSubagents: set<string>,
    hooksFile: string,          // "hooks.json" on agy
    pluginDir: string,          // "" on agy
    compileSkillScripts: bool,  // true on agy: validate `.go` and `.sh` skill scripts
    rejectEmptyAlwaysOn: bool
  )

  // Concrete AGY_SURFACE specification (D3 22,000-byte editable cap under agy's 24,000-byte rule limit).
  function AgySurface(): SurfaceConfig {
    SurfaceConfig(
      "agy",
      ["system.md", "guardrails.md", "memory.md", "tool_guidance.md"],
      22000,
      "skills",
      true,
      "agents",
      true,
      true,
      true,
      {"self", "research", "browser", "image-generator", "firestore-rules-author"},
      "hooks.json",
      "",
      true,
      false
    )
  }

  // Character-class helpers for `_NAME = [a-z0-9][a-z0-9_-]*` and snake_case `[a-z0-9_]+`.
  predicate IsLowerAlnum(c: char) {
    ('a' <= c <= 'z') || ('0' <= c <= '9')
  }

  predicate IsKebabChar(c: char) {
    IsLowerAlnum(c) || c == '_' || c == '-'
  }

  predicate IsSnakeChar(c: char) {
    IsLowerAlnum(c) || c == '_'
  }

  predicate IsAssetChar(c: char) {
    IsKebabChar(c) || ('A' <= c <= 'Z') || c == '.'
  }

  function CheckAllKebab(s: string, i: nat): bool
    requires i <= |s|
    ensures CheckAllKebab(s, i) <==> (forall k :: i <= k < |s| ==> IsKebabChar(s[k]))
    decreases |s| - i
  {
    if i == |s| then true
    else IsKebabChar(s[i]) && CheckAllKebab(s, i + 1)
  }

  function ValidKebabName(s: string): bool
    ensures ValidKebabName(s) <==> (|s| > 0 && IsLowerAlnum(s[0]) && (forall k :: 0 <= k < |s| ==> IsKebabChar(s[k])))
  {
    |s| > 0 && IsLowerAlnum(s[0]) && CheckAllKebab(s, 0)
  }

  function CheckAllSnake(s: string, i: nat): bool
    requires i <= |s|
    ensures CheckAllSnake(s, i) <==> (forall k :: i <= k < |s| ==> IsSnakeChar(s[k]))
    decreases |s| - i
  {
    if i == |s| then true
    else IsSnakeChar(s[i]) && CheckAllSnake(s, i + 1)
  }

  function ValidSnakeName(s: string): bool
    ensures ValidSnakeName(s) <==> (|s| > 0 && (forall k :: 0 <= k < |s| ==> IsSnakeChar(s[k])))
  {
    |s| > 0 && CheckAllSnake(s, 0)
  }

  function CheckAllAsset(s: string, i: nat): bool
    requires i <= |s|
    ensures CheckAllAsset(s, i) <==> (forall k :: i <= k < |s| ==> IsAssetChar(s[k]))
    decreases |s| - i
  {
    if i == |s| then true
    else IsAssetChar(s[i]) && CheckAllAsset(s, i + 1)
  }

  function ValidAssetName(s: string): bool {
    |s| > 0 && CheckAllAsset(s, 0)
  }

  predicate HasPrefix(s: string, pfx: string) {
    |s| >= |pfx| && s[..|pfx|] == pfx
  }

  predicate HasSuffix(s: string, sfx: string) {
    |s| >= |sfx| && s[|s| - |sfx|..] == sfx
  }

  // Match `{skillDir}/<name>/SKILL.md` and return `<name>` (or `""` if not a skill file).
  function MatchSkillMd(surf: SurfaceConfig, rel: string): string {
    var pfx := surf.skillDir + "/";
    var sfx := "/SKILL.md";
    if |rel| > |pfx| + |sfx| && HasPrefix(rel, pfx) && HasSuffix(rel, sfx) then
      var mid := rel[|pfx| .. |rel| - |sfx|];
      if ValidKebabName(mid) then mid else ""
    else ""
  }

  // Match `{skillDir}/<name>/scripts/<asset>` only (used for script compilation & script_ref `have`).
  function IsSkillScriptFile(surf: SurfaceConfig, rel: string): bool {
    var pfx := surf.skillDir + "/";
    if !HasPrefix(rel, pfx) then false
    else
      var rest := rel[|pfx|..];
      var slash := PathNormFindSlash(rest, 0);
      if slash <= 0 then false
      else
        var skillName := rest[..slash];
        var tail := rest[slash + 1..];
        ValidKebabName(skillName) && HasPrefix(tail, "scripts/") && ValidAssetName(tail[8..])
  }

  // Match `{skillDir}/<name>/scripts/<asset>` (or agy skill subdirs `references|resources|examples`).
  function IsSkillAuxFile(surf: SurfaceConfig, rel: string): bool {
    var pfx := surf.skillDir + "/";
    if !HasPrefix(rel, pfx) then false
    else
      var rest := rel[|pfx|..];
      var slash := PathNormFindSlash(rest, 0);
      if slash <= 0 then false
      else
        var skillName := rest[..slash];
        var tail := rest[slash + 1..];
        ValidKebabName(skillName) && (
          (HasPrefix(tail, "scripts/") && ValidAssetName(tail[8..])) ||
          (surf.name == "agy" && HasPrefix(tail, "references/") && ValidAssetName(tail[11..])) ||
          (surf.name == "agy" && HasPrefix(tail, "resources/") && ValidAssetName(tail[10..])) ||
          (surf.name == "agy" && HasPrefix(tail, "examples/") && ValidAssetName(tail[9..]))
        )
  }

  function PathNormFindSlash(s: string, i: nat): int
    requires i <= |s|
    ensures PathNormFindSlash(s, i) == -1 || (i <= PathNormFindSlash(s, i) < |s|)
    decreases |s| - i
  {
    if i == |s| then -1
    else if s[i] == '/' then i
    else PathNormFindSlash(s, i + 1)
  }

  // Match subagent file and return `<name>` (or `""` if not a subagent file).
  function MatchSubagent(surf: SurfaceConfig, rel: string): string {
    var pfx := surf.subagentDir + "/";
    var sfx := if surf.subagentFlatMd then ".md" else "/AGENT.md";
    if |rel| > |pfx| + |sfx| && HasPrefix(rel, pfx) && HasSuffix(rel, sfx) then
      var mid := rel[|pfx| .. |rel| - |sfx|];
      // Reject README.md stub in `agents/README.md` (`README` has uppercase, so ValidKebabName rejects it automatically!).
      if ValidKebabName(mid) then mid else ""
    else ""
  }

  function IsTopScript(rel: string): bool {
    var pfx := "scripts/";
    HasPrefix(rel, pfx) && (
      (|rel| > |pfx| + 3 && HasSuffix(rel, ".go") && ValidSnakeName(rel[|pfx| .. |rel| - 3])) ||
      (|rel| > |pfx| + 3 && HasSuffix(rel, ".sh") && ValidSnakeName(rel[|pfx| .. |rel| - 3]))
    )
  }

  function IsPluginFile(surf: SurfaceConfig, rel: string): bool {
    if |surf.pluginDir| == 0 then false
    else
      var pfx := surf.pluginDir + "/";
      var sfx := ".ts";
      |rel| > |pfx| + |sfx|
        && HasPrefix(rel, pfx)
        && HasSuffix(rel, sfx)
        && ValidKebabName(rel[|pfx| .. |rel| - |sfx|])
  }

  function IsAllowedNormalized(surf: SurfaceConfig, rel: string): bool {
    (rel in surf.alwaysOn)
      || (|surf.hooksFile| > 0 && rel == surf.hooksFile)
      || (|MatchSkillMd(surf, rel)| > 0)
      || IsSkillAuxFile(surf, rel)
      || (|MatchSubagent(surf, rel)| > 0)
      || IsTopScript(rel)
      || IsPluginFile(surf, rel)
  }

  // Total predicate matching tree.py:is_allowed (never fails; rejects escapes first).
  function IsAllowed(surf: SurfaceConfig, rawPath: string): bool
    ensures IsAllowed(surf, rawPath) ==>
      PathNorm.NormalizeRelPure(rawPath).NormOk?
      && IsAllowedNormalized(surf, PathNorm.NormalizeRelPure(rawPath).val)
  {
    var norm := PathNorm.NormalizeRelPure(rawPath);
    match norm
    case NormErr(_) => false
    case NormOk(rel) => IsAllowedNormalized(surf, rel)
  }

  // File record supplied to static tree validator.
  datatype TreeFile = TreeFile(
    rel: string,
    text: string,
    utf8Bytes: seq<bv8>,
    fmHasDesc: bool,
    fmName: string,
    fmSubagentOk: bool,     // `subagent: true` & `mainAgent: false` on agy, or `mode: subagent` on oc
    fmToolsOk: bool,
    scriptSyntaxOk: bool,
    scriptRefs: seq<string>
  )

  datatype ValidateOpts = ValidateOpts(
    allowSubagents: bool,
    reservedScripts: set<string>
  )

  function LookupText(files: seq<TreeFile>, targetRel: string): string
    decreases |files|
  {
    if |files| == 0 then ""
    else if files[0].rel == targetRel then files[0].text
    else LookupText(files[1..], targetRel)
  }

  function LookupBytes(files: seq<TreeFile>, targetRel: string): seq<bv8>
    decreases |files|
  {
    if |files| == 0 then []
    else if files[0].rel == targetRel then files[0].utf8Bytes
    else LookupBytes(files[1..], targetRel)
  }

  // UTF-8 `\n\n` separator (two `0x0A` bytes).
  function SepBytes(): seq<bv8> {
    [0x0A as bv8, 0x0A as bv8]
  }

  function JoinedAlwaysOnBytes(surf: SurfaceConfig, files: seq<TreeFile>): seq<bv8> {
    JoinAlwaysOnBytesSeq(surf.alwaysOn, files)
  }

  function JoinAlwaysOnBytesSeq(paths: seq<string>, files: seq<TreeFile>): seq<bv8>
    decreases |paths|
  {
    if |paths| == 0 then []
    else if |paths| == 1 then LookupBytes(files, paths[0])
    else LookupBytes(files, paths[0]) + SepBytes() + JoinAlwaysOnBytesSeq(paths[1..], files)
  }

  function JoinedAlwaysOnText(surf: SurfaceConfig, files: seq<TreeFile>): string {
    JoinAlwaysOnTextSeq(surf.alwaysOn, files)
  }

  function JoinAlwaysOnTextSeq(paths: seq<string>, files: seq<TreeFile>): string
    decreases |paths|
  {
    if |paths| == 0 then ""
    else if |paths| == 1 then LookupText(files, paths[0])
    else LookupText(files, paths[0]) + "\n\n" + JoinAlwaysOnTextSeq(paths[1..], files)
  }

  predicate SubstringAt(hay: string, needle: string, pos: int) {
    0 <= pos && pos + |needle| <= |hay| && hay[pos .. pos + |needle|] == needle
  }

  predicate ContainsSubstring(hay: string, needle: string) {
    exists pos {:trigger SubstringAt(hay, needle, pos)} :: 0 <= pos <= |hay| && SubstringAt(hay, needle, pos)
  }

  function CheckSubstringFrom(hay: string, needle: string, pos: nat): bool
    requires pos <= |hay|
    ensures CheckSubstringFrom(hay, needle, pos) <==>
      (exists k {:trigger SubstringAt(hay, needle, k)} :: pos <= k <= |hay| && SubstringAt(hay, needle, k))
    decreases |hay| - pos
  {
    if pos + |needle| > |hay| then false
    else SubstringAt(hay, needle, pos) || (pos < |hay| && CheckSubstringFrom(hay, needle, pos + 1))
  }

  function HasSubstring(hay: string, needle: string): bool
    ensures HasSubstring(hay, needle) <==> ContainsSubstring(hay, needle)
  {
    CheckSubstringFrom(hay, needle, 0)
  }

  function Basename(p: string): string {
    LastSegmentFrom(p, 0, 0)
  }

  function LastSegmentFrom(p: string, start: nat, i: nat): string
    requires start <= i <= |p|
    decreases |p| - i
  {
    if i == |p| then p[start..]
    else if p[i] == '/' then LastSegmentFrom(p, i + 1, i + 1)
    else LastSegmentFrom(p, start, i + 1)
  }

  predicate NoDupFileRels(files: seq<TreeFile>) {
    forall i, j :: 0 <= i < j < |files| ==> files[i].rel != files[j].rel
  }

  predicate IsWsByte(b: bv8) {
    b == 0x20 || b == 0x09 || b == 0x0A || b == 0x0D
  }

  predicate HasNonWsContent(bs: seq<bv8>) {
    exists k :: 0 <= k < |bs| && !IsWsByte(bs[k])
  }

  function CheckHasNonWsBytes(bs: seq<bv8>, i: nat): bool
    requires i <= |bs|
    ensures CheckHasNonWsBytes(bs, i) <==> (exists k :: i <= k < |bs| && !IsWsByte(bs[k]))
    decreases |bs| - i
  {
    if i == |bs| then false
    else !IsWsByte(bs[i]) || CheckHasNonWsBytes(bs, i + 1)
  }

  function MustCheckScript(surf: SurfaceConfig, rel: string): bool {
    IsTopScript(rel) || (surf.compileSkillScripts && IsSkillScriptFile(surf, rel) && (HasSuffix(rel, ".go") || HasSuffix(rel, ".sh")))
  }

  function CollectScriptPaths(surf: SurfaceConfig, files: seq<TreeFile>): set<string>
    ensures forall r :: r in CollectScriptPaths(surf, files) <==>
      (exists idx :: 0 <= idx < |files| && files[idx].rel == r && (IsTopScript(r) || IsSkillScriptFile(surf, r)))
    decreases |files|
  {
    if |files| == 0 then {}
    else
      var rest := CollectScriptPaths(surf, files[..|files| - 1]);
      var last := files[|files| - 1];
      if IsTopScript(last.rel) || IsSkillScriptFile(surf, last.rel) then rest + {last.rel} else rest
  }

  predicate ValidSkillEntry(surf: SurfaceConfig, f: TreeFile, bodyText: string) {
    var sname := MatchSkillMd(surf, f.rel);
    |sname| > 0 ==> (
      f.fmHasDesc
      && (surf.skillNameMustMatch ==> f.fmName == sname)
      && (|f.fmName| > 0 ==> f.fmName == sname)
      && ContainsSubstring(bodyText, sname)
    )
  }

  predicate ValidSubagentEntry(surf: SurfaceConfig, opts: ValidateOpts, f: TreeFile) {
    var aname := MatchSubagent(surf, f.rel);
    |aname| > 0 ==> (
      opts.allowSubagents
      && !(aname in surf.reservedSubagents)
      && f.fmHasDesc
      && (surf.subagentRequiresMode ==> f.fmSubagentOk)
      && (surf.subagentFlatMd ==> f.fmName == aname)
      && (surf.subagentRequiresTools ==> f.fmToolsOk)
    )
  }

  predicate ValidRefsEntry(surf: SurfaceConfig, opts: ValidateOpts, f: TreeFile, haveScripts: set<string>) {
    ((f.rel in surf.alwaysOn) || |MatchSkillMd(surf, f.rel)| > 0) ==>
      (forall j :: 0 <= j < |f.scriptRefs| ==>
        (Basename(f.scriptRefs[j]) in opts.reservedScripts) || (f.scriptRefs[j] in haveScripts))
  }

  // Static tree validator collecting all violations; an empty error list guarantees every
  // surface, byte-cap, skill, subagent, Python-compile, and script-reference invariant holds.
  method ValidateTree(surf: SurfaceConfig, files: seq<TreeFile>, opts: ValidateOpts)
    returns (errs: seq<string>)
    requires NoDupFileRels(files)
    ensures |errs| == 0 ==> |JoinedAlwaysOnBytes(surf, files)| <= surf.alwaysOnMaxBytes
    ensures |errs| == 0 && surf.rejectEmptyAlwaysOn ==> HasNonWsContent(JoinedAlwaysOnBytes(surf, files))
    ensures |errs| == 0 ==> (forall i :: 0 <= i < |files| ==> IsAllowedNormalized(surf, files[i].rel))
    ensures |errs| == 0 ==> (forall i :: 0 <= i < |files| ==> ValidSkillEntry(surf, files[i], JoinedAlwaysOnText(surf, files)))
    ensures |errs| == 0 ==> (forall i :: 0 <= i < |files| ==> ValidSubagentEntry(surf, opts, files[i]))
    ensures |errs| == 0 ==> (forall i :: 0 <= i < |files| && MustCheckScript(surf, files[i].rel) ==> files[i].scriptSyntaxOk)
    ensures |errs| == 0 ==> (forall i :: 0 <= i < |files| ==> ValidRefsEntry(surf, opts, files[i], CollectScriptPaths(surf, files)))
  {
    errs := [];
    var bodyBytes := JoinedAlwaysOnBytes(surf, files);
    var bodyText := JoinedAlwaysOnText(surf, files);
    var haveScripts := CollectScriptPaths(surf, files);

    if |bodyBytes| > surf.alwaysOnMaxBytes {
      errs := errs + ["always-on content exceeds UTF-8 byte cap"];
    }
    if surf.rejectEmptyAlwaysOn && !CheckHasNonWsBytes(bodyBytes, 0) {
      errs := errs + ["always-on content must not be empty"];
    }

    var i := 0;
    while i < |files|
      invariant 0 <= i <= |files|
      invariant |errs| == 0 ==> |bodyBytes| <= surf.alwaysOnMaxBytes
      invariant |errs| == 0 && surf.rejectEmptyAlwaysOn ==> HasNonWsContent(bodyBytes)
      invariant |errs| == 0 ==> (forall k :: 0 <= k < i ==> IsAllowedNormalized(surf, files[k].rel))
      invariant |errs| == 0 ==> (forall k :: 0 <= k < i ==> ValidSkillEntry(surf, files[k], bodyText))
      invariant |errs| == 0 ==> (forall k :: 0 <= k < i ==> ValidSubagentEntry(surf, opts, files[k]))
      invariant |errs| == 0 ==> (forall k :: 0 <= k < i && MustCheckScript(surf, files[k].rel) ==> files[k].scriptSyntaxOk)
      invariant |errs| == 0 ==> (forall k :: 0 <= k < i ==> ValidRefsEntry(surf, opts, files[k], haveScripts))
    {
      var f := files[i];
      if !IsAllowedNormalized(surf, f.rel) {
        errs := errs + ["off-surface path: " + f.rel];
      }

      var sname := MatchSkillMd(surf, f.rel);
      if |sname| > 0 {
        if !f.fmHasDesc {
          errs := errs + ["skill missing description: " + f.rel];
        }
        if surf.skillNameMustMatch && f.fmName != sname {
          errs := errs + ["skill frontmatter name mismatch: " + f.rel];
        } else if |f.fmName| > 0 && f.fmName != sname {
          errs := errs + ["skill frontmatter name overrides directory: " + f.rel];
        }
        if !HasSubstring(bodyText, sname) {
          errs := errs + ["untriggered skill: " + sname];
        }
      }

      var aname := MatchSubagent(surf, f.rel);
      if |aname| > 0 {
        if !opts.allowSubagents {
          errs := errs + ["subagents disabled on this benchmark"];
        }
        if aname in surf.reservedSubagents {
          errs := errs + ["subagent collides with reserved built-in: " + aname];
        }
        if !f.fmHasDesc || (surf.subagentRequiresMode && !f.fmSubagentOk) {
          errs := errs + ["subagent missing required frontmatter: " + f.rel];
        }
        if surf.subagentFlatMd && f.fmName != aname {
          errs := errs + ["subagent name must match file stem: " + f.rel];
        }
        if surf.subagentRequiresTools && !f.fmToolsOk {
          errs := errs + ["subagent requires explicit valid tools list: " + f.rel];
        }
      }

      if MustCheckScript(surf, f.rel) && !f.scriptSyntaxOk {
        errs := errs + ["script syntax/compile error: " + f.rel];
      }

      if (f.rel in surf.alwaysOn) || |sname| > 0 {
        ghost var preErrLen := |errs|;
        var j := 0;
        while j < |f.scriptRefs|
          invariant 0 <= j <= |f.scriptRefs|
          invariant |errs| >= preErrLen
          invariant |errs| == 0 ==>
            (forall m :: 0 <= m < j ==>
              (Basename(f.scriptRefs[m]) in opts.reservedScripts) || (f.scriptRefs[m] in haveScripts))
        {
          var r := f.scriptRefs[j];
          if !(Basename(r) in opts.reservedScripts) && !(r in haveScripts) {
            errs := errs + [f.rel + " invokes missing script: " + r];
          }
          j := j + 1;
        }
      }

      i := i + 1;
    }
  }
}
