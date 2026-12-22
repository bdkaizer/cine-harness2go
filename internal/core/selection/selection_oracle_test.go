//go:build oracle

package selection_test

import (
	"fmt"
	"reflect"
	"testing"
	"unicode/utf8"

	"github.com/bdkaizer/cine-harness2go/internal/core/selection"
	"github.com/bdkaizer/cine-harness2go/internal/core/spec"
	"github.com/bdkaizer/cine-harness2go/internal/oracle/SelectionSpec"
	"github.com/bdkaizer/cine-harness2go/internal/oracle/dafny"
)

func FuzzParseChoiceVsDafnyOracle(f *testing.F) {
	f.Add("<why>best</why>\n```choice\nA\n```")
	f.Add("noise ```choice\n  B \n``` trailing ```choice\nA\n```")
	f.Add("```choice\nZ\n```")
	f.Add("```choice\nA B\n```")
	f.Add("no fence here")

	goMap := map[string]string{"A": "agg1", "B": "agg2", "AA": "c1"}
	mb := dafny.NewMapBuilder()
	for k, v := range goMap {
		mb.Add(dafny.UnicodeSeqOfUtf8Bytes(k), dafny.UnicodeSeqOfUtf8Bytes(v))
	}
	dfyMap := mb.ToMap()

	f.Fuzz(func(t *testing.T, reply string) {
		if !utf8.ValidString(reply) {
			return
		}
		_, goLbl, goOK := selection.ParseChoice(reply, goMap)
		dfyOpt := SelectionSpec.Companion_Default___.ParseChoice(dafny.UnicodeSeqOfUtf8Bytes(reply), dfyMap)

		if goOK != dfyOpt.Is_Some() {
			t.Fatalf("ParseChoice(%q) ok mismatch: go=%v dfy=%v", reply, goOK, dfyOpt.Is_Some())
		}
		if goOK {
			dfyLbl := dfyOpt.Dtor_val().(dafny.Sequence).VerbatimString(false)
			if goLbl != dfyLbl {
				t.Fatalf("ParseChoice(%q) label mismatch: go=%q dfy=%q", reply, goLbl, dfyLbl)
			}
		}
	})
}

func FuzzBuildPoolAndFallbackVsDafnyOracle(f *testing.F) {
	f.Add(uint8(0b10110111), true, true)
	f.Add(uint8(0b00101000), true, false)
	f.Add(uint8(0b11111111), false, true)
	f.Add(uint8(0b00000000), true, true)

	f.Fuzz(func(t *testing.T, mask uint8, stateDeliv, finalsPool bool) {
		var goCands []selection.CandidateInput
		var dfyElems []any
		for i := range 4 {
			lbl := fmt.Sprintf("agg%d", i+1)
			if i == 0 && !finalsPool {
				lbl = "base1"
			}
			okBit := (mask & (1 << (2 * i))) != 0
			delivBit := (mask & (1 << (2*i + 1))) != 0
			trajBit := (i%2 == 0)

			delivTxt := ""
			if delivBit {
				delivTxt = "Total: 10"
			}
			trajTxt := ""
			if trajBit {
				trajTxt = "[ACTION] run"
			}
			goCands = append(goCands, selection.CandidateInput{
				View:            spec.RunView{Label: lbl, OK: okBit, Delivered: delivBit},
				DeliverableText: delivTxt,
				TrajectoryText:  trajTxt,
			})
			dfyElems = append(dfyElems, SelectionSpec.Companion_CandidateInput_.Create_CandidateInput_(
				dafny.UnicodeSeqOfUtf8Bytes(lbl),
				okBit,
				delivBit,
				delivBit,
				trajBit,
			))
		}

		goRes := selection.BuildPool(goCands, stateDeliv)
		dfyPool, dfyDropped, dfyEv := SelectionSpec.Companion_Default___.BuildPool(dafny.SeqOf(dfyElems...), stateDeliv)

		goPoolLabels := make([]string, len(goRes.Pool))
		for i, rv := range goRes.Pool {
			goPoolLabels[i] = rv.Label
		}
		if !reflect.DeepEqual(goPoolLabels, dafnySeqToStrings(dfyPool)) {
			t.Fatalf("BuildPool pool mismatch: go=%v dfy=%v", goPoolLabels, dafnySeqToStrings(dfyPool))
		}
		if !reflect.DeepEqual(goRes.Dropped, dafnySeqToStrings(dfyDropped)) {
			t.Fatalf("BuildPool dropped mismatch: go=%v dfy=%v", goRes.Dropped, dafnySeqToStrings(dfyDropped))
		}
		wantEv := selection.EvidenceDeliverable
		if dfyEv.Is_EvTrajectory() {
			wantEv = selection.EvidenceTrajectory
		}
		if goRes.Evidence != wantEv {
			t.Fatalf("BuildPool evidence mismatch: go=%q dfy=%q", goRes.Evidence, wantEv)
		}

		if len(goPoolLabels) > 0 {
			poolKind := "mixed"
			if finalsPool {
				poolKind = "finals"
			}
			goFB, goFBOK := selection.Fallback(goPoolLabels, poolKind)
			dfyFB := SelectionSpec.Companion_Default___.Fallback(dfyPool, dafny.UnicodeSeqOfUtf8Bytes(poolKind))
			if goFBOK != dfyFB.Is_Some() {
				t.Fatalf("Fallback ok mismatch: go=%v dfy=%v", goFBOK, dfyFB.Is_Some())
			}
			if goFBOK && goFB != dfyFB.Dtor_val().(dafny.Sequence).VerbatimString(false) {
				t.Fatalf("Fallback val mismatch: go=%q dfy=%q", goFB, dfyFB.Dtor_val().(dafny.Sequence).VerbatimString(false))
			}
		}
	})
}

func dafnySeqToStrings(seq dafny.Sequence) []string {
	n := int(seq.Cardinality())
	out := make([]string, n)
	for i := range n {
		out[i] = seq.Select(uint32(i)).(dafny.Sequence).VerbatimString(false)
	}
	return out
}
