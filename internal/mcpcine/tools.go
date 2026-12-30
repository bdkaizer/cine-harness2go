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
	"github.com/bdkaizer/cine-harness2go/internal/v3drive"
)

// ErrForbidden is returned when a tool is called by a role lacking permission.
var ErrForbidden = errors.New("mcpcine: forbidden for role")

type toolAnnotations struct {
	ReadOnlyHint    bool `json:"readOnlyHint"`
	DestructiveHint bool `json:"destructiveHint"`
	IdempotentHint  bool `json:"idempotentHint"`
	OpenWorldHint   bool `json:"openWorldHint"`
}

type tool struct {
	name         string
	description  string
	schema       map[string]any
	outputSchema map[string]any
	annotations  toolAnnotations
	taskSupport  string // TaskSupportForbidden (default) | TaskSupportOptional | TaskSupportRequired
	orchOnly     bool
	run          func(ctx context.Context, s *Server, args json.RawMessage, th *TaskHandle) (toolOutput, error)
}

func obj(props map[string]any, required ...string) map[string]any {
	m := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		m["required"] = required
	}
	return m
}

func openObj(props map[string]any, required ...string) map[string]any {
	m := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		m["required"] = required
	}
	return m
}

var (
	strProp  = map[string]any{"type": "string"}
	boolProp = map[string]any{"type": "boolean"}
	intProp  = map[string]any{"type": "integer"}
	repoProp = map[string]any{"type": "string", "description": "cine-family repository name, e.g. cine-tools"}

	readOnlyLocalAnnot = toolAnnotations{
		ReadOnlyHint:    true,
		DestructiveHint: false,
		IdempotentHint:  true,
		OpenWorldHint:   false,
	}
	mutatingLocalAnnot = toolAnnotations{
		ReadOnlyHint:    false,
		DestructiveHint: false,
		IdempotentHint:  false,
		OpenWorldHint:   false,
	}
)

func (s *Server) allTools() []tool {
	list := []tool{
		{
			name:        "plan.read",
			description: "Read the repository roadmap (PLAN.md or docs/PLAN.md). Optional `section` returns only level-2/3 sections whose heading contains the text.",
			schema:      obj(map[string]any{"repo": repoProp, "section": strProp}, "repo"),
			outputSchema: openObj(map[string]any{
				"path": strProp,
				"text": strProp,
			}, "path", "text"),
			annotations: readOnlyLocalAnnot,
			taskSupport: TaskSupportForbidden,
			run:         runPlanRead,
		},
		{
			name:        "backlog.list",
			description: "List docs/REVIEW_BACKLOG.md items in the Deferred (default) or Resolved section. Set `bodies` to include item bodies.",
			schema: obj(map[string]any{
				"repo":    repoProp,
				"section": map[string]any{"type": "string", "enum": []string{"deferred", "resolved"}},
				"bodies":  boolProp,
			}, "repo"),
			outputSchema: openObj(map[string]any{
				"repo":      strProp,
				"section":   strProp,
				"count":     intProp,
				"items":     map[string]any{"type": "array"},
				"truncated": boolProp,
			}, "repo", "section", "count", "items"),
			annotations: readOnlyLocalAnnot,
			taskSupport: TaskSupportForbidden,
			run:         runBacklogList,
		},
		{
			name:        "backlog.defer",
			description: "Append a finding to `## Deferred` (orchestrator only). Heading is rendered as `### <id> · <severity> · <title>`.",
			schema: obj(map[string]any{
				"repo": repoProp, "id": strProp, "severity": strProp, "title": strProp, "body": strProp,
			}, "repo", "id", "title"),
			outputSchema: openObj(map[string]any{"repo": strProp, "deferred": strProp}, "repo", "deferred"),
			annotations:  mutatingLocalAnnot,
			taskSupport:  TaskSupportForbidden,
			orchOnly:     true,
			run:          runBacklogDefer,
		},
		{
			name:         "backlog.resolve",
			description:  "Move a deferred item to the top of `## Resolved`, citing a PR/commit/branch `ref` (orchestrator only).",
			schema:       obj(map[string]any{"repo": repoProp, "id": strProp, "ref": strProp}, "repo", "id", "ref"),
			outputSchema: openObj(map[string]any{"repo": strProp, "resolved": strProp, "ref": strProp}, "repo", "resolved", "ref"),
			annotations:  mutatingLocalAnnot,
			taskSupport:  TaskSupportForbidden,
			orchOnly:     true,
			run:          runBacklogResolve,
		},
		{
			name:        "domain.vocab",
			description: "Look up a term in the cine-domain glossary (docs/GLOSSARY.md) and list schemas mentioning it. Empty `term` lists glossary headings.",
			schema:      obj(map[string]any{"term": strProp}),
			outputSchema: openObj(map[string]any{
				"term":     strProp,
				"sections": strProp,
				"schemas":  map[string]any{"type": "array", "items": strProp},
				"headings": map[string]any{"type": "array", "items": strProp},
			}),
			annotations: readOnlyLocalAnnot,
			taskSupport: TaskSupportForbidden,
			run:         runVocab,
		},
		{
			name:        "gdrive.status",
			description: "Inspect Workflow v3 Google Drive (`~/gdrive/gem/`) health: asset SHA-256 sync state, `cine-workspace.tar.gz` & `cine-scip.tar.xz` sizes vs. 10 MB cap, repo HEAD freshness, pending `vm-*.md` briefs, and queued outbox `.patch` packages.",
			schema:      obj(map[string]any{"gem_root": strProp}),
			outputSchema: openObj(map[string]any{
				"gem_root":           strProp,
				"mount_accessible":   boolProp,
				"all_assets_in_sync": boolProp,
				"in_sync_count":      intProp,
				"drifted_count":      intProp,
				"missing_count":      intProp,
			}, "gem_root", "mount_accessible", "all_assets_in_sync"),
			annotations: readOnlyLocalAnnot,
			taskSupport: TaskSupportForbidden,
			run:         runGDriveStatus,
		},
		{
			name:        "preflight.impact",
			description: "Compute code-graph blast radius (`Size` S/M/L, cross-repo check, affected files/tests) for Go symbols (`Func` or `Type.Method`) via local SQLite SpannerCG.",
			schema: obj(map[string]any{
				"repo":  repoProp,
				"seeds": map[string]any{"type": "array", "items": strProp, "minItems": 1, "description": "seed symbols such as ApplyOne or Mailbox.Renew"},
				"depth": map[string]any{"type": "integer", "minimum": 1, "maximum": 4},
			}, "repo", "seeds"),
			outputSchema: openObj(map[string]any{
				"repo":       strProp,
				"size":       strProp,
				"cross_repo": boolProp,
				"degraded":   boolProp,
				"repos":      map[string]any{"type": "array", "items": strProp},
				"files":      map[string]any{"type": "array", "items": strProp},
			}, "size"),
			annotations: readOnlyLocalAnnot,
			taskSupport: TaskSupportForbidden,
			run:         runPreflightImpact,
		},
		{
			name:        "lesson.search",
			description: "Search promoted cine-family domain lessons in SQLite FTS5 (`charness.db`) by domain/repository and free-text query.",
			schema: obj(map[string]any{
				"domain":      map[string]any{"type": "string", "description": "repository or domain name, e.g. cine-fx"},
				"query":       map[string]any{"type": "string", "description": "keywords or symbol names"},
				"only_helped": boolProp,
				"limit":       map[string]any{"type": "integer", "minimum": 1, "maximum": 10},
			}),
			outputSchema: openObj(map[string]any{
				"available": boolProp,
				"count":     intProp,
				"lessons":   map[string]any{"type": "array"},
			}, "available", "count", "lessons"),
			annotations: readOnlyLocalAnnot,
			taskSupport: TaskSupportForbidden,
			run:         runLessonSearch,
		},
		{
			name:        "workspace.diff_audit",
			description: "Fast (<200ms) pre-CI audit of uncommitted & committed branch edits: changed files, Go AST static anti-patterns (`AP-01..05`), answer-free verdict tripwire, and parallel-worker ledger-fence warnings.",
			schema: obj(map[string]any{
				"repo":     repoProp,
				"base_ref": map[string]any{"type": "string", "description": "optional git base ref (default HEAD, or origin/main when ahead)"},
				"mode":     map[string]any{"type": "string", "enum": []string{"advisory", "blocking"}},
			}, "repo"),
			outputSchema: openObj(map[string]any{
				"repo":            strProp,
				"head_sha":        strProp,
				"has_changes":     boolProp,
				"changed_files":   map[string]any{"type": "array", "items": strProp},
				"ledger_warnings": map[string]any{"type": "array", "items": strProp},
				"verdict_clean":   boolProp,
				"blocking_count":  intProp,
				"advisory_count":  intProp,
				"findings":        map[string]any{"type": "array"},
			}, "repo", "has_changes", "verdict_clean", "blocking_count"),
			annotations: readOnlyLocalAnnot,
			taskSupport: TaskSupportForbidden,
			run:         runWorkspaceDiffAudit,
		},
		{
			name: "ci.run",
			description: "Run the repository CI gate (`BASH_ENV= GOWORK=off bash scripts/ci.sh`) or, when `pkgs` is set, " +
				"`go test -race -count=1 <pkgs>`. Supports synchronous calls and async MCP Tasks (`params.task`), feeds lease supervision automatically, and records a tree-hash CI receipt on full green runs.",
			schema: obj(map[string]any{
				"repo":        repoProp,
				"pkgs":        map[string]any{"type": "array", "items": strProp, "description": "relative package patterns such as ./internal/foo/..."},
				"timeout_sec": map[string]any{"type": "integer", "minimum": 1},
			}, "repo"),
			outputSchema: openObj(map[string]any{
				"repo":        strProp,
				"command":     strProp,
				"full_ci":     boolProp,
				"passed":      boolProp,
				"exit_code":   intProp,
				"timed_out":   boolProp,
				"duration_ms": intProp,
				"summary":     strProp,
			}, "repo", "passed", "exit_code"),
			annotations: toolAnnotations{
				ReadOnlyHint:    false,
				DestructiveHint: false,
				IdempotentHint:  true,
				OpenWorldHint:   false,
			},
			taskSupport: TaskSupportOptional,
			run:         runCI,
		},
		{
			name:        "patch.export",
			description: "Stage a Workflow v3 `<repo>__<ts>__<sha7>__<slug>.patch` + `.meta.json` package from committed changes in `repo` (never auto-merges). Automatically stamps `ci_passed: true` only when the exact current git tree passed a full `ci.run`.",
			schema: obj(map[string]any{
				"repo":          repoProp,
				"base_ref":      map[string]any{"type": "string", "description": "base commit/ref for format-patch (default HEAD~1 or main)"},
				"branch":        map[string]any{"type": "string", "description": "target branch name, e.g. feat/my-change"},
				"title":         map[string]any{"type": "string", "description": "conventional PR/commit title"},
				"body":          strProp,
				"dispatch_id":   map[string]any{"type": "string", "description": "optional Gemini VM dispatch_id (`vm-YYYYMMDD-NNN`) written into .meta.json for `h2go land` routing"},
				"origin":        map[string]any{"type": "string", "description": "optional patch origin label written into .meta.json (e.g. `gemvm`)"},
				"ci_receipt":    map[string]any{"type": "string", "description": "optional SEP-2567 ci_receipt token returned by ci.run (auto-loaded from disk when omitted)"},
				"require_ci":    map[string]any{"type": "boolean", "description": "require matching tree-hash full-CI receipt (default true; false in orchestrator mode triggers Tier 2 human approval)"},
				"approval_id":   map[string]any{"type": "string", "description": "Tier 2 human approval ID (`apr-...`) granted via `h2go approve`"},
				"approval_code": map[string]any{"type": "string", "description": "optional 6-char human approval code printed by `h2go approve`"},
			}, "repo", "branch", "title"),
			outputSchema: openObj(map[string]any{
				"status":      strProp,
				"repo":        strProp,
				"branch":      strProp,
				"base_sha":    strProp,
				"ci_passed":   boolProp,
				"ci_receipt":  strProp,
				"patch_path":  strProp,
				"meta_path":   strProp,
				"dispatch_id": strProp,
				"origin":      strProp,
				"approval_id": strProp,
			}),
			annotations: mutatingLocalAnnot,
			taskSupport: TaskSupportForbidden,
			run:         runPatchExport,
		},
		{
			name:        "worker.dispatch",
			description: "Launch an isolated `/tmp/work` supervised cine-family worker as an async MCP Task (`io.modelcontextprotocol/tasks`), backed by `mailbox.Supervisor` Option C stall/CPU watchdog (orchestrator only).",
			schema: obj(map[string]any{
				"mailbox_task_id": map[string]any{"type": "string", "description": "claim an already-posted mailbox task ID (or omit to post & claim ad-hoc)"},
				"repo":            repoProp,
				"branch":          strProp,
				"title":           strProp,
				"prompt":          strProp,
				"seeds":           map[string]any{"type": "array", "items": strProp},
				"run_ci":          boolProp,
				"max_wall_sec":    map[string]any{"type": "integer", "minimum": 10, "maximum": 21600},
				"preview_token":   map[string]any{"type": "string", "description": "Tier 1 2-phase preview_token (`prv1...`) confirming a non-trivial single-repo blast radius"},
				"approval_id":     map[string]any{"type": "string", "description": "Tier 2 human approval ID (`apr-...`) granted via `h2go approve` for cross-repo blast radius"},
				"approval_code":   map[string]any{"type": "string", "description": "optional 6-char human approval code"},
			}),
			outputSchema: openObj(map[string]any{
				"session_id": strProp,
				"task_id":    strProp,
				"repo":       strProp,
				"status":     strProp,
				"patch_path": strProp,
				"ci_passed":  boolProp,
			}, "session_id", "task_id", "status"),
			annotations: mutatingLocalAnnot,
			taskSupport: TaskSupportRequired,
			orchOnly:    true,
			run:         runWorkerDispatch,
		},
		{
			name:        "worker.task_status",
			description: "Inspect or long-poll (`wait_ms` up to 30000) an async MCP worker/CI task, waking immediately on phase milestone or completion (orchestrator only; tool mirror of `tasks/get`).",
			schema: obj(map[string]any{
				"task_id":           map[string]any{"type": "string", "description": "MCP taskId returned by worker.dispatch or async ci.run"},
				"wait_ms":           map[string]any{"type": "integer", "minimum": 0, "maximum": maxTaskWaitMS},
				"wake_on_milestone": boolProp,
			}, "task_id"),
			outputSchema: openObj(map[string]any{
				"taskId":        strProp,
				"status":        strProp,
				"statusMessage": strProp,
				"milestones":    map[string]any{"type": "array", "items": strProp},
			}, "taskId", "status"),
			annotations: readOnlyLocalAnnot,
			taskSupport: TaskSupportForbidden,
			orchOnly:    true,
			run:         runWorkerTaskStatus,
		},
		{
			name:        "worker.task_cancel",
			description: "Cancel a running async MCP task and immediately terminate its supervised worker process group (`-pgid`) and mailbox lease (orchestrator only; tool mirror of `tasks/cancel`).",
			schema: obj(map[string]any{
				"task_id":       strProp,
				"reason":        strProp,
				"preview_token": map[string]any{"type": "string", "description": "Tier 1 preview_token (`prv1...`) confirming cancellation of a 1..2-milestone active worker"},
				"approval_id":   map[string]any{"type": "string", "description": "Tier 2 human approval ID (`apr-...`) confirming cancellation of a >=3-milestone active worker"},
				"approval_code": strProp,
			}, "task_id"),
			outputSchema: openObj(map[string]any{
				"taskId":        strProp,
				"status":        strProp,
				"preview_token": strProp,
				"approval_id":   strProp,
			}),
			annotations: toolAnnotations{
				ReadOnlyHint:    false,
				DestructiveHint: true,
				IdempotentHint:  true,
				OpenWorldHint:   false,
			},
			taskSupport: TaskSupportForbidden,
			orchOnly:    true,
			run:         runWorkerTaskCancel,
		},
		{
			name:        "cine.events_poll",
			description: "Poll or long-poll (`wait_ms` up to 30000) cross-machine cine-family events (`gem.patch_ready`, `mailbox.lease_state`, `worker.task_lifecycle`) using a stateless resumable SEP-3415 `evc1...` cursor (orchestrator only; tool mirror of `events/poll`).",
			schema: obj(map[string]any{
				"cursor":  map[string]any{"type": "string", "description": "opaque `evc1...` cursor from a prior poll (omit for initial snapshot)"},
				"types":   map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": []string{EventGemPatchReady, EventMailboxLeaseState, EventWorkerTaskLifecycle}}},
				"wait_ms": map[string]any{"type": "integer", "minimum": 0, "maximum": maxTaskWaitMS},
			}),
			outputSchema: openObj(map[string]any{
				"count":       intProp,
				"events":      map[string]any{"type": "array"},
				"next_cursor": strProp,
			}, "count", "events", "next_cursor"),
			annotations: readOnlyLocalAnnot,
			taskSupport: TaskSupportForbidden,
			orchOnly:    true,
			run:         runCineEventsPoll,
		},
	}
	return list
}

func (s *Server) allowed(t tool) bool { return !t.orchOnly || s.role == RoleOrchestrator }

func (s *Server) toolDefs() []map[string]any {
	var out []map[string]any
	for _, t := range s.allTools() {
		if !s.allowed(t) {
			continue
		}
		support := t.taskSupport
		if support == "" {
			support = TaskSupportForbidden
		}
		def := map[string]any{
			"name":        t.name,
			"description": t.description,
			"inputSchema": t.schema,
			"annotations": t.annotations,
			"execution":   map[string]any{"taskSupport": support},
		}
		if t.outputSchema != nil {
			def["outputSchema"] = t.outputSchema
		}
		out = append(out, def)
	}
	return out
}

func (s *Server) lookup(name string) (tool, bool) {
	for _, t := range s.allTools() {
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

func runPlanRead(_ context.Context, s *Server, args json.RawMessage, _ *TaskHandle) (toolOutput, error) {
	var a struct {
		Repo    string `json:"repo"`
		Section string `json:"section"`
	}
	if err := decode(args, &a); err != nil {
		return toolOutput{}, err
	}
	path, data, err := s.reg.ReadPlan(a.Repo)
	if err != nil {
		return toolOutput{}, err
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
			return toolOutput{}, fmt.Errorf("no plan section matching %q", q)
		}
		text = strings.Join(parts, "\n")
	}
	rel := filepath.Base(path)
	if repoDir, dErr := s.reg.RepoDir(a.Repo); dErr == nil {
		if r, rErr := filepath.Rel(repoDir, path); rErr == nil && filepath.IsLocal(r) {
			rel = filepath.Join(a.Repo, r)
		}
	}
	return toolOutput{Data: map[string]any{
		"path": filepath.ToSlash(rel),
		"text": capText(text, MaxToolTextBytes/2),
	}}, nil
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

func runBacklogList(_ context.Context, s *Server, args json.RawMessage, _ *TaskHandle) (toolOutput, error) {
	var a struct {
		Repo    string `json:"repo"`
		Section string `json:"section"`
		Bodies  bool   `json:"bodies"`
	}
	if err := decode(args, &a); err != nil {
		return toolOutput{}, err
	}
	name := ledgerdoc.SectionDeferred
	switch strings.ToLower(a.Section) {
	case "", "deferred":
	case "resolved":
		name = ledgerdoc.SectionResolved
	default:
		return toolOutput{}, fmt.Errorf("section must be deferred or resolved")
	}
	doc, err := s.reg.ReadBacklog(a.Repo)
	if err != nil {
		return toolOutput{}, err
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
			return toolOutput{Data: res}, nil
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

func runBacklogDefer(ctx context.Context, s *Server, args json.RawMessage, _ *TaskHandle) (toolOutput, error) {
	if s.role != RoleOrchestrator {
		return toolOutput{}, ErrForbidden
	}
	var a struct {
		Repo     string `json:"repo"`
		ID       string `json:"id"`
		Severity string `json:"severity"`
		Title    string `json:"title"`
		Body     string `json:"body"`
	}
	if err := decode(args, &a); err != nil {
		return toolOutput{}, err
	}
	it := ledgerdoc.Item{ID: a.ID, Severity: a.Severity, Title: a.Title, Body: a.Body}
	if err := s.reg.UpdateBacklog(ctx, a.Repo, func(d *ledgerdoc.Doc) error { return d.Defer(it) }); err != nil {
		return toolOutput{}, err
	}
	return toolOutput{Data: map[string]any{"repo": a.Repo, "deferred": a.ID}}, nil
}

func runBacklogResolve(ctx context.Context, s *Server, args json.RawMessage, _ *TaskHandle) (toolOutput, error) {
	if s.role != RoleOrchestrator {
		return toolOutput{}, ErrForbidden
	}
	var a struct {
		Repo string `json:"repo"`
		ID   string `json:"id"`
		Ref  string `json:"ref"`
	}
	if err := decode(args, &a); err != nil {
		return toolOutput{}, err
	}
	if err := s.reg.UpdateBacklog(ctx, a.Repo, func(d *ledgerdoc.Doc) error { return d.Resolve(a.ID, a.Ref) }); err != nil {
		return toolOutput{}, err
	}
	return toolOutput{Data: map[string]any{"repo": a.Repo, "resolved": a.ID, "ref": a.Ref}}, nil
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

func runVocab(_ context.Context, s *Server, args json.RawMessage, _ *TaskHandle) (toolOutput, error) {
	var a struct {
		Term string `json:"term"`
	}
	if err := decode(args, &a); err != nil {
		return toolOutput{}, err
	}
	term := strings.TrimSpace(a.Term)
	if !termOK(term) {
		return toolOutput{}, fmt.Errorf("term must be at most 64 printable characters")
	}
	data, err := s.reg.ReadFile(domainRepo, filepath.Join("docs", "GLOSSARY.md"))
	if err != nil {
		return toolOutput{}, err
	}
	secs := splitSections(string(data))
	if term == "" {
		heads := make([]string, 0, len(secs))
		for _, sec := range secs {
			heads = append(heads, sec.heading)
		}
		return toolOutput{Data: map[string]any{"headings": heads}}, nil
	}
	low := strings.ToLower(term)
	var matches []string
	for _, sec := range secs {
		if strings.Contains(strings.ToLower(sec.text), low) {
			matches = append(matches, sec.text)
		}
	}
	return toolOutput{Data: map[string]any{
		"term":     term,
		"sections": capText(strings.Join(matches, "\n"), MaxToolTextBytes/2),
		"schemas":  s.schemasMentioning(low),
	}}, nil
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

func runGDriveStatus(ctx context.Context, s *Server, args json.RawMessage, _ *TaskHandle) (toolOutput, error) {
	var a struct {
		GemRoot string `json:"gem_root"`
	}
	if err := decode(args, &a); err != nil {
		return toolOutput{}, err
	}
	gemRoot := strings.TrimSpace(a.GemRoot)
	if gemRoot == "" {
		gemRoot = strings.TrimSpace(s.opts.GemRoot)
	}
	if gemRoot == "" && strings.TrimSpace(s.opts.OutDir) != "" {
		// Infer <gemRoot> when OutDir is <gemRoot>/git/out.
		cleanOut := filepath.Clean(s.opts.OutDir)
		if filepath.Base(cleanOut) == "out" && filepath.Base(filepath.Dir(cleanOut)) == "git" {
			gemRoot = filepath.Dir(filepath.Dir(cleanOut))
		}
	}
	if gemRoot == "" {
		gemRoot = v3drive.DefaultGemRoot()
	}
	reposRoot := ""
	srcRepo := ""
	if hDir, err := s.reg.RepoDir("cine-harness2go"); err == nil && hDir != "" {
		srcRepo = hDir
		reposRoot = filepath.Dir(hDir)
	}
	rep, err := v3drive.InspectStatus(ctx, v3drive.DriveStatusOptions{
		GemRoot:        gemRoot,
		ReposRoot:      reposRoot,
		SourceRepoRoot: srcRepo,
	})
	if err != nil {
		return toolOutput{}, err
	}
	summary := fmt.Sprintf("gdrive %s: accessible=%t, assets_in_sync=%t (%d/%d), workspace=%.2fMB, scip=%.2fMB, pending_patches=%d",
		rep.GemRoot, rep.MountAccessible, rep.AllAssetsInSync, rep.InSyncCount, len(rep.Assets),
		float64(rep.WorkspaceArchive.SizeBytes)/1e6, float64(rep.SCIPArchive.SizeBytes)/1e6, len(rep.PendingPatches))
	return toolOutput{Summary: summary, Data: rep}, nil
}
