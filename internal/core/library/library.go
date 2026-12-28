// Package library implements the per-(mode, domain) experience library R,
// storing full adopted component trees, evidence-backed transferable lessons,
// and causal-prefix pruning (`Retain`) between tasks.
package library

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
	"github.com/bdkaizer/cine-harness2go/internal/fsx"
)

var rxDomainSep = regexp.MustCompile(`\s*[/\\]\s*`)

// Experience captures a distilled post-adoption lesson and component edit table.
type Experience struct {
	Cue        string `json:"cue,omitempty"`
	Lesson     string `json:"lesson,omitempty"`
	Evidence   string `json:"evidence,omitempty"`
	Confidence string `json:"confidence,omitempty"`
	Edits      string `json:"edits,omitempty"`
}

// HasExperience reports whether exp contains non-blank Cue, Lesson, and Evidence
// fields (`NO_ENTRY` or incomplete reflections return false).
func HasExperience(exp *Experience) bool {
	if exp == nil {
		return false
	}
	return strings.TrimSpace(exp.Cue) != "" &&
		strings.TrimSpace(exp.Lesson) != "" &&
		strings.TrimSpace(exp.Evidence) != ""
}

// Slug converts a task ID (`profession/task1`) into a safe single directory
// component (`profession__task1`), neutralizing path traversal tokens.
func Slug(taskID string) string {
	s := strings.TrimSpace(taskID)
	s = strings.ReplaceAll(s, "\\", "__")
	s = strings.ReplaceAll(s, "/", "__")
	if s == "" || s == "." || s == ".." {
		return "_invalid_task_"
	}
	return s
}

// DomainDir converts a domain string into a safe single directory component.
func DomainDir(domain string) string {
	cleaned := strings.TrimSpace(rxDomainSep.ReplaceAllString(domain, "__"))
	if cleaned == "" {
		return "unknown"
	}
	return cleaned
}

// RootFor computes `<base>/<benchmark>/<tag>` when tag is non-empty, or
// `<base>/<benchmark>/k<k>[-<variant>]` otherwise.
func RootFor(base, benchmark string, k int, variant, tag string) string {
	if tag != "" {
		return filepath.Join(base, benchmark, tag)
	}
	seg := fmt.Sprintf("k%d", k)
	if variant != "" {
		seg += "-" + variant
	}
	return filepath.Join(base, benchmark, seg)
}

// Library manages one `(root, domain)` experience directory on disk.
type Library struct {
	Root    string
	Domain  string
	Surface tree.SurfaceSpec
}

// New constructs a Library handle for `(root, domain, surface)`.
func New(root, domain string, surface tree.SurfaceSpec) *Library {
	return &Library{
		Root:    root,
		Domain:  domain,
		Surface: surface,
	}
}

// Dir returns `<Root>/<DomainDir(Domain)>`.
func (l *Library) Dir() string {
	return filepath.Join(l.Root, DomainDir(l.Domain))
}

// IndexPath returns `<Dir>/INDEX.md`.
func (l *Library) IndexPath() string {
	return filepath.Join(l.Dir(), "INDEX.md")
}

// LockPath returns `<Dir>/.lock` used to serialize concurrent domain library updates.
func (l *Library) LockPath() string {
	return filepath.Join(l.Dir(), ".lock")
}

// EntryDir returns `<Dir>/harnesses/<Slug(taskID)>`.
func (l *Library) EntryDir(taskID string) string {
	return filepath.Join(l.Dir(), "harnesses", Slug(taskID))
}

// SnapshotTo takes a consistent, lock-protected copy of this domain library
// into destDir (excluding `.lock`) so parallel issue workers can read an
// immutable snapshot without observing partial index rebuilds.
// Returns (true, nil) if the library had at least one experience entry and was
// copied, or (false, nil) if the library is currently empty.
func (l *Library) SnapshotTo(ctx context.Context, destDir string) (bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	copied := false
	err := fsx.WithFlock(ctx, l.LockPath(), func() error {
		if l.ContextDir() == "" {
			return nil
		}
		if err := os.RemoveAll(destDir); err != nil {
			return fmt.Errorf("library: clear snapshot dest %s: %w", destDir, err)
		}
		if err := fsx.CopyTree(l.Dir(), destDir, func(rel string) bool {
			return rel == ".lock" || filepath.Base(rel) == ".lock"
		}); err != nil {
			return fmt.Errorf("library: copy snapshot %s -> %s: %w", l.Dir(), destDir, err)
		}
		copied = true
		return nil
	})
	return copied, err
}

// LatestHarness returns the most recently adopted harness tree in this domain
// library (ordered by `EXPERIENCE.md` modification time, tie-broken by slug).
// Returns `(nil, "", nil)` when the library is empty.
func (l *Library) LatestHarness(ctx context.Context) (tree.Tree, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var (
		chosenTree tree.Tree
		chosenSlug string
	)
	err := fsx.WithFlock(ctx, l.LockPath(), func() error {
		entries, err := l.Entries()
		if err != nil || len(entries) == 0 {
			return err
		}
		var bestMod time.Time
		for _, slug := range entries {
			expPath := filepath.Join(l.Dir(), "harnesses", slug, "EXPERIENCE.md")
			info, stErr := os.Stat(expPath)
			if stErr != nil || !info.Mode().IsRegular() {
				continue
			}
			mt := info.ModTime()
			if chosenSlug == "" || mt.After(bestMod) || (mt.Equal(bestMod) && slug > chosenSlug) {
				bestMod = mt
				chosenSlug = slug
			}
		}
		if chosenSlug == "" {
			return nil
		}
		t, _, rErr := tree.ReadTree(l.Surface, filepath.Join(l.Dir(), "harnesses", chosenSlug, "harness"))
		if rErr != nil {
			return rErr
		}
		chosenTree = t
		return nil
	})
	return chosenTree, chosenSlug, err
}

// Exists reports whether `INDEX.md` is present as a regular file.
func (l *Library) Exists() bool {
	st, err := os.Stat(l.IndexPath())
	return err == nil && st.Mode().IsRegular()
}

// ContextDir returns `<Dir>` when `Exists()` holds and at least one `EXPERIENCE.md`
// file exists under `<Dir>`, or `""` when the library is empty.
func (l *Library) ContextDir() string {
	if !l.Exists() {
		return ""
	}
	rels, err := fsx.WalkFiles(l.Dir(), nil)
	if err != nil {
		return ""
	}
	for _, rel := range rels {
		if filepath.Base(rel) == "EXPERIENCE.md" {
			return l.Dir()
		}
	}
	return ""
}

// Entries returns sorted directory names (slugs) currently stored under `<Dir>/harnesses/`.
func (l *Library) Entries() ([]string, error) {
	hDir := filepath.Join(l.Dir(), "harnesses")
	items, err := os.ReadDir(hDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("library: readdir %s: %w", hDir, err)
	}
	var names []string
	for _, it := range items {
		if it.IsDir() {
			names = append(names, it.Name())
		}
	}
	slices.Sort(names)
	return names, nil
}

// TreeOf reads back the stored harness component tree for taskID.
func (l *Library) TreeOf(taskID string) (tree.Tree, error) {
	t, _, err := tree.ReadTree(l.Surface, filepath.Join(l.EntryDir(taskID), "harness"))
	return t, err
}

// Forget removes any stored entries matching taskIDs and rebuilds `INDEX.md` if
// at least one entry was deleted, holding the per-domain flock.
func (l *Library) Forget(taskIDs []string) error {
	return fsx.WithFlock(context.Background(), l.LockPath(), func() error {
		return l.forgetUnlocked(taskIDs)
	})
}

func (l *Library) forgetUnlocked(taskIDs []string) error {
	harnessesRoot := filepath.Join(l.Dir(), "harnesses")
	removed := false
	for _, tid := range taskIDs {
		d := l.EntryDir(tid)
		rel, relErr := filepath.Rel(harnessesRoot, d)
		if relErr != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || strings.Contains(rel, string(filepath.Separator)) {
			return fmt.Errorf("library: refusing to remove uncontained entry path for %q", tid)
		}
		if info, err := os.Stat(d); err == nil && info.IsDir() {
			if rmErr := os.RemoveAll(d); rmErr != nil {
				return fmt.Errorf("library: remove %s: %w", d, rmErr)
			}
			removed = true
		}
	}
	if removed {
		if _, err := l.rebuildIndexUnlocked(); err != nil {
			return err
		}
	}
	return nil
}

// Retain prunes the library to strictly those entries whose slugs belong to
// precedingTaskIDs, enforcing causal task ordering.
func (l *Library) Retain(precedingTaskIDs []string) error {
	return fsx.WithFlock(context.Background(), l.LockPath(), func() error {
		keep := make(map[string]struct{}, len(precedingTaskIDs))
		for _, tid := range precedingTaskIDs {
			keep[Slug(tid)] = struct{}{}
		}
		have, err := l.Entries()
		if err != nil {
			return err
		}
		var drop []string
		for _, slug := range have {
			if _, ok := keep[slug]; !ok {
				drop = append(drop, slug)
			}
		}
		return l.forgetUnlocked(drop)
	})
}

// AddOptions carries metadata recorded alongside an adopted harness in `EXPERIENCE.md`.
type AddOptions struct {
	Why             string
	Label           string
	RunID           string
	Experience      *Experience
	RequireVerified bool // When true, Verified must be true to promote into the shared library.
	Verified        bool // Indicates external build/test verification passed (daily-driver worker gate).
}

// Add stores an adopted harness tree and its `EXPERIENCE.md`, rebuilding `INDEX.md`
// under the per-domain flock. If `!HasExperience(opts.Experience)` or
// `opts.RequireVerified && !opts.Verified`, Add writes nothing and returns `("", nil)`.
func (l *Library) Add(taskID string, harness tree.Tree, opts AddOptions) (string, error) {
	return l.AddCtx(context.Background(), taskID, harness, opts)
}

// AddCtx is the context-aware counterpart of `Add` for concurrent parallel workers.
func (l *Library) AddCtx(ctx context.Context, taskID string, harness tree.Tree, opts AddOptions) (string, error) {
	if !HasExperience(opts.Experience) {
		return "", nil
	}
	if opts.RequireVerified && !opts.Verified {
		return "", nil
	}
	if err := tree.AssertTreeHasNoGraderVerdicts(harness); err != nil {
		return "", err
	}
	expCheck := fmt.Sprintf("%+v\n%s", *opts.Experience, opts.Why)
	if err := tree.AssertTreeHasNoGraderVerdicts(tree.Tree{"EXPERIENCE.md": expCheck}); err != nil {
		return "", err
	}

	var entryDir string
	err := fsx.WithFlock(ctx, l.LockPath(), func() error {
		entryDir = l.EntryDir(taskID)
		hDest := filepath.Join(entryDir, "harness")
		if err := os.RemoveAll(hDest); err != nil {
			return fmt.Errorf("library: clear %s: %w", hDest, err)
		}
		if err := tree.WriteTree(l.Surface, harness, hDest, false); err != nil {
			return err
		}

		exp := opts.Experience
		adoptedLine := fmt.Sprintf("- adopted: `%s`", opts.Label)
		if opts.RunID != "" {
			adoptedLine += fmt.Sprintf("  (run `%s`)", opts.RunID)
		}
		lines := []string{
			"# " + taskID,
			"",
			adoptedLine,
			"- components: " + Inventory(l.Surface, harness),
			"",
		}
		if w := strings.TrimSpace(opts.Why); w != "" {
			lines = append(lines, "## Why this was chosen", w, "")
		}
		if ed := strings.TrimSpace(exp.Edits); ed != "" {
			lines = append(lines, "## What each edit did", ed, "")
		}
		if strings.TrimSpace(exp.Lesson) != "" {
			lines = append(lines, "## Transferable lesson")
			for _, kv := range []struct {
				k string
				v string
			}{
				{"cue", exp.Cue},
				{"lesson", exp.Lesson},
				{"evidence", exp.Evidence},
				{"confidence", exp.Confidence},
			} {
				if tv := strings.TrimSpace(kv.v); tv != "" {
					lines = append(lines, fmt.Sprintf("- **%s**: %s", kv.k, tv))
				}
			}
			lines = append(lines, "")
		}

		expPath := filepath.Join(entryDir, "EXPERIENCE.md")
		if err := fsx.AtomicWrite(expPath, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
			return fmt.Errorf("library: write %s: %w", expPath, err)
		}
		if _, err := l.rebuildIndexUnlocked(); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return entryDir, nil
}

// RebuildIndex regenerates `<Dir>/INDEX.md` from the entries currently on disk
// while holding the per-domain flock.
func (l *Library) RebuildIndex() (string, error) {
	var idxPath string
	err := fsx.WithFlock(context.Background(), l.LockPath(), func() error {
		var rErr error
		idxPath, rErr = l.rebuildIndexUnlocked()
		return rErr
	})
	return idxPath, err
}

func (l *Library) rebuildIndexUnlocked() (string, error) {
	rows := []string{
		fmt.Sprintf("# Library — %s", l.Domain),
		"",
		"Each entry is an earlier task in THIS domain whose harness was chosen, stored " +
			"with its FULL component tree and why it was picked. Browse this index, then " +
			"open the entries that look relevant to the matter in front of you.",
		"",
	}
	names, err := l.Entries()
	if err != nil {
		return "", err
	}
	if len(names) == 0 {
		rows = append(rows, "_(empty — this is the first task in this domain)_")
	}
	for _, name := range names {
		ed := filepath.Join(l.Dir(), "harnesses", name)
		cue := extractField(filepath.Join(ed, "EXPERIENCE.md"), "cue")
		t, _, rErr := tree.ReadTree(l.Surface, filepath.Join(ed, "harness"))
		if rErr != nil {
			return "", rErr
		}
		rows = append(rows,
			fmt.Sprintf("## `harnesses/%s/`", name),
			fmt.Sprintf("- harness: `harnesses/%s/harness/` — %s", name, Inventory(l.Surface, t)),
			fmt.Sprintf("- why:     `harnesses/%s/EXPERIENCE.md`", name),
		)
		if cue != "" {
			rows = append(rows, "- cue:     "+cue)
		}
		rows = append(rows, "")
	}
	idxPath := l.IndexPath()
	if err := fsx.AtomicWrite(idxPath, []byte(strings.Join(rows, "\n")), 0o644); err != nil {
		return "", fmt.Errorf("library: write index %s: %w", idxPath, err)
	}
	return idxPath, nil
}

// Inventory produces a one-line human-readable component summary.
func Inventory(surface tree.SurfaceSpec, t tree.Tree) string {
	var nSkills, nSubs, nScripts, nPlugins, nHooks int
	skillPfx := surface.SkillDir + "/"
	subDir := surface.SubagentDir
	if subDir == "" {
		subDir = "sub_agents"
	}
	subPfx := subDir + "/"
	for rel := range t {
		switch {
		case strings.HasPrefix(rel, skillPfx) && strings.HasSuffix(rel, "SKILL.md"):
			nSkills++
		case strings.HasPrefix(rel, subPfx):
			nSubs++
		case strings.HasPrefix(rel, "scripts/"):
			nScripts++
		case surface.PluginDir != "" && strings.HasPrefix(rel, surface.PluginDir+"/"):
			nPlugins++
		case surface.HooksFile != "" && rel == surface.HooksFile:
			nHooks++
		}
	}
	var bits []string
	for _, item := range []struct {
		n    int
		name string
	}{
		{nSkills, "skills"},
		{nSubs, "sub_agents"},
		{nScripts, "scripts"},
		{nPlugins, "plugins"},
		{nHooks, "hooks"},
	} {
		if item.n > 0 {
			bits = append(bits, fmt.Sprintf("%d %s", item.n, item.name))
		}
	}
	if len(bits) == 0 {
		bits = []string{"always-on edits only"}
	}
	onSize := tree.AlwaysOnSize(surface, tree.AlwaysOnText(surface, t))
	unit := "always-on bytes"
	if surface.CapInChars {
		unit = "always-on chars"
	}
	return fmt.Sprintf("%s; %s %s", strings.Join(bits, ", "), formatThousands(onSize), unit)
}

func formatThousands(n int) string {
	s := strconv.Itoa(n)
	if len(s) <= 3 {
		return s
	}
	var b strings.Builder
	rem := len(s) % 3
	if rem > 0 {
		b.WriteString(s[:rem])
		if len(s) > rem {
			b.WriteByte(',')
		}
	}
	for i := rem; i < len(s); i += 3 {
		if i > rem {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}

func extractField(path, name string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	prefix := fmt.Sprintf("- **%s**:", name)
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, prefix) {
			_, val, _ := strings.Cut(line, ":")
			return strings.TrimSpace(val)
		}
	}
	return ""
}
