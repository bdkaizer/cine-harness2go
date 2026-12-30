//go:build linux

package procx

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// SamplePGID inspects `/proc/<pid>/stat` (and best-effort `/proc/<pid>/io`) on
// Linux for every visible process whose process-group ID (`pgrp`) equals pgid,
// returning aggregate user+system CPU clock ticks (`utime + stime`) and I/O
// character counts (`rchar + wchar`). It returns ok == false when pgid <= 0,
// `/proc` is unavailable, or zero live processes match pgid.
func SamplePGID(pgid int) (PGIDSample, bool) {
	return samplePGIDFromProc("/proc", pgid)
}

func samplePGIDFromProc(procRoot string, pgid int) (PGIDSample, bool) {
	if pgid <= 0 {
		return PGIDSample{}, false
	}
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return PGIDSample{}, false
	}
	var out PGIDSample
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if !isNumericASCII(name) {
			continue
		}
		pidDir := filepath.Join(procRoot, name)
		rawStat, err := os.ReadFile(filepath.Join(pidDir, "stat"))
		if err != nil {
			continue
		}
		pgrp, ticks, ok := parseProcStatPGRPAndTicks(rawStat)
		if !ok || pgrp != pgid {
			continue
		}
		out.Procs++
		out.CPUTicks += ticks
		if rawIO, err := os.ReadFile(filepath.Join(pidDir, "io")); err == nil {
			out.IOBytes += parseProcIOBytes(rawIO)
		}
	}
	if out.Procs == 0 {
		return PGIDSample{}, false
	}
	return out, true
}

func isNumericASCII(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// parseProcStatPGRPAndTicks parses `/proc/<pid>/stat` safely by anchoring on
// the rightmost ')' closing `(comm)` (since process names may contain spaces
// or parentheses). After `) `, fields are 0-indexed as:
//
//	[0]=state, [1]=ppid, [2]=pgrp, ..., [11]=utime, [12]=stime.
func parseProcStatPGRPAndTicks(raw []byte) (pgrp int, cpuTicks uint64, ok bool) {
	closeParen := bytes.LastIndexByte(raw, ')')
	if closeParen < 0 || closeParen+2 >= len(raw) {
		return 0, 0, false
	}
	fields := strings.Fields(string(raw[closeParen+2:]))
	if len(fields) <= 12 {
		return 0, 0, false
	}
	pg, err := strconv.Atoi(fields[2])
	if err != nil {
		return 0, 0, false
	}
	utime, err := strconv.ParseUint(fields[11], 10, 64)
	if err != nil {
		return 0, 0, false
	}
	stime, err := strconv.ParseUint(fields[12], 10, 64)
	if err != nil {
		return 0, 0, false
	}
	return pg, utime + stime, true
}

func parseProcIOBytes(raw []byte) uint64 {
	var sum uint64
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		var valStr string
		switch {
		case strings.HasPrefix(line, "rchar:"):
			valStr = strings.TrimSpace(strings.TrimPrefix(line, "rchar:"))
		case strings.HasPrefix(line, "wchar:"):
			valStr = strings.TrimSpace(strings.TrimPrefix(line, "wchar:"))
		default:
			continue
		}
		if v, err := strconv.ParseUint(valStr, 10, 64); err == nil {
			sum += v
		}
	}
	return sum
}
