// Package runmark manages `.adapt_complete` rollout completion markers and
// SHA-256 harness/input fingerprints for crash-safe trial reuse.
package runmark

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/fsx"
)

// Marker filename and schema version constants matching runmark.py.
const (
	// MarkFile is the completion marker filename written inside finished run directories.
	MarkFile = ".adapt_complete"
	// Version is the supported completion marker schema version.
	Version = 1
)

// Marker represents the deserialized `.adapt_complete` JSON payload.
type Marker struct {
	Version int            `json:"version"`
	RunID   string         `json:"run_id"`
	At      float64        `json:"at"`
	Harness string         `json:"harness"`
	Inputs  string         `json:"inputs,omitempty"`
	Extra   map[string]any `json:"-"`
}

// Fingerprint computes a 16-hex-character SHA-256 digest of harnessDir, ignoring
// MarkFile and transient `__pycache__`/`*.pyc`/`.DS_Store` files. An empty
// harnessDir returns "base" and a missing directory returns "absent".
func Fingerprint(harnessDir string) (string, error) {
	return fsx.Fingerprint(harnessDir, MarkFile)
}

// InputsFingerprint computes a 16-hex-character SHA-256 digest over taskPrompt
// and all non-ignored files in filesDir (if filesDir is non-empty and exists).
func InputsFingerprint(taskPrompt, filesDir string) (string, error) {
	h := sha256.New()
	_, _ = h.Write([]byte("prompt\x00"))
	_, _ = h.Write([]byte(taskPrompt))
	_, _ = h.Write([]byte{0})

	if filesDir != "" {
		rels, err := fsx.WalkFiles(filesDir, fsx.IsDefaultIgnored)
		if err != nil {
			return "", fmt.Errorf("runmark: walk inputs %s: %w", filesDir, err)
		}
		for _, rel := range rels {
			_, _ = h.Write([]byte(rel))
			_, _ = h.Write([]byte{0})
			data, readErr := os.ReadFile(filepath.Join(filesDir, filepath.FromSlash(rel)))
			if readErr != nil {
				_, _ = h.Write([]byte("<unreadable>"))
			} else {
				_, _ = h.Write(data)
			}
			_, _ = h.Write([]byte{0})
		}
	}
	sum := h.Sum(nil)
	return hex.EncodeToString(sum)[:16], nil
}

// BundleInputsFingerprint computes a deterministic 16-hex-character SHA-256
// digest over taskPrompt and the exact bytes of a standalone git bundle file.
func BundleInputsFingerprint(taskPrompt, bundlePath string) (string, error) {
	h := sha256.New()
	_, _ = h.Write([]byte("prompt\x00"))
	_, _ = h.Write([]byte(taskPrompt))
	_, _ = h.Write([]byte{0})

	if bundlePath != "" {
		f, err := os.Open(bundlePath)
		if err != nil {
			return "", fmt.Errorf("runmark: open bundle %s: %w", bundlePath, err)
		}
		defer func() {
			_ = f.Close()
		}()
		_, _ = h.Write([]byte("bundle\x00"))
		if _, err := io.Copy(h, f); err != nil {
			return "", fmt.Errorf("runmark: hash bundle %s: %w", bundlePath, err)
		}
		_, _ = h.Write([]byte{0})
	}
	sum := h.Sum(nil)
	return hex.EncodeToString(sum)[:16], nil
}

// Options configures optional fields on MarkComplete and IsComplete.
type Options struct {
	HarnessDir   string
	MatchHarness bool
	HasInputs    bool
	Inputs       string
	Extra        map[string]any
}

// MarkComplete writes an atomic `.adapt_complete` marker inside where after a
// rollout returns normally.
func MarkComplete(where, runID string, opts Options) (string, error) {
	hfp, err := Fingerprint(opts.HarnessDir)
	if err != nil {
		return "", err
	}

	payload := map[string]any{
		"version": Version,
		"run_id":  runID,
		"at":      float64(time.Now().UnixNano()) / 1e9,
		"harness": hfp,
	}
	for k, v := range opts.Extra {
		payload[k] = v
	}
	if opts.HasInputs {
		payload["inputs"] = opts.Inputs
	}

	encoded, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return "", fmt.Errorf("runmark: marshal marker: %w", err)
	}
	encoded = append(encoded, '\n')

	dest := filepath.Join(where, MarkFile)
	if err := fsx.AtomicWrite(dest, encoded, 0o644); err != nil {
		return "", fmt.Errorf("runmark: write %s: %w", dest, err)
	}
	return dest, nil
}

// ReadMark reads and parses `<where>/.adapt_complete`, returning `(nil, false)`
// on missing, unreadable, or malformed JSON files.
func ReadMark(where string) (*Marker, bool) {
	raw, err := os.ReadFile(filepath.Join(where, MarkFile))
	if err != nil {
		return nil, false
	}
	var rawMap map[string]any
	if err := json.Unmarshal(raw, &rawMap); err != nil {
		return nil, false
	}
	var m Marker
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, false
	}
	// Require an explicit integer version key in the JSON object.
	if _, hasVer := rawMap["version"]; !hasVer {
		return nil, false
	}
	m.Extra = rawMap
	return &m, true
}

func inputsMatch(m *Marker, opts Options) bool {
	if !opts.HasInputs {
		return true
	}
	_, recordedPresent := m.Extra["inputs"]
	if !recordedPresent || m.Inputs == "" || opts.Inputs == "" {
		// Strict resume (TRACEABILITY §5 / WP7): missing `inputs` fingerprint never matches.
		return false
	}
	return m.Inputs == opts.Inputs
}

// IsComplete reports whether `<where>` carries a valid version-1 marker matching
// the requested harness and task-input fingerprints.
func IsComplete(where string, opts Options) bool {
	m, ok := ReadMark(where)
	if !ok || m.Version != Version {
		return false
	}
	if !inputsMatch(m, opts) {
		return false
	}
	if !opts.MatchHarness {
		return true
	}
	wantFP, err := Fingerprint(opts.HarnessDir)
	if err != nil {
		return false
	}
	return m.Harness == wantFP
}

// WhyNot returns a diagnostic log sentence explaining why `<where>` is or is
// not reusable (returning `"reusable"` when valid).
func WhyNot(where string, opts Options) string {
	m, ok := ReadMark(where)
	if !ok {
		return fmt.Sprintf("no %s -- never finished, or finished before completion was recorded", MarkFile)
	}
	if m.Version != Version {
		return fmt.Sprintf("marker version %d != %d", m.Version, Version)
	}
	if !inputsMatch(m, opts) {
		return fmt.Sprintf(
			"task inputs %s != %s -- the task prompt or its source files changed since this rollout finished",
			m.Inputs, opts.Inputs,
		)
	}
	wantFP, err := Fingerprint(opts.HarnessDir)
	if err != nil || wantFP != m.Harness {
		return fmt.Sprintf("harness fingerprint %s != %s -- produced by a different configuration", m.Harness, wantFP)
	}
	return "reusable"
}
