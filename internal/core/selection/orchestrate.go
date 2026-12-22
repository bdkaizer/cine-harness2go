package selection

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bdkaizer/cine-harness2go/internal/bench"
	"github.com/bdkaizer/cine-harness2go/internal/core/evidence"
	"github.com/bdkaizer/cine-harness2go/internal/core/library"
	"github.com/bdkaizer/cine-harness2go/internal/core/prompts"
	"github.com/bdkaizer/cine-harness2go/internal/core/proposer"
	"github.com/bdkaizer/cine-harness2go/internal/core/spec"
	"github.com/bdkaizer/cine-harness2go/internal/fsx"
)

const (
	defaultAssetsNote = "     Rendered evidence for this candidate is in `context/candidates/{anon}/`: {names}.\n" +
		"     Open it -- that is what the artifact DOES when run, which source alone cannot show.\n"
	defaultAssetsLine = "    context/candidates/<id>/     RENDERED EVIDENCE for that candidate ({shown}) -- what the\n" +
		"                                artifact actually DOES when run. Source alone does not show this.\n"
)

// RenderCandidateInputs invokes adapter deliverable and optional trajectory
// extractors across ordered candidates to build pure `CandidateInput` values.
func RenderCandidateInputs(
	cands []spec.RunView,
	adapter bench.BenchmarkAdapter,
) []CandidateInput {
	bs := adapter.Spec()
	trunc := bs.ObsTrunc
	if trunc <= 0 {
		trunc = spec.DefaultObsTrunc
	}
	inputs := make([]CandidateInput, 0, len(cands))
	for _, rv := range cands {
		ci := CandidateInput{View: rv}
		if rv.OK && rv.Delivered {
			txt, err := adapter.DeliverableText(rv.RunDir)
			if err != nil {
				ci.DeliverableErr = err.Error()
			} else {
				ci.DeliverableText = txt
			}
		}
		if bs.StateDeliverable && rv.OK {
			tTxt, tErr := adapter.Trajectory(rv.RunDir, trunc)
			if tErr != nil {
				ci.TrajectoryErr = tErr.Error()
			} else {
				ci.TrajectoryText = tTxt
			}
		}
		inputs = append(inputs, ci)
	}
	return inputs
}

// TrivialSelectionForAdapter renders the single `k=1` final candidate via
// adapter and runs `TrivialSelection` without invoking a selector model session.
func TrivialSelectionForAdapter(
	taskID string,
	k int,
	mode string,
	cands []spec.RunView,
	adapter bench.BenchmarkAdapter,
	workDir string,
) (Selection, error) {
	inputs := RenderCandidateInputs(cands, adapter)
	return TrivialSelection(taskID, k, mode, inputs, adapter.Spec().StateDeliverable, workDir)
}

// RunOptions configures `RunSelection`.
type RunOptions struct {
	PoolKind      string // "finals" (default when called from schedule) or "mixed"
	UseJSONSchema bool   // enable agy `--json-schema` structured output enforcement
}

// ChoiceJSONSchema returns the JSON Schema enforcing `choice` in `validIDs` and
// `why` reasoning when running `agy --json-schema` (`spec/agy-cli.lock.md` §2.1).
func ChoiceJSONSchema(validIDs []string) map[string]any {
	ids := make([]any, len(validIDs))
	for i, id := range validIDs {
		ids[i] = id
	}
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"why":    map[string]any{"type": "string"},
			"choice": map[string]any{"type": "string", "enum": ids},
		},
		"required":             []string{"why", "choice"},
		"additionalProperties": false,
	}
}

// FormatStructuredChoice converts an `agy --json-schema` `structured_output`
// map back into the canonical `<why>...</why>\n```choice\n<ID>\n```` envelope.
func FormatStructuredChoice(so map[string]any) string {
	why, _ := so["why"].(string)
	choice, _ := so["choice"].(string)
	if strings.TrimSpace(choice) == "" {
		return ""
	}
	return fmt.Sprintf("<why>\n%s\n</why>\n```choice\n%s\n```\n", strings.TrimSpace(why), strings.TrimSpace(choice))
}

// RunSelection anonymizes delivered candidate artifacts into
// `<workDir>/selection/<mode><k>/`, invokes `prop`, and falls back
// deterministically on selector or choice-parse errors (`selection.py:run_selection`).
func RunSelection(
	ctx context.Context,
	taskID string,
	k int,
	mode string,
	cands []spec.RunView,
	adapter bench.BenchmarkAdapter,
	prop proposer.Channel,
	workDir string,
	opts RunOptions,
) (Selection, error) {
	poolKind := opts.PoolKind
	if poolKind == "" {
		poolKind = "mixed"
	}

	sel := NewRecord(taskID, mode, k)
	bp := bench.ResolvePrompts(adapter, taskID)

	inputs := RenderCandidateInputs(cands, adapter)
	built := BuildPool(inputs, adapter.Spec().StateDeliverable)
	sel.Dropped = built.Dropped
	sel.Evidence = built.Evidence
	sel.NCandidates = len(built.Pool)
	if len(built.Pool) == 0 {
		sel.Error = "no candidate produced an artifact"
		return sel, nil
	}

	poolByLabel := make(map[string]spec.RunView, len(built.Pool))
	poolLabels := make([]string, 0, len(built.Pool))
	for _, rv := range built.Pool {
		poolByLabel[rv.Label] = rv
		poolLabels = append(poolLabels, rv.Label)
	}
	sel.IDMap = AssignIDs(poolLabels, taskID, k, mode)

	root := filepath.Join(workDir, "selection", fmt.Sprintf("%s%d", mode, k))
	if err := os.RemoveAll(root); err != nil {
		return sel, err
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return sel, err
	}
	if err := os.WriteFile(filepath.Join(root, "task.md"), []byte(adapter.TaskPrompt(taskID)), 0o644); err != nil {
		return sel, err
	}
	if _, err := evidence.CopySource(adapter, taskID, root); err != nil {
		return sel, err
	}

	candDir := filepath.Join(root, "candidates")
	if err := os.MkdirAll(candDir, 0o755); err != nil {
		return sel, err
	}
	assetNames, err := writeAnonymizedCandidates(&sel, built.Artifacts, poolByLabel, candDir, adapter)
	if err != nil {
		return sel, err
	}

	sortedIDs := make([]string, 0, len(sel.IDMap))
	for id := range sel.IDMap {
		sortedIDs = append(sortedIDs, id)
	}
	slices.Sort(sortedIDs)
	idsCSV := strings.Join(sortedIDs, ", ")

	refOnly := false
	if dap, ok := adapter.(bench.DeliverableAssetsProvider); ok {
		refOnly = dap.DeliverableAssetsReferenceOnly()
	}
	aLine, aEvid := selectorAssetsBlock(assetNames, adapter, refOnly)

	selectJob, err := prompts.Select(bp, len(built.Pool), poolKind, aLine)
	if err != nil {
		return sel, err
	}
	extraOpen := ""
	if len(assetNames) > 0 && !refOnly {
		extraOpen = ", INCLUDING the rendered evidence in its directory"
	}
	mission := selectJob + "\n\n" +
		"# YOUR EVIDENCE\n\nIt is on disk. Read it -- do not answer from this message alone.\n\n" +
		"context/task.md                 the instructions\n" +
		"context/source/                 task source materials, when supplied\n" +
		fmt.Sprintf("context/candidates/<id>.md      one file per candidate: %s\n", idsCSV) +
		aEvid +
		fmt.Sprintf("\nOpen every candidate before choosing%s. Choose exactly one of: %s.", extraOpen, idsCSV)

	if err := evidence.AssertNoLeakPaths(root, adapter.Spec().LeakGlobs); err != nil {
		return sel, err
	}
	if err := evidence.AssertNoGraderVerdicts(root); err != nil {
		return sel, err
	}

	req := proposer.CallRequest{
		Mission:    mission,
		ContextDir: root,
		Label:      fmt.Sprintf("select.%s%d", mode, k),
	}
	if opts.UseJSONSchema {
		req.JSONSchema = ChoiceJSONSchema(sortedIDs)
		req.FormatStructured = FormatStructuredChoice
	}

	reply, callErr := prop.Call(ctx, req)
	var selFail error
	if callErr != nil {
		var pe *proposer.Error
		if !errors.As(callErr, &pe) {
			return sel, callErr
		}
		sel.USD += pe.CostUSD
		selFail = callErr
	} else {
		sel.USD += reply.CostUSD
		anonID, chosenLbl, ok := ParseChoice(reply.Text, sel.IDMap)
		if !ok {
			if rawID, hasFence := ExtractFirstChoiceID(reply.Text); hasFence {
				selFail = fmt.Errorf("chose %q, which is not one of %s", rawID, idsCSV)
			} else {
				selFail = errors.New("no ```choice block in the reply")
			}
		} else {
			sel.Why = ExtractWhy(reply.Text)
			sel.ChosenID = anonID
			sel.ChosenLabel = chosenLbl
			sel.OK = true
		}
	}

	if selFail != nil {
		fbLbl, fbOK := Fallback(poolLabels, poolKind)
		if !fbOK {
			sel.Error = clipStr(selFail.Error(), 350) + "; no delivered base artifact was available for a neutral fallback"
			return sel, nil
		}
		sel.ChosenLabel = fbLbl
		for anon, lbl := range sel.IDMap {
			if lbl == fbLbl {
				sel.ChosenID = anon
				break
			}
		}
		sel.Fallback = true
		sel.Error = clipStr(selFail.Error(), 400)
	}

	chosenRV := poolByLabel[sel.ChosenLabel]
	sel.ChosenRunID = chosenRV.RunID
	sel.ChosenIsBase = IsBaseLabel(sel.ChosenLabel)
	Persist(&sel, root, chosenRV.RunDir)
	return sel, nil
}

// ReflectAdoption builds `<workDir>/reflection/<mode><k>/`, calls `prop` with
// `experience.<mode><k>`, distils a supported `<experience>` entry, updates
// `sel.Experience`, and re-persists `selection.json` (`selection.py:reflect_adoption`).
func ReflectAdoption(
	ctx context.Context,
	taskID string,
	sel *Selection,
	candidates []spec.RunView,
	adapter bench.BenchmarkAdapter,
	prop proposer.Channel,
	workDir string,
	decisions map[string]string,
) (*library.Experience, error) {
	if !sel.OK {
		return nil, nil
	}
	var chosen *spec.RunView
	for i := range candidates {
		if candidates[i].Label == sel.ChosenLabel {
			chosen = &candidates[i]
			break
		}
	}
	if chosen == nil {
		return nil, nil
	}

	root := filepath.Join(workDir, "reflection", fmt.Sprintf("%s%d", sel.Mode, sel.K))
	harnessesDir := filepath.Join(workDir, "harnesses")
	var poolItems []evidence.PoolItem
	for i := range candidates {
		rv := candidates[i]
		if IsBaseLabel(rv.Label) {
			continue
		}
		rvCopy := rv
		poolItems = append(poolItems, evidence.PoolItem{
			Label:      rv.Label,
			HarnessDir: filepath.Join(harnessesDir, rv.Label),
			Rollout:    &rvCopy,
		})
	}

	ct, err := evidence.Build(root, adapter, taskID, candidates, evidence.BuildOptions{
		HarnessDir: filepath.Join(harnessesDir, sel.ChosenLabel),
		Pool:       poolItems,
		Decisions:  decisions,
	})
	if err != nil {
		return nil, err
	}

	if baseH := adapter.BaseHarness(); baseH != "" {
		if err := fsx.CopyTree(baseH, filepath.Join(root, "base_harness"), nil); err != nil {
			return nil, err
		}
	}

	adoptionMeta, err := json.MarshalIndent(map[string]any{
		"chosen_label":  sel.ChosenLabel,
		"candidate_ids": sel.IDMap,
		"reason":        sel.Why,
	}, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(root, "adoption.json"), append(adoptionMeta, '\n'), 0o644); err != nil {
		return nil, err
	}

	if err := evidence.AssertNoLeakPaths(root, adapter.Spec().LeakGlobs); err != nil {
		return nil, err
	}
	if err := evidence.AssertNoGraderVerdicts(root); err != nil {
		return nil, err
	}

	bp := bench.ResolvePrompts(adapter, taskID)
	mission := prompts.Experience(bp) + "\n\n" +
		"# WHAT HAPPENED\n\n" +
		fmt.Sprintf("Harness %s was adopted. The selection reasoning was:\n\n%s\n\n", sel.ChosenLabel, sel.Why) +
		"context/adoption.json maps any anonymous IDs in that reasoning to rollout labels. " +
		"Compare context/harness/ with context/base_harness/ and the candidates in " +
		"context/pool/. Read the decisions and execution contrasts before writing.\n\n" +
		ct.Layout()

	expRoot := root + ".experience"
	_ = os.RemoveAll(expRoot) // Ensure clean reflection workspace copy.
	if err := fsx.CopyTree(root, expRoot, func(rel string) bool {
		return rel == "selection.json"
	}); err != nil {
		return nil, err
	}
	if err := evidence.AssertNoGraderVerdicts(expRoot); err != nil {
		return nil, err
	}

	reply, callErr := prop.Call(ctx, proposer.CallRequest{
		Mission:    mission,
		ContextDir: expRoot,
		Label:      fmt.Sprintf("experience.%s%d", sel.Mode, sel.K),
	})
	if callErr != nil {
		var pe *proposer.Error
		if !errors.As(callErr, &pe) {
			return nil, callErr
		}
		sel.USD += pe.CostUSD
		Persist(sel, filepath.Join(workDir, "selection", fmt.Sprintf("%s%d", sel.Mode, sel.K)), chosen.RunDir)
		return nil, nil
	}
	sel.USD += reply.CostUSD

	editsBody, exp, vErr := ParseExperience(reply.Text)
	if vErr != nil {
		return nil, vErr
	}
	if editsBody != "" {
		_ = os.WriteFile(filepath.Join(root, "edits.md"), []byte(editsBody+"\n"), 0o644) // Best-effort edits summary persistence.
	}
	sel.Experience = exp
	Persist(sel, filepath.Join(workDir, "selection", fmt.Sprintf("%s%d", sel.Mode, sel.K)), chosen.RunDir)
	return exp, nil
}

func writeAnonymizedCandidates(
	sel *Selection,
	artifacts map[string]string,
	pool map[string]spec.RunView,
	candDir string,
	adapter bench.BenchmarkAdapter,
) ([]string, error) {
	dap, hasAssets := adapter.(bench.DeliverableAssetsProvider)
	assetSet := make(map[string]struct{})

	anons := make([]string, 0, len(sel.IDMap))
	for anon := range sel.IDMap {
		anons = append(anons, anon)
	}
	slices.Sort(anons)

	for _, anon := range anons {
		lbl := sel.IDMap[anon]
		text := artifacts[lbl]
		var copiedNames []string
		if hasAssets {
			leakGlobs := adapter.Spec().LeakGlobs
			runDir := pool[lbl].RunDir
			for _, assetPath := range dap.DeliverableAssets(runDir) {
				if vErr := evidence.ValidateRunArtifactPath(assetPath, runDir, leakGlobs); vErr != nil {
					if errors.Is(vErr, evidence.ErrArtifactSkipped) {
						continue
					}
					return nil, vErr
				}
				data, rErr := os.ReadFile(assetPath)
				if rErr != nil {
					continue
				}
				aDir := filepath.Join(candDir, anon)
				if err := os.MkdirAll(aDir, 0o755); err != nil {
					return nil, err
				}
				base := filepath.Base(assetPath)
				if err := os.WriteFile(filepath.Join(aDir, base), data, 0o644); err != nil {
					return nil, err
				}
				copiedNames = append(copiedNames, base)
				assetSet[base] = struct{}{}
			}
		}

		note := ""
		if len(copiedNames) > 0 {
			if hasAssets {
				if custom := dap.DeliverableAssetsNote(copiedNames); custom != "" {
					note = strings.ReplaceAll(custom, "{anon}", anon)
				}
			}
			if note == "" {
				note = strings.NewReplacer("{anon}", anon, "{names}", strings.Join(copiedNames, ", ")).Replace(defaultAssetsNote)
			}
		}

		lineCount := strings.Count(text, "\n") + 1
		header := fmt.Sprintf(
			"<!-- candidate %s: %s chars, %s lines. COMPLETE -- nothing trimmed. Navigate with grep/offsets; evaluating a candidate means opening the part that determines whether it works.\n%s-->\n",
			anon,
			evidence.FormatThousands(len(text)),
			evidence.FormatThousands(lineCount),
			note,
		)
		if err := os.WriteFile(filepath.Join(candDir, anon+".md"), []byte(header+text), 0o644); err != nil {
			return nil, err
		}
	}

	out := make([]string, 0, len(assetSet))
	for n := range assetSet {
		out = append(out, n)
	}
	slices.Sort(out)
	return out, nil
}

func selectorAssetsBlock(assetNames []string, adapter bench.BenchmarkAdapter, referenceOnly bool) (aLine, aEvid string) {
	if len(assetNames) == 0 {
		return "", ""
	}
	shownSlice := assetNames
	if len(shownSlice) > 4 {
		shownSlice = shownSlice[:4]
	}
	shown := strings.Join(shownSlice, ", ")
	kindWord := "rendered evidence per candidate"
	if referenceOnly {
		kindWord = "raw originals per candidate"
	}
	aEvid = fmt.Sprintf("context/candidates/<id>/        %s: %s\n", kindWord, shown)
	if dap, ok := adapter.(bench.DeliverableAssetsProvider); ok {
		if custom := dap.DeliverableAssetsLine(shown); custom != "" {
			return custom, aEvid
		}
	}
	aLine = strings.ReplaceAll(defaultAssetsLine, "{shown}", shown)
	return aLine, aEvid
}
