// Package eval normalizes post-hoc judge results, work batch summaries, timing,
// coverage/LOC metrics, and learned-library EXPERIENCE.md lessons into
// structured comparisons and promotable lesson candidates.
package eval

// RunSummaryItem is a lightweight catalog entry returned by DiscoverRuns.
type RunSummaryItem struct {
	ID          string  `json:"id"`
	Kind        string  `json:"kind"` // "run" | "work"
	Path        string  `json:"path"`
	Suite       string  `json:"suite,omitempty"`
	Mode        string  `json:"mode,omitempty"`
	SolverModel string  `json:"solver_model,omitempty"`
	Tasks       int     `json:"tasks"`
	Graded      int     `json:"graded"`
	MeanScore   float64 `json:"mean_score_pct"`
	DurationSec float64 `json:"duration_sec"`
	UpdatedAt   string  `json:"updated_at,omitempty"`
}

// RunSnapshot is a normalized view of either a Harness² `run` namespace
// (`runs/adapt/<ns>`) or a daily-driver `work` batch (`runs/work-*`).
type RunSnapshot struct {
	ID            string                `json:"id"`
	Label         string                `json:"label"`
	Kind          string                `json:"kind"` // "run" | "work"
	Path          string                `json:"path"`
	Suite         string                `json:"suite,omitempty"`
	Mode          string                `json:"mode,omitempty"`
	K             int                   `json:"k,omitempty"`
	Tag           string                `json:"tag,omitempty"`
	SolverModel   string                `json:"solver_model,omitempty"`
	ProposerModel string                `json:"proposer_model,omitempty"`
	SelectorModel string                `json:"selector_model,omitempty"`
	LibraryRoot   string                `json:"library_root,omitempty"`
	StartedAt     string                `json:"started_at,omitempty"`
	FinishedAt    string                `json:"finished_at,omitempty"`
	DurationSec   float64               `json:"duration_sec"`
	TotalSpendUSD float64               `json:"total_spend_usd,omitempty"`
	Tasks         map[string]TaskMetric `json:"tasks"`
	TaskOrder     []string              `json:"task_order"`
	Aggregate     AggregateMetric       `json:"aggregate"`
}

// TaskMetric captures normalized per-task verification, coverage, LOC, and timing metrics.
type TaskMetric struct {
	TaskID          string             `json:"task_id"`
	Domain          string             `json:"domain,omitempty"`
	Label           string             `json:"label,omitempty"`
	RunDir          string             `json:"run_dir,omitempty"`
	PatchPath       string             `json:"patch_path,omitempty"`
	Branch          string             `json:"branch,omitempty"`
	Graded          bool               `json:"graded"`
	NPassed         int                `json:"n_passed"`
	NCriteria       int                `json:"n_criteria"`
	ScorePct        *float64           `json:"score_pct,omitempty"`
	AllPass         bool               `json:"all_pass"`
	ChosenIsBase    bool               `json:"chosen_is_base,omitempty"`
	TestPassed      int                `json:"test_passed,omitempty"`
	TestTotal       int                `json:"test_total,omitempty"`
	VetOK           *bool              `json:"vet_ok,omitempty"`
	LintOK          *bool              `json:"lint_ok,omitempty"`
	CIOK            *bool              `json:"ci_ok,omitempty"`
	CoveragePct     *float64           `json:"coverage_pct,omitempty"`
	ProdLOC         int                `json:"prod_loc,omitempty"`
	TestLOC         int                `json:"test_loc,omitempty"`
	ChangedFiles    []string           `json:"changed_files,omitempty"`
	DurationSec     float64            `json:"duration_sec,omitempty"`
	StaticBlocking  int                `json:"static_blocking,omitempty"`
	StaticAdvisory  int                `json:"static_advisory,omitempty"`
	LLMJudgeModel   string             `json:"llm_judge_model,omitempty"`
	LLMJudgeVerdict string             `json:"llm_judge_verdict,omitempty"`
	LLMBlocking     int                `json:"llm_blocking,omitempty"`
	LLMMinor        int                `json:"llm_minor,omitempty"`
	FailFirstRepros int                `json:"fail_first_repros,omitempty"`
	Findings        []TaskJudgeFinding `json:"findings,omitempty"`
	Error           string             `json:"error,omitempty"`
}

// TaskJudgeFinding is the normalized view of one Layer 2 static or Layer 3 LLM/fail-first finding.
type TaskJudgeFinding struct {
	Layer        string `json:"layer"`             // "static" | "llm_rubric" | "fail_first"
	Axis         string `json:"axis,omitempty"`    // rubric axis or "static"
	RuleID       string `json:"rule_id,omitempty"` // "AP-01".."AP-05" or "JF-01"
	Severity     string `json:"severity"`          // "blocking" | "minor" | "advisory"
	File         string `json:"file,omitempty"`
	Line         int    `json:"line,omitempty"`
	ReqRef       string `json:"req_ref,omitempty"`
	Title        string `json:"title,omitempty"`
	Detail       string `json:"detail,omitempty"`
	SuggestedFix string `json:"suggested_fix,omitempty"`
	TestName     string `json:"test_name,omitempty"`
	TestStatus   string `json:"test_status,omitempty"`
	TestCode     string `json:"test_code,omitempty"`
	TestOutput   string `json:"test_output,omitempty"`
}

// AggregateMetric summarizes a RunSnapshot across all tasks.
type AggregateMetric struct {
	NTasks               int      `json:"n_tasks"`
	NGraded              int      `json:"n_graded"`
	NUngraded            int      `json:"n_ungraded"`
	NAllPass             int      `json:"n_all_pass"`
	MeanScorePct         *float64 `json:"mean_score_pct,omitempty"`
	AllPassPct           *float64 `json:"all_pass_pct,omitempty"`
	CIPassCount          int      `json:"ci_pass_count"`
	CITotalCount         int      `json:"ci_total_count"`
	MeanCoveragePct      *float64 `json:"mean_coverage_pct,omitempty"`
	TotalTests           int      `json:"total_tests"`
	TotalProdLOC         int      `json:"total_prod_loc"`
	TotalTestLOC         int      `json:"total_test_loc"`
	TotalStaticBlocking  int      `json:"total_static_blocking,omitempty"`
	TotalLLMBlocking     int      `json:"total_llm_blocking,omitempty"`
	TotalFailFirstRepros int      `json:"total_fail_first_repros,omitempty"`
	ChoseFinal           int      `json:"chose_final,omitempty"`
	ChoseCandidate       int      `json:"chose_candidate,omitempty"`
	KeptBase             int      `json:"kept_base,omitempty"`
	FellBack             int      `json:"fell_back,omitempty"`
}

// CompareOptions configures regression detection during run comparison.
type CompareOptions struct {
	MinCoveragePct        float64
	MaxScoreRegressionPct float64
}

// ComparisonReport compares two or more RunSnapshots across aligned tasks.
type ComparisonReport struct {
	ID          string              `json:"id"`
	CreatedAt   string              `json:"created_at"`
	Runs        []RunSnapshot       `json:"runs"`
	TaskOrder   []string            `json:"task_order"`
	Rows        []ComparisonRow     `json:"rows"`
	Regressions []RegressionFinding `json:"regressions,omitempty"`
}

// ComparisonRow aligns one task across every compared run.
type ComparisonRow struct {
	TaskID    string                `json:"task_id"`
	Domain    string                `json:"domain,omitempty"`
	Cells     map[string]TaskMetric `json:"cells"` // keyed by RunSnapshot.Label
	BestLabel string                `json:"best_label,omitempty"`
	Notes     []string              `json:"notes,omitempty"`
}

// RegressionFinding flags a score, CI, or coverage regression against baseline or policy.
type RegressionFinding struct {
	TaskID   string `json:"task_id"`
	RunLabel string `json:"run_label"`
	Kind     string `json:"kind"` // "score_regression" | "ci_regression" | "low_coverage"
	Detail   string `json:"detail"`
}

// SummaryItem describes a saved comparison report on disk.
type SummaryItem struct {
	ID          string   `json:"id"`
	CreatedAt   string   `json:"created_at"`
	RunLabels   []string `json:"run_labels"`
	Tasks       int      `json:"tasks"`
	Regressions int      `json:"regressions"`
	JSONPath    string   `json:"json_path"`
	MDPath      string   `json:"md_path"`
}

// LibrarySummary catalogs one discovered experience library root.
type LibrarySummary struct {
	ID      string   `json:"id"`
	Suite   string   `json:"suite"`
	Variant string   `json:"variant"`
	Path    string   `json:"path"`
	Domains []string `json:"domains"`
	Entries int      `json:"entries"`
}

// ComponentEdit is one structured row parsed from `## What each edit did` in `EXPERIENCE.md`.
type ComponentEdit struct {
	Component  string   `json:"component"`
	Candidates []string `json:"candidates,omitempty"`
	Change     string   `json:"change"`
	Observed   string   `json:"observed"`
	Verdict    string   `json:"verdict"` // "helped" | "confounded" | "no observed effect" | "hurt"
}

// LessonJudgeScore joins post-hoc judge metrics onto a LessonCandidate.
type LessonJudgeScore struct {
	NPassed         int      `json:"n_passed"`
	NCriteria       int      `json:"n_criteria"`
	Frac            float64  `json:"frac"`
	AllPass         bool     `json:"all_pass"`
	CIOK            *bool    `json:"ci_ok,omitempty"`
	CoveragePct     *float64 `json:"coverage_pct,omitempty"`
	StaticBlocking  int      `json:"static_blocking,omitempty"`
	LLMJudgeVerdict string   `json:"llm_judge_verdict,omitempty"`
	LLMBlocking     int      `json:"llm_blocking,omitempty"`
	FailFirstRepros int      `json:"fail_first_repros,omitempty"`
}

// FileDiff records a single harness file delta between baseHarness and a library harness.
type FileDiff struct {
	Path        string `json:"path"`
	Status      string `json:"status"` // "added" | "modified" | "deleted"
	UnifiedDiff string `json:"unified_diff"`
	BytesDelta  int    `json:"bytes_delta"`
}

// LessonCandidate represents one evidence-backed library entry eligible for review and promotion.
type LessonCandidate struct {
	ID                string            `json:"id"`
	Suite             string            `json:"suite,omitempty"`
	LibraryRoot       string            `json:"library_root"`
	Mode              string            `json:"mode"`
	Domain            string            `json:"domain"`
	TaskID            string            `json:"task_id"`
	TaskSlug          string            `json:"task_slug"`
	AdoptedLabel      string            `json:"adopted_label,omitempty"`
	RunID             string            `json:"run_id,omitempty"`
	ComponentsSummary string            `json:"components_summary,omitempty"`
	Why               string            `json:"why,omitempty"`
	HarnessDir        string            `json:"harness_dir"`
	ExperiencePath    string            `json:"experience_path"`
	Cue               string            `json:"cue"`
	Lesson            string            `json:"lesson"`
	Evidence          string            `json:"evidence"`
	Confidence        string            `json:"confidence"`
	ConfidenceLevel   string            `json:"confidence_level"` // "high" | "medium" | "low" | "unknown"
	Edits             []ComponentEdit   `json:"edits,omitempty"`
	JudgeScore        *LessonJudgeScore `json:"judge_score,omitempty"`
	ModifiedFiles     []FileDiff        `json:"modified_files,omitempty"`
}

// ExtractLessonsOptions configures scanning a learned library for LessonCandidates.
type ExtractLessonsOptions struct {
	LibraryRoot  string
	JudgedPath   string
	BaseHarness  string
	Suite        string
	ExcludePaths []string
}
