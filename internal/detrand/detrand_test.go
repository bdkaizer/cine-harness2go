package detrand_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/bdkaizer/cine-harness2go/internal/detrand"
)

func TestShuffleDeterminismAndPermutation(t *testing.T) {
	t.Parallel()

	orig := []string{"agg1", "agg2", "agg3", "agg4", "agg5", "agg6"}
	a := slices.Clone(orig)
	b := slices.Clone(orig)
	c := slices.Clone(orig)

	detrand.Shuffle(a, "ledger-1|6|agg")
	detrand.Shuffle(b, "ledger-1|6|agg")
	detrand.Shuffle(c, "ledger-2|6|agg")

	if !reflect.DeepEqual(a, b) {
		t.Fatalf("identical seed material produced different orders: %v vs %v", a, b)
	}
	if reflect.DeepEqual(a, c) {
		t.Fatalf("distinct seed material unexpectedly collided: %v", a)
	}

	sortedA := slices.Clone(a)
	slices.Sort(sortedA)
	if !reflect.DeepEqual(sortedA, orig) {
		t.Fatalf("shuffle did not preserve element multiset: got %v, want %v", sortedA, orig)
	}
}

func TestShuffleSmallSlices(t *testing.T) {
	t.Parallel()

	var empty []int
	detrand.Shuffle(empty, "seed")
	single := []int{42}
	detrand.Shuffle(single, "seed")
	if single[0] != 42 {
		t.Fatalf("single-element shuffle mutated slice: %v", single)
	}
}
