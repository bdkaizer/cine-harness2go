//go:build oracle

package ledger_test

import (
	"strings"
	"testing"

	"github.com/bdkaizer/cine-harness2go/internal/core/ledger"
	"github.com/bdkaizer/cine-harness2go/internal/oracle/LedgerSpec"
	"github.com/bdkaizer/cine-harness2go/internal/oracle/dafny"
)

func FuzzLedgerVsDafnyOracle(f *testing.F) {
	f.Add(1, "base1,inv1,dom1,agg1", "inv1,dom1,agg1")
	f.Add(1, "base1,inv1,inv1,agg1", "inv1,dom1,agg1")
	f.Add(2, "base1,base2,inv1,dom1,inv2,dom2,agg1,agg2", "inv1,dom1,inv2,dom2,agg1")

	f.Fuzz(func(t *testing.T, k int, rollCSV, sessCSV string) {
		if k < 1 || k > 8 {
			return
		}
		goLed := ledger.New("agg", "fuzz", k)
		dfyLed := LedgerSpec.New_Ledger_()
		dfyLed.Ctor__(
			dafny.UnicodeSeqOfUtf8Bytes("agg"),
			dafny.UnicodeSeqOfUtf8Bytes("fuzz"),
			dafny.IntOfInt64(int64(k)),
		)

		for _, lbl := range splitNonEmpty(rollCSV) {
			goLed.Rollout(lbl, 0, false)
			dfyLed.Rollout(dafny.UnicodeSeqOfUtf8Bytes(lbl))
		}
		for _, lbl := range splitNonEmpty(sessCSV) {
			goLed.Session(lbl, 0, false, 1)
			dfyLed.Session(dafny.UnicodeSeqOfUtf8Bytes(lbl), dafny.IntOfInt64(1))
		}

		goOK := goLed.AssertIdentity() == nil
		dfyOK := dfyLed.AssertIdentity()
		if goOK != dfyOK {
			t.Fatalf("Ledger oracle mismatch for k=%d roll=%q sess=%q: go=%v dafny=%v", k, rollCSV, sessCSV, goOK, dfyOK)
		}
	})
}

func splitNonEmpty(csv string) []string {
	if csv == "" {
		return nil
	}
	parts := strings.Split(csv, ",")
	if len(parts) > 40 {
		parts = parts[:40]
	}
	return parts
}
