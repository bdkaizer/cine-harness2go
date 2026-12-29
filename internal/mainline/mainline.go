// Package mainline orchestrates mainline development workflows on top of the
// cine-mcp ledger registry, SpannerCG pre-flight lane scheduler, star-topology
// channel broker, ATIF v2.0 trajectory journal, layered CI/AST/LLM-judge gate,
// and human-merge-gated lesson reconciliation.
//
// During the Phase 4 pilot, mainline operations are restricted fail-closed to
// [AllowedRepos] (`cine-tools`). Candidate lessons and harness edits produced
// during a mainline run are staged into `<run-dir>/pending_promotions/` and
// are never written to the shared domain library or SQLite `lessons` table
// until [Reconcile] verifies that the exported patch has been merged onto the
// target repository's `main` branch.
package mainline

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/atif"
	"github.com/bdkaizer/cine-harness2go/internal/bench/godev"
	"github.com/bdkaizer/cine-harness2go/internal/broker"
	"github.com/bdkaizer/cine-harness2go/internal/core/eval"
	"github.com/bdkaizer/cine-harness2go/internal/core/library"
	"github.com/bdkaizer/cine-harness2go/internal/core/proposer"
	"github.com/bdkaizer/cine-harness2go/internal/core/store"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
	"github.com/bdkaizer/cine-harness2go/internal/fsx"
	"github.com/bdkaizer/cine-harness2go/internal/ledgerdoc"
	"github.com/bdkaizer/cine-harness2go/internal/mailbox"
	"github.com/bdkaizer/cine-harness2go/internal/preflight"
	"github.com/bdkaizer/cine-harness2go/internal/procx"
	"github.com/bdkaizer/cine-harness2go/internal/substrate/agy"
	"github.com/bdkaizer/cine-harness2go/internal/syncx"
)

// AllowedRepos restricts mainline mode to `cine-tools` during the Phase 4 pilot.
var AllowedRepos = []string{"cine-tools"}

// Sentinel errors; inspect with errors.Is.
var (
	ErrRepoNotAllowed = errors.New("mainline: repository not allowed in pilot")
	ErrInvalid        = errors.New("mainline: invalid input")
	ErrNoTasks        = errors.New("mainline: no candidate tasks found")
	ErrCrossRepo      = errors.New("mainline: cross-repo blast radius blocked in single-repo run")
)

const (
	maxIssuesFileBytes = 2 << 20
	maxPatchFileBytes  = 10 << 20
	maxProposalBytes   = 2 << 20
)

var (
	taskIDRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	slugCleanRe = regexp.MustCompile(`[^a-z0-9._-]+`)
	backtickRe  = regexp.MustCompile("`([^`\r\n]{1,128})`")
	planTodoRe  = regexp.MustCompile(`^\s*[-*]\s+\[\s\]\s+(.+)$`)
)

// ValidateRepo enforces the Phase 4 pilot restriction ([AllowedRepos]).
func ValidateRepo(repo string) error {
	trimmed := strings.TrimSpace(repo)
	if !slices.Contains(AllowedRepos, trimmed) {
		return fmt.Errorf("%w: %q (allowed: %s)", ErrRepoNotAllowed, trimmed, strings.Join(AllowedRepos, ", "))
	}
	return nil
}

// Slug normalizes s into a lowercase task/branch slug matching `^[a-z0-9][a-z0-9._-]{0,63}$`.
func Slug(s string) string {
	low := strings.ToLower(strings.TrimSpace(s))
	cleaned := strings.Trim(slugCleanRe.ReplaceAllString(low, "-"), ".-_")
	for strings.Contains(cleaned, "..") {
		cleaned = strings.ReplaceAll(cleaned, "..", ".")
	}
	for strings.Contains(cleaned, "--") {
		cleaned = strings.ReplaceAll(cleaned, "--", "-")
	}
	if cleaned == "" {
		return "task"
	}
	if len(cleaned) > 64 {
		cleaned = strings.TrimRight(cleaned[:64], ".-_")
	}
	if cleaned == "" {
		return "task"
	}
	return cleaned
}

// TaskSpec describes one candidate mainline development task.
type TaskSpec struct {
	ID         string            `json:"id"`
	BacklogID  string            `json:"backlog_id,omitempty"`
	Source     string            `json:"source,omitempty"` // "backlog" | "plan" | "issues"
	Repo       string            `json:"repo"`
	Domain     string            `json:"domain,omitempty"`
	Branch     string            `json:"branch,omitempty"`
	Title      string            `json:"title"`
	Prompt     string            `json:"prompt"`
	Seeds      []string          `json:"seeds,omitempty"`
	TimeoutSec int               `json:"timeout_sec,omitempty"`
	Preflight  *preflight.Report `json:"preflight,omitempty"`
}

// DiscoverOptions configures [DiscoverTasks].
type DiscoverOptions struct {
	Repo       string
	Domain     string
	TaskFilter string // optional exact ID or BacklogID filter (case-insensitive)
	MaxTasks   int    // optional cap (>0)
	IssuesFile string // optional JSON array (or {"issues":[...]}) of additional TaskSpec items
}

var nonSymbolExts = []string{
	".go", ".md", ".json", ".sh", ".yml", ".yaml", ".toml", ".txt",
	".patch", ".diff", ".xz", ".gz", ".tar", ".db", ".sql", ".qnt", ".dfy", ".lean",
}

// ExtractSeeds scans backticked code spans in text and returns up to
// [preflight.MaxSeeds] unique Go symbol names (`Func` or `Type.Method`) that
// contain at least one uppercase ASCII letter and do not carry a file extension.
func ExtractSeeds(text string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range backtickRe.FindAllStringSubmatch(text, -1) {
		cand := strings.TrimSpace(m[1])
		// Strip trailing () call syntax such as `ApplyOne(...)` or `Validate()`.
		if idx := strings.IndexByte(cand, '('); idx > 0 {
			cand = cand[:idx]
		}
		cand = strings.TrimPrefix(cand, "*")
		low := strings.ToLower(cand)
		hasExt := false
		for _, ext := range nonSymbolExts {
			if strings.HasSuffix(low, ext) {
				hasExt = true
				break
			}
		}
		if hasExt || !hasUpperASCII(cand) || !preflight.ValidSymbol(cand) {
			continue
		}
		if !seen[cand] {
			seen[cand] = true
			out = append(out, cand)
			if len(out) >= preflight.MaxSeeds {
				break
			}
		}
	}
	return out
}

func hasUpperASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' {
			return true
		}
	}
	return false
}

func validateAndNormalizeTask(repo, defaultDomain string, seenIDs map[string]bool, t TaskSpec) (TaskSpec, error) {
	t.ID = Slug(t.ID)
	if !taskIDRe.MatchString(t.ID) || strings.Contains(t.ID, "..") {
		return TaskSpec{}, fmt.Errorf("%w: task id %q", ErrInvalid, t.ID)
	}
	if seenIDs[t.ID] {
		return TaskSpec{}, fmt.Errorf("%w: duplicate task id %q", ErrInvalid, t.ID)
	}
	t.Repo = repo
	if strings.TrimSpace(t.Domain) == "" {
		t.Domain = defaultDomain
	}
	t.Title = strings.TrimSpace(t.Title)
	t.Prompt = strings.TrimSpace(t.Prompt)
	if t.Title == "" || t.Prompt == "" {
		return TaskSpec{}, fmt.Errorf("%w: task %s requires title and prompt", ErrInvalid, t.ID)
	}
	if strings.TrimSpace(t.Branch) == "" {
		prefix := "feat/"
		if t.Source == "backlog" {
			prefix = "fix/"
		}
		t.Branch = prefix + t.ID
	}
	if strings.HasPrefix(t.Branch, "-") || strings.Contains(t.Branch, "..") || strings.ContainsAny(t.Branch, " \t\r\n") {
		return TaskSpec{}, fmt.Errorf("%w: invalid branch %q on task %s", ErrInvalid, t.Branch, t.ID)
	}
	if len(t.Seeds) == 0 {
		t.Seeds = ExtractSeeds(t.Title + "\n" + t.Prompt)
	} else {
		for _, s := range t.Seeds {
			if !preflight.ValidSymbol(s) {
				return TaskSpec{}, fmt.Errorf("%w: task %s seed %q", ErrInvalid, t.ID, s)
			}
		}
	}
	seenIDs[t.ID] = true
	return t, nil
}

// DiscoverTasks collects candidate tasks from repo's `docs/REVIEW_BACKLOG.md`
// (`## Deferred`), `PLAN.md` / `docs/PLAN.md` unchecked `- [ ]` items, and an
// optional JSON issues file.
func DiscoverTasks(reg *ledgerdoc.Registry, opts DiscoverOptions) ([]TaskSpec, error) {
	if err := ValidateRepo(opts.Repo); err != nil {
		return nil, err
	}
	if reg == nil {
		return nil, fmt.Errorf("%w: nil ledger registry", ErrInvalid)
	}
	domain := strings.TrimSpace(opts.Domain)
	if domain == "" {
		domain = opts.Repo
	}

	var tasks []TaskSpec
	seenIDs := map[string]bool{}
	add := func(t TaskSpec) error {
		norm, err := validateAndNormalizeTask(opts.Repo, domain, seenIDs, t)
		if err != nil {
			return err
		}
		tasks = append(tasks, norm)
		return nil
	}

	if doc, err := reg.ReadBacklog(opts.Repo); err == nil {
		for _, it := range doc.Items(ledgerdoc.SectionDeferred) {
			if strings.TrimSpace(it.ID) == "" {
				continue
			}
			title := fmt.Sprintf("fix(%s): %s (%s)", opts.Repo, strings.TrimSpace(it.Title), it.ID)
			prompt := buildBacklogPrompt(opts.Repo, it)
			if err := add(TaskSpec{
				ID:        it.ID,
				BacklogID: it.ID,
				Source:    "backlog",
				Branch:    "fix/" + Slug(it.ID),
				Title:     title,
				Prompt:    prompt,
				Seeds:     ExtractSeeds(it.Title + "\n" + it.Body),
			}); err != nil {
				return nil, err
			}
		}
	} else if !errors.Is(err, ledgerdoc.ErrLedgerMissing) {
		return nil, err
	}

	if _, planBytes, err := reg.ReadPlan(opts.Repo); err == nil {
		for idx, todo := range extractPlanTodos(string(planBytes)) {
			id := fmt.Sprintf("plan-%02d-%s", idx+1, Slug(todo))
			if len(id) > 48 {
				id = strings.TrimRight(id[:48], ".-_")
			}
			title := fmt.Sprintf("feat(%s): %s", opts.Repo, todo)
			prompt := buildPlanPrompt(opts.Repo, todo)
			if err := add(TaskSpec{
				ID:     id,
				Source: "plan",
				Branch: "feat/" + id,
				Title:  title,
				Prompt: prompt,
				Seeds:  ExtractSeeds(todo),
			}); err != nil {
				return nil, err
			}
		}
	} else if !errors.Is(err, ledgerdoc.ErrLedgerMissing) {
		return nil, err
	}

	if strings.TrimSpace(opts.IssuesFile) != "" {
		extra, err := loadTaskSpecsFile(opts.IssuesFile)
		if err != nil {
			return nil, err
		}
		for _, t := range extra {
			if t.Source == "" {
				t.Source = "issues"
			}
			if err := add(t); err != nil {
				return nil, err
			}
		}
	}

	if f := strings.TrimSpace(opts.TaskFilter); f != "" {
		var filtered []TaskSpec
		for _, t := range tasks {
			if strings.EqualFold(t.ID, f) || strings.EqualFold(t.BacklogID, f) || strings.EqualFold(t.ID, Slug(f)) {
				filtered = append(filtered, t)
			}
		}
		tasks = filtered
	}
	if opts.MaxTasks > 0 && len(tasks) > opts.MaxTasks {
		tasks = tasks[:opts.MaxTasks]
	}
	return tasks, nil
}

func buildBacklogPrompt(repo string, it ledgerdoc.Item) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Resolve deferred backlog item `%s` in `%s`.\n\n", it.ID, repo)
	if it.Severity != "" {
		fmt.Fprintf(&b, "- **Severity**: %s\n", it.Severity)
	}
	fmt.Fprintf(&b, "- **Summary**: %s\n\n", it.Title)
	if strings.TrimSpace(it.Body) != "" {
		b.WriteString("## Details\n\n")
		b.WriteString(strings.TrimSpace(it.Body))
		b.WriteString("\n\n")
	}
	b.WriteString("## Scope & Verification Rules\n\n")
	b.WriteString("- Keep edits strictly scoped to production Go code and canonical `*_test.go` regression tests.\n")
	b.WriteString("- Do NOT edit `PLAN.md`, `docs/PLAN.md`, `docs/REVIEW_BACKLOG.md`, or `docs/REVIEW_LEDGER.md` (the orchestrator owns project ledgers).\n")
	b.WriteString("- Run `BASH_ENV= GOWORK=off bash scripts/ci.sh` and ensure all checks pass.\n")
	return b.String()
}

func buildPlanPrompt(repo, todo string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Implement roadmap item in `%s`:\n\n- %s\n\n", repo, todo)
	b.WriteString("## Scope & Verification Rules\n\n")
	b.WriteString("- Keep edits strictly scoped to production Go code and canonical `*_test.go` tests.\n")
	b.WriteString("- Do NOT edit `PLAN.md`, `docs/PLAN.md`, `docs/REVIEW_BACKLOG.md`, or `docs/REVIEW_LEDGER.md`.\n")
	b.WriteString("- Run `BASH_ENV= GOWORK=off bash scripts/ci.sh` and ensure all checks pass.\n")
	return b.String()
}

func extractPlanTodos(md string) []string {
	var out []string
	inFence := false
	for ln := range strings.SplitSeq(strings.ReplaceAll(md, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(strings.TrimSpace(ln), "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if m := planTodoRe.FindStringSubmatch(ln); m != nil {
			item := strings.TrimSpace(m[1])
			if item != "" {
				out = append(out, item)
			}
		}
	}
	return out
}

func loadTaskSpecsFile(path string) ([]TaskSpec, error) {
	data, err := readCapped(path, maxIssuesFileBytes)
	if err != nil {
		return nil, fmt.Errorf("mainline: read issues %s: %w", path, err)
	}
	var list []TaskSpec
	if err := json.Unmarshal(data, &list); err != nil {
		var wrapped struct {
			Issues []TaskSpec `json:"issues"`
		}
		if wErr := json.Unmarshal(data, &wrapped); wErr != nil {
			return nil, fmt.Errorf("%w: decode issues %s: %w", ErrInvalid, path, err)
		}
		list = wrapped.Issues
	}
	return list, nil
}

// WorkerOutput captures one worker's execution artifacts before gating.
type WorkerOutput struct {
	RunDir          string              `json:"run_dir"`
	BaseSHA         string              `json:"base_sha"`
	BundlePath      string              `json:"bundle_path,omitempty"`
	PatchPath       string              `json:"patch_path"`
	FormatPatchPath string              `json:"format_patch_path"`
	HasChanges      bool                `json:"has_changes"`
	Experience      *library.Experience `json:"experience,omitempty"`
	HarnessTree     tree.Tree           `json:"harness_tree,omitempty"`
	AdoptedLabel    string              `json:"adopted_label,omitempty"`
	AdoptedWhy      string              `json:"adopted_why,omitempty"`
}

// WorkerFunc executes one task in an isolated checkout without mutating live
// project ledgers or live domain libraries.
type WorkerFunc func(ctx context.Context, task TaskSpec, taskWorkDir string) (WorkerOutput, error)

// GateResult summarizes the post-rollout CI + static AST + LLM judge gate.
type GateResult struct {
	Passed  bool           `json:"passed"`
	Score   map[string]any `json:"score,omitempty"`
	Summary string         `json:"summary,omitempty"`
}

// GateFunc evaluates a worker's candidate patch.
type GateFunc func(ctx context.Context, task TaskSpec, out WorkerOutput) (GateResult, error)

type judgeJob struct {
	task  TaskSpec
	out   WorkerOutput
	reply chan GateResult
}

// Options configures [Run].
type Options struct {
	Repo           string
	ReposRoot      string
	Domain         string
	Tasks          []TaskSpec // pre-discovered tasks; when empty, DiscoverTasks is called
	TaskFilter     string
	MaxTasks       int
	IssuesFile     string
	RunDir         string // destination run directory (required unless MailboxDir is set)
	OutDir         string // destination directory for gem-export .patch + .meta.json (required unless MailboxDir is set)
	MailboxDir     string // when non-empty, post pre-flighted tasks into remote mailbox instead of running locally
	LeaseSeconds   int
	Workers        int // parallel lane concurrency (default 1..2)
	PreflightDepth int
	AllowCrossRepo bool
	Graph          preflight.Graph
	Store          *store.Store
	LibraryRoot    string // read-only seed library (never written during Run!)

	// Production worker/gate dependencies (used when Worker / Gate hooks are nil).
	Mode            string // "fast" (default) or "refine"
	K               int
	RecursionMode   string
	BaseHarness     string
	WorkspaceTar    string
	AgySubstrate    *agy.Substrate
	Proposer        proposer.Channel
	Selector        proposer.Channel
	LLMJudge        *godev.LLMJudgeOptions
	StaticAuditMode string // default "blocking"
	GoProxyOff      bool
	UseJSONSchema   bool

	// Optional hooks for hermetic testing.
	Worker WorkerFunc
	Gate   GateFunc
	Now    func() time.Time
}

// TaskOutcome records the result of one mainline task.
type TaskOutcome struct {
	TaskID            string            `json:"task_id"`
	BacklogID         string            `json:"backlog_id,omitempty"`
	Branch            string            `json:"branch"`
	Title             string            `json:"title"`
	Lane              int               `json:"lane"`
	Preflight         *preflight.Report `json:"preflight,omitempty"`
	PostedToMailbox   bool              `json:"posted_to_mailbox,omitempty"`
	BaseSHA           string            `json:"base_sha,omitempty"`
	GatePassed        bool              `json:"gate_passed"`
	GateSummary       string            `json:"gate_summary,omitempty"`
	ExportedPatchPath string            `json:"exported_patch_path,omitempty"`
	ExportedMetaPath  string            `json:"exported_meta_path,omitempty"`
	StagedPromotion   string            `json:"staged_promotion,omitempty"`
	Error             string            `json:"error,omitempty"`
}

// RunSummary summarizes one `mainline run` invocation.
type RunSummary struct {
	SessionID      string           `json:"session_id"`
	Repo           string           `json:"repo"`
	RunDir         string           `json:"run_dir,omitempty"`
	MailboxDir     string           `json:"mailbox_dir,omitempty"`
	OutDir         string           `json:"out_dir,omitempty"`
	JournalPath    string           `json:"journal_path,omitempty"`
	TrajectoryPath string           `json:"trajectory_path,omitempty"`
	Lanes          []preflight.Lane `json:"lanes"`
	StartedAt      string           `json:"started_at"`
	FinishedAt     string           `json:"finished_at"`
	Total          int              `json:"total"`
	Exported       int              `json:"exported"`
	Posted         int              `json:"posted"`
	Failed         int              `json:"failed"`
	Outcomes       []TaskOutcome    `json:"outcomes"`
}

// Run executes the mainline pipeline:
//  1. Validates pilot repo scope (`cine-tools`) and discovers candidate tasks.
//  2. Runs SpannerCG pre-flight and plans file-disjoint lanes.
//  3. Either posts tasks to a remote mailbox (`MailboxDir != ""`) or dispatches
//     lanes through an in-process star-topology [broker.Broker] backed by ATIF
//     v2.0 and SQLite message logs.
//  4. Gates every patch on `scripts/ci.sh` + AST audit + optional fail-first
//     LLM judge, exports `.patch` + `.meta.json` (no auto-merge), and stages
//     any candidate lesson under `pending_promotions/` awaiting human merge.
func Run(ctx context.Context, opts Options) (RunSummary, error) {
	if err := ValidateRepo(opts.Repo); err != nil {
		return RunSummary{}, err
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	started := nowFn().UTC()
	if strings.TrimSpace(opts.ReposRoot) == "" {
		return RunSummary{}, fmt.Errorf("%w: repos_root is required", ErrInvalid)
	}
	reg, err := ledgerdoc.NewRegistry(opts.ReposRoot, nil)
	if err != nil {
		return RunSummary{}, err
	}

	defaultDomain := strings.TrimSpace(opts.Domain)
	if defaultDomain == "" {
		defaultDomain = opts.Repo
	}
	var tasks []TaskSpec
	if len(opts.Tasks) > 0 {
		seenIDs := make(map[string]bool, len(opts.Tasks))
		tasks = make([]TaskSpec, 0, len(opts.Tasks))
		for _, rawTask := range opts.Tasks {
			norm, vErr := validateAndNormalizeTask(opts.Repo, defaultDomain, seenIDs, rawTask)
			if vErr != nil {
				return RunSummary{}, vErr
			}
			tasks = append(tasks, norm)
		}
	} else {
		tasks, err = DiscoverTasks(reg, DiscoverOptions{
			Repo:       opts.Repo,
			Domain:     opts.Domain,
			TaskFilter: opts.TaskFilter,
			MaxTasks:   opts.MaxTasks,
			IssuesFile: opts.IssuesFile,
		})
		if err != nil {
			return RunSummary{}, err
		}
	}
	if len(tasks) == 0 {
		return RunSummary{}, ErrNoTasks
	}

	// 1. Pre-flight blast radius & lane planning.
	reports := make([]preflight.Report, len(tasks))
	byID := make(map[string]int, len(tasks))
	for i := range tasks {
		byID[tasks[i].ID] = i
		var rep preflight.Report
		if len(tasks[i].Seeds) > 0 {
			rep, err = preflight.Analyze(ctx, opts.Graph, preflight.Task{
				ID:    tasks[i].ID,
				Repo:  opts.Repo,
				Seeds: tasks[i].Seeds,
			}, opts.PreflightDepth)
			if err != nil {
				return RunSummary{}, err
			}
		} else {
			rep = preflight.Report{
				TaskID:   tasks[i].ID,
				Size:     "unknown",
				Degraded: true,
				Warning:  "no seed symbols extracted",
			}
		}
		if rep.CrossRepo && !opts.AllowCrossRepo {
			return RunSummary{}, fmt.Errorf("%w: task %s touches %v", ErrCrossRepo, tasks[i].ID, rep.Repos)
		}
		tasks[i].Preflight = &rep
		tasks[i].Prompt = appendPreflightPrompt(tasks[i].Prompt, rep)
		reports[i] = rep
	}
	lanes := preflight.Plan(reports)
	sessID := fmt.Sprintf("ml-%s", started.Format("20060102-150405"))
	sum := RunSummary{
		SessionID: sessionSlug(sessID),
		Repo:      opts.Repo,
		Lanes:     lanes,
		StartedAt: started.Format(time.RFC3339),
		Total:     len(tasks),
		Outcomes:  make([]TaskOutcome, len(tasks)),
	}

	// 2a. Remote mailbox posting mode.
	if strings.TrimSpace(opts.MailboxDir) != "" {
		mb, mErr := mailbox.Open(opts.MailboxDir, nowFn)
		if mErr != nil {
			return sum, mErr
		}
		sum.MailboxDir = mb.Root()
		for li, lane := range lanes {
			for _, tid := range lane.Tasks {
				idx := byID[tid]
				tk := tasks[idx]
				out := TaskOutcome{
					TaskID:    tk.ID,
					BacklogID: tk.BacklogID,
					Branch:    tk.Branch,
					Title:     tk.Title,
					Lane:      li + 1,
					Preflight: tk.Preflight,
				}
				brief := tk.Prompt
				if len(brief) > mailbox.MaxBriefBytes {
					brief = brief[:mailbox.MaxBriefBytes]
				}
				pErr := mb.Post(mailbox.Task{
					TaskID:       Slug(tk.ID),
					Repo:         opts.Repo,
					Branch:       tk.Branch,
					Title:        tk.Title,
					Brief:        brief,
					LeaseSeconds: opts.LeaseSeconds,
					Preflight:    tk.Preflight,
				})
				if pErr != nil {
					out.Error = pErr.Error()
					sum.Failed++
				} else {
					out.PostedToMailbox = true
					sum.Posted++
				}
				sum.Outcomes[idx] = out
			}
		}
		sum.FinishedAt = nowFn().UTC().Format(time.RFC3339)
		return sum, nil
	}

	// 2b. Local broker + worker + gate execution mode.
	if strings.TrimSpace(opts.RunDir) == "" || strings.TrimSpace(opts.OutDir) == "" {
		return sum, fmt.Errorf("%w: run_dir and out_dir are required", ErrInvalid)
	}
	absRunDir, err := filepath.Abs(opts.RunDir)
	if err != nil {
		return sum, err
	}
	absOutDir, err := filepath.Abs(opts.OutDir)
	if err != nil {
		return sum, err
	}
	if err := os.MkdirAll(filepath.Join(absRunDir, "pending_promotions"), 0o700); err != nil {
		return sum, fmt.Errorf("mainline: create run_dir: %w", err)
	}
	if err := os.MkdirAll(absOutDir, 0o755); err != nil {
		return sum, fmt.Errorf("mainline: create out_dir: %w", err)
	}
	sum.RunDir = absRunDir
	sum.OutDir = absOutDir

	repoDir, err := reg.RepoDir(opts.Repo)
	if err != nil {
		return sum, err
	}
	workerFn := opts.Worker
	if workerFn == nil {
		workerFn, err = defaultWorker(repoDir, absRunDir, opts)
		if err != nil {
			return sum, err
		}
	}
	gateFn := opts.Gate
	if gateFn == nil {
		gateFn = defaultGate(opts)
	}

	journalPath := filepath.Join(absRunDir, "session.atif-e.jsonl")
	j, err := atif.OpenJournal(journalPath, atif.JournalOptions{
		CreateTime: started.Format(time.RFC3339),
		Sync:       true,
	})
	if err != nil {
		return sum, err
	}
	defer func() { _ = j.Close() }()
	sum.JournalPath = journalPath

	logs := broker.MultiLog{&broker.ATIFLog{Journal: j}}
	if opts.Store != nil {
		logs = append(logs, broker.StoreLog{Store: opts.Store})
	}
	brk, err := broker.New(broker.Config{
		SessionID: sum.SessionID,
		Log:       logs,
		QueueSize: max(broker.DefaultQueueSize, len(tasks)*8),
		Now:       nowFn,
	})
	if err != nil {
		return sum, err
	}
	orchInbox, err := brk.Register("orch", broker.RoleOrchestrator)
	if err != nil {
		return sum, err
	}
	judgeInbox, err := brk.Register("judge", broker.RoleJudge)
	if err != nil {
		return sum, err
	}
	laneInboxes := make([]<-chan broker.Envelope, len(lanes))
	laneNames := make([]string, len(lanes))
	for li := range lanes {
		name := fmt.Sprintf("lane-%d", li+1)
		in, rErr := brk.Register(name, broker.RoleWorker)
		if rErr != nil {
			return sum, rErr
		}
		laneNames[li] = name
		laneInboxes[li] = in
	}

	bctx, bCancel := context.WithCancel(ctx)
	brokerDone := make(chan error, 1)
	go func() { brokerDone <- brk.Run(bctx) }()

	// Drain orchInbox continuously so bounded queues never saturate across large batches.
	var drainWG sync.WaitGroup
	drainWG.Go(func() {
		for range orchInbox {
		}
	})

	// Single judge consumer processes patch envelopes forwarded by orch (keyed by
	// unique task ID in env.Ref so a failed broker send can never desynchronise jobs)
	// and replies with KindVerdict.
	var judgeMu sync.Mutex
	pendingJudge := make(map[string]judgeJob, len(tasks))
	putJudgeJob := func(id string, job judgeJob) {
		judgeMu.Lock()
		pendingJudge[id] = job
		judgeMu.Unlock()
	}
	takeJudgeJob := func(id string) (judgeJob, bool) {
		judgeMu.Lock()
		job, ok := pendingJudge[id]
		if ok {
			delete(pendingJudge, id)
		}
		judgeMu.Unlock()
		return job, ok
	}
	drainWG.Go(func() {
		for env := range judgeInbox {
			job, ok := takeJudgeJob(env.Ref)
			if !ok {
				continue
			}
			gr, gErr := gateFn(bctx, job.task, job.out)
			if gErr != nil {
				gr = GateResult{Passed: false, Summary: gErr.Error()}
			}
			vBody, _ := json.Marshal(map[string]any{
				"task_id": job.task.ID,
				"passed":  gr.Passed,
			})
			_ = brk.Send(bctx, broker.Envelope{
				From: "judge",
				To:   "orch",
				Kind: broker.KindVerdict,
				Ref:  job.task.ID,
				Body: vBody,
			})
			job.reply <- gr
		}
		// Unblock any straggling caller if broker shut down while a job was pending.
		judgeMu.Lock()
		for id, job := range pendingJudge {
			delete(pendingJudge, id)
			job.reply <- GateResult{Passed: false, Summary: "broker closed"}
		}
		judgeMu.Unlock()
	})

	maxWorkers := opts.Workers
	if maxWorkers <= 0 {
		maxWorkers = min(2, len(lanes))
	}
	sem := syncx.NewWeighted(int64(max(1, maxWorkers)))

	var lanesWG sync.WaitGroup
	for li, lane := range lanes {
		lanesWG.Go(func() {
			if sErr := sem.Acquire(bctx, 1); sErr != nil {
				for _, tid := range lane.Tasks {
					idx := byID[tid]
					sum.Outcomes[idx] = TaskOutcome{
						TaskID:    tasks[idx].ID,
						BacklogID: tasks[idx].BacklogID,
						Branch:    tasks[idx].Branch,
						Title:     tasks[idx].Title,
						Lane:      li + 1,
						Preflight: tasks[idx].Preflight,
						Error:     sErr.Error(),
					}
				}
				return
			}
			defer sem.Release(1)

			workerName := laneNames[li]
			workerIn := laneInboxes[li]
			for _, tid := range lane.Tasks {
				idx := byID[tid]
				tk := tasks[idx]
				sum.Outcomes[idx] = executeOneMainlineTask(
					bctx, brk, workerName, workerIn, putJudgeJob, takeJudgeJob,
					tk, li+1, absRunDir, absOutDir, nowFn, workerFn,
				)
			}
		})
	}
	lanesWG.Wait()
	bCancel()
	bErr := <-brokerDone
	drainWG.Wait()
	_ = j.Close()
	if bErr != nil {
		return sum, bErr
	}

	for _, o := range sum.Outcomes {
		if o.Error == "" && o.ExportedPatchPath != "" {
			sum.Exported++
		} else {
			sum.Failed++
		}
	}

	// Consolidate the ATIF events journal into trajectories.atif.jsonl.
	if doc, rErr := atif.ReadDocumentFile(journalPath); rErr == nil {
		if meta, recs, cErr := atif.Consolidate(doc, atif.ConsolidateOptions{
			CreateTime: nowFn().UTC().Format(time.RFC3339),
		}); cErr == nil {
			var buf bytes.Buffer
			if atif.WriteDocument(&buf, meta, recs) == nil {
				tPath := filepath.Join(absRunDir, "trajectories.atif.jsonl")
				if fsx.AtomicWrite(tPath, buf.Bytes(), 0o600) == nil {
					sum.TrajectoryPath = tPath
				}
			}
		}
	}

	sum.FinishedAt = nowFn().UTC().Format(time.RFC3339)
	if raw, mErr := json.MarshalIndent(sum, "", "  "); mErr == nil {
		_ = fsx.AtomicWrite(filepath.Join(absRunDir, "mainline_summary.json"), append(raw, '\n'), 0o600)
	}
	return sum, nil
}

func executeOneMainlineTask(
	ctx context.Context,
	brk *broker.Broker,
	workerName string,
	workerIn <-chan broker.Envelope,
	putJudgeJob func(string, judgeJob),
	takeJudgeJob func(string) (judgeJob, bool),
	tk TaskSpec,
	laneNum int,
	absRunDir, absOutDir string,
	nowFn func() time.Time,
	workerFn WorkerFunc,
) TaskOutcome {
	out := TaskOutcome{
		TaskID:    tk.ID,
		BacklogID: tk.BacklogID,
		Branch:    tk.Branch,
		Title:     tk.Title,
		Lane:      laneNum,
		Preflight: tk.Preflight,
	}
	tBody, _ := json.Marshal(map[string]string{
		"task_id": tk.ID,
		"repo":    tk.Repo,
		"branch":  tk.Branch,
	})
	if err := brk.Send(ctx, broker.Envelope{
		From: "orch",
		To:   workerName,
		Kind: broker.KindTask,
		Ref:  tk.ID,
		Body: tBody,
	}); err != nil {
		out.Error = fmt.Sprintf("dispatch task: %v", err)
		return out
	}
	select {
	case <-workerIn:
	case <-ctx.Done():
		out.Error = ctx.Err().Error()
		return out
	}

	hbStart, _ := json.Marshal(map[string]string{"task_id": tk.ID, "state": "running"})
	_ = brk.Send(ctx, broker.Envelope{
		From: workerName,
		To:   "orch",
		Kind: broker.KindHeartbeat,
		Ref:  tk.ID,
		Body: hbStart,
	})

	taskWorkDir := filepath.Join(absRunDir, "tasks", tk.ID)
	if err := os.MkdirAll(taskWorkDir, 0o700); err != nil {
		out.Error = err.Error()
		return out
	}
	wOut, wErr := workerFn(ctx, tk, taskWorkDir)
	out.BaseSHA = wOut.BaseSHA
	if wErr != nil {
		out.Error = wErr.Error()
		return out
	}
	if !wOut.HasChanges || strings.TrimSpace(wOut.FormatPatchPath) == "" {
		out.Error = "worker produced no committed changes"
		return out
	}
	patchBytes, rErr := readCapped(wOut.FormatPatchPath, maxPatchFileBytes)
	if rErr != nil {
		out.Error = fmt.Sprintf("read format.patch: %v", rErr)
		return out
	}
	patchSHA := sha256Hex(patchBytes)
	pBody, _ := json.Marshal(map[string]string{"task_id": tk.ID, "patch_sha256": patchSHA[:16]})
	if err := brk.Send(ctx, broker.Envelope{
		From: workerName,
		To:   "orch",
		Kind: broker.KindPatch,
		Ref:  tk.ID,
		Body: pBody,
	}); err != nil {
		out.Error = fmt.Sprintf("report patch: %v", err)
		return out
	}

	// Forward patch reference to judge and await verdict.
	reply := make(chan GateResult, 1)
	putJudgeJob(tk.ID, judgeJob{task: tk, out: wOut, reply: reply})
	if err := brk.Send(ctx, broker.Envelope{
		From: "orch",
		To:   "judge",
		Kind: broker.KindPatch,
		Ref:  tk.ID,
		Body: pBody,
	}); err != nil {
		_, _ = takeJudgeJob(tk.ID)
		out.Error = fmt.Sprintf("route to judge: %v", err)
		return out
	}
	var gr GateResult
	select {
	case gr = <-reply:
	case <-ctx.Done():
		out.Error = ctx.Err().Error()
		return out
	}
	out.GatePassed = gr.Passed
	out.GateSummary = gr.Summary
	if !gr.Passed {
		out.Error = "gate failed"
		if gr.Summary != "" {
			out.Error = "gate failed: " + gr.Summary
		}
		return out
	}

	// Validate candidate lesson/harness taint BEFORE exporting patch or staging promotion.
	if err := assertPromotionUntainted(ctx, wOut.Experience, wOut.HarnessTree, wOut.AdoptedLabel, wOut.AdoptedWhy); err != nil {
		out.Error = fmt.Sprintf("stage promotion: %v", err)
		return out
	}

	// Normalize auto-harvested `Subject: [PATCH] harness2: rollout changes` mail headers
	// to the task's conventional title before exporting so `git am` records clean commits.
	exportSourcePath := wOut.FormatPatchPath
	if normBytes, changed := normalizeFormatPatchSubject(patchBytes, tk.Title); changed {
		normPath := filepath.Join(taskWorkDir, "normalized.format.patch")
		if fsx.AtomicWrite(normPath, normBytes, 0o600) == nil {
			exportSourcePath = normPath
			patchBytes = normBytes
			patchSHA = sha256Hex(patchBytes)
		}
	}

	// Export gem-apply-compatible .patch + .meta.json (never auto-merged).
	expPatch, expMeta, expErr := godev.ExportGemPatch(godev.GemExportOptions{
		OutDir:          absOutDir,
		RepoName:        tk.Repo,
		Branch:          tk.Branch,
		BaseSHA:         wOut.BaseSHA,
		FormatPatchPath: exportSourcePath,
		PRTitle:         tk.Title,
		CIPassed:        true,
		Timestamp:       nowFn().UTC(),
	})
	if expErr != nil {
		out.Error = fmt.Sprintf("export patch: %v", expErr)
		return out
	}
	out.ExportedPatchPath = expPatch
	out.ExportedMetaPath = expMeta

	// Stage pending promotion (never mutating live library or SQLite lessons before human merge).
	if stagedPath, sErr := stagePendingPromotion(ctx, absRunDir, tk, wOut, patchBytes, patchSHA, expPatch, nowFn().UTC()); sErr != nil {
		out.Error = fmt.Sprintf("stage promotion: %v", sErr)
		return out
	} else if stagedPath != "" {
		out.StagedPromotion = stagedPath
	}
	return out
}

func sessionSlug(s string) string {
	out := Slug(s)
	if !taskIDRe.MatchString(out) {
		return "ml-session"
	}
	return out
}

var genericPatchSubjectRe = regexp.MustCompile(`(?m)^Subject: \[PATCH(?: \d+/\d+)?\] harness2: rollout changes$`)

func normalizeFormatPatchSubject(patchBytes []byte, title string) ([]byte, bool) {
	cleanTitle := strings.Join(strings.Fields(title), " ")
	if cleanTitle == "" {
		return patchBytes, false
	}
	text := strings.ReplaceAll(string(patchBytes), "\r\n", "\n")
	if !genericPatchSubjectRe.MatchString(text) {
		return patchBytes, false
	}
	replaced := genericPatchSubjectRe.ReplaceAllLiteralString(text, "Subject: [PATCH] "+cleanTitle)
	return []byte(replaced), replaced != string(patchBytes)
}

func appendPreflightPrompt(prompt string, rep preflight.Report) string {
	if rep.Degraded || len(rep.Files) == 0 {
		return prompt
	}
	var b strings.Builder
	b.WriteString(strings.TrimSpace(prompt))
	fmt.Fprintf(&b, "\n\n## Pre-flight Blast Radius (`%s`, %d files)\n\n", rep.Size, len(rep.Files)+rep.TruncatedFiles)
	limit := min(len(rep.Files), 16)
	for _, f := range rep.Files[:limit] {
		fmt.Fprintf(&b, "- `%s`\n", f)
	}
	if extra := len(rep.Files) + rep.TruncatedFiles - limit; extra > 0 {
		fmt.Fprintf(&b, "- … %d more\n", extra)
	}
	return b.String()
}

func defaultWorker(repoDir, absRunDir string, opts Options) (WorkerFunc, error) {
	if opts.AgySubstrate == nil {
		return nil, fmt.Errorf("%w: agy substrate is required when Worker hook is nil", ErrInvalid)
	}
	if strings.TrimSpace(opts.BaseHarness) == "" {
		return nil, fmt.Errorf("%w: base_harness is required", ErrInvalid)
	}
	stagedLib := filepath.Join(absRunDir, "staged_library")
	if strings.TrimSpace(opts.LibraryRoot) != "" {
		if st, err := os.Stat(opts.LibraryRoot); err == nil && st.IsDir() {
			skipLocks := func(rel string) bool { return filepath.Base(rel) == ".lock" }
			if cErr := fsx.CopyTree(opts.LibraryRoot, stagedLib, skipLocks); cErr != nil {
				return nil, fmt.Errorf("mainline: seed staged library from %s: %w", opts.LibraryRoot, cErr)
			}
		}
	}
	mode := strings.TrimSpace(opts.Mode)
	if mode == "" {
		mode = "fast"
	}
	recMode := strings.TrimSpace(opts.RecursionMode)
	if recMode == "" {
		recMode = "agg"
	}
	return func(ctx context.Context, task TaskSpec, taskWorkDir string) (WorkerOutput, error) {
		iss := godev.WorkIssue{
			ID:           task.ID,
			Domain:       task.Domain,
			Repo:         repoDir,
			RepoName:     task.Repo,
			WorkspaceTar: opts.WorkspaceTar,
			Prompt:       task.Prompt,
			TimeoutSec:   task.TimeoutSec,
			RunVerify:    false, // verification runs through the broker's judge gate
		}
		results, err := godev.RunWorkBatch(ctx, []godev.WorkIssue{iss}, godev.WorkOptions{
			Mode:            mode,
			K:               max(1, opts.K),
			RecursionMode:   recMode,
			Workers:         1,
			RunsRoot:        taskWorkDir,
			LibraryRoot:     stagedLib,
			BaseHarness:     opts.BaseHarness,
			WorkspaceTar:    opts.WorkspaceTar,
			AgySubstrate:    opts.AgySubstrate,
			Proposer:        opts.Proposer,
			Selector:        opts.Selector,
			GoProxyOff:      opts.GoProxyOff,
			RequireVerified: false,
			UseJSONSchema:   opts.UseJSONSchema,
		})
		if err != nil {
			return WorkerOutput{}, err
		}
		if len(results) == 0 {
			return WorkerOutput{}, errors.New("mainline: empty work batch result")
		}
		wr := results[0]
		if wr.Error != "" && wr.FormatPatchPath == "" {
			return WorkerOutput{BaseSHA: wr.BaseSHA, RunDir: wr.RunDir}, errors.New(wr.Error)
		}
		out := WorkerOutput{
			RunDir:          wr.RunDir,
			BaseSHA:         wr.BaseSHA,
			BundlePath:      filepath.Join(taskWorkDir, library.Slug(task.ID), "base.bundle"),
			PatchPath:       wr.PatchPath,
			FormatPatchPath: wr.FormatPatchPath,
			HasChanges:      wr.HasChanges,
		}
		// Harvest any refine-staged experience/tree from stagedLib (<stagedLib>/<domain>,
		// matching godev.RunWorkBatch's shared-library/<domain> layout; never from live LibraryRoot),
		// enriching any stripped `## What each edit did` block from the task's lib_snapshot/<recMode>.
		snapLibRoot := filepath.Join(taskWorkDir, library.Slug(task.ID), "lib_snapshot", recMode)
		harvestStagedLibraryEntry(stagedLib, snapLibRoot, task.Domain, task.ID, &out)
		return out, nil
	}, nil
}

func harvestStagedLibraryEntry(stagedLib, snapLibRoot, domain, taskID string, out *WorkerOutput) {
	readFromRoot := func(root string) {
		if strings.TrimSpace(root) == "" {
			return
		}
		lib := library.New(root, domain, tree.AgySurface())
		if len(out.HarnessTree) == 0 {
			if tr, tErr := lib.TreeOf(taskID); tErr == nil && len(tr) > 0 {
				out.HarnessTree = tr
			}
		}
		expBytes, eErr := os.ReadFile(filepath.Join(lib.EntryDir(taskID), "EXPERIENCE.md"))
		if eErr != nil {
			return
		}
		md := string(expBytes)
		parsed := eval.ParseExperienceMD(md)
		if out.AdoptedLabel == "" {
			out.AdoptedLabel = parsed.AdoptedLabel
		}
		if out.AdoptedWhy == "" {
			out.AdoptedWhy = parsed.Why
		}
		edits := extractEditsSection(md)
		if out.Experience == nil {
			exp := &library.Experience{
				Cue:        parsed.Cue,
				Lesson:     parsed.Lesson,
				Evidence:   parsed.Evidence,
				Confidence: parsed.Confidence,
				Edits:      edits,
			}
			if library.HasExperience(exp) {
				out.Experience = exp
			}
		} else if out.Experience.Edits == "" && edits != "" {
			out.Experience.Edits = edits
		}
	}
	readFromRoot(stagedLib)
	readFromRoot(snapLibRoot)
}

func extractEditsSection(md string) string {
	var lines []string
	inEdits := false
	for ln := range strings.SplitSeq(strings.ReplaceAll(md, "\r\n", "\n"), "\n") {
		trim := strings.TrimSpace(ln)
		if strings.HasPrefix(trim, "## ") {
			heading := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(trim, "## ")))
			inEdits = strings.Contains(heading, "what each edit")
			continue
		}
		if inEdits {
			lines = append(lines, ln)
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func defaultGate(opts Options) GateFunc {
	staticMode := strings.TrimSpace(opts.StaticAuditMode)
	if staticMode == "" {
		staticMode = godev.StaticAuditModeBlocking
	}
	return func(ctx context.Context, task TaskSpec, out WorkerOutput) (GateResult, error) {
		patchPath := out.PatchPath
		if patchPath == "" {
			patchPath = out.FormatPatchPath
		}
		patchBytes, err := readCapped(patchPath, maxPatchFileBytes)
		if err != nil {
			return GateResult{}, err
		}
		raceTrue := true
		auditTrue := true
		rt := godev.ResolvedTask{
			TaskSpec: godev.TaskSpec{
				ID:     task.ID,
				Domain: task.Domain,
				Bundle: out.BundlePath,
				Prompt: task.Prompt,
				Verify: godev.VerifySpec{
					Race:            &raceTrue,
					RunVet:          true,
					RunCIScript:     true,
					StaticAudit:     &auditTrue,
					StaticAuditMode: staticMode,
				},
			},
			AbsBundle:       out.BundlePath,
			ResolvedText:    task.Prompt,
			RaceEnabled:     true,
			CollectCoverage: true,
			StaticAudit:     true,
			StaticAuditMode: staticMode,
			TestPackages:    []string{"./..."},
			VerifyTimeout:   600,
		}
		score, err := godev.VerifyPatch(ctx, rt, patchBytes, opts.GoProxyOff)
		if err != nil {
			return GateResult{}, err
		}
		effLLMGate := godev.LLMJudgeGateFailFirstBlocking
		if opts.LLMJudge != nil && opts.LLMJudge.Channel != nil {
			if strings.TrimSpace(opts.LLMJudge.Gate) != "" {
				effLLMGate = opts.LLMJudge.Gate
			}
			var staticRep *godev.StaticAuditReport
			if sr, ok := score["static_audit"].(godev.StaticAuditReport); ok {
				staticRep = &sr
			}
			jOpts := *opts.LLMJudge
			jOpts.GoProxyOff = opts.GoProxyOff
			if jOpts.Impact == nil && opts.Graph != nil {
				g := opts.Graph
				jOpts.Impact = func(ictx context.Context, p []byte) string {
					return preflight.JudgeContext(ictx, g, p)
				}
			}
			if godev.IsVerifyGatePassing(score, staticMode, godev.LLMJudgeGateAdvisory) {
				rep, jErr := godev.JudgePatchWithLLM(ctx, rt, patchBytes, staticRep, jOpts)
				if jErr != nil && rep.Error == "" {
					rep.Error = jErr.Error()
					rep.Verdict = "error"
				}
				godev.AttachLLMJudgeToScore(score, rep, effLLMGate)
			}
		}
		passed := godev.IsVerifyGatePassing(score, staticMode, effLLMGate)
		summary := "ci+ast+judge green"
		if !passed {
			summary = "verification gate rejected candidate patch"
		}
		return GateResult{Passed: passed, Score: score, Summary: summary}, nil
	}
}

func readCapped(path string, limit int64) ([]byte, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s is not a regular file", ErrInvalid, path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w: %s exceeds %d bytes", ErrInvalid, path, limit)
	}
	return data, nil
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ComputePatchID computes `git patch-id --stable` for patchBytes so [Reconcile]
// can match the patch after `git am` or rebase even when commit SHAs change.
func ComputePatchID(ctx context.Context, patchBytes []byte) (string, error) {
	res, err := procx.Run(ctx, procx.Spec{
		Bin:            "git",
		Args:           []string{"patch-id", "--stable"},
		Stdin:          bytes.NewReader(patchBytes),
		Timeout:        15 * time.Second,
		MaxStdoutBytes: 64 << 10,
	})
	if err != nil {
		return "", fmt.Errorf("mainline: git patch-id: %w", err)
	}
	if res.ExitCode != 0 {
		return "", fmt.Errorf("mainline: git patch-id exit %d: %s", res.ExitCode, strings.TrimSpace(res.Stderr))
	}
	fields := strings.Fields(res.Stdout)
	if len(fields) == 0 {
		return "", nil
	}
	return fields[0], nil
}
