// Package evidence builds the on-disk `context/` evidence directory served to
// agentic proposer, selector, and reflection sessions, enforcing answer-key
// path filtering (`LeakGlobs`) and grader-verdict tripwires.
package evidence

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/bdkaizer/cine-harness2go/internal/bench"
	"github.com/bdkaizer/cine-harness2go/internal/core/spec"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
	"github.com/bdkaizer/cine-harness2go/internal/fsx"
)

// ErrArtifactSkipped indicates an in-bounds deliverable image or asset entry
// that was not produced or is a directory and should be skipped cleanly.
var ErrArtifactSkipped = errors.New("evidence: optional artifact missing or directory")

var fnmatchCache sync.Map // map[string]*compiledFnmatch

type compiledFnmatch struct {
	never bool
	re    *regexp.Regexp
}

const withheldNote = "CONTENTS ARE WITHHELD ON THIS PATH, DELIBERATELY. You are shown WHICH files the rollout\n" +
	"produced and not what is inside them. This is not an oversight and not a size budget:\n" +
	"on this benchmark the extracted-deliverable tree lives inside the same trial directory as\n" +
	"the grader's own output, so serving file bodies here once served the grader's pass rate\n" +
	"and failed-check names along with them. Reason about the work from the TRAJECTORY -- what\n" +
	"was attempted, what was observed, what the run did with what it saw -- and from the file\n" +
	"set itself, which is evidence in its own right: the task names the artifacts it expects,\n" +
	"so a missing or misnamed file is a finding. Do not ask for the contents and do not infer\n" +
	"that an unlisted file is empty.\n"

// ContextTree describes a materialized evidence workspace and renders the
// dynamic `Layout()` inventory included in `MISSION.md`.
type ContextTree struct {
	Root             string
	TaskID           string
	Rollouts         []string
	Deliverables     []string
	HarnessFiles     int
	Library          bool
	Pool             []string
	Failed           []string
	DeliverablesMode string
	SourceFiles      int
	Decisions        int
}

// Layout returns the human-readable inventory of materialized `context/*`
// entries, mentioning only directories that actually exist (`ContextTree.layout`).
func (c ContextTree) Layout() string {
	lines := []string{"context/task.md                  the task as the agent received it"}
	if c.SourceFiles > 0 {
		lines = append(lines, "context/source/                 task source materials")
	}
	if c.Decisions > 0 {
		lines = append(lines, "context/decisions/              earlier edits and composition decisions")
	}
	if len(c.Rollouts) > 0 {
		shown := c.Rollouts
		more := ""
		if len(shown) > 6 {
			more = fmt.Sprintf(" (+%d more)", len(shown)-6)
			shown = shown[:6]
		}
		mdNames := make([]string, len(shown))
		for i, r := range shown {
			mdNames[i] = r + ".md"
		}
		lines = append(lines, fmt.Sprintf("context/rollouts/               FULL trajectories: %s%s", strings.Join(mdNames, ", "), more))
	}
	if len(c.Deliverables) > 0 {
		if c.DeliverablesMode == spec.DeliverablesNames {
			lines = append(lines,
				"context/deliverables/<label>/    INDEX.md lists WHICH files each rollout produced -- names only.",
				"                                 File contents are deliberately not provided on this benchmark; work from the trajectories and the file set itself.",
			)
		} else {
			lines = append(lines,
				"context/deliverables/<label>/    the files each rollout produced, one per artifact (browse INDEX.md for the set)",
			)
		}
	}
	if c.HarnessFiles > 0 {
		lines = append(lines, fmt.Sprintf("context/harness/                the harness you are editing (%d files)", c.HarnessFiles))
	}
	if len(c.Pool) > 0 {
		lines = append(lines, fmt.Sprintf("context/pool/                   %d candidates, each with its harness and its rollout", len(c.Pool)))
	}
	if c.Library {
		lines = append(lines, "context/library/                earlier tasks in this area -- browse INDEX.md first, then open what looks relevant")
	}
	return strings.Join(lines, "\n")
}

// PoolItem supplies one candidate harness directory and its optional rollout
// for `context/pool/<label>/` during aggregation or reflection.
type PoolItem struct {
	Label      string
	HarnessDir string
	Rollout    *spec.RunView
}

// BuildOptions configures optional evidence sections in `Build`.
type BuildOptions struct {
	HarnessDir string
	LibraryDir string
	Pool       []PoolItem
	Decisions  map[string]string
	ObsTrunc   int // 0 defaults to adapter.Spec().ObsTrunc
}

// Build materializes `dest` with `task.md`, optional `source/`, `decisions/`,
// `rollouts/`, `deliverables/`, `harness/`, `pool/`, and `library/`, verifying
// both `AssertNoLeakPaths` and `AssertNoGraderVerdicts` before returning.
func Build(
	dest string,
	adapter bench.BenchmarkAdapter,
	taskID string,
	rollouts []spec.RunView,
	opts BuildOptions,
) (ContextTree, error) {
	if err := os.RemoveAll(dest); err != nil {
		return ContextTree{}, fmt.Errorf("evidence: clear %s: %w", dest, err)
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return ContextTree{}, fmt.Errorf("evidence: mkdir %s: %w", dest, err)
	}

	bs := adapter.Spec()
	trunc := opts.ObsTrunc
	if trunc <= 0 {
		trunc = bs.ObsTrunc
	}
	if trunc <= 0 {
		trunc = spec.DefaultObsTrunc
	}

	if err := os.WriteFile(filepath.Join(dest, "task.md"), []byte(adapter.TaskPrompt(taskID)), 0o644); err != nil {
		return ContextTree{}, fmt.Errorf("evidence: write task.md: %w", err)
	}

	sourceFiles, err := CopySource(adapter, taskID, dest)
	if err != nil {
		return ContextTree{}, err
	}

	if len(opts.Decisions) > 0 {
		decDir := filepath.Join(dest, "decisions")
		if err := os.MkdirAll(decDir, 0o755); err != nil {
			return ContextTree{}, fmt.Errorf("evidence: mkdir decisions: %w", err)
		}
		decLabels := make([]string, 0, len(opts.Decisions))
		for l := range opts.Decisions {
			decLabels = append(decLabels, l)
		}
		slices.Sort(decLabels)
		for _, l := range decLabels {
			if err := validatePathSegment(l, "decision label"); err != nil {
				return ContextTree{}, err
			}
			body := opts.Decisions[l]
			if body == "" {
				body = "No decision notes returned."
			}
			if err := os.WriteFile(filepath.Join(decDir, l+".md"), []byte(body), 0o644); err != nil {
				return ContextTree{}, fmt.Errorf("evidence: write decision %s: %w", l, err)
			}
		}
	}

	var gotR, gotD, failedR []string
	if len(rollouts) > 0 {
		if err := os.MkdirAll(filepath.Join(dest, "rollouts"), 0o755); err != nil {
			return ContextTree{}, err
		}
		if err := os.MkdirAll(filepath.Join(dest, "deliverables"), 0o755); err != nil {
			return ContextTree{}, err
		}
	}
	namesOnly := bs.ProposerDeliverables == spec.DeliverablesNames
	for _, r := range rollouts {
		failMsg, wErr := writeRollout(dest, r, adapter, trunc, namesOnly)
		if wErr != nil {
			return ContextTree{}, wErr
		}
		if failMsg != "" {
			failedR = append(failedR, failMsg)
		} else {
			gotR = append(gotR, r.Label)
		}
		gotD = append(gotD, r.Label)
	}

	nHarness := 0
	if opts.HarnessDir != "" && isDir(opts.HarnessDir) {
		if err := AssertNoLeakPaths(opts.HarnessDir, bs.LeakGlobs); err != nil {
			return ContextTree{}, err
		}
		nHarness, err = copyComponentTree(opts.HarnessDir, filepath.Join(dest, "harness"))
		if err != nil {
			return ContextTree{}, err
		}
	}

	gotPool, err := writePool(dest, opts.Pool, adapter, trunc, namesOnly)
	if err != nil {
		return ContextTree{}, err
	}

	hasLib := false
	if opts.LibraryDir != "" && isNonEmptyDir(opts.LibraryDir) {
		if err := AssertNoLeakPaths(opts.LibraryDir, bs.LeakGlobs); err != nil {
			return ContextTree{}, err
		}
		if err := fsx.CopyTree(opts.LibraryDir, filepath.Join(dest, "library"), nil); err != nil {
			return ContextTree{}, fmt.Errorf("evidence: copy library: %w", err)
		}
		hasLib = true
	}

	if err := AssertNoLeakPaths(dest, bs.LeakGlobs); err != nil {
		return ContextTree{}, err
	}
	if err := AssertNoGraderVerdicts(dest); err != nil {
		return ContextTree{}, err
	}

	if len(rollouts) > 0 && len(gotR) == 0 {
		shown := failedR
		if len(shown) > 4 {
			shown = shown[:4]
		}
		return ContextTree{}, fmt.Errorf(
			"no trajectory could be rendered for ANY rollout -- the proposer would be adapting on nothing: %s",
			strings.Join(shown, "; "),
		)
	}

	dMode := spec.DeliverablesContents
	if namesOnly {
		dMode = spec.DeliverablesNames
	}
	return ContextTree{
		Root:             dest,
		TaskID:           taskID,
		Rollouts:         gotR,
		Deliverables:     gotD,
		HarnessFiles:     nHarness,
		Library:          hasLib,
		Pool:             gotPool,
		Failed:           failedR,
		DeliverablesMode: dMode,
		SourceFiles:      sourceFiles,
		Decisions:        len(opts.Decisions),
	}, nil
}

// CopySource copies taskID's source files (when adapter implements
// `bench.TaskFilesProvider`) into `<root>/source`, omitting `LeakGlobs` and
// `__pycache__` files, and returns the count of copied files.
func CopySource(adapter bench.BenchmarkAdapter, taskID, root string) (int, error) {
	tfp, ok := adapter.(bench.TaskFilesProvider)
	if !ok {
		return 0, nil
	}
	src := tfp.TaskFiles(taskID)
	if src == "" || !isDir(src) {
		return 0, nil
	}
	rels, err := fsx.WalkFiles(src, nil)
	if err != nil {
		return 0, err
	}
	leakGlobs := adapter.Spec().LeakGlobs
	dst := filepath.Join(root, "source")
	count := 0
	for _, rel := range rels {
		if strings.Contains("/"+rel+"/", "/__pycache__/") {
			continue
		}
		if matchesAnyLeakGlob(rel, leakGlobs) {
			continue
		}
		srcFile := filepath.Join(src, filepath.FromSlash(rel))
		dstFile := filepath.Join(dst, filepath.FromSlash(rel))
		data, rErr := os.ReadFile(srcFile)
		if rErr != nil {
			return 0, fmt.Errorf("evidence: read source %s: %w", srcFile, rErr)
		}
		if err := os.MkdirAll(filepath.Dir(dstFile), 0o755); err != nil {
			return 0, err
		}
		if err := os.WriteFile(dstFile, data, 0o644); err != nil {
			return 0, err
		}
		count++
	}
	if count > 0 {
		if err := AssertNoLeakPaths(dst, leakGlobs); err != nil {
			return 0, err
		}
	}
	return count, nil
}

// Mission composes the short pointer prompt directing the model to inspect
// `context/` on disk.
func Mission(ct ContextTree, job string) string {
	parts := []string{
		strings.TrimSpace(job),
		"",
		"# YOUR EVIDENCE",
		"",
		"It is on disk, in `context/`. Read it -- do not answer from this message alone.",
		"",
		ct.Layout(),
		"",
		"Every trajectory EVENT is present: the trajectory was not clipped to fit this " +
			"mission. An individual observation may contain an explicit renderer-truncation " +
			"marker; that marker is ours, not behavior by the solver. Do not diagnose it as a " +
			"solver failure.",
		"",
		"Read `task.md` and the current harness first. Inventory every available rollout " +
			"or candidate and inspect each at least once before deciding. For a candidate, " +
			"compare what changed from its editing baseline, what behavior changed in its " +
			"rollout, what improved, and what regressed or remained unresolved. Then " +
			"deep-read the evidence relevant to any edit. Cite the specific trajectory " +
			"moment behind every change; one you cannot trace to a moment is speculation.",
	}
	return strings.Join(parts, "\n")
}

// AssertNoLeakPaths rejects any file under root whose slash-separated relative
// path matches a benchmark-declared answer-key pattern in patterns.
func AssertNoLeakPaths(root string, patterns []string) error {
	if len(patterns) == 0 || !isDir(root) {
		return nil
	}
	rels, err := fsx.WalkFiles(root, nil)
	if err != nil {
		return err
	}
	var hits []string
	for _, rel := range rels {
		if matchesAnyLeakGlob(rel, patterns) {
			hits = append(hits, rel)
		}
	}
	if len(hits) > 0 {
		slices.Sort(hits)
		if len(hits) > 8 {
			hits = hits[:8]
		}
		return fmt.Errorf("answer-key path(s) would enter model context: %s", strings.Join(hits, ", "))
	}
	return nil
}

// AssertNoGraderVerdicts delegates directory scanning to `tree.AssertDirHasNoGraderVerdicts`.
func AssertNoGraderVerdicts(root string) error {
	return tree.AssertDirHasNoGraderVerdicts(root)
}

func validatePathSegment(seg, kind string) error {
	if seg == "" || seg == "." || seg == ".." || strings.ContainsAny(seg, "/\\") || strings.ContainsRune(seg, '\x00') {
		return fmt.Errorf("evidence: invalid %s %q", kind, seg)
	}
	return nil
}

func writeRollout(dest string, r spec.RunView, adapter bench.BenchmarkAdapter, trunc int, namesOnly bool) (string, error) {
	if err := validatePathSegment(r.Label, "rollout label"); err != nil {
		return "", err
	}
	failure := ""
	traj, tErr := adapter.Trajectory(r.RunDir, trunc)
	if tErr != nil {
		traj = fmt.Sprintf("(trajectory unavailable: %v)", tErr)
		failure = fmt.Sprintf("%s: %v", r.Label, tErr)
	}
	if err := os.WriteFile(filepath.Join(dest, "rollouts", r.Label+".md"), []byte(traj), 0o644); err != nil {
		return "", err
	}

	var perFile map[string]string
	if namesOnly {
		names := listingFor(adapter, r.RunDir)
		d := filepath.Join(dest, "deliverables", r.Label)
		if err := os.MkdirAll(d, 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(d, "INDEX.md"), []byte(listingMD(r.Label, names)), 0o644); err != nil {
			return "", err
		}
		return failure, nil
	}

	if dfp, ok := adapter.(bench.DeliverableFilesProvider); ok {
		if m, err := dfp.DeliverableFiles(r.RunDir); err == nil && len(m) > 0 {
			perFile = m
		}
	}
	if len(perFile) == 0 {
		text, dErr := adapter.DeliverableText(r.RunDir)
		if dErr != nil {
			text = fmt.Sprintf("(deliverable unavailable: %v)", dErr)
		} else if text == "" {
			text = "(no deliverable produced)"
		}
		if err := os.WriteFile(filepath.Join(dest, "deliverables", r.Label+".md"), []byte(text), 0o644); err != nil {
			return "", err
		}
		return failure, nil
	}

	d := filepath.Join(dest, "deliverables", r.Label)
	if err := os.MkdirAll(d, 0o755); err != nil {
		return "", err
	}
	leakGlobs := adapter.Spec().LeakGlobs
	if dip, ok := adapter.(bench.DeliverableImagesProvider); ok {
		imgs := dip.DeliverableImages(r.RunDir)
		if len(imgs) > 8 {
			imgs = imgs[:8]
		}
		for _, img := range imgs {
			if vErr := ValidateRunArtifactPath(img, r.RunDir, leakGlobs); vErr != nil {
				if errors.Is(vErr, ErrArtifactSkipped) {
					continue
				}
				return "", vErr
			}
			if data, rErr := os.ReadFile(img); rErr == nil {
				imgDir := filepath.Join(d, "images")
				if err := os.MkdirAll(imgDir, 0o755); err != nil {
					return "", err
				}
				if err := os.WriteFile(filepath.Join(imgDir, filepath.Base(img)), data, 0o644); err != nil {
					return "", err
				}
			}
		}
	}

	keys := make([]string, 0, len(perFile))
	for k := range perFile {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var indexBullets []string
	for _, name := range keys {
		body := perFile[name]
		safe := strings.ReplaceAll(name, "/", "__")
		if safe == "" {
			safe = "unnamed"
		}
		if !strings.HasSuffix(safe, ".txt") {
			safe += ".txt"
		}
		if err := os.WriteFile(filepath.Join(d, safe), []byte(body), 0o644); err != nil {
			return "", err
		}
		indexBullets = append(indexBullets, fmt.Sprintf("- `%s`  (%s chars extracted)", name, formatThousands(len(body))))
	}

	var rawNames []string
	if dap, ok := adapter.(bench.DeliverableAssetsProvider); ok {
		for _, src := range dap.DeliverableAssets(r.RunDir) {
			if vErr := ValidateRunArtifactPath(src, r.RunDir, leakGlobs); vErr != nil {
				if errors.Is(vErr, ErrArtifactSkipped) {
					continue
				}
				return "", vErr
			}
			data, rErr := os.ReadFile(src)
			if rErr != nil {
				continue
			}
			rawDir := filepath.Join(d, "raw")
			if err := os.MkdirAll(rawDir, 0o755); err != nil {
				return "", err
			}
			base := filepath.Base(src)
			if err := os.WriteFile(filepath.Join(rawDir, base), data, 0o644); err != nil {
				return "", err
			}
			rawNames = append(rawNames, base)
		}
	}
	rawNote := ""
	if len(rawNames) > 0 {
		rawNote = "\n\n`raw/` holds the binary originals of the artifacts above (same names). " +
			"The rendered\n`.txt` view is CANONICAL -- it reads each artifact the way the " +
			"grader does (a formula\nwith no cached value renders as the empty cell the " +
			"grader sees, even though the raw\nworkbook computes it on open). Open a raw " +
			"file only for detail the rendering flattened,\nnever to overrule it.\n"
	}
	indexBody := fmt.Sprintf("# %s produced %d file(s)\n\n%s\n\n", r.Label, len(perFile), strings.Join(indexBullets, "\n")) +
		"Each `.txt` is the artifact converted to text by the SAME reader the work\n" +
		"is assessed through, so reason about correctness from these -- an artifact\n" +
		"that does not survive that conversion is treated as unreadable however good\n" +
		"it looks. `images/` holds any images from the same set, which are also part\n" +
		"of how the work is read.\n" + rawNote
	if err := os.WriteFile(filepath.Join(d, "INDEX.md"), []byte(indexBody), 0o644); err != nil {
		return "", err
	}
	return failure, nil
}

func writePool(dest string, pool []PoolItem, adapter bench.BenchmarkAdapter, trunc int, namesOnly bool) ([]string, error) {
	var got []string
	bs := adapter.Spec()
	surf := adapter.Substrate().Surface()
	refDir := filepath.Join(dest, "harness")

	for _, item := range pool {
		if err := validatePathSegment(item.Label, "pool label"); err != nil {
			return nil, err
		}
		d := filepath.Join(dest, "pool", item.Label)
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
		if item.HarnessDir != "" && isDir(item.HarnessDir) {
			if err := AssertNoLeakPaths(item.HarnessDir, bs.LeakGlobs); err != nil {
				return nil, err
			}
			if _, err := copyComponentTree(item.HarnessDir, filepath.Join(d, "harness")); err != nil {
				return nil, err
			}
			refTree, _, _ := tree.ReadTree(surf, refDir)           // Missing refDir yields empty reference tree.
			candTree, _, _ := tree.ReadTree(surf, item.HarnessDir) // Off-surface files excluded from diff.
			diffText := unifiedTreeDiff(refTree, candTree, "current", item.Label)
			if err := os.WriteFile(filepath.Join(d, "harness.diff"), []byte(diffText), 0o644); err != nil {
				return nil, err
			}
		}
		if item.Rollout != nil {
			traj, tErr := adapter.Trajectory(item.Rollout.RunDir, trunc)
			if tErr != nil {
				_ = os.WriteFile(filepath.Join(d, "rollout.md"), []byte(fmt.Sprintf("(unavailable: %v)", tErr)), 0o644) // Best-effort fallback note.
			} else {
				if err := os.WriteFile(filepath.Join(d, "rollout.md"), []byte(traj), 0o644); err != nil {
					return nil, err
				}
				var produced string
				if namesOnly {
					produced = listingMD(item.Label, listingFor(adapter, item.Rollout.RunDir))
				} else {
					pTxt, dErr := adapter.DeliverableText(item.Rollout.RunDir)
					if dErr != nil || pTxt == "" {
						produced = "(nothing produced)"
					} else {
						produced = pTxt
					}
				}
				if err := os.WriteFile(filepath.Join(d, "produced.md"), []byte(produced), 0o644); err != nil {
					return nil, err
				}
			}
		}
		got = append(got, item.Label)
	}
	return got, nil
}

func listingFor(adapter bench.BenchmarkAdapter, runDir string) []string {
	dlp, ok := adapter.(bench.DeliverableListingProvider)
	if !ok {
		return []string{
			"(this adapter declares proposer_deliverables='names' but implements no deliverable_listing -- nothing can be listed)",
		}
	}
	names, err := dlp.DeliverableListing(runDir)
	if err != nil {
		return []string{fmt.Sprintf("(listing unavailable: %v)", err)}
	}
	return names
}

func listingMD(label string, names []string) string {
	quoted := make([]string, len(names))
	bullets := make([]string, len(names))
	for i, n := range names {
		quoted[i] = strconv.Quote(n)
		bullets[i] = fmt.Sprintf("- `%s`", n)
	}
	return fmt.Sprintf(
		"# %s produced %d file(s)\n\n%s: [%s]\n\n%s\n\n%s",
		label, len(names), label, strings.Join(quoted, ", "), strings.Join(bullets, "\n"), withheldNote,
	)
}

func copyComponentTree(src, dst string) (int, error) {
	rels, err := fsx.WalkFiles(src, nil)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, rel := range rels {
		if strings.Contains("/"+rel+"/", "/__pycache__/") || strings.HasSuffix(rel, ".pyc") {
			continue
		}
		data, rErr := os.ReadFile(filepath.Join(src, filepath.FromSlash(rel)))
		if rErr != nil {
			return 0, rErr
		}
		target := filepath.Join(dst, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return 0, err
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			return 0, err
		}
		count++
	}
	return count, nil
}

// ValidateRunArtifactPath verifies that srcPath resolves inside runDir (via
// `filepath.EvalSymlinks`) and that neither its lexical nor its symlink-resolved
// path relative to runDir matches any benchmark answer-key pattern in leakGlobs.
// It returns `ErrArtifactSkipped` when an in-bounds optional artifact does not
// exist or is a directory.
func ValidateRunArtifactPath(srcPath, runDir string, leakGlobs []string) error {
	if strings.TrimSpace(srcPath) == "" || strings.TrimSpace(runDir) == "" {
		return errors.New("evidence: empty artifact path or runDir")
	}
	realRun, err := filepath.EvalSymlinks(runDir)
	if err != nil {
		return fmt.Errorf("evidence: resolve runDir %s: %w", runDir, err)
	}

	lexRelClean, okClean := lexicalRelWithin(srcPath, runDir)
	lexRelReal, okReal := lexicalRelWithin(srcPath, realRun)

	if _, lErr := os.Lstat(srcPath); lErr != nil {
		if errors.Is(lErr, os.ErrNotExist) {
			if !okClean && !okReal {
				return fmt.Errorf("evidence: artifact path %q escapes runDir %q", srcPath, runDir)
			}
			if okClean && MatchesLeakGlob(lexRelClean, leakGlobs) {
				return fmt.Errorf("answer-key artifact path would enter model context: %s", lexRelClean)
			}
			if okReal && MatchesLeakGlob(lexRelReal, leakGlobs) {
				return fmt.Errorf("answer-key artifact path would enter model context: %s", lexRelReal)
			}
			return ErrArtifactSkipped
		}
		return fmt.Errorf("evidence: stat artifact %s: %w", srcPath, lErr)
	}

	realSrc, err := filepath.EvalSymlinks(srcPath)
	if err != nil {
		return fmt.Errorf("evidence: resolve artifact symlink %s: %w", srcPath, err)
	}
	relReal, ok := lexicalRelWithin(realSrc, realRun)
	if !ok {
		return fmt.Errorf("evidence: artifact path %q (resolved %q) escapes runDir %q", srcPath, realSrc, realRun)
	}
	info, err := os.Stat(realSrc)
	if err != nil {
		return fmt.Errorf("evidence: stat resolved artifact %s: %w", realSrc, err)
	}
	if info.IsDir() {
		return ErrArtifactSkipped
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("evidence: artifact %q is not a regular file", srcPath)
	}
	if MatchesLeakGlob(relReal, leakGlobs) {
		return fmt.Errorf("answer-key artifact path would enter model context: %s", relReal)
	}
	if okClean && MatchesLeakGlob(lexRelClean, leakGlobs) {
		return fmt.Errorf("answer-key artifact path would enter model context: %s", lexRelClean)
	}
	return nil
}

func lexicalRelWithin(target, base string) (string, bool) {
	absBase, err := filepath.Abs(base)
	if err != nil {
		return "", false
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return "", false
	}
	rel, err := filepath.Rel(absBase, absTarget)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// MatchesLeakGlob reports whether slash-separated relative path rel matches any
// benchmark answer-key pattern in patterns (either from the root or at any
// subdirectory boundary `*/<pat>`, preserving case-sensitive glob semantics while
// using `TrimPrefix("./")` per M3).
func MatchesLeakGlob(rel string, patterns []string) bool {
	return matchesAnyLeakGlob(rel, patterns)
}

func matchesAnyLeakGlob(rel string, patterns []string) bool {
	rel = strings.TrimPrefix(strings.ReplaceAll(rel, "\\", "/"), "./")
	for _, rawPat := range patterns {
		pat := strings.TrimPrefix(strings.ReplaceAll(rawPat, "\\", "/"), "./")
		if pat == "" {
			continue
		}
		if Fnmatch(pat, rel) {
			return true
		}
		// Match `*/pat` at any directory depth where `*` crosses `/`.
		for idx := 0; idx < len(rel); idx++ {
			if rel[idx] == '/' && Fnmatch(pat, rel[idx+1:]) {
				return true
			}
		}
	}
	return false
}

// Fnmatch implements case-sensitive `fnmatchcase(name, pattern)` glob matching
// semantics: `*` and `?` match any Unicode codepoint including `/`, `[seq]` and
// `[!seq]` match character classes and ranges, reversed ranges like `[z-a]` are
// eliminated, and unclosed `[` matches literally.
func Fnmatch(pattern, name string) bool {
	cf := compileFnmatch(pattern)
	if cf.never {
		return false
	}
	return cf.re.MatchString(name)
}

func compileFnmatch(pat string) *compiledFnmatch {
	if cached, ok := fnmatchCache.Load(pat); ok {
		return cached.(*compiledFnmatch)
	}
	cf := translateFnmatch(pat)
	actual, _ := fnmatchCache.LoadOrStore(pat, cf)
	return actual.(*compiledFnmatch)
}

func translateFnmatch(pat string) *compiledFnmatch {
	r := []rune(pat)
	var b strings.Builder
	b.WriteString(`(?s)\A`)

	i, n := 0, len(r)
	lastWasStar := false
	for i < n {
		c := r[i]
		i++
		switch c {
		case '*':
			if !lastWasStar {
				b.WriteString(".*")
				lastWasStar = true
			}
		case '?':
			b.WriteByte('.')
			lastWasStar = false
		case '[':
			lastWasStar = false
			j := i
			if j < n && r[j] == '!' {
				j++
			}
			if j < n && r[j] == ']' {
				j++
			}
			for j < n && r[j] != ']' {
				j++
			}
			if j >= n {
				b.WriteString(`\[`)
				continue
			}
			frag, never := translateCharClass(r[i:j])
			if never {
				return &compiledFnmatch{never: true}
			}
			b.WriteString(frag)
			i = j + 1
		default:
			lastWasStar = false
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}

	b.WriteString(`\z`)
	return &compiledFnmatch{re: regexp.MustCompile(b.String())}
}

func translateCharClass(stuff []rune) (frag string, never bool) {
	negated := len(stuff) > 0 && stuff[0] == '!'
	sub := stuff
	if negated {
		sub = sub[1:]
	}

	if !slices.Contains(sub, '-') {
		if len(sub) == 0 {
			if negated {
				return ".", false
			}
			return "", true
		}
		if negated {
			return "[^" + escapeCharClassChunk(sub) + "]", false
		}
		return "[" + escapeCharClassChunk(sub) + "]", false
	}

	// Character-class range chunking (`k` starts at index 1 of `sub`).
	var chunks [][]rune
	cur := 0
	k := 1
	for {
		dash := indexRuneFrom(sub, '-', k)
		if dash < 0 {
			break
		}
		chunks = append(chunks, slices.Clone(sub[cur:dash]))
		cur = dash + 1
		k = dash + 3
	}
	tail := sub[cur:]
	if len(tail) > 0 {
		chunks = append(chunks, slices.Clone(tail))
	} else if len(chunks) > 0 {
		chunks[len(chunks)-1] = append(chunks[len(chunks)-1], '-')
	}

	// Eliminate reversed character ranges (`[z-a]`).
	for idx := len(chunks) - 1; idx > 0; idx-- {
		prev := chunks[idx-1]
		curr := chunks[idx]
		if len(prev) > 0 && len(curr) > 0 && prev[len(prev)-1] > curr[0] {
			merged := append(slices.Clone(prev[:len(prev)-1]), curr[1:]...)
			chunks[idx-1] = merged
			chunks = slices.Delete(chunks, idx, idx+1)
		}
	}

	escapedChunks := make([]string, 0, len(chunks))
	totalRunes := 0
	for _, ch := range chunks {
		totalRunes += len(ch)
		escapedChunks = append(escapedChunks, escapeCharClassChunk(ch))
	}
	if totalRunes == 0 {
		if negated {
			return ".", false
		}
		return "", true
	}
	joined := strings.Join(escapedChunks, "-")
	if negated {
		return "[^" + joined + "]", false
	}
	return "[" + joined + "]", false
}

func indexRuneFrom(s []rune, target rune, start int) int {
	for idx := start; idx < len(s); idx++ {
		if s[idx] == target {
			return idx
		}
	}
	return -1
}

func escapeCharClassChunk(chunk []rune) string {
	var sb strings.Builder
	for _, ch := range chunk {
		switch ch {
		case '\\', ']', '-', '^', '[':
			sb.WriteByte('\\')
			sb.WriteRune(ch)
		default:
			sb.WriteRune(ch)
		}
	}
	return sb.String()
}

func unifiedTreeDiff(ref, cand tree.Tree, fromPrefix, toPrefix string) string {
	keySet := make(map[string]struct{}, len(ref)+len(cand))
	for k := range ref {
		keySet[k] = struct{}{}
	}
	for k := range cand {
		keySet[k] = struct{}{}
	}
	names := make([]string, 0, len(keySet))
	for k := range keySet {
		names = append(names, k)
	}
	slices.Sort(names)

	var sb strings.Builder
	for _, name := range names {
		a := ref[name]
		b := cand[name]
		if a == b {
			continue
		}
		aLines := splitKeepEnds(a)
		bLines := splitKeepEnds(b)
		fmt.Fprintf(&sb, "--- %s/%s\n+++ %s/%s\n", fromPrefix, name, toPrefix, name)
		fmt.Fprintf(&sb, "@@ -%d,%d +%d,%d @@\n", min(1, len(aLines)), len(aLines), min(1, len(bLines)), len(bLines))
		for _, l := range aLines {
			sb.WriteByte('-')
			sb.WriteString(ensureNewline(l))
		}
		for _, l := range bLines {
			sb.WriteByte('+')
			sb.WriteString(ensureNewline(l))
		}
	}
	return sb.String()
}

func splitKeepEnds(s string) []string {
	if s == "" {
		return nil
	}
	lines := strings.SplitAfter(s, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func ensureNewline(s string) string {
	if strings.HasSuffix(s, "\n") {
		return s
	}
	return s + "\n"
}

// FormatThousands formats non-negative integer n with comma thousands separators (`1,234`).
func FormatThousands(n int) string {
	return formatThousands(n)
}

func formatThousands(n int) string {
	s := strconv.Itoa(n)
	if len(s) <= 3 {
		return s
	}
	var out []byte
	rem := len(s) % 3
	if rem > 0 {
		out = append(out, s[:rem]...)
		if len(s) > rem {
			out = append(out, ',')
		}
	}
	for i := rem; i < len(s); i += 3 {
		out = append(out, s[i:i+3]...)
		if i+3 < len(s) {
			out = append(out, ',')
		}
	}
	return string(out)
}

func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func isNonEmptyDir(p string) bool {
	entries, err := os.ReadDir(p)
	return err == nil && len(entries) > 0
}
