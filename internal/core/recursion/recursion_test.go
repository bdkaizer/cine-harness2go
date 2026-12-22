package recursion_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/bench"
	"github.com/bdkaizer/cine-harness2go/internal/core/proposer"
	"github.com/bdkaizer/cine-harness2go/internal/core/recursion"
	"github.com/bdkaizer/cine-harness2go/internal/core/spec"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
)

type stressSubstrate struct{}

func (stressSubstrate) Name() string              { return "agy" }
func (stressSubstrate) Surface() tree.SurfaceSpec { return tree.AgySurface() }

type stressAdapter struct {
	root           string
	bs             spec.BenchSpec
	rngSeed        uint64
	activeRollouts atomic.Int32
	maxRollouts    atomic.Int32
	candRollsDone  atomic.Int32
}

func newStressAdapter(t *testing.T, seed uint64) *stressAdapter {
	t.Helper()
	root := t.TempDir()
	ch := spec.ChannelSpec{Kind: "mock", Model: "stress", Effort: "high", Steps: 10, Timeout: 10}
	bs := spec.BenchSpec{
		Name:        "stress",
		RunsRoot:    filepath.Join(root, "runs"),
		InstallMode: spec.InstallAgyWorkspace,
		Prompts:     spec.BenchPrompts{Work: "audit concurrent recursion invariants"}.WithDefaults(),
		Channels:    map[string]spec.ChannelSpec{"proposer": ch, "selector": ch},
		ObsTrunc:    spec.DefaultObsTrunc,
	}.WithDefaults()
	baseDir := filepath.Join(root, "base")
	if err := tree.WriteTree(tree.AgySurface(), tree.Tree{"system.md": "base-rules"}, baseDir, false); err != nil {
		t.Fatal(err)
	}
	return &stressAdapter{root: root, bs: bs, rngSeed: seed}
}

func (a *stressAdapter) Spec() spec.BenchSpec           { return a.bs }
func (a *stressAdapter) Substrate() bench.SubstrateLike { return stressSubstrate{} }
func (a *stressAdapter) Tasks(string) ([]string, error) { return []string{"t1"}, nil }
func (a *stressAdapter) DomainOf(string) string         { return "dom1" }
func (a *stressAdapter) TaskPrompt(string) string       { return "Solve task t1." }
func (a *stressAdapter) BaseHarness() string            { return filepath.Join(a.root, "base") }
func (a *stressAdapter) ValidateTree(tree.Tree) error   { return nil }
func (a *stressAdapter) Score(context.Context, string, string) (map[string]any, error) {
	return nil, nil
}

func (a *stressAdapter) Execute(_ context.Context, _, harnessDir, runID string, _ int) (string, error) {
	cur := a.activeRollouts.Add(1)
	updateAtomicMax(&a.maxRollouts, cur)
	defer func() {
		a.activeRollouts.Add(-1)
		if strings.Contains(runID, "/inv") || strings.Contains(runID, "/dom") {
			a.candRollsDone.Add(1)
		}
	}()

	// Deterministic pseudo-random jitter derived from (rngSeed, runID) to scramble completion order.
	delayMicros := jitterMicros(a.rngSeed, "roll:"+runID)
	time.Sleep(time.Duration(delayMicros) * time.Microsecond)

	sysBody := "base"
	if harnessDir != "" {
		if b, err := os.ReadFile(filepath.Join(harnessDir, "system.md")); err == nil {
			sysBody = strings.TrimSpace(string(b))
		}
	}
	rd := filepath.Join(a.root, "exec", filepath.FromSlash(runID))
	if err := os.MkdirAll(rd, 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(rd, "out.txt"), []byte("ans:"+sysBody+"\n"), 0o644); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(rd, "traj.md"), []byte("[ACTION] run "+sysBody+"\n[OBSERVATION] ok\n"), 0o644); err != nil {
		return "", err
	}
	return rd, nil
}

func (a *stressAdapter) Delivered(runDir string) bool {
	_, err := os.Stat(filepath.Join(runDir, "out.txt"))
	return err == nil
}

func (a *stressAdapter) Trajectory(runDir string, _ int) (string, error) {
	b, err := os.ReadFile(filepath.Join(runDir, "traj.md"))
	return string(b), err
}

func (a *stressAdapter) DeliverableText(runDir string) (string, error) {
	b, err := os.ReadFile(filepath.Join(runDir, "out.txt"))
	return string(b), err
}

func updateAtomicMax(dst *atomic.Int32, val int32) {
	for {
		old := dst.Load()
		if val <= old || dst.CompareAndSwap(old, val) {
			return
		}
	}
}

func jitterMicros(seed uint64, key string) int64 {
	h := uint64(14695981039346656037) ^ seed
	for i := 0; i < len(key); i++ {
		h ^= uint64(key[i])
		h *= 1099511628211
	}
	r := rand.New(rand.NewPCG(seed, h))
	return int64(50 + r.IntN(900)) // 50..950 microseconds
}

func TestParallelDrainDeterminismPhaseBarrierAndConcurrencyCapStress(t *testing.T) {
	t.Parallel()

	const (
		iterations = 50
		k          = 2
	)

	var canonicalJSON []byte

	for iter := range iterations {
		seed := uint64(iter + 1)
		ad := newStressAdapter(t, seed)

		baseViews := make([]spec.RunView, k)
		for i := 1; i <= k; i++ {
			lbl := fmt.Sprintf("base%d", i)
			rd, err := ad.Execute(context.Background(), "t1", "", "base/"+lbl, 0)
			if err != nil {
				t.Fatal(err)
			}
			baseViews[i-1] = spec.RunView{Label: lbl, RunID: "base/" + lbl, RunDir: rd, OK: true, Delivered: true}
		}
		// Reset counters after base setup so we measure RunParallel strictly.
		ad.maxRollouts.Store(0)
		ad.candRollsDone.Store(0)

		var (
			activeProps   atomic.Int32
			maxProps      atomic.Int32
			barrierBroken atomic.Bool
		)

		prop := &proposer.MockChannel{
			Handler: func(_ context.Context, req proposer.CallRequest, workDir string) (string, float64, error) {
				cur := activeProps.Add(1)
				updateAtomicMax(&maxProps, cur)
				defer activeProps.Add(-1)

				if strings.HasPrefix(req.Label, "agg") {
					// PhaseOrdering invariant: no agg composition may start before all 2k candidate rollouts complete.
					if ad.candRollsDone.Load() != int32(2*k) {
						barrierBroken.Store(true)
					}
				}

				time.Sleep(time.Duration(jitterMicros(seed, "prop:"+req.Label)) * time.Microsecond)

				baseLbl, _, _ := strings.Cut(req.Label, ".a")
				newSys := fmt.Sprintf("edited-%s", baseLbl)
				if err := os.WriteFile(filepath.Join(workDir, "context", "harness", "system.md"), []byte(newSys), 0o644); err != nil {
					return "", 0, err
				}
				return fmt.Sprintf("<notes>decision for %s</notes>", baseLbl), 0.25, nil
			},
		}

		baseTree := tree.Tree{
			"system.md":        "base-rules",
			"guardrails.md":    "",
			"memory.md":        "",
			"tool_guidance.md": "",
		}
		mr, err := recursion.RunParallel(context.Background(), "t1", k, baseViews, recursion.Options{
			Adapter:  ad,
			Prop:     prop,
			WorkDir:  filepath.Join(t.TempDir(), "work"),
			RunIDOf:  func(lbl string) string { return "agg/" + lbl },
			BaseTree: baseTree,
		})
		if err != nil {
			t.Fatalf("iter %d RunParallel failed: %v", iter, err)
		}
		if barrierBroken.Load() {
			t.Fatalf("iter %d violated PhaseOrdering: agg stage started before all %d candidate rollouts completed", iter, 2*k)
		}
		if gotMaxP := maxProps.Load(); gotMaxP > int32(recursion.PhaseWidth) {
			t.Fatalf("iter %d violated WidthBoundAgg on proposals: max active = %d > %d", iter, gotMaxP, recursion.PhaseWidth)
		}
		if gotMaxR := ad.maxRollouts.Load(); gotMaxR > int32(recursion.PhaseWidth) {
			t.Fatalf("iter %d violated WidthBoundAgg on rollouts: max active = %d > %d", iter, gotMaxR, recursion.PhaseWidth)
		}

		snap := mr.Snapshot()
		if snap.Ledger == nil || len(snap.Ledger.Rollouts) != 4*k || len(snap.Ledger.Sessions) != 3*k {
			t.Fatalf("iter %d violated R=4k, P=3k budget identity: %+v", iter, snap.Ledger)
		}
		rawSnap, err := json.Marshal(snap)
		if err != nil {
			t.Fatal(err)
		}
		if iter == 0 {
			canonicalJSON = rawSnap
		} else if !bytes.Equal(rawSnap, canonicalJSON) {
			t.Fatalf("iter %d produced non-deterministic ModeSnapshot under out-of-order completion:\ngot:  %s\nwant: %s",
				iter, string(rawSnap), string(canonicalJSON))
		}
	}
}

func TestSequentialCheckpointInheritanceAndMonotonicPool(t *testing.T) {
	t.Parallel()

	const k = 3
	ad := newStressAdapter(t, 99)
	baseViews := make([]spec.RunView, k)
	for i := 1; i <= k; i++ {
		lbl := fmt.Sprintf("base%d", i)
		rd, err := ad.Execute(context.Background(), "t1", "", "base/"+lbl, 0)
		if err != nil {
			t.Fatal(err)
		}
		baseViews[i-1] = spec.RunView{Label: lbl, RunID: "base/" + lbl, RunDir: rd, OK: true, Delivered: true}
	}

	var mapMu sync.Mutex
	poolCountByCompose := make(map[string]int)
	baselineByStage := make(map[string]string)

	prop := &proposer.MockChannel{
		Handler: func(_ context.Context, req proposer.CallRequest, workDir string) (string, float64, error) {
			baseLbl, _, _ := strings.Cut(req.Label, ".a")
			curSys, _ := os.ReadFile(filepath.Join(workDir, "context", "harness", "system.md"))
			var poolN int
			if strings.HasPrefix(baseLbl, "c") {
				entries, _ := os.ReadDir(filepath.Join(workDir, "context", "pool"))
				poolN = len(entries)
			}
			mapMu.Lock()
			baselineByStage[req.Label] = strings.TrimSpace(string(curSys))
			if strings.HasPrefix(baseLbl, "c") {
				poolCountByCompose[baseLbl] = poolN
			}
			mapMu.Unlock()

			// Force c2 to fall back (empty reply on both tries) so round 3 must inherit c1's tree!
			if baseLbl == "c2" {
				return "", 0.1, nil
			}
			newSys := "tree-" + baseLbl
			if err := os.WriteFile(filepath.Join(workDir, "context", "harness", "system.md"), []byte(newSys), 0o644); err != nil {
				return "", 0, err
			}
			return "<notes>ok " + baseLbl + "</notes>", 0.1, nil
		},
	}

	baseTree := tree.Tree{
		"system.md":        "tree-base",
		"guardrails.md":    "",
		"memory.md":        "",
		"tool_guidance.md": "",
	}
	mr, err := recursion.RunSequential(context.Background(), "t1", k, baseViews, recursion.Options{
		Adapter:  ad,
		Prop:     prop,
		WorkDir:  filepath.Join(t.TempDir(), "seq"),
		RunIDOf:  func(lbl string) string { return "seq/" + lbl },
		BaseTree: baseTree,
	})
	if err != nil {
		t.Fatalf("RunSequential failed: %v", err)
	}
	snap := mr.Snapshot()
	if len(snap.Ledger.Rollouts) != 4*k || len(snap.Ledger.Sessions) != 3*k {
		t.Fatalf("expected R=12, P=9 at k=3, got %+v", snap.Ledger)
	}
	// EvidenceMonotone: c1 sees [inv1, dom1] (2); c2 sees 2+3=5; c3 sees 5+3=8.
	if poolCountByCompose["c1"] != 2 || poolCountByCompose["c2"] != 5 || poolCountByCompose["c3"] != 8 {
		t.Fatalf("expected monotonic pool sizes [2, 5, 8], got %+v", poolCountByCompose)
	}
	// CheckpointChain: round 1 starts from tree-base; round 2 starts from tree-c1; c2 fell back to tree-c1 so round 3 also starts from tree-c1!
	if baselineByStage["inv1.a1"] != "tree-base" || baselineByStage["inv2.a1"] != "tree-c1" || baselineByStage["inv3.a1"] != "tree-c1" {
		t.Fatalf("unexpected sequential checkpoint inheritance chain: %+v", baselineByStage)
	}
}
