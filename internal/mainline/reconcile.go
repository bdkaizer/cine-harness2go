package mainline

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/core/library"
	"github.com/bdkaizer/cine-harness2go/internal/core/store"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
	"github.com/bdkaizer/cine-harness2go/internal/fsx"
	"github.com/bdkaizer/cine-harness2go/internal/ledgerdoc"
	"github.com/bdkaizer/cine-harness2go/internal/procx"
)

// Promotion statuses persisted in `<run-dir>/pending_promotions/<task-id>.json`.
const (
	StatusPendingMerge = "pending_merge"
	StatusPromoted     = "promoted"
	StatusRejected     = "rejected"
)

// PendingPromotion holds a candidate lesson and/or harness tree staged by
// [Run], gated on human merge onto `main` before [Reconcile] admits it into
// the live domain library or SQLite `lessons` store.
type PendingPromotion struct {
	TaskID            string              `json:"task_id"`
	BacklogID         string              `json:"backlog_id,omitempty"`
	Repo              string              `json:"repo"`
	Domain            string              `json:"domain"`
	Branch            string              `json:"branch"`
	PRTitle           string              `json:"pr_title"`
	BaseSHA           string              `json:"base_sha"`
	PatchSHA256       string              `json:"patch_sha256"`
	PatchID           string              `json:"patch_id,omitempty"`
	ExportedPatchPath string              `json:"exported_patch_path"`
	Experience        *library.Experience `json:"experience,omitempty"`
	HarnessTree       tree.Tree           `json:"harness_tree,omitempty"`
	AdoptedLabel      string              `json:"adopted_label,omitempty"`
	AdoptedWhy        string              `json:"adopted_why,omitempty"`
	Status            string              `json:"status"` // pending_merge | promoted | rejected
	MergedSHA         string              `json:"merged_sha,omitempty"`
	CreatedAt         string              `json:"created_at"`
	UpdatedAt         string              `json:"updated_at"`
}

func stagePendingPromotion(
	ctx context.Context,
	absRunDir string,
	tk TaskSpec,
	wOut WorkerOutput,
	patchBytes []byte,
	patchSHA string,
	exportedPatch string,
	now time.Time,
) (string, error) {
	baseSHA := strings.ToLower(strings.TrimSpace(wOut.BaseSHA))
	if !hexSHARe.MatchString(baseSHA) {
		return "", fmt.Errorf("%w: valid base_sha is required to stage promotion (got %q)", ErrInvalid, wOut.BaseSHA)
	}
	if err := assertPromotionUntainted(ctx, wOut.Experience, wOut.HarnessTree, wOut.AdoptedLabel, wOut.AdoptedWhy); err != nil {
		return "", err
	}
	patchID, err := ComputePatchID(ctx, patchBytes)
	if err != nil {
		return "", err
	}
	ts := now.UTC().Format(time.RFC3339)
	prop := PendingPromotion{
		TaskID:            tk.ID,
		BacklogID:         tk.BacklogID,
		Repo:              tk.Repo,
		Domain:            tk.Domain,
		Branch:            tk.Branch,
		PRTitle:           tk.Title,
		BaseSHA:           baseSHA,
		PatchSHA256:       patchSHA,
		PatchID:           patchID,
		ExportedPatchPath: exportedPatch,
		Experience:        wOut.Experience,
		HarnessTree:       wOut.HarnessTree,
		AdoptedLabel:      wOut.AdoptedLabel,
		AdoptedWhy:        wOut.AdoptedWhy,
		Status:            StatusPendingMerge,
		CreatedAt:         ts,
		UpdatedAt:         ts,
	}
	dst := filepath.Join(absRunDir, "pending_promotions", Slug(tk.ID)+".json")
	raw, err := json.MarshalIndent(prop, "", "  ")
	if err != nil {
		return "", err
	}
	if err := fsx.AtomicWrite(dst, append(raw, '\n'), 0o600); err != nil {
		return "", err
	}
	return dst, nil
}

func assertPromotionUntainted(ctx context.Context, exp *library.Experience, tr tree.Tree, adoptedLabel, adoptedWhy string) error {
	check := make(tree.Tree, len(tr)+1)
	for k, v := range tr {
		check[k] = v
	}
	var metaParts []string
	if exp != nil {
		metaParts = append(metaParts, exp.Cue, exp.Lesson, exp.Evidence, exp.Confidence, exp.Edits)
	}
	if adoptedLabel != "" || adoptedWhy != "" {
		metaParts = append(metaParts, adoptedLabel, adoptedWhy)
	}
	if len(metaParts) > 0 {
		check["_experience.md"] = strings.Join(metaParts, "\n")
	}
	if len(check) == 0 {
		return nil
	}
	if err := tree.AssertTreeHasNoGraderVerdicts(check); err != nil {
		return fmt.Errorf("mainline: tainted candidate lesson rejected: %w", err)
	}
	if len(tr) > 0 {
		if _, err := tree.Validate(ctx, tree.AgySurface(), tr, tree.ValidateOptions{}); err != nil {
			return fmt.Errorf("mainline: invalid candidate harness tree: %w", err)
		}
	}
	return nil
}

// ReconcileOptions configures [Reconcile].
type ReconcileOptions struct {
	RunDir         string
	ReposRoot      string
	TargetBranch   string // defaults to "main"
	LibraryRoot    string // optional live shared library root (`<LibraryRoot>/<domain>`, matching godev.RunWorkBatch)
	RecursionMode  string // defaults to "agg"
	Store          *store.Store
	ResolveBacklog bool     // when true, also move merged BacklogID items to ## Resolved in docs/REVIEW_BACKLOG.md
	RejectIDs      []string // task IDs explicitly rejected by human review (never promoted)
	Now            func() time.Time
}

// ReconcileItem reports the reconciliation outcome for one staged task.
type ReconcileItem struct {
	TaskID          string `json:"task_id"`
	BacklogID       string `json:"backlog_id,omitempty"`
	Repo            string `json:"repo"`
	Status          string `json:"status"`
	MergedSHA       string `json:"merged_sha,omitempty"`
	LessonPromoted  bool   `json:"lesson_promoted"`
	BacklogResolved bool   `json:"backlog_resolved,omitempty"`
}

// ReconcileSummary summarizes one `mainline reconcile` pass.
type ReconcileSummary struct {
	RunDir   string          `json:"run_dir"`
	Total    int             `json:"total"`
	Promoted int             `json:"promoted"`
	Pending  int             `json:"pending"`
	Rejected int             `json:"rejected"`
	Items    []ReconcileItem `json:"items"`
}

// Reconcile inspects staged proposals under `<RunDir>/pending_promotions/` and
// promotes lessons ONLY for patches that have landed on the target repository's
// `main` branch (`DetectMergedCommit`). Unmerged or rejected tasks never write
// to the library or SQLite `lessons` store.
func Reconcile(ctx context.Context, opts ReconcileOptions) (ReconcileSummary, error) {
	if strings.TrimSpace(opts.RunDir) == "" || strings.TrimSpace(opts.ReposRoot) == "" {
		return ReconcileSummary{}, fmt.Errorf("%w: run_dir and repos_root are required", ErrInvalid)
	}
	absRunDir, err := filepath.Abs(opts.RunDir)
	if err != nil {
		return ReconcileSummary{}, err
	}
	reg, err := ledgerdoc.NewRegistry(opts.ReposRoot, nil)
	if err != nil {
		return ReconcileSummary{}, err
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	targetBranch := strings.TrimSpace(opts.TargetBranch)
	if targetBranch == "" {
		targetBranch = "main"
	}
	if strings.HasPrefix(targetBranch, "-") || strings.Contains(targetBranch, "..") {
		return ReconcileSummary{}, fmt.Errorf("%w: target branch %q", ErrInvalid, targetBranch)
	}
	recMode := strings.TrimSpace(opts.RecursionMode)
	if recMode == "" {
		recMode = "agg"
	}

	dir := filepath.Join(absRunDir, "pending_promotions")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ReconcileSummary{RunDir: absRunDir}, nil
		}
		return ReconcileSummary{}, fmt.Errorf("mainline: read pending_promotions: %w", err)
	}

	var files []string
	for _, e := range entries {
		if e.Type().IsRegular() && strings.HasSuffix(e.Name(), ".json") {
			files = append(files, filepath.Join(dir, e.Name()))
		}
	}
	slices.Sort(files)

	rejectSet := map[string]bool{}
	for _, id := range opts.RejectIDs {
		trimmed := strings.TrimSpace(id)
		if trimmed != "" {
			rejectSet[strings.ToLower(trimmed)] = true
			rejectSet[Slug(trimmed)] = true
		}
	}

	sum := ReconcileSummary{RunDir: absRunDir}
	for _, pFile := range files {
		prop, lErr := loadPendingPromotion(pFile)
		if lErr != nil {
			return sum, lErr
		}
		if err := ValidateRepo(prop.Repo); err != nil {
			return sum, err
		}
		sum.Total++
		item := ReconcileItem{
			TaskID:    prop.TaskID,
			BacklogID: prop.BacklogID,
			Repo:      prop.Repo,
			Status:    prop.Status,
			MergedSHA: prop.MergedSHA,
		}

		// Already terminal: count and skip idempotently.
		if prop.Status == StatusPromoted {
			sum.Promoted++
			sum.Items = append(sum.Items, item)
			continue
		}
		if prop.Status == StatusRejected {
			sum.Rejected++
			sum.Items = append(sum.Items, item)
			continue
		}

		// Explicit human rejection: mark rejected and never promote.
		if rejectSet[strings.ToLower(prop.TaskID)] || rejectSet[Slug(prop.TaskID)] {
			prop.Status = StatusRejected
			prop.UpdatedAt = nowFn().UTC().Format(time.RFC3339)
			if err := savePendingPromotion(pFile, prop); err != nil {
				return sum, err
			}
			item.Status = StatusRejected
			sum.Rejected++
			sum.Items = append(sum.Items, item)
			continue
		}

		repoDir, err := reg.RepoDir(prop.Repo)
		if err != nil {
			return sum, err
		}
		mergedSHA, err := DetectMergedCommit(ctx, repoDir, targetBranch, prop)
		if err != nil {
			return sum, err
		}
		if mergedSHA == "" {
			// Patch has NOT been merged onto main yet -> zero lesson promotion!
			sum.Pending++
			sum.Items = append(sum.Items, item)
			continue
		}

		if err := assertPromotionUntainted(ctx, prop.Experience, prop.HarnessTree, prop.AdoptedLabel, prop.AdoptedWhy); err != nil {
			return sum, err
		}

		lessonPromoted := false
		if opts.Store != nil && library.HasExperience(prop.Experience) {
			ev := strings.TrimSpace(prop.Experience.Evidence)
			cite := "merged commit " + mergedSHA[:min(12, len(mergedSHA))]
			if ev == "" {
				ev = cite
			} else if !strings.Contains(ev, mergedSHA[:min(7, len(mergedSHA))]) {
				ev = ev + " (" + cite + ")"
			}
			lessonID := "ml-" + prop.Repo + "-" + Slug(prop.TaskID)
			if err := opts.Store.UpsertLesson(ctx, store.LessonRecord{
				LessonID:   lessonID,
				Suite:      "mainline",
				Mode:       recMode,
				Domain:     prop.Domain,
				SourceRun:  filepath.Base(absRunDir),
				SourceTask: prop.TaskID,
				TaskSlug:   Slug(prop.TaskID),
				Verdict:    "helped",
				Confidence: prop.Experience.Confidence,
				Cue:        prop.Experience.Cue,
				Lesson:     prop.Experience.Lesson,
				Evidence:   ev,
				Why:        prop.AdoptedWhy,
			}); err != nil {
				return sum, fmt.Errorf("mainline: store lesson for %s: %w", prop.TaskID, err)
			}
			lessonPromoted = true
		}

		if strings.TrimSpace(opts.LibraryRoot) != "" && len(prop.HarnessTree) > 0 && library.HasExperience(prop.Experience) {
			lib := library.New(opts.LibraryRoot, prop.Domain, tree.AgySurface())
			added, aErr := lib.AddCtx(ctx, prop.TaskID, prop.HarnessTree, library.AddOptions{
				Why:             prop.AdoptedWhy,
				Label:           prop.AdoptedLabel,
				Experience:      prop.Experience,
				RequireVerified: true,
				Verified:        true,
			})
			if aErr != nil {
				return sum, fmt.Errorf("mainline: promote harness tree for %s: %w", prop.TaskID, aErr)
			}
			if added != "" {
				lessonPromoted = true
			}
		}

		backlogResolved := false
		if opts.ResolveBacklog && strings.TrimSpace(prop.BacklogID) != "" {
			ref := mergedSHA[:min(7, len(mergedSHA))]
			uErr := reg.UpdateBacklog(ctx, prop.Repo, func(d *ledgerdoc.Doc) error {
				return d.Resolve(prop.BacklogID, ref)
			})
			if uErr == nil {
				backlogResolved = true
			} else if !errors.Is(uErr, ledgerdoc.ErrItemNotFound) {
				return sum, fmt.Errorf("mainline: resolve backlog %s: %w", prop.BacklogID, uErr)
			}
		}

		prop.Status = StatusPromoted
		prop.MergedSHA = mergedSHA
		prop.UpdatedAt = nowFn().UTC().Format(time.RFC3339)
		if err := savePendingPromotion(pFile, prop); err != nil {
			return sum, err
		}
		item.Status = StatusPromoted
		item.MergedSHA = mergedSHA
		item.LessonPromoted = lessonPromoted
		item.BacklogResolved = backlogResolved
		sum.Promoted++
		sum.Items = append(sum.Items, item)
	}
	return sum, nil
}

func loadPendingPromotion(path string) (PendingPromotion, error) {
	data, err := readCapped(path, maxProposalBytes)
	if err != nil {
		return PendingPromotion{}, err
	}
	var p PendingPromotion
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return PendingPromotion{}, fmt.Errorf("%w: decode %s: %w", ErrInvalid, path, err)
	}
	if !taskIDRe.MatchString(Slug(p.TaskID)) || strings.TrimSpace(p.Repo) == "" {
		return PendingPromotion{}, fmt.Errorf("%w: invalid proposal in %s", ErrInvalid, path)
	}
	return p, nil
}

func savePendingPromotion(path string, p PendingPromotion) error {
	raw, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return fsx.AtomicWrite(path, append(raw, '\n'), 0o600)
}

var hexSHARe = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

// DetectMergedCommit checks whether prop's patch has landed on targetBranch in
// repoDir strictly after BaseSHA, matching either `git patch-id --stable`
// (exact diff content across `git am`/rebase/cherry-pick) or exact commit
// subject (`PRTitle` or `PRTitle (#NN)` from GitHub squash-merge). Fail-closed:
// if BaseSHA is missing, malformed, or not an ancestor of targetBranch, it
// returns "" rather than scanning historical commits older than BaseSHA.
func DetectMergedCommit(ctx context.Context, repoDir, targetBranch string, prop PendingPromotion) (string, error) {
	baseSHA := strings.ToLower(strings.TrimSpace(prop.BaseSHA))
	if !hexSHARe.MatchString(baseSHA) {
		return "", nil
	}
	anc, err := procx.Run(ctx, procx.Spec{
		Bin:     "git",
		Args:    []string{"merge-base", "--is-ancestor", baseSHA, targetBranch},
		Dir:     repoDir,
		Timeout: 15 * time.Second,
	})
	if err != nil || anc.ExitCode != 0 {
		return "", nil
	}
	revRange := baseSHA + ".." + targetBranch

	// 1. Content match via `git log -p -n 500 <baseSHA>..<targetBranch> | git patch-id --stable`.
	if strings.TrimSpace(prop.PatchID) != "" {
		diffRes, dErr := procx.Run(ctx, procx.Spec{
			Bin:            "git",
			Args:           []string{"log", "-p", "--no-color", "-n", "500", revRange},
			Dir:            repoDir,
			Timeout:        30 * time.Second,
			MaxStdoutBytes: 32 << 20,
		})
		if dErr == nil && diffRes.ExitCode == 0 && strings.TrimSpace(diffRes.Stdout) != "" {
			pidRes, pErr := procx.Run(ctx, procx.Spec{
				Bin:            "git",
				Args:           []string{"patch-id", "--stable"},
				Stdin:          strings.NewReader(diffRes.Stdout),
				Timeout:        15 * time.Second,
				MaxStdoutBytes: 2 << 20,
			})
			if pErr == nil && pidRes.ExitCode == 0 {
				for ln := range strings.SplitSeq(pidRes.Stdout, "\n") {
					fields := strings.Fields(ln)
					if len(fields) >= 2 && fields[0] == prop.PatchID {
						return fields[1], nil
					}
				}
			}
		}
	}

	// 2. Subject match for GitHub squash-merges (`<PRTitle>` or `<PRTitle> (#NN)`).
	wantTitle := strings.TrimSpace(prop.PRTitle)
	if wantTitle == "" {
		return "", nil
	}
	subjRes, err := procx.Run(ctx, procx.Spec{
		Bin:            "git",
		Args:           []string{"log", "--format=%H\t%s", "-n", "500", revRange},
		Dir:            repoDir,
		Timeout:        15 * time.Second,
		MaxStdoutBytes: 2 << 20,
	})
	if err != nil {
		return "", fmt.Errorf("mainline: git log %s: %w", targetBranch, err)
	}
	if subjRes.ExitCode != 0 {
		return "", fmt.Errorf("mainline: git log %s exit %d: %s", targetBranch, subjRes.ExitCode, strings.TrimSpace(subjRes.Stderr))
	}
	for ln := range strings.SplitSeq(subjRes.Stdout, "\n") {
		sha, subj, ok := strings.Cut(strings.TrimSpace(ln), "\t")
		if !ok || sha == "" {
			continue
		}
		subj = strings.TrimSpace(subj)
		if subj == wantTitle || isSquashPRSubject(subj, wantTitle) {
			return sha, nil
		}
	}
	return "", nil
}

func isSquashPRSubject(subj, wantTitle string) bool {
	if !strings.HasPrefix(subj, wantTitle+" (#") || !strings.HasSuffix(subj, ")") {
		return false
	}
	num := strings.TrimSuffix(strings.TrimPrefix(subj, wantTitle+" (#"), ")")
	if num == "" {
		return false
	}
	for i := 0; i < len(num); i++ {
		if num[i] < '0' || num[i] > '9' {
			return false
		}
	}
	return true
}
