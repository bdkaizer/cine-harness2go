package vmworker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bdkaizer/cine-harness2go/internal/bench/godev"
	"github.com/bdkaizer/cine-harness2go/internal/ledgerdoc"
	"github.com/bdkaizer/cine-harness2go/internal/mcpcine"
	"github.com/bdkaizer/cine-harness2go/internal/preflight"
	"github.com/bdkaizer/cine-harness2go/internal/v3drive"
)

// DefaultGraphDir is the default unified SQLite SpannerCG workspace inside GemVM.
const DefaultGraphDir = "/tmp/cine-graph-all"

// VocabOptions configures [Vocab] (`h2go vm vocab`).
type VocabOptions struct {
	Term      string
	ReposRoot string // default /tmp/cine-gemvm-repos
}

// Vocab searches `cine-domain/docs/GLOSSARY.md` and `cine-domain/schemas/*.schema.json`
// under opts.ReposRoot for term (or lists available sections and schemas when empty).
func Vocab(_ context.Context, opts VocabOptions) (string, error) {
	reposRoot := strings.TrimSpace(opts.ReposRoot)
	if reposRoot == "" {
		reposRoot = DefaultReposRoot
	}
	domainDir := filepath.Join(reposRoot, "cine-domain")
	glossaryPath := filepath.Join(domainDir, "docs", "GLOSSARY.md")
	glossaryRaw, gErr := os.ReadFile(glossaryPath)
	schemasDir := filepath.Join(domainDir, "schemas")
	schemaEntries, sErr := os.ReadDir(schemasDir)
	if gErr != nil && sErr != nil {
		return "", fmt.Errorf("vmworker vocab: cine-domain not found under %s (glossary: %v)", domainDir, gErr)
	}

	term := strings.TrimSpace(opts.Term)
	termLow := strings.ToLower(term)

	var b strings.Builder
	if gErr == nil {
		sections := splitMarkdownSections(string(glossaryRaw))
		if term == "" {
			b.WriteString("cine-domain GLOSSARY headings:\n")
			for _, sec := range sections {
				fmt.Fprintf(&b, "  - %s\n", sec.Heading)
			}
		} else {
			matched := 0
			for _, sec := range sections {
				if strings.Contains(strings.ToLower(sec.Heading), termLow) || strings.Contains(strings.ToLower(sec.Body), termLow) {
					if matched > 0 {
						b.WriteString("\n---\n")
					}
					b.WriteString(sec.Heading)
					b.WriteByte('\n')
					b.WriteString(strings.TrimSpace(sec.Body))
					b.WriteByte('\n')
					matched++
				}
			}
			if matched == 0 {
				fmt.Fprintf(&b, "No GLOSSARY sections matched %q.\n", term)
			}
		}
	}

	if sErr == nil {
		var matchedSchemas []string
		for _, e := range schemaEntries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".schema.json") {
				continue
			}
			if term == "" {
				matchedSchemas = append(matchedSchemas, e.Name())
				continue
			}
			if strings.Contains(strings.ToLower(e.Name()), termLow) {
				matchedSchemas = append(matchedSchemas, e.Name())
				continue
			}
			if raw, rErr := os.ReadFile(filepath.Join(schemasDir, e.Name())); rErr == nil {
				if strings.Contains(strings.ToLower(string(raw)), termLow) {
					matchedSchemas = append(matchedSchemas, e.Name())
				}
			}
		}
		slices.Sort(matchedSchemas)
		if len(matchedSchemas) > 0 {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString("Matching cine-domain schemas:\n")
			for _, name := range matchedSchemas {
				fmt.Fprintf(&b, "  - schemas/%s\n", name)
			}
		}
	}
	return b.String(), nil
}

type mdSection struct {
	Heading string
	Body    string
}

func splitMarkdownSections(content string) []mdSection {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	var out []mdSection
	var cur *mdSection
	var body []string
	flush := func() {
		if cur != nil {
			cur.Body = strings.Join(body, "\n")
			out = append(out, *cur)
			cur = nil
			body = nil
		}
	}
	for _, line := range lines {
		if strings.HasPrefix(line, "## ") || strings.HasPrefix(line, "### ") {
			flush()
			cur = &mdSection{Heading: strings.TrimSpace(line)}
			continue
		}
		if cur != nil {
			body = append(body, line)
		}
	}
	flush()
	return out
}

// ImpactOptions configures [Impact] (`h2go vm impact`).
type ImpactOptions struct {
	Target       string // stage dir or canonical repo name
	Symbols      []string
	Depth        int
	ReposRoot    string
	GraphDir     string
	SpannerCGBin string
	Graph        preflight.Graph // optional test override
}

// Impact runs SpannerCG blast-radius analysis over opts.Symbols and renders a
// compact summary of affected production and test files.
func Impact(ctx context.Context, opts ImpactOptions) (string, error) {
	if len(opts.Symbols) == 0 {
		return "", errors.New("vmworker impact: at least one symbol is required")
	}
	repo, _, err := resolveTargetRepoAndDir(opts.Target, opts.ReposRoot)
	if err != nil {
		return "", fmt.Errorf("vmworker impact: %w", err)
	}
	depth := opts.Depth
	if depth <= 0 {
		depth = 2
	}
	if depth > 4 {
		depth = 4
	}
	g := opts.Graph
	if g == nil {
		graphDir := strings.TrimSpace(opts.GraphDir)
		if graphDir == "" {
			graphDir = DefaultGraphDir
		}
		g = preflight.CLIGraph{
			Bin:         strings.TrimSpace(opts.SpannerCGBin),
			ProjectPath: graphDir,
		}
	}
	rep, err := preflight.Analyze(ctx, g, preflight.Task{
		ID:    "vm-impact",
		Repo:  repo,
		Seeds: opts.Symbols,
	}, depth)
	if err != nil {
		return "", fmt.Errorf("vmworker impact: %w", err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Impact for %s (size=%s, files=%d, tests=%d, degraded=%v)\n",
		repo, rep.Size, len(rep.Files), len(rep.TestFiles), rep.Degraded)
	if len(rep.Files) > 0 {
		b.WriteString("Production files:\n")
		for _, f := range rep.Files {
			fmt.Fprintf(&b, "  - %s\n", f)
		}
	}
	if len(rep.TestFiles) > 0 {
		b.WriteString("Test files:\n")
		for _, f := range rep.TestFiles {
			fmt.Fprintf(&b, "  - %s\n", f)
		}
	}
	return b.String(), nil
}

// PlanOptions configures [Plan] (`h2go vm plan`).
type PlanOptions struct {
	Target    string // stage dir or canonical repo name
	Section   string // optional heading filter
	ReposRoot string
}

// Plan reads `PLAN.md` or `docs/PLAN.md` for opts.Target, optionally filtering
// to sections matching opts.Section.
func Plan(_ context.Context, opts PlanOptions) (string, error) {
	repo, dir, err := resolveTargetRepoAndDir(opts.Target, opts.ReposRoot)
	if err != nil {
		return "", fmt.Errorf("vmworker plan: %w", err)
	}
	reg, err := newSingleRepoRegistry(repo, dir)
	if err != nil {
		return "", fmt.Errorf("vmworker plan: %w", err)
	}
	planPath, raw, err := reg.ReadPlan(repo)
	if err != nil {
		return "", fmt.Errorf("vmworker plan: %w", err)
	}
	content := string(raw)
	secFilter := strings.TrimSpace(opts.Section)
	if secFilter == "" {
		return fmt.Sprintf("# %s (%s)\n\n%s", repo, filepath.Base(planPath), content), nil
	}
	low := strings.ToLower(secFilter)
	var b strings.Builder
	matched := 0
	for _, sec := range splitMarkdownSections(content) {
		if strings.Contains(strings.ToLower(sec.Heading), low) {
			if matched > 0 {
				b.WriteString("\n---\n")
			}
			b.WriteString(sec.Heading)
			b.WriteByte('\n')
			b.WriteString(strings.TrimSpace(sec.Body))
			b.WriteByte('\n')
			matched++
		}
	}
	if matched == 0 {
		return fmt.Sprintf("No PLAN.md sections matched %q in %s.\n", secFilter, repo), nil
	}
	return b.String(), nil
}

// BacklogOptions configures [Backlog] (`h2go vm backlog`).
type BacklogOptions struct {
	Target        string // stage dir or canonical repo name
	Status        string // "deferred" (default) | "resolved" | "all"
	IncludeBodies bool
	ReposRoot     string
}

// Backlog reads `docs/REVIEW_BACKLOG.md` for opts.Target and renders its
// deferred and/or resolved items.
func Backlog(_ context.Context, opts BacklogOptions) (string, error) {
	repo, dir, err := resolveTargetRepoAndDir(opts.Target, opts.ReposRoot)
	if err != nil {
		return "", fmt.Errorf("vmworker backlog: %w", err)
	}
	reg, err := newSingleRepoRegistry(repo, dir)
	if err != nil {
		return "", fmt.Errorf("vmworker backlog: %w", err)
	}
	doc, err := reg.ReadBacklog(repo)
	if err != nil {
		return "", fmt.Errorf("vmworker backlog: %w", err)
	}
	status := strings.ToLower(strings.TrimSpace(opts.Status))
	if status == "" {
		status = "deferred"
	}
	var sections []string
	switch status {
	case "deferred":
		sections = []string{"Deferred"}
	case "resolved":
		sections = []string{"Resolved"}
	case "all":
		sections = []string{"Deferred", "Resolved"}
	default:
		return "", fmt.Errorf("vmworker backlog: invalid status %q (expected deferred, resolved, or all)", opts.Status)
	}
	var b strings.Builder
	for _, sec := range sections {
		items := doc.Items(sec)
		fmt.Fprintf(&b, "%s %s (%d):\n", repo, sec, len(items))
		for _, it := range items {
			fmt.Fprintf(&b, "  - %s\n", it.Heading())
			if opts.IncludeBodies && strings.TrimSpace(it.Body) != "" {
				for line := range strings.SplitSeq(strings.TrimSpace(it.Body), "\n") {
					fmt.Fprintf(&b, "      %s\n", line)
				}
			}
		}
	}
	return b.String(), nil
}

// AuditOptions configures [Audit] (`h2go vm audit`).
type AuditOptions struct {
	Target    string // stage dir or canonical repo name
	BaseRef   string // default "main"
	Mode      string // "blocking" | "advisory" (default "blocking")
	ReposRoot string
}

// Audit runs [mcpcine.AuditWorkspaceDiff] (AP-01..05 AST + answer-free taint +
// ledger fence) against opts.Target and returns the structured result and a
// concise text summary.
func Audit(ctx context.Context, opts AuditOptions) (mcpcine.WorkspaceDiffAuditResult, string, error) {
	repo, dir, err := resolveTargetRepoAndDir(opts.Target, opts.ReposRoot)
	if err != nil {
		return mcpcine.WorkspaceDiffAuditResult{}, "", fmt.Errorf("vmworker audit: %w", err)
	}
	baseRef := strings.TrimSpace(opts.BaseRef)
	if baseRef == "" {
		baseRef = "main"
	}
	mode := strings.ToLower(strings.TrimSpace(opts.Mode))
	if mode == "" {
		mode = godev.StaticAuditModeBlocking
	}
	if mode != godev.StaticAuditModeBlocking && mode != godev.StaticAuditModeAdvisory {
		return mcpcine.WorkspaceDiffAuditResult{}, "", fmt.Errorf("vmworker audit: invalid mode %q (expected blocking or advisory)", opts.Mode)
	}
	res, err := mcpcine.AuditWorkspaceDiff(ctx, mcpcine.WorkspaceDiffAuditOptions{
		Repo:             repo,
		Dir:              dir,
		BaseRef:          baseRef,
		Mode:             mode,
		CheckWorkerFence: true,
	})
	if err != nil {
		return mcpcine.WorkspaceDiffAuditResult{}, "", fmt.Errorf("vmworker audit: %w", err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Audit %s (base=%s mode=%s): blocking=%d advisory=%d taint_clean=%v\n",
		repo, baseRef, mode, res.BlockingCount, res.AdvisoryCount, res.VerdictClean)
	if !res.VerdictClean && res.VerdictError != "" {
		fmt.Fprintf(&b, "  taint_error: %s\n", res.VerdictError)
	}
	if strings.TrimSpace(res.Summary) != "" {
		b.WriteString(res.Summary)
		if !strings.HasSuffix(res.Summary, "\n") {
			b.WriteByte('\n')
		}
	}
	for _, w := range res.LedgerWarnings {
		fmt.Fprintf(&b, "  ledger_warning: %s\n", w)
	}
	return res, b.String(), nil
}

func resolveTargetRepoAndDir(target, reposRoot string) (string, string, error) {
	t := strings.TrimSpace(target)
	if t == "" {
		return "", "", errors.New("target directory or repository name is required")
	}
	if strings.TrimSpace(reposRoot) == "" {
		reposRoot = DefaultReposRoot
	}
	if st, err := os.Stat(t); err == nil && st.IsDir() {
		absDir, err := filepath.Abs(t)
		if err != nil {
			return "", "", err
		}
		repo := inferRepoName(absDir)
		if repo == "" {
			base := filepath.Base(absDir)
			if v3drive.ValidateRepoName(base) == nil {
				repo = base
			}
		}
		if repo == "" {
			return "", "", fmt.Errorf("cannot infer repository name from %q", absDir)
		}
		return repo, absDir, nil
	}
	if err := v3drive.ValidateRepoName(t); err != nil {
		return "", "", fmt.Errorf("%q is neither an existing directory nor a valid repo name (%w)", t, err)
	}
	dir := filepath.Join(reposRoot, t)
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return "", "", fmt.Errorf("repository directory not found at %s", dir)
	}
	return t, dir, nil
}

func newSingleRepoRegistry(repo, dir string) (*ledgerdoc.Registry, error) {
	parent := filepath.Dir(dir)
	reg, err := ledgerdoc.NewRegistry(parent, []string{repo})
	if err != nil {
		return nil, err
	}
	if filepath.Base(dir) != repo {
		return reg.WithOverride(repo, dir)
	}
	return reg, nil
}
