// Package judge evaluates ONLY the single rollout chosen by blind terminal
// selection (`selection.json` / `summary.json`), strictly post-hoc. Nothing in
// the refinement or selection loop imports this package, and judge unavailability
// is recorded as ungraded (`nil`), never as a zero score.
package judge

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bdkaizer/cine-harness2go/internal/bench"
	"github.com/bdkaizer/cine-harness2go/internal/core/selection"
	"github.com/bdkaizer/cine-harness2go/internal/fsx"
	"github.com/bdkaizer/cine-harness2go/internal/syncx"
)

// DefaultParallel is the default bounded concurrency for post-hoc judging.
const DefaultParallel = 8

// HasGrade reports whether a score carries both a numerator and a strictly
// positive denominator (`zero` passes is a valid grade; `nil` is ungraded).
func HasGrade(nPassed, nCriteria *int) bool {
	return nPassed != nil && nCriteria != nil && *nPassed >= 0 && *nCriteria > 0
}

// Scored records the post-hoc evaluation of one selected rollout (`judged.json`).
type Scored struct {
	TaskID          string         `json:"task_id"`
	Mode            string         `json:"mode"`
	K               int            `json:"k"`
	Label           string         `json:"label"`
	RunID           string         `json:"run_id"`
	ChosenIsBase    bool           `json:"chosen_is_base"`
	SelectedAt      string         `json:"selected_at"`
	NPassed         *int           `json:"n_passed"`
	NCriteria       *int           `json:"n_criteria"`
	AllPass         bool           `json:"all_pass"`
	StaticBlocking  int            `json:"static_blocking,omitempty"`
	StaticAdvisory  int            `json:"static_advisory,omitempty"`
	LLMJudgeModel   string         `json:"llm_judge_model,omitempty"`
	LLMJudgeVerdict string         `json:"llm_judge_verdict,omitempty"`
	LLMBlocking     int            `json:"llm_blocking,omitempty"`
	LLMMinor        int            `json:"llm_minor,omitempty"`
	FailFirstRepros int            `json:"fail_first_repros,omitempty"`
	Raw             map[string]any `json:"raw"`
	Error           string         `json:"error"`
}

// Graded reports whether the judge produced a valid grade (not whether the run passed).
func (s Scored) Graded() bool {
	return HasGrade(s.NPassed, s.NCriteria)
}

// Frac returns `*NPassed / *NCriteria` when `Graded()` holds, or `nil` when ungraded.
func (s Scored) Frac() *float64 {
	if !s.Graded() {
		return nil
	}
	v := float64(*s.NPassed) / float64(*s.NCriteria)
	return &v
}

// One scores a single selected rollout via `adapter.Score`, catching errors
// and nil maps into `Scored.Error` without treating them as zero scores.
func One(
	ctx context.Context,
	adapter bench.BenchmarkAdapter,
	taskID, mode string,
	k int,
	label, runID, runDir string,
	chosenIsBase bool,
	selectedAt string,
) Scored {
	s := Scored{
		TaskID:       taskID,
		Mode:         mode,
		K:            k,
		Label:        label,
		RunID:        runID,
		ChosenIsBase: chosenIsBase,
		SelectedAt:   selectedAt,
		Raw:          make(map[string]any),
	}
	got, err := adapter.Score(ctx, runDir, taskID)
	if err != nil {
		s.Error = err.Error()
		return s
	}
	if len(got) == 0 {
		s.Error = "judge returned nothing"
		return s
	}
	s.Raw = got
	s.NPassed = intPtrFromAny(got["n_passed"])
	s.NCriteria = intPtrFromAny(got["n_criteria"])
	PopulateLayeredSummary(&s, got)
	if ap, ok := got["all_pass"].(bool); ok {
		s.AllPass = ap
	} else {
		s.AllPass = s.Graded() && *s.NPassed == *s.NCriteria
	}
	return s
}

// PopulateLayeredSummary copies Layer 2 (static anti-pattern) and Layer 3 (LLM judge /
// fail-first) summary fields from a VerifyPatch/LLMJudge score map onto s.
func PopulateLayeredSummary(s *Scored, raw map[string]any) {
	if s == nil || len(raw) == 0 {
		return
	}
	if v := intPtrFromAny(raw["static_blocking"]); v != nil {
		s.StaticBlocking = *v
	}
	if v := intPtrFromAny(raw["static_advisory"]); v != nil {
		s.StaticAdvisory = *v
	}
	if m, ok := raw["llm_judge_model"].(string); ok {
		s.LLMJudgeModel = m
	}
	if v, ok := raw["llm_judge_verdict"].(string); ok {
		s.LLMJudgeVerdict = v
	}
	if v := intPtrFromAny(raw["llm_blocking"]); v != nil {
		s.LLMBlocking = *v
	}
	if v := intPtrFromAny(raw["llm_minor"]); v != nil {
		s.LLMMinor = *v
	}
	if v := intPtrFromAny(raw["fail_first_repros"]); v != nil {
		s.FailFirstRepros = *v
	}
}

// Selections scores every completed selection concurrently up to `parallel`
// workers. Failed or incomplete selections are recorded as ungraded without
// calling `adapter.Score`.
func Selections(
	ctx context.Context,
	adapter bench.BenchmarkAdapter,
	sels []selection.Selection,
	parallel int,
) []Scored {
	if len(sels) == 0 {
		return nil
	}
	if parallel <= 0 {
		parallel = DefaultParallel
	}
	out := make([]Scored, len(sels))
	var g syncx.Group
	g.SetLimit(parallel)

	for i, sel := range sels {
		if !sel.OK || sel.ChosenLabel == "" || sel.ChosenRunDir == "" {
			out[i] = Scored{
				TaskID:       sel.TaskID,
				Mode:         sel.Mode,
				K:            sel.K,
				Label:        sel.ChosenLabel,
				RunID:        sel.ChosenRunID,
				ChosenIsBase: sel.ChosenIsBase,
				SelectedAt:   sel.SelectedAt,
				Raw:          make(map[string]any),
				Error:        "selection did not complete successfully",
			}
			continue
		}
		g.Go(func() error {
			out[i] = One(
				ctx,
				adapter,
				sel.TaskID,
				sel.Mode,
				sel.K,
				sel.ChosenLabel,
				sel.ChosenRunID,
				sel.ChosenRunDir,
				sel.ChosenIsBase,
				sel.SelectedAt,
			)
			return nil
		})
	}
	_ = g.Wait() // Judge errors are captured onto individual Scored entries.
	return out
}

type scoredWire struct {
	Scored
	FracVal   *float64 `json:"frac"`
	GradedVal bool     `json:"graded"`
}

// Write serializes `rows` (including derived `frac` and `graded` fields) to `path` atomically.
func Write(rows []Scored, path string) error {
	wire := make([]scoredWire, len(rows))
	for i, r := range rows {
		if r.Raw == nil {
			r.Raw = make(map[string]any)
		}
		wire[i] = scoredWire{
			Scored:    r,
			FracVal:   r.Frac(),
			GradedVal: r.Graded(),
		}
	}
	encoded, err := json.MarshalIndent(wire, "", "  ")
	if err != nil {
		return err
	}
	return fsx.AtomicWrite(path, append(encoded, '\n'), 0o644)
}

// LoadRows reads a `judged.json` cache file, returning `(nil, nil)` when absent
// and supporting legacy `"arm"` keys.
func LoadRows(path string) ([]Scored, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("judge: unreadable judged cache %s: %w", path, err)
	}
	var items []map[string]any
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("judge: unreadable judged cache %s: %w; move it aside to rebuild", path, err)
	}
	out := make([]Scored, 0, len(items))
	for _, m := range items {
		delete(m, "frac")
		delete(m, "graded")
		if _, hasMode := m["mode"]; !hasMode {
			if arm, hasArm := m["arm"]; hasArm {
				m["mode"] = arm
				delete(m, "arm")
			}
		}
		b, mErr := json.Marshal(m)
		if mErr != nil {
			return nil, mErr
		}
		var s Scored
		if uErr := json.Unmarshal(b, &s); uErr != nil {
			return nil, uErr
		}
		if s.Raw == nil {
			s.Raw = make(map[string]any)
		}
		out = append(out, s)
	}
	return out, nil
}

type rowKey struct {
	taskID string
	mode   string
	k      int
}

// Merge merges newly judged rows over cached rows per `(taskID, mode, k)`.
// A failed re-judge of the exact same selection (`RunID` and `SelectedAt`
// identical) preserves the prior graded row, whereas a re-selected task (new
// `SelectedAt`) or failed selection replaces it (#45).
func Merge(oldRows, newRows []Scored) []Scored {
	byKey := make(map[rowKey]Scored, len(oldRows)+len(newRows))
	for _, r := range oldRows {
		byKey[rowKey{r.TaskID, r.Mode, r.K}] = r
	}
	for _, r := range newRows {
		key := rowKey{r.TaskID, r.Mode, r.K}
		prev, exists := byKey[key]
		if exists &&
			prev.RunID != "" &&
			prev.SelectedAt != "" &&
			prev.RunID == r.RunID &&
			prev.SelectedAt == r.SelectedAt &&
			prev.Graded() &&
			!r.Graded() &&
			!strings.HasPrefix(r.Error, "selection") {
			continue
		}
		byKey[key] = r
	}
	keys := make([]rowKey, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b rowKey) int {
		if c := cmp.Compare(a.taskID, b.taskID); c != 0 {
			return c
		}
		if c := cmp.Compare(a.mode, b.mode); c != 0 {
			return c
		}
		return cmp.Compare(a.k, b.k)
	})
	out := make([]Scored, len(keys))
	for i, k := range keys {
		out[i] = byKey[k]
	}
	return out
}

// CollectSelections extracts every requested mode's selection record from
// `<nsDir>/*/summary.json` in sorted task directory order.
func CollectSelections(nsDir string, modes []string) ([]selection.Selection, error) {
	matches, err := filepath.Glob(filepath.Join(nsDir, "*", "summary.json"))
	if err != nil {
		return nil, err
	}
	slices.Sort(matches)

	var out []selection.Selection
	for _, sp := range matches {
		raw, rErr := os.ReadFile(sp)
		if rErr != nil {
			continue
		}
		var summary map[string]any
		if json.Unmarshal(raw, &summary) != nil {
			continue
		}
		selsMap, _ := summary["selections"].(map[string]any)
		if selsMap == nil {
			continue
		}
		for _, mode := range modes {
			rawSel, ok := selsMap[mode]
			if !ok || rawSel == nil {
				continue
			}
			if sm, okM := rawSel.(map[string]any); okM {
				if _, hasMode := sm["mode"]; !hasMode {
					if arm, hasArm := sm["arm"]; hasArm {
						sm["mode"] = arm
					} else {
						sm["mode"] = mode
					}
				}
			}
			b, mErr := json.Marshal(rawSel)
			if mErr != nil {
				continue
			}
			var sel selection.Selection
			if json.Unmarshal(b, &sel) == nil {
				out = append(out, sel)
			}
		}
	}
	return out, nil
}

// BaseJudgedRow records one scored shared base rollout in `base_judged.json`.
type BaseJudgedRow struct {
	Task  string         `json:"task"`
	Label string         `json:"label"`
	RunID string         `json:"run_id"`
	Score map[string]any `json:"score"`
}

// Bases scores every reference base execution recorded across
// `<nsDir>/*/summary.json` and writes `<nsDir>/base_judged.json`.
func Bases(ctx context.Context, adapter bench.BenchmarkAdapter, nsDir string, out io.Writer) (int, error) {
	matches, err := filepath.Glob(filepath.Join(nsDir, "*", "summary.json"))
	if err != nil {
		return 2, err
	}
	slices.Sort(matches)

	var rows []BaseJudgedRow
	gradedCount := 0
	for _, sp := range matches {
		raw, rErr := os.ReadFile(sp)
		if rErr != nil {
			continue
		}
		var summary struct {
			TaskID string `json:"task_id"`
			Base   []struct {
				Label  string `json:"label"`
				RunID  string `json:"run_id"`
				RunDir string `json:"run_dir"`
			} `json:"base"`
		}
		if json.Unmarshal(raw, &summary) != nil {
			continue
		}
		for _, entry := range summary.Base {
			if entry.RunDir == "" {
				continue
			}
			var scoreMap map[string]any
			if info, stErr := os.Stat(entry.RunDir); stErr == nil && info.IsDir() {
				got, sErr := adapter.Score(ctx, entry.RunDir, summary.TaskID)
				if sErr == nil && got != nil && HasGrade(intPtrFromAny(got["n_passed"]), intPtrFromAny(got["n_criteria"])) {
					scoreMap = got
					gradedCount++
				}
			}
			shown := "-"
			if scoreMap != nil {
				shown = fmt.Sprintf("%v/%v", scoreMap["n_passed"], scoreMap["n_criteria"])
			}
			if out != nil {
				_, _ = fmt.Fprintf(out, "  %-52s %s %s\n", clip52(summary.TaskID), entry.Label, shown) // Progress log is best-effort.
			}
			rows = append(rows, BaseJudgedRow{
				Task:  summary.TaskID,
				Label: entry.Label,
				RunID: entry.RunID,
				Score: scoreMap,
			})
		}
	}
	if len(rows) == 0 {
		return 2, nil
	}
	dest := filepath.Join(nsDir, "base_judged.json")
	enc, err := json.MarshalIndent(rows, "", "  ")
	if err != nil {
		return 1, err
	}
	if err := fsx.AtomicWrite(dest, append(enc, '\n'), 0o644); err != nil {
		return 1, err
	}
	if gradedCount == len(rows) {
		return 0, nil
	}
	return 2, nil
}

func intPtrFromAny(v any) *int {
	switch x := v.(type) {
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) || math.Trunc(x) != x {
			return nil
		}
		n := int(x)
		return &n
	case int:
		n := x
		return &n
	case int64:
		n := int(x)
		return &n
	default:
		return nil
	}
}

func clip52(s string) string {
	if len(s) <= 52 {
		return s
	}
	return s[:52]
}
