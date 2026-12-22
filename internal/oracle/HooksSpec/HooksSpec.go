//go:build oracle

// Package HooksSpec
// Dafny module HooksSpec compiled into Go

package HooksSpec

import (
	m_PathNorm "github.com/bdkaizer/cine-harness2go/internal/oracle/PathNorm"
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
	return "HooksSpec.Default__"
}
func (_this *Default__) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = &Default__{}

func (_static *CompanionStruct_Default___) IsLowerAlnum(c _dafny.CodePoint) bool {
	return (((_dafny.CodePoint('a')) <= (c)) && ((c) <= (_dafny.CodePoint('z')))) || (((_dafny.CodePoint('0')) <= (c)) && ((c) <= (_dafny.CodePoint('9'))))
}
func (_static *CompanionStruct_Default___) IsHookNameChar(c _dafny.CodePoint) bool {
	return ((Companion_Default___.IsLowerAlnum(c)) || ((c) == (_dafny.CodePoint('_')))) || ((c) == (_dafny.CodePoint('-')))
}
func (_static *CompanionStruct_Default___) CheckHookNameChars(s _dafny.Sequence, i _dafny.Int) bool {
	if (i).Cmp(_dafny.IntOfUint32((s).Cardinality())) == 0 {
		return true
	} else {
		return (Companion_Default___.IsHookNameChar((s).Select((i).Uint32()).(_dafny.CodePoint))) && (Companion_Default___.CheckHookNameChars(s, (i).Plus(_dafny.One)))
	}
}
func (_static *CompanionStruct_Default___) ValidHookName(s _dafny.Sequence) bool {
	return (((_dafny.IntOfUint32((s).Cardinality())).Sign() == 1) && (Companion_Default___.IsLowerAlnum((s).Select(0).(_dafny.CodePoint)))) && (Companion_Default___.CheckHookNameChars(s, _dafny.Zero))
}
func (_static *CompanionStruct_Default___) HasReservedPrefix(s _dafny.Sequence) bool {
	return ((_dafny.IntOfUint32((s).Cardinality())).Cmp(_dafny.IntOfInt64(9)) >= 0) && (_dafny.Companion_Sequence_.Equal((s).Take(9), _dafny.UnicodeSeqOfUtf8Bytes("harness2-")))
}
func (_static *CompanionStruct_Default___) IsGroupedToolEvent(ev _dafny.Sequence) bool {
	return (_dafny.Companion_Sequence_.Equal(ev, _dafny.UnicodeSeqOfUtf8Bytes("PreToolUse"))) || (_dafny.Companion_Sequence_.Equal(ev, _dafny.UnicodeSeqOfUtf8Bytes("PostToolUse")))
}
func (_static *CompanionStruct_Default___) IsFlatLifecycleEvent(ev _dafny.Sequence) bool {
	return (((_dafny.Companion_Sequence_.Equal(ev, _dafny.UnicodeSeqOfUtf8Bytes("SessionStart"))) || (_dafny.Companion_Sequence_.Equal(ev, _dafny.UnicodeSeqOfUtf8Bytes("PreInvocation")))) || (_dafny.Companion_Sequence_.Equal(ev, _dafny.UnicodeSeqOfUtf8Bytes("PostInvocation")))) || (_dafny.Companion_Sequence_.Equal(ev, _dafny.UnicodeSeqOfUtf8Bytes("Stop")))
}
func (_static *CompanionStruct_Default___) IsKnownEvent(ev _dafny.Sequence) bool {
	return (Companion_Default___.IsGroupedToolEvent(ev)) || (Companion_Default___.IsFlatLifecycleEvent(ev))
}
func (_static *CompanionStruct_Default___) IsWs(c _dafny.CodePoint) bool {
	return ((((c) == (_dafny.CodePoint(' '))) || ((c) == (_dafny.CodePoint('\t')))) || ((c) == (_dafny.CodePoint('\n')))) || ((c) == (_dafny.CodePoint('\r')))
}
func (_static *CompanionStruct_Default___) HasNonWs(s _dafny.Sequence, i _dafny.Int) bool {
	if (i).Cmp(_dafny.IntOfUint32((s).Cardinality())) == 0 {
		return false
	} else {
		return (!(Companion_Default___.IsWs((s).Select((i).Uint32()).(_dafny.CodePoint)))) || (Companion_Default___.HasNonWs(s, (i).Plus(_dafny.One)))
	}
}
func (_static *CompanionStruct_Default___) NonBlank(s _dafny.Sequence) bool {
	return _dafny.Quantifier(_dafny.IntegerRange(_dafny.Zero, _dafny.IntOfUint32((s).Cardinality())), false, func(_exists_var_0 _dafny.Int) bool {
		var _0_k _dafny.Int
		_0_k = interface{}(_exists_var_0).(_dafny.Int)
		return (((_0_k).Sign() != -1) && ((_0_k).Cmp(_dafny.IntOfUint32((s).Cardinality())) < 0)) && (!(Companion_Default___.IsWs((s).Select((_0_k).Uint32()).(_dafny.CodePoint))))
	})
}
func (_static *CompanionStruct_Default___) NoDupKeys(fields _dafny.Sequence) bool {
	return _dafny.Quantifier(_dafny.IntegerRange(_dafny.Zero, _dafny.IntOfUint32((fields).Cardinality())), true, func(_forall_var_0 _dafny.Int) bool {
		var _0_i _dafny.Int
		_0_i = interface{}(_forall_var_0).(_dafny.Int)
		return _dafny.Quantifier(_dafny.IntegerRange((_0_i).Plus(_dafny.One), _dafny.IntOfUint32((fields).Cardinality())), true, func(_forall_var_1 _dafny.Int) bool {
			var _1_j _dafny.Int
			_1_j = interface{}(_forall_var_1).(_dafny.Int)
			return !((((_0_i).Sign() != -1) && ((_0_i).Cmp(_1_j) < 0)) && ((_1_j).Cmp(_dafny.IntOfUint32((fields).Cardinality())) < 0)) || (!_dafny.Companion_Sequence_.Equal((*((fields).Select((_0_i).Uint32()).(_dafny.Tuple)).IndexInt(0)).(_dafny.Sequence), (*((fields).Select((_1_j).Uint32()).(_dafny.Tuple)).IndexInt(0)).(_dafny.Sequence)))
		})
	})
}
func (_static *CompanionStruct_Default___) CheckNoDupKeys(fields _dafny.Sequence, i _dafny.Int) bool {
	if (i).Cmp(_dafny.IntOfUint32((fields).Cardinality())) == 0 {
		return true
	} else {
		return (!(Companion_Default___.KeyInFrom(fields, (*((fields).Select((i).Uint32()).(_dafny.Tuple)).IndexInt(0)).(_dafny.Sequence), (i).Plus(_dafny.One)))) && (Companion_Default___.CheckNoDupKeys(fields, (i).Plus(_dafny.One)))
	}
}
func (_static *CompanionStruct_Default___) KeyInFrom(fields _dafny.Sequence, key _dafny.Sequence, j _dafny.Int) bool {
	if (j).Cmp(_dafny.IntOfUint32((fields).Cardinality())) == 0 {
		return false
	} else {
		return (_dafny.Companion_Sequence_.Equal((*((fields).Select((j).Uint32()).(_dafny.Tuple)).IndexInt(0)).(_dafny.Sequence), key)) || (Companion_Default___.KeyInFrom(fields, key, (j).Plus(_dafny.One)))
	}
}
func (_static *CompanionStruct_Default___) FindField(fields _dafny.Sequence, key _dafny.Sequence) _dafny.Tuple {
	goto TAIL_CALL_START
TAIL_CALL_START:
	if (_dafny.IntOfUint32((fields).Cardinality())).Sign() == 0 {
		return _dafny.TupleOf(false, Companion_JsonVal_.Create_JNull_())
	} else if _dafny.Companion_Sequence_.Equal((*((fields).Select(0).(_dafny.Tuple)).IndexInt(0)).(_dafny.Sequence), key) {
		return _dafny.TupleOf(true, (*((fields).Select(0).(_dafny.Tuple)).IndexInt(1)).(JsonVal))
	} else {
		var _in0 _dafny.Sequence = (fields).Drop(1)
		_ = _in0
		var _in1 _dafny.Sequence = key
		_ = _in1
		fields = _in0
		key = _in1
		goto TAIL_CALL_START
	}
}
func (_static *CompanionStruct_Default___) IsShellMeta(c _dafny.CodePoint) bool {
	return (((((((((((c) == (_dafny.CodePoint(';'))) || ((c) == (_dafny.CodePoint('|')))) || ((c) == (_dafny.CodePoint('&')))) || ((c) == (_dafny.CodePoint('`')))) || ((c) == (_dafny.CodePoint('$')))) || ((c) == (_dafny.CodePoint('(')))) || ((c) == (_dafny.CodePoint(')')))) || ((c) == (_dafny.CodePoint('<')))) || ((c) == (_dafny.CodePoint('>')))) || ((c) == (_dafny.CodePoint('\n')))) || ((c) == (_dafny.CodePoint('\r')))
}
func (_static *CompanionStruct_Default___) HasShellMeta(s _dafny.Sequence, i _dafny.Int) bool {
	if (i).Cmp(_dafny.IntOfUint32((s).Cardinality())) == 0 {
		return false
	} else {
		return (Companion_Default___.IsShellMeta((s).Select((i).Uint32()).(_dafny.CodePoint))) || (Companion_Default___.HasShellMeta(s, (i).Plus(_dafny.One)))
	}
}
func (_static *CompanionStruct_Default___) NoShellMeta(s _dafny.Sequence) bool {
	return _dafny.Quantifier(_dafny.IntegerRange(_dafny.Zero, _dafny.IntOfUint32((s).Cardinality())), true, func(_forall_var_0 _dafny.Int) bool {
		var _0_k _dafny.Int
		_0_k = interface{}(_forall_var_0).(_dafny.Int)
		return !(((_0_k).Sign() != -1) && ((_0_k).Cmp(_dafny.IntOfUint32((s).Cardinality())) < 0)) || (!(Companion_Default___.IsShellMeta((s).Select((_0_k).Uint32()).(_dafny.CodePoint))))
	})
}
func (_static *CompanionStruct_Default___) FindWs(s _dafny.Sequence, i _dafny.Int) _dafny.Int {
	goto TAIL_CALL_START
TAIL_CALL_START:
	if ((i).Cmp(_dafny.IntOfUint32((s).Cardinality())) == 0) || (Companion_Default___.IsWs((s).Select((i).Uint32()).(_dafny.CodePoint))) {
		return i
	} else {
		var _in0 _dafny.Sequence = s
		_ = _in0
		var _in1 _dafny.Int = (i).Plus(_dafny.One)
		_ = _in1
		s = _in0
		i = _in1
		goto TAIL_CALL_START
	}
}
func (_static *CompanionStruct_Default___) FirstToken(s _dafny.Sequence) _dafny.Sequence {
	var _0_end _dafny.Int = Companion_Default___.FindWs(s, _dafny.Zero)
	_ = _0_end
	return (s).Take((_0_end).Uint32())
}
func (_static *CompanionStruct_Default___) ExtractTreeScriptTarget(cmd _dafny.Sequence) _dafny.Sequence {
	if Companion_Default___.HasShellMeta(cmd, _dafny.Zero) {
		return _dafny.UnicodeSeqOfUtf8Bytes("")
	} else if ((_dafny.IntOfUint32((cmd).Cardinality())).Cmp(_dafny.IntOfInt64(18)) > 0) && (_dafny.Companion_Sequence_.Equal((cmd).Take(18), _dafny.UnicodeSeqOfUtf8Bytes("go run ../scripts/"))) {
		var _0_tok _dafny.Sequence = Companion_Default___.FirstToken((cmd).Drop(18))
		_ = _0_tok
		if ((_dafny.IntOfUint32((_0_tok).Cardinality())).Cmp(_dafny.IntOfInt64(3)) > 0) && (_dafny.Companion_Sequence_.Equal((_0_tok).Drop(((_dafny.IntOfUint32((_0_tok).Cardinality())).Minus(_dafny.IntOfInt64(3))).Uint32()), _dafny.UnicodeSeqOfUtf8Bytes(".go"))) {
			return _dafny.Companion_Sequence_.Concatenate(_dafny.UnicodeSeqOfUtf8Bytes("scripts/"), _0_tok)
		} else {
			return _dafny.UnicodeSeqOfUtf8Bytes("")
		}
	} else if ((_dafny.IntOfUint32((cmd).Cardinality())).Cmp(_dafny.IntOfInt64(14)) > 0) && (_dafny.Companion_Sequence_.Equal((cmd).Take(14), _dafny.UnicodeSeqOfUtf8Bytes("go run skills/"))) {
		var _1_tok _dafny.Sequence = Companion_Default___.FirstToken((cmd).Drop(14))
		_ = _1_tok
		if ((_dafny.IntOfUint32((_1_tok).Cardinality())).Cmp(_dafny.IntOfInt64(3)) > 0) && (_dafny.Companion_Sequence_.Equal((_1_tok).Drop(((_dafny.IntOfUint32((_1_tok).Cardinality())).Minus(_dafny.IntOfInt64(3))).Uint32()), _dafny.UnicodeSeqOfUtf8Bytes(".go"))) {
			return _dafny.Companion_Sequence_.Concatenate(_dafny.UnicodeSeqOfUtf8Bytes("skills/"), _1_tok)
		} else {
			return _dafny.UnicodeSeqOfUtf8Bytes("")
		}
	} else if ((_dafny.IntOfUint32((cmd).Cardinality())).Cmp(_dafny.IntOfInt64(16)) > 0) && (_dafny.Companion_Sequence_.Equal((cmd).Take(16), _dafny.UnicodeSeqOfUtf8Bytes("bash ../scripts/"))) {
		var _2_tok _dafny.Sequence = Companion_Default___.FirstToken((cmd).Drop(16))
		_ = _2_tok
		if ((_dafny.IntOfUint32((_2_tok).Cardinality())).Cmp(_dafny.IntOfInt64(3)) > 0) && (_dafny.Companion_Sequence_.Equal((_2_tok).Drop(((_dafny.IntOfUint32((_2_tok).Cardinality())).Minus(_dafny.IntOfInt64(3))).Uint32()), _dafny.UnicodeSeqOfUtf8Bytes(".sh"))) {
			return _dafny.Companion_Sequence_.Concatenate(_dafny.UnicodeSeqOfUtf8Bytes("scripts/"), _2_tok)
		} else {
			return _dafny.UnicodeSeqOfUtf8Bytes("")
		}
	} else if ((_dafny.IntOfUint32((cmd).Cardinality())).Cmp(_dafny.IntOfInt64(14)) > 0) && (_dafny.Companion_Sequence_.Equal((cmd).Take(14), _dafny.UnicodeSeqOfUtf8Bytes("sh ../scripts/"))) {
		var _3_tok _dafny.Sequence = Companion_Default___.FirstToken((cmd).Drop(14))
		_ = _3_tok
		if ((_dafny.IntOfUint32((_3_tok).Cardinality())).Cmp(_dafny.IntOfInt64(3)) > 0) && (_dafny.Companion_Sequence_.Equal((_3_tok).Drop(((_dafny.IntOfUint32((_3_tok).Cardinality())).Minus(_dafny.IntOfInt64(3))).Uint32()), _dafny.UnicodeSeqOfUtf8Bytes(".sh"))) {
			return _dafny.Companion_Sequence_.Concatenate(_dafny.UnicodeSeqOfUtf8Bytes("scripts/"), _3_tok)
		} else {
			return _dafny.UnicodeSeqOfUtf8Bytes("")
		}
	} else if ((_dafny.IntOfUint32((cmd).Cardinality())).Cmp(_dafny.IntOfInt64(11)) > 0) && (_dafny.Companion_Sequence_.Equal((cmd).Take(11), _dafny.UnicodeSeqOfUtf8Bytes("../scripts/"))) {
		var _4_tok _dafny.Sequence = Companion_Default___.FirstToken((cmd).Drop(11))
		_ = _4_tok
		if ((_dafny.IntOfUint32((_4_tok).Cardinality())).Cmp(_dafny.IntOfInt64(3)) > 0) && (_dafny.Companion_Sequence_.Equal((_4_tok).Drop(((_dafny.IntOfUint32((_4_tok).Cardinality())).Minus(_dafny.IntOfInt64(3))).Uint32()), _dafny.UnicodeSeqOfUtf8Bytes(".sh"))) {
			return _dafny.Companion_Sequence_.Concatenate(_dafny.UnicodeSeqOfUtf8Bytes("scripts/"), _4_tok)
		} else {
			return _dafny.UnicodeSeqOfUtf8Bytes("")
		}
	} else if ((_dafny.IntOfUint32((cmd).Cardinality())).Cmp(_dafny.IntOfInt64(12)) > 0) && (_dafny.Companion_Sequence_.Equal((cmd).Take(12), _dafny.UnicodeSeqOfUtf8Bytes("bash skills/"))) {
		var _5_tok _dafny.Sequence = Companion_Default___.FirstToken((cmd).Drop(12))
		_ = _5_tok
		if ((_dafny.IntOfUint32((_5_tok).Cardinality())).Cmp(_dafny.IntOfInt64(3)) > 0) && (_dafny.Companion_Sequence_.Equal((_5_tok).Drop(((_dafny.IntOfUint32((_5_tok).Cardinality())).Minus(_dafny.IntOfInt64(3))).Uint32()), _dafny.UnicodeSeqOfUtf8Bytes(".sh"))) {
			return _dafny.Companion_Sequence_.Concatenate(_dafny.UnicodeSeqOfUtf8Bytes("skills/"), _5_tok)
		} else {
			return _dafny.UnicodeSeqOfUtf8Bytes("")
		}
	} else if ((_dafny.IntOfUint32((cmd).Cardinality())).Cmp(_dafny.IntOfInt64(10)) > 0) && (_dafny.Companion_Sequence_.Equal((cmd).Take(10), _dafny.UnicodeSeqOfUtf8Bytes("sh skills/"))) {
		var _6_tok _dafny.Sequence = Companion_Default___.FirstToken((cmd).Drop(10))
		_ = _6_tok
		if ((_dafny.IntOfUint32((_6_tok).Cardinality())).Cmp(_dafny.IntOfInt64(3)) > 0) && (_dafny.Companion_Sequence_.Equal((_6_tok).Drop(((_dafny.IntOfUint32((_6_tok).Cardinality())).Minus(_dafny.IntOfInt64(3))).Uint32()), _dafny.UnicodeSeqOfUtf8Bytes(".sh"))) {
			return _dafny.Companion_Sequence_.Concatenate(_dafny.UnicodeSeqOfUtf8Bytes("skills/"), _6_tok)
		} else {
			return _dafny.UnicodeSeqOfUtf8Bytes("")
		}
	} else if ((_dafny.IntOfUint32((cmd).Cardinality())).Cmp(_dafny.IntOfInt64(7)) > 0) && (_dafny.Companion_Sequence_.Equal((cmd).Take(7), _dafny.UnicodeSeqOfUtf8Bytes("skills/"))) {
		var _7_tok _dafny.Sequence = Companion_Default___.FirstToken((cmd).Drop(7))
		_ = _7_tok
		if ((_dafny.IntOfUint32((_7_tok).Cardinality())).Cmp(_dafny.IntOfInt64(3)) > 0) && (_dafny.Companion_Sequence_.Equal((_7_tok).Drop(((_dafny.IntOfUint32((_7_tok).Cardinality())).Minus(_dafny.IntOfInt64(3))).Uint32()), _dafny.UnicodeSeqOfUtf8Bytes(".sh"))) {
			return _dafny.Companion_Sequence_.Concatenate(_dafny.UnicodeSeqOfUtf8Bytes("skills/"), _7_tok)
		} else {
			return _dafny.UnicodeSeqOfUtf8Bytes("")
		}
	} else {
		return _dafny.UnicodeSeqOfUtf8Bytes("")
	}
}
func (_static *CompanionStruct_Default___) ValidHandler(h JsonVal, treeScripts _dafny.Set) bool {
	var _pat_let_tv0 = treeScripts
	_ = _pat_let_tv0
	return ((((((h).Is_JObj()) && (Companion_Default___.NoDupKeys((h).Dtor_fields()))) && (_dafny.Quantifier(_dafny.IntegerRange(_dafny.Zero, _dafny.IntOfUint32(((h).Dtor_fields()).Cardinality())), true, func(_forall_var_0 _dafny.Int) bool {
		var _0_idx _dafny.Int
		_0_idx = interface{}(_forall_var_0).(_dafny.Int)
		return !(((_0_idx).Sign() != -1) && ((_0_idx).Cmp(_dafny.IntOfUint32(((h).Dtor_fields()).Cardinality())) < 0)) || (((_dafny.Companion_Sequence_.Equal((*(((h).Dtor_fields()).Select((_0_idx).Uint32()).(_dafny.Tuple)).IndexInt(0)).(_dafny.Sequence), _dafny.UnicodeSeqOfUtf8Bytes("type"))) || (_dafny.Companion_Sequence_.Equal((*(((h).Dtor_fields()).Select((_0_idx).Uint32()).(_dafny.Tuple)).IndexInt(0)).(_dafny.Sequence), _dafny.UnicodeSeqOfUtf8Bytes("command")))) || (_dafny.Companion_Sequence_.Equal((*(((h).Dtor_fields()).Select((_0_idx).Uint32()).(_dafny.Tuple)).IndexInt(0)).(_dafny.Sequence), _dafny.UnicodeSeqOfUtf8Bytes("timeout"))))
	}))) && (func(_pat_let0_0 _dafny.Tuple) bool {
		return func(_1_tf _dafny.Tuple) bool {
			return !((*(_1_tf).IndexInt(0)).(bool)) || ((((*(_1_tf).IndexInt(1)).(JsonVal)).Is_JStr()) && (_dafny.Companion_Sequence_.Equal(((*(_1_tf).IndexInt(1)).(JsonVal)).Dtor_s(), _dafny.UnicodeSeqOfUtf8Bytes("command"))))
		}(_pat_let0_0)
	}(Companion_Default___.FindField((h).Dtor_fields(), _dafny.UnicodeSeqOfUtf8Bytes("type"))))) && (func(_pat_let1_0 _dafny.Tuple) bool {
		return func(_2_cf _dafny.Tuple) bool {
			return ((((((*(_2_cf).IndexInt(0)).(bool)) && (((*(_2_cf).IndexInt(1)).(JsonVal)).Is_JStr())) && (Companion_Default___.NonBlank(((*(_2_cf).IndexInt(1)).(JsonVal)).Dtor_s()))) && (Companion_Default___.NoShellMeta(((*(_2_cf).IndexInt(1)).(JsonVal)).Dtor_s()))) && ((_dafny.IntOfUint32((Companion_Default___.ExtractTreeScriptTarget(((*(_2_cf).IndexInt(1)).(JsonVal)).Dtor_s())).Cardinality())).Sign() == 1)) && ((_pat_let_tv0).Contains(Companion_Default___.ExtractTreeScriptTarget(((*(_2_cf).IndexInt(1)).(JsonVal)).Dtor_s())))
		}(_pat_let1_0)
	}(Companion_Default___.FindField((h).Dtor_fields(), _dafny.UnicodeSeqOfUtf8Bytes("command"))))) && (func(_pat_let2_0 _dafny.Tuple) bool {
		return func(_3_tmf _dafny.Tuple) bool {
			return !((*(_3_tmf).IndexInt(0)).(bool)) || ((((*(_3_tmf).IndexInt(1)).(JsonVal)).Is_JInt()) && (((_dafny.One).Cmp(((*(_3_tmf).IndexInt(1)).(JsonVal)).Dtor_n()) <= 0) && ((((*(_3_tmf).IndexInt(1)).(JsonVal)).Dtor_n()).Cmp(_dafny.IntOfInt64(600)) <= 0)))
		}(_pat_let2_0)
	}(Companion_Default___.FindField((h).Dtor_fields(), _dafny.UnicodeSeqOfUtf8Bytes("timeout"))))
}
func (_static *CompanionStruct_Default___) CheckHandler(h JsonVal, treeScripts _dafny.Set) _dafny.Sequence {
	if !((h).Is_JObj()) {
		return _dafny.SeqOf(_dafny.UnicodeSeqOfUtf8Bytes("hook handler must be a JSON object"))
	} else if !(Companion_Default___.CheckNoDupKeys((h).Dtor_fields(), _dafny.Zero)) {
		return _dafny.SeqOf(_dafny.UnicodeSeqOfUtf8Bytes("duplicate key in hook handler"))
	} else if !(Companion_Default___.AllAllowedHandlerKeys((h).Dtor_fields(), _dafny.Zero)) {
		return _dafny.SeqOf(_dafny.UnicodeSeqOfUtf8Bytes("unknown key in hook handler"))
	} else {
		var _0_tf _dafny.Tuple = Companion_Default___.FindField((h).Dtor_fields(), _dafny.UnicodeSeqOfUtf8Bytes("type"))
		_ = _0_tf
		var _1_typeErrs _dafny.Sequence = (func() _dafny.Sequence {
			if ((*(_0_tf).IndexInt(0)).(bool)) && (!((((*(_0_tf).IndexInt(1)).(JsonVal)).Is_JStr()) && (_dafny.Companion_Sequence_.Equal(((*(_0_tf).IndexInt(1)).(JsonVal)).Dtor_s(), _dafny.UnicodeSeqOfUtf8Bytes("command"))))) {
				return _dafny.SeqOf(_dafny.UnicodeSeqOfUtf8Bytes("hook handler type must be command"))
			}
			return _dafny.SeqOf()
		})()
		_ = _1_typeErrs
		var _2_cf _dafny.Tuple = Companion_Default___.FindField((h).Dtor_fields(), _dafny.UnicodeSeqOfUtf8Bytes("command"))
		_ = _2_cf
		var _3_cmdErrs _dafny.Sequence = (func() _dafny.Sequence {
			if !((((*(_2_cf).IndexInt(0)).(bool)) && (((*(_2_cf).IndexInt(1)).(JsonVal)).Is_JStr())) && (Companion_Default___.HasNonWs(((*(_2_cf).IndexInt(1)).(JsonVal)).Dtor_s(), _dafny.Zero))) {
				return _dafny.SeqOf(_dafny.UnicodeSeqOfUtf8Bytes("hook handler requires non-blank command"))
			}
			return (func() _dafny.Sequence {
				if Companion_Default___.HasShellMeta(((*(_2_cf).IndexInt(1)).(JsonVal)).Dtor_s(), _dafny.Zero) {
					return _dafny.SeqOf(_dafny.UnicodeSeqOfUtf8Bytes("hook command must not contain shell metacharacters"))
				}
				return (func() _dafny.Sequence {
					if (_dafny.IntOfUint32((Companion_Default___.ExtractTreeScriptTarget(((*(_2_cf).IndexInt(1)).(JsonVal)).Dtor_s())).Cardinality())).Sign() == 0 {
						return _dafny.SeqOf(_dafny.UnicodeSeqOfUtf8Bytes("hook command must invoke a tree-local Go or shell script"))
					}
					return (func() _dafny.Sequence {
						if !((treeScripts).Contains(Companion_Default___.ExtractTreeScriptTarget(((*(_2_cf).IndexInt(1)).(JsonVal)).Dtor_s()))) {
							return _dafny.SeqOf(_dafny.UnicodeSeqOfUtf8Bytes("hook command references missing tree script"))
						}
						return _dafny.SeqOf()
					})()
				})()
			})()
		})()
		_ = _3_cmdErrs
		var _4_tmf _dafny.Tuple = Companion_Default___.FindField((h).Dtor_fields(), _dafny.UnicodeSeqOfUtf8Bytes("timeout"))
		_ = _4_tmf
		var _5_tmErrs _dafny.Sequence = (func() _dafny.Sequence {
			if ((*(_4_tmf).IndexInt(0)).(bool)) && (!((((*(_4_tmf).IndexInt(1)).(JsonVal)).Is_JInt()) && (((_dafny.One).Cmp(((*(_4_tmf).IndexInt(1)).(JsonVal)).Dtor_n()) <= 0) && ((((*(_4_tmf).IndexInt(1)).(JsonVal)).Dtor_n()).Cmp(_dafny.IntOfInt64(600)) <= 0)))) {
				return _dafny.SeqOf(_dafny.UnicodeSeqOfUtf8Bytes("hook timeout must be integer seconds in [1, 600]"))
			}
			return _dafny.SeqOf()
		})()
		_ = _5_tmErrs
		return _dafny.Companion_Sequence_.Concatenate(_dafny.Companion_Sequence_.Concatenate(_1_typeErrs, _3_cmdErrs), _5_tmErrs)
	}
}
func (_static *CompanionStruct_Default___) AllAllowedHandlerKeys(fields _dafny.Sequence, i _dafny.Int) bool {
	if (i).Cmp(_dafny.IntOfUint32((fields).Cardinality())) == 0 {
		return true
	} else {
		var _0_key _dafny.Sequence = (*((fields).Select((i).Uint32()).(_dafny.Tuple)).IndexInt(0)).(_dafny.Sequence)
		_ = _0_key
		return (((_dafny.Companion_Sequence_.Equal(_0_key, _dafny.UnicodeSeqOfUtf8Bytes("type"))) || (_dafny.Companion_Sequence_.Equal(_0_key, _dafny.UnicodeSeqOfUtf8Bytes("command")))) || (_dafny.Companion_Sequence_.Equal(_0_key, _dafny.UnicodeSeqOfUtf8Bytes("timeout")))) && (Companion_Default___.AllAllowedHandlerKeys(fields, (i).Plus(_dafny.One)))
	}
}
func (_static *CompanionStruct_Default___) CheckHandlerList(items _dafny.Sequence, treeScripts _dafny.Set, i _dafny.Int) _dafny.Sequence {
	var _0___accumulator _dafny.Sequence = _dafny.SeqOf()
	_ = _0___accumulator
	goto TAIL_CALL_START
TAIL_CALL_START:
	if (i).Cmp(_dafny.IntOfUint32((items).Cardinality())) == 0 {
		return _dafny.Companion_Sequence_.Concatenate(_0___accumulator, _dafny.SeqOf())
	} else {
		_0___accumulator = _dafny.Companion_Sequence_.Concatenate(_0___accumulator, Companion_Default___.CheckHandler((items).Select((i).Uint32()).(JsonVal), treeScripts))
		var _in0 _dafny.Sequence = items
		_ = _in0
		var _in1 _dafny.Set = treeScripts
		_ = _in1
		var _in2 _dafny.Int = (i).Plus(_dafny.One)
		_ = _in2
		items = _in0
		treeScripts = _in1
		i = _in2
		goto TAIL_CALL_START
	}
}
func (_static *CompanionStruct_Default___) ValidMatcherGroup(g JsonVal, validRegexes _dafny.Set, treeScripts _dafny.Set) bool {
	var _pat_let_tv0 = validRegexes
	_ = _pat_let_tv0
	var _pat_let_tv1 = treeScripts
	_ = _pat_let_tv1
	return (((((g).Is_JObj()) && (Companion_Default___.NoDupKeys((g).Dtor_fields()))) && (_dafny.Quantifier(_dafny.IntegerRange(_dafny.Zero, _dafny.IntOfUint32(((g).Dtor_fields()).Cardinality())), true, func(_forall_var_0 _dafny.Int) bool {
		var _0_idx _dafny.Int
		_0_idx = interface{}(_forall_var_0).(_dafny.Int)
		return !(((_0_idx).Sign() != -1) && ((_0_idx).Cmp(_dafny.IntOfUint32(((g).Dtor_fields()).Cardinality())) < 0)) || ((_dafny.Companion_Sequence_.Equal((*(((g).Dtor_fields()).Select((_0_idx).Uint32()).(_dafny.Tuple)).IndexInt(0)).(_dafny.Sequence), _dafny.UnicodeSeqOfUtf8Bytes("matcher"))) || (_dafny.Companion_Sequence_.Equal((*(((g).Dtor_fields()).Select((_0_idx).Uint32()).(_dafny.Tuple)).IndexInt(0)).(_dafny.Sequence), _dafny.UnicodeSeqOfUtf8Bytes("hooks"))))
	}))) && (func(_pat_let3_0 _dafny.Tuple) bool {
		return func(_1_mf _dafny.Tuple) bool {
			return !((*(_1_mf).IndexInt(0)).(bool)) || ((((*(_1_mf).IndexInt(1)).(JsonVal)).Is_JStr()) && (((_dafny.Companion_Sequence_.Equal(((*(_1_mf).IndexInt(1)).(JsonVal)).Dtor_s(), _dafny.UnicodeSeqOfUtf8Bytes("*"))) || (_dafny.Companion_Sequence_.Equal(((*(_1_mf).IndexInt(1)).(JsonVal)).Dtor_s(), _dafny.UnicodeSeqOfUtf8Bytes("")))) || ((_pat_let_tv0).Contains(((*(_1_mf).IndexInt(1)).(JsonVal)).Dtor_s()))))
		}(_pat_let3_0)
	}(Companion_Default___.FindField((g).Dtor_fields(), _dafny.UnicodeSeqOfUtf8Bytes("matcher"))))) && (func(_pat_let4_0 _dafny.Tuple) bool {
		return func(_2_hf _dafny.Tuple) bool {
			return ((((*(_2_hf).IndexInt(0)).(bool)) && (((*(_2_hf).IndexInt(1)).(JsonVal)).Is_JArr())) && ((_dafny.IntOfUint32((((*(_2_hf).IndexInt(1)).(JsonVal)).Dtor_items()).Cardinality())).Sign() == 1)) && (_dafny.Quantifier(_dafny.IntegerRange(_dafny.Zero, _dafny.IntOfUint32((((*(_2_hf).IndexInt(1)).(JsonVal)).Dtor_items()).Cardinality())), true, func(_forall_var_1 _dafny.Int) bool {
				var _3_j _dafny.Int
				_3_j = interface{}(_forall_var_1).(_dafny.Int)
				return !(((_3_j).Sign() != -1) && ((_3_j).Cmp(_dafny.IntOfUint32((((*(_2_hf).IndexInt(1)).(JsonVal)).Dtor_items()).Cardinality())) < 0)) || (Companion_Default___.ValidHandler((((*(_2_hf).IndexInt(1)).(JsonVal)).Dtor_items()).Select((_3_j).Uint32()).(JsonVal), _pat_let_tv1))
			}))
		}(_pat_let4_0)
	}(Companion_Default___.FindField((g).Dtor_fields(), _dafny.UnicodeSeqOfUtf8Bytes("hooks"))))
}
func (_static *CompanionStruct_Default___) AllAllowedGroupKeys(fields _dafny.Sequence, i _dafny.Int) bool {
	if (i).Cmp(_dafny.IntOfUint32((fields).Cardinality())) == 0 {
		return true
	} else {
		return ((_dafny.Companion_Sequence_.Equal((*((fields).Select((i).Uint32()).(_dafny.Tuple)).IndexInt(0)).(_dafny.Sequence), _dafny.UnicodeSeqOfUtf8Bytes("matcher"))) || (_dafny.Companion_Sequence_.Equal((*((fields).Select((i).Uint32()).(_dafny.Tuple)).IndexInt(0)).(_dafny.Sequence), _dafny.UnicodeSeqOfUtf8Bytes("hooks")))) && (Companion_Default___.AllAllowedGroupKeys(fields, (i).Plus(_dafny.One)))
	}
}
func (_static *CompanionStruct_Default___) CheckMatcherGroup(g JsonVal, validRegexes _dafny.Set, treeScripts _dafny.Set) _dafny.Sequence {
	if !((g).Is_JObj()) {
		return _dafny.SeqOf(_dafny.UnicodeSeqOfUtf8Bytes("tool hook entry must be a matcher group object"))
	} else if !(Companion_Default___.CheckNoDupKeys((g).Dtor_fields(), _dafny.Zero)) {
		return _dafny.SeqOf(_dafny.UnicodeSeqOfUtf8Bytes("duplicate key in matcher group"))
	} else if !(Companion_Default___.AllAllowedGroupKeys((g).Dtor_fields(), _dafny.Zero)) {
		return _dafny.SeqOf(_dafny.UnicodeSeqOfUtf8Bytes("unknown key in matcher group"))
	} else {
		var _0_mf _dafny.Tuple = Companion_Default___.FindField((g).Dtor_fields(), _dafny.UnicodeSeqOfUtf8Bytes("matcher"))
		_ = _0_mf
		var _1_mErrs _dafny.Sequence = (func() _dafny.Sequence {
			if ((*(_0_mf).IndexInt(0)).(bool)) && (!((((*(_0_mf).IndexInt(1)).(JsonVal)).Is_JStr()) && (((_dafny.Companion_Sequence_.Equal(((*(_0_mf).IndexInt(1)).(JsonVal)).Dtor_s(), _dafny.UnicodeSeqOfUtf8Bytes("*"))) || (_dafny.Companion_Sequence_.Equal(((*(_0_mf).IndexInt(1)).(JsonVal)).Dtor_s(), _dafny.UnicodeSeqOfUtf8Bytes("")))) || ((validRegexes).Contains(((*(_0_mf).IndexInt(1)).(JsonVal)).Dtor_s()))))) {
				return _dafny.SeqOf(_dafny.UnicodeSeqOfUtf8Bytes("invalid RE2 matcher regex"))
			}
			return _dafny.SeqOf()
		})()
		_ = _1_mErrs
		var _2_hf _dafny.Tuple = Companion_Default___.FindField((g).Dtor_fields(), _dafny.UnicodeSeqOfUtf8Bytes("hooks"))
		_ = _2_hf
		var _3_hErrs _dafny.Sequence = (func() _dafny.Sequence {
			if !((((*(_2_hf).IndexInt(0)).(bool)) && (((*(_2_hf).IndexInt(1)).(JsonVal)).Is_JArr())) && ((_dafny.IntOfUint32((((*(_2_hf).IndexInt(1)).(JsonVal)).Dtor_items()).Cardinality())).Sign() == 1)) {
				return _dafny.SeqOf(_dafny.UnicodeSeqOfUtf8Bytes("matcher group requires non-empty hooks array"))
			}
			return Companion_Default___.CheckHandlerList(((*(_2_hf).IndexInt(1)).(JsonVal)).Dtor_items(), treeScripts, _dafny.Zero)
		})()
		_ = _3_hErrs
		return _dafny.Companion_Sequence_.Concatenate(_1_mErrs, _3_hErrs)
	}
}
func (_static *CompanionStruct_Default___) CheckGroupList(items _dafny.Sequence, validRegexes _dafny.Set, treeScripts _dafny.Set, i _dafny.Int) _dafny.Sequence {
	var _0___accumulator _dafny.Sequence = _dafny.SeqOf()
	_ = _0___accumulator
	goto TAIL_CALL_START
TAIL_CALL_START:
	if (i).Cmp(_dafny.IntOfUint32((items).Cardinality())) == 0 {
		return _dafny.Companion_Sequence_.Concatenate(_0___accumulator, _dafny.SeqOf())
	} else {
		_0___accumulator = _dafny.Companion_Sequence_.Concatenate(_0___accumulator, Companion_Default___.CheckMatcherGroup((items).Select((i).Uint32()).(JsonVal), validRegexes, treeScripts))
		var _in0 _dafny.Sequence = items
		_ = _in0
		var _in1 _dafny.Set = validRegexes
		_ = _in1
		var _in2 _dafny.Set = treeScripts
		_ = _in2
		var _in3 _dafny.Int = (i).Plus(_dafny.One)
		_ = _in3
		items = _in0
		validRegexes = _in1
		treeScripts = _in2
		i = _in3
		goto TAIL_CALL_START
	}
}
func (_static *CompanionStruct_Default___) ValidEventField(ev _dafny.Sequence, v JsonVal, validRegexes _dafny.Set, treeScripts _dafny.Set) bool {
	if _dafny.Companion_Sequence_.Equal(ev, _dafny.UnicodeSeqOfUtf8Bytes("enabled")) {
		return (v).Is_JBool()
	} else if Companion_Default___.IsGroupedToolEvent(ev) {
		return ((v).Is_JArr()) && (_dafny.Quantifier(_dafny.IntegerRange(_dafny.Zero, _dafny.IntOfUint32(((v).Dtor_items()).Cardinality())), true, func(_forall_var_0 _dafny.Int) bool {
			var _0_j _dafny.Int
			_0_j = interface{}(_forall_var_0).(_dafny.Int)
			return !(((_0_j).Sign() != -1) && ((_0_j).Cmp(_dafny.IntOfUint32(((v).Dtor_items()).Cardinality())) < 0)) || (Companion_Default___.ValidMatcherGroup(((v).Dtor_items()).Select((_0_j).Uint32()).(JsonVal), validRegexes, treeScripts))
		}))
	} else if Companion_Default___.IsFlatLifecycleEvent(ev) {
		return ((v).Is_JArr()) && (_dafny.Quantifier(_dafny.IntegerRange(_dafny.Zero, _dafny.IntOfUint32(((v).Dtor_items()).Cardinality())), true, func(_forall_var_1 _dafny.Int) bool {
			var _1_j _dafny.Int
			_1_j = interface{}(_forall_var_1).(_dafny.Int)
			return !(((_1_j).Sign() != -1) && ((_1_j).Cmp(_dafny.IntOfUint32(((v).Dtor_items()).Cardinality())) < 0)) || (Companion_Default___.ValidHandler(((v).Dtor_items()).Select((_1_j).Uint32()).(JsonVal), treeScripts))
		}))
	} else {
		return false
	}
}
func (_static *CompanionStruct_Default___) CheckEventFields(fields _dafny.Sequence, validRegexes _dafny.Set, treeScripts _dafny.Set, i _dafny.Int) _dafny.Sequence {
	var _0___accumulator _dafny.Sequence = _dafny.SeqOf()
	_ = _0___accumulator
	goto TAIL_CALL_START
TAIL_CALL_START:
	if (i).Cmp(_dafny.IntOfUint32((fields).Cardinality())) == 0 {
		return _dafny.Companion_Sequence_.Concatenate(_0___accumulator, _dafny.SeqOf())
	} else {
		var _1_ev _dafny.Sequence = (*((fields).Select((i).Uint32()).(_dafny.Tuple)).IndexInt(0)).(_dafny.Sequence)
		_ = _1_ev
		var _2_v JsonVal = (*((fields).Select((i).Uint32()).(_dafny.Tuple)).IndexInt(1)).(JsonVal)
		_ = _2_v
		var _3_curErrs _dafny.Sequence = (func() _dafny.Sequence {
			if _dafny.Companion_Sequence_.Equal(_1_ev, _dafny.UnicodeSeqOfUtf8Bytes("enabled")) {
				return (func() _dafny.Sequence {
					if (_2_v).Is_JBool() {
						return _dafny.SeqOf()
					}
					return _dafny.SeqOf(_dafny.UnicodeSeqOfUtf8Bytes("enabled must be boolean"))
				})()
			}
			return (func() _dafny.Sequence {
				if Companion_Default___.IsGroupedToolEvent(_1_ev) {
					return (func() _dafny.Sequence {
						if (_2_v).Is_JArr() {
							return Companion_Default___.CheckGroupList((_2_v).Dtor_items(), validRegexes, treeScripts, _dafny.Zero)
						}
						return _dafny.SeqOf(_dafny.Companion_Sequence_.Concatenate(_1_ev, _dafny.UnicodeSeqOfUtf8Bytes(" must map to a list of matcher groups")))
					})()
				}
				return (func() _dafny.Sequence {
					if Companion_Default___.IsFlatLifecycleEvent(_1_ev) {
						return (func() _dafny.Sequence {
							if (_2_v).Is_JArr() {
								return Companion_Default___.CheckHandlerList((_2_v).Dtor_items(), treeScripts, _dafny.Zero)
							}
							return _dafny.SeqOf(_dafny.Companion_Sequence_.Concatenate(_1_ev, _dafny.UnicodeSeqOfUtf8Bytes(" must map to a flat list of handlers")))
						})()
					}
					return _dafny.SeqOf(_dafny.Companion_Sequence_.Concatenate(_dafny.UnicodeSeqOfUtf8Bytes("unknown hook event: "), _1_ev))
				})()
			})()
		})()
		_ = _3_curErrs
		_0___accumulator = _dafny.Companion_Sequence_.Concatenate(_0___accumulator, _3_curErrs)
		var _in0 _dafny.Sequence = fields
		_ = _in0
		var _in1 _dafny.Set = validRegexes
		_ = _in1
		var _in2 _dafny.Set = treeScripts
		_ = _in2
		var _in3 _dafny.Int = (i).Plus(_dafny.One)
		_ = _in3
		fields = _in0
		validRegexes = _in1
		treeScripts = _in2
		i = _in3
		goto TAIL_CALL_START
	}
}
func (_static *CompanionStruct_Default___) ValidNamedHook(hookName _dafny.Sequence, spec JsonVal, validRegexes _dafny.Set, treeScripts _dafny.Set) bool {
	return ((((Companion_Default___.ValidHookName(hookName)) && (!(Companion_Default___.HasReservedPrefix(hookName)))) && ((spec).Is_JObj())) && (Companion_Default___.NoDupKeys((spec).Dtor_fields()))) && (_dafny.Quantifier(_dafny.IntegerRange(_dafny.Zero, _dafny.IntOfUint32(((spec).Dtor_fields()).Cardinality())), true, func(_forall_var_0 _dafny.Int) bool {
		var _0_j _dafny.Int
		_0_j = interface{}(_forall_var_0).(_dafny.Int)
		return !(((_0_j).Sign() != -1) && ((_0_j).Cmp(_dafny.IntOfUint32(((spec).Dtor_fields()).Cardinality())) < 0)) || (Companion_Default___.ValidEventField((*(((spec).Dtor_fields()).Select((_0_j).Uint32()).(_dafny.Tuple)).IndexInt(0)).(_dafny.Sequence), (*(((spec).Dtor_fields()).Select((_0_j).Uint32()).(_dafny.Tuple)).IndexInt(1)).(JsonVal), validRegexes, treeScripts))
	}))
}
func (_static *CompanionStruct_Default___) CheckNamedHooks(entries _dafny.Sequence, validRegexes _dafny.Set, treeScripts _dafny.Set, i _dafny.Int) _dafny.Sequence {
	var _0___accumulator _dafny.Sequence = _dafny.SeqOf()
	_ = _0___accumulator
	goto TAIL_CALL_START
TAIL_CALL_START:
	if (i).Cmp(_dafny.IntOfUint32((entries).Cardinality())) == 0 {
		return _dafny.Companion_Sequence_.Concatenate(_0___accumulator, _dafny.SeqOf())
	} else {
		var _1_hname _dafny.Sequence = (*((entries).Select((i).Uint32()).(_dafny.Tuple)).IndexInt(0)).(_dafny.Sequence)
		_ = _1_hname
		var _2_spec JsonVal = (*((entries).Select((i).Uint32()).(_dafny.Tuple)).IndexInt(1)).(JsonVal)
		_ = _2_spec
		var _3_nameErrs _dafny.Sequence = (func() _dafny.Sequence {
			if !(Companion_Default___.ValidHookName(_1_hname)) {
				return _dafny.SeqOf(_dafny.Companion_Sequence_.Concatenate(_dafny.UnicodeSeqOfUtf8Bytes("invalid hook name: "), _1_hname))
			}
			return (func() _dafny.Sequence {
				if Companion_Default___.HasReservedPrefix(_1_hname) {
					return _dafny.SeqOf(_dafny.Companion_Sequence_.Concatenate(_dafny.UnicodeSeqOfUtf8Bytes("hook name uses reserved harness2- prefix: "), _1_hname))
				}
				return _dafny.SeqOf()
			})()
		})()
		_ = _3_nameErrs
		var _4_specErrs _dafny.Sequence = (func() _dafny.Sequence {
			if !((_2_spec).Is_JObj()) {
				return _dafny.SeqOf(_dafny.Companion_Sequence_.Concatenate(_dafny.UnicodeSeqOfUtf8Bytes("hook spec must be a JSON object: "), _1_hname))
			}
			return (func() _dafny.Sequence {
				if !(Companion_Default___.CheckNoDupKeys((_2_spec).Dtor_fields(), _dafny.Zero)) {
					return _dafny.SeqOf(_dafny.Companion_Sequence_.Concatenate(_dafny.UnicodeSeqOfUtf8Bytes("duplicate event key in hook: "), _1_hname))
				}
				return Companion_Default___.CheckEventFields((_2_spec).Dtor_fields(), validRegexes, treeScripts, _dafny.Zero)
			})()
		})()
		_ = _4_specErrs
		_0___accumulator = _dafny.Companion_Sequence_.Concatenate(_0___accumulator, _dafny.Companion_Sequence_.Concatenate(_3_nameErrs, _4_specErrs))
		var _in0 _dafny.Sequence = entries
		_ = _in0
		var _in1 _dafny.Set = validRegexes
		_ = _in1
		var _in2 _dafny.Set = treeScripts
		_ = _in2
		var _in3 _dafny.Int = (i).Plus(_dafny.One)
		_ = _in3
		entries = _in0
		validRegexes = _in1
		treeScripts = _in2
		i = _in3
		goto TAIL_CALL_START
	}
}
func (_static *CompanionStruct_Default___) ValidateAgyHooks(doc JsonVal, validRegexes _dafny.Set, treeScripts _dafny.Set) _dafny.Sequence {
	var errs _dafny.Sequence = _dafny.EmptySeq
	_ = errs
	if (!((doc).Is_JObj())) || ((_dafny.IntOfUint32(((doc).Dtor_fields()).Cardinality())).Sign() == 0) {
		errs = _dafny.SeqOf(_dafny.UnicodeSeqOfUtf8Bytes("hooks.json must be a non-empty JSON object of named hooks"))
	} else if !(Companion_Default___.CheckNoDupKeys((doc).Dtor_fields(), _dafny.Zero)) {
		errs = _dafny.SeqOf(_dafny.UnicodeSeqOfUtf8Bytes("hooks.json contains duplicate top-level hook names"))
	} else {
		errs = Companion_Default___.CheckNamedHooks((doc).Dtor_fields(), validRegexes, treeScripts, _dafny.Zero)
	}
	return errs
}

// End of class Default__

// Definition of datatype JsonVal
type JsonVal struct {
	Data_JsonVal_
}

func (_this JsonVal) Get_() Data_JsonVal_ {
	return _this.Data_JsonVal_
}

type Data_JsonVal_ interface {
	isJsonVal()
}

type CompanionStruct_JsonVal_ struct {
}

var Companion_JsonVal_ = CompanionStruct_JsonVal_{}

type JsonVal_JNull struct {
}

func (JsonVal_JNull) isJsonVal() {}

func (CompanionStruct_JsonVal_) Create_JNull_() JsonVal {
	return JsonVal{JsonVal_JNull{}}
}

func (_this JsonVal) Is_JNull() bool {
	_, ok := _this.Get_().(JsonVal_JNull)
	return ok
}

type JsonVal_JBool struct {
	B bool
}

func (JsonVal_JBool) isJsonVal() {}

func (CompanionStruct_JsonVal_) Create_JBool_(B bool) JsonVal {
	return JsonVal{JsonVal_JBool{B}}
}

func (_this JsonVal) Is_JBool() bool {
	_, ok := _this.Get_().(JsonVal_JBool)
	return ok
}

type JsonVal_JInt struct {
	N _dafny.Int
}

func (JsonVal_JInt) isJsonVal() {}

func (CompanionStruct_JsonVal_) Create_JInt_(N _dafny.Int) JsonVal {
	return JsonVal{JsonVal_JInt{N}}
}

func (_this JsonVal) Is_JInt() bool {
	_, ok := _this.Get_().(JsonVal_JInt)
	return ok
}

type JsonVal_JStr struct {
	S _dafny.Sequence
}

func (JsonVal_JStr) isJsonVal() {}

func (CompanionStruct_JsonVal_) Create_JStr_(S _dafny.Sequence) JsonVal {
	return JsonVal{JsonVal_JStr{S}}
}

func (_this JsonVal) Is_JStr() bool {
	_, ok := _this.Get_().(JsonVal_JStr)
	return ok
}

type JsonVal_JArr struct {
	Items _dafny.Sequence
}

func (JsonVal_JArr) isJsonVal() {}

func (CompanionStruct_JsonVal_) Create_JArr_(Items _dafny.Sequence) JsonVal {
	return JsonVal{JsonVal_JArr{Items}}
}

func (_this JsonVal) Is_JArr() bool {
	_, ok := _this.Get_().(JsonVal_JArr)
	return ok
}

type JsonVal_JObj struct {
	Fields _dafny.Sequence
}

func (JsonVal_JObj) isJsonVal() {}

func (CompanionStruct_JsonVal_) Create_JObj_(Fields _dafny.Sequence) JsonVal {
	return JsonVal{JsonVal_JObj{Fields}}
}

func (_this JsonVal) Is_JObj() bool {
	_, ok := _this.Get_().(JsonVal_JObj)
	return ok
}

func (CompanionStruct_JsonVal_) Default() JsonVal {
	return Companion_JsonVal_.Create_JNull_()
}

func (_this JsonVal) Dtor_b() bool {
	return _this.Get_().(JsonVal_JBool).B
}

func (_this JsonVal) Dtor_n() _dafny.Int {
	return _this.Get_().(JsonVal_JInt).N
}

func (_this JsonVal) Dtor_s() _dafny.Sequence {
	return _this.Get_().(JsonVal_JStr).S
}

func (_this JsonVal) Dtor_items() _dafny.Sequence {
	return _this.Get_().(JsonVal_JArr).Items
}

func (_this JsonVal) Dtor_fields() _dafny.Sequence {
	return _this.Get_().(JsonVal_JObj).Fields
}

func (_this JsonVal) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case JsonVal_JNull:
		{
			return "HooksSpec.JsonVal.JNull"
		}
	case JsonVal_JBool:
		{
			return "HooksSpec.JsonVal.JBool" + "(" + _dafny.String(data.B) + ")"
		}
	case JsonVal_JInt:
		{
			return "HooksSpec.JsonVal.JInt" + "(" + _dafny.String(data.N) + ")"
		}
	case JsonVal_JStr:
		{
			return "HooksSpec.JsonVal.JStr" + "(" + data.S.VerbatimString(true) + ")"
		}
	case JsonVal_JArr:
		{
			return "HooksSpec.JsonVal.JArr" + "(" + _dafny.String(data.Items) + ")"
		}
	case JsonVal_JObj:
		{
			return "HooksSpec.JsonVal.JObj" + "(" + _dafny.String(data.Fields) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this JsonVal) Equals(other JsonVal) bool {
	switch data1 := _this.Get_().(type) {
	case JsonVal_JNull:
		{
			_, ok := other.Get_().(JsonVal_JNull)
			return ok
		}
	case JsonVal_JBool:
		{
			data2, ok := other.Get_().(JsonVal_JBool)
			return ok && data1.B == data2.B
		}
	case JsonVal_JInt:
		{
			data2, ok := other.Get_().(JsonVal_JInt)
			return ok && data1.N.Cmp(data2.N) == 0
		}
	case JsonVal_JStr:
		{
			data2, ok := other.Get_().(JsonVal_JStr)
			return ok && data1.S.Equals(data2.S)
		}
	case JsonVal_JArr:
		{
			data2, ok := other.Get_().(JsonVal_JArr)
			return ok && data1.Items.Equals(data2.Items)
		}
	case JsonVal_JObj:
		{
			data2, ok := other.Get_().(JsonVal_JObj)
			return ok && data1.Fields.Equals(data2.Fields)
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this JsonVal) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(JsonVal)
	return ok && _this.Equals(typed)
}

func Type_JsonVal_() _dafny.TypeDescriptor {
	return type_JsonVal_{}
}

type type_JsonVal_ struct {
}

func (_this type_JsonVal_) Default() interface{} {
	return Companion_JsonVal_.Default()
}

func (_this type_JsonVal_) String() string {
	return "HooksSpec.JsonVal"
}
func (_this JsonVal) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = JsonVal{}

// End of datatype JsonVal
