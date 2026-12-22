//go:build oracle

package tree_test

import (
	"regexp"
	"testing"
	"unicode/utf8"

	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
	"github.com/bdkaizer/cine-harness2go/internal/oracle/HooksSpec"
	"github.com/bdkaizer/cine-harness2go/internal/oracle/PathNorm"
	"github.com/bdkaizer/cine-harness2go/internal/oracle/SurfaceSpecMod"
	"github.com/bdkaizer/cine-harness2go/internal/oracle/dafny"
)

func FuzzNormalizeRelVsDafnyOracle(f *testing.F) {
	seeds := []string{
		"system.md",
		"  ./skills\\audit/SKILL.md/ ",
		"./ /etc/passwd",
		"./ ./foo/",
		".//./a",
		"../secret.txt",
		"...hidden/a..b/c.py",
		"",
		"/",
		"..",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, raw string) {
		if !utf8.ValidString(raw) {
			return
		}
		goVal, goErr := tree.NormalizeRel(raw)
		dfyRes := PathNorm.Companion_Default___.NormalizeRel(dafny.UnicodeSeqOfUtf8Bytes(raw))
		if (goErr == nil) != dfyRes.Is_NormOk() {
			t.Fatalf("NormalizeRel(%q) ok mismatch: goErr=%v dfyOk=%v", raw, goErr, dfyRes.Is_NormOk())
		}
		if goErr == nil {
			dfyVal := dfyRes.Dtor_val().VerbatimString(false)
			if goVal != dfyVal {
				t.Fatalf("NormalizeRel(%q) value mismatch: go=%q dfy=%q", raw, goVal, dfyVal)
			}
		}
	})
}

func FuzzIsAllowedVsDafnyOracle(f *testing.F) {
	seeds := []string{
		"system.md",
		"GEMINI.md",
		"skills/tax-1/SKILL.md",
		"skills/tax-1/references/doc.md",
		"agents/helper.md",
		"agents/README.md",
		"scripts/run_2.go",
		"scripts/check_diff.sh",
		"scripts/bad-name.go",
		"scripts/legacy.py",
		"hooks.json",
		"../hooks.json",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	goAgy := tree.AgySurface()
	dfyAgy := SurfaceSpecMod.Companion_Default___.AgySurface()

	f.Fuzz(func(t *testing.T, raw string) {
		if !utf8.ValidString(raw) {
			return
		}
		goOK := tree.IsAllowed(goAgy, raw)
		dfyOK := SurfaceSpecMod.Companion_Default___.IsAllowed(dfyAgy, dafny.UnicodeSeqOfUtf8Bytes(raw))
		if goOK != dfyOK {
			t.Fatalf("IsAllowed(agy, %q) mismatch: go=%v dfy=%v", raw, goOK, dfyOK)
		}
	})
}

func FuzzValidateAgyHooksVsDafnyOracle(f *testing.F) {
	f.Add(`{"lint":{"PreToolUse":[{"matcher":"run_command","hooks":[{"type":"command","command":"go run ../scripts/check.go --fast","timeout":10}]}]}}`)
	f.Add(`{"harness2-reserved":{"SessionStart":[{"command":"bash ../scripts/check.sh"}]}}`)
	f.Add(`{"bad":{"SessionStart":[{"command":"go run ../scripts/check.go; id"}]}}`)
	f.Add(`{"dup":{"Stop":[]},"dup":{"Stop":[]}}`)

	scriptsGo := map[string]struct{}{
		"scripts/check.go":         {},
		"scripts/check.sh":         {},
		"skills/s1/scripts/run.sh": {},
	}
	scriptsDfy := dafny.SetOf(
		dafny.UnicodeSeqOfUtf8Bytes("scripts/check.go"),
		dafny.UnicodeSeqOfUtf8Bytes("scripts/check.sh"),
		dafny.UnicodeSeqOfUtf8Bytes("skills/s1/scripts/run.sh"),
	)

	f.Fuzz(func(t *testing.T, src string) {
		if !utf8.ValidString(src) {
			return
		}
		doc, err := tree.ParseOrderedJSON(src)
		if err != nil {
			return
		}
		validMatchers := collectValidMatchers(doc)
		dfyDoc := toDafnyJSON(doc)

		goErrs := tree.ValidateAgyHooksAST(doc, scriptsGo)
		dfyErrs := HooksSpec.Companion_Default___.ValidateAgyHooks(dfyDoc, validMatchers, scriptsDfy)

		goValid := len(goErrs) == 0
		dfyValid := dfyErrs.Cardinality() == 0
		if goValid != dfyValid {
			t.Fatalf("ValidateAgyHooks(%s) mismatch: goErrs=%v dfyCard=%d", src, goErrs, dfyErrs.Cardinality())
		}
	})
}

func toDafnyJSON(v tree.OrderedJSONVal) HooksSpec.JsonVal {
	switch v.Kind {
	case "bool":
		return HooksSpec.Companion_JsonVal_.Create_JBool_(v.Bool)
	case "int":
		return HooksSpec.Companion_JsonVal_.Create_JInt_(dafny.IntOfInt64(v.Int))
	case "str":
		return HooksSpec.Companion_JsonVal_.Create_JStr_(dafny.UnicodeSeqOfUtf8Bytes(v.Str))
	case "arr":
		elems := make([]any, len(v.Items))
		for i, it := range v.Items {
			elems[i] = toDafnyJSON(it)
		}
		return HooksSpec.Companion_JsonVal_.Create_JArr_(dafny.SeqOf(elems...))
	case "obj":
		pairs := make([]any, len(v.Fields))
		for i, kv := range v.Fields {
			pairs[i] = dafny.TupleOf(dafny.UnicodeSeqOfUtf8Bytes(kv.Key), toDafnyJSON(kv.Val))
		}
		return HooksSpec.Companion_JsonVal_.Create_JObj_(dafny.SeqOf(pairs...))
	default:
		// Map float and null to JNull (neither is valid for bool/int/str/arr/obj hook fields).
		return HooksSpec.Companion_JsonVal_.Create_JNull_()
	}
}

func collectValidMatchers(v tree.OrderedJSONVal) dafny.Set {
	var valid []any
	var walk func(n tree.OrderedJSONVal)
	walk = func(n tree.OrderedJSONVal) {
		switch n.Kind {
		case "str":
			if _, err := regexp.Compile(n.Str); err == nil {
				valid = append(valid, dafny.UnicodeSeqOfUtf8Bytes(n.Str))
			}
		case "arr":
			for _, it := range n.Items {
				walk(it)
			}
		case "obj":
			for _, kv := range n.Fields {
				walk(kv.Val)
			}
		}
	}
	walk(v)
	return dafny.SetOf(valid...)
}
