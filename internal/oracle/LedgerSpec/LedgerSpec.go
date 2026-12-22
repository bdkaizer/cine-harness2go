//go:build oracle

// Package LedgerSpec
// Dafny module LedgerSpec compiled into Go

package LedgerSpec

import (
	m_HooksSpec "github.com/bdkaizer/cine-harness2go/internal/oracle/HooksSpec"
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
	return "LedgerSpec.Default__"
}
func (_this *Default__) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = &Default__{}

func (_static *CompanionStruct_Default___) ExpectedRollouts(k _dafny.Int) _dafny.Int {
	return (_dafny.IntOfInt64(4)).Times(k)
}
func (_static *CompanionStruct_Default___) ExpectedSessions(k _dafny.Int) _dafny.Int {
	return (_dafny.IntOfInt64(3)).Times(k)
}
func (_static *CompanionStruct_Default___) FilterLabels(entries _dafny.Sequence, target EntryKind) _dafny.Sequence {
	if (_dafny.IntOfUint32((entries).Cardinality())).Sign() == 0 {
		return _dafny.SeqOf()
	} else {
		var _0_rest _dafny.Sequence = Companion_Default___.FilterLabels((entries).Take(((_dafny.IntOfUint32((entries).Cardinality())).Minus(_dafny.One)).Uint32()), target)
		_ = _0_rest
		if (((entries).Select(((_dafny.IntOfUint32((entries).Cardinality())).Minus(_dafny.One)).Uint32()).(Entry)).Dtor_kind()).Equals(target) {
			return _dafny.Companion_Sequence_.Concatenate(_0_rest, _dafny.SeqOf(((entries).Select(((_dafny.IntOfUint32((entries).Cardinality())).Minus(_dafny.One)).Uint32()).(Entry)).Dtor_lbl()))
		} else {
			return _0_rest
		}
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
func (_static *CompanionStruct_Default___) CheckNoDup(xs _dafny.Sequence) bool {
	return Companion_Default___.CheckNoDupFrom(xs, _dafny.Zero)
}
func (_static *CompanionStruct_Default___) CheckNoDupFrom(xs _dafny.Sequence, i _dafny.Int) bool {
	if (i).Cmp(_dafny.IntOfUint32((xs).Cardinality())) == 0 {
		return true
	} else {
		return (!(Companion_Default___.ContainsFrom(xs, (xs).Select((i).Uint32()).(_dafny.Sequence), (i).Plus(_dafny.One)))) && (Companion_Default___.CheckNoDupFrom(xs, (i).Plus(_dafny.One)))
	}
}
func (_static *CompanionStruct_Default___) ContainsFrom(xs _dafny.Sequence, needle _dafny.Sequence, j _dafny.Int) bool {
	if (j).Cmp(_dafny.IntOfUint32((xs).Cardinality())) == 0 {
		return false
	} else {
		return (_dafny.Companion_Sequence_.Equal((xs).Select((j).Uint32()).(_dafny.Sequence), needle)) || (Companion_Default___.ContainsFrom(xs, needle, (j).Plus(_dafny.One)))
	}
}
func (_static *CompanionStruct_Default___) SumSessionAttempts(entries _dafny.Sequence) _dafny.Int {
	if (_dafny.IntOfUint32((entries).Cardinality())).Sign() == 0 {
		return _dafny.Zero
	} else {
		var _0_prev _dafny.Int = Companion_Default___.SumSessionAttempts((entries).Take(((_dafny.IntOfUint32((entries).Cardinality())).Minus(_dafny.One)).Uint32()))
		_ = _0_prev
		var _1_last Entry = (entries).Select(((_dafny.IntOfUint32((entries).Cardinality())).Minus(_dafny.One)).Uint32()).(Entry)
		_ = _1_last
		if ((_1_last).Dtor_kind()).Equals(Companion_EntryKind_.Create_SessionKind_()) {
			return (_0_prev).Plus((_1_last).Dtor_attempts())
		} else {
			return _0_prev
		}
	}
}
func (_static *CompanionStruct_Default___) ValidIdentity(entries _dafny.Sequence, k _dafny.Int) bool {
	var _0_r _dafny.Sequence = Companion_Default___.FilterLabels(entries, Companion_EntryKind_.Create_RolloutKind_())
	_ = _0_r
	var _1_s _dafny.Sequence = Companion_Default___.FilterLabels(entries, Companion_EntryKind_.Create_SessionKind_())
	_ = _1_s
	return (((Companion_Default___.NoDupStrings(_0_r)) && (Companion_Default___.NoDupStrings(_1_s))) && ((_dafny.IntOfUint32((_0_r).Cardinality())).Cmp(Companion_Default___.ExpectedRollouts(k)) == 0)) && ((_dafny.IntOfUint32((_1_s).Cardinality())).Cmp(Companion_Default___.ExpectedSessions(k)) == 0)
}

// End of class Default__

// Definition of datatype EntryKind
type EntryKind struct {
	Data_EntryKind_
}

func (_this EntryKind) Get_() Data_EntryKind_ {
	return _this.Data_EntryKind_
}

type Data_EntryKind_ interface {
	isEntryKind()
}

type CompanionStruct_EntryKind_ struct {
}

var Companion_EntryKind_ = CompanionStruct_EntryKind_{}

type EntryKind_RolloutKind struct {
}

func (EntryKind_RolloutKind) isEntryKind() {}

func (CompanionStruct_EntryKind_) Create_RolloutKind_() EntryKind {
	return EntryKind{EntryKind_RolloutKind{}}
}

func (_this EntryKind) Is_RolloutKind() bool {
	_, ok := _this.Get_().(EntryKind_RolloutKind)
	return ok
}

type EntryKind_SessionKind struct {
}

func (EntryKind_SessionKind) isEntryKind() {}

func (CompanionStruct_EntryKind_) Create_SessionKind_() EntryKind {
	return EntryKind{EntryKind_SessionKind{}}
}

func (_this EntryKind) Is_SessionKind() bool {
	_, ok := _this.Get_().(EntryKind_SessionKind)
	return ok
}

func (CompanionStruct_EntryKind_) Default() EntryKind {
	return Companion_EntryKind_.Create_RolloutKind_()
}

func (_ CompanionStruct_EntryKind_) AllSingletonConstructors() _dafny.Iterator {
	i := -1
	return func() (interface{}, bool) {
		i++
		switch i {
		case 0:
			return Companion_EntryKind_.Create_RolloutKind_(), true
		case 1:
			return Companion_EntryKind_.Create_SessionKind_(), true
		default:
			return EntryKind{}, false
		}
	}
}

func (_this EntryKind) String() string {
	switch _this.Get_().(type) {
	case nil:
		return "null"
	case EntryKind_RolloutKind:
		{
			return "LedgerSpec.EntryKind.RolloutKind"
		}
	case EntryKind_SessionKind:
		{
			return "LedgerSpec.EntryKind.SessionKind"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this EntryKind) Equals(other EntryKind) bool {
	switch _this.Get_().(type) {
	case EntryKind_RolloutKind:
		{
			_, ok := other.Get_().(EntryKind_RolloutKind)
			return ok
		}
	case EntryKind_SessionKind:
		{
			_, ok := other.Get_().(EntryKind_SessionKind)
			return ok
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this EntryKind) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(EntryKind)
	return ok && _this.Equals(typed)
}

func Type_EntryKind_() _dafny.TypeDescriptor {
	return type_EntryKind_{}
}

type type_EntryKind_ struct {
}

func (_this type_EntryKind_) Default() interface{} {
	return Companion_EntryKind_.Default()
}

func (_this type_EntryKind_) String() string {
	return "LedgerSpec.EntryKind"
}
func (_this EntryKind) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = EntryKind{}

// End of datatype EntryKind

// Definition of datatype Entry
type Entry struct {
	Data_Entry_
}

func (_this Entry) Get_() Data_Entry_ {
	return _this.Data_Entry_
}

type Data_Entry_ interface {
	isEntry()
}

type CompanionStruct_Entry_ struct {
}

var Companion_Entry_ = CompanionStruct_Entry_{}

type Entry_Entry struct {
	Kind     EntryKind
	Lbl      _dafny.Sequence
	Attempts _dafny.Int
}

func (Entry_Entry) isEntry() {}

func (CompanionStruct_Entry_) Create_Entry_(Kind EntryKind, Lbl _dafny.Sequence, Attempts _dafny.Int) Entry {
	return Entry{Entry_Entry{Kind, Lbl, Attempts}}
}

func (_this Entry) Is_Entry() bool {
	_, ok := _this.Get_().(Entry_Entry)
	return ok
}

func (CompanionStruct_Entry_) Default() Entry {
	return Companion_Entry_.Create_Entry_(Companion_EntryKind_.Default(), _dafny.EmptySeq, _dafny.Zero)
}

func (_this Entry) Dtor_kind() EntryKind {
	return _this.Get_().(Entry_Entry).Kind
}

func (_this Entry) Dtor_lbl() _dafny.Sequence {
	return _this.Get_().(Entry_Entry).Lbl
}

func (_this Entry) Dtor_attempts() _dafny.Int {
	return _this.Get_().(Entry_Entry).Attempts
}

func (_this Entry) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case Entry_Entry:
		{
			return "LedgerSpec.Entry.Entry" + "(" + _dafny.String(data.Kind) + ", " + data.Lbl.VerbatimString(true) + ", " + _dafny.String(data.Attempts) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this Entry) Equals(other Entry) bool {
	switch data1 := _this.Get_().(type) {
	case Entry_Entry:
		{
			data2, ok := other.Get_().(Entry_Entry)
			return ok && data1.Kind.Equals(data2.Kind) && data1.Lbl.Equals(data2.Lbl) && data1.Attempts.Cmp(data2.Attempts) == 0
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this Entry) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(Entry)
	return ok && _this.Equals(typed)
}

func Type_Entry_() _dafny.TypeDescriptor {
	return type_Entry_{}
}

type type_Entry_ struct {
}

func (_this type_Entry_) Default() interface{} {
	return Companion_Entry_.Default()
}

func (_this type_Entry_) String() string {
	return "LedgerSpec.Entry"
}
func (_this Entry) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = Entry{}

// End of datatype Entry

// Definition of class Ledger
type Ledger struct {
	Entries _dafny.Sequence
	_mode   _dafny.Sequence
	_taskId _dafny.Sequence
	_k      _dafny.Int
}

func New_Ledger_() *Ledger {
	_this := Ledger{}

	_this.Entries = _dafny.EmptySeq
	_this._mode = _dafny.EmptySeq
	_this._taskId = _dafny.EmptySeq
	_this._k = _dafny.Zero
	return &_this
}

type CompanionStruct_Ledger_ struct {
}

var Companion_Ledger_ = CompanionStruct_Ledger_{}

func (_this *Ledger) Equals(other *Ledger) bool {
	return _this == other
}

func (_this *Ledger) EqualsGeneric(x interface{}) bool {
	other, ok := x.(*Ledger)
	return ok && _this.Equals(other)
}

func (*Ledger) String() string {
	return "LedgerSpec.Ledger"
}

func Type_Ledger_() _dafny.TypeDescriptor {
	return type_Ledger_{}
}

type type_Ledger_ struct {
}

func (_this type_Ledger_) Default() interface{} {
	return (*Ledger)(nil)
}

func (_this type_Ledger_) String() string {
	return "LedgerSpec.Ledger"
}
func (_this *Ledger) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = &Ledger{}

func (_this *Ledger) Ctor__(mode _dafny.Sequence, taskId _dafny.Sequence, k _dafny.Int) {
	{
		(_this)._mode = mode
		(_this)._taskId = taskId
		(_this)._k = k
		(_this).Entries = _dafny.SeqOf()
	}
}
func (_this *Ledger) Rollout(lbl _dafny.Sequence) {
	{
		(_this).Entries = _dafny.Companion_Sequence_.Concatenate(_this.Entries, _dafny.SeqOf(Companion_Entry_.Create_Entry_(Companion_EntryKind_.Create_RolloutKind_(), lbl, _dafny.One)))
	}
}
func (_this *Ledger) Session(lbl _dafny.Sequence, attempts _dafny.Int) {
	{
		(_this).Entries = _dafny.Companion_Sequence_.Concatenate(_this.Entries, _dafny.SeqOf(Companion_Entry_.Create_Entry_(Companion_EntryKind_.Create_SessionKind_(), lbl, attempts)))
	}
}
func (_this *Ledger) AssertIdentity() bool {
	{
		var ok bool = false
		_ = ok
		var _0_r _dafny.Sequence
		_ = _0_r
		_0_r = Companion_Default___.FilterLabels(_this.Entries, Companion_EntryKind_.Create_RolloutKind_())
		var _1_s _dafny.Sequence
		_ = _1_s
		_1_s = Companion_Default___.FilterLabels(_this.Entries, Companion_EntryKind_.Create_SessionKind_())
		var _2_rNoDup bool
		_ = _2_rNoDup
		_2_rNoDup = Companion_Default___.CheckNoDup(_0_r)
		var _3_sNoDup bool
		_ = _3_sNoDup
		_3_sNoDup = Companion_Default___.CheckNoDup(_1_s)
		ok = (((_2_rNoDup) && (_3_sNoDup)) && ((_dafny.IntOfUint32((_0_r).Cardinality())).Cmp((_dafny.IntOfInt64(4)).Times((_this).K())) == 0)) && ((_dafny.IntOfUint32((_1_s).Cardinality())).Cmp((_dafny.IntOfInt64(3)).Times((_this).K())) == 0)
		return ok
	}
}
func (_this *Ledger) Mode() _dafny.Sequence {
	{
		return _this._mode
	}
}
func (_this *Ledger) TaskId() _dafny.Sequence {
	{
		return _this._taskId
	}
}
func (_this *Ledger) K() _dafny.Int {
	{
		return _this._k
	}
}

// End of class Ledger
