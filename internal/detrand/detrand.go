// Package detrand provides deterministic ChaCha8 pseudo-random streams and
// shuffling seeded from SHA-256 hashes of domain-specific seed strings.
package detrand

import (
	"crypto/sha256"
	"math/rand/v2"
)

// New returns a deterministic *rand.Rand backed by ChaCha8 and seeded with the
// 32-byte SHA-256 digest of material.
func New(material string) *rand.Rand {
	seed := sha256.Sum256([]byte(material))
	return rand.New(rand.NewChaCha8(seed))
}

// Shuffle deterministically permutes items in place using a ChaCha8 generator
// seeded with material.
func Shuffle[T any](items []T, material string) {
	if len(items) <= 1 {
		return
	}
	rng := New(material)
	rng.Shuffle(len(items), func(i, j int) {
		items[i], items[j] = items[j], items[i]
	})
}
