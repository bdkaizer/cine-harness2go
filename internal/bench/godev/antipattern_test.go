package godev

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAnalyzeStaticAntiPatternsDetectsAllFiveClasses(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	src := `package sample

import "math"

type Child struct{ Val int }

type Record struct {
	Name  string
	Child *Child
	Tags  []string
}

type Server struct {
	done   chan struct{}
	maxSSE int32
	onEvt  func(int)
}

func (s *Server) StopBad() {
	select {
	case <-s.done:
	default:
		close(s.done)
	}
}

func sanitizeBad(r rune) bool {
	return r < 0x20 || r == 0x7f
}

func sanitizeGood(r rune) bool {
	return r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f)
}

func WithMaxSSEBad(n int) func(*Server) {
	return func(s *Server) {
		if n <= 0 {
			return
		}
		s.maxSSE = int32(n)
	}
}

func WithMaxSSEGood(n int) func(*Server) {
	return func(s *Server) {
		if n <= 0 || n > math.MaxInt32 {
			return
		}
		s.maxSSE = int32(n)
	}
}

func cloneRecordBad(src *Record) *Record {
	cp := *src
	return &cp
}

func cloneRecordGood(src *Record) *Record {
	cp := *src
	if src.Child != nil {
		c := *src.Child
		cp.Child = &c
	}
	if src.Tags != nil {
		cp.Tags = append([]string(nil), src.Tags...)
	}
	return &cp
}

func WithOnStatusBad(fn func(int)) func(*Server) {
	return func(s *Server) {
		s.onEvt = fn
	}
}

func WithOnStatusGood(fn func(int)) func(*Server) {
	return func(s *Server) {
		prev := s.onEvt
		s.onEvt = func(v int) {
			if prev != nil {
				prev(v)
			}
			if fn != nil {
				fn(v)
			}
		}
	}
}
`
	rel := "sample.go"
	if err := os.WriteFile(filepath.Join(dir, rel), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	// Build a unified diff touching every line of sample.go.
	var diff strings.Builder
	lines := strings.Split(src, "\n")
	diff.WriteString("diff --git a/sample.go b/sample.go\n--- /dev/null\n+++ b/sample.go\n@@ -0,0 +1,120 @@\n")
	for _, ln := range lines {
		diff.WriteString("+" + ln + "\n")
	}

	rep, err := AnalyzeStaticAntiPatterns(dir, []byte(diff.String()), StaticAuditModeAdvisory)
	if err != nil {
		t.Fatalf("AnalyzeStaticAntiPatterns: %v", err)
	}
	if rep.FilesScanned != 1 {
		t.Fatalf("FilesScanned = %d, want 1", rep.FilesScanned)
	}
	gotRules := make(map[string]int)
	for _, f := range rep.Findings {
		gotRules[f.RuleID]++
	}
	for _, want := range []string{"AP-01", "AP-02", "AP-03", "AP-04", "AP-05"} {
		if gotRules[want] != 1 {
			t.Errorf("rule %s count = %d, want 1 (all findings: %+v)", want, gotRules[want], rep.Findings)
		}
	}
	if rep.BlockingCount != 1 || rep.AdvisoryCount != 4 {
		t.Fatalf("BlockingCount=%d AdvisoryCount=%d, want 1 and 4", rep.BlockingCount, rep.AdvisoryCount)
	}
}

func TestAnalyzeStaticAntiPatternsSuppressionAndHunkScope(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	src := `package sample

type cfg struct{ lim int32 }

func WithLimitSuppressed(n int) func(*cfg) {
	return func(c *cfg) {
		//charness:ignore AP-03 // caller guarantees range 1..100
		c.lim = int32(n)
	}
}

func WithLimitNoReason(n int) func(*cfg) {
	return func(c *cfg) {
		//charness:ignore AP-03
		c.lim = int32(n)
	}
}
`
	if err := os.WriteFile(filepath.Join(dir, "sup.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	var diff strings.Builder
	diff.WriteString("diff --git a/sup.go b/sup.go\n--- /dev/null\n+++ b/sup.go\n@@ -0,0 +1,20 @@\n")
	for _, ln := range strings.Split(src, "\n") {
		diff.WriteString("+" + ln + "\n")
	}

	rep, err := AnalyzeStaticAntiPatterns(dir, []byte(diff.String()), StaticAuditModeAdvisory)
	if err != nil {
		t.Fatalf("AnalyzeStaticAntiPatterns: %v", err)
	}
	if len(rep.Findings) != 1 || rep.Findings[0].RuleID != "AP-03" || rep.Findings[0].Line != 15 {
		t.Fatalf("expected only unsuppressed (missing-reason) AP-03 on line 15, got: %+v", rep.Findings)
	}
}
