// Package report aggregates post-hoc `judged.json` rows and task `summary.json`
// metadata into printable benchmark tables, `k=1` noise-floor notes, and
// pick-provenance / mixed-unit sanity warnings (`report.py` & `cli/report.py`).
package report

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bdkaizer/cine-harness2go/internal/core/judge"
)

// ModeKey identifies one `(Mode, K)` cell in a benchmark report.
type ModeKey struct {
	Mode string
	K    int
}

// ModeLabel maps `"agg"` -> `"parallel"` and `"seq"` -> `"sequential"`.
func ModeLabel(mode string) string {
	switch mode {
	case "agg":
		return "parallel"
	case "seq":
		return "sequential"
	default:
		return mode
	}
}

// Summary holds aggregated score, provenance, fallback, and spend figures for
// one `(Mode, K)` cell (`report.py:Summary`).
type Summary struct {
	Mode           string
	K              int
	N              int
	NUngraded      int
	Score          *float64
	AllPass        *float64
	KeptBase       int
	ChoseFinal     int
	ChoseCandidate int
	FellBack       int
	USD            float64
	Metrics        []string
}

// Name returns `"<parallel|sequential> k=<k>"`.
func (s Summary) Name() string {
	return fmt.Sprintf("%s k=%d", ModeLabel(s.Mode), s.K)
}

// Line formats one summary row matching `report.py:Summary.line`.
func (s Summary) Line(benchName string) string {
	if s.N == 0 || s.Score == nil {
		return fmt.Sprintf("  %s: no graded task", s.Name())
	}
	var figures string
	if benchName == "lab" && s.AllPass != nil {
		figures = fmt.Sprintf("partial %6.2f%% | pass %5.1f%%", *s.Score, *s.AllPass)
	} else {
		figures = fmt.Sprintf("score %6.2f%%", *s.Score)
	}
	pick := fmt.Sprintf(
		" | picked output: final %d / candidate %d / base %d",
		s.ChoseFinal, s.ChoseCandidate, s.KeptBase,
	)
	fb := ""
	if s.FellBack > 0 {
		fb = fmt.Sprintf(" | fell back %d", s.FellBack)
	}
	ug := ""
	if s.NUngraded > 0 {
		ug = fmt.Sprintf(" | ungraded %d", s.NUngraded)
	}
	return fmt.Sprintf("  %s: n=%3d | %s%s%s%s", s.Name(), s.N, figures, pick, fb, ug)
}

func pickKind(r judge.Scored) string {
	if strings.HasPrefix(r.Label, "base") {
		return "base"
	}
	if r.Mode == "agg" {
		if strings.HasPrefix(r.Label, "agg") {
			return "final"
		}
		return "candidate"
	}
	if r.Mode == "seq" {
		for idx := 1; idx <= r.K; idx++ {
			if r.Label == fmt.Sprintf("c%d", idx) {
				return "final"
			}
		}
		return "candidate"
	}
	return "candidate"
}

// Summarise groups `rows` by `(Mode, K)`, excluding ungraded rows from score
// denominators rather than treating them as zeros (`report.py:summarise`).
func Summarise(
	rows []judge.Scored,
	fellBack map[ModeKey]int,
	usd map[ModeKey]float64,
) []Summary {
	keySet := make(map[ModeKey]struct{})
	for _, r := range rows {
		keySet[ModeKey{Mode: r.Mode, K: r.K}] = struct{}{}
	}
	keys := make([]ModeKey, 0, len(keySet))
	for k := range keySet {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b ModeKey) int {
		if c := cmp.Compare(a.Mode, b.Mode); c != 0 {
			return c
		}
		return cmp.Compare(a.K, b.K)
	})

	out := make([]Summary, 0, len(keys))
	for _, key := range keys {
		var group, good []judge.Scored
		metricSet := make(map[string]struct{})
		for _, r := range rows {
			if r.Mode == key.Mode && r.K == key.K {
				group = append(group, r)
				if r.Graded() {
					good = append(good, r)
					if mStr, _ := r.Raw["metric"].(string); mStr != "" {
						metricSet[mStr] = struct{}{}
					}
				}
			}
		}

		metrics := make([]string, 0, len(metricSet))
		for m := range metricSet {
			metrics = append(metrics, m)
		}
		slices.Sort(metrics)

		s := Summary{
			Mode:      key.Mode,
			K:         key.K,
			N:         len(good),
			NUngraded: len(group) - len(good),
			FellBack:  fellBack[key],
			USD:       round2(usd[key]),
			Metrics:   metrics,
		}
		var sumFrac float64
		var passCount int
		for _, r := range good {
			if r.ChosenIsBase {
				s.KeptBase++
			}
			switch pickKind(r) {
			case "final":
				s.ChoseFinal++
			case "candidate":
				s.ChoseCandidate++
			}
			if f := r.Frac(); f != nil {
				sumFrac += *f
			}
			if r.AllPass {
				passCount++
			}
		}
		if len(good) > 0 {
			sc := round2(100.0 * sumFrac / float64(len(good)))
			ap := round2(100.0 * float64(passCount) / float64(len(good)))
			s.Score = &sc
			s.AllPass = &ap
		}
		out = append(out, s)
	}
	return out
}

// Render formats `summaries` into the printable multi-line report block
// matching `report.py:render`.
func Render(summaries []Summary, title, benchName string) string {
	var lines []string
	if title != "" {
		lines = append(lines, title, strings.Repeat("=", max(40, len(title))))
	}

	sortedByKMode := slices.Clone(summaries)
	slices.SortFunc(sortedByKMode, func(a, b Summary) int {
		if c := cmp.Compare(a.K, b.K); c != 0 {
			return c
		}
		return cmp.Compare(a.Mode, b.Mode)
	})
	for _, s := range sortedByKMode {
		lines = append(lines, s.Line(benchName))
	}

	at1 := make(map[string]Summary)
	for _, s := range summaries {
		if s.K == 1 && s.Score != nil {
			at1[s.Mode] = s
		}
	}
	if aggS, okA := at1["agg"]; okA {
		if seqS, okS := at1["seq"]; okS {
			gap := math.Abs(*aggS.Score - *seqS.Score)
			lines = append(lines,
				"",
				"  NOTE  at k=1 the parallel and sequential modes are the same procedure (one INVARIANT draw, one DOMAIN draw, one composition).",
				fmt.Sprintf("        The %.2f pt between them is therefore a NOISE FLOOR, not a result -- an effect at k>=2 has to clear it.", gap),
			)
		}
	}

	for _, s := range summaries {
		if s.N > 0 && float64(s.ChoseFinal) <= 0.25*float64(s.N) {
			lines = append(lines,
				"",
				fmt.Sprintf(
					"  WARNING  %s: the mode's own final was chosen on only %d/%d tasks. These records include outputs outside the published pool of %d composed finals.",
					s.Name(), s.ChoseFinal, s.N, s.K,
				),
			)
		}
	}
	for _, s := range summaries {
		if s.N > 0 && float64(s.KeptBase) >= 0.8*float64(s.N) {
			lines = append(lines,
				"",
				fmt.Sprintf(
					"  WARNING  %s: selection chose a reference output on %d/%d tasks, outside the published pool of composed outputs.",
					s.Name(), s.KeptBase, s.N,
				),
			)
		}
	}
	for _, s := range summaries {
		if s.FellBack > 0 {
			lines = append(lines,
				"",
				fmt.Sprintf(
					"  WARNING  %s: %d stage(s) fell back to the inherited harness. Inspect the stage errors when interpreting these results.",
					s.Name(), s.FellBack,
				),
			)
		}
	}
	for _, s := range summaries {
		if len(s.Metrics) > 1 {
			lines = append(lines,
				"",
				fmt.Sprintf(
					"  WARNING  %s: graded rows carry MIXED scoring units (%s). The score averages weighted points with unweighted criteria counts (about 20 pt apart on JobBench); re-judge the fallback rows before comparing this line with any published number.",
					s.Name(), strings.Join(s.Metrics, ", "),
				),
			)
		}
	}
	return strings.Join(lines, "\n")
}

// SpendAndFallbacks scans `<nsDir>/*/summary.json` to sum stage fallbacks and
// improver USD spend per `(mode, k)` (`cli/report.py:_spend_and_fallbacks`).
func SpendAndFallbacks(nsDir string, modes []string, k int) (fellBack map[ModeKey]int, usd map[ModeKey]float64) {
	fellBack = make(map[ModeKey]int)
	usd = make(map[ModeKey]float64)

	matches, err := filepath.Glob(filepath.Join(nsDir, "*", "summary.json"))
	if err != nil {
		return fellBack, usd
	}
	slices.Sort(matches)

	for _, sp := range matches {
		raw, rErr := os.ReadFile(sp)
		if rErr != nil {
			continue
		}
		var summary map[string]any
		if json.Unmarshal(raw, &summary) != nil {
			continue
		}
		records, _ := summary["modes"].(map[string]any)
		if records == nil {
			records, _ = summary["arms"].(map[string]any)
		}
		sels, _ := summary["selections"].(map[string]any)

		for _, mode := range modes {
			key := ModeKey{Mode: mode, K: k}
			rec, _ := records[mode].(map[string]any)
			if fbArr, ok := rec["fell_back"].([]any); ok {
				fellBack[key] += len(fbArr)
			}
			var stageSpend float64
			if stArr, ok := rec["stages"].([]any); ok {
				for _, item := range stArr {
					sm, _ := item.(map[string]any)
					if v, okV := sm["usd"].(float64); okV {
						stageSpend += v
					}
				}
			}
			selMap, _ := sels[mode].(map[string]any)
			selUSD, _ := selMap["usd"].(float64)
			usd[key] += stageSpend + selUSD
		}
	}
	return fellBack, usd
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
