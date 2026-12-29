// Package preflight sizes tasks before dispatch using the unified SpannerCG
// code graph: it computes each task's blast radius (files and repositories
// reachable through inbound dependencies of its seed symbols), schedules
// tasks into lanes so tasks touching overlapping files never run in
// parallel, and renders a compact caller neighbourhood for judges.
//
// Graph access is behind the [Graph] interface; [CLIGraph] shells out to
// `spannercg impact --json`. When the graph is unavailable (or a report's file
// list had to be truncated), analysis degrades fail-closed: the report is
// marked Degraded (or TruncatedFiles > 0) and [Plan] serialises the batch into
// a single lane so unknown file radii never race in parallel.
package preflight

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bdkaizer/cine-harness2go/internal/procx"
)

// Limits.
const (
	MaxSeeds          = 16
	MaxDepth          = 4
	DefaultDepth      = 2
	MaxReportFiles    = 64
	maxWarningBytes   = 200
	maxImpactOutput   = 4 << 20
	maxJudgeBytes     = 4 << 10
	maxPatchSymbols   = 8
	defaultCLITimeout = 60 * time.Second
)

// ErrInvalid reports invalid input.
var ErrInvalid = errors.New("preflight: invalid input")

var symbolRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}(\.[A-Za-z_][A-Za-z0-9_]{0,63})?$`)

// ValidSymbol reports whether s is an acceptable seed symbol (Go identifier
// `Func` or single-dot `Type.Method`; never flag-like).
func ValidSymbol(s string) bool { return symbolRe.MatchString(s) }

// Node is one graph node in an impact result.
type Node struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	FilePath  string `json:"filePath"`
	StartLine int    `json:"startLine"`
}

// Impact is the inbound-dependency neighbourhood of a symbol.
type Impact struct {
	Symbol   string `json:"symbol"`
	Depth    int    `json:"depth"`
	Affected []Node `json:"affected"`
}

// Graph answers impact queries. Implementations must honour ctx.
type Graph interface {
	Impact(ctx context.Context, symbol string, depth int) (Impact, error)
}

// CLIGraph queries a local SQLite SpannerCG index via the spannercg CLI.
type CLIGraph struct {
	Bin         string // spannercg binary (default "spannercg")
	ProjectPath string // e.g. ~/.local/share/cine-graph-all
	Timeout     time.Duration
}

// Impact implements [Graph].
func (g CLIGraph) Impact(ctx context.Context, symbol string, depth int) (Impact, error) {
	if !ValidSymbol(symbol) {
		return Impact{}, fmt.Errorf("%w: symbol %q", ErrInvalid, symbol)
	}
	if depth < 1 || depth > MaxDepth {
		return Impact{}, fmt.Errorf("%w: depth %d", ErrInvalid, depth)
	}
	if strings.TrimSpace(g.ProjectPath) == "" {
		return Impact{}, fmt.Errorf("%w: empty graph project path", ErrInvalid)
	}
	bin := g.Bin
	if bin == "" {
		bin = "spannercg"
	}
	timeout := g.Timeout
	if timeout <= 0 {
		timeout = defaultCLITimeout
	}
	res, err := procx.Run(ctx, procx.Spec{
		Bin:            bin,
		Args:           []string{"impact", "-p", g.ProjectPath, "--json", "-d", fmt.Sprint(depth), "--", symbol},
		Timeout:        timeout,
		MaxStdoutBytes: maxImpactOutput,
	})
	if err != nil {
		return Impact{}, fmt.Errorf("preflight: spannercg impact %s: %w", symbol, err)
	}
	if res.ExitCode != 0 {
		return Impact{}, fmt.Errorf("preflight: spannercg impact %s: exit %d: %s", symbol, res.ExitCode, firstLine(res.Stderr))
	}
	return ParseImpact([]byte(res.Stdout))
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return clipUTF8(s, maxWarningBytes)
}

func clipUTF8(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// ParseImpact decodes `spannercg impact --json` output.
func ParseImpact(data []byte) (Impact, error) {
	if len(data) > maxImpactOutput {
		return Impact{}, fmt.Errorf("%w: impact output exceeds %d bytes", ErrInvalid, maxImpactOutput)
	}
	var imp Impact
	if err := json.Unmarshal(data, &imp); err != nil {
		return Impact{}, fmt.Errorf("%w: decode impact: %v", ErrInvalid, err)
	}
	return imp, nil
}

// Task is a dispatch candidate.
type Task struct {
	ID    string   `json:"id"`
	Repo  string   `json:"repo"`
	Seeds []string `json:"seeds"`
}

// Report is the bounded pre-flight result for one task. Files and TestFiles
// are capped at [MaxReportFiles] entries each so serialized mailbox tasks
// remain bounded; omitted counts are recorded in TruncatedFiles and
// TruncatedTestFiles.
type Report struct {
	TaskID             string   `json:"task_id"`
	Seeds              []string `json:"seeds,omitempty"`
	Files              []string `json:"files,omitempty"` // non-test files in the blast radius (capped at MaxReportFiles)
	TruncatedFiles     int      `json:"truncated_files,omitempty"`
	TestFiles          []string `json:"test_files,omitempty"` // test files exercising the radius (capped at MaxReportFiles)
	TruncatedTestFiles int      `json:"truncated_test_files,omitempty"`
	Repos              []string `json:"repos,omitempty"`
	CrossRepo          bool     `json:"cross_repo,omitempty"`
	Ambiguous          []string `json:"ambiguous,omitempty"` // seeds defined in more than one file
	Size               string   `json:"size"`                // S | M | L | unknown
	Degraded           bool     `json:"degraded,omitempty"`
	Warning            string   `json:"warning,omitempty"`
}

// Size thresholds on non-test files in the blast radius.
const (
	sizeSmallMax  = 5
	sizeMediumMax = 20
)

func sizeOf(files int) string {
	switch {
	case files <= sizeSmallMax:
		return "S"
	case files <= sizeMediumMax:
		return "M"
	}
	return "L"
}

func isTestFile(p string) bool {
	return strings.HasSuffix(p, "_test.go") || strings.Contains(p, "/testdata/")
}

func repoOf(p string) string {
	if i := strings.IndexByte(p, '/'); i > 0 {
		return p[:i]
	}
	return ""
}

// Analyze computes t's blast radius at depth (0 selects [DefaultDepth]).
// Invalid input is an error; graph failures yield a Degraded report.
func Analyze(ctx context.Context, g Graph, t Task, depth int) (Report, error) {
	if depth == 0 {
		depth = DefaultDepth
	}
	if depth < 1 || depth > MaxDepth {
		return Report{}, fmt.Errorf("%w: depth %d", ErrInvalid, depth)
	}
	if len(t.Seeds) == 0 || len(t.Seeds) > MaxSeeds {
		return Report{}, fmt.Errorf("%w: need 1..%d seeds", ErrInvalid, MaxSeeds)
	}
	for _, s := range t.Seeds {
		if !ValidSymbol(s) {
			return Report{}, fmt.Errorf("%w: seed %q", ErrInvalid, s)
		}
	}
	rep := Report{TaskID: t.ID, Seeds: slices.Clone(t.Seeds), Size: "unknown"}
	if g == nil {
		rep.Degraded, rep.Warning = true, "code graph not configured"
		return rep, nil
	}
	files, tests, repos := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, seed := range t.Seeds {
		imp, err := g.Impact(ctx, seed, depth)
		if err != nil {
			if ctx.Err() != nil {
				return Report{}, ctx.Err()
			}
			rep.Degraded, rep.Warning = true, clipUTF8(err.Error(), maxWarningBytes)
			rep.Files, rep.TestFiles, rep.Repos = nil, nil, nil
			return rep, nil
		}
		defs := map[string]bool{}
		short := seed[strings.LastIndexByte(seed, '.')+1:]
		for _, n := range imp.Affected {
			if n.FilePath == "" {
				continue
			}
			if n.Name == short {
				defs[n.FilePath] = true
			}
			if isTestFile(n.FilePath) {
				tests[n.FilePath] = true
			} else {
				files[n.FilePath] = true
			}
			if r := repoOf(n.FilePath); r != "" {
				repos[r] = true
			}
		}
		if len(defs) > 1 {
			rep.Ambiguous = append(rep.Ambiguous, seed)
		}
	}
	allFiles := keys(files)
	allTests := keys(tests)
	rep.Size = sizeOf(len(allFiles))
	if len(allFiles) > MaxReportFiles {
		rep.TruncatedFiles = len(allFiles) - MaxReportFiles
		allFiles = allFiles[:MaxReportFiles]
	}
	if len(allTests) > MaxReportFiles {
		rep.TruncatedTestFiles = len(allTests) - MaxReportFiles
		allTests = allTests[:MaxReportFiles]
	}
	rep.Files, rep.TestFiles, rep.Repos = allFiles, allTests, keys(repos)
	if t.Repo != "" && !repos[t.Repo] && len(repos) > 0 {
		rep.Warning = clipUTF8(fmt.Sprintf("seeds resolve outside target repo %s", t.Repo), maxWarningBytes)
	}
	rep.CrossRepo = len(rep.Repos) > 1
	if len(rep.Ambiguous) > 0 && rep.Warning == "" {
		rep.Warning = "ambiguous seeds widen the radius; qualify them as Type.Method"
	}
	return rep, nil
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Lane is a group of tasks that must run sequentially (in order); distinct
// lanes may run in parallel.
type Lane struct {
	Tasks     []string `json:"tasks"`
	Reason    string   `json:"reason,omitempty"` // why tasks share a lane
	CrossRepo bool     `json:"cross_repo,omitempty"`
}

// Plan groups reports into lanes. Tasks whose non-test file sets overlap are
// joined (transitively) into one lane. Fail-closed: if any report is Degraded
// or has TruncatedFiles > 0 (incomplete file radius), it could collide with
// any other task, so Plan joins the entire batch into a single serial lane.
// Lanes and tasks within lanes keep input order.
func Plan(reports []Report) []Lane {
	n := len(reports)
	if n == 0 {
		return nil
	}
	parent := make([]int, n)
	for i := range parent {
		parent[i] = i
	}
	find := func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	union := func(a, b int) {
		ra, rb := find(a), find(b)
		if ra == rb {
			return
		}
		if ra < rb {
			parent[rb] = ra
		} else {
			parent[ra] = rb
		}
	}
	owner := map[string]int{}
	overlap := make([]bool, n)
	serialReason := ""
	for _, r := range reports {
		if r.Degraded {
			serialReason = "code graph unavailable: serialised"
			break
		}
		if r.TruncatedFiles > 0 && serialReason == "" {
			serialReason = "truncated blast radius: serialised"
		}
	}
	if serialReason != "" {
		for i := 1; i < n; i++ {
			union(0, i)
		}
	} else {
		for i, r := range reports {
			for _, f := range r.Files {
				if j, ok := owner[f]; ok {
					union(j, i)
					overlap[i], overlap[j] = true, true
				} else {
					owner[f] = i
				}
			}
		}
	}
	var lanes []Lane
	index := map[int]int{}
	for i, r := range reports {
		root := find(i)
		li, ok := index[root]
		if !ok {
			li = len(lanes)
			index[root] = li
			lanes = append(lanes, Lane{})
		}
		l := &lanes[li]
		l.Tasks = append(l.Tasks, r.TaskID)
		l.CrossRepo = l.CrossRepo || r.CrossRepo
		switch {
		case serialReason != "":
			l.Reason = serialReason
		case overlap[i] && l.Reason == "":
			l.Reason = "overlapping files"
		}
	}
	return lanes
}

var (
	hunkFuncRe  = regexp.MustCompile(`^@@ [^@]* @@ func (?:\([^)]*?\*?([A-Za-z_][A-Za-z0-9_]*)(?:\[[^\]]*\])?\) )?([A-Za-z_][A-Za-z0-9_]*)`)
	addedFuncRe = regexp.MustCompile(`^[+-]func (?:\([^)]*?\*?([A-Za-z_][A-Za-z0-9_]*)(?:\[[^\]]*\])?\) )?([A-Za-z_][A-Za-z0-9_]*)`)
)

// SymbolsFromPatch extracts up to 8 changed Go function/method names from a
// unified diff (hunk headers and added/removed `func` lines), as `Type.Method`
// or `Func`, in first-seen order. Test files are skipped. File paths are taken
// from `--- a/` and `+++ b/` headers so spaces in paths and deleted Go files
// are handled; exotic generic receivers whose type-parameter constraints
// contain nested `]` or `)` are skipped on a best-effort basis.
func SymbolsFromPatch(patch []byte) []string {
	var out []string
	seen := map[string]bool{}
	inGo := false
	var oldFile string
	isNonTestGo := func(p string) bool {
		return strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go")
	}
	trimHeaderPath := func(ln, prefix string) string {
		p := strings.TrimPrefix(ln, prefix)
		if i := strings.IndexByte(p, '\t'); i >= 0 {
			p = p[:i]
		}
		return strings.TrimSpace(p)
	}
	sc := bufio.NewScanner(bytes.NewReader(patch))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() && len(out) < maxPatchSymbols {
		ln := sc.Text()
		switch {
		case strings.HasPrefix(ln, "diff --git "):
			inGo, oldFile = false, ""
			continue
		case strings.HasPrefix(ln, "--- "):
			p := trimHeaderPath(ln, "--- ")
			oldFile = strings.TrimPrefix(p, "a/")
			if p != "/dev/null" {
				inGo = isNonTestGo(oldFile)
			}
			continue
		case strings.HasPrefix(ln, "+++ "):
			p := trimHeaderPath(ln, "+++ ")
			if p == "/dev/null" {
				inGo = isNonTestGo(oldFile)
			} else {
				inGo = isNonTestGo(strings.TrimPrefix(p, "b/"))
			}
			continue
		}
		if !inGo {
			continue
		}
		var m []string
		if strings.HasPrefix(ln, "@@") {
			m = hunkFuncRe.FindStringSubmatch(ln)
		} else {
			m = addedFuncRe.FindStringSubmatch(ln)
		}
		if m == nil {
			continue
		}
		sym := m[2]
		if m[1] != "" {
			sym = m[1] + "." + m[2]
		}
		if ValidSymbol(sym) && !seen[sym] {
			seen[sym] = true
			out = append(out, sym)
		}
	}
	return out
}

// JudgeContext renders the dependents of the patch's changed symbols as a
// compact Markdown list (at most 4 KiB) for an LLM judge. It returns "" when
// no symbols are found or the graph yields nothing. Graph errors are reported
// inline rather than failing the judge, and a cancelled ctx stops remaining
// queries promptly.
func JudgeContext(ctx context.Context, g Graph, patch []byte) string {
	syms := SymbolsFromPatch(patch)
	if g == nil || len(syms) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("# Dependents of changed symbols (SpannerCG impact, depth 1)\n\n")
	b.WriteString("Check that each caller still satisfies the changed contract.\n\n")
	wrote := false
	for _, s := range syms {
		if ctx.Err() != nil {
			break
		}
		imp, err := g.Impact(ctx, s, 1)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			fmt.Fprintf(&b, "- `%s`: graph unavailable\n", s)
			continue
		}
		short := s[strings.LastIndexByte(s, '.')+1:]
		var deps []string
		for _, n := range imp.Affected {
			if n.Name == short || n.FilePath == "" {
				continue
			}
			deps = append(deps, fmt.Sprintf("%s (%s:%d)", n.Name, n.FilePath, n.StartLine))
		}
		if len(deps) == 0 {
			continue
		}
		wrote = true
		fmt.Fprintf(&b, "- `%s` ← %s\n", s, strings.Join(deps, ", "))
		if b.Len() > maxJudgeBytes {
			break
		}
	}
	if !wrote {
		return ""
	}
	out := b.String()
	if len(out) > maxJudgeBytes {
		out = clipUTF8(out, maxJudgeBytes) + "\n…[truncated]\n"
	}
	return out
}
