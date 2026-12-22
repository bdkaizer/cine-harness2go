//go:build oracle

// Package KernelsTest
// Dafny module KernelsTest compiled into Go

package KernelsTest

import (
	m_HooksSpec "github.com/bdkaizer/cine-harness2go/internal/oracle/HooksSpec"
	m_LedgerSpec "github.com/bdkaizer/cine-harness2go/internal/oracle/LedgerSpec"
	m_PathNorm "github.com/bdkaizer/cine-harness2go/internal/oracle/PathNorm"
	m_SelectionSpec "github.com/bdkaizer/cine-harness2go/internal/oracle/SelectionSpec"
	m_SurfaceSpecMod "github.com/bdkaizer/cine-harness2go/internal/oracle/SurfaceSpecMod"
	m__System "github.com/bdkaizer/cine-harness2go/internal/oracle/System_"
	_dafny "github.com/bdkaizer/cine-harness2go/internal/oracle/dafny"
	os "os"
)

var _ = os.Args
var _ _dafny.Dummy__
var _ m__System.Dummy__
var _ m_PathNorm.Dummy__
var _ m_SurfaceSpecMod.Dummy__
var _ m_HooksSpec.Dummy__
var _ m_LedgerSpec.Dummy__
var _ m_SelectionSpec.Dummy__

type Dummy__ struct{}

// Definition of class Default__
type Default__ struct {
	dummy byte
}

func New_Default___() *Default__ {
	_this := Default__{}

	return &_this
}

type CompanionStruct_Default___ struct {
}

var Companion_Default___ = CompanionStruct_Default___{}

func (_this *Default__) Equals(other *Default__) bool {
	return _this == other
}

func (_this *Default__) EqualsGeneric(x interface{}) bool {
	other, ok := x.(*Default__)
	return ok && _this.Equals(other)
}

func (*Default__) String() string {
	return "_module.Default__"
}
func (_this *Default__) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = &Default__{}

func (_static *CompanionStruct_Default___) TestPathNorm() {
	var _0_ok1 m_PathNorm.NormResult
	_ = _0_ok1
	var _out0 m_PathNorm.NormResult
	_ = _out0
	_out0 = m_PathNorm.Companion_Default___.NormalizeRel(_dafny.UnicodeSeqOfUtf8Bytes("  ./skills\\audit/SKILL.md/ "))
	_0_ok1 = _out0
	if !((_0_ok1).Equals(m_PathNorm.Companion_NormResult_.Create_NormOk_(_dafny.UnicodeSeqOfUtf8Bytes("skills/audit/SKILL.md")))) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(17,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	var _1_ok2 m_PathNorm.NormResult
	_ = _1_ok2
	var _out1 m_PathNorm.NormResult
	_ = _out1
	_out1 = m_PathNorm.Companion_Default___.NormalizeRel(_dafny.UnicodeSeqOfUtf8Bytes("...hidden/file.md"))
	_1_ok2 = _out1
	if !((_1_ok2).Equals(m_PathNorm.Companion_NormResult_.Create_NormOk_(_dafny.UnicodeSeqOfUtf8Bytes("...hidden/file.md")))) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(20,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	var _2_err1 m_PathNorm.NormResult
	_ = _2_err1
	var _out2 m_PathNorm.NormResult
	_ = _out2
	_out2 = m_PathNorm.Companion_Default___.NormalizeRel(_dafny.UnicodeSeqOfUtf8Bytes("../escape.md"))
	_2_err1 = _out2
	if !((_2_err1).Is_NormErr()) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(23,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	var _3_err2 m_PathNorm.NormResult
	_ = _3_err2
	var _out3 m_PathNorm.NormResult
	_ = _out3
	_out3 = m_PathNorm.Companion_Default___.NormalizeRel(_dafny.UnicodeSeqOfUtf8Bytes("/etc/passwd"))
	_3_err2 = _out3
	if !((_3_err2).Is_NormErr()) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(26,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	var _4_err3 m_PathNorm.NormResult
	_ = _4_err3
	var _out4 m_PathNorm.NormResult
	_ = _out4
	_out4 = m_PathNorm.Companion_Default___.NormalizeRel(_dafny.UnicodeSeqOfUtf8Bytes("./ /etc/passwd"))
	_4_err3 = _out4
	if !((_4_err3).Is_NormErr()) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(30,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	var _5_ok3 m_PathNorm.NormResult
	_ = _5_ok3
	var _out5 m_PathNorm.NormResult
	_ = _out5
	_out5 = m_PathNorm.Companion_Default___.NormalizeRel(_dafny.UnicodeSeqOfUtf8Bytes("./ ./foo/"))
	_5_ok3 = _out5
	if !((_5_ok3).Equals(m_PathNorm.Companion_NormResult_.Create_NormOk_(_dafny.UnicodeSeqOfUtf8Bytes("foo")))) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(33,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
}
func (_static *CompanionStruct_Default___) TestAgySurfaceAllowed() {
	var _0_agy m_SurfaceSpecMod.SurfaceConfig
	_ = _0_agy
	_0_agy = m_SurfaceSpecMod.Companion_Default___.AgySurface()
	if !(m_SurfaceSpecMod.Companion_Default___.IsAllowed(_0_agy, _dafny.UnicodeSeqOfUtf8Bytes("system.md"))) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(38,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	if !(m_SurfaceSpecMod.Companion_Default___.IsAllowed(_0_agy, _dafny.UnicodeSeqOfUtf8Bytes("skills/tax-check/SKILL.md"))) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(39,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	if !(m_SurfaceSpecMod.Companion_Default___.IsAllowed(_0_agy, _dafny.UnicodeSeqOfUtf8Bytes("skills/tax-check/references/guide.md"))) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(40,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	if !(m_SurfaceSpecMod.Companion_Default___.IsAllowed(_0_agy, _dafny.UnicodeSeqOfUtf8Bytes("agents/auditor-1.md"))) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(41,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	if !(m_SurfaceSpecMod.Companion_Default___.IsAllowed(_0_agy, _dafny.UnicodeSeqOfUtf8Bytes("scripts/reconcile_2.go"))) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(42,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	if !(m_SurfaceSpecMod.Companion_Default___.IsAllowed(_0_agy, _dafny.UnicodeSeqOfUtf8Bytes("scripts/check_diff.sh"))) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(43,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	if !(m_SurfaceSpecMod.Companion_Default___.IsAllowed(_0_agy, _dafny.UnicodeSeqOfUtf8Bytes("hooks.json"))) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(44,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	if !(!(m_SurfaceSpecMod.Companion_Default___.IsAllowed(_0_agy, _dafny.UnicodeSeqOfUtf8Bytes("GEMINI.md")))) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(47,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	if !(!(m_SurfaceSpecMod.Companion_Default___.IsAllowed(_0_agy, _dafny.UnicodeSeqOfUtf8Bytes(".agents/hooks.json")))) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(48,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	if !(!(m_SurfaceSpecMod.Companion_Default___.IsAllowed(_0_agy, _dafny.UnicodeSeqOfUtf8Bytes("agents/README.md")))) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(49,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	if !(!(m_SurfaceSpecMod.Companion_Default___.IsAllowed(_0_agy, _dafny.UnicodeSeqOfUtf8Bytes("scripts/bad-hyphen.go")))) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(50,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	if !(!(m_SurfaceSpecMod.Companion_Default___.IsAllowed(_0_agy, _dafny.UnicodeSeqOfUtf8Bytes("scripts/legacy.py")))) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(51,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
}
func (_static *CompanionStruct_Default___) TestAgyHooksValidator() {
	var _0_validDoc m_HooksSpec.JsonVal
	_ = _0_validDoc
	_0_validDoc = m_HooksSpec.Companion_JsonVal_.Create_JObj_(_dafny.SeqOf(_dafny.TupleOf(_dafny.UnicodeSeqOfUtf8Bytes("lint-gate"), m_HooksSpec.Companion_JsonVal_.Create_JObj_(_dafny.SeqOf(_dafny.TupleOf(_dafny.UnicodeSeqOfUtf8Bytes("PreToolUse"), m_HooksSpec.Companion_JsonVal_.Create_JArr_(_dafny.SeqOf(m_HooksSpec.Companion_JsonVal_.Create_JObj_(_dafny.SeqOf(_dafny.TupleOf(_dafny.UnicodeSeqOfUtf8Bytes("matcher"), m_HooksSpec.Companion_JsonVal_.Create_JStr_(_dafny.UnicodeSeqOfUtf8Bytes("run_command"))), _dafny.TupleOf(_dafny.UnicodeSeqOfUtf8Bytes("hooks"), m_HooksSpec.Companion_JsonVal_.Create_JArr_(_dafny.SeqOf(m_HooksSpec.Companion_JsonVal_.Create_JObj_(_dafny.SeqOf(_dafny.TupleOf(_dafny.UnicodeSeqOfUtf8Bytes("type"), m_HooksSpec.Companion_JsonVal_.Create_JStr_(_dafny.UnicodeSeqOfUtf8Bytes("command"))), _dafny.TupleOf(_dafny.UnicodeSeqOfUtf8Bytes("command"), m_HooksSpec.Companion_JsonVal_.Create_JStr_(_dafny.UnicodeSeqOfUtf8Bytes("go run ../scripts/check.go"))), _dafny.TupleOf(_dafny.UnicodeSeqOfUtf8Bytes("timeout"), m_HooksSpec.Companion_JsonVal_.Create_JInt_(_dafny.IntOfInt64(15))))))))))))))))))
	var _1_errsOk _dafny.Sequence
	_ = _1_errsOk
	var _out0 _dafny.Sequence
	_ = _out0
	_out0 = m_HooksSpec.Companion_Default___.ValidateAgyHooks(_0_validDoc, _dafny.SetOf(_dafny.UnicodeSeqOfUtf8Bytes("run_command")), _dafny.SetOf(_dafny.UnicodeSeqOfUtf8Bytes("scripts/check.go")))
	_1_errsOk = _out0
	if !((_dafny.IntOfUint32((_1_errsOk).Cardinality())).Sign() == 0) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(72,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	var _2_reservedDoc m_HooksSpec.JsonVal
	_ = _2_reservedDoc
	_2_reservedDoc = m_HooksSpec.Companion_JsonVal_.Create_JObj_(_dafny.SeqOf(_dafny.TupleOf(_dafny.UnicodeSeqOfUtf8Bytes("harness2-override"), m_HooksSpec.Companion_JsonVal_.Create_JObj_(_dafny.SeqOf(_dafny.TupleOf(_dafny.UnicodeSeqOfUtf8Bytes("SessionStart"), m_HooksSpec.Companion_JsonVal_.Create_JArr_(_dafny.SeqOf(m_HooksSpec.Companion_JsonVal_.Create_JObj_(_dafny.SeqOf(_dafny.TupleOf(_dafny.UnicodeSeqOfUtf8Bytes("command"), m_HooksSpec.Companion_JsonVal_.Create_JStr_(_dafny.UnicodeSeqOfUtf8Bytes("bash ../scripts/check.sh")))))))))))))
	var _3_errsReserved _dafny.Sequence
	_ = _3_errsReserved
	var _out1 _dafny.Sequence
	_ = _out1
	_out1 = m_HooksSpec.Companion_Default___.ValidateAgyHooks(_2_reservedDoc, _dafny.SetOf(), _dafny.SetOf(_dafny.UnicodeSeqOfUtf8Bytes("scripts/check.sh")))
	_3_errsReserved = _out1
	if !((_dafny.IntOfUint32((_3_errsReserved).Cardinality())).Sign() == 1) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(83,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	if !(_dafny.Companion_Sequence_.Equal(m_HooksSpec.Companion_Default___.ExtractTreeScriptTarget(_dafny.UnicodeSeqOfUtf8Bytes("go run ../scripts/check.go")), _dafny.UnicodeSeqOfUtf8Bytes("scripts/check.go"))) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(86,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	if !(_dafny.Companion_Sequence_.Equal(m_HooksSpec.Companion_Default___.ExtractTreeScriptTarget(_dafny.UnicodeSeqOfUtf8Bytes("go run ../scripts/check.go --strict")), _dafny.UnicodeSeqOfUtf8Bytes("scripts/check.go"))) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(87,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	if !(_dafny.Companion_Sequence_.Equal(m_HooksSpec.Companion_Default___.ExtractTreeScriptTarget(_dafny.UnicodeSeqOfUtf8Bytes("go run skills/s1/scripts/lint.go --fix")), _dafny.UnicodeSeqOfUtf8Bytes("skills/s1/scripts/lint.go"))) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(88,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	if !(_dafny.Companion_Sequence_.Equal(m_HooksSpec.Companion_Default___.ExtractTreeScriptTarget(_dafny.UnicodeSeqOfUtf8Bytes("bash ../scripts/check.sh --fast")), _dafny.UnicodeSeqOfUtf8Bytes("scripts/check.sh"))) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(89,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	if !(_dafny.Companion_Sequence_.Equal(m_HooksSpec.Companion_Default___.ExtractTreeScriptTarget(_dafny.UnicodeSeqOfUtf8Bytes("sh ../scripts/check.sh")), _dafny.UnicodeSeqOfUtf8Bytes("scripts/check.sh"))) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(90,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	if !(_dafny.Companion_Sequence_.Equal(m_HooksSpec.Companion_Default___.ExtractTreeScriptTarget(_dafny.UnicodeSeqOfUtf8Bytes("../scripts/check.sh")), _dafny.UnicodeSeqOfUtf8Bytes("scripts/check.sh"))) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(91,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	if !(_dafny.Companion_Sequence_.Equal(m_HooksSpec.Companion_Default___.ExtractTreeScriptTarget(_dafny.UnicodeSeqOfUtf8Bytes("bash skills/s1/scripts/run.sh")), _dafny.UnicodeSeqOfUtf8Bytes("skills/s1/scripts/run.sh"))) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(92,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	if !(_dafny.Companion_Sequence_.Equal(m_HooksSpec.Companion_Default___.ExtractTreeScriptTarget(_dafny.UnicodeSeqOfUtf8Bytes("go run ../scripts/ foo.go")), _dafny.UnicodeSeqOfUtf8Bytes(""))) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(93,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	if !(_dafny.Companion_Sequence_.Equal(m_HooksSpec.Companion_Default___.ExtractTreeScriptTarget(_dafny.UnicodeSeqOfUtf8Bytes("python3 ../scripts/check.py")), _dafny.UnicodeSeqOfUtf8Bytes(""))) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(94,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	if !(_dafny.Companion_Sequence_.Equal(m_HooksSpec.Companion_Default___.ExtractTreeScriptTarget(_dafny.UnicodeSeqOfUtf8Bytes("go run ../scripts/check.go; rm -rf /")), _dafny.UnicodeSeqOfUtf8Bytes(""))) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(97,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	if !(_dafny.Companion_Sequence_.Equal(m_HooksSpec.Companion_Default___.ExtractTreeScriptTarget(_dafny.UnicodeSeqOfUtf8Bytes("bash ../scripts/check.sh && whoami")), _dafny.UnicodeSeqOfUtf8Bytes(""))) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(98,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	if !(_dafny.Companion_Sequence_.Equal(m_HooksSpec.Companion_Default___.ExtractTreeScriptTarget(_dafny.UnicodeSeqOfUtf8Bytes("bash ../scripts/check.sh $(id)")), _dafny.UnicodeSeqOfUtf8Bytes(""))) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(99,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	var _4_argsDoc m_HooksSpec.JsonVal
	_ = _4_argsDoc
	_4_argsDoc = m_HooksSpec.Companion_JsonVal_.Create_JObj_(_dafny.SeqOf(_dafny.TupleOf(_dafny.UnicodeSeqOfUtf8Bytes("arg-gate"), m_HooksSpec.Companion_JsonVal_.Create_JObj_(_dafny.SeqOf(_dafny.TupleOf(_dafny.UnicodeSeqOfUtf8Bytes("SessionStart"), m_HooksSpec.Companion_JsonVal_.Create_JArr_(_dafny.SeqOf(m_HooksSpec.Companion_JsonVal_.Create_JObj_(_dafny.SeqOf(_dafny.TupleOf(_dafny.UnicodeSeqOfUtf8Bytes("command"), m_HooksSpec.Companion_JsonVal_.Create_JStr_(_dafny.UnicodeSeqOfUtf8Bytes("bash ../scripts/check.sh --strict")))))))))))))
	var _5_errsArgs _dafny.Sequence
	_ = _5_errsArgs
	var _out2 _dafny.Sequence
	_ = _out2
	_out2 = m_HooksSpec.Companion_Default___.ValidateAgyHooks(_4_argsDoc, _dafny.SetOf(), _dafny.SetOf(_dafny.UnicodeSeqOfUtf8Bytes("scripts/check.sh")))
	_5_errsArgs = _out2
	if !((_dafny.IntOfUint32((_5_errsArgs).Cardinality())).Sign() == 0) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(109,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	var _6_injectDoc m_HooksSpec.JsonVal
	_ = _6_injectDoc
	_6_injectDoc = m_HooksSpec.Companion_JsonVal_.Create_JObj_(_dafny.SeqOf(_dafny.TupleOf(_dafny.UnicodeSeqOfUtf8Bytes("inject-gate"), m_HooksSpec.Companion_JsonVal_.Create_JObj_(_dafny.SeqOf(_dafny.TupleOf(_dafny.UnicodeSeqOfUtf8Bytes("SessionStart"), m_HooksSpec.Companion_JsonVal_.Create_JArr_(_dafny.SeqOf(m_HooksSpec.Companion_JsonVal_.Create_JObj_(_dafny.SeqOf(_dafny.TupleOf(_dafny.UnicodeSeqOfUtf8Bytes("command"), m_HooksSpec.Companion_JsonVal_.Create_JStr_(_dafny.UnicodeSeqOfUtf8Bytes("go run ../scripts/check.go; echo bad")))))))))))))
	var _7_errsInject _dafny.Sequence
	_ = _7_errsInject
	var _out3 _dafny.Sequence
	_ = _out3
	_out3 = m_HooksSpec.Companion_Default___.ValidateAgyHooks(_6_injectDoc, _dafny.SetOf(), _dafny.SetOf(_dafny.UnicodeSeqOfUtf8Bytes("scripts/check.go")))
	_7_errsInject = _out3
	if !((_dafny.IntOfUint32((_7_errsInject).Cardinality())).Sign() == 1) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(119,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
}
func (_static *CompanionStruct_Default___) TestLedgerAndSelection() {
	var _0_led *m_LedgerSpec.Ledger
	_ = _0_led
	var _nw0 *m_LedgerSpec.Ledger = m_LedgerSpec.New_Ledger_()
	_ = _nw0
	_nw0.Ctor__(_dafny.UnicodeSeqOfUtf8Bytes("agg"), _dafny.UnicodeSeqOfUtf8Bytes("ledger-1"), _dafny.One)
	_0_led = _nw0
	(_0_led).Rollout(_dafny.UnicodeSeqOfUtf8Bytes("base1"))
	(_0_led).Rollout(_dafny.UnicodeSeqOfUtf8Bytes("inv1"))
	(_0_led).Rollout(_dafny.UnicodeSeqOfUtf8Bytes("dom1"))
	(_0_led).Rollout(_dafny.UnicodeSeqOfUtf8Bytes("agg1"))
	(_0_led).Session(_dafny.UnicodeSeqOfUtf8Bytes("inv1"), _dafny.IntOfInt64(2))
	(_0_led).Session(_dafny.UnicodeSeqOfUtf8Bytes("dom1"), _dafny.One)
	(_0_led).Session(_dafny.UnicodeSeqOfUtf8Bytes("agg1"), _dafny.One)
	var _1_ok bool
	_ = _1_ok
	var _out0 bool
	_ = _out0
	_out0 = (_0_led).AssertIdentity()
	_1_ok = _out0
	if !(_1_ok) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(132,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	var _2_idMap _dafny.Map
	_ = _2_idMap
	_2_idMap = _dafny.NewMapBuilder().ToMap().UpdateUnsafe(_dafny.UnicodeSeqOfUtf8Bytes("A"), _dafny.UnicodeSeqOfUtf8Bytes("agg2")).UpdateUnsafe(_dafny.UnicodeSeqOfUtf8Bytes("B"), _dafny.UnicodeSeqOfUtf8Bytes("agg1"))
	var _3_choiceOk m_SelectionSpec.Option
	_ = _3_choiceOk
	var _out1 m_SelectionSpec.Option
	_ = _out1
	_out1 = m_SelectionSpec.Companion_Default___.ParseChoice(_dafny.UnicodeSeqOfUtf8Bytes("<why>good</why>\n```choice\nA\n```"), _2_idMap)
	_3_choiceOk = _out1
	if !((_3_choiceOk).Equals(m_SelectionSpec.Companion_Option_.Create_Some_(_dafny.UnicodeSeqOfUtf8Bytes("agg2")))) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(136,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	var _4_choiceUnmapped m_SelectionSpec.Option
	_ = _4_choiceUnmapped
	var _out2 m_SelectionSpec.Option
	_ = _out2
	_out2 = m_SelectionSpec.Companion_Default___.ParseChoice(_dafny.UnicodeSeqOfUtf8Bytes("```choice\nZ\n```"), _2_idMap)
	_4_choiceUnmapped = _out2
	if !((_4_choiceUnmapped).Equals(m_SelectionSpec.Companion_Option_.Create_None_())) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(139,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	var _5_fb m_SelectionSpec.Option
	_ = _5_fb
	var _out3 m_SelectionSpec.Option
	_ = _out3
	_out3 = m_SelectionSpec.Companion_Default___.Fallback(_dafny.SeqOf(_dafny.UnicodeSeqOfUtf8Bytes("agg2"), _dafny.UnicodeSeqOfUtf8Bytes("agg10")), _dafny.UnicodeSeqOfUtf8Bytes("finals"))
	_5_fb = _out3
	if !((_5_fb).Equals(m_SelectionSpec.Companion_Option_.Create_Some_(_dafny.UnicodeSeqOfUtf8Bytes("agg10")))) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(142,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	var _6_fbMixed m_SelectionSpec.Option
	_ = _6_fbMixed
	var _out4 m_SelectionSpec.Option
	_ = _out4
	_out4 = m_SelectionSpec.Companion_Default___.Fallback(_dafny.SeqOf(_dafny.UnicodeSeqOfUtf8Bytes("agg2"), _dafny.UnicodeSeqOfUtf8Bytes("agg10")), _dafny.UnicodeSeqOfUtf8Bytes("mixed"))
	_6_fbMixed = _out4
	if !((_6_fbMixed).Equals(m_SelectionSpec.Companion_Option_.Create_None_())) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(145,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	var _7_fbBase m_SelectionSpec.Option
	_ = _7_fbBase
	var _out5 m_SelectionSpec.Option
	_ = _out5
	_out5 = m_SelectionSpec.Companion_Default___.Fallback(_dafny.SeqOf(_dafny.UnicodeSeqOfUtf8Bytes("agg2"), _dafny.UnicodeSeqOfUtf8Bytes("base1")), _dafny.UnicodeSeqOfUtf8Bytes("mixed"))
	_7_fbBase = _out5
	if !((_7_fbBase).Equals(m_SelectionSpec.Companion_Option_.Create_Some_(_dafny.UnicodeSeqOfUtf8Bytes("base1")))) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(148,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	var _8_trajCands _dafny.Sequence
	_ = _8_trajCands
	_8_trajCands = _dafny.SeqOf(m_SelectionSpec.Companion_CandidateInput_.Create_CandidateInput_(_dafny.UnicodeSeqOfUtf8Bytes("agg1"), true, false, false, true), m_SelectionSpec.Companion_CandidateInput_.Create_CandidateInput_(_dafny.UnicodeSeqOfUtf8Bytes("agg2"), false, false, false, true))
	var _9_pool _dafny.Sequence
	_ = _9_pool
	var _10_dropped _dafny.Sequence
	_ = _10_dropped
	var _11_ev m_SelectionSpec.EvidenceKind
	_ = _11_ev
	var _out6 _dafny.Sequence
	_ = _out6
	var _out7 _dafny.Sequence
	_ = _out7
	var _out8 m_SelectionSpec.EvidenceKind
	_ = _out8
	_out6, _out7, _out8 = m_SelectionSpec.Companion_Default___.BuildPool(_8_trajCands, true)
	_9_pool = _out6
	_10_dropped = _out7
	_11_ev = _out8
	if !((_11_ev).Equals(m_SelectionSpec.Companion_EvidenceKind_.Create_EvTrajectory_())) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(155,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	if !(_dafny.Companion_Sequence_.Equal(_9_pool, _dafny.SeqOf(_dafny.UnicodeSeqOfUtf8Bytes("agg1")))) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(156,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
	if !(_dafny.Companion_Sequence_.Equal(_10_dropped, _dafny.SeqOf(_dafny.UnicodeSeqOfUtf8Bytes("agg2")))) {
		panic("/home/wdk/cine/cine-harness2go/spec/dafny/KernelsTest.dfy(157,4): " + (_dafny.UnicodeSeqOfUtf8Bytes("expectation violation")).VerbatimString(false))
	}
}

// End of class Default__
