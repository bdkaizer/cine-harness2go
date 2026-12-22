package evidence_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bdkaizer/cine-harness2go/internal/bench"
	"github.com/bdkaizer/cine-harness2go/internal/core/evidence"
	"github.com/bdkaizer/cine-harness2go/internal/core/spec"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
)

type stubSubstrate struct{}

func (stubSubstrate) Name() string              { return "agy" }
func (stubSubstrate) Surface() tree.SurfaceSpec { return tree.AgySurface() }

type stubAdapter struct {
	bs        spec.BenchSpec
	srcDir    string
	baseDir   string
	trajByDir map[string]string
	delByDir  map[string]string
	listing   []string
}

func (a *stubAdapter) Spec() spec.BenchSpec           { return a.bs }
func (a *stubAdapter) Substrate() bench.SubstrateLike { return stubSubstrate{} }
func (a *stubAdapter) Tasks(string) ([]string, error) { return []string{"t1"}, nil }
func (a *stubAdapter) DomainOf(string) string         { return "finance" }
func (a *stubAdapter) TaskPrompt(string) string       { return "Reconcile ledger." }
func (a *stubAdapter) TaskFiles(string) string        { return a.srcDir }
func (a *stubAdapter) Execute(context.Context, string, string, string, int) (string, error) {
	return "", nil
}
func (a *stubAdapter) Delivered(runDir string) bool { return a.delByDir[runDir] != "" }
func (a *stubAdapter) Trajectory(runDir string, _ int) (string, error) {
	if txt, ok := a.trajByDir[runDir]; ok {
		return txt, nil
	}
	return "", errors.New("missing trajectory")
}
func (a *stubAdapter) DeliverableText(runDir string) (string, error) {
	return a.delByDir[runDir], nil
}
func (a *stubAdapter) DeliverableListing(string) ([]string, error) {
	return a.listing, nil
}
func (a *stubAdapter) BaseHarness() string          { return a.baseDir }
func (a *stubAdapter) ValidateTree(tree.Tree) error { return nil }
func (a *stubAdapter) Score(context.Context, string, string) (map[string]any, error) {
	return nil, nil
}

func TestEvidenceBuildLeakFilterAndVerdictTripwire(t *testing.T) {
	t.Parallel()

	srcDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(srcDir, "ledger.csv"), []byte("amount\n10\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(srcDir, "answers"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "answers", "rubric.json"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}

	hBase := t.TempDir()
	if err := tree.WriteTree(tree.AgySurface(), tree.Tree{"system.md": "v1\n"}, hBase, false); err != nil {
		t.Fatal(err)
	}
	hCand := t.TempDir()
	if err := tree.WriteTree(tree.AgySurface(), tree.Tree{"system.md": "v2\n"}, hCand, false); err != nil {
		t.Fatal(err)
	}

	libDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(libDir, "INDEX.md"), []byte("# Library\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ad := &stubAdapter{
		bs: spec.BenchSpec{
			Name:        "demo",
			InstallMode: spec.InstallAgyWorkspace,
			Channels: map[string]spec.ChannelSpec{
				"proposer": {Kind: "agy", Model: "gemini-4-neon-high"},
				"selector": {Kind: "agy", Model: "gemini-4-neon-high"},
			},
			LeakGlobs:            []string{"answers/*", "expected.txt"},
			ProposerDeliverables: spec.DeliverablesContents,
			ObsTrunc:             50000,
		},
		srcDir:    srcDir,
		baseDir:   hBase,
		trajByDir: map[string]string{"/run/b1": "[ACTION] read\n", "/run/inv1": "[ACTION] check\n"},
		delByDir:  map[string]string{"/run/b1": "Total: 10\n", "/run/inv1": "Total: 10.00\n"},
	}

	dest := filepath.Join(t.TempDir(), "ctx")
	rvCand := spec.RunView{Label: "inv1", RunDir: "/run/inv1", OK: true, Delivered: true}
	ct, err := evidence.Build(
		dest,
		ad,
		"t1",
		[]spec.RunView{{Label: "base1", RunDir: "/run/b1", OK: true, Delivered: true}},
		evidence.BuildOptions{
			HarnessDir: hBase,
			LibraryDir: libDir,
			Pool:       []evidence.PoolItem{{Label: "inv1", HarnessDir: hCand, Rollout: &rvCand}},
			Decisions:  map[string]string{"inv1": "Added precision rule."},
		},
	)
	if err != nil {
		t.Fatalf("evidence.Build failed: %v", err)
	}
	if ct.SourceFiles != 1 || !ct.Library || len(ct.Pool) != 1 || ct.Decisions != 1 {
		t.Fatalf("unexpected ContextTree summary: %+v", ct)
	}
	if _, err := os.Stat(filepath.Join(dest, "source", "answers", "rubric.json")); !os.IsNotExist(err) {
		t.Fatalf("answer-key file leaked into context/source/")
	}
	diffBytes, err := os.ReadFile(filepath.Join(dest, "pool", "inv1", "harness.diff"))
	if err != nil || !strings.Contains(string(diffBytes), "+v2") {
		t.Fatalf("expected unified diff in pool/inv1/harness.diff, got (%q, %v)", string(diffBytes), err)
	}
	m := evidence.Mission(ct, "Improve invariants.")
	if !strings.Contains(m, "context/pool/") || !strings.Contains(m, "context/library/") {
		t.Fatalf("Mission missing dynamic layout sections:\n%s", m)
	}

	// Names-only mode withholds deliverable bodies and writes INDEX.md.
	ad.bs.ProposerDeliverables = spec.DeliverablesNames
	ad.listing = []string{"report.md"}
	namesDest := filepath.Join(t.TempDir(), "ctx_names")
	ctNames, err := evidence.Build(
		namesDest,
		ad,
		"t1",
		[]spec.RunView{{Label: "base1", RunDir: "/run/b1", OK: true, Delivered: true}},
		evidence.BuildOptions{},
	)
	if err != nil || ctNames.DeliverablesMode != spec.DeliverablesNames {
		t.Fatalf("names-only Build failed: (%+v, %v)", ctNames, err)
	}
	idxRaw, err := os.ReadFile(filepath.Join(namesDest, "deliverables", "base1", "INDEX.md"))
	if err != nil || !strings.Contains(string(idxRaw), "CONTENTS ARE WITHHELD") {
		t.Fatalf("expected withheld note in names-only INDEX.md, got (%q, %v)", string(idxRaw), err)
	}

	// Grader verdict leak inside trajectory must trip AssertNoGraderVerdicts.
	ad.bs.ProposerDeliverables = spec.DeliverablesContents
	ad.trajByDir["/run/b1"] = `[OBSERVATION] {"pass_rate": 1.0}`
	if _, err := evidence.Build(
		filepath.Join(t.TempDir(), "ctx_leak"),
		ad,
		"t1",
		[]spec.RunView{{Label: "base1", RunDir: "/run/b1", OK: true}},
		evidence.BuildOptions{},
	); err == nil {
		t.Fatalf("expected grader verdict leak in trajectory to be rejected")
	}

	// Zero renderable trajectories must error rather than adapting on nothing.
	ad.trajByDir = map[string]string{}
	if _, err := evidence.Build(
		filepath.Join(t.TempDir(), "ctx_notraj"),
		ad,
		"t1",
		[]spec.RunView{{Label: "base1", RunDir: "/run/missing", OK: false}},
		evidence.BuildOptions{},
	); err == nil || !strings.Contains(err.Error(), "no trajectory could be rendered") {
		t.Fatalf("expected all-unrenderable rollouts to fail, got %v", err)
	}
}

type richArtifactAdapter struct {
	*stubAdapter
	filesByDir  map[string]map[string]string
	imagesByDir map[string][]string
	assetsByDir map[string][]string
}

func (a *richArtifactAdapter) DeliverableFiles(runDir string) (map[string]string, error) {
	return a.filesByDir[runDir], nil
}

func (a *richArtifactAdapter) DeliverableImages(runDir string) []string {
	return a.imagesByDir[runDir]
}

func (a *richArtifactAdapter) DeliverableAssets(runDir string) []string {
	return a.assetsByDir[runDir]
}

func (a *richArtifactAdapter) DeliverableAssetsReferenceOnly() bool  { return false }
func (a *richArtifactAdapter) DeliverableAssetsNote([]string) string { return "" }
func (a *richArtifactAdapter) DeliverableAssetsLine(string) string   { return "" }

func TestFnmatchGoldenParityViaAssertNoLeakPaths(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "golden", "fnmatch.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Cases []struct {
			Pattern string `json:"pattern"`
			Name    string `json:"name"`
			Matched bool   `json:"matched"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	for _, tc := range doc.Cases {
		if got := evidence.Fnmatch(tc.Pattern, tc.Name); got != tc.Matched {
			t.Fatalf("Fnmatch(%q, %q) = %v, want %v", tc.Pattern, tc.Name, got, tc.Matched)
		}
		// Materialize single-file root for exact top-level pattern tests that don't rely on `*/pat` suffix matching.
		if strings.Contains(tc.Name, "/") && !strings.Contains(tc.Pattern, "/") && tc.Matched == false {
			// AssertNoLeakPaths intentionally also checks `*/pat` at any directory depth.
			continue
		}
		root := t.TempDir()
		full := filepath.Join(root, filepath.FromSlash(tc.Name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		gotErr := evidence.AssertNoLeakPaths(root, []string{tc.Pattern})
		gotMatch := gotErr != nil
		// Note: for patterns where Python top-level match is false, check if suffix `*/pat` explains it.
		if tc.Pattern == "answers/*" && tc.Name == "other/answers/rubric.json" {
			if !gotMatch {
				t.Fatalf("AssertNoLeakPaths should match nested %q against %q", tc.Name, tc.Pattern)
			}
			continue
		}
		if gotMatch != tc.Matched {
			t.Fatalf("pattern=%q name=%q: AssertNoLeakPaths matched=%v (err=%v), want %v", tc.Pattern, tc.Name, gotMatch, gotErr, tc.Matched)
		}
	}
}

func TestDeliverableImagesAndAssetsContainmentAndLeakGlobs(t *testing.T) {
	t.Parallel()

	newBase := func(runDir string) *richArtifactAdapter {
		return &richArtifactAdapter{
			stubAdapter: &stubAdapter{
				bs: spec.BenchSpec{
					Name:                 "demo",
					InstallMode:          spec.InstallAgyWorkspace,
					LeakGlobs:            []string{"expected/**"},
					ProposerDeliverables: spec.DeliverablesContents,
					ObsTrunc:             50000,
				},
				trajByDir: map[string]string{runDir: "[ACTION] write workbook\n"},
			},
			filesByDir: map[string]map[string]string{
				runDir: {"report.xlsx": "Sheet1: 100"},
			},
			imagesByDir: map[string][]string{},
			assetsByDir: map[string][]string{},
		}
	}

	// 1. Outside-runDir image path must be rejected (not copied by basename).
	runDir1 := t.TempDir()
	outsideFile := filepath.Join(t.TempDir(), "secret.png")
	if err := os.WriteFile(outsideFile, []byte("PNGSECRET"), 0o644); err != nil {
		t.Fatal(err)
	}
	ad1 := newBase(runDir1)
	ad1.imagesByDir[runDir1] = []string{outsideFile}
	if _, err := evidence.Build(
		filepath.Join(t.TempDir(), "ctx1"),
		ad1,
		"t1",
		[]spec.RunView{{Label: "base1", RunDir: runDir1, OK: true, Delivered: true}},
		evidence.BuildOptions{},
	); err == nil {
		t.Fatalf("expected outside-runDir DeliverableImages path to be rejected")
	}

	// 2. Symlink inside runDir escaping outside runDir must be rejected.
	runDir2 := t.TempDir()
	outsideAsset := filepath.Join(t.TempDir(), "escape.xlsx")
	if err := os.WriteFile(outsideAsset, []byte("XLSXSECRET"), 0o644); err != nil {
		t.Fatal(err)
	}
	symAsset := filepath.Join(runDir2, "book.xlsx")
	if err := os.Symlink(outsideAsset, symAsset); err != nil {
		t.Fatal(err)
	}
	ad2 := newBase(runDir2)
	ad2.assetsByDir[runDir2] = []string{symAsset}
	if _, err := evidence.Build(
		filepath.Join(t.TempDir(), "ctx2"),
		ad2,
		"t1",
		[]spec.RunView{{Label: "base1", RunDir: runDir2, OK: true, Delivered: true}},
		evidence.BuildOptions{},
	); err == nil {
		t.Fatalf("expected symlink-escaping DeliverableAssets path to be rejected")
	}

	// 3. Asset inside runDir/expected/gold.xlsx matching directory LeakGlobs ("expected/**")
	// must be rejected before basename flattening ("raw/gold.xlsx") hides its directory.
	runDir3 := t.TempDir()
	if err := os.MkdirAll(filepath.Join(runDir3, "expected"), 0o755); err != nil {
		t.Fatal(err)
	}
	leakedAsset := filepath.Join(runDir3, "expected", "gold.xlsx")
	if err := os.WriteFile(leakedAsset, []byte("ANSWERKEY"), 0o644); err != nil {
		t.Fatal(err)
	}
	ad3 := newBase(runDir3)
	ad3.assetsByDir[runDir3] = []string{leakedAsset}
	if _, err := evidence.Build(
		filepath.Join(t.TempDir(), "ctx3"),
		ad3,
		"t1",
		[]spec.RunView{{Label: "base1", RunDir: runDir3, OK: true, Delivered: true}},
		evidence.BuildOptions{},
	); err == nil {
		t.Fatalf("expected LeakGlobs-matching DeliverableAssets path to be rejected")
	}

	// 4. Valid in-runDir image and asset outside LeakGlobs must copy cleanly.
	runDir4 := t.TempDir()
	if err := os.MkdirAll(filepath.Join(runDir4, "out"), 0o755); err != nil {
		t.Fatal(err)
	}
	okImg := filepath.Join(runDir4, "out", "chart.png")
	okAsset := filepath.Join(runDir4, "out", "report.xlsx")
	if err := os.WriteFile(okImg, []byte("PNGDATA"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(okAsset, []byte("XLSXDATA"), 0o644); err != nil {
		t.Fatal(err)
	}
	ad4 := newBase(runDir4)
	ad4.imagesByDir[runDir4] = []string{okImg}
	ad4.assetsByDir[runDir4] = []string{okAsset}
	dest4 := filepath.Join(t.TempDir(), "ctx4")
	if _, err := evidence.Build(
		dest4,
		ad4,
		"t1",
		[]spec.RunView{{Label: "base1", RunDir: runDir4, OK: true, Delivered: true}},
		evidence.BuildOptions{},
	); err != nil {
		t.Fatalf("valid DeliverableImages/Assets failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest4, "deliverables", "base1", "images", "chart.png")); err != nil {
		t.Fatalf("expected copied image: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest4, "deliverables", "base1", "raw", "report.xlsx")); err != nil {
		t.Fatalf("expected copied raw asset: %v", err)
	}
}
