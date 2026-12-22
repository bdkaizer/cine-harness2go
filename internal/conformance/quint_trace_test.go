// Package conformance replays formal Quint state-machine traces (ITF JSON)
// against the production Go `recursion`, `ledger`, `tree`, `library`,
// `schedule`, `selection`, `runmark`, `evidence`, and `judge` packages to
// verify behavioral equivalence across `k in {1, 2, 3}`.
package conformance_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/bdkaizer/cine-harness2go/internal/bench"
	"github.com/bdkaizer/cine-harness2go/internal/core/evidence"
	"github.com/bdkaizer/cine-harness2go/internal/core/judge"
	"github.com/bdkaizer/cine-harness2go/internal/core/ledger"
	"github.com/bdkaizer/cine-harness2go/internal/core/library"
	"github.com/bdkaizer/cine-harness2go/internal/core/proposer"
	"github.com/bdkaizer/cine-harness2go/internal/core/recursion"
	"github.com/bdkaizer/cine-harness2go/internal/core/runmark"
	"github.com/bdkaizer/cine-harness2go/internal/core/schedule"
	"github.com/bdkaizer/cine-harness2go/internal/core/selection"
	"github.com/bdkaizer/cine-harness2go/internal/core/spec"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
	"github.com/bdkaizer/cine-harness2go/internal/fsx"
)

type traceSubstrate struct{}

func (traceSubstrate) Name() string              { return "agy" }
func (traceSubstrate) Surface() tree.SurfaceSpec { return tree.AgySurface() }

// traceAdapter is a fast, zero-subprocess BenchmarkAdapter for Quint trace replay.
// Tree IDs map to `system.md: "tree-<id>"`; tree ID 11 simulates an invalid proposal.
type traceAdapter struct {
	root      string
	benchSpec spec.BenchSpec
}

func newTraceAdapter(root string) (*traceAdapter, error) {
	ch := spec.ChannelSpec{Kind: "local", Model: "quint-trace", Effort: "high", Steps: 10, Timeout: 10}
	bs := spec.BenchSpec{
		Name:        "trace",
		RunsRoot:    filepath.Join(root, "runs"),
		InstallMode: spec.InstallAgyWorkspace,
		Prompts:     spec.BenchPrompts{Work: "verify formal state machine conformance"}.WithDefaults(),
		Channels:    map[string]spec.ChannelSpec{"proposer": ch, "selector": ch},
		ObsTrunc:    spec.DefaultObsTrunc,
	}.WithDefaults()
	ad := &traceAdapter{root: root, benchSpec: bs}
	base := tree.Tree{"system.md": "tree-0"}
	if err := tree.WriteTree(tree.AgySurface(), base, ad.BaseHarness(), false); err != nil {
		return nil, err
	}
	return ad, nil
}

func (a *traceAdapter) Spec() spec.BenchSpec           { return a.benchSpec }
func (a *traceAdapter) Substrate() bench.SubstrateLike { return traceSubstrate{} }
func (a *traceAdapter) Tasks(string) ([]string, error) { return []string{"t1"}, nil }
func (a *traceAdapter) DomainOf(string) string         { return "dom-1" }
func (a *traceAdapter) TaskPrompt(string) string       { return "Solve task t1." }
func (a *traceAdapter) BaseHarness() string            { return filepath.Join(a.root, "base") }
func (a *traceAdapter) ValidateTree(t tree.Tree) error {
	if strings.TrimSpace(t["system.md"]) == "tree-11" {
		return errors.New("rejected invalid proposal tree-11")
	}
	return nil
}
func (a *traceAdapter) Execute(_ context.Context, _, _, runID string, _ int) (string, error) {
	rd := filepath.Join(a.root, "exec", filepath.FromSlash(runID))
	if err := os.MkdirAll(rd, 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(rd, "out.txt"), []byte("answer\n"), 0o644); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(rd, "traj.md"), []byte("[ACTION] step\n[OBSERVATION] ok\n"), 0o644); err != nil {
		return "", err
	}
	return rd, nil
}
func (a *traceAdapter) Delivered(runDir string) bool {
	_, err := os.Stat(filepath.Join(runDir, "out.txt"))
	return err == nil
}
func (a *traceAdapter) Trajectory(runDir string, _ int) (string, error) {
	b, err := os.ReadFile(filepath.Join(runDir, "traj.md"))
	return string(b), err
}
func (a *traceAdapter) DeliverableText(runDir string) (string, error) {
	b, err := os.ReadFile(filepath.Join(runDir, "out.txt"))
	return string(b), err
}
func (a *traceAdapter) Score(context.Context, string, string) (map[string]any, error) {
	return map[string]any{"n_passed": 1, "n_criteria": 1, "all_pass": true}, nil
}

// stagePlan captures the attempt-1 and optional attempt-2 outcomes extracted from a Quint trace.
type stagePlan struct {
	Label               string
	StageAttempts       int
	Tries1              int
	Tries2              int
	Attempt1Input       int
	Attempt1Rejected    int // -1 means OutEmpty when StageAttempts == 2; 11 means OutInvalid(11); 12 means OutOffSurface(12)
	Attempt2Input       int
	FallbackTree        int
	ResultTree          int
	KeptBase            bool
	FellBack            bool
	ExecutionFailed     bool
	TotalTransportCalls int
}

type scriptedTraceChannel struct {
	plans map[string]stagePlan

	mu                 sync.Mutex
	calls              []proposer.Reply
	observedInputByTry map[string]int
	tempDirs           []string
}

func (c *scriptedTraceChannel) Calls() []proposer.Reply {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.calls)
}

func (c *scriptedTraceChannel) cleanup() {
	c.mu.Lock()
	dirs := slices.Clone(c.tempDirs)
	c.tempDirs = nil
	c.mu.Unlock()
	for _, d := range dirs {
		_ = os.RemoveAll(d)
	}
}

func (c *scriptedTraceChannel) Call(_ context.Context, req proposer.CallRequest) (proposer.Reply, error) {
	baseLbl, trySuffix, ok := strings.Cut(req.Label, ".a")
	if !ok {
		return proposer.Reply{}, fmt.Errorf("unexpected trace call label %q", req.Label)
	}
	tryNum, err := strconv.Atoi(trySuffix)
	if err != nil {
		return proposer.Reply{}, err
	}
	plan, exists := c.plans[baseLbl]
	if !exists {
		return proposer.Reply{}, fmt.Errorf("missing stagePlan for %q", baseLbl)
	}

	// Record which tree-<id> arrived in context/harness/system.md for carry-over verification!
	inSys, _ := os.ReadFile(filepath.Join(req.ContextDir, "harness", "system.md"))
	inID := parseTreeID(string(inSys))
	c.mu.Lock()
	c.observedInputByTry[req.Label] = inID
	c.mu.Unlock()

	tries := plan.Tries1
	if tryNum == 2 {
		tries = plan.Tries2
	}
	isFinalAttempt := tryNum == plan.StageAttempts

	if isFinalAttempt && plan.ExecutionFailed {
		errTries := max(1, tries)
		pe := &proposer.Error{Message: "simulated transport failure", Attempts: errTries}
		c.mu.Lock()
		c.calls = append(c.calls, proposer.Reply{Label: req.Label, OK: false, Attempts: errTries, Error: pe.Message})
		c.mu.Unlock()
		return proposer.Reply{}, pe
	}

	ws, err := os.MkdirTemp("", "h2-qnt-ws-")
	if err != nil {
		return proposer.Reply{}, err
	}
	c.mu.Lock()
	c.tempDirs = append(c.tempDirs, ws)
	c.mu.Unlock()
	if err := fsx.CopyTree(filepath.Join(req.ContextDir, "harness"), ws, nil); err != nil {
		return proposer.Reply{}, err
	}

	if !isFinalAttempt {
		// Attempt 1 was rejected (and did not fail transport, since StageAttempts == 2).
		switch plan.Attempt1Rejected {
		case -1:
			// OutEmpty: delete all files in harvested harness workspace.
			entries, _ := os.ReadDir(ws)
			for _, e := range entries {
				_ = os.RemoveAll(filepath.Join(ws, e.Name()))
			}
		case 12:
			// OutOffSurface(12): write system.md = tree-12 plus an off-surface file.
			_ = os.WriteFile(filepath.Join(ws, "system.md"), []byte("tree-12"), 0o644)
			_ = os.WriteFile(filepath.Join(ws, "off_surface.txt"), []byte("bad"), 0o644)
		default:
			// OutInvalid(11): write system.md = tree-11 (rejected by ValidateTree).
			_ = os.WriteFile(filepath.Join(ws, "system.md"), []byte(fmt.Sprintf("tree-%d", plan.Attempt1Rejected)), 0o644)
		}
	} else if plan.FellBack {
		// Attempt 2 also failed validation/surface/empty (non-transport fallback).
		_ = os.WriteFile(filepath.Join(ws, "system.md"), []byte("tree-11"), 0o644)
	} else if !plan.KeptBase {
		// Accepted new tree (`OutValid(resultTree)`).
		_ = os.WriteFile(filepath.Join(ws, "system.md"), []byte(fmt.Sprintf("tree-%d", plan.ResultTree)), 0o644)
	} else {
		// OutKeptBase: ensure harvested workspace equals fallbackTree (`tree-<fallback>`),
		// even if attempt 1 carried over a rejected edit into context/harness/!
		for _, ao := range tree.AgySurface().AlwaysOn {
			_ = os.WriteFile(filepath.Join(ws, ao), nil, 0o644)
		}
		_ = os.WriteFile(filepath.Join(ws, "system.md"), []byte(fmt.Sprintf("tree-%d", plan.FallbackTree)), 0o644)
	}

	rep := proposer.Reply{
		Label:         req.Label,
		Text:          fmt.Sprintf("<notes>trace %s</notes>", req.Label),
		OK:            true,
		Cached:        tries == 0,
		Attempts:      tries,
		Channel:       "quint-trace",
		WorkspacePath: ws,
	}
	c.mu.Lock()
	c.calls = append(c.calls, rep)
	c.mu.Unlock()
	return rep, nil
}

func parseTreeID(s string) int {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "tree-") {
		return -999
	}
	n, err := strconv.Atoi(strings.TrimPrefix(s, "tree-"))
	if err != nil {
		return -999
	}
	return n
}

func TestQuintITFTracesConformance(t *testing.T) {
	t.Parallel()

	traceDir := filepath.Join("..", "..", "spec", "quint", "traces")
	traceFiles, err := filepath.Glob(filepath.Join(traceDir, "*.itf.json"))
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(traceFiles)
	if len(traceFiles) == 0 {
		t.Skipf("no generated Quint ITF traces in %s (gitignored); generate locally to replay", traceDir)
	}
	if len(traceFiles) < 100 {
		t.Fatalf("expected >= 100 Quint ITF traces in %s, found %d", traceDir, len(traceFiles))
	}
	if testing.Short() && len(traceFiles) > 24 {
		// Sample 8 traces per k in {1, 2, 3} under -short; full `go test` replays all 200.
		var sampled []string
		counts := make(map[string]int)
		for _, f := range traceFiles {
			pfx := filepath.Base(f)[:2]
			if counts[pfx] < 8 {
				sampled = append(sampled, f)
				counts[pfx]++
			}
		}
		traceFiles = sampled
	}

	var (
		replayedAgg        atomic.Int64
		replayedSeq        atomic.Int64
		replayedSlotSteps  atomic.Int64
		replayedTaintSteps atomic.Int64
		replayedSchedSteps atomic.Int64
	)

	nFiles := len(traceFiles)
	t.Cleanup(func() {
		if t.Failed() {
			return
		}
		if replayedAgg.Load() == 0 || replayedSeq.Load() == 0 || replayedSlotSteps.Load() == 0 || replayedTaintSteps.Load() == 0 || replayedSchedSteps.Load() == 0 {
			t.Errorf("expected non-zero Quint subsystem replays, got agg=%d seq=%d slot=%d taint=%d sched=%d",
				replayedAgg.Load(), replayedSeq.Load(), replayedSlotSteps.Load(), replayedTaintSteps.Load(), replayedSchedSteps.Load())
			return
		}
		t.Logf("Successfully replayed %d Quint ITF files (%d agg, %d seq, %d runmark steps, %d taint/judge steps, %d schedule/library steps)",
			nFiles, replayedAgg.Load(), replayedSeq.Load(), replayedSlotSteps.Load(), replayedTaintSteps.Load(), replayedSchedSteps.Load())
	})

	for _, tf := range traceFiles {
		traceBase := filepath.Base(tf)
		t.Run(traceBase, func(t *testing.T) {
			t.Parallel()

			raw, rErr := os.ReadFile(tf)
			if rErr != nil {
				t.Fatal(rErr)
			}
			parsed, pErr := parseITFFile(raw)
			if pErr != nil {
				t.Fatalf("parse %s: %v", traceBase, pErr)
			}

			root := t.TempDir()
			ad, aErr := newTraceAdapter(root)
			if aErr != nil {
				t.Fatal(aErr)
			}
			baseViews := make([]spec.RunView, parsed.K)
			for i := 1; i <= parsed.K; i++ {
				lbl := fmt.Sprintf("base%d", i)
				rd, eErr := ad.Execute(context.Background(), "t1", "", "base/"+lbl, 0)
				if eErr != nil {
					t.Fatal(eErr)
				}
				baseViews[i-1] = spec.RunView{Label: lbl, RunID: "base/" + lbl, RunDir: rd, OK: true, Delivered: true}
			}
			baseTree := tree.Tree{
				"system.md":        "tree-0",
				"guardrails.md":    "",
				"memory.md":        "",
				"tool_guidance.md": "",
			}

			if parsed.AggDone {
				ch := &scriptedTraceChannel{
					plans:              parsed.AggPlans,
					observedInputByTry: make(map[string]int),
				}
				mr, runErr := recursion.RunParallel(context.Background(), "t1", parsed.K, baseViews, recursion.Options{
					Adapter:  ad,
					Prop:     ch,
					WorkDir:  filepath.Join(root, "agg"),
					RunIDOf:  func(lbl string) string { return "agg/" + lbl },
					BaseTree: baseTree,
				})
				ch.cleanup()
				if runErr != nil {
					t.Fatalf("%s agg RunParallel failed: %v", traceBase, runErr)
				}
				verifyModeConformance(t, traceBase, "agg", mr, ch.observedInputByTry, parsed.AggPlans, parsed.AggLedger, parsed.AggModeOK)
				replayedAgg.Add(1)
			}

			if parsed.SeqDone {
				ch := &scriptedTraceChannel{
					plans:              parsed.SeqPlans,
					observedInputByTry: make(map[string]int),
				}
				mr, runErr := recursion.RunSequential(context.Background(), "t1", parsed.K, baseViews, recursion.Options{
					Adapter:  ad,
					Prop:     ch,
					WorkDir:  filepath.Join(root, "seq"),
					RunIDOf:  func(lbl string) string { return "seq/" + lbl },
					BaseTree: baseTree,
				})
				ch.cleanup()
				if runErr != nil {
					t.Fatalf("%s seq RunSequential failed: %v", traceBase, runErr)
				}
				verifyModeConformance(t, traceBase, "seq", mr, ch.observedInputByTry, parsed.SeqPlans, parsed.SeqLedger, parsed.SeqModeOK)
				replayedSeq.Add(1)
			}

			replayedSlotSteps.Add(int64(replaySlotStates(t, traceBase, filepath.Join(root, "slot"), parsed.SlotStates)))
			replayedTaintSteps.Add(int64(replayTaintStates(t, traceBase, parsed.K, ad, filepath.Join(root, "taint"), parsed.TaintStates)))
			replayedSchedSteps.Add(int64(replaySchedStates(t, traceBase, parsed.K, filepath.Join(root, "sched"), parsed.SchedStates)))
		})
	}
}

func verifyModeConformance(
	t *testing.T,
	traceName string,
	mode string,
	mr *recursion.ModeResult,
	observedInputs map[string]int,
	plans map[string]stagePlan,
	wantLedger []itfLedgerEntry,
	wantModeOK bool,
) {
	t.Helper()
	if mr.OK() != wantModeOK {
		t.Fatalf("%s [%s]: ModeResult.OK() = %v, Quint modeOk = %v", traceName, mode, mr.OK(), wantModeOK)
	}
	for _, st := range mr.Stages {
		plan := plans[st.Label]
		gotTreeID := parseTreeID(st.Tree["system.md"])
		if gotTreeID != plan.ResultTree {
			t.Fatalf("%s [%s] stage %s: resultTree = %d, want %d", traceName, mode, st.Label, gotTreeID, plan.ResultTree)
		}
		if st.FellBack != plan.FellBack || st.KeptBase != plan.KeptBase || st.ExecutionFailed != plan.ExecutionFailed {
			t.Fatalf("%s [%s] stage %s flags: got (fb=%v, kb=%v, ef=%v), want (fb=%v, kb=%v, ef=%v)",
				traceName, mode, st.Label, st.FellBack, st.KeptBase, st.ExecutionFailed,
				plan.FellBack, plan.KeptBase, plan.ExecutionFailed)
		}
		if st.Attempts != plan.TotalTransportCalls {
			t.Fatalf("%s [%s] stage %s attempts: got %d, want %d", traceName, mode, st.Label, st.Attempts, plan.TotalTransportCalls)
		}
		if gotIn1, ok := observedInputs[st.Label+".a1"]; !ok || gotIn1 != plan.Attempt1Input {
			t.Fatalf("%s [%s] stage %s attempt1Input: got %d, want %d", traceName, mode, st.Label, gotIn1, plan.Attempt1Input)
		}
		if plan.StageAttempts == 2 {
			if gotIn2, ok := observedInputs[st.Label+".a2"]; !ok || gotIn2 != plan.Attempt2Input {
				t.Fatalf("%s [%s] stage %s attempt2Input (carry-over #33): got %d, want %d", traceName, mode, st.Label, gotIn2, plan.Attempt2Input)
			}
		}
	}

	gotEntries := mr.Ledger.Entries()
	if len(gotEntries) != len(wantLedger) {
		t.Fatalf("%s [%s]: ledger len = %d, want %d", traceName, mode, len(gotEntries), len(wantLedger))
	}
	for i, want := range wantLedger {
		got := gotEntries[i]
		if string(got.Kind) != want.Kind || got.Label != want.Label || got.Attempts != want.Attempts {
			t.Fatalf("%s [%s] ledger[%d]: got (%s, %s, %d), want (%s, %s, %d)",
				traceName, mode, i, got.Kind, got.Label, got.Attempts, want.Kind, want.Label, want.Attempts)
		}
	}
}

type itfLedgerEntry struct {
	Kind     string
	Label    string
	Attempts int
}

type itfSlotState struct {
	MarkerPresent     bool
	MarkerVersion     int
	MarkerHarnessFP   int
	MarkerInputsFP    int
	LiveHarnessFP     int
	LiveInputsFP      int
	ArtifactPresent   bool
	InFlightCrash     bool
	LastReuseDecision bool
}

type itfTaintState struct {
	SelectionGen    int
	SelectionDone   bool
	SelectionOK     bool
	JudgedGen       int
	TripwireTripped bool
}

type itfLibEntry struct {
	OriginDom  int
	OriginMode string
	OriginTask int
}

type itfSelRec struct {
	OK            bool
	Fallback      bool
	Trivial       bool
	ChosenLabel   string
	ChosenTreeFP  int
	HasExperience bool
}

type itfTaskSummary struct {
	Status             string
	RecordedInputsFP   int
	LiveInputsFP       int
	AggModeOK          bool
	SeqModeOK          bool
	AggSel             itfSelRec
	SeqSel             itfSelRec
	AggLiveHarnessFP   int
	SeqLiveHarnessFP   int
	AggArtifactOK      bool
	SeqArtifactOK      bool
	WasSkippedOnResume bool
}

type itfSchedState struct {
	CrashesUsed int
	DomCursor   map[int]int
	DomStep     map[int]string
	LibAgg      map[int][]itfLibEntry
	LibSeq      map[int][]itfLibEntry
	ObservedAgg map[int][]itfLibEntry
	ObservedSeq map[int][]itfLibEntry
	ObservedT   map[int]int
	Summaries   map[int]map[int]itfTaskSummary
}

type parsedTrace struct {
	K           int
	AggDone     bool
	AggModeOK   bool
	AggPlans    map[string]stagePlan
	AggLedger   []itfLedgerEntry
	SeqDone     bool
	SeqModeOK   bool
	SeqPlans    map[string]stagePlan
	SeqLedger   []itfLedgerEntry
	SlotStates  []itfSlotState
	TaintStates []itfTaintState
	SchedStates []itfSchedState
}

func parseITFFile(raw []byte) (parsedTrace, error) {
	var doc struct {
		Vars   []string         `json:"vars"`
		States []map[string]any `json:"states"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return parsedTrace{}, err
	}
	if len(doc.States) == 0 {
		return parsedTrace{}, errors.New("empty states in ITF trace")
	}

	var aggVar, seqVar, schedVar, slotVar, taintVar string
	kVal := 1
	for _, v := range doc.Vars {
		switch {
		case strings.HasSuffix(v, "::aggSt"):
			aggVar = v
		case strings.HasSuffix(v, "::seqSt"):
			seqVar = v
		case strings.HasSuffix(v, "::schedSt"):
			schedVar = v
		case strings.HasSuffix(v, "::slotSt"):
			slotVar = v
		case strings.HasSuffix(v, "::taintSt"):
			taintVar = v
		}
		if strings.HasPrefix(v, "harness2_k") {
			seg, _, _ := strings.Cut(strings.TrimPrefix(v, "harness2_k"), "::")
			if parsedK, err := strconv.Atoi(seg); err == nil {
				kVal = parsedK
			}
		}
	}

	out := parsedTrace{
		K:        kVal,
		AggPlans: make(map[string]stagePlan),
		SeqPlans: make(map[string]stagePlan),
	}

	tries1Agg := make(map[string]int)
	tries1Seq := make(map[string]int)

	for _, st := range doc.States {
		if aggObj, ok := st[aggVar].(map[string]any); ok {
			scanITFStageMap(aggObj["candStages"], tries1Agg, out.AggPlans)
			scanITFStageMap(aggObj["aggStages"], tries1Agg, out.AggPlans)
		}
		if seqObj, ok := st[seqVar].(map[string]any); ok {
			for _, field := range []string{"invStage", "domStage", "composeStage"} {
				if sm, okS := seqObj[field].(map[string]any); okS {
					observeITFStage(sm, tries1Seq, out.SeqPlans)
				}
			}
		}
		if slotObj, ok := st[slotVar].(map[string]any); ok {
			out.SlotStates = append(out.SlotStates, parseITFSlot(slotObj))
		}
		if taintObj, ok := st[taintVar].(map[string]any); ok {
			out.TaintStates = append(out.TaintStates, parseITFTaint(taintObj))
		}
		if schedObj, ok := st[schedVar].(map[string]any); ok {
			out.SchedStates = append(out.SchedStates, parseITFSched(schedObj))
		}
	}

	last := doc.States[len(doc.States)-1]
	if aggObj, ok := last[aggVar].(map[string]any); ok {
		if tagOf(aggObj["phase"]) == "AggDone" {
			out.AggDone = true
			out.AggModeOK, _ = aggObj["modeOk"].(bool)
			out.AggLedger = parseITFLedger(aggObj["led"])
		}
	}
	if seqObj, ok := last[seqVar].(map[string]any); ok {
		if tagOf(seqObj["phase"]) == "SeqDone" {
			out.SeqDone = true
			out.SeqModeOK, _ = seqObj["modeOk"].(bool)
			out.SeqLedger = parseITFLedger(seqObj["led"])
		}
	}
	return out, nil
}

func parseITFSlot(m map[string]any) itfSlotState {
	mk, _ := m["marker"].(map[string]any)
	present, _ := mk["present"].(bool)
	art, _ := m["artifactPresent"].(bool)
	crash, _ := m["inFlightCrash"].(bool)
	reuse, _ := m["lastReuseDecision"].(bool)
	return itfSlotState{
		MarkerPresent:     present,
		MarkerVersion:     parseBigInt(mk["version"]),
		MarkerHarnessFP:   parseBigInt(mk["harnessFp"]),
		MarkerInputsFP:    parseBigInt(mk["inputsFp"]),
		LiveHarnessFP:     parseBigInt(m["liveHarnessFp"]),
		LiveInputsFP:      parseBigInt(m["liveInputsFp"]),
		ArtifactPresent:   art,
		InFlightCrash:     crash,
		LastReuseDecision: reuse,
	}
}

func parseITFTaint(m map[string]any) itfTaintState {
	done, _ := m["selectionDone"].(bool)
	okVal, _ := m["selectionOk"].(bool)
	tripped, _ := m["tripwireTripped"].(bool)
	return itfTaintState{
		SelectionGen:    parseBigInt(m["selectionGen"]),
		SelectionDone:   done,
		SelectionOK:     okVal,
		JudgedGen:       parseBigInt(m["judgedGen"]),
		TripwireTripped: tripped,
	}
}

func parseITFSched(m map[string]any) itfSchedState {
	st := itfSchedState{
		CrashesUsed: parseBigInt(m["crashesUsed"]),
		DomCursor:   make(map[int]int),
		DomStep:     make(map[int]string),
		LibAgg:      make(map[int][]itfLibEntry),
		LibSeq:      make(map[int][]itfLibEntry),
		ObservedAgg: make(map[int][]itfLibEntry),
		ObservedSeq: make(map[int][]itfLibEntry),
		ObservedT:   make(map[int]int),
		Summaries:   make(map[int]map[int]itfTaskSummary),
	}
	for k, v := range parseITFIntMap(m["domCursor"]) {
		st.DomCursor[k] = parseBigInt(v)
	}
	for k, v := range parseITFIntMap(m["domStep"]) {
		st.DomStep[k] = tagOf(v)
	}
	for k, v := range parseITFIntMap(m["libAgg"]) {
		st.LibAgg[k] = parseITFLibSet(v)
	}
	for k, v := range parseITFIntMap(m["libSeq"]) {
		st.LibSeq[k] = parseITFLibSet(v)
	}
	for k, v := range parseITFIntMap(m["observedAggLib"]) {
		st.ObservedAgg[k] = parseITFLibSet(v)
	}
	for k, v := range parseITFIntMap(m["observedSeqLib"]) {
		st.ObservedSeq[k] = parseITFLibSet(v)
	}
	for k, v := range parseITFIntMap(m["observedTask"]) {
		st.ObservedT[k] = parseBigInt(v)
	}
	for d, domRaw := range parseITFIntMap(m["summaries"]) {
		st.Summaries[d] = make(map[int]itfTaskSummary)
		for tIdx, sumRaw := range parseITFIntMap(domRaw) {
			if sm, ok := sumRaw.(map[string]any); ok {
				st.Summaries[d][tIdx] = parseITFTaskSummary(sm)
			}
		}
	}
	return st
}

func parseITFIntMap(raw any) map[int]any {
	out := make(map[int]any)
	mObj, ok := raw.(map[string]any)
	if !ok {
		return out
	}
	pairs, ok := mObj["#map"].([]any)
	if !ok {
		return out
	}
	for _, pair := range pairs {
		kv, okP := pair.([]any)
		if !okP || len(kv) != 2 {
			continue
		}
		out[parseBigInt(kv[0])] = kv[1]
	}
	return out
}

func parseITFLibSet(raw any) []itfLibEntry {
	mObj, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	items, ok := mObj["#set"].([]any)
	if !ok {
		return nil
	}
	out := make([]itfLibEntry, 0, len(items))
	for _, item := range items {
		em, okE := item.(map[string]any)
		if !okE {
			continue
		}
		mode := "agg"
		if tagOf(em["originMode"]) == "ModeSeq" {
			mode = "seq"
		}
		out = append(out, itfLibEntry{
			OriginDom:  parseBigInt(em["originDom"]),
			OriginMode: mode,
			OriginTask: parseBigInt(em["originTask"]),
		})
	}
	slices.SortFunc(out, func(a, b itfLibEntry) int {
		if a.OriginDom != b.OriginDom {
			return a.OriginDom - b.OriginDom
		}
		if a.OriginMode != b.OriginMode {
			return strings.Compare(a.OriginMode, b.OriginMode)
		}
		return a.OriginTask - b.OriginTask
	})
	return out
}

func parseITFTaskSummary(sm map[string]any) itfTaskSummary {
	aggOK, _ := sm["aggModeOk"].(bool)
	seqOK, _ := sm["seqModeOk"].(bool)
	aggArt, _ := sm["aggArtifactOk"].(bool)
	seqArt, _ := sm["seqArtifactOk"].(bool)
	skipped, _ := sm["wasSkippedOnResume"].(bool)
	return itfTaskSummary{
		Status:             tagOf(sm["status"]),
		RecordedInputsFP:   parseBigInt(sm["recordedInputsFp"]),
		LiveInputsFP:       parseBigInt(sm["liveInputsFp"]),
		AggModeOK:          aggOK,
		SeqModeOK:          seqOK,
		AggSel:             parseITFSelRec(sm["aggSel"]),
		SeqSel:             parseITFSelRec(sm["seqSel"]),
		AggLiveHarnessFP:   parseBigInt(sm["aggLiveHarnessFp"]),
		SeqLiveHarnessFP:   parseBigInt(sm["seqLiveHarnessFp"]),
		AggArtifactOK:      aggArt,
		SeqArtifactOK:      seqArt,
		WasSkippedOnResume: skipped,
	}
}

func parseITFSelRec(raw any) itfSelRec {
	m, ok := raw.(map[string]any)
	if !ok {
		return itfSelRec{}
	}
	okVal, _ := m["ok"].(bool)
	fb, _ := m["fallback"].(bool)
	triv, _ := m["trivial"].(bool)
	exp, _ := m["hasExperience"].(bool)
	return itfSelRec{
		OK:            okVal,
		Fallback:      fb,
		Trivial:       triv,
		ChosenLabel:   parseITFLabel(m["chosenLabel"]),
		ChosenTreeFP:  parseBigInt(m["chosenTreeFp"]),
		HasExperience: exp,
	}
}

func replaySlotStates(t *testing.T, traceName, slotRoot string, states []itfSlotState) int {
	t.Helper()
	steps := 0
	for i := 1; i < len(states); i++ {
		prev, cur := states[i-1], states[i]
		if cur == prev {
			continue
		}
		steps++
		runDir := filepath.Join(slotRoot, fmt.Sprintf("step_%d_run", i))
		liveHDir := filepath.Join(slotRoot, fmt.Sprintf("step_%d_live_h", i))
		markHDir := filepath.Join(slotRoot, fmt.Sprintf("step_%d_mark_h", i))
		if err := os.MkdirAll(runDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := tree.WriteTree(tree.AgySurface(), tree.Tree{"system.md": fmt.Sprintf("h-%d", cur.LiveHarnessFP)}, liveHDir, false); err != nil {
			t.Fatal(err)
		}
		if err := tree.WriteTree(tree.AgySurface(), tree.Tree{"system.md": fmt.Sprintf("h-%d", cur.MarkerHarnessFP)}, markHDir, false); err != nil {
			t.Fatal(err)
		}

		liveInFP, err := runmark.InputsFingerprint(fmt.Sprintf("prompt-%d", cur.LiveInputsFP), "")
		if err != nil {
			t.Fatal(err)
		}
		markInFP, err := runmark.InputsFingerprint(fmt.Sprintf("prompt-%d", cur.MarkerInputsFP), "")
		if err != nil {
			t.Fatal(err)
		}

		if cur.ArtifactPresent {
			if err := os.WriteFile(filepath.Join(runDir, "out.txt"), []byte("ok\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if cur.MarkerPresent {
			markerPath, mErr := runmark.MarkComplete(runDir, "trace/slot", runmark.Options{
				HarnessDir: markHDir,
				HasInputs:  true,
				Inputs:     markInFP,
			})
			if mErr != nil {
				t.Fatal(mErr)
			}
			if cur.MarkerVersion != 1 {
				rawM, rErr := os.ReadFile(markerPath)
				if rErr != nil {
					t.Fatal(rErr)
				}
				var doc map[string]any
				if err := json.Unmarshal(rawM, &doc); err != nil {
					t.Fatal(err)
				}
				doc["version"] = cur.MarkerVersion
				mutBytes, _ := json.Marshal(doc)
				if err := os.WriteFile(markerPath, mutBytes, 0o644); err != nil {
					t.Fatal(err)
				}
			}
		}

		gotComplete := runmark.IsComplete(runDir, runmark.Options{
			HarnessDir:   liveHDir,
			MatchHarness: true,
			HasInputs:    true,
			Inputs:       liveInFP,
		})
		_, artErr := os.Stat(filepath.Join(runDir, "out.txt"))
		gotReuse := gotComplete && artErr == nil && !cur.InFlightCrash
		if gotReuse != cur.LastReuseDecision {
			t.Fatalf("%s slotSt step %d: Go runmark reuse = %v, Quint lastReuseDecision = %v (state=%+v)",
				traceName, i, gotReuse, cur.LastReuseDecision, cur)
		}
	}
	return steps
}

func replayTaintStates(
	t *testing.T,
	traceName string,
	kVal int,
	ad *traceAdapter,
	taintRoot string,
	states []itfTaintState,
) int {
	t.Helper()
	nsDir := filepath.Join(taintRoot, fmt.Sprintf("trace-agy-agg%d", kVal))
	runDir := filepath.Join(taintRoot, "chosen_run")
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runDir, "out.txt"), []byte("clean deliverable\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var cachedRows []judge.Scored
	var activeSelectedAt string
	steps := 0

	for i := 1; i < len(states); i++ {
		prev, cur := states[i-1], states[i]
		if cur == prev {
			continue
		}
		steps++

		// 1. Grader-verdict tripwire step (`buildRefinementEvidence(taintSt, Grader)`).
		if !prev.TripwireTripped && cur.TripwireTripped {
			leakedDir := filepath.Join(taintRoot, fmt.Sprintf("tripwire_%d", i))
			if err := os.MkdirAll(leakedDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(leakedDir, "rollout.md"), []byte(`{"pass_rate": 1.0}`), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := evidence.AssertNoGraderVerdicts(leakedDir); err == nil {
				t.Fatalf("%s taintSt step %d: expected AssertNoGraderVerdicts to trip on grader verdict", traceName, i)
			}
		}

		// 2. Blind selection generation advance (`buildSelectionEvidence`).
		if cur.SelectionGen > prev.SelectionGen {
			activeSelectedAt = fmt.Sprintf("2026-12-20T00:00:%03dZ", cur.SelectionGen)
			sel := selection.NewRecord("t1", "agg", kVal)
			sel.OK = cur.SelectionOK
			sel.SelectedAt = activeSelectedAt
			if cur.SelectionOK {
				sel.ChosenLabel = "agg1"
				sel.ChosenRunID = fmt.Sprintf("trace/t1/agg1-gen%d", cur.SelectionGen)
				sel.ChosenRunDir = runDir
			} else {
				sel.Error = "no candidate produced an artifact"
			}
			sumDoc := map[string]any{
				"task_id":    "t1",
				"k":          kVal,
				"selections": map[string]any{"agg": sel},
			}
			sumBytes, _ := json.MarshalIndent(sumDoc, "", "  ")
			if err := fsx.AtomicWrite(filepath.Join(nsDir, "t1", "summary.json"), sumBytes, 0o644); err != nil {
				t.Fatal(err)
			}

			// If selection failed, post-hoc judging must NOT produce a valid grade (`judgeAfterSelectionInv`).
			if !cur.SelectionOK {
				sels, cErr := judge.CollectSelections(nsDir, []string{"agg"})
				if cErr != nil {
					t.Fatal(cErr)
				}
				rows := judge.Selections(context.Background(), ad, sels, 1)
				cachedRows = judge.Merge(cachedRows, rows)
				for _, r := range cachedRows {
					if r.SelectedAt == activeSelectedAt && r.Graded() {
						t.Fatalf("%s taintSt step %d: failed selection received a valid grade", traceName, i)
					}
				}
			}
		}

		// 3. Post-hoc judge step (`runPostHocJudge`).
		if cur.JudgedGen > prev.JudgedGen {
			sels, cErr := judge.CollectSelections(nsDir, []string{"agg"})
			if cErr != nil {
				t.Fatal(cErr)
			}
			rows := judge.Selections(context.Background(), ad, sels, 1)
			cachedRows = judge.Merge(cachedRows, rows)
		}

		// Verify `hasCurrentGrade` equivalence (`cur.SelectionGen > 0 && cur.JudgedGen == cur.SelectionGen`).
		wantCurrentGrade := cur.SelectionGen > 0 && cur.JudgedGen == cur.SelectionGen
		gotCurrentGrade := len(cachedRows) == 1 && cachedRows[0].Graded() && cachedRows[0].SelectedAt == activeSelectedAt
		if gotCurrentGrade != wantCurrentGrade {
			t.Fatalf("%s taintSt step %d: Go hasCurrentGrade = %v, Quint hasCurrentGrade = %v (state=%+v, rows=%+v)",
				traceName, i, gotCurrentGrade, wantCurrentGrade, cur, cachedRows)
		}
	}
	return steps
}

type resumeProbeAdapter struct {
	*traceAdapter
	domainName string
	prompts    map[string]string
	executed   atomic.Bool
}

func (a *resumeProbeAdapter) DomainOf(string) string { return a.domainName }
func (a *resumeProbeAdapter) TaskPrompt(taskID string) string {
	return a.prompts[taskID]
}
func (a *resumeProbeAdapter) Execute(context.Context, string, string, string, int) (string, error) {
	a.executed.Store(true)
	return "", errors.New("stop after resume probe")
}

func replaySchedStates(t *testing.T, traceName string, kVal int, schedRoot string, states []itfSchedState) int {
	t.Helper()
	if len(states) < 2 {
		return 0
	}
	surf := tree.AgySurface()
	allTasks := []string{"t1", "t2", "t3"}
	libs := map[string]map[int]*library.Library{
		"agg": {
			1: library.New(filepath.Join(schedRoot, "lib", "agg"), "dom-1", surf),
			2: library.New(filepath.Join(schedRoot, "lib", "agg"), "dom-2", surf),
		},
		"seq": {
			1: library.New(filepath.Join(schedRoot, "lib", "seq"), "dom-1", surf),
			2: library.New(filepath.Join(schedRoot, "lib", "seq"), "dom-2", surf),
		},
	}

	baseAd, err := newTraceAdapter(filepath.Join(schedRoot, "adapter"))
	if err != nil {
		t.Fatal(err)
	}
	runsRoot := filepath.Join(schedRoot, "runs")
	nopProp := &proposer.MockChannel{
		Handler: func(context.Context, proposer.CallRequest, string) (string, float64, error) {
			return "", 0, errors.New("unused in resume probe")
		},
	}

	steps := 0
	for i := 1; i < len(states); i++ {
		prev, cur := states[i-1], states[i]
		changed := prev.CrashesUsed != cur.CrashesUsed
		for d := 1; d <= 2; d++ {
			if prev.DomStep[d] != cur.DomStep[d] || prev.DomCursor[d] != cur.DomCursor[d] {
				changed = true
			}
			for tIdx := 1; tIdx <= 3; tIdx++ {
				if prev.Summaries[d][tIdx] != cur.Summaries[d][tIdx] {
					changed = true
				}
			}
		}
		if !changed {
			continue
		}
		steps++

		for d := 1; d <= 2; d++ {
			pStep := prev.DomStep[d]
			cStep := cur.DomStep[d]
			tIdx := prev.DomCursor[d]
			if tIdx >= 1 && tIdx <= 3 {
				tid := fmt.Sprintf("t%d", tIdx)
				curSum := cur.Summaries[d][tIdx]

				switch {
				case pStep == "DomStepRetain" && cStep == "DomStepCheckResume":
					// Causal prefix retain before task tIdx (`schedule.py:769`).
					if err := libs["agg"][d].Retain(allTasks[:tIdx-1]); err != nil {
						t.Fatal(err)
					}
					if err := libs["seq"][d].Retain(allTasks[:tIdx-1]); err != nil {
						t.Fatal(err)
					}

				case pStep == "DomStepCheckResume" && (cStep == "DomStepRollBases" || curSum.WasSkippedOnResume):
					// Materialize on-disk task summary, chosen harnesses, and deliverables matching `prev.Summaries[d][tIdx]`
					// and verify real `schedule.RunTask` resume decision + library replay!
					prevSum := prev.Summaries[d][tIdx]
					probeRuns := filepath.Join(runsRoot, fmt.Sprintf("dom%d", d))
					livePrompt := fmt.Sprintf("prompt-fp-%d", prevSum.LiveInputsFP)
					materializeSchedSummaryForProbe(t, probeRuns, baseAd, kVal, tid, prevSum)

					probeAd := &resumeProbeAdapter{
						traceAdapter: baseAd,
						domainName:   fmt.Sprintf("dom-%d", d),
						prompts:      map[string]string{tid: livePrompt},
					}
					tr, rErr := schedule.RunTask(context.Background(), tid, kVal, schedule.TaskOptions{
						Adapter:  probeAd,
						Prop:     nopProp,
						RunsRoot: probeRuns,
						Modes:    []string{"agg", "seq"},
						Libraries: map[string]*library.Library{
							"agg": libs["agg"][d],
							"seq": libs["seq"][d],
						},
					})
					if rErr != nil {
						t.Fatalf("%s schedSt step %d dom %d task %s probe RunTask error: %v", traceName, i, d, tid, rErr)
					}
					gotSkipped := tr.Status == "skipped" && !probeAd.executed.Load()
					if gotSkipped != curSum.WasSkippedOnResume {
						t.Fatalf("%s schedSt step %d dom %d task %s: Go skipped=%v (status=%s), Quint wasSkippedOnResume=%v (prevSum=%+v)",
							traceName, i, d, tid, gotSkipped, tr.Status, curSum.WasSkippedOnResume, prevSum)
					}

				case pStep == "DomStepRunAgg" && cStep == "DomStepRunSeq":
					// Check causal observedAggLib in Quint matches Go library BEFORE agg commits its own entry!
					assertGoLibMatchesQuint(t, traceName, i, d, "agg-observed", libs["agg"][d], cur.ObservedAgg[d])
					if curSum.AggModeOK && curSum.AggSel.OK && curSum.AggSel.HasExperience {
						if _, err := libs["agg"][d].Add(tid, tree.Tree{"system.md": fmt.Sprintf("agg-%d-%d", d, tIdx)}, library.AddOptions{
							Label:      curSum.AggSel.ChosenLabel,
							Why:        "adopted in trace",
							Experience: &library.Experience{Cue: "cue", Lesson: "agg pattern", Evidence: "evidence"},
						}); err != nil {
							t.Fatal(err)
						}
					}

				case pStep == "DomStepRunSeq" && (cStep == "DomStepRetain" || cStep == "DomStepDone"):
					assertGoLibMatchesQuint(t, traceName, i, d, "seq-observed", libs["seq"][d], cur.ObservedSeq[d])
					if curSum.SeqModeOK && curSum.SeqSel.OK && curSum.SeqSel.HasExperience {
						if _, err := libs["seq"][d].Add(tid, tree.Tree{"system.md": fmt.Sprintf("seq-%d-%d", d, tIdx)}, library.AddOptions{
							Label:      curSum.SeqSel.ChosenLabel,
							Why:        "adopted in trace",
							Experience: &library.Experience{Cue: "cue", Lesson: "seq pattern", Evidence: "evidence"},
						}); err != nil {
							t.Fatal(err)
						}
					}
				}
			}

			// Verify persistent Go on-disk libraries equal Quint's libAgg[d] and libSeq[d] after every step!
			assertGoLibMatchesQuint(t, traceName, i, d, "agg", libs["agg"][d], cur.LibAgg[d])
			assertGoLibMatchesQuint(t, traceName, i, d, "seq", libs["seq"][d], cur.LibSeq[d])
		}
	}
	return steps
}

func assertGoLibMatchesQuint(
	t *testing.T,
	traceName string,
	stepIdx int,
	dom int,
	tag string,
	goLib *library.Library,
	want []itfLibEntry,
) {
	t.Helper()
	entries, err := goLib.Entries()
	if err != nil {
		t.Fatal(err)
	}
	var gotTasks []int
	for _, dir := range entries {
		n, pErr := strconv.Atoi(strings.TrimPrefix(filepath.Base(dir), "t"))
		if pErr == nil {
			gotTasks = append(gotTasks, n)
		}
	}
	slices.Sort(gotTasks)

	wantTasks := make([]int, 0, len(want))
	for _, w := range want {
		if w.OriginDom != dom {
			t.Fatalf("%s step %d dom %d [%s]: cross-domain leak in Quint set: %+v", traceName, stepIdx, dom, tag, w)
		}
		wantTasks = append(wantTasks, w.OriginTask)
	}
	slices.Sort(wantTasks)
	if !slices.Equal(gotTasks, wantTasks) {
		t.Fatalf("%s step %d dom %d [%s]: Go library tasks = %v, Quint = %v", traceName, stepIdx, dom, tag, gotTasks, wantTasks)
	}
}

func materializeSchedSummaryForProbe(
	t *testing.T,
	runsRoot string,
	ad *traceAdapter,
	kVal int,
	tid string,
	sum itfTaskSummary,
) {
	t.Helper()
	sumNS := schedule.Namespace{Benchmark: ad.Spec().Name, Substrate: "agy", Mode: "agg", K: kVal}
	sumTaskDir := sumNS.TaskDir(runsRoot, tid)
	_ = os.RemoveAll(sumTaskDir)

	if sum.Status == "StPending" {
		return
	}

	statusStr := "partial"
	switch sum.Status {
	case "StOk":
		statusStr = "ok"
	case "StBaseFailed":
		statusStr = "base-failed"
	}

	recInFP, err := runmark.InputsFingerprint(fmt.Sprintf("prompt-fp-%d", sum.RecordedInputsFP), "")
	if err != nil {
		t.Fatal(err)
	}

	writeModeArtifacts := func(mode string, liveHFP int, sel itfSelRec, artOK bool) selection.Selection {
		modeNS := schedule.Namespace{Benchmark: ad.Spec().Name, Substrate: "agy", Mode: mode, K: kVal}
		mTaskDir := modeNS.TaskDir(runsRoot, tid)
		_ = os.RemoveAll(mTaskDir)

		lbl := sel.ChosenLabel
		if lbl == "" {
			if mode == "agg" {
				lbl = "agg1"
			} else {
				lbl = fmt.Sprintf("c%d", kVal)
			}
		}

		// Write live harness directory on disk using liveHFP.
		liveHDir := filepath.Join(mTaskDir, "harnesses", lbl)
		if liveHFP >= 0 {
			if wErr := tree.WriteTree(tree.AgySurface(), tree.Tree{"system.md": fmt.Sprintf("fp-%d", liveHFP)}, liveHDir, true); wErr != nil {
				t.Fatal(wErr)
			}
		}

		// Compute recorded harness fingerprint corresponding to sel.ChosenTreeFP.
		recHFP := ""
		if sel.ChosenTreeFP >= 0 {
			tmpFPDir := filepath.Join(mTaskDir, ".tmp_rec_fp")
			if wErr := tree.WriteTree(tree.AgySurface(), tree.Tree{"system.md": fmt.Sprintf("fp-%d", sel.ChosenTreeFP)}, tmpFPDir, true); wErr != nil {
				t.Fatal(wErr)
			}
			recHFP, _ = runmark.Fingerprint(tmpFPDir)
			_ = os.RemoveAll(tmpFPDir)
		}

		runDir := filepath.Join(mTaskDir, "run_"+lbl)
		if artOK {
			if mkErr := os.MkdirAll(runDir, 0o755); mkErr != nil {
				t.Fatal(mkErr)
			}
			if wErr := os.WriteFile(filepath.Join(runDir, "out.txt"), []byte("ok\n"), 0o644); wErr != nil {
				t.Fatal(wErr)
			}
		}

		sRec := selection.NewRecord(tid, mode, kVal)
		sRec.OK = sel.OK
		sRec.Fallback = sel.Fallback
		sRec.Trivial = sel.Trivial
		sRec.ChosenLabel = lbl
		sRec.ChosenRunID = fmt.Sprintf("probe/%s/%s", tid, lbl)
		sRec.ChosenRunDir = runDir
		sRec.HarnessFP = recHFP
		if sel.HasExperience {
			sRec.Experience = &library.Experience{Cue: "cue", Lesson: mode + " exp", Evidence: "evidence"}
		}
		return sRec
	}

	// Write seq artifacts first because aggTaskDir == sumTaskDir.
	seqSel := writeModeArtifacts("seq", sum.SeqLiveHarnessFP, sum.SeqSel, sum.SeqArtifactOK)
	aggSel := writeModeArtifacts("agg", sum.AggLiveHarnessFP, sum.AggSel, sum.AggArtifactOK)

	doc := map[string]any{
		"task_id": tid,
		"k":       kVal,
		"status":  statusStr,
		"inputs":  recInFP,
		"modes": map[string]any{
			"agg": map[string]any{"ok": sum.AggModeOK},
			"seq": map[string]any{"ok": sum.SeqModeOK},
		},
		"selections": map[string]any{
			"agg": aggSel,
			"seq": seqSel,
		},
	}
	raw, _ := json.MarshalIndent(doc, "", "  ")
	if err := fsx.AtomicWrite(filepath.Join(sumTaskDir, "summary.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func scanITFStageMap(raw any, tries1 map[string]int, plans map[string]stagePlan) {
	mObj, ok := raw.(map[string]any)
	if !ok {
		return
	}
	pairs, ok := mObj["#map"].([]any)
	if !ok {
		return
	}
	for _, pair := range pairs {
		kv, okP := pair.([]any)
		if !okP || len(kv) != 2 {
			continue
		}
		if sm, okS := kv[1].(map[string]any); okS {
			observeITFStage(sm, tries1, plans)
		}
	}
}

func observeITFStage(sm map[string]any, tries1 map[string]int, plans map[string]stagePlan) {
	lbl := parseITFLabel(sm["label"])
	if lbl == "" {
		return
	}
	ph := tagOf(sm["phase"])
	switch ph {
	case "StageAttempt2":
		tries1[lbl] = parseBigInt(sm["lastTransportTries"])
	case "StageDone":
		sa := parseBigInt(sm["stageAttempts"])
		tot := parseBigInt(sm["totalTransportCalls"])
		var t1, t2 int
		if sa == 1 {
			t1 = tot
		} else {
			t1 = tries1[lbl]
			t2 = tot - t1
		}
		ef, _ := sm["executionFailed"].(bool)
		fb, _ := sm["fellBack"].(bool)
		kb, _ := sm["keptBase"].(bool)
		plans[lbl] = stagePlan{
			Label:               lbl,
			StageAttempts:       sa,
			Tries1:              t1,
			Tries2:              t2,
			Attempt1Input:       parseBigInt(sm["attempt1Input"]),
			Attempt1Rejected:    parseBigInt(sm["attempt1Rejected"]),
			Attempt2Input:       parseBigInt(sm["attempt2Input"]),
			FallbackTree:        parseBigInt(sm["fallbackTree"]),
			ResultTree:          parseBigInt(sm["resultTree"]),
			KeptBase:            kb,
			FellBack:            fb,
			ExecutionFailed:     ef,
			TotalTransportCalls: tot,
		}
	}
}

func parseITFLedger(raw any) []itfLedgerEntry {
	arr, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]itfLedgerEntry, 0, len(arr))
	for _, item := range arr {
		m, okM := item.(map[string]any)
		if !okM {
			continue
		}
		kind := string(ledger.KindRollout)
		if tagOf(m["kind"]) == "KindSession" {
			kind = string(ledger.KindSession)
		}
		out = append(out, itfLedgerEntry{
			Kind:     kind,
			Label:    parseITFLabel(m["label"]),
			Attempts: parseBigInt(m["attempts"]),
		})
	}
	return out
}

func parseITFLabel(raw any) string {
	m, ok := raw.(map[string]any)
	if !ok {
		return ""
	}
	idx := parseBigInt(m["value"])
	switch m["tag"] {
	case "LBase":
		return fmt.Sprintf("base%d", idx)
	case "LInv":
		return fmt.Sprintf("inv%d", idx)
	case "LDom":
		return fmt.Sprintf("dom%d", idx)
	case "LAgg":
		return fmt.Sprintf("agg%d", idx)
	case "LC", "LComp":
		return fmt.Sprintf("c%d", idx)
	default:
		return ""
	}
}

func tagOf(raw any) string {
	m, ok := raw.(map[string]any)
	if !ok {
		return ""
	}
	s, _ := m["tag"].(string)
	return s
}

func parseBigInt(raw any) int {
	m, ok := raw.(map[string]any)
	if !ok {
		return 0
	}
	s, _ := m["#bigint"].(string)
	n, _ := strconv.Atoi(s)
	return n
}
