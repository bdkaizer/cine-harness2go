package eval

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bdkaizer/cine-harness2go/internal/core/judge"
)

// TaskDiagnosis classifies a failing or partial task in a run to distinguish
// prompt/spec omissions (`prompt_contract_gap`) from implementation or CI issues.
type TaskDiagnosis struct {
	TaskID           string `json:"task_id"`
	Domain           string `json:"domain,omitempty"`
	Category         string `json:"category"` // "prompt_contract_gap" | "build_failure" | "ci_failure" | "test_failure" | "ungraded"
	ScoreSummary     string `json:"score_summary"`
	Detail           string `json:"detail"`
	SuggestedAction  string `json:"suggested_action"`
	RerunRecommended bool   `json:"rerun_recommended"`
}

// DiagnoseRun inspects a RunSnapshot (plus raw judge outputs when available) and
// returns actionable diagnostics for every non-100% or failing task.
func DiagnoseRun(snap RunSnapshot) []TaskDiagnosis {
	rawByTask := make(map[string]judge.Scored)
	if snap.Path != "" {
		if rows, err := judge.LoadRows(filepath.Join(snap.Path, "judged.json")); err == nil {
			for _, r := range rows {
				rawByTask[r.TaskID] = r
			}
		}
	}

	var out []TaskDiagnosis
	for _, tid := range snap.TaskOrder {
		tm := snap.Tasks[tid]
		if tm.Graded && tm.AllPass && (tm.CIOK == nil || *tm.CIOK) {
			continue
		}
		diag := TaskDiagnosis{
			TaskID:           tid,
			Domain:           tm.Domain,
			RerunRecommended: true,
		}
		if !tm.Graded {
			diag.Category = "ungraded"
			diag.ScoreSummary = "ungraded"
			diag.Detail = tm.Error
			diag.SuggestedAction = "Re-run judge or check rollout artifacts."
			out = append(out, diag)
			continue
		}

		diag.ScoreSummary = formatCellBrief(tm)
		jr := rawByTask[tid]
		raw := jr.Raw

		buildFailed, _ := raw["build_failed"].(bool)
		vetOut, _ := raw["vet_output"].(string)
		testOut, _ := raw["test_output"].(string)
		ciOut, _ := raw["ci_output"].(string)
		combined := vetOut + "\n" + testOut + "\n" + ciOut

		if buildFailed {
			if sig := extractPromptGapLine(combined); sig != "" {
				diag.Category = "prompt_contract_gap"
				diag.Detail = sig
				diag.SuggestedAction = "Add the missing exported symbol/field to the task prompt, then re-run only this task via `--only-tasks " + tid + "`."
			} else {
				diag.Category = "build_failure"
				diag.Detail = firstNonEmptyLine(vetOut, testOut, ciOut)
				diag.SuggestedAction = "Inspect compile error and re-run `--only-tasks " + tid + "`."
			}
			out = append(out, diag)
			continue
		}

		if tm.CIOK != nil && !*tm.CIOK {
			diag.Category = "ci_failure"
			diag.Detail = firstNonEmptyLine(ciOut, vetOut)
			diag.SuggestedAction = "Inspect scripts/ci.sh diagnostic; fix harness/prompt rule and re-run `--only-tasks " + tid + "`."
			out = append(out, diag)
			continue
		}

		var failedTests []string
		if arr, ok := raw["failed_tests"].([]any); ok {
			for _, it := range arr {
				if s, okS := it.(string); okS {
					failedTests = append(failedTests, s)
				}
			}
		}
		slices.Sort(failedTests)
		diag.Category = "test_failure"
		if len(failedTests) > 0 {
			diag.Detail = "failed: " + strings.Join(failedTests, ", ")
		} else {
			diag.Detail = "partial test pass"
		}
		diag.SuggestedAction = "Inspect failed test assertion vs prompt contract; tighten prompt or promote skill and re-run `--only-tasks " + tid + "`."
		out = append(out, diag)
	}
	return out
}

func extractPromptGapLine(text string) string {
	markers := []string{
		"unknown field ",
		"undefined: ",
		"does not implement ",
		"has no field or method ",
		"cannot use ",
		"too many arguments in call to ",
		"not enough arguments in call to ",
	}
	for _, raw := range strings.Split(text, "\n") {
		ln := strings.TrimSpace(raw)
		if ln == "" {
			continue
		}
		for _, m := range markers {
			if strings.Contains(ln, m) {
				return ln
			}
		}
	}
	return ""
}

func firstNonEmptyLine(texts ...string) string {
	for _, t := range texts {
		for _, raw := range strings.Split(t, "\n") {
			if ln := strings.TrimSpace(raw); ln != "" && !strings.HasPrefix(ln, "NOTE:") && !strings.HasPrefix(ln, "==>") {
				return ln
			}
		}
	}
	_ = os.ErrNotExist
	return ""
}
