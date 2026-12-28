package quota

import (
	"context"
	"math"
	"testing"
)

func TestParseUsageJSONFailsClosed(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{name: "empty object zero buckets", raw: `{}`},
		{name: "invalid reset_time", raw: `{"command":{"data":{"groups":[{"buckets":[{"id":"gemini-5h","remaining_fraction":0.5,"reset_time":"not-a-time"}]}]}}}`},
		{name: "negative fraction", raw: `{"command":{"data":{"groups":[{"buckets":[{"id":"gemini-5h","remaining_fraction":-0.1}]}]}}}`},
		{name: "fraction greater than 1", raw: `{"command":{"data":{"groups":[{"buckets":[{"id":"gemini-5h","remaining_fraction":1.5}]}]}}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseUsageJSON([]byte(tc.raw)); err == nil {
				t.Fatalf("ParseUsageJSON(%s) = nil error, want error", tc.name)
			}
		})
	}
}

func TestMonitorCheckRejectsNaNFraction(t *testing.T) {
	m := NewMonitor(MonitorOptions{
		Models: []string{"gemini-2.5-pro"},
		Fetch: func(_ context.Context) (Snapshot, error) {
			return Snapshot{
				Buckets: []Bucket{{ID: "gemini-weekly", RemainingFraction: math.NaN()}},
			}, nil
		},
	})
	if err := m.Check(context.Background()); err == nil {
		t.Fatalf("expected error on NaN RemainingFraction, got nil")
	}
}
