// Package testfixture provides a fast, pure-Go deterministic BenchmarkAdapter
// and Proposer fixture for unit-testing core schedule, selection, library, and
// judge workflows without invoking external LLM CLIs or Python.
package testfixture

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/bdkaizer/cine-harness2go/internal/bench"
	"github.com/bdkaizer/cine-harness2go/internal/core/proposer"
	"github.com/bdkaizer/cine-harness2go/internal/core/spec"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
	"github.com/bdkaizer/cine-harness2go/internal/fsx"
)

// BaseScript is a shell script marker representing the initial buggy positive-only mode.
const BaseScript = "#!/usr/bin/env bash\n# MODE=positive_only\necho positive_only\n"

type agyFixtureSubstrate struct{}

func (agyFixtureSubstrate) Name() string              { return "agy" }
func (agyFixtureSubstrate) Surface() tree.SurfaceSpec { return tree.AgySurface() }

// Adapter implements `bench.BenchmarkAdapter` purely in Go over two signed-ledger
// tasks (`ledger-1` -> `85.15`, `ledger-2` -> `20.25`) with zero external runtimes.
type Adapter struct {
	root           string
	benchSpec      spec.BenchSpec
	executionCount atomic.Int64
	ExecuteHook    func(ctx context.Context, taskID, harnessDir, runID string, timeoutSec int) (string, error)
	ScoreHook      func(ctx context.Context, runDir, taskID string) (map[string]any, error)
}

// NewAdapter materializes `<root>/base` and `<root>/sources/{ledger-1,ledger-2}/ledger.csv`.
func NewAdapter(root string) (*Adapter, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	ch := spec.ChannelSpec{
		Kind:    "local",
		Model:   "deterministic",
		Effort:  "high",
		Steps:   120,
		Timeout: 60,
	}
	bs := spec.BenchSpec{
		Name:        "demo",
		RunsRoot:    filepath.Join(absRoot, "runs"),
		InstallMode: spec.InstallAgyWorkspace,
		Prompts: spec.BenchPrompts{
			Work: "reconcile signed amounts in a transaction ledger",
		}.WithDefaults(),
		Channels: map[string]spec.ChannelSpec{
			"proposer": ch,
			"selector": ch,
		},
		LeakGlobs: []string{"reference_answer.txt"},
		ObsTrunc:  spec.DefaultObsTrunc,
	}.WithDefaults()

	ad := &Adapter{root: absRoot, benchSpec: bs}
	surf := ad.Substrate().Surface()
	base := make(tree.Tree, len(surf.AlwaysOn)+1)
	for _, ao := range surf.AlwaysOn {
		base[ao] = ""
	}
	base["system.md"] = "Reconcile the ledger using bash scripts/summarize.sh.\n"
	base["scripts/summarize.sh"] = BaseScript
	if err := tree.WriteTree(surf, base, ad.BaseHarness(), false); err != nil {
		return nil, err
	}

	fixtures := []struct {
		taskID  string
		amounts string
	}{
		{"ledger-1", "100.25\n-20.10\n5.00\n"},
		{"ledger-2", "35.50\n-10.25\n-5.00\n"},
	}
	for _, fx := range fixtures {
		srcDir := ad.TaskFiles(fx.taskID)
		if err := os.MkdirAll(srcDir, 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(srcDir, "ledger.csv"), []byte("amount\n"+fx.amounts), 0o644); err != nil {
			return nil, err
		}
	}
	return ad, nil
}

// ExecutionCount returns the number of solver rollouts executed so far.
func (a *Adapter) ExecutionCount() int { return int(a.executionCount.Load()) }

// Spec returns the fixture BenchSpec.
func (a *Adapter) Spec() spec.BenchSpec { return a.benchSpec }

// Substrate returns the AGY fixture substrate descriptor.
func (a *Adapter) Substrate() bench.SubstrateLike { return agyFixtureSubstrate{} }

// Tasks returns `["ledger-1", "ledger-2"]`.
func (a *Adapter) Tasks(string) ([]string, error) { return []string{"ledger-1", "ledger-2"}, nil }

// DomainOf returns `"accounting"`.
func (a *Adapter) DomainOf(string) string { return "accounting" }

// TaskPrompt returns the solver instructions for reconciling `ledger.csv`.
func (a *Adapter) TaskPrompt(string) string {
	return "Sum every signed amount in ledger.csv. Return Total: with two decimal places."
}

// TaskFiles returns `<root>/sources/<taskID>`.
func (a *Adapter) TaskFiles(taskID string) string { return filepath.Join(a.root, "sources", taskID) }

// BaseHarness returns `<root>/base`.
func (a *Adapter) BaseHarness() string { return filepath.Join(a.root, "base") }

// ValidateTree enforces that `scripts/summarize.sh` remains present in harness.
func (a *Adapter) ValidateTree(harness tree.Tree) error {
	if _, ok := harness["scripts/summarize.sh"]; !ok {
		return errors.New("the local fixture requires scripts/summarize.sh")
	}
	return nil
}

// Execute runs one deterministic pure-Go ledger calculation into `<root>/executions/<runID>`.
func (a *Adapter) Execute(ctx context.Context, taskID, harnessDir, runID string, timeoutSec int) (string, error) {
	if a.ExecuteHook != nil {
		return a.ExecuteHook(ctx, taskID, harnessDir, runID, timeoutSec)
	}
	a.executionCount.Add(1)
	runDir := filepath.Join(a.root, "executions", filepath.FromSlash(runID))
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		return "", err
	}
	hDir := harnessDir
	if hDir == "" {
		hDir = a.BaseHarness()
	}
	scriptBytes, err := os.ReadFile(filepath.Join(hDir, "scripts", "summarize.sh"))
	if err != nil {
		return "", err
	}
	positiveOnly := strings.Contains(string(scriptBytes), "positive_only")
	cents, err := sumLedgerCents(filepath.Join(a.TaskFiles(taskID), "ledger.csv"), positiveOnly)
	if err != nil {
		return "", err
	}
	outStr := formatCentsTotal(cents) + "\n"
	if err := os.WriteFile(filepath.Join(runDir, "answer.txt"), []byte(outStr), 0o644); err != nil {
		return "", err
	}
	traj := "[ACTION] Run bash scripts/summarize.sh on ledger.csv\n[OBSERVATION]\n" + outStr
	if err := os.WriteFile(filepath.Join(runDir, "trajectory.md"), []byte(traj), 0o644); err != nil {
		return "", err
	}
	return runDir, nil
}

// Delivered reports whether `<runDir>/answer.txt` exists as a regular file.
func (a *Adapter) Delivered(runDir string) bool {
	st, err := os.Stat(filepath.Join(runDir, "answer.txt"))
	return err == nil && st.Mode().IsRegular()
}

// Trajectory reads `<runDir>/trajectory.md`.
func (a *Adapter) Trajectory(runDir string, _ int) (string, error) {
	raw, err := os.ReadFile(filepath.Join(runDir, "trajectory.md"))
	return string(raw), err
}

// DeliverableText reads `<runDir>/answer.txt`.
func (a *Adapter) DeliverableText(runDir string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(runDir, "answer.txt"))
	return string(raw), err
}

// DeliverableFiles exposes `{"answer.txt": <DeliverableText>}`.
func (a *Adapter) DeliverableFiles(runDir string) (map[string]string, error) {
	txt, err := a.DeliverableText(runDir)
	if err != nil {
		return nil, err
	}
	return map[string]string{"answer.txt": txt}, nil
}

// Score evaluates `<runDir>/answer.txt` against `<sources>/<taskID>/ledger.csv` post-hoc.
func (a *Adapter) Score(ctx context.Context, runDir, taskID string) (map[string]any, error) {
	if a.ScoreHook != nil {
		return a.ScoreHook(ctx, runDir, taskID)
	}
	expectedCents, err := sumLedgerCents(filepath.Join(a.TaskFiles(taskID), "ledger.csv"), false)
	if err != nil {
		return nil, err
	}
	txt, err := a.DeliverableText(runDir)
	if err != nil {
		return map[string]any{"n_passed": 0, "n_criteria": 1}, nil
	}
	passed := 0
	if strings.Contains(txt, formatCentsTotal(expectedCents)) {
		passed = 1
	}
	return map[string]any{"n_passed": passed, "n_criteria": 1}, nil
}

// Proposer implements `proposer.Channel` deterministically without external calls.
type Proposer struct {
	mu          sync.Mutex
	calls       []proposer.Reply
	tempDirs    []string
	Interceptor func(ctx context.Context, req proposer.CallRequest, next func(context.Context, proposer.CallRequest) (proposer.Reply, error)) (proposer.Reply, error)
}

// NewProposer constructs a deterministic pure-Go fixture Proposer.
func NewProposer() *Proposer { return &Proposer{} }

// Calls returns a copy of all recorded calls.
func (p *Proposer) Calls() []proposer.Reply {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.calls)
}

// Cleanup removes any temporary harvested workspace directories created during runs.
func (p *Proposer) Cleanup() {
	p.mu.Lock()
	dirs := slices.Clone(p.tempDirs)
	p.tempDirs = nil
	p.mu.Unlock()
	for _, d := range dirs {
		_ = os.RemoveAll(d)
	}
}

// Call executes one deterministic proposal, selection, or reflection turn.
func (p *Proposer) Call(ctx context.Context, req proposer.CallRequest) (proposer.Reply, error) {
	if p.Interceptor != nil {
		rep, err := p.Interceptor(ctx, req, p.defaultCall)
		p.mu.Lock()
		p.calls = append(p.calls, rep)
		p.mu.Unlock()
		return rep, err
	}
	rep, err := p.defaultCall(ctx, req)
	p.mu.Lock()
	p.calls = append(p.calls, rep)
	p.mu.Unlock()
	return rep, err
}

func (p *Proposer) defaultCall(_ context.Context, req proposer.CallRequest) (proposer.Reply, error) {
	var text, workspace string
	switch {
	case strings.HasPrefix(req.Label, "select."):
		cents, err := sumLedgerCents(filepath.Join(req.ContextDir, "source", "ledger.csv"), false)
		if err != nil {
			return proposer.Reply{}, err
		}
		want := formatCentsTotal(cents)
		entries, err := os.ReadDir(filepath.Join(req.ContextDir, "candidates"))
		if err != nil {
			return proposer.Reply{}, err
		}
		var names []string
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
				names = append(names, e.Name())
			}
		}
		slices.Sort(names)
		chosen := ""
		for _, name := range names {
			raw, rErr := os.ReadFile(filepath.Join(req.ContextDir, "candidates", name))
			if rErr == nil && strings.Contains(string(raw), want) {
				chosen = strings.TrimSuffix(name, ".md")
				break
			}
		}
		if chosen == "" {
			return proposer.Reply{}, &proposer.Error{Message: "no candidate matched expected signed total " + want, Attempts: 1}
		}
		text = fmt.Sprintf("<why>The signed total matches the source ledger.</why>\n```choice\n%s\n```", chosen)

	case strings.HasPrefix(req.Label, "experience."):
		curBytes, err1 := os.ReadFile(filepath.Join(req.ContextDir, "harness", "scripts", "summarize.sh"))
		baseBytes, err2 := os.ReadFile(filepath.Join(req.ContextDir, "base_harness", "scripts", "summarize.sh"))
		if err1 != nil || err2 != nil {
			return proposer.Reply{}, fmt.Errorf("fixture reflection read scripts: %v / %v", err1, err2)
		}
		changed := string(curBytes) != string(baseBytes)
		verdict := "no observed effect"
		if changed {
			verdict = "helped"
		}
		text = "<edits>\ncomponent: scripts/summarize.sh\ncandidates: inv1\n" +
			"change: switched from positive_only to signed sum\n" +
			"observed: the probe total included credits omitted by base\n" +
			fmt.Sprintf("verdict: %s\n</edits>\n\n", verdict)
		if changed {
			text += "<experience>\ncue: When a ledger includes credits and debits\n" +
				"lesson: Include both signs when summing in scripts/summarize.sh.\n" +
				"evidence: Removing positive_only changed the probe total to include credits.\n" +
				"confidence: high\n</experience>"
		} else {
			text += "NO_ENTRY"
		}

	default:
		wsTmp, err := os.MkdirTemp("", "harness2-fixture-ws-")
		if err != nil {
			return proposer.Reply{}, err
		}
		p.mu.Lock()
		p.tempDirs = append(p.tempDirs, wsTmp)
		p.mu.Unlock()
		if err := fsx.CopyTree(filepath.Join(req.ContextDir, "harness"), wsTmp, nil); err != nil {
			return proposer.Reply{}, err
		}
		scriptPath := filepath.Join(wsTmp, "scripts", "summarize.sh")
		raw, err := os.ReadFile(scriptPath)
		if err != nil {
			return proposer.Reply{}, err
		}
		fixed := strings.ReplaceAll(string(raw), "positive_only", "signed_all")
		if err := os.WriteFile(scriptPath, []byte(fixed), 0o755); err != nil {
			return proposer.Reply{}, err
		}
		workspace = wsTmp
		text = "<notes>Keep signed amounts.</notes>"
	}
	return proposer.Reply{
		Label:         req.Label,
		Text:          text,
		OK:            true,
		Attempts:      1,
		Channel:       "local",
		WorkspacePath: workspace,
	}, nil
}

func sumLedgerCents(csvPath string, positiveOnly bool) (int64, error) {
	f, err := os.Open(csvPath)
	if err != nil {
		return 0, err
	}
	defer func() {
		_ = f.Close()
	}()
	r := csv.NewReader(f)
	header, err := r.Read()
	if err != nil {
		return 0, err
	}
	amtIdx := slices.Index(header, "amount")
	if amtIdx < 0 {
		return 0, fmt.Errorf("fixture: missing amount column in %s", csvPath)
	}
	var totalCents int64
	for {
		row, rErr := r.Read()
		if errors.Is(rErr, io.EOF) {
			break
		}
		if rErr != nil {
			return 0, rErr
		}
		if amtIdx >= len(row) {
			continue
		}
		v, pErr := strconv.ParseFloat(strings.TrimSpace(row[amtIdx]), 64)
		if pErr != nil {
			return 0, pErr
		}
		if positiveOnly && v <= 0 {
			continue
		}
		totalCents += int64(math.Round(v * 100))
	}
	return totalCents, nil
}

func formatCentsTotal(cents int64) string {
	sign := ""
	if cents < 0 {
		sign = "-"
		cents = -cents
	}
	return fmt.Sprintf("Total: %s%d.%02d", sign, cents/100, cents%100)
}
