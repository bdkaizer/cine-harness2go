// Package promote implements gated, validated, reversible promotion of learned
// domain-library lessons into a target base harness (e.g. `harnesses/cine-base`).
package promote

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/core/eval"
	"github.com/bdkaizer/cine-harness2go/internal/core/library"
	"github.com/bdkaizer/cine-harness2go/internal/core/proposer"
	"github.com/bdkaizer/cine-harness2go/internal/core/runmark"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
	"github.com/bdkaizer/cine-harness2go/internal/fsx"
)

// DefaultReservedScripts mirrors godev's runtime-provided repo scripts (e.g. scripts/ci.sh).
var DefaultReservedScripts = []string{"ci.sh"}

// Policy defines filtering and validation gates for promoting lessons into a base harness.
type Policy struct {
	TargetHarness       string   `json:"target_harness"`
	Mode                string   `json:"mode"` // "direct" (default) | "curator"
	MinScoreFrac        float64  `json:"min_score_frac"`
	RequireCIPass       bool     `json:"require_ci_pass"`
	RequireCleanStatic  bool     `json:"require_clean_static_audit,omitempty"`
	RequireLLMJudgePass bool     `json:"require_llm_judge_pass,omitempty"`
	MaxBlockingFindings *int     `json:"max_blocking_findings,omitempty"`
	AllowedVerdicts     []string `json:"allowed_verdicts"`
	MinConfidence       string   `json:"min_confidence"`
	AlwaysOnBudgetBytes int      `json:"always_on_budget_bytes"`
	ExcludePaths        []string `json:"exclude_paths"`
	IncludeConfounded   bool     `json:"include_confounded,omitempty"`
	SelectedIDs         []string `json:"selected_ids,omitempty"`
	SelectedFiles       []string `json:"selected_files,omitempty"`
}

// SkippedCandidate records why a LessonCandidate did not pass Policy gates.
type SkippedCandidate struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// FilterResult partitions extracted lessons into eligible and skipped sets.
type FilterResult struct {
	Eligible []eval.LessonCandidate `json:"eligible"`
	Skipped  []SkippedCandidate     `json:"skipped,omitempty"`
}

// ValidationSummary captures pre-apply static validation and AlwaysOn budget telemetry.
type ValidationSummary struct {
	Valid               bool     `json:"valid"`
	Errors              []string `json:"errors,omitempty"`
	AlwaysOnBytesBefore int      `json:"always_on_bytes_before"`
	AlwaysOnBytesAfter  int      `json:"always_on_bytes_after"`
	AlwaysOnBudgetBytes int      `json:"always_on_budget_bytes"`
	ComponentsBefore    string   `json:"components_before"`
	ComponentsAfter     string   `json:"components_after"`
}

// Proposal is a staged, auditable, reversible harness promotion bundle persisted on disk.
type Proposal struct {
	ID               string                 `json:"id"`
	CreatedAt        string                 `json:"created_at"`
	UpdatedAt        string                 `json:"updated_at"`
	Status           string                 `json:"status"` // "staged" | "applied" | "rolled_back" | "rejected"
	Mode             string                 `json:"mode"`
	TargetHarness    string                 `json:"target_harness"`
	PromotionsRoot   string                 `json:"promotions_root"`
	LessonIDs        []string               `json:"lesson_ids"`
	Lessons          []eval.LessonCandidate `json:"lessons,omitempty"`
	SelectedFiles    []string               `json:"selected_files,omitempty"`
	Rationale        string                 `json:"rationale,omitempty"`
	StagedHarnessDir string                 `json:"staged_harness_dir"`
	AfterHarnessFP   string                 `json:"after_harness_fp,omitempty"`
	BackupHarnessDir string                 `json:"backup_harness_dir,omitempty"`
	DiffPath         string                 `json:"diff_path"`
	Diffs            []eval.FileDiff        `json:"diffs"`
	Validation       ValidationSummary      `json:"validation"`
}

// LedgerEntry records one apply or rollback mutation in `<promotionsRoot>/ledger.json`.
type LedgerEntry struct {
	Timestamp     string   `json:"timestamp"`
	Action        string   `json:"action"` // "apply" | "rollback"
	ProposalID    string   `json:"proposal_id"`
	TargetHarness string   `json:"target_harness"`
	Mode          string   `json:"mode"`
	LessonIDs     []string `json:"lesson_ids"`
	ChangedFiles  []string `json:"changed_files"`
	AlwaysOnBytes int      `json:"always_on_bytes"`
}

// StageOptions configures creating a new promotion Proposal.
type StageOptions struct {
	PromotionsRoot string
	Policy         Policy
	Candidates     []eval.LessonCandidate
	Curator        proposer.Channel // Required only when Policy.Mode == "curator"
}

// StagePruneOptions configures creating a validated, reversible rule/file removal Proposal.
type StagePruneOptions struct {
	PromotionsRoot      string
	TargetHarness       string
	DeleteFiles         []string         // Relative harness paths to remove (e.g. skills/foo/SKILL.md)
	RemoveLines         map[string][]int // Relative harness path -> 1-based line numbers to remove
	AlwaysOnBudgetBytes int
	Rationale           string
}

// StagePruneProposal stages a reversible removal of unwanted harness files or
// specific rule lines (e.g. bullets in guardrails.md / system.md / skills) as
// a first-class Proposal (`mode: "prune"`) gated by tree.Validate.
func StagePruneProposal(ctx context.Context, opts StagePruneOptions) (Proposal, error) {
	if strings.TrimSpace(opts.PromotionsRoot) == "" {
		return Proposal{}, errors.New("promote prune: PromotionsRoot is required")
	}
	if strings.TrimSpace(opts.TargetHarness) == "" {
		return Proposal{}, errors.New("promote prune: TargetHarness is required")
	}
	if len(opts.DeleteFiles) == 0 && len(opts.RemoveLines) == 0 {
		return Proposal{}, errors.New("promote prune: select at least one file or rule line to remove")
	}

	absPromoRoot, err := filepath.Abs(opts.PromotionsRoot)
	if err != nil {
		return Proposal{}, err
	}
	absTarget, err := filepath.Abs(opts.TargetHarness)
	if err != nil {
		return Proposal{}, err
	}

	surf := tree.AgySurface()
	baseTree, rejected, err := tree.ReadTree(surf, absTarget)
	if err != nil {
		return Proposal{}, fmt.Errorf("promote prune: read target harness %s: %w", absTarget, err)
	}
	if len(rejected) > 0 {
		return Proposal{}, fmt.Errorf("promote prune: target harness has off-surface files: %v", rejected)
	}

	stagedTree := make(tree.Tree, len(baseTree))
	for k, v := range baseTree {
		stagedTree[k] = v
	}

	var notes []string
	alwaysOnSet := make(map[string]bool, len(surf.AlwaysOn))
	for _, ao := range surf.AlwaysOn {
		alwaysOnSet[ao] = true
	}

	for _, rawPath := range opts.DeleteFiles {
		norm, nErr := tree.NormalizeRel(rawPath)
		if nErr != nil {
			return Proposal{}, fmt.Errorf("promote prune: invalid path %q: %w", rawPath, nErr)
		}
		if alwaysOnSet[norm] {
			return Proposal{}, fmt.Errorf("promote prune: cannot delete always-on file %q (remove specific rule lines instead)", norm)
		}
		if _, ok := stagedTree[norm]; ok {
			delete(stagedTree, norm)
			notes = append(notes, "delete file: "+norm)
		}
	}

	lineFiles := make([]string, 0, len(opts.RemoveLines))
	for k := range opts.RemoveLines {
		lineFiles = append(lineFiles, k)
	}
	slices.Sort(lineFiles)

	for _, rawPath := range lineFiles {
		lineNums := opts.RemoveLines[rawPath]
		if len(lineNums) == 0 {
			continue
		}
		norm, nErr := tree.NormalizeRel(rawPath)
		if nErr != nil {
			return Proposal{}, fmt.Errorf("promote prune: invalid path %q: %w", rawPath, nErr)
		}
		body, exists := stagedTree[norm]
		if !exists {
			continue
		}
		dropSet := make(map[int]bool, len(lineNums))
		for _, ln := range lineNums {
			if ln >= 1 {
				dropSet[ln] = true
			}
		}
		hasTrailingNL := strings.HasSuffix(body, "\n")
		trimmed := strings.TrimSuffix(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
		lines := strings.Split(trimmed, "\n")
		kept := make([]string, 0, len(lines))
		removedCnt := 0
		for i, ln := range lines {
			if dropSet[i+1] {
				removedCnt++
				continue
			}
			kept = append(kept, ln)
		}
		if removedCnt > 0 {
			nextBody := strings.Join(kept, "\n")
			if hasTrailingNL && nextBody != "" {
				nextBody += "\n"
			}
			stagedTree[norm] = nextBody
			notes = append(notes, fmt.Sprintf("prune %d line(s) from %s", removedCnt, norm))
		}
	}

	diffs := eval.DiffHarnessTrees(baseTree, stagedTree, nil)
	if len(diffs) == 0 {
		return Proposal{}, errors.New("promote prune: selected items produced no changes to target harness")
	}

	budget := opts.AlwaysOnBudgetBytes
	if budget <= 0 || budget > surf.AlwaysOnMax {
		budget = surf.AlwaysOnMax
	}
	valSummary := ValidateStagedTree(ctx, surf, baseTree, stagedTree, budget)

	now := time.Now().UTC()
	promoID := "prune-" + strings.ReplaceAll(now.Format("20060102T150405.000Z"), ".", "")
	promoDir := filepath.Join(absPromoRoot, promoID)
	stagedDir := filepath.Join(promoDir, "staged_harness")

	if err := tree.WriteTree(surf, stagedTree, stagedDir, false); err != nil {
		return Proposal{}, fmt.Errorf("promote prune: write staged harness: %w", err)
	}
	afterFP, _ := runmark.Fingerprint(stagedDir)

	var combinedDiff strings.Builder
	for _, d := range diffs {
		combinedDiff.WriteString(d.UnifiedDiff)
		if !strings.HasSuffix(d.UnifiedDiff, "\n") {
			combinedDiff.WriteByte('\n')
		}
	}
	diffPath := filepath.Join(promoDir, "diff.patch")
	if err := fsx.AtomicWrite(diffPath, []byte(combinedDiff.String()), 0o644); err != nil {
		return Proposal{}, err
	}

	rationale := strings.TrimSpace(opts.Rationale)
	if rationale == "" {
		rationale = "Prune unwanted rules/components:\n" + strings.Join(notes, "\n")
	}

	prop := Proposal{
		ID:               promoID,
		CreatedAt:        now.Format(time.RFC3339),
		UpdatedAt:        now.Format(time.RFC3339),
		Status:           "staged",
		Mode:             "prune",
		TargetHarness:    absTarget,
		PromotionsRoot:   absPromoRoot,
		LessonIDs:        []string{},
		Rationale:        rationale,
		StagedHarnessDir: stagedDir,
		AfterHarnessFP:   afterFP,
		DiffPath:         diffPath,
		Diffs:            diffs,
		Validation:       valSummary,
	}
	if err := saveProposalFiles(promoDir, prop); err != nil {
		return Proposal{}, err
	}
	return prop, nil
}

// LoadDismissedLessons reads the set of dismissed lesson IDs from `<promotionsRoot>/dismissed.json`.
func LoadDismissedLessons(promotionsRoot string) ([]string, error) {
	path := filepath.Join(promotionsRoot, "dismissed.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var ids []string
	if err := json.Unmarshal(raw, &ids); err != nil {
		return nil, err
	}
	slices.Sort(ids)
	return ids, nil
}

// SetLessonDismissed adds or removes lessonID from `<promotionsRoot>/dismissed.json`.
func SetLessonDismissed(promotionsRoot, lessonID string, dismissed bool) ([]string, error) {
	id := strings.TrimSpace(lessonID)
	if id == "" {
		return nil, errors.New("promote: lesson id is required")
	}
	cur, err := LoadDismissedLessons(promotionsRoot)
	if err != nil {
		return nil, err
	}
	set := make(map[string]bool, len(cur)+1)
	for _, x := range cur {
		set[x] = true
	}
	if dismissed {
		set[id] = true
	} else {
		delete(set, id)
	}
	next := make([]string, 0, len(set))
	for x := range set {
		next = append(next, x)
	}
	slices.Sort(next)
	enc, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := fsx.AtomicWrite(filepath.Join(promotionsRoot, "dismissed.json"), append(enc, '\n'), 0o644); err != nil {
		return nil, err
	}
	return next, nil
}

// FilterCandidates filters extracted lessons against policy thresholds and verdicts.
func FilterCandidates(cands []eval.LessonCandidate, policy Policy) FilterResult {
	res := FilterResult{}
	explicitIDs := make(map[string]bool, len(policy.SelectedIDs))
	for _, id := range policy.SelectedIDs {
		if t := strings.TrimSpace(id); t != "" {
			explicitIDs[t] = true
		}
	}

	allowed := make(map[string]bool)
	for _, v := range policy.AllowedVerdicts {
		allowed[strings.ToLower(strings.TrimSpace(v))] = true
	}
	if len(allowed) == 0 {
		allowed["helped"] = true
	}
	if policy.IncludeConfounded {
		allowed["confounded"] = true
	}
	minConfRank := confidenceRank(policy.MinConfidence)

	needsJudge := policy.MinScoreFrac > 0 ||
		policy.RequireCIPass ||
		policy.RequireCleanStatic ||
		policy.RequireLLMJudgePass ||
		(policy.MaxBlockingFindings != nil && *policy.MaxBlockingFindings >= 0)

	for _, c := range cands {
		if len(explicitIDs) > 0 && !explicitIDs[c.ID] && !explicitIDs[c.TaskID] && !explicitIDs[c.TaskSlug] {
			res.Skipped = append(res.Skipped, SkippedCandidate{ID: c.ID, Reason: "not in selected_ids"})
			continue
		}

		if c.JudgeScore == nil {
			if needsJudge {
				res.Skipped = append(res.Skipped, SkippedCandidate{
					ID:     c.ID,
					Reason: "candidate is ungraded (missing judge score)",
				})
				continue
			}
		} else {
			if policy.MinScoreFrac > 0 && c.JudgeScore.Frac < policy.MinScoreFrac {
				res.Skipped = append(res.Skipped, SkippedCandidate{
					ID:     c.ID,
					Reason: fmt.Sprintf("judge score %.2f%% < min %.2f%%", c.JudgeScore.Frac*100, policy.MinScoreFrac*100),
				})
				continue
			}
			if policy.RequireCIPass && (c.JudgeScore.CIOK == nil || !*c.JudgeScore.CIOK) {
				res.Skipped = append(res.Skipped, SkippedCandidate{
					ID:     c.ID,
					Reason: "CI failed or missing on source task",
				})
				continue
			}
			if policy.RequireCleanStatic && c.JudgeScore.StaticBlocking > 0 {
				res.Skipped = append(res.Skipped, SkippedCandidate{
					ID:     c.ID,
					Reason: fmt.Sprintf("source task had %d blocking static anti-pattern(s)", c.JudgeScore.StaticBlocking),
				})
				continue
			}
			if c.JudgeScore.FailFirstRepros > 0 {
				res.Skipped = append(res.Skipped, SkippedCandidate{
					ID:     c.ID,
					Reason: fmt.Sprintf("source task had %d confirmed fail-first defect(s)", c.JudgeScore.FailFirstRepros),
				})
				continue
			}
			if policy.RequireLLMJudgePass && c.JudgeScore.LLMJudgeVerdict != "pass" && c.JudgeScore.LLMJudgeVerdict != "minor_issues" {
				res.Skipped = append(res.Skipped, SkippedCandidate{
					ID:     c.ID,
					Reason: fmt.Sprintf("LLM judge verdict %q did not pass", c.JudgeScore.LLMJudgeVerdict),
				})
				continue
			}
			if policy.MaxBlockingFindings != nil && *policy.MaxBlockingFindings >= 0 {
				totalBlocking := c.JudgeScore.StaticBlocking + c.JudgeScore.LLMBlocking + c.JudgeScore.FailFirstRepros
				if totalBlocking > *policy.MaxBlockingFindings {
					res.Skipped = append(res.Skipped, SkippedCandidate{
						ID:     c.ID,
						Reason: fmt.Sprintf("blocking findings %d > max %d", totalBlocking, *policy.MaxBlockingFindings),
					})
					continue
				}
			}
		}

		if minConfRank > 0 && confidenceRank(c.ConfidenceLevel) < minConfRank {
			res.Skipped = append(res.Skipped, SkippedCandidate{
				ID:     c.ID,
				Reason: fmt.Sprintf("confidence %q < min %q", c.ConfidenceLevel, policy.MinConfidence),
			})
			continue
		}

		if len(c.Edits) > 0 {
			hasAllowed := false
			for _, ed := range c.Edits {
				if allowed[strings.ToLower(strings.TrimSpace(ed.Verdict))] {
					hasAllowed = true
					break
				}
			}
			if !hasAllowed {
				res.Skipped = append(res.Skipped, SkippedCandidate{
					ID:     c.ID,
					Reason: "no component edits matched allowed_verdicts",
				})
				continue
			}
		}

		if len(c.ModifiedFiles) == 0 && strings.TrimSpace(c.Lesson) == "" {
			res.Skipped = append(res.Skipped, SkippedCandidate{
				ID:     c.ID,
				Reason: "no harness file diffs or transferable lesson",
			})
			continue
		}

		res.Eligible = append(res.Eligible, c)
	}
	return res
}

func confidenceRank(level string) int {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "high":
		return 3
	case "medium", "med":
		return 2
	case "low":
		return 1
	default:
		return 0
	}
}

// StageProposal creates a staged promotion bundle under `<PromotionsRoot>/<promo-id>/`
// without modifying `TargetHarness`.
func StageProposal(ctx context.Context, opts StageOptions) (Proposal, error) {
	if strings.TrimSpace(opts.PromotionsRoot) == "" {
		return Proposal{}, errors.New("promote: PromotionsRoot is required")
	}
	if strings.TrimSpace(opts.Policy.TargetHarness) == "" {
		return Proposal{}, errors.New("promote: TargetHarness is required")
	}
	if len(opts.Candidates) == 0 {
		return Proposal{}, errors.New("promote: at least one eligible lesson candidate is required")
	}

	absPromoRoot, err := filepath.Abs(opts.PromotionsRoot)
	if err != nil {
		return Proposal{}, err
	}
	absTarget, err := filepath.Abs(opts.Policy.TargetHarness)
	if err != nil {
		return Proposal{}, err
	}

	mode := strings.ToLower(strings.TrimSpace(opts.Policy.Mode))
	if mode == "" {
		mode = "direct"
	}
	if mode != "direct" && mode != "curator" {
		return Proposal{}, fmt.Errorf("promote: invalid mode %q (expected direct or curator)", mode)
	}

	surf := tree.AgySurface()
	baseTree, rejected, err := tree.ReadTree(surf, absTarget)
	if err != nil {
		return Proposal{}, fmt.Errorf("promote: read target harness %s: %w", absTarget, err)
	}
	if len(rejected) > 0 {
		return Proposal{}, fmt.Errorf("promote: target harness has off-surface files: %v", rejected)
	}

	now := time.Now().UTC()
	promoID := "promo-" + now.Format("20060102T150405.000Z")
	promoID = strings.ReplaceAll(promoID, ".", "")
	promoDir := filepath.Join(absPromoRoot, promoID)
	stagedDir := filepath.Join(promoDir, "staged_harness")

	var (
		stagedTree tree.Tree
		rationale  string
	)
	switch mode {
	case "direct":
		stagedTree, rationale, err = stageDirect(surf, baseTree, opts.Candidates, opts.Policy)
	case "curator":
		if opts.Curator == nil {
			return Proposal{}, errors.New("promote: curator mode requires a configured proposer.Channel")
		}
		stagedTree, rationale, err = stageCurator(ctx, surf, absTarget, baseTree, opts.Candidates, opts.Policy, promoID, opts.Curator)
	}
	if err != nil {
		return Proposal{}, err
	}

	budget := opts.Policy.AlwaysOnBudgetBytes
	if budget <= 0 || budget > surf.AlwaysOnMax {
		budget = surf.AlwaysOnMax
	}
	// Ensure any newly staged skills have autotrigger lines if not already referenced.
	_ = tree.Autotrigger(surf, stagedTree, budget)

	valSummary := ValidateStagedTree(ctx, surf, baseTree, stagedTree, budget)
	diffs := eval.DiffHarnessTrees(baseTree, stagedTree, opts.Policy.ExcludePaths)

	if err := tree.WriteTree(surf, stagedTree, stagedDir, false); err != nil {
		return Proposal{}, fmt.Errorf("promote: write staged harness: %w", err)
	}
	afterFP, fpErr := runmark.Fingerprint(stagedDir)
	if fpErr != nil {
		return Proposal{}, fmt.Errorf("promote: fingerprint staged harness: %w", fpErr)
	}

	var combinedDiff strings.Builder
	for _, d := range diffs {
		combinedDiff.WriteString(d.UnifiedDiff)
		if !strings.HasSuffix(d.UnifiedDiff, "\n") {
			combinedDiff.WriteByte('\n')
		}
	}
	diffPath := filepath.Join(promoDir, "diff.patch")
	if err := fsx.AtomicWrite(diffPath, []byte(combinedDiff.String()), 0o644); err != nil {
		return Proposal{}, err
	}

	lessonIDs := make([]string, 0, len(opts.Candidates))
	for _, c := range opts.Candidates {
		lessonIDs = append(lessonIDs, c.ID)
	}

	prop := Proposal{
		ID:               promoID,
		CreatedAt:        now.Format(time.RFC3339),
		UpdatedAt:        now.Format(time.RFC3339),
		Status:           "staged",
		Mode:             mode,
		TargetHarness:    absTarget,
		PromotionsRoot:   absPromoRoot,
		LessonIDs:        lessonIDs,
		Lessons:          opts.Candidates,
		SelectedFiles:    opts.Policy.SelectedFiles,
		Rationale:        rationale,
		StagedHarnessDir: stagedDir,
		AfterHarnessFP:   afterFP,
		DiffPath:         diffPath,
		Diffs:            diffs,
		Validation:       valSummary,
	}
	if err := saveProposalFiles(promoDir, prop); err != nil {
		return Proposal{}, err
	}
	return prop, nil
}

func stageDirect(surf tree.SurfaceSpec, baseTree tree.Tree, cands []eval.LessonCandidate, policy Policy) (tree.Tree, string, error) {
	staged := make(tree.Tree, len(baseTree))
	for k, v := range baseTree {
		staged[k] = v
	}

	fileFilter := make(map[string]bool, len(policy.SelectedFiles))
	for _, f := range policy.SelectedFiles {
		if t := strings.TrimSpace(f); t != "" {
			fileFilter[filepath.ToSlash(t)] = true
		}
	}

	allowedVerdicts := make(map[string]bool)
	for _, v := range policy.AllowedVerdicts {
		allowedVerdicts[strings.ToLower(strings.TrimSpace(v))] = true
	}
	if len(allowedVerdicts) == 0 {
		allowedVerdicts["helped"] = true
	}
	if policy.IncludeConfounded {
		allowedVerdicts["confounded"] = true
	}

	var notes []string
	appliedCount := 0
	for _, c := range cands {
		candTree, _, err := tree.ReadTree(surf, c.HarnessDir)
		if err != nil {
			return nil, "", fmt.Errorf("promote: read candidate harness %s: %w", c.HarnessDir, err)
		}

		// Map component paths mentioned with an allowed verdict in EXPERIENCE.md.
		verdictAllowedPaths := make(map[string]bool)
		for _, ed := range c.Edits {
			if allowedVerdicts[strings.ToLower(strings.TrimSpace(ed.Verdict))] {
				verdictAllowedPaths[filepath.ToSlash(strings.TrimSpace(ed.Component))] = true
			}
		}

		diffs := eval.DiffHarnessTrees(baseTree, candTree, policy.ExcludePaths)
		var copied []string
		for _, d := range diffs {
			if len(fileFilter) > 0 && !fileFilter[d.Path] {
				continue
			}
			// When no explicit fileFilter is given and EXPERIENCE.md has verdict rows,
			// prefer only components whose verdict matched allowed_verdicts.
			if len(fileFilter) == 0 && len(verdictAllowedPaths) > 0 && !verdictAllowedPaths[d.Path] {
				continue
			}
			if body, ok := candTree[d.Path]; ok {
				staged[d.Path] = body
				copied = append(copied, d.Path)
				appliedCount++
			}
		}
		if len(copied) > 0 {
			notes = append(notes, fmt.Sprintf("%s -> %s", c.ID, strings.Join(copied, ", ")))
		}
	}

	rationale := fmt.Sprintf("Direct staging of %d file update(s) from %d lesson(s).", appliedCount, len(cands))
	if len(notes) > 0 {
		rationale += "\n" + strings.Join(notes, "\n")
	}
	return staged, rationale, nil
}

func stageCurator(
	ctx context.Context,
	surf tree.SurfaceSpec,
	absTarget string,
	baseTree tree.Tree,
	cands []eval.LessonCandidate,
	policy Policy,
	promoID string,
	curator proposer.Channel,
) (tree.Tree, string, error) {
	ctxDir, err := os.MkdirTemp("", "harness2-promote-curator-")
	if err != nil {
		return nil, "", err
	}
	defer func() {
		_ = os.RemoveAll(ctxDir)
	}()

	// Stage a clean copy of the target harness under `<ctxDir>/harness/`.
	if err := tree.WriteTree(surf, baseTree, filepath.Join(ctxDir, "harness"), false); err != nil {
		return nil, "", fmt.Errorf("promote curator: stage base harness: %w", err)
	}

	// Render evidence-backed lesson cards without exposing any grader-verdict tripwire phrases.
	var lb strings.Builder
	lb.WriteString("# Evidence-Backed Lessons for Base Harness Promotion\n\n")
	for _, c := range cands {
		fmt.Fprintf(&lb, "## Lesson: %s (domain=%s, confidence=%s)\n\n", c.ID, c.Domain, c.ConfidenceLevel)
		if c.Cue != "" {
			fmt.Fprintf(&lb, "- **Cue**: %s\n", c.Cue)
		}
		if c.Lesson != "" {
			fmt.Fprintf(&lb, "- **Lesson**: %s\n", c.Lesson)
		}
		if c.Evidence != "" {
			fmt.Fprintf(&lb, "- **Evidence**: %s\n", c.Evidence)
		}
		if len(c.Edits) > 0 {
			lb.WriteString("\n### Component Verdicts\n")
			for _, ed := range c.Edits {
				if ed.Verdict == "helped" || policy.IncludeConfounded && ed.Verdict == "confounded" {
					fmt.Fprintf(&lb, "- `%s` (%s): %s\n", ed.Component, ed.Verdict, ed.Change)
				}
			}
		}
		if len(c.ModifiedFiles) > 0 {
			lb.WriteString("\n### Candidate Diffs\n")
			for _, d := range c.ModifiedFiles {
				fmt.Fprintf(&lb, "\n#### `%s` (%s)\n```diff\n%s\n```\n", d.Path, d.Status, d.UnifiedDiff)
			}
		}
		lb.WriteString("\n---\n\n")
	}
	if err := os.WriteFile(filepath.Join(ctxDir, "lessons.md"), []byte(lb.String()), 0o644); err != nil {
		return nil, "", err
	}

	budget := policy.AlwaysOnBudgetBytes
	if budget <= 0 || budget > surf.AlwaysOnMax {
		budget = surf.AlwaysOnMax
	}
	mission := fmt.Sprintf(
		"You are curating durable, repo-agnostic improvements into the base Go engineering harness at `context/harness/` (source: `%s`).\n"+
			"Read `context/lessons.md` and inspect `context/harness/`.\n\n"+
			"Rules:\n"+
			"1. Distill ONLY general, reusable lessons that transfer across Go repositories. Strip out any single-task or single-repo overfitting.\n"+
			"2. Prefer concise edits to existing skills/subagents/scripts or adding a focused on-demand skill under `context/harness/skills/<name>/SKILL.md` (with a 1-line trigger in `context/harness/guardrails.md`).\n"+
			"3. Keep total always-on files (`system.md`, `guardrails.md`, `memory.md`, `tool_guidance.md`) strictly under %d UTF-8 bytes.\n"+
			"4. Do NOT add placeholder README.md files or any benchmark/grader references.\n"+
			"5. Edit files directly inside `context/harness/` and finish with a short bullet summary of what you promoted and why.\n",
		filepath.Base(absTarget), budget,
	)

	reply, err := curator.Call(ctx, proposer.CallRequest{
		Label:      promoID,
		Mission:    mission,
		ContextDir: ctxDir,
		Harvest:    "context/harness",
	})
	if err != nil {
		return nil, "", fmt.Errorf("promote curator call: %w", err)
	}
	if !reply.OK || reply.WorkspacePath == "" {
		msg := strings.TrimSpace(reply.Error)
		if msg == "" {
			msg = "curator returned empty harvested workspace (expected edits in context/harness/)"
		}
		return nil, "", fmt.Errorf("promote curator failed: %s", msg)
	}
	harvestDir := reply.WorkspacePath
	if _, statErr := os.Stat(filepath.Join(reply.WorkspacePath, "harness")); statErr == nil {
		harvestDir = filepath.Join(reply.WorkspacePath, "harness")
	}
	stagedTree, rejected, err := tree.ReadTree(surf, harvestDir)
	if err != nil {
		return nil, "", fmt.Errorf("promote curator read harvested harness: %w", err)
	}
	if len(rejected) > 0 {
		return nil, "", fmt.Errorf("promote curator produced off-surface files: %v", rejected)
	}
	return stagedTree, strings.TrimSpace(reply.Text), nil
}

// ValidateStagedTree runs full surface validation, AlwaysOn byte-budget checks,
// Go script compilation checks, and grader-verdict tripwire checks.
func ValidateStagedTree(
	ctx context.Context,
	surf tree.SurfaceSpec,
	baseTree, stagedTree tree.Tree,
	budgetBytes int,
) ValidationSummary {
	beforeBytes := tree.AlwaysOnSize(surf, tree.AlwaysOnText(surf, baseTree))
	afterBytes := tree.AlwaysOnSize(surf, tree.AlwaysOnText(surf, stagedTree))
	if budgetBytes <= 0 || budgetBytes > surf.AlwaysOnMax {
		budgetBytes = surf.AlwaysOnMax
	}

	vs := ValidationSummary{
		Valid:               true,
		AlwaysOnBytesBefore: beforeBytes,
		AlwaysOnBytesAfter:  afterBytes,
		AlwaysOnBudgetBytes: budgetBytes,
		ComponentsBefore:    library.Inventory(surf, baseTree),
		ComponentsAfter:     library.Inventory(surf, stagedTree),
	}

	if afterBytes > budgetBytes {
		vs.Valid = false
		vs.Errors = append(vs.Errors, fmt.Sprintf("always-on size %d bytes exceeds budget %d bytes", afterBytes, budgetBytes))
	}
	if err := tree.AssertTreeHasNoGraderVerdicts(stagedTree); err != nil {
		vs.Valid = false
		vs.Errors = append(vs.Errors, err.Error())
	}
	if _, err := tree.Validate(ctx, surf, stagedTree, tree.ValidateOptions{
		AllowSubagents:  true,
		ReservedScripts: DefaultReservedScripts,
	}); err != nil {
		vs.Valid = false
		vs.Errors = append(vs.Errors, err.Error())
	}
	return vs
}

// ApplyProposal re-validates a staged proposal, saves a backup of TargetHarness,
// writes the staged harness atomically, and records the mutation in ledger.json.
func ApplyProposal(ctx context.Context, promotionsRoot, promoID string) (Proposal, error) {
	prop, promoDir, err := loadProposalWithDir(promotionsRoot, promoID)
	if err != nil {
		return Proposal{}, err
	}
	if prop.Status != "staged" {
		return prop, fmt.Errorf("promote: proposal %s has status %q (must be staged)", promoID, prop.Status)
	}

	surf := tree.AgySurface()
	baseTree, _, err := tree.ReadTree(surf, prop.TargetHarness)
	if err != nil {
		return Proposal{}, fmt.Errorf("promote apply: read target harness: %w", err)
	}
	if prop.AfterHarnessFP != "" {
		gotFP, fpErr := runmark.Fingerprint(prop.StagedHarnessDir)
		if fpErr != nil {
			return Proposal{}, fmt.Errorf("promote apply: fingerprint staged harness: %w", fpErr)
		}
		if gotFP != prop.AfterHarnessFP {
			return Proposal{}, fmt.Errorf("promote apply: staged harness fingerprint mismatch (got %s, want %s)", gotFP, prop.AfterHarnessFP)
		}
	}
	stagedTree, rejected, err := tree.ReadTree(surf, prop.StagedHarnessDir)
	if err != nil {
		return Proposal{}, fmt.Errorf("promote apply: read staged harness: %w", err)
	}
	if len(rejected) > 0 {
		return Proposal{}, fmt.Errorf("promote apply: staged harness has off-surface files: %v", rejected)
	}

	val := ValidateStagedTree(ctx, surf, baseTree, stagedTree, prop.Validation.AlwaysOnBudgetBytes)
	prop.Validation = val
	if !val.Valid {
		_ = saveProposalFiles(promoDir, prop)
		return prop, fmt.Errorf("promote apply blocked by validation: %s", strings.Join(val.Errors, "; "))
	}

	backupDir := filepath.Join(promoDir, "backup_harness")
	if err := os.RemoveAll(backupDir); err != nil {
		return Proposal{}, err
	}
	if err := fsx.CopyTree(prop.TargetHarness, backupDir, nil); err != nil {
		return Proposal{}, fmt.Errorf("promote apply: backup target harness: %w", err)
	}

	if err := tree.WriteTree(surf, stagedTree, prop.TargetHarness, false); err != nil {
		return Proposal{}, fmt.Errorf("promote apply: write target harness: %w", err)
	}

	now := time.Now().UTC().Format(time.RFC3339)
	prop.BackupHarnessDir = backupDir
	prop.Status = "applied"
	prop.UpdatedAt = now
	if err := saveProposalFiles(promoDir, prop); err != nil {
		if backupTree, _, bErr := tree.ReadTree(surf, backupDir); bErr == nil {
			_ = tree.WriteTree(surf, backupTree, prop.TargetHarness, false)
		}
		return Proposal{}, err
	}

	changed := make([]string, 0, len(prop.Diffs))
	for _, d := range prop.Diffs {
		changed = append(changed, d.Path)
	}
	if err := appendLedger(prop.PromotionsRoot, LedgerEntry{
		Timestamp:     now,
		Action:        "apply",
		ProposalID:    prop.ID,
		TargetHarness: prop.TargetHarness,
		Mode:          prop.Mode,
		LessonIDs:     prop.LessonIDs,
		ChangedFiles:  changed,
		AlwaysOnBytes: prop.Validation.AlwaysOnBytesAfter,
	}); err != nil {
		return prop, err
	}
	return prop, nil
}

// RollbackProposal restores TargetHarness from an applied proposal's backup snapshot.
func RollbackProposal(promotionsRoot, promoID string) (Proposal, error) {
	prop, promoDir, err := loadProposalWithDir(promotionsRoot, promoID)
	if err != nil {
		return Proposal{}, err
	}
	if prop.Status != "applied" {
		return prop, fmt.Errorf("promote rollback: proposal %s has status %q (must be applied)", promoID, prop.Status)
	}
	if prop.BackupHarnessDir == "" {
		return prop, fmt.Errorf("promote rollback: proposal %s has no backup directory", promoID)
	}

	surf := tree.AgySurface()
	backupTree, rejected, err := tree.ReadTree(surf, prop.BackupHarnessDir)
	if err != nil {
		return Proposal{}, fmt.Errorf("promote rollback: read backup harness: %w", err)
	}
	if len(rejected) > 0 {
		return Proposal{}, fmt.Errorf("promote rollback: backup harness has off-surface files: %v", rejected)
	}
	if err := tree.WriteTree(surf, backupTree, prop.TargetHarness, false); err != nil {
		return Proposal{}, fmt.Errorf("promote rollback: restore target harness: %w", err)
	}

	now := time.Now().UTC().Format(time.RFC3339)
	prop.Status = "rolled_back"
	prop.UpdatedAt = now
	if err := saveProposalFiles(promoDir, prop); err != nil {
		return Proposal{}, err
	}

	if err := appendLedger(prop.PromotionsRoot, LedgerEntry{
		Timestamp:     now,
		Action:        "rollback",
		ProposalID:    prop.ID,
		TargetHarness: prop.TargetHarness,
		Mode:          prop.Mode,
		LessonIDs:     prop.LessonIDs,
		AlwaysOnBytes: prop.Validation.AlwaysOnBytesBefore,
	}); err != nil {
		return prop, err
	}
	return prop, nil
}

// LoadProposal loads a single proposal by ID from promotionsRoot.
func LoadProposal(promotionsRoot, promoID string) (Proposal, error) {
	p, _, err := loadProposalWithDir(promotionsRoot, promoID)
	return p, err
}

func loadProposalWithDir(promotionsRoot, promoID string) (Proposal, string, error) {
	absRoot, err := filepath.Abs(promotionsRoot)
	if err != nil {
		return Proposal{}, "", err
	}
	cleanID := filepath.Base(strings.TrimSpace(promoID))
	if cleanID == "" || cleanID == "." || cleanID == ".." {
		return Proposal{}, "", fmt.Errorf("promote: invalid proposal ID %q", promoID)
	}
	dir := filepath.Join(absRoot, cleanID)
	raw, err := os.ReadFile(filepath.Join(dir, "proposal.json"))
	if err != nil {
		return Proposal{}, "", fmt.Errorf("promote: read proposal %s: %w", cleanID, err)
	}
	var p Proposal
	if err := json.Unmarshal(raw, &p); err != nil {
		return Proposal{}, "", fmt.Errorf("promote: parse proposal %s: %w", cleanID, err)
	}
	return p, dir, nil
}

// ListProposals returns all proposals stored under promotionsRoot sorted newest-first.
func ListProposals(promotionsRoot string) ([]Proposal, error) {
	matches, err := filepath.Glob(filepath.Join(promotionsRoot, "*", "proposal.json"))
	if err != nil {
		return nil, err
	}
	var out []Proposal
	for _, mp := range matches {
		raw, rErr := os.ReadFile(mp)
		if rErr != nil {
			continue
		}
		var p Proposal
		if json.Unmarshal(raw, &p) == nil && p.ID != "" {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b Proposal) int {
		if c := cmp.Compare(b.CreatedAt, a.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(b.ID, a.ID)
	})
	return out, nil
}

// LoadLedger reads the promotion ledger from `<promotionsRoot>/ledger.json`.
func LoadLedger(promotionsRoot string) ([]LedgerEntry, error) {
	path := filepath.Join(promotionsRoot, "ledger.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var entries []LedgerEntry
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, err
	}
	return entries, nil
}

func appendLedger(promotionsRoot string, entry LedgerEntry) error {
	entries, err := LoadLedger(promotionsRoot)
	if err != nil {
		return err
	}
	entries = append(entries, entry)
	enc, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	return fsx.AtomicWrite(filepath.Join(promotionsRoot, "ledger.json"), append(enc, '\n'), 0o644)
}

func saveProposalFiles(promoDir string, prop Proposal) error {
	valEnc, err := json.MarshalIndent(prop.Validation, "", "  ")
	if err != nil {
		return err
	}
	if err := fsx.AtomicWrite(filepath.Join(promoDir, "validation.json"), append(valEnc, '\n'), 0o644); err != nil {
		return err
	}
	propEnc, err := json.MarshalIndent(prop, "", "  ")
	if err != nil {
		return err
	}
	return fsx.AtomicWrite(filepath.Join(promoDir, "proposal.json"), append(propEnc, '\n'), 0o644)
}
