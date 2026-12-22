package ledger_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/bdkaizer/cine-harness2go/internal/core/ledger"
)

type goldenSelectionAndLabels struct {
	Schedules []struct {
		Mode      string   `json:"mode"`
		K         int      `json:"k"`
		ExpectedR int      `json:"expected_R"`
		ExpectedP int      `json:"expected_P"`
		Rollouts  []string `json:"rollouts"`
		Sessions  []string `json:"sessions"`
		Finals    []string `json:"finals"`
	} `json:"schedules"`
}

func TestGoldenSchedules(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "golden", "selection_and_labels.json"))
	if err != nil {
		t.Fatal(err)
	}
	var g goldenSelectionAndLabels
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatal(err)
	}
	for _, sc := range g.Schedules {
		r, s, f, err := ledger.CanonicalLabels(sc.Mode, sc.K)
		if err != nil {
			t.Fatalf("%s k=%d: %v", sc.Mode, sc.K, err)
		}
		if !reflect.DeepEqual(r, sc.Rollouts) || !reflect.DeepEqual(s, sc.Sessions) || !reflect.DeepEqual(f, sc.Finals) {
			t.Fatalf("%s k=%d mismatch:\ngot  r=%v s=%v f=%v\nwant r=%v s=%v f=%v",
				sc.Mode, sc.K, r, s, f, sc.Rollouts, sc.Sessions, sc.Finals)
		}
	}
}

func TestCanonicalSchedulesAllK(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{"agg", "seq"} {
		for k := 1; k <= 64; k++ {
			r, s, f, err := ledger.CanonicalLabels(mode, k)
			if err != nil {
				t.Fatalf("%s k=%d: %v", mode, k, err)
			}
			if len(r) != 4*k || len(s) != 3*k || len(f) != k {
				t.Fatalf("%s k=%d lengths = (%d, %d, %d)", mode, k, len(r), len(s), len(f))
			}
			led := ledger.New(mode, "task-1", k)
			for _, lbl := range r {
				led.Rollout(lbl, 0.25, false)
			}
			for idx, lbl := range s {
				att := 1 + (idx % 2)
				led.Session(lbl, 0.5, false, att)
			}
			if err := led.AssertIdentity(); err != nil {
				t.Fatalf("%s k=%d AssertIdentity failed: %v", mode, k, err)
			}
		}
	}
}

func TestCanonicalSchedulesNoDup(t *testing.T) {
	t.Parallel()

	led := ledger.New("agg", "t1", 1)
	for _, lbl := range []string{"base1", "inv1", "inv1", "agg1"} {
		led.Rollout(lbl, 0, false)
	}
	for _, lbl := range []string{"inv1", "dom1", "agg1"} {
		led.Session(lbl, 0, false, 1)
	}
	var bErr *ledger.BudgetError
	if err := led.AssertIdentity(); !errors.As(err, &bErr) {
		t.Fatalf("expected *BudgetError on duplicate label despite R=4, P=3; got %v", err)
	}
}

func TestLedgerAttemptsSeparateFromSessionCount(t *testing.T) {
	t.Parallel()

	led := ledger.New("seq", "t1", 2)
	r, s, _, err := ledger.CanonicalLabels("seq", 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, lbl := range r {
		led.Rollout(lbl, 0, false)
	}
	for _, lbl := range s {
		led.Session(lbl, 1.5, false, 2)
	}
	if err := led.AssertIdentity(); err != nil {
		t.Fatalf("retries should not break P=3k identity: %v", err)
	}
	snap := led.Snapshot()
	if snap.P != 6 || snap.SessionAttempts != 12 {
		t.Fatalf("P=%d, SessionAttempts=%d; want 6 and 12", snap.P, snap.SessionAttempts)
	}
}
