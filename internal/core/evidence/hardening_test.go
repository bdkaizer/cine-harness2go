package evidence

import "testing"

func TestValidatePathSegmentRejectsTraversal(t *testing.T) {
	for _, bad := range []string{"", ".", "..", "../escape", "a/b", `a\b`, "bad\x00name"} {
		if err := validatePathSegment(bad, "label"); err == nil {
			t.Fatalf("validatePathSegment(%q) = nil, want error", bad)
		}
	}
	for _, good := range []string{"agg1", "inv_1", "c-2.txt"} {
		if err := validatePathSegment(good, "label"); err != nil {
			t.Fatalf("validatePathSegment(%q) = %v, want nil", good, err)
		}
	}
}
