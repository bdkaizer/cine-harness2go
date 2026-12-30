//go:build !linux

package procx

// SamplePGID returns ok == false on non-Linux platforms where `/proc` process
// group accounting is unavailable, causing callers to fall back cleanly to
// stream/tool-level stall windows.
func SamplePGID(_ int) (PGIDSample, bool) {
	return PGIDSample{}, false
}
