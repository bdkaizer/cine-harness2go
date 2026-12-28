// Package quota monitors Google AI Ultra quota buckets via `agy usage --json`,
// pausing when 5-hour buckets dip below threshold, stopping sweeps cleanly as
// `partial` when weekly buckets are nearly exhausted, and estimating `--dry-run`
// token budgets from audit history (§2.7 / Decision D12).
package quota

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/config"
	"github.com/bdkaizer/cine-harness2go/internal/procx"
)

// Default thresholds for Ultra quota guardrails (§2.7).
const (
	// DefaultFiveHourMinFraction pauses execution until reset_time below 10%.
	DefaultFiveHourMinFraction = 0.10
	// DefaultWeeklyMinFraction stops a sweep cleanly (`partial`) below 5%.
	DefaultWeeklyMinFraction = 0.05
)

// ErrWeeklyQuotaLow signals that a weekly quota bucket dropped below the
// configured minimum fraction so the caller should checkpoint and stop cleanly.
var ErrWeeklyQuotaLow = errors.New("quota: weekly quota bucket below safety threshold")

// Bucket represents one quota bucket reported by `agy usage --json`
// (`spec/agy-cli.lock.md` §6).
type Bucket struct {
	ID                string    `json:"id"`
	RemainingFraction float64   `json:"remaining_fraction"`
	ResetTime         time.Time `json:"reset_time"`
}

// Snapshot holds all parsed quota buckets from one `agy usage --json` poll.
type Snapshot struct {
	Buckets []Bucket
}

// BucketForModelPool filters buckets matching the model family (`"gemini-"` for
// Gemini models, `"3p-"` for Claude/GPT models).
func (s Snapshot) BucketForModelPool(model string) []Bucket {
	prefix := "gemini-"
	lower := strings.ToLower(strings.TrimSpace(model))
	if strings.HasPrefix(lower, "claude-") || strings.HasPrefix(lower, "gpt-") {
		prefix = "3p-"
	}
	var out []Bucket
	for _, b := range s.Buckets {
		if strings.HasPrefix(b.ID, prefix) {
			out = append(out, b)
		}
	}
	return out
}

// ParseUsageJSON parses the stdout of `agy usage --json`.
func ParseUsageJSON(raw []byte) (Snapshot, error) {
	var doc struct {
		Command struct {
			Data struct {
				Groups []struct {
					Buckets []struct {
						ID                string  `json:"id"`
						RemainingFraction float64 `json:"remaining_fraction"`
						ResetTime         string  `json:"reset_time"`
					} `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return Snapshot{}, fmt.Errorf("quota: parse usage json: %w", err)
	}
	var snap Snapshot
	for _, grp := range doc.Command.Data.Groups {
		for _, b := range grp.Buckets {
			if math.IsNaN(b.RemainingFraction) || math.IsInf(b.RemainingFraction, 0) ||
				b.RemainingFraction < 0 || b.RemainingFraction > 1 {
				return Snapshot{}, fmt.Errorf("quota: invalid remaining_fraction %v for bucket %q", b.RemainingFraction, b.ID)
			}
			var rt time.Time
			if strings.TrimSpace(b.ResetTime) != "" {
				parsed, err := time.Parse(time.RFC3339, b.ResetTime)
				if err != nil {
					return Snapshot{}, fmt.Errorf("quota: invalid reset_time %q for bucket %q: %w", b.ResetTime, b.ID, err)
				}
				rt = parsed
			}
			snap.Buckets = append(snap.Buckets, Bucket{
				ID:                b.ID,
				RemainingFraction: b.RemainingFraction,
				ResetTime:         rt,
			})
		}
	}
	if len(snap.Buckets) == 0 {
		return Snapshot{}, errors.New("quota: usage json contained zero quota buckets")
	}
	return snap, nil
}

// FetchFunc queries live quota state (defaults to running `agy usage --json`).
type FetchFunc func(ctx context.Context) (Snapshot, error)

// MonitorOptions configures a quota `Monitor`.
type MonitorOptions struct {
	AgyBin              string
	Models              []string
	FiveHourMinFraction float64 // <= 0 defaults to 0.10
	WeeklyMinFraction   float64 // <= 0 defaults to 0.05
	PollEveryNSessions  int     // <= 0 defaults to 10
	Fetch               FetchFunc
	Sleep               func(ctx context.Context, d time.Duration) error
	Now                 func() time.Time
}

// Monitor enforces 5-hour pause-and-resume and weekly clean-stop guardrails.
type Monitor struct {
	agyBin    string
	models    []string
	min5h     float64
	minWeekly float64
	everyN    int64
	fetch     FetchFunc
	sleep     func(ctx context.Context, d time.Duration) error
	now       func() time.Time
	counter   atomic.Int64
}

// NewMonitor constructs a quota Monitor with production defaults.
func NewMonitor(opts MonitorOptions) *Monitor {
	bin := opts.AgyBin
	if bin == "" {
		bin = "agy"
	}
	min5h := opts.FiveHourMinFraction
	if min5h <= 0 {
		min5h = DefaultFiveHourMinFraction
	}
	minW := opts.WeeklyMinFraction
	if minW <= 0 {
		minW = DefaultWeeklyMinFraction
	}
	everyN := int64(opts.PollEveryNSessions)
	if everyN <= 0 {
		everyN = 10
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	sleepFn := opts.Sleep
	if sleepFn == nil {
		sleepFn = defaultContextSleep
	}
	m := &Monitor{
		agyBin:    bin,
		models:    opts.Models,
		min5h:     min5h,
		minWeekly: minW,
		everyN:    everyN,
		fetch:     opts.Fetch,
		sleep:     sleepFn,
		now:       nowFn,
	}
	if m.fetch == nil {
		m.fetch = m.fetchViaCLI
	}
	return m
}

func (m *Monitor) fetchViaCLI(ctx context.Context) (Snapshot, error) {
	res, err := procx.Run(ctx, procx.Spec{
		Bin:     m.agyBin,
		Args:    []string{"usage", "--json"},
		Env:     config.ScrubEnv(nil),
		Timeout: 20 * time.Second,
	})
	if err != nil {
		return Snapshot{}, err
	}
	if res.ExitCode != 0 {
		return Snapshot{}, fmt.Errorf("quota: agy usage exited %d: %s", res.ExitCode, strings.TrimSpace(res.Stderr))
	}
	return ParseUsageJSON([]byte(res.Stdout))
}

// OnSession increments the session counter and triggers `Check` every `everyN` sessions.
func (m *Monitor) OnSession(ctx context.Context) error {
	n := m.counter.Add(1)
	if n%m.everyN != 0 {
		return nil
	}
	return m.Check(ctx)
}

// Check polls `agy usage --json`, returns `ErrWeeklyQuotaLow` if any active
// model pool's weekly bucket is below `WeeklyMinFraction`, and sleeps until
// `ResetTime` if a 5-hour bucket is below `FiveHourMinFraction`.
func (m *Monitor) Check(ctx context.Context) error {
	snap, err := m.fetch(ctx)
	if err != nil {
		return err
	}
	models := m.models
	if len(models) == 0 {
		models = []string{config.DefaultProposerModel, config.DefaultSolverModel}
	}

	var maxWait time.Duration
	now := m.now()
	checked := make(map[string]struct{})
	for _, mdl := range models {
		for _, b := range snap.BucketForModelPool(mdl) {
			if _, seen := checked[b.ID]; seen {
				continue
			}
			checked[b.ID] = struct{}{}
			if math.IsNaN(b.RemainingFraction) || math.IsInf(b.RemainingFraction, 0) {
				return fmt.Errorf("quota: invalid remaining_fraction %v for bucket %q", b.RemainingFraction, b.ID)
			}
			if strings.HasSuffix(b.ID, "-weekly") && b.RemainingFraction < m.minWeekly {
				return fmt.Errorf("%w: %s remaining %.1f%% < %.1f%%",
					ErrWeeklyQuotaLow, b.ID, b.RemainingFraction*100, m.minWeekly*100)
			}
			if strings.HasSuffix(b.ID, "-5h") && b.RemainingFraction < m.min5h && b.ResetTime.After(now) {
				if wait := b.ResetTime.Sub(now); wait > maxWait {
					maxWait = wait
				}
			}
		}
	}
	if maxWait > 0 {
		return m.sleep(ctx, maxWait)
	}
	return nil
}

// Estimate holds a `--dry-run` token budget projection computed from prior audit logs.
type Estimate struct {
	Tasks                 int
	Modes                 int
	K                     int
	PlannedRollouts       int
	PlannedSessions       int
	MeasuredAuditSessions int
	MeanTokensPerSession  int
	ProjectedSessionToks  int
}

// EstimateDryRun scans `auditRoot` (`*.meta.json`) for historical mean tokens
// per session and projects session/rollout counts for `(nTasks, nModes, k)`.
func EstimateDryRun(auditRoot string, nTasks, nModes, k int) Estimate {
	// Shared base rollouts run once per task (`k`), plus `3k` adapted rollouts and `3k` sessions per mode,
	// plus selection (for k>1) and reflection sessions per mode.
	rolloutsPerTask := 0
	if nModes > 0 {
		rolloutsPerTask = k + nModes*(3*k)
	}
	extraPerMode := 1 // reflection
	if k > 1 {
		extraPerMode = 2 // selection + reflection
	}
	sessionsPerTask := nModes * (3*k + extraPerMode)

	est := Estimate{
		Tasks:           nTasks,
		Modes:           nModes,
		K:               k,
		PlannedRollouts: nTasks * rolloutsPerTask,
		PlannedSessions: nTasks * sessionsPerTask,
	}

	if auditRoot == "" {
		return est
	}
	var sumToks, count int
	_ = filepath.WalkDir(auditRoot, func(p string, d os.DirEntry, err error) error { // Best-effort scan of historical audit meta files.
		if err != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".meta.json") {
			return nil
		}
		raw, rErr := os.ReadFile(p)
		if rErr != nil {
			return nil
		}
		var meta map[string]any
		if json.Unmarshal(raw, &meta) != nil {
			return nil
		}
		inT, _ := meta["input_tokens"].(float64)
		outT, _ := meta["output_tokens"].(float64)
		thT, _ := meta["thinking_tokens"].(float64)
		tot := int(inT + outT + thT)
		if tot > 0 {
			sumToks += tot
			count++
		}
		return nil
	})
	if count > 0 {
		est.MeasuredAuditSessions = count
		est.MeanTokensPerSession = sumToks / count
		est.ProjectedSessionToks = est.PlannedSessions * est.MeanTokensPerSession
	}
	return est
}

func defaultContextSleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
