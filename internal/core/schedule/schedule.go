// Package schedule implements run namespacing (`Namespace`), deterministic
// seeded task-stream ordering (`StreamOrder`, `TaskStream`), crash-safe
// `summary.json` resumption and `flock` merging, and task/domain/sweep drivers
// (`RunTask`, `RunDomain`, `RunSweep`) with strict per-mode causal `Library`
// isolation.
package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/bench"
	"github.com/bdkaizer/cine-harness2go/internal/config"
	"github.com/bdkaizer/cine-harness2go/internal/core/library"
	"github.com/bdkaizer/cine-harness2go/internal/core/proposer"
	"github.com/bdkaizer/cine-harness2go/internal/core/recursion"
	"github.com/bdkaizer/cine-harness2go/internal/core/runmark"
	"github.com/bdkaizer/cine-harness2go/internal/core/selection"
	"github.com/bdkaizer/cine-harness2go/internal/core/spec"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
	"github.com/bdkaizer/cine-harness2go/internal/detrand"
	"github.com/bdkaizer/cine-harness2go/internal/fsx"
	"github.com/bdkaizer/cine-harness2go/internal/quota"
	"github.com/bdkaizer/cine-harness2go/internal/syncx"
)

// Modes lists the two canonical on-disk recursion mode tokens.
var Modes = []string{"agg", "seq"}

var (
	rxTagShape    = regexp.MustCompile(`^[A-Za-z0-9_.][A-Za-z0-9_.\-]*$`)
	rxSeedLikeTag = regexp.MustCompile(`^s\d+(-|$)`)
)

// ModeToken normalizes `"parallel"|"agg"` -> `"agg"` and `"sequential"|"seq"` -> `"seq"`.
func ModeToken(name string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "agg", "parallel":
		return "agg", nil
	case "seq", "sequential":
		return "seq", nil
	default:
		return "", fmt.Errorf("schedule: unknown mode %q; expected parallel | sequential | agg | seq", name)
	}
}

// ValidateTag enforces safe path-segment characters on tag and forbids seed-shaped
// `s<digits>` prefixes so seeded and tagged namespaces can never collide.
func ValidateTag(tag string) error {
	if tag == "" {
		return nil
	}
	if !rxTagShape.MatchString(tag) {
		return fmt.Errorf("schedule: tag %q must match [A-Za-z0-9_.-] with no leading '-' and no '/'", tag)
	}
	if rxSeedLikeTag.MatchString(tag) {
		return fmt.Errorf("schedule: tag %q spells a seed segment; pass --seed instead", tag)
	}
	return nil
}

// Namespace identifies one `(benchmark, substrate, mode, k, seed, tag)` run tree.
type Namespace struct {
	Benchmark string
	Substrate string
	Mode      string
	K         int
	Seed      *int
	Tag       string
}

// NS formats `<benchmark>-<substrate>-<mode><k>[-s<seed>][-<tag>]`.
func NS(benchmark, substrate, mode string, k int, seed *int, tag string) (string, error) {
	if mode != "agg" && mode != "seq" {
		return "", fmt.Errorf("schedule: unknown mode %q; expected \"agg\" or \"seq\"", mode)
	}
	if strings.TrimSpace(substrate) == "" {
		return "", errors.New("schedule: namespace requires a non-empty substrate name")
	}
	if err := ValidateTag(tag); err != nil {
		return "", err
	}
	out := fmt.Sprintf("%s-%s-%s%d", benchmark, substrate, mode, k)
	if seed != nil {
		out += fmt.Sprintf("-s%d", *seed)
	}
	if tag != "" {
		out += "-" + tag
	}
	return out, nil
}

// String formats n via NS, panicking only if n holds invalid mode/substrate/tag.
func (n Namespace) String() string {
	s, err := NS(n.Benchmark, n.Substrate, n.Mode, n.K, n.Seed, n.Tag)
	if err != nil {
		return fmt.Sprintf("%s-%s-%s%d", n.Benchmark, n.Substrate, n.Mode, n.K)
	}
	return s
}

// RunID returns `<namespace>/<taskID>/<label>`.
func (n Namespace) RunID(taskID, label string) string {
	return fmt.Sprintf("%s/%s/%s", n.String(), taskID, label)
}

// TaskDir returns `<root>/<namespace>/<Slug(taskID)>`.
func (n Namespace) TaskDir(root, taskID string) string {
	return filepath.Join(root, n.String(), strings.ReplaceAll(taskID, "/", "__"))
}

// NamespaceGlob returns the bare and suffixed glob patterns matching seeded,
// tagged, and bare namespaces.
func NamespaceGlob(benchmark, substrate string, k int, mode string) (bare, suffixed string) {
	if mode == "" {
		mode = "*"
	}
	base := fmt.Sprintf("%s-%s-%s%d", benchmark, substrate, mode, k)
	return base, base + "-*"
}

// DomainTask pairs a domain name with a task ID in stream order.
type DomainTask struct {
	Domain string
	TaskID string
}

// StreamOrder builds the deterministic continual-learning `(domain, taskID)` stream.
// When `seed == nil`, domains follow `referenceDomainOrder` and tasks are sorted;
// when `seed != nil`, domains shuffle under `<seed>:__domains__` and each domain's
// sorted tasks shuffle independently under `<seed>:<domain>` via `detrand`.
func StreamOrder(
	tasksByDomain map[string][]string,
	seed *int,
	referenceDomainOrder []string,
) ([]DomainTask, error) {
	domains := make([]string, 0, len(tasksByDomain))
	for d := range tasksByDomain {
		domains = append(domains, d)
	}
	slices.Sort(domains)

	var orderedDomains []string
	if seed == nil {
		refSet := make(map[string]struct{}, len(referenceDomainOrder))
		for _, d := range referenceDomainOrder {
			refSet[d] = struct{}{}
		}
		var missing []string
		for _, d := range domains {
			if _, ok := refSet[d]; !ok {
				missing = append(missing, d)
			}
		}
		if len(missing) > 0 {
			return nil, fmt.Errorf("schedule: reference_domain_order does not cover domain(s) %v", missing)
		}
		for _, d := range referenceDomainOrder {
			if _, present := tasksByDomain[d]; present {
				orderedDomains = append(orderedDomains, d)
			}
		}
	} else {
		orderedDomains = slices.Clone(domains)
		detrand.Shuffle(orderedDomains, fmt.Sprintf("%d:__domains__", *seed))
	}

	var out []DomainTask
	for _, d := range orderedDomains {
		tasks := slices.Clone(tasksByDomain[d])
		slices.Sort(tasks)
		if seed != nil {
			detrand.Shuffle(tasks, fmt.Sprintf("%d:%s", *seed, d))
		}
		for _, t := range tasks {
			out = append(out, DomainTask{Domain: d, TaskID: t})
		}
	}
	return out, nil
}

// StreamOptions configures domain/task filtering in `TaskStream`.
type StreamOptions struct {
	Split       string
	Seed        *int
	OnlyDomains []string
	OnlyTasks   []string
	MaxTasks    int // <= 0 means unlimited
}

// OrderedStream holds the domain execution order and per-domain ordered task lists.
type OrderedStream struct {
	DomainOrder []string
	ByDomain    map[string][]string
}

// TaskStream resolves the ordered task stream per domain after applying
// `OnlyDomains`, `OnlyTasks`, and `MaxTasks` filters.
func TaskStream(adapter bench.BenchmarkAdapter, opts StreamOptions) (OrderedStream, error) {
	split := opts.Split
	if split == "" {
		split = "all"
	}
	allTasks, err := adapter.Tasks(split)
	if err != nil {
		return OrderedStream{}, err
	}
	byDomain := make(map[string][]string)
	for _, t := range allTasks {
		d := adapter.DomainOf(t)
		if tep, ok := adapter.(bench.TransportErrorProvider); ok {
			if tErr := tep.TransportErr(); tErr != nil {
				return OrderedStream{}, tErr
			}
		}
		byDomain[d] = append(byDomain[d], t)
	}

	if len(opts.OnlyDomains) > 0 {
		keep := make(map[string]struct{}, len(opts.OnlyDomains))
		var missing []string
		for _, d := range opts.OnlyDomains {
			keep[d] = struct{}{}
			if _, ok := byDomain[d]; !ok {
				missing = append(missing, d)
			}
		}
		if len(missing) > 0 {
			slices.Sort(missing)
			return OrderedStream{}, fmt.Errorf("schedule: only_domains names unknown domain(s) %v", missing)
		}
		filtered := make(map[string][]string, len(keep))
		for d, v := range byDomain {
			if _, ok := keep[d]; ok {
				filtered[d] = v
			}
		}
		byDomain = filtered
	}

	var wantedTasks map[string]struct{}
	if len(opts.OnlyTasks) > 0 {
		haveTasks := make(map[string]struct{})
		for _, v := range byDomain {
			for _, t := range v {
				haveTasks[t] = struct{}{}
			}
		}
		wantedTasks = make(map[string]struct{}, len(opts.OnlyTasks))
		var missingT []string
		for _, t := range opts.OnlyTasks {
			wantedTasks[t] = struct{}{}
			if _, ok := haveTasks[t]; !ok {
				missingT = append(missingT, t)
			}
		}
		if len(missingT) > 0 {
			slices.Sort(missingT)
			return OrderedStream{}, fmt.Errorf("schedule: only_tasks names unknown task id(s) %v", missingT)
		}
	}

	refOrder := referenceDomainOrder(adapter, byDomain)
	stream, err := StreamOrder(byDomain, opts.Seed, refOrder)
	if err != nil {
		return OrderedStream{}, err
	}

	outMap := make(map[string][]string)
	var domainOrder []string
	seenDom := make(map[string]struct{})
	for _, dt := range stream {
		if wantedTasks != nil {
			if _, ok := wantedTasks[dt.TaskID]; !ok {
				continue
			}
		}
		if opts.MaxTasks > 0 && len(outMap[dt.Domain]) >= opts.MaxTasks {
			continue
		}
		if _, seen := seenDom[dt.Domain]; !seen {
			seenDom[dt.Domain] = struct{}{}
			domainOrder = append(domainOrder, dt.Domain)
		}
		outMap[dt.Domain] = append(outMap[dt.Domain], dt.TaskID)
	}
	return OrderedStream{DomainOrder: domainOrder, ByDomain: outMap}, nil
}

// BaseRecord records one shared base rollout entry in `summary.json:base`.
type BaseRecord struct {
	Label  string `json:"label"`
	RunID  string `json:"run_id"`
	RunDir string `json:"run_dir"`
}

// TaskResult captures the status, shared base rollouts, per-mode results, and
// blind selections of one task across requested modes (`summary.json`).
type TaskResult struct {
	TaskID     string                         `json:"task_id"`
	Domain     string                         `json:"domain"`
	K          int                            `json:"k"`
	Seed       *int                           `json:"seed"`
	Status     string                         `json:"status"`
	Inputs     string                         `json:"inputs,omitempty"`
	Base       []BaseRecord                   `json:"base"`
	Modes      map[string]any                 `json:"modes"`
	Selections map[string]selection.Selection `json:"selections"`
	Errors     []string                       `json:"errors"`
}

// TaskOptions configures `RunTask`.
type TaskOptions struct {
	Adapter       bench.BenchmarkAdapter
	Prop          proposer.Channel
	SelectorProp  proposer.Channel // nil reuses Prop
	RunsRoot      string
	Modes         []string // nil defaults to Modes (["agg", "seq"])
	Seed          *int
	Tag           string
	Libraries     map[string]*library.Library
	PoolPolicy    string // "" defaults to "finals"
	UseJSONSchema bool
}

// RunTask executes `k` shared base rollouts under the `agg` namespace, runs
// each requested recursion mode, performs blind selection (or `k=1` trivial
// selection) and experience reflection, and writes `summary.json` under `flock`.
func RunTask(ctx context.Context, taskID string, k int, opts TaskOptions) (*TaskResult, error) {
	if k < 1 {
		return nil, fmt.Errorf("schedule: k must be >= 1, got %d", k)
	}
	modes := opts.Modes
	if len(modes) == 0 {
		modes = slices.Clone(Modes)
	}
	if err := validateDistinctModes(modes); err != nil {
		return nil, err
	}
	poolPolicy := opts.PoolPolicy
	if poolPolicy == "" {
		poolPolicy = "finals"
	}
	if poolPolicy != "finals" {
		return nil, fmt.Errorf("schedule: unknown pool_policy %q; expected \"finals\"", poolPolicy)
	}
	if err := ValidateTag(opts.Tag); err != nil {
		return nil, err
	}

	adapter := opts.Adapter
	selector := opts.SelectorProp
	if selector == nil {
		selector = opts.Prop
	}
	benchName := adapter.Spec().Name
	subName := adapter.Substrate().Name()
	domain := adapter.DomainOf(taskID)

	res := &TaskResult{
		TaskID:     taskID,
		Domain:     domain,
		K:          k,
		Seed:       opts.Seed,
		Status:     "running",
		Base:       make([]BaseRecord, 0),
		Modes:      make(map[string]any),
		Selections: make(map[string]selection.Selection),
		Errors:     make([]string, 0),
	}

	baseNS := Namespace{Benchmark: benchName, Substrate: subName, Mode: "agg", K: k, Seed: opts.Seed, Tag: opts.Tag}
	workDir := baseNS.TaskDir(opts.RunsRoot, taskID)
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return nil, err
	}
	summaryPath := filepath.Join(workDir, "summary.json")
	res.Inputs = taskInputs(adapter, taskID)

	if fileExists(summaryPath) && tryResume(summaryPath, taskID, k, adapter, opts.RunsRoot, modes, opts.Seed, opts.Tag, opts.Libraries, res) {
		return res, nil
	}

	surface := adapter.Substrate().Surface()
	baseTree, _, err := tree.ReadTree(surface, adapter.BaseHarness())
	if err != nil {
		return nil, fmt.Errorf("schedule: read base harness: %w", err)
	}

	pending := make([]labelRID, k)
	for i := 1; i <= k; i++ {
		lbl := fmt.Sprintf("base%d", i)
		pending[i-1] = labelRID{label: lbl, runID: baseNS.RunID(taskID, lbl)}
	}

	deadDir := filepath.Join(workDir, "missing")
	rolled := rollBases(ctx, taskID, adapter, pending, deadDir)
	if tep, ok := adapter.(bench.TransportErrorProvider); ok {
		if tErr := tep.TransportErr(); tErr != nil {
			return nil, tErr
		}
	}
	baseViews := make([]spec.RunView, k)
	anyBaseOK := false
	for i, p := range pending {
		rv := rolled[p.label]
		baseViews[i] = rv
		if rv.OK {
			anyBaseOK = true
		}
		res.Base = append(res.Base, BaseRecord{
			Label:  rv.Label,
			RunID:  rv.RunID,
			RunDir: rv.RunDir,
		})
	}

	if !anyBaseOK {
		const errMsg = "no base rollout produced anything"
		res.Status = "base-failed"
		res.Errors = append(res.Errors, errMsg)
		for _, m := range modes {
			res.Modes[m] = map[string]any{"ok": false, "error": errMsg}
			s := selection.NewRecord(taskID, m, k)
			s.Error = errMsg
			res.Selections[m] = s
		}
		if err := writeSummary(ctx, summaryPath, res); err != nil {
			return nil, err
		}
		return res, nil
	}

	for _, mode := range modes {
		n := Namespace{Benchmark: benchName, Substrate: subName, Mode: mode, K: k, Seed: opts.Seed, Tag: opts.Tag}
		var modeLib *library.Library
		if opts.Libraries != nil {
			modeLib = opts.Libraries[mode]
		}
		if runErr := runOneMode(ctx, mode, taskID, k, baseViews, adapter, opts.Prop, selector, n, opts.RunsRoot, modeLib, baseTree, surface, poolPolicy, opts.UseJSONSchema, res); runErr != nil {
			if errors.Is(runErr, context.Canceled) || errors.Is(runErr, context.DeadlineExceeded) || errors.Is(runErr, quota.ErrWeeklyQuotaLow) {
				return nil, runErr
			}
			errMsg := runErr.Error()
			res.Modes[mode] = map[string]any{
				"ok":        false,
				"error":     errMsg,
				"traceback": tailRunes(string(debug.Stack()), 1500),
			}
			prevUSD := res.Selections[mode].USD
			s := selection.NewRecord(taskID, mode, k)
			s.Error = errMsg
			s.USD = prevUSD
			res.Selections[mode] = s
			res.Errors = append(res.Errors, fmt.Sprintf("%s: %s", mode, errMsg))
		}
		res.Status = "partial"
		if err := writeSummary(ctx, summaryPath, res); err != nil {
			return nil, err
		}
	}
	if tep, ok := adapter.(bench.TransportErrorProvider); ok {
		if tErr := tep.TransportErr(); tErr != nil {
			return nil, tErr
		}
	}

	rawSelf, err := toRawMap(res)
	if err == nil {
		res.Status = mergedStatus(rawSelf)
	}
	if err := writeSummary(ctx, summaryPath, res); err != nil {
		return nil, err
	}
	return res, nil
}

// DomainTaskRow summarizes one task's outcome inside a `DomainReport`.
type DomainTaskRow struct {
	Task                 string         `json:"task"`
	Status               string         `json:"status"`
	Error                string         `json:"error,omitempty"`
	StartedAt            string         `json:"started_at,omitempty"`
	FinishedAt           string         `json:"finished_at,omitempty"`
	DurationSec          float64        `json:"duration_sec,omitempty"`
	LibraryEntriesBefore map[string]int `json:"library_entries_before,omitempty"`
}

// DomainReport summarizes `RunDomain` across all tasks in one domain.
type DomainReport struct {
	Domain       string          `json:"domain"`
	NTasks       int             `json:"n_tasks"`
	Seed         *int            `json:"seed"`
	Done         int             `json:"done"`
	Failed       int             `json:"failed"`
	DurationSec  float64         `json:"duration_sec,omitempty"`
	QuotaStopped bool            `json:"quota_stopped,omitempty"`
	Error        string          `json:"error,omitempty"`
	Tasks        []DomainTaskRow `json:"tasks"`
}

// DomainOptions configures `RunDomain`.
type DomainOptions struct {
	Adapter       bench.BenchmarkAdapter
	Prop          proposer.Channel
	SelectorProp  proposer.Channel
	RunsRoot      string
	LibraryRoot   string
	Modes         []string
	Seed          *int
	Tag           string
	PoolPolicy    string
	UseJSONSchema bool
	QuotaCheck    func(ctx context.Context) error
	Progress      io.Writer
}

type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

func emitMilestone(w io.Writer, format string, args ...any) {
	if w == nil {
		return
	}
	_, _ = fmt.Fprintf(w, format+"\n", args...)
}

// RunDomain executes taskIDs sequentially within domain, enforcing causal
// prefix pruning (`lib.Retain(taskIDs[:i])`) and mode-isolated libraries.
func RunDomain(ctx context.Context, domain string, taskIDs []string, k int, opts DomainOptions) (*DomainReport, error) {
	modes := opts.Modes
	if len(modes) == 0 {
		modes = slices.Clone(Modes)
	}
	if err := validateDistinctModes(modes); err != nil {
		return nil, err
	}

	surface := opts.Adapter.Substrate().Surface()
	libs := make(map[string]*library.Library, len(modes))
	for _, m := range modes {
		libs[m] = library.New(filepath.Join(opts.LibraryRoot, m), domain, surface)
	}

	domStart := time.Now().UTC()
	rep := &DomainReport{
		Domain: domain,
		NTasks: len(taskIDs),
		Seed:   opts.Seed,
		Tasks:  make([]DomainTaskRow, 0, len(taskIDs)),
	}

	for i, tid := range taskIDs {
		if opts.QuotaCheck != nil {
			if qErr := opts.QuotaCheck(ctx); qErr != nil {
				if errors.Is(qErr, quota.ErrWeeklyQuotaLow) {
					rep.QuotaStopped = true
					rep.Error = qErr.Error()
					break
				}
				rep.Error = qErr.Error()
				rep.DurationSec = time.Since(domStart).Seconds()
				return rep, qErr
			}
		}

		taskStart := time.Now().UTC()
		emitMilestone(opts.Progress, "[run] START %s/%s (%d/%d)", domain, tid, i+1, len(taskIDs))

		before := make(map[string]int, len(libs))
		var retainErr error
		for m, lib := range libs {
			if err := lib.Retain(taskIDs[:i]); err != nil {
				retainErr = err
				break
			}
			entries, eErr := lib.Entries()
			if eErr != nil {
				retainErr = eErr
				break
			}
			before[m] = len(entries)
		}
		if retainErr != nil {
			taskEnd := time.Now().UTC()
			rep.Failed++
			rep.Tasks = append(rep.Tasks, DomainTaskRow{
				Task:        tid,
				Status:      "exception",
				Error:       retainErr.Error(),
				StartedAt:   taskStart.Format(time.RFC3339Nano),
				FinishedAt:  taskEnd.Format(time.RFC3339Nano),
				DurationSec: taskEnd.Sub(taskStart).Seconds(),
			})
			emitMilestone(opts.Progress, "[run] DONE  %s/%s (status=exception, elapsed=%s)", domain, tid, taskEnd.Sub(taskStart).Round(time.Second))
			continue
		}

		tr, tErr := RunTask(ctx, tid, k, TaskOptions{
			Adapter:       opts.Adapter,
			Prop:          opts.Prop,
			SelectorProp:  opts.SelectorProp,
			RunsRoot:      opts.RunsRoot,
			Modes:         modes,
			Seed:          opts.Seed,
			Tag:           opts.Tag,
			Libraries:     libs,
			PoolPolicy:    opts.PoolPolicy,
			UseJSONSchema: opts.UseJSONSchema,
		})
		taskEnd := time.Now().UTC()
		if tErr != nil {
			if errors.Is(tErr, quota.ErrWeeklyQuotaLow) {
				rep.QuotaStopped = true
				rep.Error = tErr.Error()
				break
			}
			if errors.Is(tErr, context.Canceled) || errors.Is(tErr, context.DeadlineExceeded) {
				rep.Error = tErr.Error()
				rep.DurationSec = time.Since(domStart).Seconds()
				return rep, tErr
			}
			rep.Failed++
			rep.Tasks = append(rep.Tasks, DomainTaskRow{
				Task:        tid,
				Status:      "exception",
				Error:       tErr.Error(),
				StartedAt:   taskStart.Format(time.RFC3339Nano),
				FinishedAt:  taskEnd.Format(time.RFC3339Nano),
				DurationSec: taskEnd.Sub(taskStart).Seconds(),
			})
			emitMilestone(opts.Progress, "[run] DONE  %s/%s (status=exception, elapsed=%s)", domain, tid, taskEnd.Sub(taskStart).Round(time.Second))
			continue
		}
		if tr.Status == "ok" || tr.Status == "skipped" {
			rep.Done++
			rep.Tasks = append(rep.Tasks, DomainTaskRow{
				Task:                 tid,
				Status:               tr.Status,
				StartedAt:            taskStart.Format(time.RFC3339Nano),
				FinishedAt:           taskEnd.Format(time.RFC3339Nano),
				DurationSec:          taskEnd.Sub(taskStart).Seconds(),
				LibraryEntriesBefore: before,
			})
		} else {
			rep.Failed++
			errStr := tr.Status
			if len(tr.Errors) > 0 {
				errStr = strings.Join(tr.Errors, "; ")
			}
			rep.Tasks = append(rep.Tasks, DomainTaskRow{
				Task:                 tid,
				Status:               tr.Status,
				Error:                errStr,
				StartedAt:            taskStart.Format(time.RFC3339Nano),
				FinishedAt:           taskEnd.Format(time.RFC3339Nano),
				DurationSec:          taskEnd.Sub(taskStart).Seconds(),
				LibraryEntriesBefore: before,
			})
		}
		emitMilestone(opts.Progress, "[run] DONE  %s/%s (status=%s, elapsed=%s)", domain, tid, tr.Status, taskEnd.Sub(taskStart).Round(time.Second))
	}
	rep.DurationSec = time.Since(domStart).Seconds()
	emitMilestone(opts.Progress, "[run] DOMAIN DONE %s (%d/%d ok, elapsed=%s)", domain, rep.Done, rep.NTasks, time.Since(domStart).Round(time.Second))
	return rep, nil
}

// SweepOptions configures `RunSweep`.
type SweepOptions struct {
	Adapter        bench.BenchmarkAdapter
	Prop           proposer.Channel
	SelectorProp   proposer.Channel
	RunsRoot       string
	LibraryRoot    string
	Split          string
	Modes          []string
	Seed           *int
	Tag            string
	DomainParallel int // <= 0 defaults to 1
	OnlyDomains    []string
	OnlyTasks      []string
	MaxTasks       int
	PoolPolicy     string
	UseJSONSchema  bool
	QuotaCheck     func(ctx context.Context) error
	Progress       io.Writer
}

// SweepReport is the JSON-serializable summary returned by `RunSweep`.
type SweepReport struct {
	Benchmark   string          `json:"benchmark"`
	Substrate   string          `json:"substrate"`
	K           int             `json:"k"`
	Modes       []string        `json:"modes"`
	Seed        *int            `json:"seed"`
	Tag         string          `json:"tag"`
	DomainOrder []string        `json:"domain_order"`
	MaxTasks    *int            `json:"max_tasks"`
	OnlyTasks   []string        `json:"only_tasks"`
	StartedAt   string          `json:"started_at"`
	FinishedAt  string          `json:"finished_at"`
	DurationSec float64         `json:"duration_sec"`
	NDomains    int             `json:"n_domains"`
	Domains     []*DomainReport `json:"domains"`
}

// RunSweep resolves the seeded task stream and runs domains concurrently up to
// `DomainParallel` while keeping task execution strictly sequential within each domain.
func RunSweep(ctx context.Context, k int, opts SweepOptions) (*SweepReport, error) {
	modes := opts.Modes
	if len(modes) == 0 {
		modes = slices.Clone(Modes)
	}
	if err := validateDistinctModes(modes); err != nil {
		return nil, err
	}
	stream, err := TaskStream(opts.Adapter, StreamOptions{
		Split:       opts.Split,
		Seed:        opts.Seed,
		OnlyDomains: opts.OnlyDomains,
		OnlyTasks:   opts.OnlyTasks,
		MaxTasks:    opts.MaxTasks,
	})
	if err != nil {
		return nil, err
	}

	sweepStart := time.Now().UTC()
	started := sweepStart.Format(time.RFC3339Nano)
	var prog io.Writer
	if opts.Progress != nil {
		prog = &syncWriter{w: opts.Progress}
	}
	selector := opts.SelectorProp
	if selector == nil {
		selector = opts.Prop
	}
	domPar := max(1, opts.DomainParallel)
	reports := make([]*DomainReport, len(stream.DomainOrder))

	var g syncx.Group
	g.SetLimit(domPar)
	for i, dom := range stream.DomainOrder {
		g.Go(func() (err error) {
			defer func() {
				if r := recover(); r != nil {
					reports[i] = &DomainReport{
						Domain: dom,
						NTasks: len(stream.ByDomain[dom]),
						Seed:   opts.Seed,
						Failed: len(stream.ByDomain[dom]),
						Error:  fmt.Sprintf("domain panic: %v\n%s", r, debug.Stack()),
					}
					err = nil
				}
			}()
			rep, dErr := RunDomain(ctx, dom, stream.ByDomain[dom], k, DomainOptions{
				Adapter:       opts.Adapter,
				Prop:          opts.Prop,
				SelectorProp:  selector,
				RunsRoot:      opts.RunsRoot,
				LibraryRoot:   opts.LibraryRoot,
				Modes:         modes,
				Seed:          opts.Seed,
				Tag:           opts.Tag,
				PoolPolicy:    opts.PoolPolicy,
				UseJSONSchema: opts.UseJSONSchema,
				QuotaCheck:    opts.QuotaCheck,
				Progress:      prog,
			})
			if dErr != nil {
				if rep != nil {
					if rep.Error == "" {
						rep.Error = dErr.Error()
					}
					reports[i] = rep
				} else {
					reports[i] = &DomainReport{
						Domain: dom,
						NTasks: len(stream.ByDomain[dom]),
						Seed:   opts.Seed,
						Failed: len(stream.ByDomain[dom]),
						Error:  dErr.Error(),
					}
				}
				return nil
			}
			reports[i] = rep
			return nil
		})
	}
	_ = g.Wait() // Domain errors are captured onto individual DomainReport entries.

	sweepEnd := time.Now().UTC()
	totalDone, totalTasks := 0, 0
	for _, r := range reports {
		if r != nil {
			totalDone += r.Done
			totalTasks += r.NTasks
		}
	}
	emitMilestone(prog, "[run] SWEEP DONE (%d/%d ok, elapsed=%s)", totalDone, totalTasks, sweepEnd.Sub(sweepStart).Round(time.Second))

	var maxPtr *int
	if opts.MaxTasks > 0 {
		mt := opts.MaxTasks
		maxPtr = &mt
	}
	onlyT := opts.OnlyTasks
	if onlyT == nil {
		onlyT = make([]string, 0)
	}
	return &SweepReport{
		Benchmark:   opts.Adapter.Spec().Name,
		Substrate:   opts.Adapter.Substrate().Name(),
		K:           k,
		Modes:       modes,
		Seed:        opts.Seed,
		Tag:         opts.Tag,
		DomainOrder: stream.DomainOrder,
		MaxTasks:    maxPtr,
		OnlyTasks:   onlyT,
		StartedAt:   started,
		FinishedAt:  sweepEnd.Format(time.RFC3339Nano),
		DurationSec: sweepEnd.Sub(sweepStart).Seconds(),
		NDomains:    len(stream.DomainOrder),
		Domains:     reports,
	}, nil
}

func runOneMode(
	ctx context.Context,
	mode string,
	taskID string,
	k int,
	base []spec.RunView,
	adapter bench.BenchmarkAdapter,
	prop proposer.Channel,
	selector proposer.Channel,
	n Namespace,
	runsRoot string,
	modeLib *library.Library,
	baseTree tree.Tree,
	surface tree.SurfaceSpec,
	poolPolicy string,
	useJSONSchema bool,
	res *TaskResult,
) error {
	workDir := n.TaskDir(runsRoot, taskID)
	libDir := ""
	if modeLib != nil {
		libDir = modeLib.ContextDir()
	}

	mr, err := recursion.RunMode(ctx, mode, taskID, k, base, recursion.Options{
		Adapter:    adapter,
		Prop:       prop,
		WorkDir:    workDir,
		RunIDOf:    func(lbl string) string { return n.RunID(taskID, lbl) },
		BaseTree:   baseTree,
		LibraryDir: libDir,
	})
	if err != nil {
		return err
	}
	res.Modes[mode] = mr.Snapshot()
	for _, st := range mr.Stages {
		if st.ExecutionFailed {
			res.Errors = append(res.Errors, fmt.Sprintf("%s: %s: proposer execution failed: %s", mode, st.Label, st.Error))
		}
	}

	cands := selection.Pool(mode, k, mr.Rollouts)
	candByLabel := make(map[string]spec.RunView, len(cands))
	for _, c := range cands {
		candByLabel[c.Label] = c
	}

	var sel selection.Selection
	if poolPolicy == "finals" && k == 1 {
		sel, err = selection.TrivialSelectionForAdapter(taskID, k, mode, cands, adapter, workDir)
	} else {
		sel, err = selection.RunSelection(ctx, taskID, k, mode, cands, adapter, selector, workDir, selection.RunOptions{
			PoolKind:      "finals",
			UseJSONSchema: useJSONSchema,
		})
	}
	if err != nil {
		return err
	}
	res.Selections[mode] = sel

	if modeLib != nil && mr.OK() && sel.OK {
		allRollouts := make([]spec.RunView, 0, len(mr.Rollouts))
		rollKeys := make([]string, 0, len(mr.Rollouts))
		for kLbl := range mr.Rollouts {
			rollKeys = append(rollKeys, kLbl)
		}
		slices.Sort(rollKeys)
		for _, kLbl := range rollKeys {
			allRollouts = append(allRollouts, mr.Rollouts[kLbl])
		}
		decisions := make(map[string]string, len(mr.Stages))
		for _, st := range mr.Stages {
			note := st.Notes
			if note == "" {
				note = st.Error
			}
			decisions[st.Label] = note
		}
		sel.SelectedAt = time.Now().UTC().Format(time.RFC3339Nano)
		if chosenRV, ok := candByLabel[sel.ChosenLabel]; ok {
			sel.ChosenRunDir = chosenRV.RunDir
		} else {
			sel.ChosenRunDir = ""
		}
		chosenTreeForSel, hasChosenTreeForSel := mr.Trees[sel.ChosenLabel]
		if !hasChosenTreeForSel {
			chosenTreeForSel = baseTree
		}
		sel.ChosenTreeIsBase = tree.DiffSummary(surface, baseTree, chosenTreeForSel).Empty()
		if sel.ChosenLabel != "" {
			if fp, fpErr := runmark.Fingerprint(filepath.Join(workDir, "harnesses", sel.ChosenLabel)); fpErr == nil {
				sel.HarnessFP = fp
			}
		}
		_, refErr := selection.ReflectAdoption(ctx, taskID, &sel, allRollouts, adapter, selector, workDir, decisions)
		res.Selections[mode] = sel
		if refErr != nil {
			return refErr
		}
	}

	if sel.SelectedAt == "" {
		sel.SelectedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if chosenRV, ok := candByLabel[sel.ChosenLabel]; ok {
		sel.ChosenRunDir = chosenRV.RunDir
	} else {
		sel.ChosenRunDir = ""
	}
	chosenTree, hasChosenTree := mr.Trees[sel.ChosenLabel]
	if !hasChosenTree {
		chosenTree = baseTree
	}
	sel.ChosenTreeIsBase = tree.DiffSummary(surface, baseTree, chosenTree).Empty()
	if sel.ChosenLabel != "" && sel.HarnessFP == "" {
		fp, fpErr := runmark.Fingerprint(filepath.Join(workDir, "harnesses", sel.ChosenLabel))
		if fpErr == nil {
			sel.HarnessFP = fp
		}
	}
	res.Selections[mode] = sel

	if !sel.OK {
		res.Errors = append(res.Errors, fmt.Sprintf("%s: selection failed: %s", mode, sel.Error))
	}
	if chosenRV, ok := candByLabel[sel.ChosenLabel]; sel.OK && ok && !chosenRV.Delivered {
		res.Errors = append(res.Errors, fmt.Sprintf("%s: selected run %s produced no deliverable", mode, chosenRV.RunID))
	}
	if modeLib != nil && mr.OK() && sel.OK && library.HasExperience(sel.Experience) {
		if _, addErr := modeLib.Add(taskID, chosenTree, library.AddOptions{
			Why:        sel.Why,
			Label:      sel.ChosenLabel,
			RunID:      sel.ChosenRunID,
			Experience: sel.Experience,
		}); addErr != nil {
			return addErr
		}
	}
	return nil
}

func tryResume(
	summaryPath string,
	taskID string,
	k int,
	adapter bench.BenchmarkAdapter,
	runsRoot string,
	modes []string,
	seed *int,
	tag string,
	modeLibs map[string]*library.Library,
	res *TaskResult,
) bool {
	rawBytes, err := os.ReadFile(summaryPath)
	if err != nil {
		return false
	}
	var got map[string]any
	if err := json.Unmarshal(rawBytes, &got); err != nil {
		return false
	}
	status, _ := got["status"].(string)
	if status != "ok" && status != "partial" {
		return false
	}
	// Strict resume (TRACEABILITY §5 / WP7): both recorded and current inputs fingerprints must be non-empty and equal.
	recInputs, _ := got["inputs"].(string)
	if recInputs == "" || res.Inputs == "" || recInputs != res.Inputs {
		return false
	}

	cachedModes := modesMapOf(got)
	cachedSels := selectionsOf(got)
	for _, m := range modes {
		mm, okM := cachedModes[m].(map[string]any)
		mOK, _ := mm["ok"].(bool)
		sel, okS := cachedSels[m]
		if !okM || !mOK || !okS || !sel.OK || sel.ChosenLabel == "" {
			return false
		}
	}

	bs := adapter.Spec()
	surface := adapter.Substrate().Surface()
	for _, m := range modes {
		sel := cachedSels[m]
		n := Namespace{Benchmark: bs.Name, Substrate: adapter.Substrate().Name(), Mode: m, K: k, Seed: seed, Tag: tag}
		harnessDir := filepath.Join(n.TaskDir(runsRoot, taskID), "harnesses", sel.ChosenLabel)
		if sel.ChosenRunDir == "" || !dirExists(sel.ChosenRunDir) {
			return false
		}
		var artifact string
		var artErr error
		if sel.Evidence == selection.EvidenceTrajectory && bs.StateDeliverable {
			artifact, artErr = adapter.Trajectory(sel.ChosenRunDir, bs.ObsTrunc)
		} else if adapter.Delivered(sel.ChosenRunDir) {
			artifact, artErr = adapter.DeliverableText(sel.ChosenRunDir)
		}
		if artErr != nil || strings.TrimSpace(artifact) == "" || strings.HasPrefix(artifact, "(no trajectory") {
			return false
		}
		if aip, ok := adapter.(bench.ArtifactsIntactProvider); ok && !aip.ArtifactsIntact(sel.ChosenRunDir) {
			return false
		}
		if !tree.IsTree(surface, harnessDir) {
			return false
		}
		// Strict resume (TRACEABILITY §5 / WP7): non-empty harness_fingerprint must match on-disk tree.
		if sel.HarnessFP == "" {
			return false
		}
		fp, fpErr := runmark.Fingerprint(harnessDir)
		if fpErr != nil || fp != sel.HarnessFP {
			return false
		}
	}

	res.Status = "skipped"
	if baseArr, ok := got["base"]; ok {
		bRaw, _ := json.Marshal(baseArr)
		_ = json.Unmarshal(bRaw, &res.Base)
	}
	res.Modes = cachedModes
	res.Selections = cachedSels
	if errsArr, ok := got["errors"]; ok {
		eRaw, _ := json.Marshal(errsArr)
		_ = json.Unmarshal(eRaw, &res.Errors)
	}
	restoreLibraries(taskID, k, adapter, runsRoot, modes, seed, tag, modeLibs, res.Selections)
	return true
}

func restoreLibraries(
	taskID string,
	k int,
	adapter bench.BenchmarkAdapter,
	runsRoot string,
	modes []string,
	seed *int,
	tag string,
	modeLibs map[string]*library.Library,
	sels map[string]selection.Selection,
) {
	if len(modeLibs) == 0 {
		return
	}
	surface := adapter.Substrate().Surface()
	for _, m := range modes {
		lib := modeLibs[m]
		sel, ok := sels[m]
		if lib == nil || !ok || !sel.OK || sel.ChosenLabel == "" || !library.HasExperience(sel.Experience) {
			continue
		}
		n := Namespace{
			Benchmark: adapter.Spec().Name,
			Substrate: adapter.Substrate().Name(),
			Mode:      m,
			K:         k,
			Seed:      seed,
			Tag:       tag,
		}
		hTree, _, err := tree.ReadTree(surface, filepath.Join(n.TaskDir(runsRoot, taskID), "harnesses", sel.ChosenLabel))
		if err != nil || len(hTree) == 0 {
			continue
		}
		_, _ = lib.Add(taskID, hTree, library.AddOptions{ // Replay skipped task into causal library on resume.
			Why:        sel.Why,
			Label:      sel.ChosenLabel,
			RunID:      sel.ChosenRunID,
			Experience: sel.Experience,
		})
	}
}

func writeSummary(ctx context.Context, summaryPath string, res *TaskResult) error {
	lockPath := strings.TrimSuffix(summaryPath, filepath.Ext(summaryPath)) + ".lock"
	return fsx.WithFlock(ctx, lockPath, func() error {
		merged, err := toRawMap(res)
		if err != nil {
			return err
		}
		if fileExists(summaryPath) {
			if rawOld, rErr := os.ReadFile(summaryPath); rErr == nil {
				var old map[string]any
				if json.Unmarshal(rawOld, &old) == nil && old != nil {
					oldInputs, _ := old["inputs"].(string)
					inputsChanged := res.Inputs != "" && (oldInputs == "" || oldInputs != res.Inputs)
					if !inputsChanged {
						prevModes := modesMapOf(old)
						if curModes, ok := merged["modes"].(map[string]any); ok {
							maps.Copy(prevModes, curModes)
						}
						merged["modes"] = prevModes

						prevSels, _ := old["selections"].(map[string]any)
						if prevSels == nil {
							prevSels = make(map[string]any)
						}
						if curSels, ok := merged["selections"].(map[string]any); ok {
							maps.Copy(prevSels, curSels)
						}
						merged["selections"] = prevSels

						var newErrs []string
						seenErrs := make(map[string]struct{})
						for _, e := range res.Errors {
							newErrs = append(newErrs, e)
							seenErrs[e] = struct{}{}
						}
						if oldErrList, ok := old["errors"].([]any); ok {
							for _, oe := range oldErrList {
								eStr, _ := oe.(string)
								if eStr == "" {
									continue
								}
								if eStr == "no base rollout produced anything" && (res.Status == "ok" || res.Status == "partial") {
									continue
								}
								mPrefix, _, _ := strings.Cut(eStr, ":")
								if modeSucceededOn(res, mPrefix) {
									continue
								}
								if _, dup := seenErrs[eStr]; !dup {
									seenErrs[eStr] = struct{}{}
									newErrs = append(newErrs, eStr)
								}
							}
						}
						if newErrs == nil {
							newErrs = make([]string, 0)
						}
						merged["errors"] = newErrs
						if st, _ := merged["status"].(string); st == "ok" || st == "partial" {
							merged["status"] = mergedStatus(merged)
						}
					}
				}
			}
		}
		encoded, err := json.MarshalIndent(merged, "", "  ")
		if err != nil {
			return err
		}
		return fsx.AtomicWrite(summaryPath, append(encoded, '\n'), 0o644)
	})
}

func modeSucceededOn(res *TaskResult, mode string) bool {
	sel, hasSel := res.Selections[mode]
	if !hasSel || !sel.OK || sel.ChosenLabel == "" {
		return false
	}
	rawM, hasM := res.Modes[mode]
	if !hasM {
		return false
	}
	b, err := json.Marshal(rawM)
	if err != nil {
		return false
	}
	var mMap map[string]any
	if json.Unmarshal(b, &mMap) != nil {
		return false
	}
	okVal, _ := mMap["ok"].(bool)
	return okVal
}

func mergedStatus(merged map[string]any) string {
	modesMap := modesMapOf(merged)
	if len(modesMap) == 0 {
		return "partial"
	}
	if errsList, ok := merged["errors"].([]any); ok && len(errsList) > 0 {
		return "partial"
	}
	if errsStrs, ok := merged["errors"].([]string); ok && len(errsStrs) > 0 {
		return "partial"
	}
	selsMap, _ := merged["selections"].(map[string]any)
	for mode, mv := range modesMap {
		mm, _ := mv.(map[string]any)
		mOK, _ := mm["ok"].(bool)
		sm, _ := selsMap[mode].(map[string]any)
		sOK, _ := sm["ok"].(bool)
		cLbl, _ := sm["chosen_label"].(string)
		if !mOK || !sOK || cLbl == "" {
			return "partial"
		}
	}
	return "ok"
}

func modesMapOf(rec map[string]any) map[string]any {
	out := make(map[string]any)
	if m, ok := rec["modes"].(map[string]any); ok {
		maps.Copy(out, m)
		return out
	}
	if a, ok := rec["arms"].(map[string]any); ok {
		maps.Copy(out, a)
	}
	return out
}

func selectionsOf(rec map[string]any) map[string]selection.Selection {
	out := make(map[string]selection.Selection)
	raw, ok := rec["selections"].(map[string]any)
	if !ok {
		return out
	}
	for m, v := range raw {
		b, err := json.Marshal(v)
		if err != nil {
			continue
		}
		var sel selection.Selection
		if json.Unmarshal(b, &sel) == nil {
			out[m] = sel
		}
	}
	return out
}

func toRawMap(v any) (map[string]any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	return out, nil
}

type labelRID struct {
	label string
	runID string
}

func rollBases(
	ctx context.Context,
	taskID string,
	adapter bench.BenchmarkAdapter,
	pending []labelRID,
	deadDir string,
) map[string]spec.RunView {
	out := make(map[string]spec.RunView, len(pending))
	if len(pending) == 0 {
		return out
	}

	if emp, ok := adapter.(bench.ExecuteManyProvider); len(pending) > 1 && ok {
		rids := make([]string, len(pending))
		for i, p := range pending {
			rids[i] = p.runID
		}
		dirs, err := emp.ExecuteMany(ctx, taskID, "", rids)
		if err != nil {
			for _, p := range pending {
				out[p.label] = spec.RunView{Label: p.label, RunID: p.runID, RunDir: deadDir, Error: err.Error()}
			}
			return out
		}
		for i, p := range pending {
			if i >= len(dirs) {
				out[p.label] = spec.RunView{
					Label:  p.label,
					RunID:  p.runID,
					RunDir: deadDir,
					Error:  "batch adapter returned too few run directories",
				}
				continue
			}
			rd := dirs[i]
			exists := fileOrDirExists(rd)
			errStr := ""
			if !exists {
				errStr = "adapter returned a missing run directory"
			}
			out[p.label] = spec.RunView{
				Label:     p.label,
				RunID:     p.runID,
				RunDir:    rd,
				OK:        exists,
				Delivered: exists && adapter.Delivered(rd),
				Error:     errStr,
			}
		}
		return out
	}

	runSingle := func(lbl, rid string) spec.RunView {
		rd, err := adapter.Execute(ctx, taskID, "", rid, 0)
		if err != nil {
			return spec.RunView{Label: lbl, RunID: rid, RunDir: deadDir, Error: err.Error()}
		}
		exists := fileOrDirExists(rd)
		errStr := ""
		if !exists {
			errStr = "adapter returned a missing run directory"
		}
		return spec.RunView{
			Label:     lbl,
			RunID:     rid,
			RunDir:    rd,
			OK:        exists,
			Delivered: exists && adapter.Delivered(rd),
			Error:     errStr,
		}
	}

	if len(pending) == 1 {
		rv := runSingle(pending[0].label, pending[0].runID)
		out[rv.Label] = rv
		return out
	}

	results := make([]spec.RunView, len(pending))
	var g syncx.Group
	g.SetLimit(min(len(pending), config.PhaseWidth))
	for i, p := range pending {
		g.Go(func() error {
			results[i] = runSingle(p.label, p.runID)
			return nil
		})
	}
	_ = g.Wait() // Base rollout errors are captured on individual RunView structs.
	for _, rv := range results {
		out[rv.Label] = rv
	}
	return out
}

func taskInputs(adapter bench.BenchmarkAdapter, taskID string) string {
	prompt := adapter.TaskPrompt(taskID)
	filesDir := ""
	if tfp, ok := adapter.(bench.TaskFilesProvider); ok {
		filesDir = tfp.TaskFiles(taskID)
	}
	fp, err := runmark.InputsFingerprint(prompt, filesDir)
	if err != nil {
		return ""
	}
	return fp
}

func referenceDomainOrder(adapter bench.BenchmarkAdapter, byDomain map[string][]string) []string {
	if rdo, ok := adapter.(bench.ReferenceDomainOrderProvider); ok {
		return rdo.ReferenceDomainOrder()
	}
	domains := make([]string, 0, len(byDomain))
	for d := range byDomain {
		domains = append(domains, d)
	}
	slices.SortFunc(domains, func(a, b string) int {
		if len(byDomain[a]) != len(byDomain[b]) {
			return len(byDomain[b]) - len(byDomain[a])
		}
		return strings.Compare(a, b)
	})
	return domains
}

func validateDistinctModes(modes []string) error {
	if len(modes) == 0 {
		return errors.New("schedule: modes must contain at least one distinct recursion mode")
	}
	seen := make(map[string]struct{}, len(modes))
	for _, m := range modes {
		if m != "agg" && m != "seq" {
			return fmt.Errorf("schedule: unknown mode %q; expected \"agg\" or \"seq\"", m)
		}
		if _, dup := seen[m]; dup {
			return errors.New("schedule: modes must contain distinct recursion modes")
		}
		seen[m] = struct{}{}
	}
	return nil
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func fileOrDirExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func tailRunes(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[len(runes)-maxRunes:])
}
