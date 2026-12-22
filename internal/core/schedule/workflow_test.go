package schedule_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/bdkaizer/cine-harness2go/internal/bench/testfixture"
	"github.com/bdkaizer/cine-harness2go/internal/core/library"
	"github.com/bdkaizer/cine-harness2go/internal/core/proposer"
	"github.com/bdkaizer/cine-harness2go/internal/core/recursion"
	"github.com/bdkaizer/cine-harness2go/internal/core/schedule"
	"github.com/bdkaizer/cine-harness2go/internal/core/spec"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
	"github.com/bdkaizer/cine-harness2go/internal/fsx"
	"github.com/bdkaizer/cine-harness2go/internal/quota"
)

func TestWorkflowBudgetResumeAndTamperInvalidation(t *testing.T) {
	t.Parallel()

	// Unresolved empty model must be rejected by NewAgyChannel.
	if _, err := proposer.NewAgyChannel(proposer.AgyOptions{
		Spec: spec.ChannelSpec{Kind: "agy", Model: ""},
	}); err == nil {
		t.Fatalf("expected empty model error from NewAgyChannel")
	}

	root := t.TempDir()
	ad, err := testfixture.NewAdapter(root)
	if err != nil {
		t.Fatal(err)
	}
	prop := testfixture.NewProposer()
	defer prop.Cleanup()

	tasks, err := ad.Tasks("all")
	if err != nil {
		t.Fatal(err)
	}

	runStream := func(k int, p proposer.Channel) *schedule.DomainReport {
		t.Helper()
		if p == nil {
			p = prop
		}
		rep, rErr := schedule.RunDomain(context.Background(), "accounting", tasks, k, schedule.DomainOptions{
			Adapter:     ad,
			Prop:        p,
			RunsRoot:    ad.Spec().RunsRoot,
			LibraryRoot: filepath.Join(root, "library", fmt.Sprintf("k%d", k)),
		})
		if rErr != nil {
			t.Fatalf("RunDomain(k=%d) failed: %v", k, rErr)
		}
		return rep
	}

	for _, k := range []int{1, 2} {
		rep := runStream(k, nil)
		if rep.Done != 2 || rep.Failed != 0 {
			t.Fatalf("k=%d: got (done=%d, failed=%d), want (2, 0)", k, rep.Done, rep.Failed)
		}
		for _, tid := range tasks {
			sumPath := filepath.Join(ad.Spec().RunsRoot, fmt.Sprintf("demo-agy-agg%d", k), tid, "summary.json")
			raw, rErr := os.ReadFile(sumPath)
			if rErr != nil {
				t.Fatal(rErr)
			}
			var summary map[string]any
			if err := json.Unmarshal(raw, &summary); err != nil {
				t.Fatal(err)
			}
			modesMap := summary["modes"].(map[string]any)
			selsMap := summary["selections"].(map[string]any)
			for _, mode := range []string{"agg", "seq"} {
				mObj := modesMap[mode].(map[string]any)
				led := mObj["ledger"].(map[string]any)
				gotR := int(led["R"].(float64))
				gotP := int(led["P"].(float64))
				if gotR != 4*k || gotP != 3*k {
					t.Fatalf("k=%d task=%s mode=%s: ledger (R=%d, P=%d), want (%d, %d)", k, tid, mode, gotR, gotP, 4*k, 3*k)
				}
				sel := selsMap[mode].(map[string]any)
				chosenDir := sel["chosen_run_dir"].(string)
				gotOut, dErr := ad.DeliverableText(chosenDir)
				if dErr != nil {
					t.Fatal(dErr)
				}
				wantOut := "Total: 85.15\n"
				if tid == "ledger-2" {
					wantOut = "Total: 20.25\n"
				}
				if gotOut != wantOut {
					t.Fatalf("k=%d task=%s mode=%s: deliverable = %q, want %q", k, tid, mode, gotOut, wantOut)
				}
			}
		}

		// Re-run must be a zero-execution, zero-editor-call skip across both tasks!
		execBefore := ad.ExecutionCount()
		callsBefore := len(prop.Calls())
		resumed := runStream(k, nil)
		if ad.ExecutionCount() != execBefore || len(prop.Calls()) != callsBefore {
			t.Fatalf("k=%d resume executed work: exec %d->%d, calls %d->%d",
				k, execBefore, ad.ExecutionCount(), callsBefore, len(prop.Calls()))
		}
		if resumed.Tasks[0].Status != "skipped" || resumed.Tasks[1].Status != "skipped" {
			t.Fatalf("k=%d expected [skipped, skipped], got %+v", k, resumed.Tasks)
		}
	}

	// Verify k=1 trivial selection invoked ZERO select.agg1 or select.seq1 sessions.
	for _, c := range prop.Calls() {
		if c.Label == "select.agg1" || c.Label == "select.seq1" {
			t.Fatalf("unexpected k=1 selector session call: %s", c.Label)
		}
	}

	// Tamper 1: mutate chosen seq harness on ledger-1 -> only ledger-1 re-runs!
	sumPath2 := filepath.Join(ad.Spec().RunsRoot, "demo-agy-agg2", "ledger-1", "summary.json")
	rawSum, err := os.ReadFile(sumPath2)
	if err != nil {
		t.Fatal(err)
	}
	var sumObj map[string]any
	if err := json.Unmarshal(rawSum, &sumObj); err != nil {
		t.Fatal(err)
	}
	seqChosen := sumObj["selections"].(map[string]any)["seq"].(map[string]any)["chosen_label"].(string)
	tamperHarnessFile := filepath.Join(ad.Spec().RunsRoot, "demo-agy-seq2", "ledger-1", "harnesses", seqChosen, "scripts", "summarize.sh")
	if err := os.WriteFile(tamperHarnessFile, []byte("changed after selection\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rep1 := runStream(2, nil)
	if rep1.Tasks[0].Status != "ok" || rep1.Tasks[1].Status != "skipped" {
		t.Fatalf("expected [ok, skipped] after harness tamper, got %+v", rep1.Tasks)
	}

	// Tamper 2: unlink chosen agg deliverable answer.txt on ledger-1 -> only ledger-1 re-runs!
	rawSum, err = os.ReadFile(sumPath2)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rawSum, &sumObj); err != nil {
		t.Fatal(err)
	}
	aggChosenDir := sumObj["selections"].(map[string]any)["agg"].(map[string]any)["chosen_run_dir"].(string)
	if err := os.Remove(filepath.Join(aggChosenDir, "answer.txt")); err != nil {
		t.Fatal(err)
	}
	rep2 := runStream(2, nil)
	if rep2.Tasks[0].Status != "ok" || rep2.Tasks[1].Status != "skipped" {
		t.Fatalf("expected [ok, skipped] after deliverable removal, got %+v", rep2.Tasks)
	}
}

func TestWorkflowEvidenceLeakGuardLibraryPrefixAndRetryFeedback(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	ad, err := testfixture.NewAdapter(root)
	if err != nil {
		t.Fatal(err)
	}
	// Plant an answer-key file containing a grader verdict inside task source files.
	if err := os.WriteFile(filepath.Join(ad.TaskFiles("ledger-1"), "reference_answer.txt"), []byte(`"pass_rate": 1`), 0o644); err != nil {
		t.Fatal(err)
	}

	prop := testfixture.NewProposer()
	defer prop.Cleanup()
	tasks, _ := ad.Tasks("all")

	rep, err := schedule.RunDomain(context.Background(), "accounting", tasks, 2, schedule.DomainOptions{
		Adapter:     ad,
		Prop:        prop,
		RunsRoot:    ad.Spec().RunsRoot,
		LibraryRoot: filepath.Join(root, "library", "k2"),
	})
	if err != nil || rep.Done != 2 {
		t.Fatalf("RunDomain failed: (%+v, %v)", rep, err)
	}

	seqWork := filepath.Join(ad.Spec().RunsRoot, "demo-agy-seq2", "ledger-1")
	refl := filepath.Join(seqWork, "reflection", "seq2")
	required := []string{
		"source/ledger.csv",
		"rollouts/base1.md",
		"rollouts/c2.md",
		"pool/inv1/harness.diff",
		"decisions/c1.md",
		"adoption.json",
		"base_harness/scripts/summarize.sh",
		"harness/scripts/summarize.sh",
	}
	for _, rel := range required {
		if _, stErr := os.Stat(filepath.Join(refl, filepath.FromSlash(rel))); stErr != nil {
			t.Fatalf("missing required reflection file %s: %v", rel, stErr)
		}
	}
	if _, stErr := os.Stat(filepath.Join(seqWork, "context", "inv2", "pool", "c1", "rollout.md")); stErr != nil {
		t.Fatalf("missing sequential round-2 checkpoint rollout in pool: %v", stErr)
	}

	// Leak glob must have prevented reference_answer.txt from entering anywhere in seqWork.
	walked, err := fsx.WalkFiles(seqWork, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range walked {
		if filepath.Base(rel) == "reference_answer.txt" {
			t.Fatalf("leaked reference_answer.txt into %s", rel)
		}
	}

	// Causal prefix: ledger-2's inv1 library context must contain strictly ["ledger-1"].
	libHarnesses := filepath.Join(ad.Spec().RunsRoot, "demo-agy-seq2", "ledger-2", "context", "inv1", "library", "harnesses")
	entries, err := os.ReadDir(libHarnesses)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "ledger-1" {
		t.Fatalf("expected causal library prefix [ledger-1], got %v", entries)
	}

	// Invalid proposal retry feedback & cost accumulation (`test_invalid_proposal_retries_with_feedback_and_accumulates_cost`).
	var (
		fbMu             sync.Mutex
		sawRetryFeedback string
	)
	repairProp := testfixture.NewProposer()
	defer repairProp.Cleanup()
	repairProp.Interceptor = func(ctx context.Context, req proposer.CallRequest, next func(context.Context, proposer.CallRequest) (proposer.Reply, error)) (proposer.Reply, error) {
		if strings.HasSuffix(req.Label, ".a1") {
			ws, mkErr := os.MkdirTemp("", "harness2-bad-a1-")
			if mkErr != nil {
				return proposer.Reply{}, mkErr
			}
			_ = fsx.CopyTree(filepath.Join(req.ContextDir, "harness"), ws, nil)
			_ = os.WriteFile(filepath.Join(ws, "scripts", "summarize.sh"), []byte("if [ 1 -eq 1 ]; then\n"), 0o644)
			return proposer.Reply{
				Label:         req.Label,
				Text:          "invalid edit",
				OK:            true,
				CostUSD:       1.0,
				Attempts:      1,
				WorkspacePath: ws,
			}, nil
		}
		if strings.HasSuffix(req.Label, ".a2") {
			fbMu.Lock()
			sawRetryFeedback = req.Mission
			fbMu.Unlock()
			// Restore valid script before applying demo fix so syntax check passes on attempt 2.
			_ = os.WriteFile(filepath.Join(req.ContextDir, "harness", "scripts", "summarize.sh"), []byte(testfixture.BaseScript), 0o644)
			rep, nErr := next(ctx, req)
			rep.CostUSD = 2.0
			return rep, nErr
		}
		return next(ctx, req)
	}

	baseTree, _, err := tree.ReadTree(ad.Substrate().Surface(), ad.BaseHarness())
	if err != nil {
		t.Fatal(err)
	}
	realBaseDir, err := ad.Execute(context.Background(), "ledger-1", "", "repair-base1", 0)
	if err != nil {
		t.Fatal(err)
	}
	mr, err := recursion.RunParallel(context.Background(), "ledger-1", 1, []spec.RunView{
		{Label: "base1", RunID: "repair-base1", RunDir: realBaseDir, OK: true, Delivered: true},
	}, recursion.Options{
		Adapter:  ad,
		Prop:     repairProp,
		WorkDir:  t.TempDir(),
		RunIDOf:  func(lbl string) string { return "repair/" + lbl },
		BaseTree: baseTree,
	})
	if err != nil {
		t.Fatalf("RunParallel with repair retry failed: %v", err)
	}
	invStage := mr.Stages[0]
	if invStage.FellBack || invStage.Attempts != 2 || invStage.USD != 3.0 {
		t.Fatalf("expected repaired inv1 (fellBack=false, attempts=2, usd=3.0), got %+v", invStage)
	}
	if !strings.Contains(sawRetryFeedback, "YOUR PREVIOUS ATTEMPT WAS REJECTED") {
		t.Fatalf("expected rejection feedback in attempt 2 mission, got:\n%s", sawRetryFeedback)
	}
}

func TestNoEntryAndFailedRerunClearsStaleSelections(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	ad, err := testfixture.NewAdapter(root)
	if err != nil {
		t.Fatal(err)
	}
	tasks, _ := ad.Tasks("all")

	// 1. NO_ENTRY and failed reflection stay out of library on run & resume (`test_no_entry_stays_out_of_library_on_resume`).
	noExpProp := testfixture.NewProposer()
	defer noExpProp.Cleanup()
	noExpProp.Interceptor = func(ctx context.Context, req proposer.CallRequest, next func(context.Context, proposer.CallRequest) (proposer.Reply, error)) (proposer.Reply, error) {
		if strings.HasPrefix(req.Label, "experience.") {
			if strings.HasSuffix(req.Label, "seq1") {
				return proposer.Reply{}, &proposer.Error{Message: "reflection failed", Attempts: 2, CostUSD: 2.0}
			}
			return proposer.Reply{Label: req.Label, Text: "NO_ENTRY", OK: true, CostUSD: 1.0, Attempts: 1}, nil
		}
		return next(ctx, req)
	}

	libRoot := filepath.Join(root, "library", "k1")
	for range 2 {
		if _, err := schedule.RunDomain(context.Background(), "accounting", tasks, 1, schedule.DomainOptions{
			Adapter:     ad,
			Prop:        noExpProp,
			RunsRoot:    ad.Spec().RunsRoot,
			LibraryRoot: libRoot,
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, mode := range []string{"agg", "seq"} {
		lib := library.New(filepath.Join(libRoot, mode), "accounting", ad.Substrate().Surface())
		entries, eErr := lib.Entries()
		if eErr != nil || len(entries) != 0 {
			t.Fatalf("expected empty %s library for NO_ENTRY/failed reflection, got (%v, %v)", mode, entries, eErr)
		}
	}
	sumPath := filepath.Join(ad.Spec().RunsRoot, "demo-agy-agg1", "ledger-1", "summary.json")
	raw, err := os.ReadFile(sumPath)
	if err != nil {
		t.Fatal(err)
	}
	var sumMap map[string]any
	if err := json.Unmarshal(raw, &sumMap); err != nil {
		t.Fatal(err)
	}
	aggUSD := sumMap["selections"].(map[string]any)["agg"].(map[string]any)["usd"].(float64)
	seqUSD := sumMap["selections"].(map[string]any)["seq"].(map[string]any)["usd"].(float64)
	if aggUSD != 1.0 || seqUSD != 2.0 {
		t.Fatalf("expected reflection USD [1.0, 2.0], got [%v, %v]", aggUSD, seqUSD)
	}

	// 2. Failed base rerun clears stale selections in summary (`test_failed_rerun_clears_stale_selections_in_summary` #82).
	aggChosenDir := sumMap["selections"].(map[string]any)["agg"].(map[string]any)["chosen_run_dir"].(string)
	if err := os.Remove(filepath.Join(aggChosenDir, "answer.txt")); err != nil {
		t.Fatal(err)
	}
	ad.ExecuteHook = func(context.Context, string, string, string, int) (string, error) {
		return "", errors.New("executor down")
	}
	failedBase, err := schedule.RunDomain(context.Background(), "accounting", tasks, 1, schedule.DomainOptions{
		Adapter:     ad,
		Prop:        noExpProp,
		RunsRoot:    ad.Spec().RunsRoot,
		LibraryRoot: libRoot,
	})
	if err != nil {
		t.Fatal(err)
	}
	if failedBase.Tasks[0].Status != "base-failed" || failedBase.Tasks[1].Status != "skipped" {
		t.Fatalf("expected [base-failed, skipped], got %+v", failedBase.Tasks)
	}
	rawAfter, err := os.ReadFile(sumPath)
	if err != nil {
		t.Fatal(err)
	}
	var afterBase map[string]any
	if err := json.Unmarshal(rawAfter, &afterBase); err != nil {
		t.Fatal(err)
	}
	if afterBase["status"] != "base-failed" {
		t.Fatalf("expected summary status base-failed, got %v", afterBase["status"])
	}
	for _, mode := range []string{"agg", "seq"} {
		mOK, _ := afterBase["modes"].(map[string]any)[mode].(map[string]any)["ok"].(bool)
		sOK, _ := afterBase["selections"].(map[string]any)[mode].(map[string]any)["ok"].(bool)
		if mOK || sOK {
			t.Fatalf("stale mode/selection remained ok=true after base-failed rerun for %s", mode)
		}
	}
}

func TestStreamOrderDomainDropInvarianceAndNamespaces(t *testing.T) {
	t.Parallel()

	if err := schedule.ValidateTag("s42"); err == nil {
		t.Fatalf("expected seed-shaped tag 's42' to be rejected")
	}
	if err := schedule.ValidateTag("-leading"); err == nil {
		t.Fatalf("expected leading-dash tag to be rejected")
	}
	if err := schedule.ValidateTag("paper-v1"); err != nil {
		t.Fatalf("valid tag rejected: %v", err)
	}

	seed := 7
	full := map[string][]string{
		"finance": {"f2", "f1", "f3"},
		"legal":   {"l2", "l1"},
		"medical": {"m3", "m1", "m2"},
	}
	dropped := map[string][]string{
		"finance": {"f3", "f1", "f2"},
		"medical": {"m2", "m3", "m1"},
	}
	sFull, err := schedule.StreamOrder(full, &seed, nil)
	if err != nil {
		t.Fatal(err)
	}
	sDrop, err := schedule.StreamOrder(dropped, &seed, nil)
	if err != nil {
		t.Fatal(err)
	}

	extract := func(items []schedule.DomainTask, dom string) []string {
		var out []string
		for _, it := range items {
			if it.Domain == dom {
				out = append(out, it.TaskID)
			}
		}
		return out
	}
	for _, dom := range []string{"finance", "medical"} {
		if !reflect.DeepEqual(extract(sFull, dom), extract(sDrop, dom)) {
			t.Fatalf("domain %s task order changed when unrelated domain was dropped: %v vs %v",
				dom, extract(sFull, dom), extract(sDrop, dom))
		}
	}
	if slices.Contains([]string{""}, sFull[0].TaskID) {
		t.Fatalf("empty task ID in stream")
	}
}

func TestStrictResumeStubsAndContextCancelPropagation(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	ad, err := testfixture.NewAdapter(root)
	if err != nil {
		t.Fatal(err)
	}
	prop := testfixture.NewProposer()
	defer prop.Cleanup()
	tasks, _ := ad.Tasks("all")

	rep, err := schedule.RunDomain(context.Background(), "accounting", tasks[:1], 1, schedule.DomainOptions{
		Adapter:     ad,
		Prop:        prop,
		RunsRoot:    ad.Spec().RunsRoot,
		LibraryRoot: filepath.Join(root, "library", "k1"),
	})
	if err != nil || rep.Done != 1 {
		t.Fatalf("initial RunDomain failed: (%+v, %v)", rep, err)
	}

	// H3: recursion harness directories must include surface README stubs (matching recursion.py default stubs=True).
	stubPath := filepath.Join(ad.Spec().RunsRoot, "demo-agy-agg1", "ledger-1", "harnesses", "agg1", "scripts", "README.md")
	if _, stErr := os.Stat(stubPath); stErr != nil {
		t.Fatalf("expected surface README stub at %s (H3): %v", stubPath, stErr)
	}

	// H2 (strict resume): stripping `inputs` or `harness_fingerprint` from summary.json MUST force a re-run rather than skipping!
	sumPath := filepath.Join(ad.Spec().RunsRoot, "demo-agy-agg1", "ledger-1", "summary.json")
	raw, err := os.ReadFile(sumPath)
	if err != nil {
		t.Fatal(err)
	}
	var sumDoc map[string]any
	if err := json.Unmarshal(raw, &sumDoc); err != nil {
		t.Fatal(err)
	}
	delete(sumDoc, "inputs")
	bNoIn, _ := json.MarshalIndent(sumDoc, "", "  ")
	if err := os.WriteFile(sumPath, bNoIn, 0o644); err != nil {
		t.Fatal(err)
	}
	repNoIn, err := schedule.RunDomain(context.Background(), "accounting", tasks[:1], 1, schedule.DomainOptions{
		Adapter:     ad,
		Prop:        prop,
		RunsRoot:    ad.Spec().RunsRoot,
		LibraryRoot: filepath.Join(root, "library", "k1"),
	})
	if err != nil || repNoIn.Tasks[0].Status != "ok" {
		t.Fatalf("expected summary missing inputs to re-run (status=ok), got (%+v, %v)", repNoIn, err)
	}

	raw2, _ := os.ReadFile(sumPath)
	_ = json.Unmarshal(raw2, &sumDoc)
	delete(sumDoc["selections"].(map[string]any)["agg"].(map[string]any), "harness_fingerprint")
	bNoFP, _ := json.MarshalIndent(sumDoc, "", "  ")
	_ = os.WriteFile(sumPath, bNoFP, 0o644)
	repNoFP, err := schedule.RunDomain(context.Background(), "accounting", tasks[:1], 1, schedule.DomainOptions{
		Adapter:     ad,
		Prop:        prop,
		RunsRoot:    ad.Spec().RunsRoot,
		LibraryRoot: filepath.Join(root, "library", "k1"),
	})
	if err != nil || repNoFP.Tasks[0].Status != "ok" {
		t.Fatalf("expected summary missing harness_fingerprint to re-run (status=ok), got (%+v, %v)", repNoFP, err)
	}

	// M5: non-ProposerError (e.g., context.Canceled) must propagate out of RunParallel rather than becoming a fell_back stage.
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	cancelProp := &proposer.MockChannel{
		Handler: func(ctx context.Context, _ proposer.CallRequest, _ string) (string, float64, error) {
			return "", 0, ctx.Err()
		},
	}
	baseTree, _, _ := tree.ReadTree(ad.Substrate().Surface(), ad.BaseHarness())
	realBaseDir, _ := ad.Execute(context.Background(), "ledger-1", "", "cancel-base1", 0)
	if _, cErr := recursion.RunParallel(cancelCtx, "ledger-1", 1, []spec.RunView{
		{Label: "base1", RunID: "cancel-base1", RunDir: realBaseDir, OK: true, Delivered: true},
	}, recursion.Options{
		Adapter:  ad,
		Prop:     cancelProp,
		WorkDir:  t.TempDir(),
		RunIDOf:  func(lbl string) string { return "cancel/" + lbl },
		BaseTree: baseTree,
	}); !errors.Is(cErr, context.Canceled) {
		t.Fatalf("expected context.Canceled to propagate from RunParallel (M5), got %v", cErr)
	}
}

func TestRunDomainWeeklyQuotaCleanStopAndSweepPanicRecovery(t *testing.T) {
	t.Parallel()

	// 1. Weekly quota guardrail stops RunDomain cleanly before task 2 while preserving task 1 checkpoint.
	root := t.TempDir()
	ad, err := testfixture.NewAdapter(root)
	if err != nil {
		t.Fatal(err)
	}
	prop := testfixture.NewProposer()
	defer prop.Cleanup()
	tasks, _ := ad.Tasks("all")

	checks := 0
	rep, err := schedule.RunDomain(context.Background(), "accounting", tasks, 1, schedule.DomainOptions{
		Adapter:     ad,
		Prop:        prop,
		RunsRoot:    ad.Spec().RunsRoot,
		LibraryRoot: filepath.Join(root, "library", "k1"),
		Modes:       []string{"agg"},
		QuotaCheck: func(context.Context) error {
			checks++
			if checks >= 2 {
				return quota.ErrWeeklyQuotaLow
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("expected clean partial stop without error on ErrWeeklyQuotaLow, got %v", err)
	}
	if !rep.QuotaStopped || rep.Done != 1 || rep.Failed != 0 || len(rep.Tasks) != 1 {
		t.Fatalf("expected QuotaStopped=true with 1 completed task and 0 failed, got %+v", rep)
	}

	// 2. RunSweep recovers a panicking domain worker onto DomainReport.Error without crashing the process.
	root2 := t.TempDir()
	ad2, err := testfixture.NewAdapter(root2)
	if err != nil {
		t.Fatal(err)
	}
	sweepRep, err := schedule.RunSweep(context.Background(), 1, schedule.SweepOptions{
		Adapter:     ad2,
		Prop:        prop,
		RunsRoot:    ad2.Spec().RunsRoot,
		LibraryRoot: filepath.Join(root2, "library", "k1"),
		Modes:       []string{"agg"},
		QuotaCheck: func(context.Context) error {
			panic("simulated domain worker explosion")
		},
	})
	if err != nil {
		t.Fatalf("RunSweep returned unexpected error: %v", err)
	}
	if len(sweepRep.Domains) != 1 || !strings.Contains(sweepRep.Domains[0].Error, "domain panic:") {
		t.Fatalf("expected recovered domain panic on DomainReport.Error, got %+v", sweepRep.Domains)
	}
}
