//go:build oracle

// Package SelectionSpec
// Dafny module SelectionSpec compiled into Go

package SelectionSpec

import (
	m_HooksSpec "github.com/bdkaizer/cine-harness2go/internal/oracle/HooksSpec"
	m_LedgerSpec "github.com/bdkaizer/cine-harness2go/internal/oracle/LedgerSpec"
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
var _ m_HooksSpec.Dummy__
var _ m_LedgerSpec.Dummy__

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
	return "SelectionSpec.Default__"
}
func (_this *Default__) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = &Default__{}

func (_static *CompanionStruct_Default___) EligibleDeliverable(c CandidateInput) bool {
	return (((c).Dtor_ok()) && ((c).Dtor_delivered())) && ((c).Dtor_textNonBlank())
}
func (_static *CompanionStruct_Default___) EligibleTrajectory(c CandidateInput) bool {
	return ((c).Dtor_ok()) && ((c).Dtor_trajNonBlank())
}
func (_static *CompanionStruct_Default___) Eligible(c CandidateInput) bool {
	return Companion_Default___.EligibleDeliverable(c)
}
func (_static *CompanionStruct_Default___) CandLabels(cands _dafny.Sequence) _dafny.Sequence {
	var _0___accumulator _dafny.Sequence = _dafny.SeqOf()
	_ = _0___accumulator
	goto TAIL_CALL_START
TAIL_CALL_START:
	if (_dafny.IntOfUint32((cands).Cardinality())).Sign() == 0 {
		return _dafny.Companion_Sequence_.Concatenate(_dafny.SeqOf(), _0___accumulator)
	} else {
		_0___accumulator = _dafny.Companion_Sequence_.Concatenate(_dafny.SeqOf(((cands).Select(((_dafny.IntOfUint32((cands).Cardinality())).Minus(_dafny.One)).Uint32()).(CandidateInput)).Dtor_lbl()), _0___accumulator)
		var _in0 _dafny.Sequence = (cands).Take(((_dafny.IntOfUint32((cands).Cardinality())).Minus(_dafny.One)).Uint32())
		_ = _in0
		cands = _in0
		goto TAIL_CALL_START
	}
}
func (_static *CompanionStruct_Default___) NoDupStrings(xs _dafny.Sequence) bool {
	return _dafny.Quantifier(_dafny.IntegerRange(_dafny.Zero, _dafny.IntOfUint32((xs).Cardinality())), true, func(_forall_var_0 _dafny.Int) bool {
		var _0_i _dafny.Int
		_0_i = interface{}(_forall_var_0).(_dafny.Int)
		return _dafny.Quantifier(_dafny.IntegerRange((_0_i).Plus(_dafny.One), _dafny.IntOfUint32((xs).Cardinality())), true, func(_forall_var_1 _dafny.Int) bool {
			var _1_j _dafny.Int
			_1_j = interface{}(_forall_var_1).(_dafny.Int)
			return !((((_0_i).Sign() != -1) && ((_0_i).Cmp(_1_j) < 0)) && ((_1_j).Cmp(_dafny.IntOfUint32((xs).Cardinality())) < 0)) || (!_dafny.Companion_Sequence_.Equal((xs).Select((_0_i).Uint32()).(_dafny.Sequence), (xs).Select((_1_j).Uint32()).(_dafny.Sequence)))
		})
	})
}
func (_static *CompanionStruct_Default___) BuildPool(cands _dafny.Sequence, stateDeliverable bool) (_dafny.Sequence, _dafny.Sequence, EvidenceKind) {
	var pool _dafny.Sequence = _dafny.EmptySeq
	_ = pool
	var dropped _dafny.Sequence = _dafny.EmptySeq
	_ = dropped
	var evidence EvidenceKind = Companion_EvidenceKind_.Default()
	_ = evidence
	pool = _dafny.SeqOf()
	dropped = _dafny.SeqOf()
	evidence = Companion_EvidenceKind_.Create_EvDeliverable_()
	var _0_i _dafny.Int
	_ = _0_i
	_0_i = _dafny.Zero
	for (_0_i).Cmp(_dafny.IntOfUint32((cands).Cardinality())) < 0 {
		var _1_c CandidateInput
		_ = _1_c
		_1_c = (cands).Select((_0_i).Uint32()).(CandidateInput)
		if Companion_Default___.EligibleDeliverable(_1_c) {
			pool = _dafny.Companion_Sequence_.Concatenate(pool, _dafny.SeqOf((_1_c).Dtor_lbl()))
		} else {
			dropped = _dafny.Companion_Sequence_.Concatenate(dropped, _dafny.SeqOf((_1_c).Dtor_lbl()))
		}
		_0_i = (_0_i).Plus(_dafny.One)
	}
	if (((_dafny.IntOfUint32((pool).Cardinality())).Sign() == 0) && ((_dafny.IntOfUint32((cands).Cardinality())).Sign() == 1)) && (stateDeliverable) {
		var _2_tPool _dafny.Sequence
		_ = _2_tPool
		_2_tPool = _dafny.SeqOf()
		var _3_tDropped _dafny.Sequence
		_ = _3_tDropped
		_3_tDropped = _dafny.SeqOf()
		var _4_j _dafny.Int
		_ = _4_j
		_4_j = _dafny.Zero
		for (_4_j).Cmp(_dafny.IntOfUint32((cands).Cardinality())) < 0 {
			var _5_c CandidateInput
			_ = _5_c
			_5_c = (cands).Select((_4_j).Uint32()).(CandidateInput)
			if Companion_Default___.EligibleTrajectory(_5_c) {
				_2_tPool = _dafny.Companion_Sequence_.Concatenate(_2_tPool, _dafny.SeqOf((_5_c).Dtor_lbl()))
			} else {
				_3_tDropped = _dafny.Companion_Sequence_.Concatenate(_3_tDropped, _dafny.SeqOf((_5_c).Dtor_lbl()))
			}
			_4_j = (_4_j).Plus(_dafny.One)
		}
		if (_dafny.IntOfUint32((_2_tPool).Cardinality())).Sign() == 1 {
			pool = _2_tPool
			dropped = _3_tDropped
			evidence = Companion_EvidenceKind_.Create_EvTrajectory_()
		}
	}
	return pool, dropped, evidence
}
func (_static *CompanionStruct_Default___) IsWs(c _dafny.CodePoint) bool {
	return ((((c) == (_dafny.CodePoint(' '))) || ((c) == (_dafny.CodePoint('\t')))) || ((c) == (_dafny.CodePoint('\n')))) || ((c) == (_dafny.CodePoint('\r')))
}
func (_static *CompanionStruct_Default___) IsIdChar(c _dafny.CodePoint) bool {
	return ((((((_dafny.CodePoint('A')) <= (c)) && ((c) <= (_dafny.CodePoint('Z')))) || (((_dafny.CodePoint('a')) <= (c)) && ((c) <= (_dafny.CodePoint('z'))))) || (((_dafny.CodePoint('0')) <= (c)) && ((c) <= (_dafny.CodePoint('9'))))) || ((c) == (_dafny.CodePoint('_')))) || ((c) == (_dafny.CodePoint('-')))
}
func (_static *CompanionStruct_Default___) SkipWs(s _dafny.Sequence, pos _dafny.Int) _dafny.Int {
	goto TAIL_CALL_START
TAIL_CALL_START:
	if ((pos).Cmp(_dafny.IntOfUint32((s).Cardinality())) < 0) && (Companion_Default___.IsWs((s).Select((pos).Uint32()).(_dafny.CodePoint))) {
		var _in0 _dafny.Sequence = s
		_ = _in0
		var _in1 _dafny.Int = (pos).Plus(_dafny.One)
		_ = _in1
		s = _in0
		pos = _in1
		goto TAIL_CALL_START
	} else {
		return pos
	}
}
func (_static *CompanionStruct_Default___) ScanIdEnd(s _dafny.Sequence, pos _dafny.Int) _dafny.Int {
	goto TAIL_CALL_START
TAIL_CALL_START:
	if ((pos).Cmp(_dafny.IntOfUint32((s).Cardinality())) < 0) && (Companion_Default___.IsIdChar((s).Select((pos).Uint32()).(_dafny.CodePoint))) {
		var _in0 _dafny.Sequence = s
		_ = _in0
		var _in1 _dafny.Int = (pos).Plus(_dafny.One)
		_ = _in1
		s = _in0
		pos = _in1
		goto TAIL_CALL_START
	} else {
		return pos
	}
}
func (_static *CompanionStruct_Default___) ExtractFirstChoiceId(reply _dafny.Sequence, pos _dafny.Int) Option {
	goto TAIL_CALL_START
TAIL_CALL_START:
	if ((pos).Plus(_dafny.IntOfInt64(9))).Cmp(_dafny.IntOfUint32((reply).Cardinality())) > 0 {
		return Companion_Option_.Create_None_()
	} else if _dafny.Companion_Sequence_.Equal((reply).Subsequence((pos).Uint32(), ((pos).Plus(_dafny.IntOfInt64(9))).Uint32()), _dafny.UnicodeSeqOfUtf8Bytes("```choice")) {
		var _0_idStart _dafny.Int = Companion_Default___.SkipWs(reply, (pos).Plus(_dafny.IntOfInt64(9)))
		_ = _0_idStart
		var _1_idEnd _dafny.Int = Companion_Default___.ScanIdEnd(reply, _0_idStart)
		_ = _1_idEnd
		var _2_closePos _dafny.Int = Companion_Default___.SkipWs(reply, _1_idEnd)
		_ = _2_closePos
		if (((_1_idEnd).Cmp(_0_idStart) > 0) && (((_2_closePos).Plus(_dafny.IntOfInt64(3))).Cmp(_dafny.IntOfUint32((reply).Cardinality())) <= 0)) && (_dafny.Companion_Sequence_.Equal((reply).Subsequence((_2_closePos).Uint32(), ((_2_closePos).Plus(_dafny.IntOfInt64(3))).Uint32()), _dafny.UnicodeSeqOfUtf8Bytes("```"))) {
			return Companion_Option_.Create_Some_((reply).Subsequence((_0_idStart).Uint32(), (_1_idEnd).Uint32()))
		} else {
			var _in0 _dafny.Sequence = reply
			_ = _in0
			var _in1 _dafny.Int = (pos).Plus(_dafny.One)
			_ = _in1
			reply = _in0
			pos = _in1
			goto TAIL_CALL_START
		}
	} else {
		var _in2 _dafny.Sequence = reply
		_ = _in2
		var _in3 _dafny.Int = (pos).Plus(_dafny.One)
		_ = _in3
		reply = _in2
		pos = _in3
		goto TAIL_CALL_START
	}
}
func (_static *CompanionStruct_Default___) ParseChoice(reply _dafny.Sequence, idMap _dafny.Map) Option {
	var res Option = Companion_Option_.Default()
	_ = res
	var _0_tok Option
	_ = _0_tok
	_0_tok = Companion_Default___.ExtractFirstChoiceId(reply, _dafny.Zero)
	var _source0 Option = _0_tok
	_ = _source0
	{
		{
			if _source0.Is_None() {
				res = Companion_Option_.Create_None_()
				goto Lmatch0
			}
		}
		{
			var _1_anonId _dafny.Sequence = _source0.Get_().(Option_Some).Val.(_dafny.Sequence)
			_ = _1_anonId
			if (idMap).Contains(_1_anonId) {
				res = Companion_Option_.Create_Some_((idMap).Get(_1_anonId).(_dafny.Sequence))
			} else {
				res = Companion_Option_.Create_None_()
			}
		}
		goto Lmatch0
	}
Lmatch0:
	return res
}
func (_static *CompanionStruct_Default___) StrLess(a _dafny.Sequence, b _dafny.Sequence) bool {
	goto TAIL_CALL_START
TAIL_CALL_START:
	if (_dafny.IntOfUint32((b).Cardinality())).Sign() == 0 {
		return false
	} else if (_dafny.IntOfUint32((a).Cardinality())).Sign() == 0 {
		return true
	} else if ((a).Select(0).(_dafny.CodePoint)) != ((b).Select(0).(_dafny.CodePoint)) /* dircomp */ {
		return ((a).Select(0).(_dafny.CodePoint)) < ((b).Select(0).(_dafny.CodePoint))
	} else {
		var _in0 _dafny.Sequence = (a).Drop(1)
		_ = _in0
		var _in1 _dafny.Sequence = (b).Drop(1)
		_ = _in1
		a = _in0
		b = _in1
		goto TAIL_CALL_START
	}
}
func (_static *CompanionStruct_Default___) StartsWithBase(s _dafny.Sequence) bool {
	return ((_dafny.IntOfUint32((s).Cardinality())).Cmp(_dafny.IntOfInt64(4)) >= 0) && (_dafny.Companion_Sequence_.Equal((s).Take(4), _dafny.UnicodeSeqOfUtf8Bytes("base")))
}
func (_static *CompanionStruct_Default___) LexMin(xs _dafny.Sequence) _dafny.Sequence {
	var best _dafny.Sequence = _dafny.EmptySeq
	_ = best
	best = (xs).Select(0).(_dafny.Sequence)
	var _0_i _dafny.Int
	_ = _0_i
	_0_i = _dafny.One
	for (_0_i).Cmp(_dafny.IntOfUint32((xs).Cardinality())) < 0 {
		if Companion_Default___.StrLess((xs).Select((_0_i).Uint32()).(_dafny.Sequence), best) {
			best = (xs).Select((_0_i).Uint32()).(_dafny.Sequence)
		}
		_0_i = (_0_i).Plus(_dafny.One)
	}
	return best
}
func (_static *CompanionStruct_Default___) Fallback(pool _dafny.Sequence, poolKind _dafny.Sequence) Option {
	var chosen Option = Companion_Option_.Default()
	_ = chosen
	var _0_bases _dafny.Sequence
	_ = _0_bases
	_0_bases = _dafny.SeqOf()
	var _1_i _dafny.Int
	_ = _1_i
	_1_i = _dafny.Zero
	for (_1_i).Cmp(_dafny.IntOfUint32((pool).Cardinality())) < 0 {
		if Companion_Default___.StartsWithBase((pool).Select((_1_i).Uint32()).(_dafny.Sequence)) {
			_0_bases = _dafny.Companion_Sequence_.Concatenate(_0_bases, _dafny.SeqOf((pool).Select((_1_i).Uint32()).(_dafny.Sequence)))
		}
		_1_i = (_1_i).Plus(_dafny.One)
	}
	if (_dafny.IntOfUint32((_0_bases).Cardinality())).Sign() == 1 {
		var _2_b _dafny.Sequence
		_ = _2_b
		var _out0 _dafny.Sequence
		_ = _out0
		_out0 = Companion_Default___.LexMin(_0_bases)
		_2_b = _out0
		chosen = Companion_Option_.Create_Some_(_2_b)
	} else if _dafny.Companion_Sequence_.Equal(poolKind, _dafny.UnicodeSeqOfUtf8Bytes("finals")) {
		var _3_f _dafny.Sequence
		_ = _3_f
		var _out1 _dafny.Sequence
		_ = _out1
		_out1 = Companion_Default___.LexMin(pool)
		_3_f = _out1
		chosen = Companion_Option_.Create_Some_(_3_f)
	} else {
		chosen = Companion_Option_.Create_None_()
	}
	return chosen
}

// End of class Default__

// Definition of datatype Option
type Option struct {
	Data_Option_
}

func (_this Option) Get_() Data_Option_ {
	return _this.Data_Option_
}

type Data_Option_ interface {
	isOption()
}

type CompanionStruct_Option_ struct {
}

var Companion_Option_ = CompanionStruct_Option_{}

type Option_None struct {
}

func (Option_None) isOption() {}

func (CompanionStruct_Option_) Create_None_() Option {
	return Option{Option_None{}}
}

func (_this Option) Is_None() bool {
	_, ok := _this.Get_().(Option_None)
	return ok
}

type Option_Some struct {
	Val interface{}
}

func (Option_Some) isOption() {}

func (CompanionStruct_Option_) Create_Some_(Val interface{}) Option {
	return Option{Option_Some{Val}}
}

func (_this Option) Is_Some() bool {
	_, ok := _this.Get_().(Option_Some)
	return ok
}

func (CompanionStruct_Option_) Default() Option {
	return Companion_Option_.Create_None_()
}

func (_this Option) Dtor_val() interface{} {
	return _this.Get_().(Option_Some).Val
}

func (_this Option) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case Option_None:
		{
			return "SelectionSpec.Option.None"
		}
	case Option_Some:
		{
			return "SelectionSpec.Option.Some" + "(" + _dafny.String(data.Val) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this Option) Equals(other Option) bool {
	switch data1 := _this.Get_().(type) {
	case Option_None:
		{
			_, ok := other.Get_().(Option_None)
			return ok
		}
	case Option_Some:
		{
			data2, ok := other.Get_().(Option_Some)
			return ok && _dafny.AreEqual(data1.Val, data2.Val)
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this Option) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(Option)
	return ok && _this.Equals(typed)
}

func Type_Option_() _dafny.TypeDescriptor {
	return type_Option_{}
}

type type_Option_ struct {
}

func (_this type_Option_) Default() interface{} {
	return Companion_Option_.Default()
}

func (_this type_Option_) String() string {
	return "SelectionSpec.Option"
}
func (_this Option) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = Option{}

// End of datatype Option

// Definition of datatype EvidenceKind
type EvidenceKind struct {
	Data_EvidenceKind_
}

func (_this EvidenceKind) Get_() Data_EvidenceKind_ {
	return _this.Data_EvidenceKind_
}

type Data_EvidenceKind_ interface {
	isEvidenceKind()
}

type CompanionStruct_EvidenceKind_ struct {
}

var Companion_EvidenceKind_ = CompanionStruct_EvidenceKind_{}

type EvidenceKind_EvDeliverable struct {
}

func (EvidenceKind_EvDeliverable) isEvidenceKind() {}

func (CompanionStruct_EvidenceKind_) Create_EvDeliverable_() EvidenceKind {
	return EvidenceKind{EvidenceKind_EvDeliverable{}}
}

func (_this EvidenceKind) Is_EvDeliverable() bool {
	_, ok := _this.Get_().(EvidenceKind_EvDeliverable)
	return ok
}

type EvidenceKind_EvTrajectory struct {
}

func (EvidenceKind_EvTrajectory) isEvidenceKind() {}

func (CompanionStruct_EvidenceKind_) Create_EvTrajectory_() EvidenceKind {
	return EvidenceKind{EvidenceKind_EvTrajectory{}}
}

func (_this EvidenceKind) Is_EvTrajectory() bool {
	_, ok := _this.Get_().(EvidenceKind_EvTrajectory)
	return ok
}

func (CompanionStruct_EvidenceKind_) Default() EvidenceKind {
	return Companion_EvidenceKind_.Create_EvDeliverable_()
}

func (_ CompanionStruct_EvidenceKind_) AllSingletonConstructors() _dafny.Iterator {
	i := -1
	return func() (interface{}, bool) {
		i++
		switch i {
		case 0:
			return Companion_EvidenceKind_.Create_EvDeliverable_(), true
		case 1:
			return Companion_EvidenceKind_.Create_EvTrajectory_(), true
		default:
			return EvidenceKind{}, false
		}
	}
}

func (_this EvidenceKind) String() string {
	switch _this.Get_().(type) {
	case nil:
		return "null"
	case EvidenceKind_EvDeliverable:
		{
			return "SelectionSpec.EvidenceKind.EvDeliverable"
		}
	case EvidenceKind_EvTrajectory:
		{
			return "SelectionSpec.EvidenceKind.EvTrajectory"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this EvidenceKind) Equals(other EvidenceKind) bool {
	switch _this.Get_().(type) {
	case EvidenceKind_EvDeliverable:
		{
			_, ok := other.Get_().(EvidenceKind_EvDeliverable)
			return ok
		}
	case EvidenceKind_EvTrajectory:
		{
			_, ok := other.Get_().(EvidenceKind_EvTrajectory)
			return ok
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this EvidenceKind) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(EvidenceKind)
	return ok && _this.Equals(typed)
}

func Type_EvidenceKind_() _dafny.TypeDescriptor {
	return type_EvidenceKind_{}
}

type type_EvidenceKind_ struct {
}

func (_this type_EvidenceKind_) Default() interface{} {
	return Companion_EvidenceKind_.Default()
}

func (_this type_EvidenceKind_) String() string {
	return "SelectionSpec.EvidenceKind"
}
func (_this EvidenceKind) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = EvidenceKind{}

// End of datatype EvidenceKind

// Definition of datatype CandidateInput
type CandidateInput struct {
	Data_CandidateInput_
}

func (_this CandidateInput) Get_() Data_CandidateInput_ {
	return _this.Data_CandidateInput_
}

type Data_CandidateInput_ interface {
	isCandidateInput()
}

type CompanionStruct_CandidateInput_ struct {
}

var Companion_CandidateInput_ = CompanionStruct_CandidateInput_{}

type CandidateInput_CandidateInput struct {
	Lbl          _dafny.Sequence
	Ok           bool
	Delivered    bool
	TextNonBlank bool
	TrajNonBlank bool
}

func (CandidateInput_CandidateInput) isCandidateInput() {}

func (CompanionStruct_CandidateInput_) Create_CandidateInput_(Lbl _dafny.Sequence, Ok bool, Delivered bool, TextNonBlank bool, TrajNonBlank bool) CandidateInput {
	return CandidateInput{CandidateInput_CandidateInput{Lbl, Ok, Delivered, TextNonBlank, TrajNonBlank}}
}

func (_this CandidateInput) Is_CandidateInput() bool {
	_, ok := _this.Get_().(CandidateInput_CandidateInput)
	return ok
}

func (CompanionStruct_CandidateInput_) Default() CandidateInput {
	return Companion_CandidateInput_.Create_CandidateInput_(_dafny.EmptySeq, false, false, false, false)
}

func (_this CandidateInput) Dtor_lbl() _dafny.Sequence {
	return _this.Get_().(CandidateInput_CandidateInput).Lbl
}

func (_this CandidateInput) Dtor_ok() bool {
	return _this.Get_().(CandidateInput_CandidateInput).Ok
}

func (_this CandidateInput) Dtor_delivered() bool {
	return _this.Get_().(CandidateInput_CandidateInput).Delivered
}

func (_this CandidateInput) Dtor_textNonBlank() bool {
	return _this.Get_().(CandidateInput_CandidateInput).TextNonBlank
}

func (_this CandidateInput) Dtor_trajNonBlank() bool {
	return _this.Get_().(CandidateInput_CandidateInput).TrajNonBlank
}

func (_this CandidateInput) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case CandidateInput_CandidateInput:
		{
			return "SelectionSpec.CandidateInput.CandidateInput" + "(" + data.Lbl.VerbatimString(true) + ", " + _dafny.String(data.Ok) + ", " + _dafny.String(data.Delivered) + ", " + _dafny.String(data.TextNonBlank) + ", " + _dafny.String(data.TrajNonBlank) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this CandidateInput) Equals(other CandidateInput) bool {
	switch data1 := _this.Get_().(type) {
	case CandidateInput_CandidateInput:
		{
			data2, ok := other.Get_().(CandidateInput_CandidateInput)
			return ok && data1.Lbl.Equals(data2.Lbl) && data1.Ok == data2.Ok && data1.Delivered == data2.Delivered && data1.TextNonBlank == data2.TextNonBlank && data1.TrajNonBlank == data2.TrajNonBlank
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this CandidateInput) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(CandidateInput)
	return ok && _this.Equals(typed)
}

func Type_CandidateInput_() _dafny.TypeDescriptor {
	return type_CandidateInput_{}
}

type type_CandidateInput_ struct {
}

func (_this type_CandidateInput_) Default() interface{} {
	return Companion_CandidateInput_.Default()
}

func (_this type_CandidateInput_) String() string {
	return "SelectionSpec.CandidateInput"
}
func (_this CandidateInput) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = CandidateInput{}

// End of datatype CandidateInput
