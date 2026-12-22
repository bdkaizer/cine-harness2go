//go:build oracle

// Package PathNorm
// Dafny module PathNorm compiled into Go

package PathNorm

import (
	m__System "github.com/bdkaizer/cine-harness2go/internal/oracle/System_"
	_dafny "github.com/bdkaizer/cine-harness2go/internal/oracle/dafny"
	os "os"
)

var _ = os.Args
var _ _dafny.Dummy__
var _ m__System.Dummy__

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
	return "PathNorm.Default__"
}
func (_this *Default__) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = &Default__{}

func (_static *CompanionStruct_Default___) IsWs(c _dafny.CodePoint) bool {
	return ((((c) == (_dafny.CodePoint(' '))) || ((c) == (_dafny.CodePoint('\t')))) || ((c) == (_dafny.CodePoint('\n')))) || ((c) == (_dafny.CodePoint('\r')))
}
func (_static *CompanionStruct_Default___) NoOuterWs(s _dafny.Sequence) bool {
	return ((_dafny.IntOfUint32((s).Cardinality())).Sign() == 0) || ((!(Companion_Default___.IsWs((s).Select(0).(_dafny.CodePoint)))) && (!(Companion_Default___.IsWs((s).Select(((_dafny.IntOfUint32((s).Cardinality())).Minus(_dafny.One)).Uint32()).(_dafny.CodePoint)))))
}
func (_static *CompanionStruct_Default___) NoBackslash(s _dafny.Sequence) bool {
	return _dafny.Quantifier(_dafny.IntegerRange(_dafny.Zero, _dafny.IntOfUint32((s).Cardinality())), true, func(_forall_var_0 _dafny.Int) bool {
		var _0_i _dafny.Int
		_0_i = interface{}(_forall_var_0).(_dafny.Int)
		return !(((_0_i).Sign() != -1) && ((_0_i).Cmp(_dafny.IntOfUint32((s).Cardinality())) < 0)) || (((s).Select((_0_i).Uint32()).(_dafny.CodePoint)) != (_dafny.CodePoint('\\')) /* dircomp */)
	})
}
func (_static *CompanionStruct_Default___) NoLeadingOrTrailingSlash(s _dafny.Sequence) bool {
	return ((_dafny.IntOfUint32((s).Cardinality())).Sign() == 0) || ((((s).Select(0).(_dafny.CodePoint)) != (_dafny.CodePoint('/')) /* dircomp */) && (((s).Select(((_dafny.IntOfUint32((s).Cardinality())).Minus(_dafny.One)).Uint32()).(_dafny.CodePoint)) != (_dafny.CodePoint('/')) /* dircomp */))
}
func (_static *CompanionStruct_Default___) StartsWithDotSlash(s _dafny.Sequence) bool {
	return ((_dafny.IntOfUint32((s).Cardinality())).Cmp(_dafny.IntOfInt64(2)) >= 0) && (_dafny.Companion_Sequence_.Equal((s).Take(2), _dafny.UnicodeSeqOfUtf8Bytes("./")))
}
func (_static *CompanionStruct_Default___) TrimLeftWs(s _dafny.Sequence) _dafny.Sequence {
	goto TAIL_CALL_START
TAIL_CALL_START:
	if ((_dafny.IntOfUint32((s).Cardinality())).Sign() == 1) && (Companion_Default___.IsWs((s).Select(0).(_dafny.CodePoint))) {
		var _in0 _dafny.Sequence = (s).Drop(1)
		_ = _in0
		s = _in0
		goto TAIL_CALL_START
	} else {
		return s
	}
}
func (_static *CompanionStruct_Default___) TrimRightWs(s _dafny.Sequence) _dafny.Sequence {
	goto TAIL_CALL_START
TAIL_CALL_START:
	if ((_dafny.IntOfUint32((s).Cardinality())).Sign() == 1) && (Companion_Default___.IsWs((s).Select(((_dafny.IntOfUint32((s).Cardinality())).Minus(_dafny.One)).Uint32()).(_dafny.CodePoint))) {
		var _in0 _dafny.Sequence = (s).Take(((_dafny.IntOfUint32((s).Cardinality())).Minus(_dafny.One)).Uint32())
		_ = _in0
		s = _in0
		goto TAIL_CALL_START
	} else {
		return s
	}
}
func (_static *CompanionStruct_Default___) TrimWs(s _dafny.Sequence) _dafny.Sequence {
	return Companion_Default___.TrimRightWs(Companion_Default___.TrimLeftWs(s))
}
func (_static *CompanionStruct_Default___) BackslashToSlash(s _dafny.Sequence) _dafny.Sequence {
	var _0___accumulator _dafny.Sequence = _dafny.SeqOf()
	_ = _0___accumulator
	goto TAIL_CALL_START
TAIL_CALL_START:
	if (_dafny.IntOfUint32((s).Cardinality())).Sign() == 0 {
		return _dafny.Companion_Sequence_.Concatenate(_0___accumulator, _dafny.UnicodeSeqOfUtf8Bytes(""))
	} else {
		var _1_head _dafny.CodePoint = (func() _dafny.CodePoint {
			if ((s).Select(0).(_dafny.CodePoint)) == (_dafny.CodePoint('\\')) {
				return _dafny.CodePoint('/')
			}
			return (s).Select(0).(_dafny.CodePoint)
		})()
		_ = _1_head
		_0___accumulator = _dafny.Companion_Sequence_.Concatenate(_0___accumulator, _dafny.SeqOf(_1_head))
		var _in0 _dafny.Sequence = (s).Drop(1)
		_ = _in0
		s = _in0
		goto TAIL_CALL_START
	}
}
func (_static *CompanionStruct_Default___) DotDotAt(s _dafny.Sequence, i _dafny.Int) bool {
	return ((((((i).Sign() != -1) && (((i).Plus(_dafny.IntOfInt64(2))).Cmp(_dafny.IntOfUint32((s).Cardinality())) <= 0)) && (((s).Select((i).Uint32()).(_dafny.CodePoint)) == (_dafny.CodePoint('.')))) && (((s).Select(((i).Plus(_dafny.One)).Uint32()).(_dafny.CodePoint)) == (_dafny.CodePoint('.')))) && (((i).Sign() == 0) || (((s).Select(((i).Minus(_dafny.One)).Uint32()).(_dafny.CodePoint)) == (_dafny.CodePoint('/'))))) && ((((i).Plus(_dafny.IntOfInt64(2))).Cmp(_dafny.IntOfUint32((s).Cardinality())) == 0) || (((s).Select(((i).Plus(_dafny.IntOfInt64(2))).Uint32()).(_dafny.CodePoint)) == (_dafny.CodePoint('/'))))
}
func (_static *CompanionStruct_Default___) HasDotDotSegment(s _dafny.Sequence) bool {
	return _dafny.Quantifier(_dafny.IntegerRange(_dafny.Zero, (_dafny.IntOfUint32((s).Cardinality())).Plus(_dafny.One)), false, func(_exists_var_0 _dafny.Int) bool {
		var _0_i _dafny.Int
		_0_i = interface{}(_exists_var_0).(_dafny.Int)
		return (((_0_i).Sign() != -1) && ((_0_i).Cmp(_dafny.IntOfUint32((s).Cardinality())) <= 0)) && (Companion_Default___.DotDotAt(s, _0_i))
	})
}
func (_static *CompanionStruct_Default___) HasDotDotCheck(s _dafny.Sequence, i _dafny.Int) bool {
	if ((i).Plus(_dafny.IntOfInt64(2))).Cmp(_dafny.IntOfUint32((s).Cardinality())) > 0 {
		return false
	} else {
		return (Companion_Default___.DotDotAt(s, i)) || (Companion_Default___.HasDotDotCheck(s, (i).Plus(_dafny.One)))
	}
}
func (_static *CompanionStruct_Default___) StripLeadingDotSlash(s _dafny.Sequence) _dafny.Sequence {
	goto TAIL_CALL_START
TAIL_CALL_START:
	if ((_dafny.IntOfUint32((s).Cardinality())).Cmp(_dafny.IntOfInt64(2)) >= 0) && (_dafny.Companion_Sequence_.Equal((s).Take(2), _dafny.UnicodeSeqOfUtf8Bytes("./"))) {
		var _in0 _dafny.Sequence = (s).Drop(2)
		_ = _in0
		s = _in0
		goto TAIL_CALL_START
	} else {
		return s
	}
}
func (_static *CompanionStruct_Default___) TrimLeftSlash(s _dafny.Sequence) _dafny.Sequence {
	goto TAIL_CALL_START
TAIL_CALL_START:
	if ((_dafny.IntOfUint32((s).Cardinality())).Sign() == 1) && (((s).Select(0).(_dafny.CodePoint)) == (_dafny.CodePoint('/'))) {
		var _in0 _dafny.Sequence = (s).Drop(1)
		_ = _in0
		s = _in0
		goto TAIL_CALL_START
	} else {
		return s
	}
}
func (_static *CompanionStruct_Default___) TrimRightSlash(s _dafny.Sequence) _dafny.Sequence {
	goto TAIL_CALL_START
TAIL_CALL_START:
	if ((_dafny.IntOfUint32((s).Cardinality())).Sign() == 1) && (((s).Select(((_dafny.IntOfUint32((s).Cardinality())).Minus(_dafny.One)).Uint32()).(_dafny.CodePoint)) == (_dafny.CodePoint('/'))) {
		var _in0 _dafny.Sequence = (s).Take(((_dafny.IntOfUint32((s).Cardinality())).Minus(_dafny.One)).Uint32())
		_ = _in0
		s = _in0
		goto TAIL_CALL_START
	} else {
		return s
	}
}
func (_static *CompanionStruct_Default___) TrimSlashes(s _dafny.Sequence) _dafny.Sequence {
	return Companion_Default___.TrimRightSlash(Companion_Default___.TrimLeftSlash(s))
}
func (_static *CompanionStruct_Default___) PreClean(raw _dafny.Sequence) _dafny.Sequence {
	return Companion_Default___.BackslashToSlash(Companion_Default___.TrimWs(raw))
}
func (_static *CompanionStruct_Default___) NormalizeRelLoop(r _dafny.Sequence) NormResult {
	goto TAIL_CALL_START
TAIL_CALL_START:
	var _0_r0 _dafny.Sequence = Companion_Default___.TrimWs(r)
	_ = _0_r0
	if (((_dafny.IntOfUint32((_0_r0).Cardinality())).Sign() == 1) && (((_0_r0).Select(0).(_dafny.CodePoint)) == (_dafny.CodePoint('/')))) || (Companion_Default___.HasDotDotCheck(_0_r0, _dafny.Zero)) {
		return Companion_NormResult_.Create_NormErr_(_dafny.Companion_Sequence_.Concatenate(_dafny.UnicodeSeqOfUtf8Bytes("path escapes the harness: "), r))
	} else {
		var _1_r1 _dafny.Sequence = Companion_Default___.StripLeadingDotSlash(_0_r0)
		_ = _1_r1
		var _2_r2 _dafny.Sequence = Companion_Default___.TrimSlashes(_1_r1)
		_ = _2_r2
		if _dafny.Companion_Sequence_.Equal(_2_r2, r) {
			return Companion_NormResult_.Create_NormOk_(_2_r2)
		} else {
			var _in0 _dafny.Sequence = _2_r2
			_ = _in0
			r = _in0
			goto TAIL_CALL_START
		}
	}
}
func (_static *CompanionStruct_Default___) NormalizeRelPure(raw _dafny.Sequence) NormResult {
	return Companion_Default___.NormalizeRelLoop(Companion_Default___.BackslashToSlash(raw))
}
func (_static *CompanionStruct_Default___) NormalizeRel(raw _dafny.Sequence) NormResult {
	var res NormResult = Companion_NormResult_.Default()
	_ = res
	res = Companion_Default___.NormalizeRelPure(raw)
	return res
}

// End of class Default__

// Definition of datatype NormResult
type NormResult struct {
	Data_NormResult_
}

func (_this NormResult) Get_() Data_NormResult_ {
	return _this.Data_NormResult_
}

type Data_NormResult_ interface {
	isNormResult()
}

type CompanionStruct_NormResult_ struct {
}

var Companion_NormResult_ = CompanionStruct_NormResult_{}

type NormResult_NormOk struct {
	Val _dafny.Sequence
}

func (NormResult_NormOk) isNormResult() {}

func (CompanionStruct_NormResult_) Create_NormOk_(Val _dafny.Sequence) NormResult {
	return NormResult{NormResult_NormOk{Val}}
}

func (_this NormResult) Is_NormOk() bool {
	_, ok := _this.Get_().(NormResult_NormOk)
	return ok
}

type NormResult_NormErr struct {
	Msg _dafny.Sequence
}

func (NormResult_NormErr) isNormResult() {}

func (CompanionStruct_NormResult_) Create_NormErr_(Msg _dafny.Sequence) NormResult {
	return NormResult{NormResult_NormErr{Msg}}
}

func (_this NormResult) Is_NormErr() bool {
	_, ok := _this.Get_().(NormResult_NormErr)
	return ok
}

func (CompanionStruct_NormResult_) Default() NormResult {
	return Companion_NormResult_.Create_NormOk_(_dafny.EmptySeq)
}

func (_this NormResult) Dtor_val() _dafny.Sequence {
	return _this.Get_().(NormResult_NormOk).Val
}

func (_this NormResult) Dtor_msg() _dafny.Sequence {
	return _this.Get_().(NormResult_NormErr).Msg
}

func (_this NormResult) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case NormResult_NormOk:
		{
			return "PathNorm.NormResult.NormOk" + "(" + data.Val.VerbatimString(true) + ")"
		}
	case NormResult_NormErr:
		{
			return "PathNorm.NormResult.NormErr" + "(" + data.Msg.VerbatimString(true) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this NormResult) Equals(other NormResult) bool {
	switch data1 := _this.Get_().(type) {
	case NormResult_NormOk:
		{
			data2, ok := other.Get_().(NormResult_NormOk)
			return ok && data1.Val.Equals(data2.Val)
		}
	case NormResult_NormErr:
		{
			data2, ok := other.Get_().(NormResult_NormErr)
			return ok && data1.Msg.Equals(data2.Msg)
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this NormResult) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(NormResult)
	return ok && _this.Equals(typed)
}

func Type_NormResult_() _dafny.TypeDescriptor {
	return type_NormResult_{}
}

type type_NormResult_ struct {
}

func (_this type_NormResult_) Default() interface{} {
	return Companion_NormResult_.Default()
}

func (_this type_NormResult_) String() string {
	return "PathNorm.NormResult"
}
func (_this NormResult) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = NormResult{}

// End of datatype NormResult
