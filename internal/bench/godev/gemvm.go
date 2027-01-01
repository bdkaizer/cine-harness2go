package godev

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/core/store"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
	"github.com/bdkaizer/cine-harness2go/internal/fsx"
	"github.com/bdkaizer/cine-harness2go/internal/procx"
	"github.com/bdkaizer/cine-harness2go/internal/substrate/agy"
	"github.com/bdkaizer/cine-harness2go/internal/v3drive"
)

var (
	rxGemVMRepo = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	rxGemVMSHA  = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

	gemVMBranchPrefixes = []string{
		"feat-", "fix-", "spec-", "docs-", "chore-",
		"review-", "refactor-", "test-", "ci-",
	}
)

// WorkspaceManifest mirrors cine-tools's manifest.json inside cine-workspace.tar.gz.
type WorkspaceManifest struct {
	Version      int                     `json:"version"`
	GeneratedUTC string                  `json:"generated_utc"`
	Host         string                  `json:"host,omitempty"`
	ReposRoot    string                  `json:"repos_root,omitempty"`
	Repos        []WorkspaceManifestRepo `json:"repos"`
}

// WorkspaceManifestRepo describes one packed repository bundle inside manifest.json.
type WorkspaceManifestRepo struct {
	Name          string   `json:"name"`
	BundleFile    string   `json:"bundle_file"`
	HeadSHA       string   `json:"head_sha"`
	DefaultBranch string   `json:"default_branch"`
	Tags          []string `json:"tags,omitempty"`
	SHA256        string   `json:"sha256,omitempty"`
	SizeBytes     int64    `json:"size_bytes,omitempty"`
}

// VMResultLesson is an optional lesson reported back from a Gemini VM run.
// It unmarshals either a structured object (`{"cue","lesson","evidence"}`) or
// a plain JSON string (`"concise takeaway"`).
type VMResultLesson struct {
	Cue      string `json:"cue"`
	Lesson   string `json:"lesson"`
	Evidence string `json:"evidence"`
}

// UnmarshalJSON accepts either a JSON string or a structured lesson object.
func (l *VMResultLesson) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*l = VMResultLesson{}
		return nil
	}
	if strings.HasPrefix(trimmed, "\"") {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		*l = VMResultLesson{Lesson: strings.TrimSpace(s)}
		return nil
	}
	type lessonAlias VMResultLesson
	var obj lessonAlias
	if err := json.Unmarshal(data, &obj); err != nil {
		return err
	}
	*l = VMResultLesson(obj)
	return nil
}

// VMResultReport is the optional `<stem>.result.json` sidecar a Gemini VM run
// may upload alongside `<stem>.patch` and `<stem>.meta.json`.
type VMResultReport struct {
	DispatchID   string           `json:"dispatch_id,omitempty"`
	BriefID      string           `json:"brief_id,omitempty"`
	Host         string           `json:"host,omitempty"`
	CIPassed     bool             `json:"ci_passed"`
	TestPassed   int              `json:"test_passed,omitempty"`
	TestTotal    int              `json:"test_total,omitempty"`
	CoveragePct  float64          `json:"coverage_pct,omitempty"`
	DurationSec  float64          `json:"duration_sec,omitempty"`
	ASTBlocking  int              `json:"ast_blocking,omitempty"`
	ASTAdvisory  int              `json:"ast_advisory,omitempty"`
	VerdictClean *bool            `json:"verdict_clean,omitempty"`
	Notes        string           `json:"notes,omitempty"`
	Lessons      []VMResultLesson `json:"lessons,omitempty"`
}

// PackVMOptions configures `h2go gemvm pack`.
type PackVMOptions struct {
	DispatchID   string // optional override; auto-allocated as vm-YYYYMMDD-NNN
	Repo         string
	Domain       string
	Branch       string
	Workflow     string // "greenfield" | "standard" (empty auto-selects greenfield for feat/*)
	BaseSHA      string // optional override; resolved from workspace manifest or local repo
	PRTitle      string
	Prompt       string
	WorkspaceTar string
	ReposRoot    string
	InDir        string
	BaseHarness  string
	UseSpannerCG bool
	MaxLessons   int
	DryRun       bool
	Now          time.Time
}

// PackVMResult summarizes a packed Gemini VM dispatch.
type PackVMResult struct {
	Dispatch              store.VMDispatchRecord `json:"dispatch"`
	BriefPath             string                 `json:"brief_path"`
	BriefMarkdown         string                 `json:"brief_markdown"`
	ConnectCommand        string                 `json:"connect_command"`
	LessonsIncluded       int                    `json:"lessons_included"`
	StaleWorkspaceWarning string                 `json:"stale_workspace_warning,omitempty"`
}

// IngestVMOptions configures `h2go gemvm ingest`.
type IngestVMOptions struct {
	OutDir          string
	WorkspaceTar    string
	ReposRoot       string
	RepoFilter      string
	Verify          VerifySpec
	StaticAuditMode string
	LLMJudge        *LLMJudgeOptions
	GoProxyOff      bool
	SkipVerify      bool
	Reverify        bool
	KeepBrief       bool
	WarnWriter      io.Writer // optional writer for non-fatal filename/timestamp warnings
}

// IngestVMItem reports the outcome for one patch file found in `out/`.
type IngestVMItem struct {
	DispatchID   string         `json:"dispatch_id"`
	Repo         string         `json:"repo"`
	Branch       string         `json:"branch"`
	BaseSHA      string         `json:"base_sha"`
	PatchPath    string         `json:"patch_path"`
	PatchSHA256  string         `json:"patch_sha256"`
	Status       string         `json:"status"`
	Skipped      bool           `json:"skipped,omitempty"`
	StaleBase    bool           `json:"stale_base,omitempty"`
	BriefRemoved bool           `json:"brief_removed,omitempty"`
	VerifyScore  map[string]any `json:"verify_score,omitempty"`
	Error        string         `json:"error,omitempty"`
}

// IntegrateVMOptions configures `h2go gemvm integrate`.
type IntegrateVMOptions struct {
	DispatchID string
	OutDir     string
	ReposRoot  string
	GemApply   GemApplyOptions
	Force      bool
	KeepBrief  bool
}

// LandVMOptions configures the single-step `h2go gemvm land` workflow:
// ingest + verify all pending VM patches into SQLite, run `gem-apply --merge --pack`
// once across the batch, mark all landed dispatches integrated, and clean up
// ingested `.result.json` sidecars.
type LandVMOptions struct {
	Ingest             IngestVMOptions
	GemApply           GemApplyOptions
	Force              bool
	KeepResultSidecars bool
	EventsLogPath      string // optional override for ~/cine/.log/events.log
}

// LandVMResult summarizes one `h2go gemvm land` run.
type LandVMResult struct {
	Items          []IngestVMItem `json:"items"`
	Warnings       []string       `json:"warnings,omitempty"`
	LandedCount    int            `json:"landed_count"`
	ResultsCleaned int            `json:"results_cleaned"`
	GemApplyOutput string         `json:"gem_apply_output,omitempty"`
}

// ReadWorkspaceManifest reads and parses `manifest.json` from a `gem-pack` tar.gz archive.
func ReadWorkspaceManifest(tarPath string) (WorkspaceManifest, string, error) {
	f, err := os.Open(tarPath)
	if err != nil {
		return WorkspaceManifest{}, "", fmt.Errorf("gemvm: open workspace tar %s: %w", tarPath, err)
	}
	defer func() { _ = f.Close() }()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return WorkspaceManifest{}, "", fmt.Errorf("gemvm: gzip reader %s: %w", tarPath, err)
	}
	defer func() { _ = gz.Close() }()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return WorkspaceManifest{}, "", fmt.Errorf("gemvm: read tar %s: %w", tarPath, err)
		}
		if filepath.Base(hdr.Name) == "manifest.json" {
			raw, rErr := io.ReadAll(io.LimitReader(tr, 2<<20))
			if rErr != nil {
				return WorkspaceManifest{}, "", rErr
			}
			var m WorkspaceManifest
			if err := json.Unmarshal(raw, &m); err != nil {
				return WorkspaceManifest{}, "", fmt.Errorf("gemvm: parse manifest.json: %w", err)
			}
			return m, store.SHA256Hex(raw), nil
		}
	}
	return WorkspaceManifest{}, "", fmt.Errorf("gemvm: manifest.json not found in %s", tarPath)
}

// PackVMDispatch creates a single flat `vm-<id>.md` brief in `opts.InDir`
// compatible with `h2go-connect` (`connect` / `connect <repo>`) and records
// the dispatch in SQLite.
func PackVMDispatch(ctx context.Context, st *store.Store, opts PackVMOptions) (PackVMResult, error) {
	repo := strings.TrimSpace(opts.Repo)
	if !rxGemVMRepo.MatchString(repo) {
		return PackVMResult{}, fmt.Errorf("gemvm pack: invalid repo name %q", opts.Repo)
	}
	prompt := strings.TrimSpace(opts.Prompt)
	if prompt == "" {
		return PackVMResult{}, errors.New("gemvm pack: prompt is required")
	}
	domain := strings.TrimSpace(opts.Domain)
	if domain == "" {
		domain = "general"
	}
	branch := strings.TrimSpace(opts.Branch)
	if branch == "" {
		branch = "feat/" + repo + "-vm-task"
	}
	now := opts.Now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}

	baseSHA := strings.ToLower(strings.TrimSpace(opts.BaseSHA))
	manifestSHA := ""
	staleWarn := ""
	prof := v3drive.ProfileForRepo(repo)
	wsTar := strings.TrimSpace(opts.WorkspaceTar)
	if wsTar != "" && prof.Name != "cine" && filepath.Base(wsTar) == "cine-workspace.tar.gz" {
		alt := filepath.Join(filepath.Dir(wsTar), prof.ArchiveFilename)
		if st, sErr := os.Stat(alt); sErr == nil && !st.IsDir() {
			wsTar = alt
		}
	}
	if wsTar != "" {
		if m, mSHA, err := ReadWorkspaceManifest(wsTar); err == nil {
			manifestSHA = mSHA
			for _, r := range m.Repos {
				if r.Name == repo {
					if baseSHA == "" {
						baseSHA = strings.ToLower(strings.TrimSpace(r.HeadSHA))
					}
					break
				}
			}
		}
	}
	verifyCmd := "REQUIRE_LINT=1 GOWORK=off BASH_ENV= bash scripts/ci.sh"
	if opts.ReposRoot != "" {
		localRepo := filepath.Join(opts.ReposRoot, repo)
		if ciSpec, ok := v3drive.ResolveRepoCI(localRepo); ok && ciSpec.DisplayCmd != "" {
			verifyCmd = ciSpec.DisplayCmd
		}
		if localHead := gitHeadSHA(ctx, localRepo); localHead != "" {
			if baseSHA == "" {
				baseSHA = localHead
			} else if !strings.HasPrefix(localHead, baseSHA) && !strings.HasPrefix(baseSHA, localHead) {
				packHint := "h2go pack-workspace"
				if prof.Name != "cine" {
					packHint = "h2go pack-workspace --profile " + prof.Name
				}
				staleWarn = fmt.Sprintf("local %s HEAD (%s) differs from %s (%s); consider running `%s` first",
					repo, shortSHA(localHead), prof.ArchiveFilename, shortSHA(baseSHA), packHint)
			}
		}
	}
	if baseSHA == "" {
		return PackVMResult{}, fmt.Errorf("gemvm pack: could not resolve base_sha for %q from workspace tar or local repo", repo)
	}

	maxLessons := opts.MaxLessons
	if maxLessons <= 0 {
		maxLessons = 5
	}
	var lessons []store.LessonRecord
	if st != nil {
		lessons, _ = st.SearchLessons(ctx, store.LessonSearchOptions{
			Domain:     domain,
			Query:      prompt,
			OnlyHelped: true,
			Limit:      maxLessons,
		})
		if len(lessons) < maxLessons {
			fallback, _ := st.SearchLessons(ctx, store.LessonSearchOptions{
				Domain:     domain,
				OnlyHelped: true,
				Limit:      maxLessons,
			})
			seen := make(map[string]bool, len(lessons))
			for _, l := range lessons {
				seen[l.LessonID] = true
			}
			for _, l := range fallback {
				if !seen[l.LessonID] && len(lessons) < maxLessons {
					lessons = append(lessons, l)
					seen[l.LessonID] = true
				}
			}
		}
	}

	harnessFP := ""
	guardrailsExcerpt := ""
	if bh := strings.TrimSpace(opts.BaseHarness); bh != "" {
		if t, _, tErr := tree.ReadTree(tree.AgySurface(), bh); tErr == nil {
			harnessFP = hashTree(t)
			if g, ok := t["guardrails.md"]; ok {
				guardrailsExcerpt = clipText(strings.TrimSpace(g), 2200)
			}
		}
	}

	workflow := strings.ToLower(strings.TrimSpace(opts.Workflow))
	if workflow == "" {
		if strings.HasPrefix(strings.ToLower(branch), "feat/") {
			workflow = "greenfield"
		} else {
			workflow = "standard"
		}
	}

	lessonsSummary := make([]map[string]string, 0, len(lessons))
	for _, l := range lessons {
		lessonsSummary = append(lessonsSummary, map[string]string{
			"lesson_id": l.LessonID,
			"domain":    l.Domain,
			"lesson":    l.Lesson,
		})
	}
	lessonsJSONBytes, _ := json.Marshal(lessonsSummary)

	rec := store.VMDispatchRecord{
		DispatchID:           strings.TrimSpace(opts.DispatchID),
		Repo:                 repo,
		Domain:               domain,
		Branch:               branch,
		BaseSHA:              baseSHA,
		WorkspaceManifestSHA: manifestSHA,
		PRTitle:              strings.TrimSpace(opts.PRTitle),
		UseSpannerCG:         opts.UseSpannerCG,
		HarnessFP:            harnessFP,
		PromptSHA256:         store.SHA256Hex([]byte(prompt)),
		PromptText:           prompt,
		LessonsJSON:          string(lessonsJSONBytes),
		Status:               "packed",
		CreatedAt:            now.Format(time.RFC3339),
		UpdatedAt:            now.Format(time.RFC3339),
	}

	allocatedAtomically := false
	dispatchID := rec.DispatchID
	if dispatchID == "" {
		if st != nil && !opts.DryRun {
			if strings.TrimSpace(opts.InDir) == "" {
				return PackVMResult{}, errors.New("gemvm pack: in_dir is required unless --dry-run is set")
			}
			var allocErr error
			rec, allocErr = st.AllocateAndInsertDispatch(ctx, now, rec)
			if allocErr != nil {
				return PackVMResult{}, fmt.Errorf("gemvm pack: allocate dispatch: %w", allocErr)
			}
			dispatchID = rec.DispatchID
			allocatedAtomically = true
		} else if st != nil {
			var err error
			dispatchID, err = st.NextDispatchID(ctx, now)
			if err != nil {
				return PackVMResult{}, err
			}
			rec.DispatchID = dispatchID
		} else {
			dispatchID = "vm-" + now.Format("20060102") + "-001"
			rec.DispatchID = dispatchID
		}
	}

	prTitle := rec.PRTitle
	if prTitle == "" {
		prTitle = fmt.Sprintf("%s: %s", branch, dispatchID)
		rec.PRTitle = prTitle
	}

	briefPath := ""
	if strings.TrimSpace(opts.InDir) != "" {
		briefPath = filepath.Join(opts.InDir, dispatchID+".md")
		rec.InBriefPath = briefPath
	}
	briefMD := renderVMBriefMarkdown(dispatchID, repo, domain, branch, baseSHA, prTitle, workflow, verifyCmd, opts.UseSpannerCG, prompt, lessons, guardrailsExcerpt)

	if !opts.DryRun {
		if briefPath == "" {
			return PackVMResult{}, errors.New("gemvm pack: in_dir is required unless --dry-run is set")
		}
		if err := os.MkdirAll(opts.InDir, 0o755); err != nil {
			return PackVMResult{}, fmt.Errorf("gemvm pack: mkdir %s: %w", opts.InDir, err)
		}
		if err := fsx.AtomicWrite(briefPath, []byte(briefMD), 0o644); err != nil {
			return PackVMResult{}, fmt.Errorf("gemvm pack: write brief %s: %w", briefPath, err)
		}
		if st != nil {
			if err := st.UpsertDispatch(ctx, rec); err != nil {
				return PackVMResult{}, fmt.Errorf("gemvm pack: persist dispatch: %w", err)
			}
		}
		_ = allocatedAtomically
	}

	connectCmd := fmt.Sprintf("connect brief %s", dispatchID)

	return PackVMResult{
		Dispatch:              rec,
		BriefPath:             briefPath,
		BriefMarkdown:         briefMD,
		ConnectCommand:        connectCmd,
		LessonsIncluded:       len(lessons),
		StaleWorkspaceWarning: staleWarn,
	}, nil
}

func renderVMBriefMarkdown(dispatchID, repo, domain, branch, baseSHA, prTitle, workflow, verifyCmd string, useSpannerCG bool, prompt string, lessons []store.LessonRecord, guardrails string) string {
	slug := formatGemBranchSlug(branch)
	short := shortSHA(baseSHA)
	if strings.TrimSpace(verifyCmd) == "" {
		verifyCmd = "REQUIRE_LINT=1 GOWORK=off BASH_ENV= bash scripts/ci.sh"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "---\n")
	fmt.Fprintf(&b, "dispatch_id: %s\n", dispatchID)
	fmt.Fprintf(&b, "repo: %s\n", repo)
	fmt.Fprintf(&b, "domain: %s\n", domain)
	fmt.Fprintf(&b, "branch: %s\n", branch)
	fmt.Fprintf(&b, "base_sha: %s\n", baseSHA)
	fmt.Fprintf(&b, "pr_title: %q\n", prTitle)
	fmt.Fprintf(&b, "workflow: %s\n", workflow)
	fmt.Fprintf(&b, "spannercg: %v\n", useSpannerCG)
	fmt.Fprintf(&b, "verify_cmd: %q\n", verifyCmd)
	fmt.Fprintf(&b, "---\n\n")

	fmt.Fprintf(&b, "# Gemini VM Run Brief: `%s`\n\n", dispatchID)
	fmt.Fprintf(&b, "- **Repository:** `%s` (pinned base SHA `%s`)\n", repo, short)
	fmt.Fprintf(&b, "- **Target branch:** `%s`\n", branch)
	fmt.Fprintf(&b, "- **Domain:** `%s` | **Workflow:** `%s`\n", domain, workflow)
	if useSpannerCG {
		fmt.Fprintf(&b, "- **Code graph, Go MCP & `h2go-mcp` tools (`/tmp/h2go/bin`):** Use `connect` (`spannercg-omni-boot-gemvm.sh` → `/tmp/h2go/bin/cg-explore /tmp/cine-graph-all \"<query>\"` for cross-repo blast radius, `/tmp/h2go/bin/gopls-mcp <api|diag|refs|context|search|rename> ...` for live Go compiler diagnostics & package APIs, and `/tmp/h2go/bin/h2go-mcp <vocab|impact|plan|backlog|audit|ci|export> ...` for `cine-mcp` worker tools and CI-receipt-verified patch export) before broad file reads.\n")
	}
	fmt.Fprintf(&b, "\n## Task Specification\n\n%s\n", prompt)

	if workflow == "greenfield" {
		b.WriteString("\n## Required 4-Phase Greenfield Execution Workflow\n\n")
		b.WriteString("Follow these 4 explicit phases before exporting your patch:\n\n")
		b.WriteString("1. **Requirements & Design:** Before coding, write down a numbered `REQ-1..N` checklist covering every exported API signature, error sentinel, concurrency/shutdown invariant (lock order, channel close via `sync.Once`, asymmetric debounce/recovery, dual-source `UpdatedAt` freshness), security/bounds invariant (upper+lower bounds on `int -> int32/uint*` options, C0+DEL+C1 `U+0080..U+009F` sanitization), deep-clone mutation isolation, and cross-package seams (checked via SpannerCG / `go doc`).\n")
		b.WriteString("2. **Build:** Implement cleanly against `REQ-1..N`; chain functional option callbacks (`WithOn*`) in registration order rather than overwriting.\n")
		b.WriteString("3. **Test:** Write table-driven, negative, 64-bit boundary, mutation-isolation, and `-race` tests explicitly mapped to `REQ-1..N`, asserting exact computed outputs and error sentinels.\n")
		b.WriteString("4. **Eval w.r.t. Requirements:** Before committing, verify a traceability matrix (`REQ-i -> file:line -> Test*`), check for static anti-patterns (`AP-01` TOCTOU `select/default/close`, `AP-02` ASCII-only control checks, `AP-03` unchecked narrowing, `AP-04` shallow clones, `AP-05` callback overwrites), and pass `GOWORK=off BASH_ENV= bash scripts/ci.sh`.\n")
	}

	if len(lessons) > 0 {
		fmt.Fprintf(&b, "\n## Curated Domain Lessons (from SQLite Experience Library)\n\n")
		for i, l := range lessons {
			fmt.Fprintf(&b, "%d. **[%s | %s]** %s\n", i+1, l.Domain, l.ConfidenceLevel, strings.TrimSpace(l.Lesson))
			if strings.TrimSpace(l.Cue) != "" {
				fmt.Fprintf(&b, "   - *When:* %s\n", clipText(strings.TrimSpace(l.Cue), 240))
			}
		}
	}

	if guardrails != "" {
		fmt.Fprintf(&b, "\n## Harness Guardrails\n\n%s\n", guardrails)
	}

	fmt.Fprintf(&b, "\n## Verification & Outbound Export Contract (Workflow v3)\n\n")
	fmt.Fprintf(&b, "1. Start via `h2go-vm next --in-dir downloads` (or single-brief `h2go-vm start --brief downloads/%s.md`), which clones `/tmp/cine-bundles/%s.bundle` into `/tmp/work/%s` at exact base `%s` on branch `%s`.\n", dispatchID, repo, dispatchID, short, branch)
	fmt.Fprintf(&b, "2. Implement, write thorough tests, and use pure-Go `h2go-vm` tools (`vocab`, `impact`, `plan`, `backlog`, `audit`) as needed (never run destructive `git reset --hard`, `git clean -fd`, or `git branch -D`).\n")
	fmt.Fprintf(&b, "3. Run single-command export (cleans `.convergence-queue.json*`, formats touched Go files, runs `AP-01..05` AST + taint audit, commits, runs `REQUIRE_LINT=1 GOWORK=off BASH_ENV= bash scripts/ci.sh` + 5-min heartbeats + `ci_receipt`, and writes `.patch` + `.meta.json` + `.result.json` + `.audit.log` into `/tmp/gem-out/%s/`):\n", dispatchID)
	fmt.Fprintf(&b, "   ```bash\n   /tmp/h2go/bin/h2go-vm export /tmp/work/%s --next --in-dir downloads --notes \"<concise summary>\"\n   ```\n", dispatchID)
	fmt.Fprintf(&b, "   *(Pass `--only %s` in multi-tab simultaneous mode, and repeatable `--lesson \"cue|lesson|evidence\"` flags if any reusable lesson emerged.)*\n", dispatchID)
	fmt.Fprintf(&b, "4. When `QUEUE_COMPLETE` prints, upload all listed files to `gdrive/gem/git/out/` in one batch with `mime_type: \"application/octet-stream\"` (leave `gdrive/gem/git/in/%s.md` untouched) and end with `ALL DONE — on Gram run h2go land`.\n", dispatchID)
	_ = slug
	return b.String()
}

// IngestVMOutputs scans opts.OutDir for returning `.patch` (+ `.meta.json` + `.result.json`),
// runs authoritative local `VerifyPatch`, updates SQLite (`vm_dispatches`, `runs`, `task_results`,
// `lessons`), and removes verified `in/vm-<id>.md` briefs unless opts.KeepBrief is true.
func IngestVMOutputs(ctx context.Context, st *store.Store, opts IngestVMOptions) ([]IngestVMItem, error) {
	if st == nil {
		return nil, errors.New("gemvm ingest: store is required")
	}
	outDir := strings.TrimSpace(opts.OutDir)
	if outDir == "" {
		return nil, errors.New("gemvm ingest: out_dir is required")
	}
	entries, err := os.ReadDir(outDir)
	if err != nil {
		return nil, fmt.Errorf("gemvm ingest: read %s: %w", outDir, err)
	}

	type parsedPatch struct {
		path    string
		stem    string
		repo    string
		ts      time.Time
		baseSHA string
		slug    string
	}
	warnf := func(format string, args ...any) {
		if opts.WarnWriter != nil {
			_, _ = fmt.Fprintf(opts.WarnWriter, format+"\n", args...)
		}
	}

	var patches []parsedPatch
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if !strings.HasSuffix(name, ".patch") {
			continue
		}
		stem := strings.TrimSuffix(name, ".patch")
		parts := strings.Split(stem, "__")
		if len(parts) < 4 {
			warnf("warning: skipping malformed patch filename %q (expected <repo>__<YYYYMMDD-HHMMSSZ>__<sha>__<slug>.patch)", name)
			continue
		}
		repo, tsStr, baseSHA, slug := parts[0], parts[1], strings.ToLower(parts[2]), strings.Join(parts[3:], "__")
		if !rxGemVMRepo.MatchString(repo) || !rxGemVMSHA.MatchString(baseSHA) {
			warnf("warning: skipping malformed patch filename %q (invalid repo %q or base SHA %q)", name, repo, baseSHA)
			continue
		}
		if opts.RepoFilter != "" && repo != opts.RepoFilter {
			continue
		}
		ts, nonCanonical, tErr := parseGemTimestamp(tsStr)
		if tErr != nil {
			warnf("warning: skipping malformed patch filename %q (%v)", name, tErr)
			continue
		}
		if nonCanonical {
			warnf("warning: patch %q uses non-canonical ISO-8601 timestamp %q (expected YYYYMMDD-HHMMSSZ)", name, tsStr)
		}
		patches = append(patches, parsedPatch{
			path:    filepath.Join(outDir, name),
			stem:    stem,
			repo:    repo,
			ts:      ts.UTC(),
			baseSHA: baseSHA,
			slug:    slug,
		})
	}
	slices.SortFunc(patches, func(a, b parsedPatch) int {
		if a.repo != b.repo {
			return strings.Compare(a.repo, b.repo)
		}
		if a.ts.Before(b.ts) {
			return -1
		}
		if a.ts.After(b.ts) {
			return 1
		}
		return strings.Compare(a.path, b.path)
	})

	verifySpec := opts.Verify
	if verifySpec.Race == nil && verifySpec.CollectCoverage == nil && !verifySpec.RunVet && !verifySpec.RunLint && !verifySpec.RunCIScript {
		tTrue := true
		verifySpec = VerifySpec{
			Race:            &tTrue,
			RunVet:          true,
			RunCIScript:     true,
			CollectCoverage: &tTrue,
		}
	}
	raceEnabled := verifySpec.Race == nil || *verifySpec.Race
	collectCov := verifySpec.CollectCoverage == nil || *verifySpec.CollectCoverage
	testPkgs := verifySpec.GoTestPackages
	if len(testPkgs) == 0 {
		testPkgs = []string{"./..."}
	}
	verifyTimeout := verifySpec.TimeoutSec
	if verifyTimeout <= 0 {
		verifyTimeout = 300
	}

	items := make([]IngestVMItem, 0, len(patches))
	for _, pp := range patches {
		patchBytes, rErr := os.ReadFile(pp.path)
		if rErr != nil {
			continue
		}
		patchSHA := store.SHA256Hex(patchBytes)

		// Deduplicate already-ingested identical patch unless --reverify.
		if !opts.Reverify {
			if existing, fErr := st.FindDispatchByPatchSHA(ctx, patchSHA); fErr == nil &&
				(existing.Status == "verified" || existing.Status == "integrated") {
				items = append(items, IngestVMItem{
					DispatchID:  existing.DispatchID,
					Repo:        existing.Repo,
					Branch:      existing.Branch,
					BaseSHA:     existing.BaseSHA,
					PatchPath:   pp.path,
					PatchSHA256: patchSHA,
					Status:      existing.Status,
					Skipped:     true,
				})
				continue
			}
		}

		// Load optional .meta.json and .result.json sidecars.
		metaPath := filepath.Join(outDir, pp.stem+".meta.json")
		resultPath := filepath.Join(outDir, pp.stem+".result.json")
		var metaRaw string
		var meta struct {
			DispatchID string `json:"dispatch_id"`
			BriefID    string `json:"brief_id"`
			Repo       string `json:"repo"`
			Branch     string `json:"branch"`
			BaseSHA    string `json:"base_sha"`
			PRTitle    string `json:"pr_title"`
			CIPassed   bool   `json:"ci_passed"`
		}
		if mb, mErr := os.ReadFile(metaPath); mErr == nil {
			metaRaw = string(mb)
			_ = json.Unmarshal(mb, &meta)
		}
		var vmResRaw string
		var vmRes VMResultReport
		if rb, rErr := os.ReadFile(resultPath); rErr == nil {
			vmResRaw = string(rb)
			_ = json.Unmarshal(rb, &vmRes)
		}

		branch := normalizeBranchFromSlug(pp.slug)
		if strings.TrimSpace(meta.Branch) != "" {
			branch = strings.TrimSpace(meta.Branch)
		}
		baseSHA := pp.baseSHA
		if strings.TrimSpace(meta.BaseSHA) != "" && rxGemVMSHA.MatchString(strings.ToLower(strings.TrimSpace(meta.BaseSHA))) {
			baseSHA = strings.ToLower(strings.TrimSpace(meta.BaseSHA))
		}

		// Resolve or synthesize VMDispatchRecord.
		dispatchID := strings.TrimSpace(meta.DispatchID)
		if dispatchID == "" {
			dispatchID = strings.TrimSpace(meta.BriefID)
		}
		if dispatchID == "" {
			dispatchID = strings.TrimSpace(vmRes.DispatchID)
		}
		if dispatchID == "" {
			dispatchID = strings.TrimSpace(vmRes.BriefID)
		}
		var rec store.VMDispatchRecord
		found := false
		if dispatchID != "" {
			if existing, gErr := st.GetDispatch(ctx, dispatchID); gErr == nil {
				rec = existing
				found = true
			}
		}
		if !found {
			if existing, aErr := st.FindActiveDispatchByRepoBranch(ctx, pp.repo, branch); aErr == nil {
				rec = existing
				found = true
			}
		}
		if !found {
			if dispatchID == "" {
				dispatchID = "vm-adhoc-" + patchSHA[:12]
			}
			rec = store.VMDispatchRecord{
				DispatchID: dispatchID,
				Repo:       pp.repo,
				Domain:     "general",
				Branch:     branch,
				BaseSHA:    baseSHA,
				PRTitle:    strings.TrimSpace(meta.PRTitle),
				CreatedAt:  pp.ts.Format(time.RFC3339),
			}
		}
		if rec.PRTitle == "" && strings.TrimSpace(meta.PRTitle) != "" {
			rec.PRTitle = strings.TrimSpace(meta.PRTitle)
		}

		// Detect stale base against local repo HEAD.
		staleBase := false
		if opts.ReposRoot != "" {
			if localHead := gitHeadSHA(ctx, filepath.Join(opts.ReposRoot, pp.repo)); localHead != "" {
				if !strings.HasPrefix(localHead, baseSHA) && !strings.HasPrefix(baseSHA, localHead) {
					staleBase = true
				}
			}
		}

		runID := "gemvm-" + rec.DispatchID
		rec.IngestedPatchPath = pp.path
		rec.IngestedPatchSHA256 = patchSHA
		rec.IngestedMetaJSON = metaRaw
		rec.VMResultJSON = vmResRaw
		rec.RunID = runID
		rec.StaleBase = staleBase
		rec.Error = ""

		var scoreMap map[string]any
		verifyOK := false
		if opts.SkipVerify {
			rec.Status = "ingested"
		} else {
			bundlePath, bundleRef, cleanup, bErr := resolveBundleForVMVerify(ctx, pp.repo, baseSHA, opts.ReposRoot, opts.WorkspaceTar)
			if bErr != nil {
				rec.Status = "failed"
				rec.Error = bErr.Error()
			} else {
				effStaticMode := strings.ToLower(strings.TrimSpace(opts.StaticAuditMode))
				if effStaticMode == "" {
					effStaticMode = strings.ToLower(strings.TrimSpace(verifySpec.StaticAuditMode))
				}
				if effStaticMode == "" {
					effStaticMode = StaticAuditModeAdvisory
				}
				effVerify := verifySpec
				if strings.TrimSpace(effVerify.TestPatch) == "" && len(effVerify.TestFiles) == 0 {
					// Full-repo VM verification runs `go test ./...` across clean bundle
					// checkouts where env-gated or gitignored-fixture tests legitimately
					// call t.Skip(); allow skips when no hidden benchmark test suite is overlaid.
					effVerify.AllowSkippedTests = true
				}
				rtTask := ResolvedTask{
					TaskSpec: TaskSpec{
						ID:        rec.DispatchID,
						Domain:    rec.Domain,
						BundleRef: bundleRef,
						Prompt:    rec.PromptText,
						Verify:    effVerify,
					},
					AbsBundle:       bundlePath,
					ReposRoot:       opts.ReposRoot,
					ResolvedText:    rec.PromptText,
					RaceEnabled:     raceEnabled,
					CollectCoverage: collectCov,
					StaticAudit:     verifySpec.StaticAudit == nil || *verifySpec.StaticAudit,
					StaticAuditMode: effStaticMode,
					TestPackages:    testPkgs,
					VerifyTimeout:   verifyTimeout,
				}
				var vErr error
				scoreMap, vErr = VerifyPatch(ctx, rtTask, patchBytes, opts.GoProxyOff)
				if vErr == nil && opts.LLMJudge != nil && opts.LLMJudge.Channel != nil && isVerifyScorePassing(scoreMap) {
					var staticRep *StaticAuditReport
					if sr, ok := scoreMap["static_audit"].(StaticAuditReport); ok {
						staticRep = &sr
					}
					jOpts := *opts.LLMJudge
					jOpts.GoProxyOff = opts.GoProxyOff
					rep, jErr := JudgePatchWithLLM(ctx, rtTask, patchBytes, staticRep, jOpts)
					if jErr != nil && rep.Error == "" {
						rep.Error = jErr.Error()
						rep.Verdict = "error"
					}
					AttachLLMJudgeToScore(scoreMap, rep, jOpts.Gate)
				}
				cleanup()
				if vErr != nil {
					rec.Status = "failed"
					rec.Error = vErr.Error()
				} else {
					if sb, mErr := json.Marshal(scoreMap); mErr == nil {
						rec.VerifyScoreJSON = string(sb)
					}
					effLLMGate := LLMJudgeGateFailFirstBlocking
					if opts.LLMJudge != nil && strings.TrimSpace(opts.LLMJudge.Gate) != "" {
						effLLMGate = opts.LLMJudge.Gate
					}
					verifyOK = IsVerifyGatePassing(scoreMap, effStaticMode, effLLMGate)
					if verifyOK {
						rec.Status = "verified"
					} else {
						rec.Status = "failed"
						if em, ok := scoreMap["error"].(string); ok && em != "" {
							rec.Error = em
						} else if v, ok := scoreMap["llm_judge_verdict"].(string); ok && strings.EqualFold(strings.TrimSpace(v), "error") {
							if lj, ok := scoreMap["llm_judge"].(LLMJudgeReport); ok && strings.TrimSpace(lj.Error) != "" {
								rec.Error = "layer 3 llm judge error: " + strings.TrimSpace(lj.Error)
							} else {
								rec.Error = "layer 3 llm judge returned error verdict"
							}
						} else if ff, ok := intFromScoreAny(scoreMap["fail_first_repros"]); ok && ff > 0 {
							rec.Error = fmt.Sprintf("layer 3 fail-first judge reproduced %d defect(s)", ff)
						} else if lb, ok := intFromScoreAny(scoreMap["llm_blocking"]); ok && lb > 0 && effLLMGate == LLMJudgeGateAllBlocking {
							rec.Error = fmt.Sprintf("layer 3 rubric reported %d blocking finding(s)", lb)
						} else if sb, ok := intFromScoreAny(scoreMap["static_blocking"]); ok && sb > 0 && effStaticMode == StaticAuditModeBlocking {
							rec.Error = fmt.Sprintf("layer 2 static audit reported %d blocking finding(s)", sb)
						}
					}
				}
			}
		}

		rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		if err := st.UpsertDispatch(ctx, rec); err != nil {
			return items, err
		}
		_, _ = st.MarkSupersededDispatches(ctx, rec.Repo, rec.Branch, rec.DispatchID)

		// Record unified RunRecord + TaskResultRecord so eval/web see VM runs natively.
		persistVMRunToStore(ctx, st, rec, patchBytes, scoreMap, vmRes, verifyOK)

		// Ingest any lessons reported by the VM into lessons + FTS5.
		for _, l := range vmRes.Lessons {
			if strings.TrimSpace(l.Lesson) == "" {
				continue
			}
			verdict := "confounded"
			if verifyOK {
				verdict = "helped"
			}
			_ = st.UpsertLesson(ctx, store.LessonRecord{
				Suite:           "gemvm",
				Mode:            "gemvm",
				Domain:          rec.Domain,
				SourceRun:       runID,
				SourceTask:      rec.DispatchID,
				TaskSlug:        rec.DispatchID,
				Verdict:         verdict,
				Confidence:      "medium",
				ConfidenceLevel: "medium",
				Cue:             l.Cue,
				Lesson:          l.Lesson,
				Evidence:        l.Evidence,
			})
		}

		// Clean up in/vm-<id>.md once verified (full brief remains in SQLite).
		briefRemoved := false
		if verifyOK && !opts.KeepBrief && strings.TrimSpace(rec.InBriefPath) != "" {
			if rmErr := os.Remove(rec.InBriefPath); rmErr == nil {
				briefRemoved = true
			}
		}

		items = append(items, IngestVMItem{
			DispatchID:   rec.DispatchID,
			Repo:         rec.Repo,
			Branch:       rec.Branch,
			BaseSHA:      baseSHA,
			PatchPath:    pp.path,
			PatchSHA256:  patchSHA,
			Status:       rec.Status,
			StaleBase:    staleBase,
			BriefRemoved: briefRemoved,
			VerifyScore:  scoreMap,
			Error:        rec.Error,
		})
	}
	return items, nil
}

// IntegrateVMDispatch hands a verified Gemini VM dispatch off to `gem-apply`
// and updates its SQLite lifecycle to `integrated`.
func IntegrateVMDispatch(ctx context.Context, st *store.Store, opts IntegrateVMOptions) (string, store.VMDispatchRecord, error) {
	if st == nil {
		return "", store.VMDispatchRecord{}, errors.New("gemvm integrate: store is required")
	}
	rec, err := st.GetDispatch(ctx, strings.TrimSpace(opts.DispatchID))
	if err != nil {
		return "", store.VMDispatchRecord{}, fmt.Errorf("gemvm integrate: dispatch %q: %w", opts.DispatchID, err)
	}
	if rec.Status != "verified" && !opts.Force {
		return "", rec, fmt.Errorf("gemvm integrate: dispatch %s has status %q (must be verified; pass --force to override)", rec.DispatchID, rec.Status)
	}
	if rec.IngestedPatchPath == "" {
		return "", rec, fmt.Errorf("gemvm integrate: dispatch %s has no ingested patch path", rec.DispatchID)
	}
	if _, stErr := os.Stat(rec.IngestedPatchPath); stErr != nil {
		return "", rec, fmt.Errorf("gemvm integrate: patch %s missing: %w", rec.IngestedPatchPath, stErr)
	}

	gaOpts := opts.GemApply
	if gaOpts.OutDir == "" {
		gaOpts.OutDir = opts.OutDir
		if gaOpts.OutDir == "" {
			gaOpts.OutDir = filepath.Dir(rec.IngestedPatchPath)
		}
	}
	if gaOpts.ReposRoot == "" {
		gaOpts.ReposRoot = opts.ReposRoot
	}
	if gaOpts.RepoName == "" {
		gaOpts.RepoName = rec.Repo
	}

	out, runErr := RunGemApply(ctx, gaOpts)
	if runErr != nil {
		return out, rec, runErr
	}
	if !gaOpts.DryRun {
		rec.Status = "integrated"
		rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		if err := st.UpsertDispatch(ctx, rec); err != nil {
			return out, rec, err
		}
		if !opts.KeepBrief && strings.TrimSpace(rec.InBriefPath) != "" {
			_ = os.Remove(rec.InBriefPath)
		}
		if !gaOpts.KeepPatch && !gaOpts.NoPush && strings.HasSuffix(rec.IngestedPatchPath, ".patch") {
			resSidecar := strings.TrimSuffix(rec.IngestedPatchPath, ".patch") + ".result.json"
			_ = os.Remove(resSidecar)
		}
	}
	return out, rec, nil
}

// LandVMOutputs executes the full one-step post-VM landing flow:
//  1. Ingest and verify all pending `.patch` packages in `opts.Ingest.OutDir`
//     (persisting runs, scores, and lessons into SQLite and cleaning `in/vm-*.md`).
//  2. Abort before `gem-apply` if any ingested patch failed verification (unless Force).
//  3. Run `gem-apply` once across the batch (default `--merge --pack` -> apply, PR merge,
//     `gem-pack` + SCIP, and `cine-graph-sync`).
//  4. Mark landed dispatches as `integrated` in SQLite and remove their `.result.json` sidecars.
func LandVMOutputs(ctx context.Context, st *store.Store, opts LandVMOptions) (LandVMResult, error) {
	if st == nil {
		return LandVMResult{}, errors.New("gemvm land: store is required")
	}
	var warnBuf strings.Builder
	ingestOpts := opts.Ingest
	if ingestOpts.WarnWriter != nil {
		ingestOpts.WarnWriter = io.MultiWriter(ingestOpts.WarnWriter, &warnBuf)
	} else {
		ingestOpts.WarnWriter = &warnBuf
	}
	items, err := IngestVMOutputs(ctx, st, ingestOpts)
	res := LandVMResult{Items: items}
	for _, line := range strings.Split(strings.TrimSpace(warnBuf.String()), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			res.Warnings = append(res.Warnings, line)
		}
	}
	if err != nil {
		return res, err
	}
	if len(items) == 0 {
		return res, nil
	}

	failedCount := 0
	for _, it := range items {
		if it.Status == "failed" {
			failedCount++
		}
	}
	if failedCount > 0 && !opts.Force {
		return res, fmt.Errorf("gemvm land: %d patch(es) failed verification; aborting gem-apply (pass --force to override)", failedCount)
	}

	gaOpts := opts.GemApply
	if strings.TrimSpace(gaOpts.OutDir) == "" {
		gaOpts.OutDir = opts.Ingest.OutDir
	}
	if strings.TrimSpace(gaOpts.ReposRoot) == "" {
		gaOpts.ReposRoot = opts.Ingest.ReposRoot
	}
	if strings.TrimSpace(gaOpts.RepoName) == "" {
		gaOpts.RepoName = opts.Ingest.RepoFilter
	}

	gaOut, runErr := RunGemApply(ctx, gaOpts)
	res.GemApplyOutput = gaOut
	if runErr != nil {
		return res, runErr
	}
	if gaOpts.DryRun {
		return res, nil
	}

	now := time.Now().UTC().Format(time.RFC3339)
	eventsLogPath := strings.TrimSpace(opts.EventsLogPath)
	if eventsLogPath == "" {
		if home, hErr := os.UserHomeDir(); hErr == nil && home != "" {
			eventsLogPath = filepath.Join(home, "cine", ".log", "events.log")
		}
	}
	for _, it := range items {
		if rec, gErr := st.GetDispatch(ctx, it.DispatchID); gErr == nil {
			rec.Status = "integrated"
			rec.UpdatedAt = now
			if uErr := st.UpsertDispatch(ctx, rec); uErr != nil {
				return res, uErr
			}
			if !opts.Ingest.KeepBrief && strings.TrimSpace(rec.InBriefPath) != "" {
				_ = os.Remove(rec.InBriefPath)
			}
		}
		res.LandedCount++
		if strings.HasSuffix(it.PatchPath, ".patch") {
			auditSidecar := strings.TrimSuffix(it.PatchPath, ".patch") + ".audit.log"
			if eventsLogPath != "" {
				appendLandAuditLog(eventsLogPath, auditSidecar, now, it)
			}
			if !opts.KeepResultSidecars && !gaOpts.KeepPatch && !gaOpts.NoPush {
				resSidecar := strings.TrimSuffix(it.PatchPath, ".patch") + ".result.json"
				if rmErr := os.Remove(resSidecar); rmErr == nil {
					res.ResultsCleaned++
				}
				_ = os.Remove(auditSidecar)
			}
		}
	}
	return res, nil
}

func appendLandAuditLog(eventsLogPath, auditSidecar, nowUTC string, it IngestVMItem) {
	if err := os.MkdirAll(filepath.Dir(eventsLogPath), 0o755); err != nil {
		return
	}
	f, err := os.OpenFile(eventsLogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	if raw, rErr := os.ReadFile(auditSidecar); rErr == nil && len(raw) > 0 {
		_, _ = f.Write(raw)
		if raw[len(raw)-1] != '\n' {
			_, _ = f.WriteString("\n")
		}
	}
	stage := strings.TrimSpace(it.DispatchID)
	if stage == "" {
		stage = strings.TrimSuffix(filepath.Base(it.PatchPath), ".patch")
	}
	_, _ = fmt.Fprintf(f, "%s host=gram stage=%s repo=%s branch=%s event=LAND status=OK\n",
		nowUTC, stage, strings.TrimSpace(it.Repo), strings.TrimSpace(it.Branch))
}

func resolveBundleForVMVerify(ctx context.Context, repo, baseSHA, reposRoot, workspaceTar string) (string, string, func(), error) {
	tmpDir, err := os.MkdirTemp("", "charness-gemvm-bundle-")
	if err != nil {
		return "", "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(tmpDir) }
	bundlePath := filepath.Join(tmpDir, repo+".bundle")

	// Prefer packing the exact baseSHA from local repo checkout if available.
	if reposRoot != "" {
		localRepo := filepath.Join(reposRoot, repo)
		if st, sErr := os.Stat(filepath.Join(localRepo, ".git")); sErr == nil && st.IsDir() {
			if _, pErr := agy.PackBundle(ctx, agy.PackBundleOptions{
				RepoDir:   localRepo,
				BaseRef:   baseSHA,
				BundleRef: "refs/heads/base",
			}, bundlePath); pErr == nil {
				return bundlePath, "refs/heads/base", cleanup, nil
			}
		}
	}
	// Fallback: extract <repo>.bundle from the workspace tar (checking profile-specific archive first).
	if strings.TrimSpace(workspaceTar) != "" {
		prof := v3drive.ProfileForRepo(repo)
		candidates := []string{workspaceTar}
		if prof.Name != "cine" && filepath.Base(workspaceTar) == "cine-workspace.tar.gz" {
			candidates = append([]string{filepath.Join(filepath.Dir(workspaceTar), prof.ArchiveFilename)}, candidates...)
		}
		for _, cand := range candidates {
			if _, eErr := ExtractBundleFromWorkspaceTar(cand, repo, bundlePath); eErr == nil {
				return bundlePath, "HEAD", cleanup, nil
			}
		}
	}
	cleanup()
	return "", "", nil, fmt.Errorf("cannot build verification bundle for %s@%s (checked local repo and workspace tar)", repo, baseSHA)
}

func persistVMRunToStore(ctx context.Context, st *store.Store, rec store.VMDispatchRecord, patchBytes []byte, scoreMap map[string]any, vmRes VMResultReport, verifyOK bool) {
	var scorePct, covPct *float64
	var vetOK, lintOK, ciOK *bool
	nPassed, nCriteria, testPassed, testTotal, prodLOC, testLOC := 0, 0, 0, 0, 0, 0
	staticBlocking, staticAdvisory, llmBlocking, llmMinor, failFirstRepros := 0, 0, 0, 0, 0
	llmJudgeModel, llmJudgeVerdict, llmJudgeMode, judgeJSON := "", "", "", ""
	var changedFiles []string
	var findings []store.JudgeFindingRecord
	graded := false

	if scoreMap != nil {
		if np, ok := scoreMap["n_passed"].(int); ok {
			nPassed = np
		}
		if nc, ok := scoreMap["n_criteria"].(int); ok {
			nCriteria = nc
		}
		if nCriteria > 0 {
			graded = true
			pct := 100.0 * float64(nPassed) / float64(nCriteria)
			scorePct = &pct
		}
		if tp, ok := scoreMap["test_passed"].(int); ok {
			testPassed = tp
		}
		if tt, ok := scoreMap["test_total"].(int); ok {
			testTotal = tt
		}
		if v, ok := scoreMap["vet_ok"].(bool); ok {
			vetOK = &v
		}
		if v, ok := scoreMap["lint_ok"].(bool); ok {
			lintOK = &v
		}
		if v, ok := scoreMap["ci_ok"].(bool); ok {
			ciOK = &v
		}
		if c, ok := scoreMap["coverage_pct"].(float64); ok {
			covPct = &c
		}
		if pl, ok := scoreMap["prod_loc_added"].(int); ok {
			prodLOC = pl
		}
		if tl, ok := scoreMap["test_loc_added"].(int); ok {
			testLOC = tl
		}
		if cf, ok := scoreMap["changed_files"].([]string); ok {
			changedFiles = cf
		}
		if sb, ok := intFromScoreAny(scoreMap["static_blocking"]); ok {
			staticBlocking = sb
		}
		if sa, ok := intFromScoreAny(scoreMap["static_advisory"]); ok {
			staticAdvisory = sa
		}
		if m, ok := scoreMap["llm_judge_model"].(string); ok {
			llmJudgeModel = m
		}
		if md, ok := scoreMap["llm_judge_mode"].(string); ok {
			llmJudgeMode = md
		}
		if v, ok := scoreMap["llm_judge_verdict"].(string); ok {
			llmJudgeVerdict = v
		}
		if lb, ok := intFromScoreAny(scoreMap["llm_blocking"]); ok {
			llmBlocking = lb
		}
		if lm, ok := intFromScoreAny(scoreMap["llm_minor"]); ok {
			llmMinor = lm
		}
		if ff, ok := intFromScoreAny(scoreMap["fail_first_repros"]); ok {
			failFirstRepros = ff
		}
		findings = extractStoreFindingsFromScore(rec.RunID, rec.DispatchID, "gemvm", scoreMap, rec.UpdatedAt)
		if lj, ok := scoreMap["llm_judge"]; ok && lj != nil {
			if jb, mErr := json.Marshal(lj); mErr == nil {
				judgeJSON = string(jb)
			}
		}
	}
	allPass := graded && nPassed == nCriteria && verifyOK
	var allPassPct *float64
	if graded {
		ap := 0.0
		if allPass {
			ap = 100.0
		}
		allPassPct = &ap
	}
	ciPassCount, ciTotalCount := 0, 0
	if ciOK != nil {
		ciTotalCount = 1
		if *ciOK {
			ciPassCount = 1
		}
	}
	patchText := ""
	if len(patchBytes) <= 512*1024 {
		patchText = string(patchBytes)
	}

	_ = st.UpsertRun(ctx, store.RunRecord{
		RunID:                rec.RunID,
		Kind:                 "gemvm",
		Origin:               "gemvm",
		Label:                rec.DispatchID,
		Path:                 rec.IngestedPatchPath,
		Suite:                rec.Repo,
		Mode:                 "gemvm",
		JudgeModel:           llmJudgeModel,
		LLMJudgeMode:         llmJudgeMode,
		Status:               rec.Status,
		TasksTotal:           1,
		TasksGraded:          boolToIntOne(graded),
		MeanScorePct:         scorePct,
		AllPassPct:           allPassPct,
		MeanCovPct:           covPct,
		CIPassCount:          ciPassCount,
		CITotalCount:         ciTotalCount,
		TotalTests:           testTotal,
		TotalProdLOC:         prodLOC,
		TotalTestLOC:         testLOC,
		TotalStaticBlocking:  staticBlocking,
		TotalLLMBlocking:     llmBlocking,
		TotalFailFirstRepros: failFirstRepros,
		DurationSec:          vmRes.DurationSec,
		StartedAt:            rec.CreatedAt,
		FinishedAt:           rec.UpdatedAt,
		UpdatedAt:            rec.UpdatedAt,
	})
	_ = st.UpsertTaskResult(ctx, store.TaskResultRecord{
		RunID:           rec.RunID,
		TaskID:          rec.DispatchID,
		Label:           "gemvm",
		Domain:          rec.Domain,
		Repo:            rec.Repo,
		Branch:          rec.Branch,
		BaseSHA:         rec.BaseSHA,
		PatchPath:       rec.IngestedPatchPath,
		PatchSHA256:     rec.IngestedPatchSHA256,
		PatchText:       patchText,
		Chosen:          true,
		OK:              rec.Error == "" && (rec.Status == "verified" || rec.Status == "ingested" || rec.Status == "integrated"),
		Graded:          graded,
		AllPass:         allPass,
		NPassed:         nPassed,
		NCriteria:       nCriteria,
		ScorePct:        scorePct,
		TestPassed:      testPassed,
		TestTotal:       testTotal,
		VetOK:           vetOK,
		LintOK:          lintOK,
		CIOK:            ciOK,
		CoveragePct:     covPct,
		ProdLOC:         prodLOC,
		TestLOC:         testLOC,
		ChangedFiles:    changedFiles,
		DurationSec:     vmRes.DurationSec,
		StaticBlocking:  staticBlocking,
		StaticAdvisory:  staticAdvisory,
		LLMJudgeModel:   llmJudgeModel,
		LLMJudgeVerdict: llmJudgeVerdict,
		LLMBlocking:     llmBlocking,
		LLMMinor:        llmMinor,
		FailFirstRepros: failFirstRepros,
		JudgeJSON:       judgeJSON,
		Error:           rec.Error,
		UpdatedAt:       rec.UpdatedAt,
	})
	if len(findings) > 0 {
		_ = st.ReplaceTaskFindings(ctx, rec.RunID, rec.DispatchID, "gemvm", findings)
	}
	if rec.LessonsJSON != "" && rec.LessonsJSON != "[]" {
		var embedded []struct {
			LessonID string `json:"lesson_id"`
		}
		if json.Unmarshal([]byte(rec.LessonsJSON), &embedded) == nil && len(embedded) > 0 {
			luRecs := make([]store.LessonUsageRecord, 0, len(embedded))
			for _, e := range embedded {
				if strings.TrimSpace(e.LessonID) == "" {
					continue
				}
				luRecs = append(luRecs, store.LessonUsageRecord{
					RunID:      rec.RunID,
					TaskID:     rec.DispatchID,
					Label:      "gemvm",
					LessonID:   strings.TrimSpace(e.LessonID),
					UsageKind:  "gemvm_brief",
					CallCount:  1,
					RecordedAt: rec.UpdatedAt,
				})
			}
			if len(luRecs) > 0 {
				_ = st.ReplaceTaskLessonUsage(ctx, rec.RunID, rec.DispatchID, "gemvm", "gemvm_brief", luRecs)
			}
		}
	}
}

func extractStoreFindingsFromScore(runID, taskID, label string, scoreMap map[string]any, createdAt string) []store.JudgeFindingRecord {
	var out []store.JudgeFindingRecord
	if sa, ok := scoreMap["static_audit"].(StaticAuditReport); ok {
		for _, f := range sa.Findings {
			out = append(out, store.JudgeFindingRecord{
				RunID:        runID,
				TaskID:       taskID,
				Label:        label,
				Layer:        "static",
				Axis:         "static",
				RuleID:       f.RuleID,
				Severity:     f.Severity,
				FilePath:     f.File,
				LineNum:      f.Line,
				Title:        f.Title,
				Detail:       f.Detail,
				SuggestedFix: f.SuggestedFix,
				TestStatus:   "not_run",
				CreatedAt:    createdAt,
			})
		}
	}
	if lj, ok := scoreMap["llm_judge"].(LLMJudgeReport); ok {
		for _, f := range lj.Findings {
			out = append(out, store.JudgeFindingRecord{
				RunID:        runID,
				TaskID:       taskID,
				Label:        label,
				Layer:        "llm_rubric",
				Axis:         f.Axis,
				RuleID:       f.ID,
				Severity:     f.Severity,
				FilePath:     f.File,
				LineNum:      f.Line,
				ReqRef:       f.ReqRef,
				Title:        f.Title,
				Detail:       f.Detail,
				SuggestedFix: f.SuggestedFix,
				TestStatus:   "not_run",
				CreatedAt:    createdAt,
			})
		}
		for _, ff := range lj.FailFirst {
			sev := "advisory"
			if ff.Status == "failed_repro" {
				sev = "blocking"
			}
			out = append(out, store.JudgeFindingRecord{
				RunID:      runID,
				TaskID:     taskID,
				Label:      label,
				Layer:      "fail_first",
				Axis:       "fail_first",
				RuleID:     ff.FindingID,
				Severity:   sev,
				FilePath:   filepath.ToSlash(filepath.Join(ff.PackageDir, ff.Filename)),
				Title:      fmt.Sprintf("%s (%s)", ff.TestName, ff.Status),
				TestName:   ff.TestName,
				TestStatus: ff.Status,
				TestCode:   ff.Code,
				TestOutput: ff.Output,
				CreatedAt:  createdAt,
			})
		}
	}
	return out
}

func isVerifyScorePassing(score map[string]any) bool {
	if score == nil {
		return false
	}
	if errMsg, ok := score["error"].(string); ok && strings.TrimSpace(errMsg) != "" {
		return false
	}
	np, okP := score["n_passed"].(int)
	nc, okC := score["n_criteria"].(int)
	if !okP || !okC || nc <= 0 || np != nc {
		return false
	}
	if ci, ok := score["ci_ok"].(bool); ok && !ci {
		return false
	}
	return true
}

func normalizeBranchFromSlug(slug string) string {
	for _, p := range gemVMBranchPrefixes {
		if strings.HasPrefix(slug, p) && len(slug) > len(p) {
			return strings.TrimSuffix(p, "-") + "/" + strings.TrimPrefix(slug, p)
		}
	}
	return slug
}

func gitHeadSHA(ctx context.Context, repoDir string) string {
	res, err := procx.Run(ctx, procx.Spec{
		Bin:     "git",
		Args:    []string{"rev-parse", "HEAD"},
		Dir:     repoDir,
		Timeout: 10 * time.Second,
	})
	if err != nil || res.ExitCode != 0 {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(res.Stdout))
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func clipText(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "\n... (truncated)"
}

func boolToIntOne(b bool) int {
	if b {
		return 1
	}
	return 0
}

func hashTree(t tree.Tree) string {
	keys := make([]string, 0, len(t))
	for k := range t {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k)
		b.WriteByte('\x00')
		b.WriteString(t[k])
		b.WriteByte('\x00')
	}
	return store.SHA256Hex([]byte(b.String()))[:16]
}
