package eval

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bdkaizer/cine-harness2go/internal/core/judge"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
)

// DiscoverLibraries finds all experience library roots under `<runsDir>/library/<suite>/<variant>`
// as well as shared work libraries (`<runsDir>/shared-library` or `<runsDir>/work*/shared-library`).
func DiscoverLibraries(runsDir string) ([]LibrarySummary, error) {
	absRuns, err := filepath.Abs(runsDir)
	if err != nil {
		return nil, err
	}
	var out []LibrarySummary

	// 1. Standard sweep libraries: `<runsDir>/library/<suite>/<variant>`
	libBase := filepath.Join(absRuns, "library")
	if suites, rErr := os.ReadDir(libBase); rErr == nil {
		for _, sEnt := range suites {
			if !sEnt.IsDir() {
				continue
			}
			variants, vErr := os.ReadDir(filepath.Join(libBase, sEnt.Name()))
			if vErr != nil {
				continue
			}
			for _, vEnt := range variants {
				if !vEnt.IsDir() {
					continue
				}
				vPath := filepath.Join(libBase, sEnt.Name(), vEnt.Name())
				doms, count := countLibraryEntries(vPath)
				if count == 0 {
					continue
				}
				out = append(out, LibrarySummary{
					ID:      sEnt.Name() + "/" + vEnt.Name(),
					Suite:   sEnt.Name(),
					Variant: vEnt.Name(),
					Path:    vPath,
					Domains: doms,
					Entries: count,
				})
			}
		}
	}

	// 2. Shared work libraries.
	sharedCands, _ := filepath.Glob(filepath.Join(absRuns, "work*", "shared-library"))
	sharedCands = append(sharedCands, filepath.Join(absRuns, "shared-library"))
	for _, sp := range sharedCands {
		if st, sErr := os.Stat(sp); sErr != nil || !st.IsDir() {
			continue
		}
		doms, count := countLibraryEntries(sp)
		if count == 0 {
			continue
		}
		rel, _ := filepath.Rel(absRuns, sp)
		out = append(out, LibrarySummary{
			ID:      filepath.ToSlash(rel),
			Suite:   "work",
			Variant: filepath.Base(filepath.Dir(sp)),
			Path:    sp,
			Domains: doms,
			Entries: count,
		})
	}

	slices.SortFunc(out, func(a, b LibrarySummary) int {
		return cmp.Compare(a.ID, b.ID)
	})
	return out, nil
}

func countLibraryEntries(root string) ([]string, int) {
	domSet := make(map[string]struct{})
	count := 0
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() != "EXPERIENCE.md" {
			return nil
		}
		count++
		// Expected layout: .../<domain>/harnesses/<task>/EXPERIENCE.md
		harnessesDir := filepath.Dir(filepath.Dir(p))
		if filepath.Base(harnessesDir) == "harnesses" {
			dom := filepath.Base(filepath.Dir(harnessesDir))
			domSet[dom] = struct{}{}
		}
		return nil
	})
	doms := make([]string, 0, len(domSet))
	for d := range domSet {
		doms = append(doms, d)
	}
	slices.Sort(doms)
	return doms, count
}

// ExtractLessons scans opts.LibraryRoot for all `EXPERIENCE.md` entries, parses
// transferable lessons and component edit verdicts, joins post-hoc judge scores,
// and computes file-level unified diffs against opts.BaseHarness.
func ExtractLessons(opts ExtractLessonsOptions) ([]LessonCandidate, error) {
	if strings.TrimSpace(opts.LibraryRoot) == "" {
		return nil, fmt.Errorf("eval: LibraryRoot is required")
	}
	absLib, err := filepath.Abs(opts.LibraryRoot)
	if err != nil {
		return nil, err
	}

	// Optional judge score lookup by taskID.
	judgedMap := make(map[string]judge.Scored)
	if strings.TrimSpace(opts.JudgedPath) != "" {
		if rows, jErr := judge.LoadRows(opts.JudgedPath); jErr == nil {
			for _, r := range rows {
				judgedMap[r.TaskID] = r
			}
		}
	}

	// Optional base harness tree for computing component diffs.
	surf := tree.AgySurface()
	var baseTree tree.Tree
	if strings.TrimSpace(opts.BaseHarness) != "" {
		if t, _, rErr := tree.ReadTree(surf, opts.BaseHarness); rErr == nil {
			baseTree = t
		}
	}

	var expFiles []string
	err = filepath.WalkDir(absLib, func(p string, d os.DirEntry, wErr error) error {
		if wErr != nil || d.IsDir() {
			return nil
		}
		if d.Name() == "EXPERIENCE.md" {
			expFiles = append(expFiles, p)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("eval: walk library %s: %w", absLib, err)
	}
	slices.Sort(expFiles)

	libTag := filepath.Base(absLib)
	var out []LessonCandidate
	for _, ep := range expFiles {
		raw, rErr := os.ReadFile(ep)
		if rErr != nil {
			continue
		}
		entryDir := filepath.Dir(ep)
		taskSlug := filepath.Base(entryDir)
		harnessesDir := filepath.Dir(entryDir)
		domainDir := filepath.Dir(harnessesDir)
		domain := filepath.Base(domainDir)

		mode := "shared"
		relDomain, _ := filepath.Rel(absLib, domainDir)
		parts := strings.Split(filepath.ToSlash(relDomain), "/")
		if len(parts) >= 2 {
			mode = parts[0]
		}

		parsed := ParseExperienceMD(string(raw))
		taskID := parsed.TaskID
		if taskID == "" {
			taskID = taskSlug
		}

		cand := LessonCandidate{
			ID:                fmt.Sprintf("%s/%s/%s/%s", libTag, mode, domain, taskSlug),
			Suite:             opts.Suite,
			LibraryRoot:       absLib,
			Mode:              mode,
			Domain:            domain,
			TaskID:            taskID,
			TaskSlug:          taskSlug,
			AdoptedLabel:      parsed.AdoptedLabel,
			RunID:             parsed.RunID,
			ComponentsSummary: parsed.Components,
			Why:               parsed.Why,
			HarnessDir:        filepath.Join(entryDir, "harness"),
			ExperiencePath:    ep,
			Cue:               parsed.Cue,
			Lesson:            parsed.Lesson,
			Evidence:          parsed.Evidence,
			Confidence:        parsed.Confidence,
			ConfidenceLevel:   parseConfidenceLevel(parsed.Confidence),
			Edits:             parsed.Edits,
		}

		if jr, ok := judgedMap[taskID]; ok && jr.Graded() {
			f := 0.0
			if fp := jr.Frac(); fp != nil {
				f = *fp
			}
			js := &LessonJudgeScore{
				NPassed:         *jr.NPassed,
				NCriteria:       *jr.NCriteria,
				Frac:            round2(f*10000) / 10000,
				AllPass:         jr.AllPass,
				StaticBlocking:  jr.StaticBlocking,
				LLMJudgeVerdict: jr.LLMJudgeVerdict,
				LLMBlocking:     jr.LLMBlocking,
				FailFirstRepros: jr.FailFirstRepros,
			}
			if ci, okCI := jr.Raw["ci_ok"].(bool); okCI {
				js.CIOK = &ci
			}
			if cov, okCov := toFloat(jr.Raw["coverage_pct"]); okCov {
				c := round2(cov)
				js.CoveragePct = &c
			}
			cand.JudgeScore = js
		}

		if len(baseTree) > 0 {
			if candTree, _, tErr := tree.ReadTree(surf, cand.HarnessDir); tErr == nil {
				cand.ModifiedFiles = DiffHarnessTrees(baseTree, candTree, opts.ExcludePaths)
			}
		}

		out = append(out, cand)
	}
	return out, nil
}

// ParsedExperience holds structured fields parsed from a library `EXPERIENCE.md` file.
type ParsedExperience struct {
	TaskID       string
	AdoptedLabel string
	RunID        string
	Components   string
	Why          string
	Edits        []ComponentEdit
	Cue          string
	Lesson       string
	Evidence     string
	Confidence   string
}

// ParseExperienceMD parses the Markdown format emitted by `library.Library.AddCtx`.
func ParseExperienceMD(md string) ParsedExperience {
	var p ParsedExperience
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")

	section := "header"
	var whyLines []string
	var curEdit *ComponentEdit
	flushEdit := func() {
		if curEdit != nil && curEdit.Component != "" {
			p.Edits = append(p.Edits, *curEdit)
		}
		curEdit = nil
	}

	for _, rawLine := range lines {
		trim := strings.TrimSpace(rawLine)
		if strings.HasPrefix(trim, "# ") && p.TaskID == "" {
			p.TaskID = strings.TrimSpace(strings.TrimPrefix(trim, "# "))
			continue
		}
		if strings.HasPrefix(trim, "## ") {
			flushEdit()
			heading := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(trim, "## ")))
			switch {
			case strings.Contains(heading, "why"):
				section = "why"
			case strings.Contains(heading, "what each edit"):
				section = "edits"
			case strings.Contains(heading, "transferable"):
				section = "lesson"
			default:
				section = heading
			}
			continue
		}

		switch section {
		case "header":
			if strings.HasPrefix(trim, "- adopted:") {
				rest := strings.TrimSpace(strings.TrimPrefix(trim, "- adopted:"))
				// Format: `agg1`  (run `cine-fx-.../agg1`)
				if a, after, ok := cutBacktick(rest); ok {
					p.AdoptedLabel = a
					if r, _, okR := cutBacktick(after); okR {
						p.RunID = r
					}
				} else {
					p.AdoptedLabel = rest
				}
			} else if strings.HasPrefix(trim, "- components:") {
				p.Components = strings.TrimSpace(strings.TrimPrefix(trim, "- components:"))
			}
		case "why":
			if trim != "" {
				whyLines = append(whyLines, trim)
			}
		case "edits":
			if trim == "" {
				flushEdit()
				continue
			}
			key, val, hasColon := strings.Cut(trim, ":")
			if hasColon {
				kLow := strings.ToLower(strings.TrimSpace(key))
				vTrim := strings.TrimSpace(val)
				switch kLow {
				case "component":
					flushEdit()
					curEdit = &ComponentEdit{Component: strings.Trim(vTrim, "`")}
				case "candidates":
					if curEdit != nil {
						for _, tok := range strings.Split(vTrim, ",") {
							if ct := strings.TrimSpace(tok); ct != "" {
								curEdit.Candidates = append(curEdit.Candidates, ct)
							}
						}
					}
				case "change":
					if curEdit != nil {
						curEdit.Change = vTrim
					}
				case "observed":
					if curEdit != nil {
						curEdit.Observed = vTrim
					}
				case "verdict":
					if curEdit != nil {
						curEdit.Verdict = strings.ToLower(vTrim)
					}
				}
			}
		case "lesson":
			switch {
			case strings.HasPrefix(trim, "- **cue**:"):
				p.Cue = strings.TrimSpace(strings.TrimPrefix(trim, "- **cue**:"))
			case strings.HasPrefix(trim, "- **lesson**:"):
				p.Lesson = strings.TrimSpace(strings.TrimPrefix(trim, "- **lesson**:"))
			case strings.HasPrefix(trim, "- **evidence**:"):
				p.Evidence = strings.TrimSpace(strings.TrimPrefix(trim, "- **evidence**:"))
			case strings.HasPrefix(trim, "- **confidence**:"):
				p.Confidence = strings.TrimSpace(strings.TrimPrefix(trim, "- **confidence**:"))
			}
		}
	}
	flushEdit()
	p.Why = strings.Join(whyLines, "\n")
	return p
}

func cutBacktick(s string) (inside, after string, ok bool) {
	first := strings.IndexByte(s, '`')
	if first < 0 {
		return "", "", false
	}
	rest := s[first+1:]
	second := strings.IndexByte(rest, '`')
	if second < 0 {
		return "", "", false
	}
	return rest[:second], rest[second+1:], true
}

func parseConfidenceLevel(raw string) string {
	low := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case strings.HasPrefix(low, "high"):
		return "high"
	case strings.HasPrefix(low, "medium") || strings.HasPrefix(low, "med"):
		return "medium"
	case strings.HasPrefix(low, "low"):
		return "low"
	default:
		return "unknown"
	}
}

// DiffHarnessTrees compares baseTree and candTree, omitting paths matched by excludeGlobs,
// and returns deterministic pure-Go unified diffs for every added, modified, or deleted file.
func DiffHarnessTrees(baseTree, candTree tree.Tree, excludeGlobs []string) []FileDiff {
	pathSet := make(map[string]struct{}, len(baseTree)+len(candTree))
	for p := range baseTree {
		pathSet[p] = struct{}{}
	}
	for p := range candTree {
		pathSet[p] = struct{}{}
	}
	paths := make([]string, 0, len(pathSet))
	for p := range pathSet {
		if matchesAnyGlob(p, excludeGlobs) {
			continue
		}
		paths = append(paths, p)
	}
	slices.Sort(paths)

	var diffs []FileDiff
	for _, p := range paths {
		oldBody, inBase := baseTree[p]
		newBody, inCand := candTree[p]
		if inBase && inCand && oldBody == newBody {
			continue
		}
		status := "modified"
		if !inBase && inCand {
			status = "added"
		} else if inBase && !inCand {
			status = "deleted"
		}
		diffs = append(diffs, FileDiff{
			Path:        p,
			Status:      status,
			UnifiedDiff: SimpleUnifiedDiff(p, oldBody, newBody, inBase, inCand),
			BytesDelta:  len(newBody) - len(oldBody),
		})
	}
	return diffs
}

func matchesAnyGlob(rel string, globs []string) bool {
	slash := filepath.ToSlash(rel)
	base := filepath.Base(slash)
	for _, g := range globs {
		g = strings.TrimSpace(g)
		if g == "" {
			continue
		}
		if ok, _ := filepath.Match(g, slash); ok {
			return true
		}
		if ok, _ := filepath.Match(g, base); ok {
			return true
		}
		if strings.HasPrefix(g, "*/") {
			if ok, _ := filepath.Match(strings.TrimPrefix(g, "*/"), base); ok {
				return true
			}
		}
	}
	return false
}

// SimpleUnifiedDiff produces a readable pure-Go unified diff between oldText and newText.
func SimpleUnifiedDiff(path, oldText, newText string, hasOld, hasNew bool) string {
	oldName := "a/" + path
	newName := "b/" + path
	if !hasOld {
		oldName = "/dev/null"
	}
	if !hasNew {
		newName = "/dev/null"
	}

	var b strings.Builder
	fmt.Fprintf(&b, "--- %s\n+++ %s\n", oldName, newName)

	oldLines := splitNonEmptyLines(oldText)
	newLines := splitNonEmptyLines(newText)

	if !hasOld {
		fmt.Fprintf(&b, "@@ -0,0 +1,%d @@\n", len(newLines))
		for _, ln := range newLines {
			b.WriteString("+" + ln + "\n")
		}
		return b.String()
	}
	if !hasNew {
		fmt.Fprintf(&b, "@@ -1,%d +0,0 @@\n", len(oldLines))
		for _, ln := range oldLines {
			b.WriteString("-" + ln + "\n")
		}
		return b.String()
	}

	ops := diffLinesLCS(oldLines, newLines)
	// Emit unified hunks with 3 lines of context.
	const ctxN = 3
	type hunkRange struct{ start, end int }
	var hunks []hunkRange
	for i, op := range ops {
		if op.kind == ' ' {
			continue
		}
		s := max(0, i-ctxN)
		e := min(len(ops), i+ctxN+1)
		if len(hunks) > 0 && s <= hunks[len(hunks)-1].end {
			hunks[len(hunks)-1].end = e
		} else {
			hunks = append(hunks, hunkRange{start: s, end: e})
		}
	}
	for _, h := range hunks {
		oldStart, oldCnt := 0, 0
		newStart, newCnt := 0, 0
		for i := h.start; i < h.end; i++ {
			op := ops[i]
			if op.kind == ' ' || op.kind == '-' {
				if oldCnt == 0 {
					oldStart = op.oldLine
				}
				oldCnt++
			}
			if op.kind == ' ' || op.kind == '+' {
				if newCnt == 0 {
					newStart = op.newLine
				}
				newCnt++
			}
		}
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", oldStart, oldCnt, newStart, newCnt)
		for i := h.start; i < h.end; i++ {
			b.WriteByte(ops[i].kind)
			b.WriteString(ops[i].text)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

type diffOp struct {
	kind    byte // ' ', '-', '+'
	text    string
	oldLine int
	newLine int
}

func splitNonEmptyLines(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.TrimSuffix(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	return strings.Split(s, "\n")
}

func diffLinesLCS(a, b []string) []diffOp {
	n, m := len(a), len(b)
	// Guard against huge files with a bounded simple fallback.
	if n*m > 2_000_000 {
		out := make([]diffOp, 0, n+m)
		for i, ln := range a {
			out = append(out, diffOp{kind: '-', text: ln, oldLine: i + 1})
		}
		for j, ln := range b {
			out = append(out, diffOp{kind: '+', text: ln, newLine: j + 1})
		}
		return out
	}

	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}

	var ops []diffOp
	i, j := 0, 0
	for i < n && j < m {
		if a[i] == b[j] {
			ops = append(ops, diffOp{kind: ' ', text: a[i], oldLine: i + 1, newLine: j + 1})
			i++
			j++
		} else if dp[i+1][j] >= dp[i][j+1] {
			ops = append(ops, diffOp{kind: '-', text: a[i], oldLine: i + 1})
			i++
		} else {
			ops = append(ops, diffOp{kind: '+', text: b[j], newLine: j + 1})
			j++
		}
	}
	for i < n {
		ops = append(ops, diffOp{kind: '-', text: a[i], oldLine: i + 1})
		i++
	}
	for j < m {
		ops = append(ops, diffOp{kind: '+', text: b[j], newLine: j + 1})
		j++
	}
	return ops
}
