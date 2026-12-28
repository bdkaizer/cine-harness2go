// Package recursion implements parallel (`agg`) and sequential (`seq`)
// task-level harness refinement, enforcing the `R = 4k` rollout and `P = 3k`
// session budget identity, single-retry repair with edit carry-over, and
// deterministic caller-order ledger recording.
package recursion

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"

	"github.com/bdkaizer/cine-harness2go/internal/bench"
	"github.com/bdkaizer/cine-harness2go/internal/config"
	"github.com/bdkaizer/cine-harness2go/internal/core/evidence"
	"github.com/bdkaizer/cine-harness2go/internal/core/ledger"
	"github.com/bdkaizer/cine-harness2go/internal/core/prompts"
	"github.com/bdkaizer/cine-harness2go/internal/core/proposer"
	"github.com/bdkaizer/cine-harness2go/internal/core/spec"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
	"github.com/bdkaizer/cine-harness2go/internal/syncx"
)

// Core retry and concurrency bounds.
const (
	// StageAttempts is the maximum number of proposal validation tries per stage (1 initial + 1 retry).
	StageAttempts = 2
	// TransportAttempts is the maximum number of CLI transport retries per proposer call.
	TransportAttempts = config.TransportAttempts
	// PhaseWidth is the default bounded concurrency for independent proposals or rollouts.
	PhaseWidth = config.PhaseWidth
)

var rxNotes = regexp.MustCompile(`(?s)<notes>(.*?)</notes>`)

// Stage records the outcome, accepted or fallback tree, spend, and decision
// notes of one `INV`, `DOM`, `AGG`, or `COMPOSE` improvement stage.
type Stage struct {
	Label           string
	Dim             string
	Tree            tree.Tree
	KeptBase        bool
	FellBack        bool
	Error           string
	USD             float64
	Tokens          ledger.Usage
	Attempts        int
	Cached          bool
	Notes           string
	ExecutionFailed bool
}

// StageSnapshot is the JSON-serializable summary of a Stage written to `summary.json`.
type StageSnapshot struct {
	Label           string  `json:"label"`
	Dim             string  `json:"dim"`
	FellBack        bool    `json:"fell_back"`
	KeptBase        bool    `json:"kept_base"`
	ExecutionFailed bool    `json:"execution_failed"`
	Attempts        int     `json:"attempts"`
	USD             float64 `json:"usd"`
	Cached          bool    `json:"cached"`
	Notes           string  `json:"notes"`
	Error           string  `json:"error"`
}

// ModeResult holds every stage, tree, rollout, and ledger entry produced by
// running one recursion mode (`"agg"` or `"seq"`) on one task at budget `k`.
type ModeResult struct {
	Mode       string
	TaskID     string
	K          int
	Stages     []Stage
	Trees      map[string]tree.Tree
	Rollouts   map[string]spec.RunView
	Finals     []string
	Ledger     *ledger.Ledger
	Similarity *tree.DiversityStats
	Errors     []string
}

// OK reports whether finals were produced without mode errors or proposer execution failures.
func (m *ModeResult) OK() bool {
	if len(m.Finals) == 0 || len(m.Errors) > 0 {
		return false
	}
	for _, s := range m.Stages {
		if s.ExecutionFailed {
			return false
		}
	}
	return true
}

// FellBack returns the labels of all stages that inherited their fallback tree.
func (m *ModeResult) FellBack() []string {
	out := make([]string, 0)
	for _, s := range m.Stages {
		if s.FellBack {
			out = append(out, s.Label)
		}
	}
	return out
}

// KeptBase returns the labels of all stages that left their baseline tree unchanged.
func (m *ModeResult) KeptBase() []string {
	out := make([]string, 0)
	for _, s := range m.Stages {
		if s.KeptBase {
			out = append(out, s.Label)
		}
	}
	return out
}

// ModeSnapshot is the JSON-serializable view of ModeResult stored under `summary.json:modes[mode]`.
type ModeSnapshot struct {
	Mode       string               `json:"mode"`
	TaskID     string               `json:"task_id"`
	K          int                  `json:"k"`
	Finals     []string             `json:"finals"`
	OK         bool                 `json:"ok"`
	FellBack   []string             `json:"fell_back"`
	KeptBase   []string             `json:"kept_base"`
	Stages     []StageSnapshot      `json:"stages"`
	Similarity *tree.DiversityStats `json:"similarity"`
	Ledger     *ledger.Snapshot     `json:"ledger"`
	Errors     []string             `json:"errors"`
}

// Snapshot converts ModeResult into its JSON-serializable summary representation.
func (m *ModeResult) Snapshot() ModeSnapshot {
	stages := make([]StageSnapshot, len(m.Stages))
	for i, s := range m.Stages {
		stages[i] = StageSnapshot{
			Label:           s.Label,
			Dim:             s.Dim,
			FellBack:        s.FellBack,
			KeptBase:        s.KeptBase,
			ExecutionFailed: s.ExecutionFailed,
			Attempts:        s.Attempts,
			USD:             s.USD,
			Cached:          s.Cached,
			Notes:           s.Notes,
			Error:           clip400(s.Error),
		}
	}
	var lSnap *ledger.Snapshot
	if m.Ledger != nil {
		snap := m.Ledger.Snapshot()
		lSnap = &snap
	}
	finals := m.Finals
	if finals == nil {
		finals = make([]string, 0)
	}
	errs := m.Errors
	if errs == nil {
		errs = make([]string, 0)
	}
	return ModeSnapshot{
		Mode:       m.Mode,
		TaskID:     m.TaskID,
		K:          m.K,
		Finals:     finals,
		OK:         m.OK(),
		FellBack:   m.FellBack(),
		KeptBase:   m.KeptBase(),
		Stages:     stages,
		Similarity: m.Similarity,
		Ledger:     lSnap,
		Errors:     errs,
	}
}

// Options configures `RunParallel`, `RunSequential`, and `RunMode`.
type Options struct {
	Adapter        bench.BenchmarkAdapter
	Prop           proposer.Channel
	WorkDir        string
	RunIDOf        func(label string) string
	BaseTree       tree.Tree
	LibraryDir     string
	ProposeWorkers int // 0 defaults to PhaseWidth (2)
	RolloutWorkers int // 0 defaults to PhaseWidth (2)
}

// RunMode dispatches `"agg"` to `RunParallel` and `"seq"` to `RunSequential`.
func RunMode(ctx context.Context, mode, taskID string, k int, base []spec.RunView, opts Options) (*ModeResult, error) {
	switch mode {
	case "agg":
		return RunParallel(ctx, taskID, k, base, opts)
	case "seq":
		return RunSequential(ctx, taskID, k, base, opts)
	default:
		return nil, fmt.Errorf("recursion: unknown mode %q; expected \"agg\" or \"seq\"", mode)
	}
}

// RunParallel executes the parallel (`agg`) width schedule: `2k` independent
// `INV`/`DOM` proposals from shared base evidence, `2k` candidate rollouts, `k`
// independent `AGG` compositions, and `k` final rollouts (`R = 4k, P = 3k`).
func RunParallel(ctx context.Context, taskID string, k int, base []spec.RunView, opts Options) (*ModeResult, error) {
	adapter := opts.Adapter
	surface := adapter.Substrate().Surface()
	propW, rollW := workerWidths(opts)

	l := ledger.New("agg", taskID, k)
	for _, r := range base {
		l.RolloutWithUsage(r.Label, ledger.Usage{USD: r.CostUSD, InputTokens: r.InputTokens}, false)
	}

	res := &ModeResult{
		Mode:     "agg",
		TaskID:   taskID,
		K:        k,
		Trees:    make(map[string]tree.Tree),
		Rollouts: make(map[string]spec.RunView),
		Ledger:   l,
	}
	for _, r := range base {
		res.Rollouts[r.Label] = r
	}

	ctxDir := filepath.Join(opts.WorkDir, "context")
	bp := bench.ResolvePrompts(adapter, taskID)
	baseDir := filepath.Join(opts.WorkDir, "harnesses", "base")
	if err := tree.WriteTree(surface, opts.BaseTree, baseDir, true); err != nil {
		return nil, err
	}

	type propSpec struct {
		label string
		dim   string
		index int
		job   string
	}
	var specs []propSpec
	for i := 1; i <= k; i++ {
		for _, dim := range []string{"INV", "DOM"} {
			job, pErr := prompts.Propose(bp, dim, surface.Name, prompts.ProposeOptions{K: k, Index: i})
			if pErr != nil {
				return nil, pErr
			}
			specs = append(specs, propSpec{
				label: strings.ToLower(dim) + strconv.Itoa(i),
				dim:   dim,
				index: i,
				job:   job,
			})
		}
	}

	stages, err := boundedMapE(propW, specs, func(s propSpec) (Stage, error) {
		return runStage(ctx, stageReq{
			label:      s.label,
			dim:        s.dim,
			job:        s.job,
			fallback:   opts.BaseTree,
			adapter:    adapter,
			prop:       opts.Prop,
			ctxDir:     ctxDir,
			taskID:     taskID,
			rollouts:   base,
			harnessDir: baseDir,
			libraryDir: opts.LibraryDir,
		})
	})
	if err != nil {
		return nil, err
	}
	recordSessions(l, stages)

	rollItems := make([]rollItem, len(stages))
	for i, st := range stages {
		res.Stages = append(res.Stages, st)
		res.Trees[st.Label] = st.Tree
		rollItems[i] = rollItem{label: st.Label, tree: st.Tree}
	}
	candRolls := rollMany(ctx, adapter, l, taskID, rollItems, opts.RunIDOf, opts.WorkDir, rollW)
	maps.Copy(res.Rollouts, candRolls)

	poolEv := make([]evidence.PoolItem, len(stages))
	decisions := make(map[string]string, len(stages))
	for i, st := range stages {
		var rvPtr *spec.RunView
		if rv, ok := res.Rollouts[st.Label]; ok {
			rvCopy := rv
			rvPtr = &rvCopy
		}
		poolEv[i] = evidence.PoolItem{
			Label:      st.Label,
			HarnessDir: filepath.Join(opts.WorkDir, "harnesses", st.Label),
			Rollout:    rvPtr,
		}
		note := st.Notes
		if note == "" {
			note = st.Error
		}
		decisions[st.Label] = note
	}

	type aggSpec struct {
		label string
		job   string
	}
	aggSpecs := make([]aggSpec, k)
	for i := 1; i <= k; i++ {
		job, aErr := prompts.Aggregate(bp, surface.Name, k, i)
		if aErr != nil {
			return nil, aErr
		}
		aggSpecs[i-1] = aggSpec{label: fmt.Sprintf("agg%d", i), job: job}
	}

	aggs, err := boundedMapE(propW, aggSpecs, func(as aggSpec) (Stage, error) {
		return runStage(ctx, stageReq{
			label:      as.label,
			dim:        "AGG",
			job:        as.job,
			fallback:   opts.BaseTree,
			adapter:    adapter,
			prop:       opts.Prop,
			ctxDir:     ctxDir,
			taskID:     taskID,
			rollouts:   base,
			harnessDir: baseDir,
			libraryDir: opts.LibraryDir,
			pool:       poolEv,
			decisions:  decisions,
		})
	})
	if err != nil {
		return nil, err
	}
	recordSessions(l, aggs)

	aggRollItems := make([]rollItem, len(aggs))
	aggTrees := make(map[string]tree.Tree, len(aggs))
	for i, st := range aggs {
		res.Stages = append(res.Stages, st)
		res.Trees[st.Label] = st.Tree
		res.Finals = append(res.Finals, st.Label)
		aggRollItems[i] = rollItem{label: st.Label, tree: st.Tree}
		aggTrees[st.Label] = st.Tree
	}
	aggRolls := rollMany(ctx, adapter, l, taskID, aggRollItems, opts.RunIDOf, opts.WorkDir, rollW)
	maps.Copy(res.Rollouts, aggRolls)

	div := tree.Diversity(aggTrees)
	res.Similarity = &div
	if err := l.AssertIdentity(); err != nil {
		return nil, err
	}
	return res, nil
}

// RunSequential executes the sequential (`seq`) depth schedule: `k` nested
// rounds of `(inv_t, dom_t) -> roll -> compose c_t -> roll` over shared base
// evidence and growing checkpoint history (`R = 4k, P = 3k`).
func RunSequential(ctx context.Context, taskID string, k int, base []spec.RunView, opts Options) (*ModeResult, error) {
	adapter := opts.Adapter
	surface := adapter.Substrate().Surface()
	propW, rollW := workerWidths(opts)

	l := ledger.New("seq", taskID, k)
	for _, r := range base {
		l.RolloutWithUsage(r.Label, ledger.Usage{USD: r.CostUSD, InputTokens: r.InputTokens}, false)
	}

	res := &ModeResult{
		Mode:     "seq",
		TaskID:   taskID,
		K:        k,
		Trees:    make(map[string]tree.Tree),
		Rollouts: make(map[string]spec.RunView),
		Ledger:   l,
	}
	for _, r := range base {
		res.Rollouts[r.Label] = r
	}

	ctxDir := filepath.Join(opts.WorkDir, "context")
	bp := bench.ResolvePrompts(adapter, taskID)

	currentHarness := maps.Clone(opts.BaseTree)
	var history []evidence.PoolItem

	for t := 1; t <= k; t++ {
		currentLabel := "base"
		if t > 1 {
			currentLabel = fmt.Sprintf("c%d", t-1)
		}
		currentDir := filepath.Join(opts.WorkDir, "harnesses", currentLabel)
		if err := tree.WriteTree(surface, currentHarness, currentDir, true); err != nil {
			return nil, err
		}

		roundT := 0
		if k > 1 {
			roundT = t
		}
		type seqSpec struct {
			label string
			dim   string
			job   string
		}
		var specs []seqSpec
		for _, dim := range []string{"INV", "DOM"} {
			job, pErr := prompts.Propose(bp, dim, surface.Name, prompts.ProposeOptions{
				K:      k,
				Index:  t,
				RoundT: roundT,
			})
			if pErr != nil {
				return nil, pErr
			}
			specs = append(specs, seqSpec{
				label: fmt.Sprintf("%s%d", strings.ToLower(dim), t),
				dim:   dim,
				job:   job,
			})
		}

		prevDecisions := decisionsOf(res.Stages)
		histSnap := slices.Clone(history)
		curFallback := maps.Clone(currentHarness)

		stages, sErr := boundedMapE(min(2, propW), specs, func(s seqSpec) (Stage, error) {
			return runStage(ctx, stageReq{
				label:      s.label,
				dim:        s.dim,
				job:        s.job,
				fallback:   curFallback,
				adapter:    adapter,
				prop:       opts.Prop,
				ctxDir:     ctxDir,
				taskID:     taskID,
				rollouts:   base,
				harnessDir: currentDir,
				libraryDir: opts.LibraryDir,
				pool:       histSnap,
				decisions:  prevDecisions,
			})
		})
		if sErr != nil {
			return nil, sErr
		}
		recordSessions(l, stages)

		rollItems := make([]rollItem, len(stages))
		for i, st := range stages {
			res.Stages = append(res.Stages, st)
			res.Trees[st.Label] = st.Tree
			rollItems[i] = rollItem{label: st.Label, tree: st.Tree}
		}
		candRolls := rollMany(ctx, adapter, l, taskID, rollItems, opts.RunIDOf, opts.WorkDir, rollW)
		maps.Copy(res.Rollouts, candRolls)

		roundPool := slices.Clone(history)
		for _, st := range stages {
			var rvPtr *spec.RunView
			if rv, ok := res.Rollouts[st.Label]; ok {
				rvCopy := rv
				rvPtr = &rvCopy
			}
			roundPool = append(roundPool, evidence.PoolItem{
				Label:      st.Label,
				HarnessDir: filepath.Join(opts.WorkDir, "harnesses", st.Label),
				Rollout:    rvPtr,
			})
		}

		ck := fmt.Sprintf("c%d", t)
		var (
			compJob string
			err     error
		)
		if k == 1 {
			compJob, err = prompts.Aggregate(bp, surface.Name, 1, 1)
		} else {
			compJob, err = prompts.ComposeRound(bp, surface.Name, t, k)
		}
		if err != nil {
			return nil, err
		}

		comp, cErr := runStage(ctx, stageReq{
			label:      ck,
			dim:        "COMPOSE",
			job:        compJob,
			fallback:   currentHarness,
			adapter:    adapter,
			prop:       opts.Prop,
			ctxDir:     ctxDir,
			taskID:     taskID,
			rollouts:   base,
			harnessDir: currentDir,
			libraryDir: opts.LibraryDir,
			pool:       roundPool,
			decisions:  decisionsOf(res.Stages),
		})
		if cErr != nil {
			return nil, cErr
		}
		recordSessions(l, []Stage{comp})
		res.Stages = append(res.Stages, comp)
		res.Trees[ck] = comp.Tree

		ckRV := rollOne(ctx, adapter, l, taskID, ck, comp.Tree, opts.RunIDOf, opts.WorkDir, true)
		res.Rollouts[ck] = ckRV

		ckCopy := ckRV
		history = append(roundPool, evidence.PoolItem{
			Label:      ck,
			HarnessDir: filepath.Join(opts.WorkDir, "harnesses", ck),
			Rollout:    &ckCopy,
		})
		currentHarness = comp.Tree
	}

	for i := 1; i <= k; i++ {
		res.Finals = append(res.Finals, fmt.Sprintf("c%d", i))
	}
	if err := l.AssertIdentity(); err != nil {
		return nil, err
	}
	return res, nil
}

type stageReq struct {
	label      string
	dim        string
	job        string
	fallback   tree.Tree
	adapter    bench.BenchmarkAdapter
	prop       proposer.Channel
	ctxDir     string
	taskID     string
	rollouts   []spec.RunView
	harnessDir string
	libraryDir string
	pool       []evidence.PoolItem
	decisions  map[string]string
}

func runStage(ctx context.Context, req stageReq) (Stage, error) {
	surface := req.adapter.Substrate().Surface()

	ct, err := evidence.Build(
		filepath.Join(req.ctxDir, req.label),
		req.adapter,
		req.taskID,
		req.rollouts,
		evidence.BuildOptions{
			HarnessDir: req.harnessDir,
			LibraryDir: req.libraryDir,
			Pool:       req.pool,
			Decisions:  req.decisions,
		},
	)
	if err != nil {
		return Stage{
			Label:    req.label,
			Dim:      req.dim,
			Tree:     maps.Clone(req.fallback),
			FellBack: true,
			Error:    clip400("could not build evidence: " + err.Error()),
			Attempts: 0,
		}, nil
	}
	mission := evidence.Mission(ct, req.job)

	var (
		errMsg          string
		spentUSD        float64
		spentTokens     ledger.Usage
		spentCalls      int
		allCached       = true
		executionFailed bool
	)

	for attempt := 1; attempt <= StageAttempts; attempt++ {
		m := mission
		if errMsg != "" {
			m += fmt.Sprintf(
				"\n\n# YOUR PREVIOUS ATTEMPT WAS REJECTED\n\n%s\n\nFix it in `context/harness/` and reply again.",
				errMsg,
			)
		}
		reply, callErr := req.prop.Call(ctx, proposer.CallRequest{
			Mission:     m,
			ContextDir:  ct.Root,
			Label:       fmt.Sprintf("%s.a%d", req.label, attempt),
			Harvest:     "context/harness",
			MaxAttempts: TransportAttempts,
		})
		if callErr != nil {
			var pe *proposer.Error
			if !errors.As(callErr, &pe) {
				return Stage{}, callErr
			}
			errMsg = pe.Error()
			executionFailed = true
			if pe.Attempts > 0 {
				spentCalls += pe.Attempts
			} else {
				spentCalls += TransportAttempts
			}
			spentUSD += pe.CostUSD
			addUsage(&spentTokens, pe.Tokens)
			allCached = false
			break
		}

		spentUSD += reply.CostUSD
		addUsage(&spentTokens, reply.Tokens)
		if !reply.Cached {
			spentCalls += max(1, reply.Attempts)
		}
		allCached = allCached && reply.Cached

		if reply.WorkspacePath == "" {
			errMsg = "the harness directory did not come back from the session; edit the files in `context/harness/` in place"
			continue
		}
		newTree, rejected, readErr := tree.ReadTree(surface, reply.WorkspacePath)
		if readErr != nil {
			return Stage{}, fmt.Errorf("recursion: read harvested harness %s: %w", req.label, readErr)
		}
		if len(newTree) == 0 {
			errMsg = "`context/harness/` came back empty -- edit the files, do not delete them all"
			continue
		}
		if len(rejected) > 0 {
			slices.Sort(rejected)
			shown := rejected
			if len(shown) > 6 {
				shown = shown[:6]
			}
			errMsg = fmt.Sprintf(
				"these files are off the editable surface and were not applied: %s. Component names must be lowercase letters, digits, `_` or `-` (e.g. `%s/doc_review/SKILL.md`, `scripts/check_totals.sh`).",
				strings.Join(shown, ", "),
				surface.SkillDir,
			)
			// Persist valid edits into ct.Root/harness so the retry starts from this attempt's work (#33),
			// but never write back a tree containing grader-verdict markers (S1-3).
			if tree.AssertTreeHasNoGraderVerdicts(newTree) == nil {
				_ = tree.WriteTree(surface, newTree, filepath.Join(ct.Root, "harness"), true)
			}
			continue
		}

		kept, valErr := acceptTree(ctx, surface, req.adapter, newTree, req.fallback)
		if valErr != "" {
			errMsg = valErr
			if tree.AssertTreeHasNoGraderVerdicts(newTree) == nil {
				_ = tree.WriteTree(surface, newTree, filepath.Join(ct.Root, "harness"), true)
			}
			continue
		}

		notes := strings.TrimSpace(reply.Text)
		if nm := rxNotes.FindStringSubmatch(reply.Text); len(nm) == 2 {
			notes = strings.TrimSpace(nm[1])
		}
		return Stage{
			Label:    req.label,
			Dim:      req.dim,
			Tree:     newTree,
			KeptBase: kept,
			USD:      spentUSD,
			Tokens:   spentTokens,
			Attempts: spentCalls,
			Cached:   allCached,
			Notes:    notes,
		}, nil
	}

	return Stage{
		Label:           req.label,
		Dim:             req.dim,
		Tree:            maps.Clone(req.fallback),
		FellBack:        true,
		Error:           clip400(errMsg),
		USD:             spentUSD,
		Tokens:          spentTokens,
		Attempts:        spentCalls,
		Cached:          allCached,
		ExecutionFailed: executionFailed,
	}, nil
}

func acceptTree(
	ctx context.Context,
	surface tree.SurfaceSpec,
	adapter bench.BenchmarkAdapter,
	newTree tree.Tree,
	fallback tree.Tree,
) (keptBase bool, errMsg string) {
	_ = tree.Autotrigger(surface, newTree, 0)
	diff := tree.DiffSummary(surface, fallback, newTree)
	kept := diff.Empty()

	bs := adapter.Spec()
	reserved := make([]string, 0, len(tree.DefaultReservedScripts)+len(bs.ReservedScripts))
	reserved = append(reserved, tree.DefaultReservedScripts...)
	reserved = append(reserved, bs.ReservedScripts...)

	if _, err := tree.Validate(ctx, surface, newTree, tree.ValidateOptions{
		AllowSubagents:  bs.AllowSubagents,
		ReservedScripts: reserved,
	}); err != nil {
		return kept, err.Error()
	}
	if err := adapter.ValidateTree(newTree); err != nil {
		return kept, err.Error()
	}
	if err := tree.AssertTreeHasNoGraderVerdicts(newTree); err != nil {
		return kept, err.Error()
	}
	return kept, ""
}

type rollItem struct {
	label string
	tree  tree.Tree
}

func rollOne(
	ctx context.Context,
	adapter bench.BenchmarkAdapter,
	l *ledger.Ledger,
	taskID string,
	label string,
	t tree.Tree,
	runIDOf func(string) string,
	workDir string,
	record bool,
) spec.RunView {
	hDir := ""
	if t != nil {
		hDir = filepath.Join(workDir, "harnesses", label)
		if err := tree.WriteTree(adapter.Substrate().Surface(), t, hDir, true); err != nil {
			rv := spec.RunView{
				Label:  label,
				RunID:  runIDOf(label),
				RunDir: filepath.Join(workDir, "missing"),
				Error:  err.Error(),
			}
			if record {
				l.Rollout(label, 0, false)
			}
			return rv
		}
	}
	runID := runIDOf(label)
	rd, err := adapter.Execute(ctx, taskID, hDir, runID, 0)
	var rv spec.RunView
	if err != nil {
		rv = spec.RunView{
			Label:     label,
			RunID:     runID,
			RunDir:    filepath.Join(workDir, "missing"),
			OK:        false,
			Delivered: false,
			Error:     err.Error(),
		}
	} else {
		exists := pathExists(rd)
		errStr := ""
		if !exists {
			errStr = "adapter returned a missing run directory"
		}
		rv = spec.RunView{
			Label:     label,
			RunID:     runID,
			RunDir:    rd,
			OK:        exists,
			Delivered: exists && adapter.Delivered(rd),
			Error:     errStr,
		}
	}
	if record {
		l.RolloutWithUsage(label, ledger.Usage{USD: rv.CostUSD, InputTokens: rv.InputTokens}, false)
	}
	return rv
}

func rollMany(
	ctx context.Context,
	adapter bench.BenchmarkAdapter,
	l *ledger.Ledger,
	taskID string,
	items []rollItem,
	runIDOf func(string) string,
	workDir string,
	width int,
) map[string]spec.RunView {
	out := make(map[string]spec.RunView, len(items))
	if len(items) == 0 {
		return out
	}
	n := max(1, min(len(items), width))
	if n == 1 {
		for _, it := range items {
			out[it.label] = rollOne(ctx, adapter, l, taskID, it.label, it.tree, runIDOf, workDir, true)
		}
		return out
	}
	got := boundedMap(n, items, func(it rollItem) spec.RunView {
		return rollOne(ctx, adapter, l, taskID, it.label, it.tree, runIDOf, workDir, false)
	})
	for i, it := range items {
		rv := got[i]
		l.RolloutWithUsage(it.label, ledger.Usage{USD: rv.CostUSD, InputTokens: rv.InputTokens}, false)
		out[it.label] = rv
	}
	return out
}

func recordSessions(l *ledger.Ledger, stages []Stage) {
	for _, st := range stages {
		u := st.Tokens
		u.USD = st.USD
		l.SessionWithUsage(st.Label, u, st.Cached, st.Attempts)
	}
}

func decisionsOf(stages []Stage) map[string]string {
	out := make(map[string]string, len(stages))
	for _, st := range stages {
		note := st.Notes
		if note == "" {
			note = st.Error
		}
		out[st.Label] = note
	}
	return out
}

func boundedMap[T any, R any](width int, items []T, fn func(T) R) []R {
	res, _ := boundedMapE(width, items, func(it T) (R, error) {
		return fn(it), nil
	})
	return res
}

func boundedMapE[T any, R any](width int, items []T, fn func(T) (R, error)) ([]R, error) {
	out := make([]R, len(items))
	if len(items) == 0 {
		return out, nil
	}
	n := max(1, min(len(items), width))
	if n == 1 {
		for i, it := range items {
			v, err := safeCall(it, fn)
			if err != nil {
				return nil, err
			}
			out[i] = v
		}
		return out, nil
	}
	var g syncx.Group
	g.SetLimit(n)
	for i, it := range items {
		g.Go(func() error {
			v, err := safeCall(it, fn)
			if err != nil {
				return err
			}
			out[i] = v
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return out, nil
}

func safeCall[T any, R any](it T, fn func(T) (R, error)) (res R, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("recursion worker panic: %v\n%s", r, string(debug.Stack()))
		}
	}()
	return fn(it)
}

func workerWidths(opts Options) (propW, rollW int) {
	propW = opts.ProposeWorkers
	if propW <= 0 {
		propW = PhaseWidth
	}
	rollW = opts.RolloutWorkers
	if rollW <= 0 {
		rollW = PhaseWidth
	}
	return propW, rollW
}

func addUsage(dst *ledger.Usage, src ledger.Usage) {
	dst.InputTokens += src.InputTokens
	dst.OutputTokens += src.OutputTokens
	dst.ThinkingTokens += src.ThinkingTokens
	dst.CacheReadTokens += src.CacheReadTokens
}

func clip400(s string) string {
	if len(s) <= 400 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= 400 {
		return s
	}
	return string(runes[:400])
}

func pathExists(p string) bool {
	if p == "" {
		return false
	}
	_, err := os.Stat(p)
	return err == nil
}
