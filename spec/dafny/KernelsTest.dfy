// Executable {:test} sanity suite over all five verified Dafny kernels.
include "PathNorm.dfy"
include "Surface.dfy"
include "Hooks.dfy"
include "Ledger.dfy"
include "Selection.dfy"

module KernelsTest {
  import PathNorm
  import SurfaceSpecMod
  import HooksSpec
  import LedgerSpec
  import SelectionSpec

  method {:test} TestPathNorm() {
    var ok1 := PathNorm.NormalizeRel("  ./skills\\audit/SKILL.md/ ");
    expect ok1 == PathNorm.NormOk("skills/audit/SKILL.md");

    var ok2 := PathNorm.NormalizeRel("...hidden/file.md");
    expect ok2 == PathNorm.NormOk("...hidden/file.md");

    var err1 := PathNorm.NormalizeRel("../escape.md");
    expect err1.NormErr?;

    var err2 := PathNorm.NormalizeRel("/etc/passwd");
    expect err2.NormErr?;

    // Fixpoint normalization: leading whitespace uncovered by stripping `./` must still be rejected.
    var err3 := PathNorm.NormalizeRel("./ /etc/passwd");
    expect err3.NormErr?;

    var ok3 := PathNorm.NormalizeRel("./ ./foo/");
    expect ok3 == PathNorm.NormOk("foo");
  }

  method {:test} TestAgySurfaceAllowed() {
    var agy := SurfaceSpecMod.AgySurface();
    expect SurfaceSpecMod.IsAllowed(agy, "system.md");
    expect SurfaceSpecMod.IsAllowed(agy, "skills/tax-check/SKILL.md");
    expect SurfaceSpecMod.IsAllowed(agy, "skills/tax-check/references/guide.md");
    expect SurfaceSpecMod.IsAllowed(agy, "agents/auditor-1.md");
    expect SurfaceSpecMod.IsAllowed(agy, "scripts/reconcile_2.go");
    expect SurfaceSpecMod.IsAllowed(agy, "scripts/check_diff.sh");
    expect SurfaceSpecMod.IsAllowed(agy, "hooks.json");

    // Off-surface / live discovery paths rejected so proposer cannot hijack its own agy session:
    expect !SurfaceSpecMod.IsAllowed(agy, "GEMINI.md");
    expect !SurfaceSpecMod.IsAllowed(agy, ".agents/hooks.json");
    expect !SurfaceSpecMod.IsAllowed(agy, "agents/README.md");
    expect !SurfaceSpecMod.IsAllowed(agy, "scripts/bad-hyphen.go");
    expect !SurfaceSpecMod.IsAllowed(agy, "scripts/legacy.py");
  }

  method {:test} TestAgyHooksValidator() {
    var validDoc := HooksSpec.JObj([
      ("lint-gate", HooksSpec.JObj([
        ("PreToolUse", HooksSpec.JArr([
          HooksSpec.JObj([
            ("matcher", HooksSpec.JStr("run_command")),
            ("hooks", HooksSpec.JArr([
              HooksSpec.JObj([
                ("type", HooksSpec.JStr("command")),
                ("command", HooksSpec.JStr("go run ../scripts/check.go")),
                ("timeout", HooksSpec.JInt(15))
              ])
            ]))
          ])
        ]))
      ]))
    ]);
    var errsOk := HooksSpec.ValidateAgyHooks(validDoc, {"run_command"}, {"scripts/check.go"});
    expect |errsOk| == 0;

    // Reserved harness2- prefix must be rejected.
    var reservedDoc := HooksSpec.JObj([
      ("harness2-override", HooksSpec.JObj([
        ("SessionStart", HooksSpec.JArr([
          HooksSpec.JObj([("command", HooksSpec.JStr("bash ../scripts/check.sh"))])
        ]))
      ]))
    ]);
    var errsReserved := HooksSpec.ValidateAgyHooks(reservedDoc, {}, {"scripts/check.sh"});
    expect |errsReserved| > 0;

    // Go and shell script target extraction with trailing args.
    expect HooksSpec.ExtractTreeScriptTarget("go run ../scripts/check.go") == "scripts/check.go";
    expect HooksSpec.ExtractTreeScriptTarget("go run ../scripts/check.go --strict") == "scripts/check.go";
    expect HooksSpec.ExtractTreeScriptTarget("go run skills/s1/scripts/lint.go --fix") == "skills/s1/scripts/lint.go";
    expect HooksSpec.ExtractTreeScriptTarget("bash ../scripts/check.sh --fast") == "scripts/check.sh";
    expect HooksSpec.ExtractTreeScriptTarget("sh ../scripts/check.sh") == "scripts/check.sh";
    expect HooksSpec.ExtractTreeScriptTarget("../scripts/check.sh") == "scripts/check.sh";
    expect HooksSpec.ExtractTreeScriptTarget("bash skills/s1/scripts/run.sh") == "skills/s1/scripts/run.sh";
    expect HooksSpec.ExtractTreeScriptTarget("go run ../scripts/ foo.go") == "";
    expect HooksSpec.ExtractTreeScriptTarget("python3 ../scripts/check.py") == "";

    // Shell metacharacters must be rejected.
    expect HooksSpec.ExtractTreeScriptTarget("go run ../scripts/check.go; rm -rf /") == "";
    expect HooksSpec.ExtractTreeScriptTarget("bash ../scripts/check.sh && whoami") == "";
    expect HooksSpec.ExtractTreeScriptTarget("bash ../scripts/check.sh $(id)") == "";

    var argsDoc := HooksSpec.JObj([
      ("arg-gate", HooksSpec.JObj([
        ("SessionStart", HooksSpec.JArr([
          HooksSpec.JObj([("command", HooksSpec.JStr("bash ../scripts/check.sh --strict"))])
        ]))
      ]))
    ]);
    var errsArgs := HooksSpec.ValidateAgyHooks(argsDoc, {}, {"scripts/check.sh"});
    expect |errsArgs| == 0;

    var injectDoc := HooksSpec.JObj([
      ("inject-gate", HooksSpec.JObj([
        ("SessionStart", HooksSpec.JArr([
          HooksSpec.JObj([("command", HooksSpec.JStr("go run ../scripts/check.go; echo bad"))])
        ]))
      ]))
    ]);
    var errsInject := HooksSpec.ValidateAgyHooks(injectDoc, {}, {"scripts/check.go"});
    expect |errsInject| > 0;
  }

  method {:test} TestLedgerAndSelection() {
    var led := new LedgerSpec.Ledger("agg", "ledger-1", 1);
    led.Rollout("base1");
    led.Rollout("inv1");
    led.Rollout("dom1");
    led.Rollout("agg1");
    led.Session("inv1", 2);
    led.Session("dom1", 1);
    led.Session("agg1", 1);
    var ok := led.AssertIdentity();
    expect ok;

    var idMap := map["A" := "agg2", "B" := "agg1"];
    var choiceOk := SelectionSpec.ParseChoice("<why>good</why>\n```choice\nA\n```", idMap);
    expect choiceOk == SelectionSpec.Some("agg2");

    var choiceUnmapped := SelectionSpec.ParseChoice("```choice\nZ\n```", idMap);
    expect choiceUnmapped == SelectionSpec.None;

    var fb := SelectionSpec.Fallback(["agg2", "agg10"], "finals");
    expect fb == SelectionSpec.Some("agg10");

    var fbMixed := SelectionSpec.Fallback(["agg2", "agg10"], "mixed");
    expect fbMixed == SelectionSpec.None;

    var fbBase := SelectionSpec.Fallback(["agg2", "base1"], "mixed");
    expect fbBase == SelectionSpec.Some("base1");

    var trajCands := [
      SelectionSpec.CandidateInput("agg1", true, false, false, true),
      SelectionSpec.CandidateInput("agg2", false, false, false, true)
    ];
    var pool, dropped, ev := SelectionSpec.BuildPool(trajCands, true);
    expect ev == SelectionSpec.EvTrajectory;
    expect pool == ["agg1"];
    expect dropped == ["agg2"];
  }
}
