// Package ledger implements append-only budget accounting for Harness²,
// enforcing the R = 4k rollout and P = 3k proposer-session identity.
package ledger

import (
	"fmt"
	"math"
	"slices"
	"strings"
)

// Kind identifies whether a ledger entry records a solver rollout or a proposer session.
type Kind string

// Supported ledger entry kinds.
const (
	// KindRollout records one solver rollout toward R = 4k.
	KindRollout Kind = "rollout"
	// KindSession records one proposer stage toward P = 3k.
	KindSession Kind = "session"
)

// ExpectedRollouts returns R = 4k (k base + 2k candidates + k finals).
func ExpectedRollouts(k int) int {
	return 4 * k
}

// ExpectedSessions returns P = 3k (k INV + k DOM + k compositions).
func ExpectedSessions(k int) int {
	return 3 * k
}

// CanonicalLabels returns the deterministic rollout, session, and final label
// lists for mode ("agg" or "seq") at budget k >= 1.
func CanonicalLabels(mode string, k int) (rollouts, sessions, finals []string, err error) {
	if k < 1 {
		return nil, nil, nil, fmt.Errorf("ledger: k must be >= 1, got %d", k)
	}
	bases := make([]string, 0, k)
	for i := 1; i <= k; i++ {
		bases = append(bases, fmt.Sprintf("base%d", i))
	}

	switch mode {
	case "agg":
		cands := make([]string, 0, 2*k)
		finals = make([]string, 0, k)
		for i := 1; i <= k; i++ {
			cands = append(cands, fmt.Sprintf("inv%d", i), fmt.Sprintf("dom%d", i))
			finals = append(finals, fmt.Sprintf("agg%d", i))
		}
		sessions = make([]string, 0, 3*k)
		sessions = append(sessions, cands...)
		sessions = append(sessions, finals...)

		rollouts = make([]string, 0, 4*k)
		rollouts = append(rollouts, bases...)
		rollouts = append(rollouts, sessions...)
		return rollouts, sessions, finals, nil

	case "seq":
		sessions = make([]string, 0, 3*k)
		finals = make([]string, 0, k)
		for t := 1; t <= k; t++ {
			finalLbl := fmt.Sprintf("c%d", t)
			finals = append(finals, finalLbl)
			sessions = append(sessions, fmt.Sprintf("inv%d", t), fmt.Sprintf("dom%d", t), finalLbl)
		}
		rollouts = make([]string, 0, 4*k)
		rollouts = append(rollouts, bases...)
		rollouts = append(rollouts, sessions...)
		return rollouts, sessions, finals, nil

	default:
		return nil, nil, nil, fmt.Errorf("ledger: unknown mode %q (expected \"agg\" or \"seq\")", mode)
	}
}

// BudgetError reports a violation of the R = 4k, P = 3k, or duplicate-free label identity.
type BudgetError struct {
	Detail string
}

// Error returns the multi-line budget identity failure diagnosis.
func (e *BudgetError) Error() string {
	return e.Detail
}

// Usage captures token consumption and optional USD spend for an entry.
type Usage struct {
	USD             float64 `json:"usd,omitempty"`
	InputTokens     int     `json:"input_tokens,omitempty"`
	OutputTokens    int     `json:"output_tokens,omitempty"`
	ThinkingTokens  int     `json:"thinking_tokens,omitempty"`
	CacheReadTokens int     `json:"cache_read_tokens,omitempty"`
}

// TotalTokens returns InputTokens + OutputTokens.
func (u Usage) TotalTokens() int {
	return u.InputTokens + u.OutputTokens
}

// Entry represents a single append-only rollout or proposer-session record.
type Entry struct {
	Kind     Kind
	Label    string
	USD      float64
	Usage    Usage
	Cached   bool
	Attempts int
}

// Snapshot is the JSON-serializable summary view written into task `summary.json`.
type Snapshot struct {
	Mode            string   `json:"mode"`
	TaskID          string   `json:"task_id"`
	K               int      `json:"k"`
	R               int      `json:"R"`
	ExpectedR       int      `json:"expected_R"`
	P               int      `json:"P"`
	SessionAttempts int      `json:"session_attempts"`
	ExpectedP       int      `json:"expected_P"`
	USD             float64  `json:"usd"`
	RolloutUSD      float64  `json:"rollout_usd"`
	SessionUSD      float64  `json:"session_usd"`
	InputTokens     int      `json:"input_tokens,omitempty"`
	OutputTokens    int      `json:"output_tokens,omitempty"`
	ThinkingTokens  int      `json:"thinking_tokens,omitempty"`
	CacheReadTokens int      `json:"cache_read_tokens,omitempty"`
	Rollouts        []string `json:"rollouts"`
	Sessions        []string `json:"sessions"`
}

// Ledger records rollouts and improvement sessions for one `(mode, taskID, k)` run.
type Ledger struct {
	Mode    string
	TaskID  string
	K       int
	entries []Entry
}

// New constructs an empty append-only Ledger for `(mode, taskID, k)`.
func New(mode, taskID string, k int) *Ledger {
	return &Ledger{
		Mode:   mode,
		TaskID: taskID,
		K:      k,
	}
}

// Rollout appends one solver rollout entry.
func (l *Ledger) Rollout(label string, usd float64, cached bool) {
	l.RolloutWithUsage(label, Usage{USD: usd}, cached)
}

// RolloutWithUsage appends one solver rollout entry with full token telemetry.
func (l *Ledger) RolloutWithUsage(label string, usage Usage, cached bool) {
	l.entries = append(l.entries, Entry{
		Kind:     KindRollout,
		Label:    label,
		USD:      usage.USD,
		Usage:    usage,
		Cached:   cached,
		Attempts: 1,
	})
}

// Session appends one proposer stage entry; attempts records stage retries (1 or 2)
// separately from stage count P.
func (l *Ledger) Session(label string, usd float64, cached bool, attempts int) {
	l.SessionWithUsage(label, Usage{USD: usd}, cached, attempts)
}

// SessionWithUsage appends one proposer stage entry with full token telemetry.
// Attempts may be 0 when the stage reply was served from the proposer audit cache.
func (l *Ledger) SessionWithUsage(label string, usage Usage, cached bool, attempts int) {
	if attempts < 0 {
		attempts = 0
	}
	l.entries = append(l.entries, Entry{
		Kind:     KindSession,
		Label:    label,
		USD:      usage.USD,
		Usage:    usage,
		Cached:   cached,
		Attempts: attempts,
	})
}

// Entries returns a copy of all recorded entries in insertion order.
func (l *Ledger) Entries() []Entry {
	return slices.Clone(l.entries)
}

// R returns the number of recorded rollout entries.
func (l *Ledger) R() int {
	n := 0
	for _, e := range l.entries {
		if e.Kind == KindRollout {
			n++
		}
	}
	return n
}

// P returns the number of recorded proposer-session entries.
func (l *Ledger) P() int {
	n := 0
	for _, e := range l.entries {
		if e.Kind == KindSession {
			n++
		}
	}
	return n
}

// SessionAttempts returns the sum of Attempts across all recorded session entries.
func (l *Ledger) SessionAttempts() int {
	total := 0
	for _, e := range l.entries {
		if e.Kind == KindSession {
			total += e.Attempts
		}
	}
	return total
}

// Labels returns the labels of all entries matching kind in insertion order.
func (l *Ledger) Labels(kind Kind) []string {
	out := make([]string, 0, len(l.entries))
	for _, e := range l.entries {
		if e.Kind == kind {
			out = append(out, e.Label)
		}
	}
	return out
}

func round6(x float64) float64 {
	return math.Round(x*1e6) / 1e6
}

// USD returns total spend rounded to 6 decimal places.
func (l *Ledger) USD() float64 {
	var sum float64
	for _, e := range l.entries {
		sum += e.USD
	}
	return round6(sum)
}

// RolloutUSD returns rollout spend rounded to 6 decimal places.
func (l *Ledger) RolloutUSD() float64 {
	var sum float64
	for _, e := range l.entries {
		if e.Kind == KindRollout {
			sum += e.USD
		}
	}
	return round6(sum)
}

// SessionUSD returns proposer-session spend rounded to 6 decimal places.
func (l *Ledger) SessionUSD() float64 {
	var sum float64
	for _, e := range l.entries {
		if e.Kind == KindSession {
			sum += e.USD
		}
	}
	return round6(sum)
}

// AssertIdentity verifies that no label is duplicated within rollouts or within
// sessions, R == 4k, and P == 3k, returning a *BudgetError otherwise.
func (l *Ledger) AssertIdentity() error {
	wantR := ExpectedRollouts(l.K)
	wantP := ExpectedSessions(l.K)
	rl := l.Labels(KindRollout)
	sl := l.Labels(KindSession)

	dupeSet := make(map[string]struct{})
	collectDupes(rl, dupeSet)
	collectDupes(sl, dupeSet)

	var dupes []string
	for d := range dupeSet {
		dupes = append(dupes, d)
	}
	slices.Sort(dupes)

	gotR := len(rl)
	gotP := len(sl)
	if len(dupes) == 0 && gotR == wantR && gotP == wantP {
		return nil
	}

	rFmt := "(none)"
	if len(rl) > 0 {
		rFmt = strings.Join(rl, ", ")
	}
	sFmt := "(none)"
	if len(sl) > 0 {
		sFmt = strings.Join(sl, ", ")
	}

	lines := []string{
		fmt.Sprintf("%s-%d %s: R=%d (want %d), P=%d (want %d)", l.Mode, l.K, l.TaskID, gotR, wantR, gotP, wantP),
		fmt.Sprintf("  rollouts: %s", rFmt),
		fmt.Sprintf("  sessions: %s", sFmt),
	}
	if len(dupes) > 0 {
		lines = append(lines, fmt.Sprintf(
			"  DUPLICATE labels: %v -- a repeated label means two stages wrote the same run id and one silently overwrote the other",
			dupes,
		))
	}
	return &BudgetError{Detail: strings.Join(lines, "\n")}
}

func collectDupes(labels []string, out map[string]struct{}) {
	seen := make(map[string]int, len(labels))
	for _, lbl := range labels {
		seen[lbl]++
		if seen[lbl] > 1 {
			out[lbl] = struct{}{}
		}
	}
}

// Snapshot exports the ledger's summary dictionary representation.
func (l *Ledger) Snapshot() Snapshot {
	var inTok, outTok, thinkTok, cacheTok int
	for _, e := range l.entries {
		inTok += e.Usage.InputTokens
		outTok += e.Usage.OutputTokens
		thinkTok += e.Usage.ThinkingTokens
		cacheTok += e.Usage.CacheReadTokens
	}
	return Snapshot{
		Mode:            l.Mode,
		TaskID:          l.TaskID,
		K:               l.K,
		R:               l.R(),
		ExpectedR:       ExpectedRollouts(l.K),
		P:               l.P(),
		SessionAttempts: l.SessionAttempts(),
		ExpectedP:       ExpectedSessions(l.K),
		USD:             l.USD(),
		RolloutUSD:      l.RolloutUSD(),
		SessionUSD:      l.SessionUSD(),
		InputTokens:     inTok,
		OutputTokens:    outTok,
		ThinkingTokens:  thinkTok,
		CacheReadTokens: cacheTok,
		Rollouts:        l.Labels(KindRollout),
		Sessions:        l.Labels(KindSession),
	}
}
