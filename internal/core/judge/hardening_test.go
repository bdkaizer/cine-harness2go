package judge

import (
	"math"
	"testing"
)

func TestHasGradeAndIntPtrFromAnyHardening(t *testing.T) {
	neg := -1
	pos := 5
	zero := 0
	if HasGrade(&neg, &pos) {
		t.Fatalf("HasGrade(-1, 5) = true, want false")
	}
	if !HasGrade(&zero, &pos) {
		t.Fatalf("HasGrade(0, 5) = false, want true")
	}
	if got := intPtrFromAny(float64(1.9)); got != nil {
		t.Fatalf("intPtrFromAny(1.9) = %d, want nil", *got)
	}
	if got := intPtrFromAny(math.NaN()); got != nil {
		t.Fatalf("intPtrFromAny(NaN) = %d, want nil", *got)
	}
	if got := intPtrFromAny(float64(3.0)); got == nil || *got != 3 {
		t.Fatalf("intPtrFromAny(3.0) = %v, want 3", got)
	}
}

func TestMergeDoesNotPreserveStaleRowWithEmptyIdentity(t *testing.T) {
	p, c := 1, 1
	oldRows := []Scored{{TaskID: "t1", Mode: "agg", K: 1, NPassed: &p, NCriteria: &c}}
	newRows := []Scored{{TaskID: "t1", Mode: "agg", K: 1, Error: "judge failed"}}
	merged := Merge(oldRows, newRows)
	if len(merged) != 1 || merged[0].Graded() {
		t.Fatalf("Merge kept stale row when RunID/SelectedAt were empty: %+v", merged)
	}
}
