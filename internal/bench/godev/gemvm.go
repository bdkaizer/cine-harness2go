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
	DispatchID  string           `json:"dispatch_id,omitempty"`
	BriefID     string           `json:"brief_id,omitempty"`
	CIPassed    bool             `json:"ci_passed"`
	TestPassed  int              `json:"test_passed,omitempty"`
	TestTotal   int              `json:"test_total,omitempty"`
	CoveragePct float64          `json:"coverage_pct,omitempty"`
	DurationSec float64          `json:"duration_sec,omitempty"`
	Notes       string           `json:"notes,omitempty"`
	Lessons     []VMResultLesson `json:"lessons,omitempty"`
}

// PackVMOptions configures `charness2go gemvm pack`.
type PackVMOptions struct {
	DispatchID   string // optional override; auto-allocated as vm-YYYYMMDD-NNN
	Repo         string
	Domain       string
	Branch       string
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

// IngestVMOptions configures `charness2go gemvm ingest`.
type IngestVMOptions struct {
	OutDir       string
	WorkspaceTar string
	ReposRoot    string
	RepoFilter   string
	Verify       VerifySpec
	GoProxyOff   bool
	SkipVerify   bool
	Reverify     bool
	KeepBrief    bool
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

// IntegrateVMOptions configures `charness2go gemvm integrate`.
type IntegrateVMOptions struct {
	DispatchID string
	OutDir     string
	ReposRoot  string
	GemApply   GemApplyOptions
	Force      bool
	KeepBrief  bool
}

// LandVMOptions configures the single-step `charness2go gemvm land` workflow:
// ingest + verify all pending VM patches into SQLite, run `gem-apply --merge --pack`
// once across the batch, mark all landed dispatches integrated, and clean up
// ingested `.result.json` sidecars.
type LandVMOptions struct {
	Ingest             IngestVMOptions
	GemApply           GemApplyOptions
	Force              bool
	KeepResultSidecars bool
}

// LandVMResult summarizes one `charness2go gemvm land` run.
type LandVMResult struct {
	Items          []IngestVMItem `json:"items"`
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
// compatible with `github-vm-sync` (`connect` / `connect <repo>+`) and records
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
	if wsTar := strings.TrimSpace(opts.WorkspaceTar); wsTar != "" {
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
	if opts.ReposRoot != "" {
		localRepo := filepath.Join(opts.ReposRoot, repo)
		if localHead := gitHeadSHA(ctx, localRepo); localHead != "" {
			if baseSHA == "" {
				baseSHA = localHead
			} else if !strings.HasPrefix(localHead, baseSHA) && !strings.HasPrefix(baseSHA, localHead) {
				staleWarn = fmt.Sprintf("local %s HEAD (%s) differs from cine-workspace.tar.gz (%s); consider running `charness2go pack-workspace` first",
					repo, shortSHA(localHead), shortSHA(baseSHA))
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

	dispatchID := strings.TrimSpace(opts.DispatchID)
	if dispatchID == "" {
		if st != nil {
			var err error
			dispatchID, err = st.NextDispatchID(ctx, now)
			if err != nil {
				return PackVMResult{}, err
			}
		} else {
			dispatchID = "vm-" + now.Format("20060102") + "-001"
		}
	}

	prTitle := strings.TrimSpace(opts.PRTitle)
	if prTitle == "" {
		prTitle = fmt.Sprintf("%s: %s", branch, dispatchID)
	}

	briefPath := ""
	if strings.TrimSpace(opts.InDir) != "" {
		briefPath = filepath.Join(opts.InDir, dispatchID+".md")
	}

	briefMD := renderVMBriefMarkdown(dispatchID, repo, domain, branch, baseSHA, prTitle, opts.UseSpannerCG, prompt, lessons, guardrailsExcerpt)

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
		DispatchID:           dispatchID,
		Repo:                 repo,
		Domain:               domain,
		Branch:               branch,
		BaseSHA:              baseSHA,
		WorkspaceManifestSHA: manifestSHA,
		PRTitle:              prTitle,
		UseSpannerCG:         opts.UseSpannerCG,
		HarnessFP:            harnessFP,
		PromptSHA256:         store.SHA256Hex([]byte(prompt)),
		PromptText:           prompt,
		LessonsJSON:          string(lessonsJSONBytes),
		InBriefPath:          briefPath,
		Status:               "packed",
		CreatedAt:            now.Format(time.RFC3339),
		UpdatedAt:            now.Format(time.RFC3339),
	}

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
	}

	plus := ""
	if opts.UseSpannerCG {
		plus = "+"
	}
	connectCmd := fmt.Sprintf("connect %s%s download gdrive/gem/git/in/%s.md and execute it end-to-end", repo, plus, dispatchID)

	return PackVMResult{
		Dispatch:              rec,
		BriefPath:             briefPath,
		BriefMarkdown:         briefMD,
		ConnectCommand:        connectCmd,
		LessonsIncluded:       len(lessons),
		StaleWorkspaceWarning: staleWarn,
	}, nil
}

func renderVMBriefMarkdown(dispatchID, repo, domain, branch, baseSHA, prTitle string, useSpannerCG bool, prompt string, lessons []store.LessonRecord, guardrails string) string {
	slug := formatGemBranchSlug(branch)
	short := shortSHA(baseSHA)
	var b strings.Builder
	fmt.Fprintf(&b, "---\n")
	fmt.Fprintf(&b, "dispatch_id: %s\n", dispatchID)
	fmt.Fprintf(&b, "repo: %s\n", repo)
	fmt.Fprintf(&b, "domain: %s\n", domain)
	fmt.Fprintf(&b, "branch: %s\n", branch)
	fmt.Fprintf(&b, "base_sha: %s\n", baseSHA)
	fmt.Fprintf(&b, "pr_title: %q\n", prTitle)
	fmt.Fprintf(&b, "spannercg: %v\n", useSpannerCG)
	fmt.Fprintf(&b, "verify_cmd: \"GOWORK=off BASH_ENV= bash scripts/ci.sh\"\n")
	fmt.Fprintf(&b, "---\n\n")

	fmt.Fprintf(&b, "# Gemini VM Run Brief: `%s`\n\n", dispatchID)
	fmt.Fprintf(&b, "- **Repository:** `%s` (pinned base SHA `%s`)\n", repo, short)
	fmt.Fprintf(&b, "- **Target branch:** `%s`\n", branch)
	fmt.Fprintf(&b, "- **Domain:** `%s`\n", domain)
	if useSpannerCG {
		fmt.Fprintf(&b, "- **Code graph:** Use `connect %s+` (`spannercg-omni-boot-gemvm.sh` → `/tmp/spannercg-runtime/bin/cg-explore /tmp/cine-graph-all \"<query>\"`) before broad file reads.\n", repo)
	}
	fmt.Fprintf(&b, "\n## Task Specification\n\n%s\n", prompt)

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
	fmt.Fprintf(&b, "1. Clone into a fresh isolated directory (`/tmp/work/%s` from `/tmp/cine-bundles/%s.bundle`) and create branch `%s` from `%s` (warn if `cine-workspace.tar.gz` `manifest.json` HEAD differs; never run destructive `git reset --hard`, `git clean -fd`, or `git branch -D`).\n", dispatchID, repo, branch, short)
	fmt.Fprintf(&b, "2. Implement, write thorough tests, and verify:\n")
	fmt.Fprintf(&b, "   ```bash\n   GOWORK=off BASH_ENV= bash scripts/ci.sh\n   ```\n")
	fmt.Fprintf(&b, "3. Commit cleanly on `%s`, stage all output files locally in `/tmp/gem-out/`, and upload to `gdrive/gem/git/out/` in one final batch (`mime_type: \"application/octet-stream\"`):\n", branch)
	fmt.Fprintf(&b, "   - Patch: `%s__<YYYYMMDD-HHMMSSZ>__%s__%s.patch` (`git format-patch --binary %s..HEAD`)\n", repo, short, slug, short)
	fmt.Fprintf(&b, "   - Sidecar: `<same-stem>.meta.json` (`created_at_utc` MUST be strict RFC3339 UTC from `date -u +%%Y-%%m-%%dT%%H:%%M:%%SZ`, NOT the compact filename timestamp):\n")
	fmt.Fprintf(&b, "     ```json\n     {\n       \"version\": 1,\n       \"repo\": %q,\n       \"branch\": %q,\n       \"base_sha\": %q,\n       \"pr_title\": %q,\n       \"ci_passed\": true,\n       \"created_at_utc\": \"2026-12-25T16:55:46Z\",\n       \"dispatch_id\": %q,\n       \"origin\": \"gemvm\"\n     }\n     ```\n", repo, branch, short, prTitle, dispatchID)
	fmt.Fprintf(&b, "   - Optional metrics/lessons sidecar `<same-stem>.result.json`:\n")
	fmt.Fprintf(&b, "     ```json\n     {\n       \"dispatch_id\": %q,\n       \"ci_passed\": true,\n       \"test_passed\": 0,\n       \"test_total\": 0,\n       \"coverage_pct\": 0.0,\n       \"notes\": \"\",\n       \"lessons\": [\n         {\"cue\": \"when ...\", \"lesson\": \"...\", \"evidence\": \"...\"}\n       ]\n     }\n     ```\n", dispatchID)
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
			continue
		}
		repo, tsStr, baseSHA, slug := parts[0], parts[1], strings.ToLower(parts[2]), strings.Join(parts[3:], "__")
		if !rxGemVMRepo.MatchString(repo) || !rxGemVMSHA.MatchString(baseSHA) {
			continue
		}
		if opts.RepoFilter != "" && repo != opts.RepoFilter {
			continue
		}
		ts, tErr := time.Parse(gemTimestampLayout, tsStr)
		if tErr != nil {
			continue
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
				var vErr error
				scoreMap, vErr = VerifyPatch(ctx, ResolvedTask{
					TaskSpec: TaskSpec{
						ID:        rec.DispatchID,
						Domain:    rec.Domain,
						BundleRef: bundleRef,
						Verify:    verifySpec,
					},
					AbsBundle:       bundlePath,
					RaceEnabled:     raceEnabled,
					CollectCoverage: collectCov,
					TestPackages:    testPkgs,
					VerifyTimeout:   verifyTimeout,
				}, patchBytes, opts.GoProxyOff)
				cleanup()
				if vErr != nil {
					rec.Status = "failed"
					rec.Error = vErr.Error()
				} else {
					if sb, mErr := json.Marshal(scoreMap); mErr == nil {
						rec.VerifyScoreJSON = string(sb)
					}
					verifyOK = isVerifyScorePassing(scoreMap)
					if verifyOK {
						rec.Status = "verified"
					} else {
						rec.Status = "failed"
						if em, ok := scoreMap["error"].(string); ok && em != "" {
							rec.Error = em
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
	items, err := IngestVMOutputs(ctx, st, opts.Ingest)
	res := LandVMResult{Items: items}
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
		if !opts.KeepResultSidecars && !gaOpts.KeepPatch && !gaOpts.NoPush && strings.HasSuffix(it.PatchPath, ".patch") {
			resSidecar := strings.TrimSuffix(it.PatchPath, ".patch") + ".result.json"
			if rmErr := os.Remove(resSidecar); rmErr == nil {
				res.ResultsCleaned++
			}
		}
	}
	return res, nil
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
	// Fallback: extract <repo>.bundle from cine-workspace.tar.gz.
	if strings.TrimSpace(workspaceTar) != "" {
		if _, eErr := ExtractBundleFromWorkspaceTar(workspaceTar, repo, bundlePath); eErr == nil {
			return bundlePath, "HEAD", cleanup, nil
		}
	}
	cleanup()
	return "", "", nil, fmt.Errorf("cannot build verification bundle for %s@%s (checked local repo and workspace tar)", repo, baseSHA)
}

func persistVMRunToStore(ctx context.Context, st *store.Store, rec store.VMDispatchRecord, patchBytes []byte, scoreMap map[string]any, vmRes VMResultReport, verifyOK bool) {
	var scorePct, covPct *float64
	var vetOK, lintOK, ciOK *bool
	nPassed, nCriteria, testPassed, testTotal, prodLOC, testLOC := 0, 0, 0, 0, 0, 0
	var changedFiles []string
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
		RunID:        rec.RunID,
		Kind:         "gemvm",
		Origin:       "gemvm",
		Label:        rec.DispatchID,
		Path:         rec.IngestedPatchPath,
		Suite:        rec.Repo,
		Mode:         "gemvm",
		Status:       rec.Status,
		TasksTotal:   1,
		TasksGraded:  boolToIntOne(graded),
		MeanScorePct: scorePct,
		AllPassPct:   allPassPct,
		MeanCovPct:   covPct,
		CIPassCount:  ciPassCount,
		CITotalCount: ciTotalCount,
		TotalTests:   testTotal,
		TotalProdLOC: prodLOC,
		TotalTestLOC: testLOC,
		DurationSec:  vmRes.DurationSec,
		StartedAt:    rec.CreatedAt,
		FinishedAt:   rec.UpdatedAt,
		UpdatedAt:    rec.UpdatedAt,
	})
	_ = st.UpsertTaskResult(ctx, store.TaskResultRecord{
		RunID:        rec.RunID,
		TaskID:       rec.DispatchID,
		Label:        "gemvm",
		Domain:       rec.Domain,
		Repo:         rec.Repo,
		Branch:       rec.Branch,
		BaseSHA:      rec.BaseSHA,
		PatchPath:    rec.IngestedPatchPath,
		PatchSHA256:  rec.IngestedPatchSHA256,
		PatchText:    patchText,
		Chosen:       true,
		OK:           rec.Error == "" && (rec.Status == "verified" || rec.Status == "ingested" || rec.Status == "integrated"),
		Graded:       graded,
		AllPass:      allPass,
		NPassed:      nPassed,
		NCriteria:    nCriteria,
		ScorePct:     scorePct,
		TestPassed:   testPassed,
		TestTotal:    testTotal,
		VetOK:        vetOK,
		LintOK:       lintOK,
		CIOK:         ciOK,
		CoveragePct:  covPct,
		ProdLOC:      prodLOC,
		TestLOC:      testLOC,
		ChangedFiles: changedFiles,
		DurationSec:  vmRes.DurationSec,
		Error:        rec.Error,
		UpdatedAt:    rec.UpdatedAt,
	})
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
