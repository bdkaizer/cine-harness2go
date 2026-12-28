package library

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
)

func TestSlugNeutralizesTraversalAndForgetIsContained(t *testing.T) {
	for _, bad := range []string{"", ".", ".."} {
		if got := Slug(bad); got == "" || got == "." || got == ".." {
			t.Fatalf("Slug(%q) = %q, must not be empty or dot-segment", bad, got)
		}
	}
	if got := Slug("a/b\\c"); got != "a__b__c" {
		t.Fatalf("Slug(a/b\\c) = %q, want a__b__c", got)
	}

	tmp := t.TempDir()
	lib := New(tmp, "demo", tree.AgySurface())
	if err := os.MkdirAll(filepath.Join(lib.Dir(), "harnesses", "legit"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Forget("..") must NOT delete lib.Dir() or harnesses/legit.
	if err := lib.Forget([]string{".."}); err != nil {
		t.Fatalf("Forget(..): %v", err)
	}
	if _, err := os.Stat(filepath.Join(lib.Dir(), "harnesses", "legit")); err != nil {
		t.Fatalf("legit entry was deleted by Forget(..): %v", err)
	}
}
