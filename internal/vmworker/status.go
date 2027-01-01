package vmworker

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bdkaizer/cine-harness2go/internal/bench/godev"
	"github.com/bdkaizer/cine-harness2go/internal/ledgerdoc"
)

// StatusOptions configures [Status] (`h2go vm status`).
type StatusOptions struct {
	BundlesDir string   // directory containing manifest.json & *.bundle (default /tmp/cine-bundles)
	ReposRoot  string   // directory containing hydrated repo checkouts (default /tmp/cine-gemvm-repos)
	StateDir   string   // state directory containing stages/*.json (default /tmp/h2go/state)
	InDir      string   // optional local directory containing downloaded vm-*.md briefs
	InNames    []string // optional brief filenames from Drive listing (e.g. vm-20261231-001.md)
	OutDir     string   // optional local outbox directory to inspect for already-answered dispatch IDs
	OutNames   []string // optional filenames from gdrive/gem/git/out/ listing
}

// RepoStatus summarizes one repository's bundle snapshot, active PLAN.md line,
// and open `## Deferred` backlog count.
type RepoStatus struct {
	Name          string `json:"name"`
	HeadSHA       string `json:"head_sha"`
	LatestTag     string `json:"latest_tag,omitempty"`
	OpenDeferred  int    `json:"open_deferred"`
	ActivePlan    string `json:"active_plan,omitempty"`
	BundlePresent bool   `json:"bundle_present"`
}

// PendingBrief describes one unanswered `vm-*.md` dispatch brief.
type PendingBrief struct {
	DispatchID string `json:"dispatch_id"`
	Filename   string `json:"filename"`
	Repo       string `json:"repo,omitempty"`
	Branch     string `json:"branch,omitempty"`
	PRTitle    string `json:"pr_title,omitempty"`
	Path       string `json:"path,omitempty"`
}

// StatusResult is the structured output of [Status].
type StatusResult struct {
	ManifestGeneratedUTC string         `json:"manifest_generated_utc,omitempty"`
	Repos                []RepoStatus   `json:"repos"`
	PendingBriefs        []PendingBrief `json:"pending_briefs,omitempty"`
	ActiveStages         []StageState   `json:"active_stages,omitempty"`
	ExportedStages       []StageState   `json:"exported_stages,omitempty"`
}

// Status inspects the hydrated VM workspace manifest, per-repo PLAN/backlog
// summaries, pending `vm-*.md` briefs, and local stage bookkeeping.
func Status(_ context.Context, opts StatusOptions) (StatusResult, error) {
	bundlesDir := strings.TrimSpace(opts.BundlesDir)
	if bundlesDir == "" {
		bundlesDir = DefaultBundlesDir
	}
	reposRoot := strings.TrimSpace(opts.ReposRoot)
	if reposRoot == "" {
		reposRoot = DefaultReposRoot
	}
	stateDir := strings.TrimSpace(opts.StateDir)
	if stateDir == "" {
		stateDir = DefaultStateDir
	}

	var res StatusResult

	manifestPaths := []string{filepath.Join(bundlesDir, "manifest.json")}
	if extra, gErr := filepath.Glob(filepath.Join(bundlesDir, "manifest.*.json")); gErr == nil {
		slices.Sort(extra)
		manifestPaths = append(manifestPaths, extra...)
	}
	repoByName := map[string]RepoStatus{}
	for _, mp := range manifestPaths {
		raw, err := os.ReadFile(mp)
		if err != nil {
			continue
		}
		var m godev.WorkspaceManifest
		if err := json.Unmarshal(raw, &m); err != nil {
			return StatusResult{}, fmt.Errorf("vmworker status: parse %s: %w", mp, err)
		}
		if m.GeneratedUTC > res.ManifestGeneratedUTC {
			res.ManifestGeneratedUTC = m.GeneratedUTC
		}
		for _, r := range m.Repos {
			latestTag := ""
			if len(r.Tags) > 0 {
				latestTag = r.Tags[len(r.Tags)-1]
			}
			bundleOK := false
			if r.BundleFile != "" {
				if st, sErr := os.Stat(filepath.Join(bundlesDir, r.BundleFile)); sErr == nil && !st.IsDir() {
					bundleOK = true
				}
			}
			repoDir := filepath.Join(reposRoot, r.Name)
			repoByName[r.Name] = RepoStatus{
				Name:          r.Name,
				HeadSHA:       shortSHA(r.HeadSHA),
				LatestTag:     latestTag,
				OpenDeferred:  countOpenDeferred(repoDir),
				ActivePlan:    summarizeActivePlan(repoDir),
				BundlePresent: bundleOK,
			}
		}
	}
	if entries, rErr := os.ReadDir(bundlesDir); rErr == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".bundle") {
				continue
			}
			name := strings.TrimSuffix(e.Name(), ".bundle")
			if _, ok := repoByName[name]; ok || name == "" {
				continue
			}
			repoDir := filepath.Join(reposRoot, name)
			repoByName[name] = RepoStatus{
				Name:          name,
				OpenDeferred:  countOpenDeferred(repoDir),
				ActivePlan:    summarizeActivePlan(repoDir),
				BundlePresent: true,
			}
		}
	}
	if len(repoByName) > 0 {
		names := make([]string, 0, len(repoByName))
		for n := range repoByName {
			names = append(names, n)
		}
		slices.Sort(names)
		res.Repos = make([]RepoStatus, 0, len(names))
		for _, n := range names {
			res.Repos = append(res.Repos, repoByName[n])
		}
	}

	stages, err := ListStageStates(stateDir)
	exportedDispatchIDs := map[string]bool{}
	if err == nil {
		for _, st := range stages {
			if st.Status == StageStatusExported {
				res.ExportedStages = append(res.ExportedStages, st)
				if id := strings.TrimSpace(st.DispatchID); id != "" {
					exportedDispatchIDs[id] = true
				}
			} else {
				res.ActiveStages = append(res.ActiveStages, st)
			}
		}
	}

	completedIDs := collectAnsweredDispatchIDs(opts.OutDir, opts.OutNames, exportedDispatchIDs)
	res.PendingBriefs = collectPendingBriefs(opts.InDir, opts.InNames, completedIDs)
	return res, nil
}

// FormatStatus renders a compact, low-token human summary of StatusResult.
func FormatStatus(res StatusResult) string {
	var b strings.Builder
	if res.ManifestGeneratedUTC != "" {
		fmt.Fprintf(&b, "Workspace snapshot: %s\n", res.ManifestGeneratedUTC)
	}
	if len(res.PendingBriefs) > 0 {
		fmt.Fprintf(&b, "\nPending Gram Briefs (%d — run one at a time via `connect brief <id>`):\n", len(res.PendingBriefs))
		for _, pb := range res.PendingBriefs {
			if pb.Repo != "" {
				fmt.Fprintf(&b, "  - %s  repo=%s  branch=%s  title=%q\n", pb.DispatchID, pb.Repo, pb.Branch, pb.PRTitle)
			} else {
				fmt.Fprintf(&b, "  - %s  (%s)\n", pb.DispatchID, pb.Filename)
			}
		}
	} else {
		b.WriteString("\nPending Gram Briefs: 0\n")
	}

	if len(res.Repos) > 0 {
		b.WriteString("\nRepositories:\n")
		for _, r := range res.Repos {
			tag := "-"
			if r.LatestTag != "" {
				tag = r.LatestTag
			}
			line := fmt.Sprintf("  %-16s  head=%-7s  tag=%-8s  deferred=%d", r.Name, r.HeadSHA, tag, r.OpenDeferred)
			if r.ActivePlan != "" {
				line += "  | " + r.ActivePlan
			}
			b.WriteString(line + "\n")
		}
	}

	if len(res.ActiveStages) > 0 || len(res.ExportedStages) > 0 {
		b.WriteString("\nLocal VM Stages:\n")
		for _, st := range res.ActiveStages {
			fmt.Fprintf(&b, "  [%-8s] %-24s  repo=%-15s  branch=%s  dir=%s\n", st.Status, st.StageID, st.Repo, defaultDash(st.Branch), st.StageDir)
		}
		for _, st := range res.ExportedStages {
			fmt.Fprintf(&b, "  [%-8s] %-24s  repo=%-15s  branch=%s  files=%d\n", st.Status, st.StageID, st.Repo, defaultDash(st.Branch), len(st.ExportedFiles))
		}
	}

	b.WriteString("\nActions:\n")
	b.WriteString("  Case 1 (dispatched):  connect brief <vm-id>\n")
	b.WriteString("  Case 2 (interactive): connect <repo> [goal]  ->  h2go-vm export \"$STAGE_DIR\" --branch <p/s> --title \"...\"\n")
	return b.String()
}

func defaultDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "(main)"
	}
	return s
}

func countOpenDeferred(repoDir string) int {
	raw, err := os.ReadFile(filepath.Join(repoDir, "docs", "REVIEW_BACKLOG.md"))
	if err != nil {
		return 0
	}
	doc := ledgerdoc.Parse(raw)
	return len(doc.Items(ledgerdoc.SectionDeferred))
}

func summarizeActivePlan(repoDir string) string {
	for _, rel := range []string{"PLAN.md", filepath.Join("docs", "PLAN.md")} {
		raw, err := os.ReadFile(filepath.Join(repoDir, rel))
		if err != nil {
			continue
		}
		for ln := range strings.SplitSeq(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
			t := strings.TrimSpace(ln)
			if strings.HasPrefix(t, "## ") {
				h := strings.TrimSpace(strings.TrimPrefix(t, "## "))
				if len(h) > 72 {
					h = h[:72] + "..."
				}
				return h
			}
		}
	}
	return ""
}

func collectAnsweredDispatchIDs(outDir string, outNames []string, extra map[string]bool) map[string]bool {
	done := map[string]bool{}
	for id := range extra {
		done[id] = true
	}
	scanName := func(name string) {
		base := filepath.Base(strings.TrimSpace(name))
		if base == "" {
			return
		}
		// Match embedded `vm-YYYYMMDD-NNN` tokens in filenames (e.g. slugs or stems).
		for tok := range strings.FieldsFuncSeq(base, func(r rune) bool {
			return r == '_' || r == '.' || r == '/'
		}) {
			if strings.HasPrefix(tok, "vm-") && len(tok) >= 12 {
				done[tok] = true
			}
		}
	}
	for _, n := range outNames {
		scanName(n)
	}
	if strings.TrimSpace(outDir) == "" {
		return done
	}
	scanSidecar := func(path string) {
		name := filepath.Base(path)
		scanName(name)
		if !strings.HasSuffix(name, ".meta.json") && !strings.HasSuffix(name, ".result.json") {
			return
		}
		raw, rErr := os.ReadFile(path)
		if rErr != nil {
			return
		}
		var probe struct {
			DispatchID string `json:"dispatch_id"`
			BriefID    string `json:"brief_id"`
		}
		if json.Unmarshal(raw, &probe) == nil {
			if id := strings.TrimSpace(probe.DispatchID); id != "" {
				done[id] = true
			}
			if id := strings.TrimSpace(probe.BriefID); id != "" {
				done[id] = true
			}
		}
	}
	entries, err := os.ReadDir(outDir)
	if err != nil {
		return done
	}
	for _, e := range entries {
		full := filepath.Join(outDir, e.Name())
		if e.IsDir() {
			// Scan 1-level per-stage subdirectories (e.g. /tmp/gem-out/<stage-id>/).
			subEntries, sErr := os.ReadDir(full)
			if sErr != nil {
				continue
			}
			for _, se := range subEntries {
				if !se.IsDir() {
					scanSidecar(filepath.Join(full, se.Name()))
				}
			}
			continue
		}
		scanSidecar(full)
	}
	return done
}

func collectPendingBriefs(inDir string, inNames []string, completed map[string]bool) []PendingBrief {
	byID := map[string]PendingBrief{}

	addName := func(name, fullPath string) {
		id := ExtractDispatchIDFromBriefName(name)
		if id == "" || completed[id] {
			return
		}
		pb := PendingBrief{
			DispatchID: id,
			Filename:   filepath.Base(name),
			Path:       fullPath,
		}
		if fullPath != "" {
			if fm, err := ParseBriefFile(fullPath); err == nil {
				if fm.DispatchID != "" {
					pb.DispatchID = fm.DispatchID
				}
				pb.Repo = fm.Repo
				pb.Branch = fm.Branch
				pb.PRTitle = fm.PRTitle
			}
		}
		if !completed[pb.DispatchID] {
			byID[pb.DispatchID] = pb
		}
	}

	for _, n := range inNames {
		trimmed := strings.TrimSpace(n)
		if trimmed == "" {
			continue
		}
		fullPath := ""
		if strings.TrimSpace(inDir) != "" {
			cand := filepath.Join(inDir, filepath.Base(trimmed))
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				fullPath = cand
			}
		}
		addName(trimmed, fullPath)
	}

	if strings.TrimSpace(inDir) != "" {
		if entries, err := os.ReadDir(inDir); err == nil {
			for _, e := range entries {
				if e.IsDir() {
					continue
				}
				addName(e.Name(), filepath.Join(inDir, e.Name()))
			}
		}
	}

	out := make([]PendingBrief, 0, len(byID))
	for _, pb := range byID {
		out = append(out, pb)
	}
	slices.SortFunc(out, func(a, b PendingBrief) int {
		return strings.Compare(a.DispatchID, b.DispatchID)
	})
	return out
}
