//go:build oracle

// Package SurfaceSpecMod
// Dafny module SurfaceSpecMod compiled into Go

package SurfaceSpecMod

import (
	m_PathNorm "github.com/bdkaizer/cine-harness2go/internal/oracle/PathNorm"
	m__System "github.com/bdkaizer/cine-harness2go/internal/oracle/System_"
	_dafny "github.com/bdkaizer/cine-harness2go/internal/oracle/dafny"
	os "os"
)

var _ = os.Args
var _ _dafny.Dummy__
var _ m__System.Dummy__
var _ m_PathNorm.Dummy__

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
	return "SurfaceSpecMod.Default__"
}
func (_this *Default__) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = &Default__{}

func (_static *CompanionStruct_Default___) AgySurface() SurfaceConfig {
	return Companion_SurfaceConfig_.Create_SurfaceConfig_(_dafny.UnicodeSeqOfUtf8Bytes("agy"), _dafny.SeqOf(_dafny.UnicodeSeqOfUtf8Bytes("system.md"), _dafny.UnicodeSeqOfUtf8Bytes("guardrails.md"), _dafny.UnicodeSeqOfUtf8Bytes("memory.md"), _dafny.UnicodeSeqOfUtf8Bytes("tool_guidance.md")), _dafny.IntOfInt64(22000), _dafny.UnicodeSeqOfUtf8Bytes("skills"), true, _dafny.UnicodeSeqOfUtf8Bytes("agents"), true, true, true, _dafny.SetOf(_dafny.UnicodeSeqOfUtf8Bytes("self"), _dafny.UnicodeSeqOfUtf8Bytes("research"), _dafny.UnicodeSeqOfUtf8Bytes("browser"), _dafny.UnicodeSeqOfUtf8Bytes("image-generator"), _dafny.UnicodeSeqOfUtf8Bytes("firestore-rules-author")), _dafny.UnicodeSeqOfUtf8Bytes("hooks.json"), _dafny.UnicodeSeqOfUtf8Bytes(""), true, false)
}
func (_static *CompanionStruct_Default___) IsLowerAlnum(c _dafny.CodePoint) bool {
	return (((_dafny.CodePoint('a')) <= (c)) && ((c) <= (_dafny.CodePoint('z')))) || (((_dafny.CodePoint('0')) <= (c)) && ((c) <= (_dafny.CodePoint('9'))))
}
func (_static *CompanionStruct_Default___) IsKebabChar(c _dafny.CodePoint) bool {
	return ((Companion_Default___.IsLowerAlnum(c)) || ((c) == (_dafny.CodePoint('_')))) || ((c) == (_dafny.CodePoint('-')))
}
func (_static *CompanionStruct_Default___) IsSnakeChar(c _dafny.CodePoint) bool {
	return (Companion_Default___.IsLowerAlnum(c)) || ((c) == (_dafny.CodePoint('_')))
}
func (_static *CompanionStruct_Default___) IsAssetChar(c _dafny.CodePoint) bool {
	return ((Companion_Default___.IsKebabChar(c)) || (((_dafny.CodePoint('A')) <= (c)) && ((c) <= (_dafny.CodePoint('Z'))))) || ((c) == (_dafny.CodePoint('.')))
}
func (_static *CompanionStruct_Default___) CheckAllKebab(s _dafny.Sequence, i _dafny.Int) bool {
	if (i).Cmp(_dafny.IntOfUint32((s).Cardinality())) == 0 {
		return true
	} else {
		return (Companion_Default___.IsKebabChar((s).Select((i).Uint32()).(_dafny.CodePoint))) && (Companion_Default___.CheckAllKebab(s, (i).Plus(_dafny.One)))
	}
}
func (_static *CompanionStruct_Default___) ValidKebabName(s _dafny.Sequence) bool {
	return (((_dafny.IntOfUint32((s).Cardinality())).Sign() == 1) && (Companion_Default___.IsLowerAlnum((s).Select(0).(_dafny.CodePoint)))) && (Companion_Default___.CheckAllKebab(s, _dafny.Zero))
}
func (_static *CompanionStruct_Default___) CheckAllSnake(s _dafny.Sequence, i _dafny.Int) bool {
	if (i).Cmp(_dafny.IntOfUint32((s).Cardinality())) == 0 {
		return true
	} else {
		return (Companion_Default___.IsSnakeChar((s).Select((i).Uint32()).(_dafny.CodePoint))) && (Companion_Default___.CheckAllSnake(s, (i).Plus(_dafny.One)))
	}
}
func (_static *CompanionStruct_Default___) ValidSnakeName(s _dafny.Sequence) bool {
	return ((_dafny.IntOfUint32((s).Cardinality())).Sign() == 1) && (Companion_Default___.CheckAllSnake(s, _dafny.Zero))
}
func (_static *CompanionStruct_Default___) CheckAllAsset(s _dafny.Sequence, i _dafny.Int) bool {
	if (i).Cmp(_dafny.IntOfUint32((s).Cardinality())) == 0 {
		return true
	} else {
		return (Companion_Default___.IsAssetChar((s).Select((i).Uint32()).(_dafny.CodePoint))) && (Companion_Default___.CheckAllAsset(s, (i).Plus(_dafny.One)))
	}
}
func (_static *CompanionStruct_Default___) ValidAssetName(s _dafny.Sequence) bool {
	return ((_dafny.IntOfUint32((s).Cardinality())).Sign() == 1) && (Companion_Default___.CheckAllAsset(s, _dafny.Zero))
}
func (_static *CompanionStruct_Default___) HasPrefix(s _dafny.Sequence, pfx _dafny.Sequence) bool {
	return ((_dafny.IntOfUint32((s).Cardinality())).Cmp(_dafny.IntOfUint32((pfx).Cardinality())) >= 0) && (_dafny.Companion_Sequence_.Equal((s).Take((_dafny.IntOfUint32((pfx).Cardinality())).Uint32()), pfx))
}
func (_static *CompanionStruct_Default___) HasSuffix(s _dafny.Sequence, sfx _dafny.Sequence) bool {
	return ((_dafny.IntOfUint32((s).Cardinality())).Cmp(_dafny.IntOfUint32((sfx).Cardinality())) >= 0) && (_dafny.Companion_Sequence_.Equal((s).Drop(((_dafny.IntOfUint32((s).Cardinality())).Minus(_dafny.IntOfUint32((sfx).Cardinality()))).Uint32()), sfx))
}
func (_static *CompanionStruct_Default___) MatchSkillMd(surf SurfaceConfig, rel _dafny.Sequence) _dafny.Sequence {
	var _0_pfx _dafny.Sequence = _dafny.Companion_Sequence_.Concatenate((surf).Dtor_skillDir(), _dafny.UnicodeSeqOfUtf8Bytes("/"))
	_ = _0_pfx
	var _1_sfx _dafny.Sequence = _dafny.UnicodeSeqOfUtf8Bytes("/SKILL.md")
	_ = _1_sfx
	if (((_dafny.IntOfUint32((rel).Cardinality())).Cmp((_dafny.IntOfUint32((_0_pfx).Cardinality())).Plus(_dafny.IntOfUint32((_1_sfx).Cardinality()))) > 0) && (Companion_Default___.HasPrefix(rel, _0_pfx))) && (Companion_Default___.HasSuffix(rel, _1_sfx)) {
		var _2_mid _dafny.Sequence = (rel).Subsequence((_dafny.IntOfUint32((_0_pfx).Cardinality())).Uint32(), ((_dafny.IntOfUint32((rel).Cardinality())).Minus(_dafny.IntOfUint32((_1_sfx).Cardinality()))).Uint32())
		_ = _2_mid
		if Companion_Default___.ValidKebabName(_2_mid) {
			return _2_mid
		} else {
			return _dafny.UnicodeSeqOfUtf8Bytes("")
		}
	} else {
		return _dafny.UnicodeSeqOfUtf8Bytes("")
	}
}
func (_static *CompanionStruct_Default___) IsSkillScriptFile(surf SurfaceConfig, rel _dafny.Sequence) bool {
	var _0_pfx _dafny.Sequence = _dafny.Companion_Sequence_.Concatenate((surf).Dtor_skillDir(), _dafny.UnicodeSeqOfUtf8Bytes("/"))
	_ = _0_pfx
	if !(Companion_Default___.HasPrefix(rel, _0_pfx)) {
		return false
	} else {
		var _1_rest _dafny.Sequence = (rel).Drop((_dafny.IntOfUint32((_0_pfx).Cardinality())).Uint32())
		_ = _1_rest
		var _2_slash _dafny.Int = Companion_Default___.PathNormFindSlash(_1_rest, _dafny.Zero)
		_ = _2_slash
		if (_2_slash).Sign() != 1 {
			return false
		} else {
			var _3_skillName _dafny.Sequence = (_1_rest).Take((_2_slash).Uint32())
			_ = _3_skillName
			var _4_tail _dafny.Sequence = (_1_rest).Drop(((_2_slash).Plus(_dafny.One)).Uint32())
			_ = _4_tail
			return ((Companion_Default___.ValidKebabName(_3_skillName)) && (Companion_Default___.HasPrefix(_4_tail, _dafny.UnicodeSeqOfUtf8Bytes("scripts/")))) && (Companion_Default___.ValidAssetName((_4_tail).Drop(8)))
		}
	}
}
func (_static *CompanionStruct_Default___) IsSkillAuxFile(surf SurfaceConfig, rel _dafny.Sequence) bool {
	var _0_pfx _dafny.Sequence = _dafny.Companion_Sequence_.Concatenate((surf).Dtor_skillDir(), _dafny.UnicodeSeqOfUtf8Bytes("/"))
	_ = _0_pfx
	if !(Companion_Default___.HasPrefix(rel, _0_pfx)) {
		return false
	} else {
		var _1_rest _dafny.Sequence = (rel).Drop((_dafny.IntOfUint32((_0_pfx).Cardinality())).Uint32())
		_ = _1_rest
		var _2_slash _dafny.Int = Companion_Default___.PathNormFindSlash(_1_rest, _dafny.Zero)
		_ = _2_slash
		if (_2_slash).Sign() != 1 {
			return false
		} else {
			var _3_skillName _dafny.Sequence = (_1_rest).Take((_2_slash).Uint32())
			_ = _3_skillName
			var _4_tail _dafny.Sequence = (_1_rest).Drop(((_2_slash).Plus(_dafny.One)).Uint32())
			_ = _4_tail
			return (Companion_Default___.ValidKebabName(_3_skillName)) && (((((Companion_Default___.HasPrefix(_4_tail, _dafny.UnicodeSeqOfUtf8Bytes("scripts/"))) && (Companion_Default___.ValidAssetName((_4_tail).Drop(8)))) || (((_dafny.Companion_Sequence_.Equal((surf).Dtor_name(), _dafny.UnicodeSeqOfUtf8Bytes("agy"))) && (Companion_Default___.HasPrefix(_4_tail, _dafny.UnicodeSeqOfUtf8Bytes("references/")))) && (Companion_Default___.ValidAssetName((_4_tail).Drop(11))))) || (((_dafny.Companion_Sequence_.Equal((surf).Dtor_name(), _dafny.UnicodeSeqOfUtf8Bytes("agy"))) && (Companion_Default___.HasPrefix(_4_tail, _dafny.UnicodeSeqOfUtf8Bytes("resources/")))) && (Companion_Default___.ValidAssetName((_4_tail).Drop(10))))) || (((_dafny.Companion_Sequence_.Equal((surf).Dtor_name(), _dafny.UnicodeSeqOfUtf8Bytes("agy"))) && (Companion_Default___.HasPrefix(_4_tail, _dafny.UnicodeSeqOfUtf8Bytes("examples/")))) && (Companion_Default___.ValidAssetName((_4_tail).Drop(9)))))
		}
	}
}
func (_static *CompanionStruct_Default___) PathNormFindSlash(s _dafny.Sequence, i _dafny.Int) _dafny.Int {
	goto TAIL_CALL_START
TAIL_CALL_START:
	if (i).Cmp(_dafny.IntOfUint32((s).Cardinality())) == 0 {
		return _dafny.IntOfInt64(-1)
	} else if ((s).Select((i).Uint32()).(_dafny.CodePoint)) == (_dafny.CodePoint('/')) {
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
func (_static *CompanionStruct_Default___) MatchSubagent(surf SurfaceConfig, rel _dafny.Sequence) _dafny.Sequence {
	var _0_pfx _dafny.Sequence = _dafny.Companion_Sequence_.Concatenate((surf).Dtor_subagentDir(), _dafny.UnicodeSeqOfUtf8Bytes("/"))
	_ = _0_pfx
	var _1_sfx _dafny.Sequence = (func() _dafny.Sequence {
		if (surf).Dtor_subagentFlatMd() {
			return _dafny.UnicodeSeqOfUtf8Bytes(".md")
		}
		return _dafny.UnicodeSeqOfUtf8Bytes("/AGENT.md")
	})()
	_ = _1_sfx
	if (((_dafny.IntOfUint32((rel).Cardinality())).Cmp((_dafny.IntOfUint32((_0_pfx).Cardinality())).Plus(_dafny.IntOfUint32((_1_sfx).Cardinality()))) > 0) && (Companion_Default___.HasPrefix(rel, _0_pfx))) && (Companion_Default___.HasSuffix(rel, _1_sfx)) {
		var _2_mid _dafny.Sequence = (rel).Subsequence((_dafny.IntOfUint32((_0_pfx).Cardinality())).Uint32(), ((_dafny.IntOfUint32((rel).Cardinality())).Minus(_dafny.IntOfUint32((_1_sfx).Cardinality()))).Uint32())
		_ = _2_mid
		if Companion_Default___.ValidKebabName(_2_mid) {
			return _2_mid
		} else {
			return _dafny.UnicodeSeqOfUtf8Bytes("")
		}
	} else {
		return _dafny.UnicodeSeqOfUtf8Bytes("")
	}
}
func (_static *CompanionStruct_Default___) IsTopScript(rel _dafny.Sequence) bool {
	var _0_pfx _dafny.Sequence = _dafny.UnicodeSeqOfUtf8Bytes("scripts/")
	_ = _0_pfx
	return (Companion_Default___.HasPrefix(rel, _0_pfx)) && (((((_dafny.IntOfUint32((rel).Cardinality())).Cmp((_dafny.IntOfUint32((_0_pfx).Cardinality())).Plus(_dafny.IntOfInt64(3))) > 0) && (Companion_Default___.HasSuffix(rel, _dafny.UnicodeSeqOfUtf8Bytes(".go")))) && (Companion_Default___.ValidSnakeName((rel).Subsequence((_dafny.IntOfUint32((_0_pfx).Cardinality())).Uint32(), ((_dafny.IntOfUint32((rel).Cardinality())).Minus(_dafny.IntOfInt64(3))).Uint32())))) || ((((_dafny.IntOfUint32((rel).Cardinality())).Cmp((_dafny.IntOfUint32((_0_pfx).Cardinality())).Plus(_dafny.IntOfInt64(3))) > 0) && (Companion_Default___.HasSuffix(rel, _dafny.UnicodeSeqOfUtf8Bytes(".sh")))) && (Companion_Default___.ValidSnakeName((rel).Subsequence((_dafny.IntOfUint32((_0_pfx).Cardinality())).Uint32(), ((_dafny.IntOfUint32((rel).Cardinality())).Minus(_dafny.IntOfInt64(3))).Uint32())))))
}
func (_static *CompanionStruct_Default___) IsPluginFile(surf SurfaceConfig, rel _dafny.Sequence) bool {
	if (_dafny.IntOfUint32(((surf).Dtor_pluginDir()).Cardinality())).Sign() == 0 {
		return false
	} else {
		var _0_pfx _dafny.Sequence = _dafny.Companion_Sequence_.Concatenate((surf).Dtor_pluginDir(), _dafny.UnicodeSeqOfUtf8Bytes("/"))
		_ = _0_pfx
		var _1_sfx _dafny.Sequence = _dafny.UnicodeSeqOfUtf8Bytes(".ts")
		_ = _1_sfx
		return ((((_dafny.IntOfUint32((rel).Cardinality())).Cmp((_dafny.IntOfUint32((_0_pfx).Cardinality())).Plus(_dafny.IntOfUint32((_1_sfx).Cardinality()))) > 0) && (Companion_Default___.HasPrefix(rel, _0_pfx))) && (Companion_Default___.HasSuffix(rel, _1_sfx))) && (Companion_Default___.ValidKebabName((rel).Subsequence((_dafny.IntOfUint32((_0_pfx).Cardinality())).Uint32(), ((_dafny.IntOfUint32((rel).Cardinality())).Minus(_dafny.IntOfUint32((_1_sfx).Cardinality()))).Uint32())))
	}
}
func (_static *CompanionStruct_Default___) IsAllowedNormalized(surf SurfaceConfig, rel _dafny.Sequence) bool {
	return ((((((_dafny.Companion_Sequence_.Contains((surf).Dtor_alwaysOn(), rel)) || (((_dafny.IntOfUint32(((surf).Dtor_hooksFile()).Cardinality())).Sign() == 1) && (_dafny.Companion_Sequence_.Equal(rel, (surf).Dtor_hooksFile())))) || ((_dafny.IntOfUint32((Companion_Default___.MatchSkillMd(surf, rel)).Cardinality())).Sign() == 1)) || (Companion_Default___.IsSkillAuxFile(surf, rel))) || ((_dafny.IntOfUint32((Companion_Default___.MatchSubagent(surf, rel)).Cardinality())).Sign() == 1)) || (Companion_Default___.IsTopScript(rel))) || (Companion_Default___.IsPluginFile(surf, rel))
}
func (_static *CompanionStruct_Default___) IsAllowed(surf SurfaceConfig, rawPath _dafny.Sequence) bool {
	var _0_norm m_PathNorm.NormResult = m_PathNorm.Companion_Default___.NormalizeRelPure(rawPath)
	_ = _0_norm
	var _source0 m_PathNorm.NormResult = _0_norm
	_ = _source0
	{
		if _source0.Is_NormErr() {
			return false
		}
	}
	{
		var _1_rel _dafny.Sequence = _source0.Get_().(m_PathNorm.NormResult_NormOk).Val
		_ = _1_rel
		return Companion_Default___.IsAllowedNormalized(surf, _1_rel)
	}
}
func (_static *CompanionStruct_Default___) LookupText(files _dafny.Sequence, targetRel _dafny.Sequence) _dafny.Sequence {
	goto TAIL_CALL_START
TAIL_CALL_START:
	if (_dafny.IntOfUint32((files).Cardinality())).Sign() == 0 {
		return _dafny.UnicodeSeqOfUtf8Bytes("")
	} else if _dafny.Companion_Sequence_.Equal(((files).Select(0).(TreeFile)).Dtor_rel(), targetRel) {
		return ((files).Select(0).(TreeFile)).Dtor_text()
	} else {
		var _in0 _dafny.Sequence = (files).Drop(1)
		_ = _in0
		var _in1 _dafny.Sequence = targetRel
		_ = _in1
		files = _in0
		targetRel = _in1
		goto TAIL_CALL_START
	}
}
func (_static *CompanionStruct_Default___) LookupBytes(files _dafny.Sequence, targetRel _dafny.Sequence) _dafny.Sequence {
	goto TAIL_CALL_START
TAIL_CALL_START:
	if (_dafny.IntOfUint32((files).Cardinality())).Sign() == 0 {
		return _dafny.SeqOf()
	} else if _dafny.Companion_Sequence_.Equal(((files).Select(0).(TreeFile)).Dtor_rel(), targetRel) {
		return ((files).Select(0).(TreeFile)).Dtor_utf8Bytes()
	} else {
		var _in0 _dafny.Sequence = (files).Drop(1)
		_ = _in0
		var _in1 _dafny.Sequence = targetRel
		_ = _in1
		files = _in0
		targetRel = _in1
		goto TAIL_CALL_START
	}
}
func (_static *CompanionStruct_Default___) SepBytes() _dafny.Sequence {
	return _dafny.SeqOf(uint8(10), uint8(10))
}
func (_static *CompanionStruct_Default___) JoinedAlwaysOnBytes(surf SurfaceConfig, files _dafny.Sequence) _dafny.Sequence {
	return Companion_Default___.JoinAlwaysOnBytesSeq((surf).Dtor_alwaysOn(), files)
}
func (_static *CompanionStruct_Default___) JoinAlwaysOnBytesSeq(paths _dafny.Sequence, files _dafny.Sequence) _dafny.Sequence {
	var _0___accumulator _dafny.Sequence = _dafny.SeqOf()
	_ = _0___accumulator
	goto TAIL_CALL_START
TAIL_CALL_START:
	if (_dafny.IntOfUint32((paths).Cardinality())).Sign() == 0 {
		return _dafny.Companion_Sequence_.Concatenate(_0___accumulator, _dafny.SeqOf())
	} else if (_dafny.IntOfUint32((paths).Cardinality())).Cmp(_dafny.One) == 0 {
		return _dafny.Companion_Sequence_.Concatenate(_0___accumulator, Companion_Default___.LookupBytes(files, (paths).Select(0).(_dafny.Sequence)))
	} else {
		_0___accumulator = _dafny.Companion_Sequence_.Concatenate(_0___accumulator, _dafny.Companion_Sequence_.Concatenate(Companion_Default___.LookupBytes(files, (paths).Select(0).(_dafny.Sequence)), Companion_Default___.SepBytes()))
		var _in0 _dafny.Sequence = (paths).Drop(1)
		_ = _in0
		var _in1 _dafny.Sequence = files
		_ = _in1
		paths = _in0
		files = _in1
		goto TAIL_CALL_START
	}
}
func (_static *CompanionStruct_Default___) JoinedAlwaysOnText(surf SurfaceConfig, files _dafny.Sequence) _dafny.Sequence {
	return Companion_Default___.JoinAlwaysOnTextSeq((surf).Dtor_alwaysOn(), files)
}
func (_static *CompanionStruct_Default___) JoinAlwaysOnTextSeq(paths _dafny.Sequence, files _dafny.Sequence) _dafny.Sequence {
	var _0___accumulator _dafny.Sequence = _dafny.SeqOf()
	_ = _0___accumulator
	goto TAIL_CALL_START
TAIL_CALL_START:
	if (_dafny.IntOfUint32((paths).Cardinality())).Sign() == 0 {
		return _dafny.Companion_Sequence_.Concatenate(_0___accumulator, _dafny.UnicodeSeqOfUtf8Bytes(""))
	} else if (_dafny.IntOfUint32((paths).Cardinality())).Cmp(_dafny.One) == 0 {
		return _dafny.Companion_Sequence_.Concatenate(_0___accumulator, Companion_Default___.LookupText(files, (paths).Select(0).(_dafny.Sequence)))
	} else {
		_0___accumulator = _dafny.Companion_Sequence_.Concatenate(_0___accumulator, _dafny.Companion_Sequence_.Concatenate(Companion_Default___.LookupText(files, (paths).Select(0).(_dafny.Sequence)), _dafny.UnicodeSeqOfUtf8Bytes("\n\n")))
		var _in0 _dafny.Sequence = (paths).Drop(1)
		_ = _in0
		var _in1 _dafny.Sequence = files
		_ = _in1
		paths = _in0
		files = _in1
		goto TAIL_CALL_START
	}
}
func (_static *CompanionStruct_Default___) SubstringAt(hay _dafny.Sequence, needle _dafny.Sequence, pos _dafny.Int) bool {
	return (((pos).Sign() != -1) && (((pos).Plus(_dafny.IntOfUint32((needle).Cardinality()))).Cmp(_dafny.IntOfUint32((hay).Cardinality())) <= 0)) && (_dafny.Companion_Sequence_.Equal((hay).Subsequence((pos).Uint32(), ((pos).Plus(_dafny.IntOfUint32((needle).Cardinality()))).Uint32()), needle))
}
func (_static *CompanionStruct_Default___) ContainsSubstring(hay _dafny.Sequence, needle _dafny.Sequence) bool {
	return _dafny.Quantifier(_dafny.IntegerRange(_dafny.Zero, (_dafny.IntOfUint32((hay).Cardinality())).Plus(_dafny.One)), false, func(_exists_var_0 _dafny.Int) bool {
		var _0_pos _dafny.Int
		_0_pos = interface{}(_exists_var_0).(_dafny.Int)
		return (((_0_pos).Sign() != -1) && ((_0_pos).Cmp(_dafny.IntOfUint32((hay).Cardinality())) <= 0)) && (Companion_Default___.SubstringAt(hay, needle, _0_pos))
	})
}
func (_static *CompanionStruct_Default___) CheckSubstringFrom(hay _dafny.Sequence, needle _dafny.Sequence, pos _dafny.Int) bool {
	if ((pos).Plus(_dafny.IntOfUint32((needle).Cardinality()))).Cmp(_dafny.IntOfUint32((hay).Cardinality())) > 0 {
		return false
	} else {
		return (Companion_Default___.SubstringAt(hay, needle, pos)) || (((pos).Cmp(_dafny.IntOfUint32((hay).Cardinality())) < 0) && (Companion_Default___.CheckSubstringFrom(hay, needle, (pos).Plus(_dafny.One))))
	}
}
func (_static *CompanionStruct_Default___) HasSubstring(hay _dafny.Sequence, needle _dafny.Sequence) bool {
	return Companion_Default___.CheckSubstringFrom(hay, needle, _dafny.Zero)
}
func (_static *CompanionStruct_Default___) Basename(p _dafny.Sequence) _dafny.Sequence {
	return Companion_Default___.LastSegmentFrom(p, _dafny.Zero, _dafny.Zero)
}
func (_static *CompanionStruct_Default___) LastSegmentFrom(p _dafny.Sequence, start _dafny.Int, i _dafny.Int) _dafny.Sequence {
	goto TAIL_CALL_START
TAIL_CALL_START:
	if (i).Cmp(_dafny.IntOfUint32((p).Cardinality())) == 0 {
		return (p).Drop((start).Uint32())
	} else if ((p).Select((i).Uint32()).(_dafny.CodePoint)) == (_dafny.CodePoint('/')) {
		var _in0 _dafny.Sequence = p
		_ = _in0
		var _in1 _dafny.Int = (i).Plus(_dafny.One)
		_ = _in1
		var _in2 _dafny.Int = (i).Plus(_dafny.One)
		_ = _in2
		p = _in0
		start = _in1
		i = _in2
		goto TAIL_CALL_START
	} else {
		var _in3 _dafny.Sequence = p
		_ = _in3
		var _in4 _dafny.Int = start
		_ = _in4
		var _in5 _dafny.Int = (i).Plus(_dafny.One)
		_ = _in5
		p = _in3
		start = _in4
		i = _in5
		goto TAIL_CALL_START
	}
}
func (_static *CompanionStruct_Default___) NoDupFileRels(files _dafny.Sequence) bool {
	return _dafny.Quantifier(_dafny.IntegerRange(_dafny.Zero, _dafny.IntOfUint32((files).Cardinality())), true, func(_forall_var_0 _dafny.Int) bool {
		var _0_i _dafny.Int
		_0_i = interface{}(_forall_var_0).(_dafny.Int)
		return _dafny.Quantifier(_dafny.IntegerRange((_0_i).Plus(_dafny.One), _dafny.IntOfUint32((files).Cardinality())), true, func(_forall_var_1 _dafny.Int) bool {
			var _1_j _dafny.Int
			_1_j = interface{}(_forall_var_1).(_dafny.Int)
			return !((((_0_i).Sign() != -1) && ((_0_i).Cmp(_1_j) < 0)) && ((_1_j).Cmp(_dafny.IntOfUint32((files).Cardinality())) < 0)) || (!_dafny.Companion_Sequence_.Equal(((files).Select((_0_i).Uint32()).(TreeFile)).Dtor_rel(), ((files).Select((_1_j).Uint32()).(TreeFile)).Dtor_rel()))
		})
	})
}
func (_static *CompanionStruct_Default___) IsWsByte(b uint8) bool {
	return ((((b) == (uint8(32))) || ((b) == (uint8(9)))) || ((b) == (uint8(10)))) || ((b) == (uint8(13)))
}
func (_static *CompanionStruct_Default___) HasNonWsContent(bs _dafny.Sequence) bool {
	return _dafny.Quantifier(_dafny.IntegerRange(_dafny.Zero, _dafny.IntOfUint32((bs).Cardinality())), false, func(_exists_var_0 _dafny.Int) bool {
		var _0_k _dafny.Int
		_0_k = interface{}(_exists_var_0).(_dafny.Int)
		return (((_0_k).Sign() != -1) && ((_0_k).Cmp(_dafny.IntOfUint32((bs).Cardinality())) < 0)) && (!(Companion_Default___.IsWsByte((bs).Select((_0_k).Uint32()).(uint8))))
	})
}
func (_static *CompanionStruct_Default___) CheckHasNonWsBytes(bs _dafny.Sequence, i _dafny.Int) bool {
	if (i).Cmp(_dafny.IntOfUint32((bs).Cardinality())) == 0 {
		return false
	} else {
		return (!(Companion_Default___.IsWsByte((bs).Select((i).Uint32()).(uint8)))) || (Companion_Default___.CheckHasNonWsBytes(bs, (i).Plus(_dafny.One)))
	}
}
func (_static *CompanionStruct_Default___) MustCheckScript(surf SurfaceConfig, rel _dafny.Sequence) bool {
	return (Companion_Default___.IsTopScript(rel)) || ((((surf).Dtor_compileSkillScripts()) && (Companion_Default___.IsSkillScriptFile(surf, rel))) && ((Companion_Default___.HasSuffix(rel, _dafny.UnicodeSeqOfUtf8Bytes(".go"))) || (Companion_Default___.HasSuffix(rel, _dafny.UnicodeSeqOfUtf8Bytes(".sh")))))
}
func (_static *CompanionStruct_Default___) CollectScriptPaths(surf SurfaceConfig, files _dafny.Sequence) _dafny.Set {
	if (_dafny.IntOfUint32((files).Cardinality())).Sign() == 0 {
		return _dafny.SetOf()
	} else {
		var _0_rest _dafny.Set = Companion_Default___.CollectScriptPaths(surf, (files).Take(((_dafny.IntOfUint32((files).Cardinality())).Minus(_dafny.One)).Uint32()))
		_ = _0_rest
		var _1_last TreeFile = (files).Select(((_dafny.IntOfUint32((files).Cardinality())).Minus(_dafny.One)).Uint32()).(TreeFile)
		_ = _1_last
		if (Companion_Default___.IsTopScript((_1_last).Dtor_rel())) || (Companion_Default___.IsSkillScriptFile(surf, (_1_last).Dtor_rel())) {
			return (_0_rest).Union(_dafny.SetOf((_1_last).Dtor_rel()))
		} else {
			return _0_rest
		}
	}
}
func (_static *CompanionStruct_Default___) ValidSkillEntry(surf SurfaceConfig, f TreeFile, bodyText _dafny.Sequence) bool {
	var _0_sname _dafny.Sequence = Companion_Default___.MatchSkillMd(surf, (f).Dtor_rel())
	_ = _0_sname
	return !((_dafny.IntOfUint32((_0_sname).Cardinality())).Sign() == 1) || (((((f).Dtor_fmHasDesc()) && (!((surf).Dtor_skillNameMustMatch()) || (_dafny.Companion_Sequence_.Equal((f).Dtor_fmName(), _0_sname)))) && (!((_dafny.IntOfUint32(((f).Dtor_fmName()).Cardinality())).Sign() == 1) || (_dafny.Companion_Sequence_.Equal((f).Dtor_fmName(), _0_sname)))) && (Companion_Default___.ContainsSubstring(bodyText, _0_sname)))
}
func (_static *CompanionStruct_Default___) ValidSubagentEntry(surf SurfaceConfig, opts ValidateOpts, f TreeFile) bool {
	var _0_aname _dafny.Sequence = Companion_Default___.MatchSubagent(surf, (f).Dtor_rel())
	_ = _0_aname
	return !((_dafny.IntOfUint32((_0_aname).Cardinality())).Sign() == 1) || (((((((opts).Dtor_allowSubagents()) && (!(((surf).Dtor_reservedSubagents()).Contains(_0_aname)))) && ((f).Dtor_fmHasDesc())) && (!((surf).Dtor_subagentRequiresMode()) || ((f).Dtor_fmSubagentOk()))) && (!((surf).Dtor_subagentFlatMd()) || (_dafny.Companion_Sequence_.Equal((f).Dtor_fmName(), _0_aname)))) && (!((surf).Dtor_subagentRequiresTools()) || ((f).Dtor_fmToolsOk())))
}
func (_static *CompanionStruct_Default___) ValidRefsEntry(surf SurfaceConfig, opts ValidateOpts, f TreeFile, haveScripts _dafny.Set) bool {
	return !((_dafny.Companion_Sequence_.Contains((surf).Dtor_alwaysOn(), (f).Dtor_rel())) || ((_dafny.IntOfUint32((Companion_Default___.MatchSkillMd(surf, (f).Dtor_rel())).Cardinality())).Sign() == 1)) || (_dafny.Quantifier(_dafny.IntegerRange(_dafny.Zero, _dafny.IntOfUint32(((f).Dtor_scriptRefs()).Cardinality())), true, func(_forall_var_0 _dafny.Int) bool {
		var _0_j _dafny.Int
		_0_j = interface{}(_forall_var_0).(_dafny.Int)
		return !(((_0_j).Sign() != -1) && ((_0_j).Cmp(_dafny.IntOfUint32(((f).Dtor_scriptRefs()).Cardinality())) < 0)) || ((((opts).Dtor_reservedScripts()).Contains(Companion_Default___.Basename(((f).Dtor_scriptRefs()).Select((_0_j).Uint32()).(_dafny.Sequence)))) || ((haveScripts).Contains(((f).Dtor_scriptRefs()).Select((_0_j).Uint32()).(_dafny.Sequence))))
	}))
}
func (_static *CompanionStruct_Default___) ValidateTree(surf SurfaceConfig, files _dafny.Sequence, opts ValidateOpts) _dafny.Sequence {
	var errs _dafny.Sequence = _dafny.EmptySeq
	_ = errs
	errs = _dafny.SeqOf()
	var _0_bodyBytes _dafny.Sequence
	_ = _0_bodyBytes
	_0_bodyBytes = Companion_Default___.JoinedAlwaysOnBytes(surf, files)
	var _1_bodyText _dafny.Sequence
	_ = _1_bodyText
	_1_bodyText = Companion_Default___.JoinedAlwaysOnText(surf, files)
	var _2_haveScripts _dafny.Set
	_ = _2_haveScripts
	_2_haveScripts = Companion_Default___.CollectScriptPaths(surf, files)
	if (_dafny.IntOfUint32((_0_bodyBytes).Cardinality())).Cmp((surf).Dtor_alwaysOnMaxBytes()) > 0 {
		errs = _dafny.Companion_Sequence_.Concatenate(errs, _dafny.SeqOf(_dafny.UnicodeSeqOfUtf8Bytes("always-on content exceeds UTF-8 byte cap")))
	}
	if ((surf).Dtor_rejectEmptyAlwaysOn()) && (!(Companion_Default___.CheckHasNonWsBytes(_0_bodyBytes, _dafny.Zero))) {
		errs = _dafny.Companion_Sequence_.Concatenate(errs, _dafny.SeqOf(_dafny.UnicodeSeqOfUtf8Bytes("always-on content must not be empty")))
	}
	var _3_i _dafny.Int
	_ = _3_i
	_3_i = _dafny.Zero
	for (_3_i).Cmp(_dafny.IntOfUint32((files).Cardinality())) < 0 {
		var _4_f TreeFile
		_ = _4_f
		_4_f = (files).Select((_3_i).Uint32()).(TreeFile)
		if !(Companion_Default___.IsAllowedNormalized(surf, (_4_f).Dtor_rel())) {
			errs = _dafny.Companion_Sequence_.Concatenate(errs, _dafny.SeqOf(_dafny.Companion_Sequence_.Concatenate(_dafny.UnicodeSeqOfUtf8Bytes("off-surface path: "), (_4_f).Dtor_rel())))
		}
		var _5_sname _dafny.Sequence
		_ = _5_sname
		_5_sname = Companion_Default___.MatchSkillMd(surf, (_4_f).Dtor_rel())
		if (_dafny.IntOfUint32((_5_sname).Cardinality())).Sign() == 1 {
			if !((_4_f).Dtor_fmHasDesc()) {
				errs = _dafny.Companion_Sequence_.Concatenate(errs, _dafny.SeqOf(_dafny.Companion_Sequence_.Concatenate(_dafny.UnicodeSeqOfUtf8Bytes("skill missing description: "), (_4_f).Dtor_rel())))
			}
			if ((surf).Dtor_skillNameMustMatch()) && (!_dafny.Companion_Sequence_.Equal((_4_f).Dtor_fmName(), _5_sname)) {
				errs = _dafny.Companion_Sequence_.Concatenate(errs, _dafny.SeqOf(_dafny.Companion_Sequence_.Concatenate(_dafny.UnicodeSeqOfUtf8Bytes("skill frontmatter name mismatch: "), (_4_f).Dtor_rel())))
			} else if ((_dafny.IntOfUint32(((_4_f).Dtor_fmName()).Cardinality())).Sign() == 1) && (!_dafny.Companion_Sequence_.Equal((_4_f).Dtor_fmName(), _5_sname)) {
				errs = _dafny.Companion_Sequence_.Concatenate(errs, _dafny.SeqOf(_dafny.Companion_Sequence_.Concatenate(_dafny.UnicodeSeqOfUtf8Bytes("skill frontmatter name overrides directory: "), (_4_f).Dtor_rel())))
			}
			if !(Companion_Default___.HasSubstring(_1_bodyText, _5_sname)) {
				errs = _dafny.Companion_Sequence_.Concatenate(errs, _dafny.SeqOf(_dafny.Companion_Sequence_.Concatenate(_dafny.UnicodeSeqOfUtf8Bytes("untriggered skill: "), _5_sname)))
			}
		}
		var _6_aname _dafny.Sequence
		_ = _6_aname
		_6_aname = Companion_Default___.MatchSubagent(surf, (_4_f).Dtor_rel())
		if (_dafny.IntOfUint32((_6_aname).Cardinality())).Sign() == 1 {
			if !((opts).Dtor_allowSubagents()) {
				errs = _dafny.Companion_Sequence_.Concatenate(errs, _dafny.SeqOf(_dafny.UnicodeSeqOfUtf8Bytes("subagents disabled on this benchmark")))
			}
			if ((surf).Dtor_reservedSubagents()).Contains(_6_aname) {
				errs = _dafny.Companion_Sequence_.Concatenate(errs, _dafny.SeqOf(_dafny.Companion_Sequence_.Concatenate(_dafny.UnicodeSeqOfUtf8Bytes("subagent collides with reserved built-in: "), _6_aname)))
			}
			if (!((_4_f).Dtor_fmHasDesc())) || (((surf).Dtor_subagentRequiresMode()) && (!((_4_f).Dtor_fmSubagentOk()))) {
				errs = _dafny.Companion_Sequence_.Concatenate(errs, _dafny.SeqOf(_dafny.Companion_Sequence_.Concatenate(_dafny.UnicodeSeqOfUtf8Bytes("subagent missing required frontmatter: "), (_4_f).Dtor_rel())))
			}
			if ((surf).Dtor_subagentFlatMd()) && (!_dafny.Companion_Sequence_.Equal((_4_f).Dtor_fmName(), _6_aname)) {
				errs = _dafny.Companion_Sequence_.Concatenate(errs, _dafny.SeqOf(_dafny.Companion_Sequence_.Concatenate(_dafny.UnicodeSeqOfUtf8Bytes("subagent name must match file stem: "), (_4_f).Dtor_rel())))
			}
			if ((surf).Dtor_subagentRequiresTools()) && (!((_4_f).Dtor_fmToolsOk())) {
				errs = _dafny.Companion_Sequence_.Concatenate(errs, _dafny.SeqOf(_dafny.Companion_Sequence_.Concatenate(_dafny.UnicodeSeqOfUtf8Bytes("subagent requires explicit valid tools list: "), (_4_f).Dtor_rel())))
			}
		}
		if (Companion_Default___.MustCheckScript(surf, (_4_f).Dtor_rel())) && (!((_4_f).Dtor_scriptSyntaxOk())) {
			errs = _dafny.Companion_Sequence_.Concatenate(errs, _dafny.SeqOf(_dafny.Companion_Sequence_.Concatenate(_dafny.UnicodeSeqOfUtf8Bytes("script syntax/compile error: "), (_4_f).Dtor_rel())))
		}
		if (_dafny.Companion_Sequence_.Contains((surf).Dtor_alwaysOn(), (_4_f).Dtor_rel())) || ((_dafny.IntOfUint32((_5_sname).Cardinality())).Sign() == 1) {
			var _7_j _dafny.Int
			_ = _7_j
			_7_j = _dafny.Zero
			for (_7_j).Cmp(_dafny.IntOfUint32(((_4_f).Dtor_scriptRefs()).Cardinality())) < 0 {
				var _8_r _dafny.Sequence
				_ = _8_r
				_8_r = ((_4_f).Dtor_scriptRefs()).Select((_7_j).Uint32()).(_dafny.Sequence)
				if (!(((opts).Dtor_reservedScripts()).Contains(Companion_Default___.Basename(_8_r)))) && (!((_2_haveScripts).Contains(_8_r))) {
					errs = _dafny.Companion_Sequence_.Concatenate(errs, _dafny.SeqOf(_dafny.Companion_Sequence_.Concatenate(_dafny.Companion_Sequence_.Concatenate((_4_f).Dtor_rel(), _dafny.UnicodeSeqOfUtf8Bytes(" invokes missing script: ")), _8_r)))
				}
				_7_j = (_7_j).Plus(_dafny.One)
			}
		}
		_3_i = (_3_i).Plus(_dafny.One)
	}
	return errs
}

// End of class Default__

// Definition of datatype SurfaceConfig
type SurfaceConfig struct {
	Data_SurfaceConfig_
}

func (_this SurfaceConfig) Get_() Data_SurfaceConfig_ {
	return _this.Data_SurfaceConfig_
}

type Data_SurfaceConfig_ interface {
	isSurfaceConfig()
}

type CompanionStruct_SurfaceConfig_ struct {
}

var Companion_SurfaceConfig_ = CompanionStruct_SurfaceConfig_{}

type SurfaceConfig_SurfaceConfig struct {
	Name                  _dafny.Sequence
	AlwaysOn              _dafny.Sequence
	AlwaysOnMaxBytes      _dafny.Int
	SkillDir              _dafny.Sequence
	SkillNameMustMatch    bool
	SubagentDir           _dafny.Sequence
	SubagentFlatMd        bool
	SubagentRequiresMode  bool
	SubagentRequiresTools bool
	ReservedSubagents     _dafny.Set
	HooksFile             _dafny.Sequence
	PluginDir             _dafny.Sequence
	CompileSkillScripts   bool
	RejectEmptyAlwaysOn   bool
}

func (SurfaceConfig_SurfaceConfig) isSurfaceConfig() {}

func (CompanionStruct_SurfaceConfig_) Create_SurfaceConfig_(Name _dafny.Sequence, AlwaysOn _dafny.Sequence, AlwaysOnMaxBytes _dafny.Int, SkillDir _dafny.Sequence, SkillNameMustMatch bool, SubagentDir _dafny.Sequence, SubagentFlatMd bool, SubagentRequiresMode bool, SubagentRequiresTools bool, ReservedSubagents _dafny.Set, HooksFile _dafny.Sequence, PluginDir _dafny.Sequence, CompileSkillScripts bool, RejectEmptyAlwaysOn bool) SurfaceConfig {
	return SurfaceConfig{SurfaceConfig_SurfaceConfig{Name, AlwaysOn, AlwaysOnMaxBytes, SkillDir, SkillNameMustMatch, SubagentDir, SubagentFlatMd, SubagentRequiresMode, SubagentRequiresTools, ReservedSubagents, HooksFile, PluginDir, CompileSkillScripts, RejectEmptyAlwaysOn}}
}

func (_this SurfaceConfig) Is_SurfaceConfig() bool {
	_, ok := _this.Get_().(SurfaceConfig_SurfaceConfig)
	return ok
}

func (CompanionStruct_SurfaceConfig_) Default() SurfaceConfig {
	return Companion_SurfaceConfig_.Create_SurfaceConfig_(_dafny.EmptySeq, _dafny.EmptySeq, _dafny.Zero, _dafny.EmptySeq, false, _dafny.EmptySeq, false, false, false, _dafny.EmptySet, _dafny.EmptySeq, _dafny.EmptySeq, false, false)
}

func (_this SurfaceConfig) Dtor_name() _dafny.Sequence {
	return _this.Get_().(SurfaceConfig_SurfaceConfig).Name
}

func (_this SurfaceConfig) Dtor_alwaysOn() _dafny.Sequence {
	return _this.Get_().(SurfaceConfig_SurfaceConfig).AlwaysOn
}

func (_this SurfaceConfig) Dtor_alwaysOnMaxBytes() _dafny.Int {
	return _this.Get_().(SurfaceConfig_SurfaceConfig).AlwaysOnMaxBytes
}

func (_this SurfaceConfig) Dtor_skillDir() _dafny.Sequence {
	return _this.Get_().(SurfaceConfig_SurfaceConfig).SkillDir
}

func (_this SurfaceConfig) Dtor_skillNameMustMatch() bool {
	return _this.Get_().(SurfaceConfig_SurfaceConfig).SkillNameMustMatch
}

func (_this SurfaceConfig) Dtor_subagentDir() _dafny.Sequence {
	return _this.Get_().(SurfaceConfig_SurfaceConfig).SubagentDir
}

func (_this SurfaceConfig) Dtor_subagentFlatMd() bool {
	return _this.Get_().(SurfaceConfig_SurfaceConfig).SubagentFlatMd
}

func (_this SurfaceConfig) Dtor_subagentRequiresMode() bool {
	return _this.Get_().(SurfaceConfig_SurfaceConfig).SubagentRequiresMode
}

func (_this SurfaceConfig) Dtor_subagentRequiresTools() bool {
	return _this.Get_().(SurfaceConfig_SurfaceConfig).SubagentRequiresTools
}

func (_this SurfaceConfig) Dtor_reservedSubagents() _dafny.Set {
	return _this.Get_().(SurfaceConfig_SurfaceConfig).ReservedSubagents
}

func (_this SurfaceConfig) Dtor_hooksFile() _dafny.Sequence {
	return _this.Get_().(SurfaceConfig_SurfaceConfig).HooksFile
}

func (_this SurfaceConfig) Dtor_pluginDir() _dafny.Sequence {
	return _this.Get_().(SurfaceConfig_SurfaceConfig).PluginDir
}

func (_this SurfaceConfig) Dtor_compileSkillScripts() bool {
	return _this.Get_().(SurfaceConfig_SurfaceConfig).CompileSkillScripts
}

func (_this SurfaceConfig) Dtor_rejectEmptyAlwaysOn() bool {
	return _this.Get_().(SurfaceConfig_SurfaceConfig).RejectEmptyAlwaysOn
}

func (_this SurfaceConfig) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case SurfaceConfig_SurfaceConfig:
		{
			return "SurfaceSpecMod.SurfaceConfig.SurfaceConfig" + "(" + data.Name.VerbatimString(true) + ", " + _dafny.String(data.AlwaysOn) + ", " + _dafny.String(data.AlwaysOnMaxBytes) + ", " + data.SkillDir.VerbatimString(true) + ", " + _dafny.String(data.SkillNameMustMatch) + ", " + data.SubagentDir.VerbatimString(true) + ", " + _dafny.String(data.SubagentFlatMd) + ", " + _dafny.String(data.SubagentRequiresMode) + ", " + _dafny.String(data.SubagentRequiresTools) + ", " + _dafny.String(data.ReservedSubagents) + ", " + data.HooksFile.VerbatimString(true) + ", " + data.PluginDir.VerbatimString(true) + ", " + _dafny.String(data.CompileSkillScripts) + ", " + _dafny.String(data.RejectEmptyAlwaysOn) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this SurfaceConfig) Equals(other SurfaceConfig) bool {
	switch data1 := _this.Get_().(type) {
	case SurfaceConfig_SurfaceConfig:
		{
			data2, ok := other.Get_().(SurfaceConfig_SurfaceConfig)
			return ok && data1.Name.Equals(data2.Name) && data1.AlwaysOn.Equals(data2.AlwaysOn) && data1.AlwaysOnMaxBytes.Cmp(data2.AlwaysOnMaxBytes) == 0 && data1.SkillDir.Equals(data2.SkillDir) && data1.SkillNameMustMatch == data2.SkillNameMustMatch && data1.SubagentDir.Equals(data2.SubagentDir) && data1.SubagentFlatMd == data2.SubagentFlatMd && data1.SubagentRequiresMode == data2.SubagentRequiresMode && data1.SubagentRequiresTools == data2.SubagentRequiresTools && data1.ReservedSubagents.Equals(data2.ReservedSubagents) && data1.HooksFile.Equals(data2.HooksFile) && data1.PluginDir.Equals(data2.PluginDir) && data1.CompileSkillScripts == data2.CompileSkillScripts && data1.RejectEmptyAlwaysOn == data2.RejectEmptyAlwaysOn
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this SurfaceConfig) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(SurfaceConfig)
	return ok && _this.Equals(typed)
}

func Type_SurfaceConfig_() _dafny.TypeDescriptor {
	return type_SurfaceConfig_{}
}

type type_SurfaceConfig_ struct {
}

func (_this type_SurfaceConfig_) Default() interface{} {
	return Companion_SurfaceConfig_.Default()
}

func (_this type_SurfaceConfig_) String() string {
	return "SurfaceSpecMod.SurfaceConfig"
}
func (_this SurfaceConfig) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = SurfaceConfig{}

// End of datatype SurfaceConfig

// Definition of datatype TreeFile
type TreeFile struct {
	Data_TreeFile_
}

func (_this TreeFile) Get_() Data_TreeFile_ {
	return _this.Data_TreeFile_
}

type Data_TreeFile_ interface {
	isTreeFile()
}

type CompanionStruct_TreeFile_ struct {
}

var Companion_TreeFile_ = CompanionStruct_TreeFile_{}

type TreeFile_TreeFile struct {
	Rel            _dafny.Sequence
	Text           _dafny.Sequence
	Utf8Bytes      _dafny.Sequence
	FmHasDesc      bool
	FmName         _dafny.Sequence
	FmSubagentOk   bool
	FmToolsOk      bool
	ScriptSyntaxOk bool
	ScriptRefs     _dafny.Sequence
}

func (TreeFile_TreeFile) isTreeFile() {}

func (CompanionStruct_TreeFile_) Create_TreeFile_(Rel _dafny.Sequence, Text _dafny.Sequence, Utf8Bytes _dafny.Sequence, FmHasDesc bool, FmName _dafny.Sequence, FmSubagentOk bool, FmToolsOk bool, ScriptSyntaxOk bool, ScriptRefs _dafny.Sequence) TreeFile {
	return TreeFile{TreeFile_TreeFile{Rel, Text, Utf8Bytes, FmHasDesc, FmName, FmSubagentOk, FmToolsOk, ScriptSyntaxOk, ScriptRefs}}
}

func (_this TreeFile) Is_TreeFile() bool {
	_, ok := _this.Get_().(TreeFile_TreeFile)
	return ok
}

func (CompanionStruct_TreeFile_) Default() TreeFile {
	return Companion_TreeFile_.Create_TreeFile_(_dafny.EmptySeq, _dafny.EmptySeq, _dafny.EmptySeq, false, _dafny.EmptySeq, false, false, false, _dafny.EmptySeq)
}

func (_this TreeFile) Dtor_rel() _dafny.Sequence {
	return _this.Get_().(TreeFile_TreeFile).Rel
}

func (_this TreeFile) Dtor_text() _dafny.Sequence {
	return _this.Get_().(TreeFile_TreeFile).Text
}

func (_this TreeFile) Dtor_utf8Bytes() _dafny.Sequence {
	return _this.Get_().(TreeFile_TreeFile).Utf8Bytes
}

func (_this TreeFile) Dtor_fmHasDesc() bool {
	return _this.Get_().(TreeFile_TreeFile).FmHasDesc
}

func (_this TreeFile) Dtor_fmName() _dafny.Sequence {
	return _this.Get_().(TreeFile_TreeFile).FmName
}

func (_this TreeFile) Dtor_fmSubagentOk() bool {
	return _this.Get_().(TreeFile_TreeFile).FmSubagentOk
}

func (_this TreeFile) Dtor_fmToolsOk() bool {
	return _this.Get_().(TreeFile_TreeFile).FmToolsOk
}

func (_this TreeFile) Dtor_scriptSyntaxOk() bool {
	return _this.Get_().(TreeFile_TreeFile).ScriptSyntaxOk
}

func (_this TreeFile) Dtor_scriptRefs() _dafny.Sequence {
	return _this.Get_().(TreeFile_TreeFile).ScriptRefs
}

func (_this TreeFile) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case TreeFile_TreeFile:
		{
			return "SurfaceSpecMod.TreeFile.TreeFile" + "(" + data.Rel.VerbatimString(true) + ", " + data.Text.VerbatimString(true) + ", " + _dafny.String(data.Utf8Bytes) + ", " + _dafny.String(data.FmHasDesc) + ", " + data.FmName.VerbatimString(true) + ", " + _dafny.String(data.FmSubagentOk) + ", " + _dafny.String(data.FmToolsOk) + ", " + _dafny.String(data.ScriptSyntaxOk) + ", " + _dafny.String(data.ScriptRefs) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this TreeFile) Equals(other TreeFile) bool {
	switch data1 := _this.Get_().(type) {
	case TreeFile_TreeFile:
		{
			data2, ok := other.Get_().(TreeFile_TreeFile)
			return ok && data1.Rel.Equals(data2.Rel) && data1.Text.Equals(data2.Text) && data1.Utf8Bytes.Equals(data2.Utf8Bytes) && data1.FmHasDesc == data2.FmHasDesc && data1.FmName.Equals(data2.FmName) && data1.FmSubagentOk == data2.FmSubagentOk && data1.FmToolsOk == data2.FmToolsOk && data1.ScriptSyntaxOk == data2.ScriptSyntaxOk && data1.ScriptRefs.Equals(data2.ScriptRefs)
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this TreeFile) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(TreeFile)
	return ok && _this.Equals(typed)
}

func Type_TreeFile_() _dafny.TypeDescriptor {
	return type_TreeFile_{}
}

type type_TreeFile_ struct {
}

func (_this type_TreeFile_) Default() interface{} {
	return Companion_TreeFile_.Default()
}

func (_this type_TreeFile_) String() string {
	return "SurfaceSpecMod.TreeFile"
}
func (_this TreeFile) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = TreeFile{}

// End of datatype TreeFile

// Definition of datatype ValidateOpts
type ValidateOpts struct {
	Data_ValidateOpts_
}

func (_this ValidateOpts) Get_() Data_ValidateOpts_ {
	return _this.Data_ValidateOpts_
}

type Data_ValidateOpts_ interface {
	isValidateOpts()
}

type CompanionStruct_ValidateOpts_ struct {
}

var Companion_ValidateOpts_ = CompanionStruct_ValidateOpts_{}

type ValidateOpts_ValidateOpts struct {
	AllowSubagents  bool
	ReservedScripts _dafny.Set
}

func (ValidateOpts_ValidateOpts) isValidateOpts() {}

func (CompanionStruct_ValidateOpts_) Create_ValidateOpts_(AllowSubagents bool, ReservedScripts _dafny.Set) ValidateOpts {
	return ValidateOpts{ValidateOpts_ValidateOpts{AllowSubagents, ReservedScripts}}
}

func (_this ValidateOpts) Is_ValidateOpts() bool {
	_, ok := _this.Get_().(ValidateOpts_ValidateOpts)
	return ok
}

func (CompanionStruct_ValidateOpts_) Default() ValidateOpts {
	return Companion_ValidateOpts_.Create_ValidateOpts_(false, _dafny.EmptySet)
}

func (_this ValidateOpts) Dtor_allowSubagents() bool {
	return _this.Get_().(ValidateOpts_ValidateOpts).AllowSubagents
}

func (_this ValidateOpts) Dtor_reservedScripts() _dafny.Set {
	return _this.Get_().(ValidateOpts_ValidateOpts).ReservedScripts
}

func (_this ValidateOpts) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case ValidateOpts_ValidateOpts:
		{
			return "SurfaceSpecMod.ValidateOpts.ValidateOpts" + "(" + _dafny.String(data.AllowSubagents) + ", " + _dafny.String(data.ReservedScripts) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this ValidateOpts) Equals(other ValidateOpts) bool {
	switch data1 := _this.Get_().(type) {
	case ValidateOpts_ValidateOpts:
		{
			data2, ok := other.Get_().(ValidateOpts_ValidateOpts)
			return ok && data1.AllowSubagents == data2.AllowSubagents && data1.ReservedScripts.Equals(data2.ReservedScripts)
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this ValidateOpts) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(ValidateOpts)
	return ok && _this.Equals(typed)
}

func Type_ValidateOpts_() _dafny.TypeDescriptor {
	return type_ValidateOpts_{}
}

type type_ValidateOpts_ struct {
}

func (_this type_ValidateOpts_) Default() interface{} {
	return Companion_ValidateOpts_.Default()
}

func (_this type_ValidateOpts_) String() string {
	return "SurfaceSpecMod.ValidateOpts"
}
func (_this ValidateOpts) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = ValidateOpts{}

// End of datatype ValidateOpts
