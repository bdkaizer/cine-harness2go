package mcpcine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/bdkaizer/cine-harness2go/internal/ledgerdoc"
)

// ErrForbidden is returned when a tool is called by a role lacking permission.
var ErrForbidden = errors.New("mcpcine: forbidden for role")

type tool struct {
	name        string
	description string
	schema      map[string]any
	writes      bool
	run         func(ctx context.Context, s *Server, args json.RawMessage) (any, error)
}

func obj(props map[string]any, required ...string) map[string]any {
	m := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		m["required"] = required
	}
	return m
}

var (
	strProp  = map[string]any{"type": "string"}
	repoProp = map[string]any{"type": "string", "description": "cine-family repository name, e.g. cine-tools"}
)

func tools() []tool {
	return []tool{
		{
			name:        "plan.read",
			description: "Read the repository roadmap (PLAN.md or docs/PLAN.md). Optional `section` returns only level-2/3 sections whose heading contains the text.",
			schema:      obj(map[string]any{"repo": repoProp, "section": strProp}, "repo"),
			run:         runPlanRead,
		},
		{
			name:        "backlog.list",
			description: "List docs/REVIEW_BACKLOG.md items in the Deferred (default) or Resolved section. Set `bodies` to include item bodies.",
			schema: obj(map[string]any{
				"repo":    repoProp,
				"section": map[string]any{"type": "string", "enum": []string{"deferred", "resolved"}},
				"bodies":  map[string]any{"type": "boolean"},
			}, "repo"),
			run: runBacklogList,
		},
		{
			name:        "backlog.defer",
			description: "Append a finding to `## Deferred` (orchestrator only). Heading is rendered as `### <id> · <severity> · <title>`.",
			schema: obj(map[string]any{
				"repo": repoProp, "id": strProp, "severity": strProp, "title": strProp, "body": strProp,
			}, "repo", "id", "title"),
			writes: true,
			run:    runBacklogDefer,
		},
		{
			name:        "backlog.resolve",
			description: "Move a deferred item to the top of `## Resolved`, citing a PR/commit/branch `ref` (orchestrator only).",
			schema:      obj(map[string]any{"repo": repoProp, "id": strProp, "ref": strProp}, "repo", "id", "ref"),
			writes:      true,
			run:         runBacklogResolve,
		},
		{
			name: "ci.run",
			description: "Run the repository CI gate (`BASH_ENV= GOWORK=off bash scripts/ci.sh`) or, when `pkgs` is set, " +
				"`go test -race -count=1 <pkgs>`. Returns pass/fail plus only failing tests and error lines.",
			schema: obj(map[string]any{
				"repo":        repoProp,
				"pkgs":        map[string]any{"type": "array", "items": strProp, "description": "relative package patterns such as ./internal/foo/..."},
				"timeout_sec": map[string]any{"type": "integer", "minimum": 1},
			}, "repo"),
			run: runCI,
		},
		{
			name:        "domain.vocab",
			description: "Look up a term in the cine-domain glossary (docs/GLOSSARY.md) and list schemas mentioning it. Empty `term` lists glossary headings.",
			schema:      obj(map[string]any{"term": strProp}),
			run:         runVocab,
		},
	}
}

func (s *Server) allowed(t tool) bool { return !t.writes || s.role == RoleOrchestrator }

func (s *Server) toolDefs() []map[string]any {
	var out []map[string]any
	for _, t := range tools() {
		if !s.allowed(t) {
			continue
		}
		out = append(out, map[string]any{"name": t.name, "description": t.description, "inputSchema": t.schema})
	}
	return out
}

func (s *Server) lookup(name string) (tool, bool) {
	for _, t := range tools() {
		if t.name == name {
			if !s.allowed(t) {
				return tool{}, false
			}
			return t, true
		}
	}
	return tool{}, false
}

func decode(args json.RawMessage, v any) error {
	dec := json.NewDecoder(strings.NewReader(string(args)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("invalid arguments: %w", err)
	}
	return nil
}

// --- plan.read ---

func runPlanRead(_ context.Context, s *Server, args json.RawMessage) (any, error) {
	var a struct {
		Repo    string `json:"repo"`
		Section string `json:"section"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	path, data, err := s.reg.ReadPlan(a.Repo)
	if err != nil {
		return nil, err
	}
	text := string(data)
	if q := strings.TrimSpace(a.Section); q != "" {
		var parts []string
		for _, sec := range splitSections(text) {
			if strings.Contains(strings.ToLower(sec.heading), strings.ToLower(q)) {
				parts = append(parts, sec.text)
			}
		}
		if len(parts) == 0 {
			return nil, fmt.Errorf("no plan section matching %q", q)
		}
		text = strings.Join(parts, "\n")
	}
	rel := filepath.Base(path)
	if repoDir, dErr := s.reg.RepoDir(a.Repo); dErr == nil {
		if r, rErr := filepath.Rel(repoDir, path); rErr == nil && filepath.IsLocal(r) {
			rel = filepath.Join(a.Repo, r)
		}
	}
	return map[string]any{"path": filepath.ToSlash(rel), "text": capText(text, MaxToolTextBytes*2/3)}, nil
}

type mdSection struct{ heading, text string }

// splitSections splits Markdown into level-2/3 sections (fenced code aware).
func splitSections(text string) []mdSection {
	var out []mdSection
	var cur *mdSection
	var b strings.Builder
	flush := func() {
		if cur != nil {
			cur.text = strings.TrimRight(b.String(), "\n") + "\n"
			out = append(out, *cur)
		}
		b.Reset()
	}
	inFence := false
	for ln := range strings.SplitSeq(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(ln), "```") {
			inFence = !inFence
		}
		if !inFence && (strings.HasPrefix(ln, "## ") || strings.HasPrefix(ln, "### ")) {
			flush()
			cur = &mdSection{heading: strings.TrimLeft(ln, "# ")}
		}
		if cur != nil {
			b.WriteString(ln)
			b.WriteByte('\n')
		}
	}
	flush()
	return out
}

// --- backlog.* ---

func runBacklogList(_ context.Context, s *Server, args json.RawMessage) (any, error) {
	var a struct {
		Repo    string `json:"repo"`
		Section string `json:"section"`
		Bodies  bool   `json:"bodies"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	name := ledgerdoc.SectionDeferred
	switch strings.ToLower(a.Section) {
	case "", "deferred":
	case "resolved":
		name = ledgerdoc.SectionResolved
	default:
		return nil, fmt.Errorf("section must be deferred or resolved")
	}
	doc, err := s.reg.ReadBacklog(a.Repo)
	if err != nil {
		return nil, err
	}
	items := doc.Items(name)
	if !a.Bodies {
		for i := range items {
			items[i].Body = ""
		}
	}
	if items == nil {
		items = []ledgerdoc.Item{}
	}
	total := len(items)
	truncated := false
	for {
		res := map[string]any{"repo": a.Repo, "section": strings.ToLower(name), "count": total, "items": items, "truncated": truncated}
		raw, mErr := json.Marshal(res)
		if mErr != nil || len(raw) <= MaxToolTextBytes || len(items) == 0 {
			return res, nil
		}
		// Shed bodies first, then trailing items, until the response fits.
		truncated = true
		if hasBodies(items) {
			items = withoutBodies(items)
			continue
		}
		items = items[:len(items)-1]
	}
}

func runBacklogDefer(ctx context.Context, s *Server, args json.RawMessage) (any, error) {
	if s.role != RoleOrchestrator {
		return nil, ErrForbidden
	}
	var a struct {
		Repo     string `json:"repo"`
		ID       string `json:"id"`
		Severity string `json:"severity"`
		Title    string `json:"title"`
		Body     string `json:"body"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	it := ledgerdoc.Item{ID: a.ID, Severity: a.Severity, Title: a.Title, Body: a.Body}
	if err := s.reg.UpdateBacklog(ctx, a.Repo, func(d *ledgerdoc.Doc) error { return d.Defer(it) }); err != nil {
		return nil, err
	}
	return map[string]any{"repo": a.Repo, "deferred": a.ID}, nil
}

func runBacklogResolve(ctx context.Context, s *Server, args json.RawMessage) (any, error) {
	if s.role != RoleOrchestrator {
		return nil, ErrForbidden
	}
	var a struct {
		Repo string `json:"repo"`
		ID   string `json:"id"`
		Ref  string `json:"ref"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if err := s.reg.UpdateBacklog(ctx, a.Repo, func(d *ledgerdoc.Doc) error { return d.Resolve(a.ID, a.Ref) }); err != nil {
		return nil, err
	}
	return map[string]any{"repo": a.Repo, "resolved": a.ID, "ref": a.Ref}, nil
}

// --- domain.vocab ---

const domainRepo = "cine-domain"

var termOK = func(t string) bool {
	if len(t) > 64 {
		return false
	}
	for _, r := range t {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func runVocab(_ context.Context, s *Server, args json.RawMessage) (any, error) {
	var a struct {
		Term string `json:"term"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	term := strings.TrimSpace(a.Term)
	if !termOK(term) {
		return nil, fmt.Errorf("term must be at most 64 printable characters")
	}
	data, err := s.reg.ReadFile(domainRepo, filepath.Join("docs", "GLOSSARY.md"))
	if err != nil {
		return nil, err
	}
	secs := splitSections(string(data))
	if term == "" {
		heads := make([]string, 0, len(secs))
		for _, sec := range secs {
			heads = append(heads, sec.heading)
		}
		return map[string]any{"headings": heads}, nil
	}
	low := strings.ToLower(term)
	var matches []string
	for _, sec := range secs {
		if strings.Contains(strings.ToLower(sec.text), low) {
			matches = append(matches, sec.text)
		}
	}
	return map[string]any{
		"term":     term,
		"sections": capText(strings.Join(matches, "\n"), MaxToolTextBytes*2/3),
		"schemas":  s.schemasMentioning(low),
	}, nil
}

// Bounds for domain.vocab schema scanning.
const (
	maxSchemaFiles = 256
	maxSchemaBytes = 16 << 20
)

var schemaName = regexp.MustCompile(`^[A-Za-z0-9_.-]+\.json$`)

func (s *Server) schemasMentioning(lowTerm string) []string {
	dir, err := s.reg.RepoDir(domainRepo)
	if err != nil {
		return []string{}
	}
	entries, err := filepath.Glob(filepath.Join(dir, "schemas", "*.json"))
	if err != nil {
		return []string{}
	}
	out := []string{}
	if len(entries) > maxSchemaFiles {
		entries = entries[:maxSchemaFiles]
	}
	total := 0
	for _, p := range entries {
		base := filepath.Base(p)
		if !schemaName.MatchString(base) {
			continue
		}
		data, rErr := s.reg.ReadFile(domainRepo, filepath.Join("schemas", base))
		if rErr != nil {
			continue
		}
		if total += len(data); total > maxSchemaBytes {
			break
		}
		if strings.Contains(strings.ToLower(string(data)), lowTerm) {
			out = append(out, "schemas/"+base)
		}
	}
	slices.Sort(out)
	return out
}

func hasBodies(items []ledgerdoc.Item) bool {
	for _, it := range items {
		if it.Body != "" {
			return true
		}
	}
	return false
}

func withoutBodies(items []ledgerdoc.Item) []ledgerdoc.Item {
	out := make([]ledgerdoc.Item, len(items))
	for i, it := range items {
		it.Body = ""
		out[i] = it
	}
	return out
}
