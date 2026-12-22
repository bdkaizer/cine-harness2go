package quota_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/quota"
)

func TestQuotaMonitorPauseAndWeeklyCleanStop(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)
	raw := []byte(`{
		"command": {
			"data": {
				"groups": [
					{
						"buckets": [
							{"id": "gemini-weekly", "remaining_fraction": 0.45, "reset_time": "2026-12-26T00:00:00Z"},
							{"id": "gemini-5h", "remaining_fraction": 0.08, "reset_time": "2026-12-20T09:30:00Z"},
							{"id": "3p-weekly", "remaining_fraction": 0.01, "reset_time": "2026-12-26T00:00:00Z"}
						]
					}
				]
			}
		}
	}`)

	snap, err := quota.ParseUsageJSON(raw)
	if err != nil || len(snap.Buckets) != 3 {
		t.Fatalf("ParseUsageJSON failed: (%+v, %v)", snap, err)
	}

	// Gemini-only run ignores low 3p-weekly bucket and pauses 90m on low gemini-5h bucket!
	var slept time.Duration
	monGemini := quota.NewMonitor(quota.MonitorOptions{
		Models:             []string{"gemini-4-neon-high", "gemini-4-hydrogen-medium"},
		PollEveryNSessions: 2,
		Now:                func() time.Time { return now },
		Fetch:              func(context.Context) (quota.Snapshot, error) { return snap, nil },
		Sleep: func(_ context.Context, d time.Duration) error {
			slept = d
			return nil
		},
	})
	if err := monGemini.OnSession(context.Background()); err != nil || slept != 0 {
		t.Fatalf("session 1 should not poll yet: (slept=%v, err=%v)", slept, err)
	}
	if err := monGemini.OnSession(context.Background()); err != nil || slept != 90*time.Minute {
		t.Fatalf("session 2 should sleep 90m until reset_time: (slept=%v, err=%v)", slept, err)
	}

	// Claude proposer triggers ErrWeeklyQuotaLow on 3p-weekly (0.01 < 0.05).
	monClaude := quota.NewMonitor(quota.MonitorOptions{
		Models: []string{"claude-opus-5-5-high"},
		Now:    func() time.Time { return now },
		Fetch:  func(context.Context) (quota.Snapshot, error) { return snap, nil },
	})
	if err := monClaude.Check(context.Background()); !errors.Is(err, quota.ErrWeeklyQuotaLow) {
		t.Fatalf("expected ErrWeeklyQuotaLow, got %v", err)
	}

	// Dry-run estimator computes historical mean tokens from audit *.meta.json files.
	auditDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(auditDir, "inv1.meta.json"), []byte(`{"input_tokens":1000,"output_tokens":200,"thinking_tokens":100}`), 0o644)
	_ = os.WriteFile(filepath.Join(auditDir, "dom1.meta.json"), []byte(`{"input_tokens":2000,"output_tokens":500,"thinking_tokens":200}`), 0o644)

	est := quota.EstimateDryRun(auditDir, 3, 2, 2)
	if est.MeasuredAuditSessions != 2 || est.MeanTokensPerSession != 2000 || est.ProjectedSessionToks != est.PlannedSessions*2000 {
		t.Fatalf("unexpected dry-run estimate: %+v", est)
	}
}
