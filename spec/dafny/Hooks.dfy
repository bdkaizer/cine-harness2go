// Verified Antigravity (`agy`) hooks.json schema and security validator (§2.3).
// Checks named hooks, reserved `harness2-` prefix exclusion, grouped tool events vs flat
// lifecycle events, command/timeout bounds, and tree-local script existence.
module HooksSpec {
  datatype JsonVal =
    | JNull
    | JBool(b: bool)
    | JInt(n: int)
    | JStr(s: string)
    | JArr(items: seq<JsonVal>)
    | JObj(fields: seq<(string, JsonVal)>)

  predicate IsLowerAlnum(c: char) {
    ('a' <= c <= 'z') || ('0' <= c <= '9')
  }

  predicate IsHookNameChar(c: char) {
    IsLowerAlnum(c) || c == '_' || c == '-'
  }

  function CheckHookNameChars(s: string, i: nat): bool
    requires i <= |s|
    ensures CheckHookNameChars(s, i) <==> (forall k :: i <= k < |s| ==> IsHookNameChar(s[k]))
    decreases |s| - i
  {
    if i == |s| then true
    else IsHookNameChar(s[i]) && CheckHookNameChars(s, i + 1)
  }

  function ValidHookName(s: string): bool {
    |s| > 0 && IsLowerAlnum(s[0]) && CheckHookNameChars(s, 0)
  }

  predicate HasReservedPrefix(s: string) {
    |s| >= 9 && s[..9] == "harness2-"
  }

  predicate IsGroupedToolEvent(ev: string) {
    ev == "PreToolUse" || ev == "PostToolUse"
  }

  predicate IsFlatLifecycleEvent(ev: string) {
    ev == "SessionStart" || ev == "PreInvocation" || ev == "PostInvocation" || ev == "Stop"
  }

  predicate IsKnownEvent(ev: string) {
    IsGroupedToolEvent(ev) || IsFlatLifecycleEvent(ev)
  }

  predicate IsWs(c: char) {
    c == ' ' || c == '\t' || c == '\n' || c == '\r'
  }

  function HasNonWs(s: string, i: nat): bool
    requires i <= |s|
    ensures HasNonWs(s, i) <==> (exists k :: i <= k < |s| && !IsWs(s[k]))
    decreases |s| - i
  {
    if i == |s| then false
    else !IsWs(s[i]) || HasNonWs(s, i + 1)
  }

  predicate NonBlank(s: string) {
    exists k :: 0 <= k < |s| && !IsWs(s[k])
  }

  predicate NoDupKeys(fields: seq<(string, JsonVal)>) {
    forall i, j :: 0 <= i < j < |fields| ==> fields[i].0 != fields[j].0
  }

  function CheckNoDupKeys(fields: seq<(string, JsonVal)>, i: nat): bool
    requires i <= |fields|
    ensures CheckNoDupKeys(fields, i) <==>
      (forall a, b :: i <= a < b < |fields| ==> fields[a].0 != fields[b].0)
    decreases |fields| - i
  {
    if i == |fields| then true
    else !KeyInFrom(fields, fields[i].0, i + 1) && CheckNoDupKeys(fields, i + 1)
  }

  function KeyInFrom(fields: seq<(string, JsonVal)>, key: string, j: nat): bool
    requires j <= |fields|
    ensures KeyInFrom(fields, key, j) <==> (exists b :: j <= b < |fields| && fields[b].0 == key)
    decreases |fields| - j
  {
    if j == |fields| then false
    else (fields[j].0 == key) || KeyInFrom(fields, key, j + 1)
  }

  function FindField(fields: seq<(string, JsonVal)>, key: string): ( bool, JsonVal )
    ensures FindField(fields, key).0 <==> (exists i :: 0 <= i < |fields| && fields[i].0 == key)
    ensures FindField(fields, key).0 ==>
      (exists i :: 0 <= i < |fields| && fields[i].0 == key && fields[i].1 == FindField(fields, key).1)
    decreases |fields|
  {
    if |fields| == 0 then (false, JNull)
    else if fields[0].0 == key then (true, fields[0].1)
    else FindField(fields[1..], key)
  }

  predicate IsShellMeta(c: char) {
    c == ';' || c == '|' || c == '&' || c == '`' || c == '$'
      || c == '(' || c == ')' || c == '<' || c == '>'
      || c == '\n' || c == '\r'
  }

  function HasShellMeta(s: string, i: nat): bool
    requires i <= |s|
    ensures HasShellMeta(s, i) <==> (exists k :: i <= k < |s| && IsShellMeta(s[k]))
    decreases |s| - i
  {
    if i == |s| then false
    else IsShellMeta(s[i]) || HasShellMeta(s, i + 1)
  }

  predicate NoShellMeta(s: string) {
    forall k :: 0 <= k < |s| ==> !IsShellMeta(s[k])
  }

  function FindWs(s: string, i: nat): nat
    requires i <= |s|
    ensures i <= FindWs(s, i) <= |s|
    ensures forall k :: i <= k < FindWs(s, i) ==> !IsWs(s[k])
    decreases |s| - i
  {
    if i == |s| || IsWs(s[i]) then i
    else FindWs(s, i + 1)
  }

  function FirstToken(s: string): string {
    var end := FindWs(s, 0);
    s[..end]
  }

  // Extract normalized tree-relative script target from a command invoking a tree-local
  // Go (`go run ../scripts/<x>.go`, `go run skills/<n>/scripts/<x>.go`) or shell script
  // (`bash|sh ../scripts/<x>.sh`, `../scripts/<x>.sh`, `bash|sh skills/<n>/scripts/<x>.sh`,
  // `skills/<n>/scripts/<x>.sh`). Working directory of agy `.agents/hooks.json` is `.agents/`.
  // Rejects shell metacharacters and strips trailing CLI arguments.
  function ExtractTreeScriptTarget(cmd: string): string {
    if HasShellMeta(cmd, 0) then
      ""
    else if |cmd| > 18 && cmd[..18] == "go run ../scripts/" then
      var tok := FirstToken(cmd[18..]);
      if |tok| > 3 && tok[|tok| - 3..] == ".go" then "scripts/" + tok else ""
    else if |cmd| > 14 && cmd[..14] == "go run skills/" then
      var tok := FirstToken(cmd[14..]);
      if |tok| > 3 && tok[|tok| - 3..] == ".go" then "skills/" + tok else ""
    else if |cmd| > 16 && cmd[..16] == "bash ../scripts/" then
      var tok := FirstToken(cmd[16..]);
      if |tok| > 3 && tok[|tok| - 3..] == ".sh" then "scripts/" + tok else ""
    else if |cmd| > 14 && cmd[..14] == "sh ../scripts/" then
      var tok := FirstToken(cmd[14..]);
      if |tok| > 3 && tok[|tok| - 3..] == ".sh" then "scripts/" + tok else ""
    else if |cmd| > 11 && cmd[..11] == "../scripts/" then
      var tok := FirstToken(cmd[11..]);
      if |tok| > 3 && tok[|tok| - 3..] == ".sh" then "scripts/" + tok else ""
    else if |cmd| > 12 && cmd[..12] == "bash skills/" then
      var tok := FirstToken(cmd[12..]);
      if |tok| > 3 && tok[|tok| - 3..] == ".sh" then "skills/" + tok else ""
    else if |cmd| > 10 && cmd[..10] == "sh skills/" then
      var tok := FirstToken(cmd[10..]);
      if |tok| > 3 && tok[|tok| - 3..] == ".sh" then "skills/" + tok else ""
    else if |cmd| > 7 && cmd[..7] == "skills/" then
      var tok := FirstToken(cmd[7..]);
      if |tok| > 3 && tok[|tok| - 3..] == ".sh" then "skills/" + tok else ""
    else
      ""
  }

  predicate ValidHandler(h: JsonVal, treeScripts: set<string>) {
    h.JObj?
      && NoDupKeys(h.fields)
      && (forall idx :: 0 <= idx < |h.fields| ==>
            h.fields[idx].0 == "type" || h.fields[idx].0 == "command" || h.fields[idx].0 == "timeout")
      && (var tf := FindField(h.fields, "type");
          tf.0 ==> (tf.1.JStr? && tf.1.s == "command"))
      && (var cf := FindField(h.fields, "command");
          cf.0 && cf.1.JStr? && NonBlank(cf.1.s)
          && NoShellMeta(cf.1.s)
          && |ExtractTreeScriptTarget(cf.1.s)| > 0
          && (ExtractTreeScriptTarget(cf.1.s) in treeScripts))
      && (var tmf := FindField(h.fields, "timeout");
          tmf.0 ==> (tmf.1.JInt? && 1 <= tmf.1.n <= 600))
  }

  function CheckHandler(h: JsonVal, treeScripts: set<string>): seq<string>
    ensures |CheckHandler(h, treeScripts)| == 0 ==> ValidHandler(h, treeScripts)
  {
    if !h.JObj? then ["hook handler must be a JSON object"]
    else if !CheckNoDupKeys(h.fields, 0) then ["duplicate key in hook handler"]
    else if !AllAllowedHandlerKeys(h.fields, 0) then ["unknown key in hook handler"]
    else
      var tf := FindField(h.fields, "type");
      var typeErrs :=
        if tf.0 && !(tf.1.JStr? && tf.1.s == "command") then ["hook handler type must be command"]
        else [];
      var cf := FindField(h.fields, "command");
      var cmdErrs :=
        if !(cf.0 && cf.1.JStr? && HasNonWs(cf.1.s, 0)) then ["hook handler requires non-blank command"]
        else if HasShellMeta(cf.1.s, 0) then ["hook command must not contain shell metacharacters"]
        else if |ExtractTreeScriptTarget(cf.1.s)| == 0 then ["hook command must invoke a tree-local Go or shell script"]
        else if !(ExtractTreeScriptTarget(cf.1.s) in treeScripts) then ["hook command references missing tree script"]
        else [];
      var tmf := FindField(h.fields, "timeout");
      var tmErrs :=
        if tmf.0 && !(tmf.1.JInt? && 1 <= tmf.1.n <= 600) then ["hook timeout must be integer seconds in [1, 600]"]
        else [];
      typeErrs + cmdErrs + tmErrs
  }

  function AllAllowedHandlerKeys(fields: seq<(string, JsonVal)>, i: nat): bool
    requires i <= |fields|
    ensures AllAllowedHandlerKeys(fields, i) <==>
      (forall k :: i <= k < |fields| ==>
        fields[k].0 == "type" || fields[k].0 == "command" || fields[k].0 == "timeout")
    decreases |fields| - i
  {
    if i == |fields| then true
    else
      var key := fields[i].0;
      (key == "type" || key == "command" || key == "timeout") && AllAllowedHandlerKeys(fields, i + 1)
  }

  function CheckHandlerList(items: seq<JsonVal>, treeScripts: set<string>, i: nat): seq<string>
    requires i <= |items|
    ensures |CheckHandlerList(items, treeScripts, i)| == 0 ==>
      (forall k :: i <= k < |items| ==> ValidHandler(items[k], treeScripts))
    decreases |items| - i
  {
    if i == |items| then []
    else CheckHandler(items[i], treeScripts) + CheckHandlerList(items, treeScripts, i + 1)
  }

  predicate ValidMatcherGroup(g: JsonVal, validRegexes: set<string>, treeScripts: set<string>) {
    g.JObj?
      && NoDupKeys(g.fields)
      && (forall idx :: 0 <= idx < |g.fields| ==> g.fields[idx].0 == "matcher" || g.fields[idx].0 == "hooks")
      && (var mf := FindField(g.fields, "matcher");
          mf.0 ==> (mf.1.JStr? && (mf.1.s == "*" || mf.1.s == "" || mf.1.s in validRegexes)))
      && (var hf := FindField(g.fields, "hooks");
          hf.0 && hf.1.JArr? && |hf.1.items| > 0
          && (forall j :: 0 <= j < |hf.1.items| ==> ValidHandler(hf.1.items[j], treeScripts)))
  }

  function AllAllowedGroupKeys(fields: seq<(string, JsonVal)>, i: nat): bool
    requires i <= |fields|
    ensures AllAllowedGroupKeys(fields, i) <==>
      (forall k :: i <= k < |fields| ==> fields[k].0 == "matcher" || fields[k].0 == "hooks")
    decreases |fields| - i
  {
    if i == |fields| then true
    else (fields[i].0 == "matcher" || fields[i].0 == "hooks") && AllAllowedGroupKeys(fields, i + 1)
  }

  function CheckMatcherGroup(g: JsonVal, validRegexes: set<string>, treeScripts: set<string>): seq<string>
    ensures |CheckMatcherGroup(g, validRegexes, treeScripts)| == 0 ==>
      ValidMatcherGroup(g, validRegexes, treeScripts)
  {
    if !g.JObj? then ["tool hook entry must be a matcher group object"]
    else if !CheckNoDupKeys(g.fields, 0) then ["duplicate key in matcher group"]
    else if !AllAllowedGroupKeys(g.fields, 0) then ["unknown key in matcher group"]
    else
      var mf := FindField(g.fields, "matcher");
      var mErrs :=
        if mf.0 && !(mf.1.JStr? && (mf.1.s == "*" || mf.1.s == "" || mf.1.s in validRegexes)) then
          ["invalid RE2 matcher regex"]
        else [];
      var hf := FindField(g.fields, "hooks");
      var hErrs :=
        if !(hf.0 && hf.1.JArr? && |hf.1.items| > 0) then ["matcher group requires non-empty hooks array"]
        else CheckHandlerList(hf.1.items, treeScripts, 0);
      mErrs + hErrs
  }

  function CheckGroupList(items: seq<JsonVal>, validRegexes: set<string>, treeScripts: set<string>, i: nat): seq<string>
    requires i <= |items|
    ensures |CheckGroupList(items, validRegexes, treeScripts, i)| == 0 ==>
      (forall k :: i <= k < |items| ==> ValidMatcherGroup(items[k], validRegexes, treeScripts))
    decreases |items| - i
  {
    if i == |items| then []
    else CheckMatcherGroup(items[i], validRegexes, treeScripts) + CheckGroupList(items, validRegexes, treeScripts, i + 1)
  }

  predicate ValidEventField(ev: string, v: JsonVal, validRegexes: set<string>, treeScripts: set<string>) {
    if ev == "enabled" then v.JBool?
    else if IsGroupedToolEvent(ev) then
      v.JArr? && (forall j :: 0 <= j < |v.items| ==> ValidMatcherGroup(v.items[j], validRegexes, treeScripts))
    else if IsFlatLifecycleEvent(ev) then
      v.JArr? && (forall j :: 0 <= j < |v.items| ==> ValidHandler(v.items[j], treeScripts))
    else false
  }

  function CheckEventFields(
    fields: seq<(string, JsonVal)>,
    validRegexes: set<string>,
    treeScripts: set<string>,
    i: nat
  ): seq<string>
    requires i <= |fields|
    ensures |CheckEventFields(fields, validRegexes, treeScripts, i)| == 0 ==>
      (forall k :: i <= k < |fields| ==> ValidEventField(fields[k].0, fields[k].1, validRegexes, treeScripts))
    decreases |fields| - i
  {
    if i == |fields| then []
    else
      var ev := fields[i].0;
      var v := fields[i].1;
      var curErrs :=
        if ev == "enabled" then
          (if v.JBool? then [] else ["enabled must be boolean"])
        else if IsGroupedToolEvent(ev) then
          (if v.JArr? then CheckGroupList(v.items, validRegexes, treeScripts, 0) else [ev + " must map to a list of matcher groups"])
        else if IsFlatLifecycleEvent(ev) then
          (if v.JArr? then CheckHandlerList(v.items, treeScripts, 0) else [ev + " must map to a flat list of handlers"])
        else
          ["unknown hook event: " + ev];
      curErrs + CheckEventFields(fields, validRegexes, treeScripts, i + 1)
  }

  predicate ValidNamedHook(hookName: string, spec: JsonVal, validRegexes: set<string>, treeScripts: set<string>) {
    ValidHookName(hookName)
      && !HasReservedPrefix(hookName)
      && spec.JObj?
      && NoDupKeys(spec.fields)
      && (forall j :: 0 <= j < |spec.fields| ==>
            ValidEventField(spec.fields[j].0, spec.fields[j].1, validRegexes, treeScripts))
  }

  function CheckNamedHooks(
    entries: seq<(string, JsonVal)>,
    validRegexes: set<string>,
    treeScripts: set<string>,
    i: nat
  ): seq<string>
    requires i <= |entries|
    ensures |CheckNamedHooks(entries, validRegexes, treeScripts, i)| == 0 ==>
      (forall k :: i <= k < |entries| ==>
        ValidNamedHook(entries[k].0, entries[k].1, validRegexes, treeScripts))
    decreases |entries| - i
  {
    if i == |entries| then []
    else
      var hname := entries[i].0;
      var spec := entries[i].1;
      var nameErrs :=
        if !ValidHookName(hname) then ["invalid hook name: " + hname]
        else if HasReservedPrefix(hname) then ["hook name uses reserved harness2- prefix: " + hname]
        else [];
      var specErrs :=
        if !spec.JObj? then ["hook spec must be a JSON object: " + hname]
        else if !CheckNoDupKeys(spec.fields, 0) then ["duplicate event key in hook: " + hname]
        else CheckEventFields(spec.fields, validRegexes, treeScripts, 0);
      nameErrs + specErrs + CheckNamedHooks(entries, validRegexes, treeScripts, i + 1)
  }

  // Top-level verified validator for `agy` hooks.json (§2.3).
  //Note: `validRegexes` abstracts Go's `regexp.Compile` check without any `assume` axiom!
  method ValidateAgyHooks(doc: JsonVal, validRegexes: set<string>, treeScripts: set<string>)
    returns (errs: seq<string>)
    ensures |errs| == 0 ==>
      doc.JObj?
      && |doc.fields| > 0
      && NoDupKeys(doc.fields)
      && (forall i :: 0 <= i < |doc.fields| ==>
            ValidNamedHook(doc.fields[i].0, doc.fields[i].1, validRegexes, treeScripts))
  {
    if !doc.JObj? || |doc.fields| == 0 {
      errs := ["hooks.json must be a non-empty JSON object of named hooks"];
    } else if !CheckNoDupKeys(doc.fields, 0) {
      errs := ["hooks.json contains duplicate top-level hook names"];
    } else {
      errs := CheckNamedHooks(doc.fields, validRegexes, treeScripts, 0);
    }
  }
}
