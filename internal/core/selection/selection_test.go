package selection_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/bdkaizer/cine-harness2go/internal/bench"
	"github.com/bdkaizer/cine-harness2go/internal/core/proposer"
	"github.com/bdkaizer/cine-harness2go/internal/core/selection"
	"github.com/bdkaizer/cine-harness2go/internal/core/spec"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
)

type goldenAnonAndChoice struct {
	AnonIDs []struct {
		Index int    `json:"index"`
		ID    string `json:"id"`
	} `json:"anon_ids"`
	ChoiceSamples []struct {
		Reply          string  `json:"reply"`
		ExpectedChoice *string `json:"expected_choice"`
		ExpectedWhy    string  `json:"expected_why"`
	} `json:"choice_regex_samples"`
}

func TestAnonIDGoldenAndBijectionProperty(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "golden", "selection_and_labels.json"))
	if err != nil {
		t.Fatal(err)
	}
	var g goldenAnonAndChoice
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatal(err)
	}

	for _, row := range g.AnonIDs {
		if got := selection.AnonID(row.Index); got != row.ID {
			t.Fatalf("AnonID(%d) = %q, want %q", row.Index, got, row.ID)
		}
	}

	seen := make(map[string]int, 2000)
	for i := range 2000 {
		id := selection.AnonID(i)
		if id == "" {
			t.Fatalf("AnonID(%d) empty", i)
		}
		for _, r := range id {
			if r < 'A' || r > 'Z' {
				t.Fatalf("AnonID(%d) = %q contains non-upper-ASCII", i, id)
			}
		}
		if prev, dup := seen[id]; dup {
			t.Fatalf("AnonID collision: %d and %d both -> %q", prev, i, id)
		}
		seen[id] = i
	}

	// Verify golden choice regex & <why> extraction samples.
	for _, cs := range g.ChoiceSamples {
		gotChoice, ok := selection.ExtractFirstChoiceID(cs.Reply)
		gotWhy := selection.ExtractWhy(cs.Reply)
		if gotWhy != cs.ExpectedWhy {
			t.Fatalf("ExtractWhy(%q) = %q, want %q", cs.Reply, gotWhy, cs.ExpectedWhy)
		}
		if cs.ExpectedChoice == nil {
			if ok {
				t.Fatalf("expected no choice from %q, got %q", cs.Reply, gotChoice)
			}
		} else if !ok || gotChoice != *cs.ExpectedChoice {
			t.Fatalf("ExtractFirstChoiceID(%q) = (%q, %v), want %q", cs.Reply, gotChoice, ok, *cs.ExpectedChoice)
		}
	}
}

func TestAssignIDsBijectivity(t *testing.T) {
	t.Parallel()

	labels := []string{"agg1", "agg2", "agg3", "agg4", "agg5"}
	perm := []string{"agg5", "agg2", "agg1", "agg4", "agg3"}

	m1 := selection.AssignIDs(labels, "ledger-1", 5, "agg")
	m2 := selection.AssignIDs(perm, "ledger-1", 5, "agg")
	if !reflect.DeepEqual(m1, m2) {
		t.Fatalf("AssignIDs should be invariant to input order: %v vs %v", m1, m2)
	}
	if len(m1) != len(labels) {
		t.Fatalf("len(idMap) = %d, want %d", len(m1), len(labels))
	}

	var vals []string
	for i := range labels {
		v, ok := m1[selection.AnonID(i)]
		if !ok {
			t.Fatalf("missing key %s in %v", selection.AnonID(i), m1)
		}
		vals = append(vals, v)
	}
	slices.Sort(vals)
	if !reflect.DeepEqual(vals, labels) {
		t.Fatalf("AssignIDs values = %v, want %v", vals, labels)
	}
}

func TestParseChoiceNeverUnmappedAndSelectionFallback(t *testing.T) {
	t.Parallel()

	idMap := map[string]string{"A": "agg2", "B": "agg1"}
	if id, lbl, ok := selection.ParseChoice("<why>ok</why>\n```choice\nA\n```", idMap); !ok || id != "A" || lbl != "agg2" {
		t.Fatalf("unexpected valid ParseChoice: (%q, %q, %v)", id, lbl, ok)
	}
	if _, _, ok := selection.ParseChoice("```choice\nC\n```", idMap); ok {
		t.Fatalf("unmapped ID C must be rejected")
	}
	if _, _, ok := selection.ParseChoice("```choice\na\n```", idMap); ok {
		t.Fatalf("lowercase ID a must be rejected (case-sensitive)")
	}

	// Lexicographic fallback: agg10 < agg2 in finals pool; base2 preferred in mixed pool.
	if fb, ok := selection.Fallback([]string{"agg2", "agg10"}, "finals"); !ok || fb != "agg10" {
		t.Fatalf("finals Fallback = (%q, %v), want (\"agg10\", true)", fb, ok)
	}
	if fb, ok := selection.Fallback([]string{"agg1", "base2", "base1"}, "mixed"); !ok || fb != "base1" {
		t.Fatalf("mixed Fallback with base = (%q, %v), want (\"base1\", true)", fb, ok)
	}
	if _, ok := selection.Fallback([]string{"agg1", "agg2"}, "mixed"); ok {
		t.Fatalf("mixed Fallback without base must fail")
	}
}

func TestTrivialSelectionAtK1NoSelectorCallAndExperienceParse(t *testing.T) {
	t.Parallel()

	workDir := t.TempDir()
	cands := []selection.CandidateInput{
		{
			View: spec.RunView{
				Label:     "agg1",
				RunID:     "demo-agy-agg1/ledger-1/agg1",
				RunDir:    filepath.Join(workDir, "exec", "agg1"),
				OK:        true,
				Delivered: true,
			},
			DeliverableText: "Total: 85.15\n",
		},
	}

	sel, err := selection.TrivialSelection("ledger-1", 1, "agg", cands, false, workDir)
	if err != nil {
		t.Fatal(err)
	}
	if !sel.OK || !sel.Trivial || sel.ChosenLabel != "agg1" || sel.ChosenID != "A" {
		t.Fatalf("unexpected trivial selection: %+v", sel)
	}
	if _, statErr := os.Stat(filepath.Join(workDir, "selection", "agg1", "selection.json")); statErr != nil {
		t.Fatalf("selection.json not persisted: %v", statErr)
	}

	// NO_ENTRY reflection returns nil Experience while preserving <edits>.
	edits, expNo, err := selection.ParseExperience("<edits>\ncomponent: scripts/summarize.py\n</edits>\nNO_ENTRY")
	if err != nil || expNo != nil || edits == "" {
		t.Fatalf("expected NO_ENTRY -> nil exp with edits, got (%q, %+v, %v)", edits, expNo, err)
	}

	// Valid reflection parses cue/lesson/evidence/confidence.
	reply := "<edits>\ncomponent: system.md\n</edits>\n<experience>\nheader without colon\ncue: signed amounts\nlesson: keep negative signs in scripts/summarize.py\nevidence: inv1 vs base1\nconfidence: high\n</experience>"
	_, expOK, err := selection.ParseExperience(reply)
	if err != nil || expOK == nil || expOK.Cue != "signed amounts" {
		t.Fatalf("valid reflection failed: %+v, err=%v", expOK, err)
	}

	// Incomplete reflection (missing evidence) returns nil experience.
	if _, incExp, incErr := selection.ParseExperience("<experience>\ncue: x\nlesson: y\n</experience>"); incErr != nil || incExp != nil {
		t.Fatalf("incomplete experience should be nil: (%+v, %v)", incExp, incErr)
	}

	// H1: prose quoting `"pass_rate"` inside <edits> must be accepted just like Python selection.py:504,
	// while an unquoted grader marker (`deterministic_eval_result`) inside <experience> is blocked.
	if _, qExp, qErr := selection.ParseExperience(`<edits>
fixed the "pass_rate" column parser
</edits>
<experience>
cue: parsing CSV headers
lesson: quote headers in scripts/summarize.py
evidence: inv1 vs base1
</experience>`); qErr != nil || qExp == nil {
		t.Fatalf("expected quoted pass_rate in <edits> prose to be accepted (H1), got (%+v, %v)", qExp, qErr)
	}
	if _, _, leakErr := selection.ParseExperience(`<experience>
cue: x
lesson: deterministic_eval_result = 1.0
evidence: z
</experience>`); leakErr == nil {
		t.Fatalf("expected grader verdict marker in experience to be rejected")
	}

	// L1: ExtractWhy clips at 2000 runes without splitting a multi-byte UTF-8 rune.
	longUTF8Why := "<why>" + strings.Repeat("a", 1999) + "é" + strings.Repeat("b", 50) + "</why>"
	gotWhy := selection.ExtractWhy(longUTF8Why)
	if !utf8.ValidString(gotWhy) || len([]rune(gotWhy)) != 2000 {
		t.Fatalf("ExtractWhy split UTF-8 rune or wrong rune len: valid=%v runes=%d", utf8.ValidString(gotWhy), len([]rune(gotWhy)))
	}
}

func TestPoolBuildPoolAndEdgeCases(t *testing.T) {
	t.Parallel()

	if got := selection.AnonID(-1); got != "" {
		t.Fatalf("AnonID(-1) = %q, want empty", got)
	}
	if _, ok := selection.Fallback(nil, "finals"); ok {
		t.Fatalf("Fallback(nil) must return false")
	}

	rollouts := map[string]spec.RunView{
		"base1": {Label: "base1"},
		"agg1":  {Label: "agg1"},
		"agg2":  {Label: "agg2"},
		"c1":    {Label: "c1"},
	}
	aggPool := selection.Pool("agg", 2, rollouts)
	if len(aggPool) != 2 || aggPool[0].Label != "agg1" || aggPool[1].Label != "agg2" {
		t.Fatalf("unexpected agg Pool: %+v", aggPool)
	}
	seqPool := selection.Pool("seq", 2, rollouts)
	if len(seqPool) != 1 || seqPool[0].Label != "c1" {
		t.Fatalf("unexpected seq Pool: %+v", seqPool)
	}

	// State-deliverable fallback promotes non-blank trajectories when no file deliverable exists.
	cands := []selection.CandidateInput{
		{View: spec.RunView{Label: "agg1", OK: false, Delivered: false}},
		{View: spec.RunView{Label: "agg2", OK: true, Delivered: true}, DeliverableErr: "corrupt output", TrajectoryErr: "broken log"},
		{View: spec.RunView{Label: "agg3", OK: true, Delivered: true}, DeliverableText: "   ", TrajectoryText: "(no trajectory)"},
		{View: spec.RunView{Label: "agg4", OK: true, Delivered: false}, TrajectoryText: "[ACTION] updated db"},
	}
	built := selection.BuildPool(cands, true)
	if built.Evidence != selection.EvidenceTrajectory || len(built.Pool) != 1 || built.Pool[0].Label != "agg4" {
		t.Fatalf("expected trajectory fallback onto agg4, got %+v", built)
	}

	// TrivialSelection edge cases: >1 candidate error, 0 deliverable candidates, and unwritable path.
	if _, err := selection.TrivialSelection("t1", 1, "agg", cands[:2], false, t.TempDir()); err == nil {
		t.Fatalf("expected >1 candidate error in TrivialSelection")
	}
	emptySel, err := selection.TrivialSelection("t1", 1, "agg", cands[:1], false, t.TempDir())
	if err != nil || emptySel.OK || emptySel.Error == "" {
		t.Fatalf("expected non-OK empty TrivialSelection, got (%+v, %v)", emptySel, err)
	}

	// Persist error handling when target root is blocked by an existing regular file.
	blocker := filepath.Join(t.TempDir(), "file_not_dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := selection.NewRecord("t1", "agg", 1)
	rec.OK = true
	selection.Persist(&rec, filepath.Join(blocker, "sub"), "/tmp/run")
	if rec.OK || rec.Error == "" {
		t.Fatalf("expected Persist on blocked path to mark OK=false, got %+v", rec)
	}
}

type stubSelSubstrate struct{}

func (stubSelSubstrate) Name() string              { return "agy" }
func (stubSelSubstrate) Surface() tree.SurfaceSpec { return tree.AgySurface() }

type stubSelAdapter struct {
	leakGlobs   []string
	assetsByDir map[string][]string
}

func (a *stubSelAdapter) Spec() spec.BenchSpec {
	return spec.BenchSpec{
		Name:        "demo",
		InstallMode: spec.InstallAgyWorkspace,
		LeakGlobs:   a.leakGlobs,
	}
}
func (a *stubSelAdapter) Substrate() bench.SubstrateLike { return stubSelSubstrate{} }
func (a *stubSelAdapter) Tasks(string) ([]string, error) { return []string{"t1"}, nil }
func (a *stubSelAdapter) DomainOf(string) string         { return "finance" }
func (a *stubSelAdapter) TaskPrompt(string) string       { return "Reconcile." }
func (a *stubSelAdapter) Execute(context.Context, string, string, string, int) (string, error) {
	return "", nil
}
func (a *stubSelAdapter) Delivered(string) bool                  { return true }
func (a *stubSelAdapter) Trajectory(string, int) (string, error) { return "[ACTION] ok", nil }
func (a *stubSelAdapter) DeliverableText(string) (string, error) { return "Total: 10", nil }
func (a *stubSelAdapter) BaseHarness() string                    { return "" }
func (a *stubSelAdapter) ValidateTree(tree.Tree) error           { return nil }
func (a *stubSelAdapter) Score(context.Context, string, string) (map[string]any, error) {
	return nil, nil
}
func (a *stubSelAdapter) DeliverableAssets(runDir string) []string { return a.assetsByDir[runDir] }
func (a *stubSelAdapter) DeliverableAssetsReferenceOnly() bool     { return false }
func (a *stubSelAdapter) DeliverableAssetsNote([]string) string    { return "" }
func (a *stubSelAdapter) DeliverableAssetsLine(string) string      { return "" }

func TestRunSelectionRejectsEscapingOrLeakingDeliverableAssets(t *testing.T) {
	t.Parallel()

	prop := &proposer.MockChannel{
		Handler: func(_ context.Context, _ proposer.CallRequest, _ string) (string, float64, error) {
			return "<why>ok</why>\n```choice\nA\n```", 0, nil
		},
	}

	// 1. Directory-scoped LeakGlobs ("expected/**") must block runDir/expected/gold.xlsx
	// before basename copying flattens it to candidates/<anon>/gold.xlsx.
	runDir1 := t.TempDir()
	runDir2 := t.TempDir()
	if err := os.MkdirAll(filepath.Join(runDir1, "expected"), 0o755); err != nil {
		t.Fatal(err)
	}
	leaked := filepath.Join(runDir1, "expected", "gold.xlsx")
	if err := os.WriteFile(leaked, []byte("SECRET"), 0o644); err != nil {
		t.Fatal(err)
	}
	adLeak := &stubSelAdapter{
		leakGlobs:   []string{"expected/**"},
		assetsByDir: map[string][]string{runDir1: {leaked}},
	}
	if _, err := selection.RunSelection(
		context.Background(),
		"t1",
		2,
		"agg",
		[]spec.RunView{
			{Label: "agg1", RunDir: runDir1, OK: true, Delivered: true},
			{Label: "agg2", RunDir: runDir2, OK: true, Delivered: true},
		},
		adLeak,
		prop,
		t.TempDir(),
		selection.RunOptions{PoolKind: "finals"},
	); err == nil {
		t.Fatalf("expected RunSelection to reject LeakGlobs-matching DeliverableAssets path")
	}

	// 2. Outside-runDir DeliverableAssets path must be rejected.
	outside := filepath.Join(t.TempDir(), "outside.xlsx")
	if err := os.WriteFile(outside, []byte("OUTSIDE"), 0o644); err != nil {
		t.Fatal(err)
	}
	adEscape := &stubSelAdapter{
		leakGlobs:   []string{"expected/**"},
		assetsByDir: map[string][]string{runDir1: {outside}},
	}
	if _, err := selection.RunSelection(
		context.Background(),
		"t1",
		2,
		"agg",
		[]spec.RunView{
			{Label: "agg1", RunDir: runDir1, OK: true, Delivered: true},
			{Label: "agg2", RunDir: runDir2, OK: true, Delivered: true},
		},
		adEscape,
		prop,
		t.TempDir(),
		selection.RunOptions{PoolKind: "finals"},
	); err == nil {
		t.Fatalf("expected RunSelection to reject outside-runDir DeliverableAssets path")
	}
}
