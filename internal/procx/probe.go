package procx

// PGIDSample aggregates CPU scheduling ticks and best-effort I/O bytes across
// all visible processes belonging to one Unix process group (`pgrp == pgid`).
type PGIDSample struct {
	Procs    int
	CPUTicks uint64
	IOBytes  uint64
}

// PGIDProber samples aggregate CPU/I/O activity for a Unix process group.
// It returns ok == false when OS process inspection is unavailable or no
// processes in pgid are visible in the current PID namespace.
type PGIDProber func(pgid int) (sample PGIDSample, ok bool)
