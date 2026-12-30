package mcpcine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/bench/godev"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
	"github.com/bdkaizer/cine-harness2go/internal/fsx"
	"github.com/bdkaizer/cine-harness2go/internal/procx"
)

var (
	safeGitRefRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/~^-]{0,127}$`)
	safeTagIDRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
)

func validGitRef(ref string) bool {
	return safeGitRefRe.MatchString(ref) && !strings.Contains(ref, "..")
}

var reservedWorkerLedgers = []string{
	"PLAN.md",
	"docs/PLAN.md",
	"docs/REVIEW_BACKLOG.md",
	"docs/REVIEW_LEDGER.md",
}

func runWorkspaceDiffAudit(ctx context.Context, s *Server, args json.RawMessage, _ *TaskHandle) (toolOutput, error) {
	var a struct {
		Repo    string `json:"repo"`
		BaseRef string `json:"base_ref"`
		Mode    string `json:"mode"`
	}
	if err := decode(args, &a); err != nil {
		return toolOutput{}, err
	}
	dir, err := s.reg.RepoDir(a.Repo)
	if err != nil {
		return toolOutput{}, err
	}
	baseRef := strings.TrimSpace(a.BaseRef)
	if baseRef == "" {
		baseRef = "HEAD"
	} else if !validGitRef(baseRef) {
		return toolOutput{}, fmt.Errorf("invalid base_ref %q", baseRef)
	}
	mode := strings.TrimSpace(a.Mode)
	if mode == "" {
		mode = godev.StaticAuditModeBlocking
	}

	headSHA, _ := gitTreeFingerprint(ctx, dir)
	if headSHA == "" {
		return toolOutput{}, fmt.Errorf("repository %s at %s is not a git checkout", a.Repo, dir)
	}

	diffRes, err := procx.Run(ctx, procx.Spec{
		Bin:     "git",
		Args:    []string{"diff", "--binary", baseRef},
		Dir:     dir,
		Timeout: 15 * time.Second,
	})
	if err != nil || diffRes.ExitCode != 0 {
		return toolOutput{}, fmt.Errorf("git diff %s failed: %s", baseRef, strings.TrimSpace(diffRes.Stderr))
	}

	namesRes, _ := procx.Run(ctx, procx.Spec{
		Bin:     "git",
		Args:    []string{"diff", "--name-only", baseRef},
		Dir:     dir,
		Timeout: 10 * time.Second,
	})
	untrackedRes, _ := procx.Run(ctx, procx.Spec{
		Bin:     "git",
		Args:    []string{"ls-files", "--others", "--exclude-standard"},
		Dir:     dir,
		Timeout: 10 * time.Second,
	})

	seenFiles := map[string]bool{}
	var changed []string
	for _, rawList := range []string{namesRes.Stdout, untrackedRes.Stdout} {
		for ln := range strings.SplitSeq(rawList, "\n") {
			f := filepath.ToSlash(strings.TrimSpace(ln))
			if f != "" && !seenFiles[f] {
				seenFiles[f] = true
				changed = append(changed, f)
			}
		}
	}
	slices.Sort(changed)

	// Synthesize diff text including untracked .go files so AnalyzeStaticAntiPatterns
	// catches anti-patterns in newly added files before `git add`.
	var synthPatch bytes.Buffer
	synthPatch.WriteString(diffRes.Stdout)
	for _, rel := range changed {
		if !strings.HasSuffix(rel, ".go") || strings.Contains(namesRes.Stdout, rel) {
			continue
		}
		rawFile, rErr := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if rErr != nil || len(rawFile) > 512<<10 {
			continue
		}
		lines := strings.Split(strings.ReplaceAll(string(rawFile), "\r\n", "\n"), "\n")
		fmt.Fprintf(&synthPatch, "\ndiff --git a/%s b/%s\nnew file mode 100644\n--- /dev/null\n+++ b/%s\n@@ -0,0 +1,%d @@\n", rel, rel, rel, len(lines))
		for _, l := range lines {
			synthPatch.WriteByte('+')
			synthPatch.WriteString(l)
			synthPatch.WriteByte('\n')
		}
	}

	auditRep, err := godev.AnalyzeStaticAntiPatterns(dir, synthPatch.Bytes(), mode)
	if err != nil {
		return toolOutput{}, fmt.Errorf("static AST audit: %w", err)
	}

	verdictClean := true
	var verdictErr string
	if containsGraderVerdictMarker(synthPatch.String()) {
		verdictClean = false
		verdictErr = "diff contains forbidden grader-verdict marker"
	} else {
		for _, rel := range changed {
			if containsGraderVerdictMarker(rel) {
				verdictClean = false
				verdictErr = fmt.Sprintf("filename %q contains forbidden grader-verdict marker", rel)
				break
			}
		}
	}

	var ledgerWarnings []string
	if s.role == RoleWorker {
		for _, rel := range changed {
			if slices.Contains(reservedWorkerLedgers, rel) {
				ledgerWarnings = append(ledgerWarnings, fmt.Sprintf("%s modified in worker role (orchestrator owns shared ledgers in parallel batches)", rel))
			}
		}
	}

	findings := auditRep.Findings
	if len(findings) > 16 {
		findings = findings[:16]
	}
	data := map[string]any{
		"repo":            a.Repo,
		"head_sha":        headSHA,
		"has_changes":     len(changed) > 0,
		"changed_files":   changed,
		"ledger_warnings": ledgerWarnings,
		"verdict_clean":   verdictClean,
		"verdict_error":   verdictErr,
		"files_scanned":   auditRep.FilesScanned,
		"blocking_count":  auditRep.BlockingCount,
		"advisory_count":  auditRep.AdvisoryCount,
		"findings":        findings,
	}

	var md strings.Builder
	fmt.Fprintf(&md, "Diff audit on `%s` (`%s`): %d changed file(s), %d blocking / %d advisory AST finding(s).",
		a.Repo, headSHA[:min(7, len(headSHA))], len(changed), auditRep.BlockingCount, auditRep.AdvisoryCount)
	if !verdictClean {
		fmt.Fprintf(&md, "\n- **BLOCKING TAINT**: %s", verdictErr)
	}
	for _, w := range ledgerWarnings {
		fmt.Fprintf(&md, "\n- **LEDGER WARNING**: %s", w)
	}
	for _, f := range findings[:min(8, len(findings))] {
		fmt.Fprintf(&md, "\n- [%s/%s] `%s:%d` %s — %s", f.RuleID, f.Severity, f.File, f.Line, f.Title, f.SuggestedFix)
	}
	return toolOutput{Summary: md.String(), Data: data}, nil
}

func runPatchExport(ctx context.Context, s *Server, args json.RawMessage, _ *TaskHandle) (toolOutput, error) {
	var a struct {
		Repo         string `json:"repo"`
		BaseRef      string `json:"base_ref"`
		Branch       string `json:"branch"`
		Title        string `json:"title"`
		Body         string `json:"body"`
		DispatchID   string `json:"dispatch_id"`
		Origin       string `json:"origin"`
		CIReceipt    string `json:"ci_receipt"`
		RequireCI    *bool  `json:"require_ci"`
		ApprovalID   string `json:"approval_id"`
		ApprovalCode string `json:"approval_code"`
	}
	if err := decode(args, &a); err != nil {
		return toolOutput{}, err
	}
	dir, err := s.reg.RepoDir(a.Repo)
	if err != nil {
		return toolOutput{}, err
	}
	branch := strings.TrimSpace(a.Branch)
	title := strings.TrimSpace(a.Title)
	if branch == "" || strings.HasPrefix(branch, "-") || strings.Contains(branch, "..") || strings.ContainsAny(branch, " \t\r\n") {
		return toolOutput{}, fmt.Errorf("invalid branch %q", a.Branch)
	}
	if title == "" {
		return toolOutput{}, fmt.Errorf("title is required")
	}
	dispatchID := strings.TrimSpace(a.DispatchID)
	if dispatchID != "" && (!safeTagIDRe.MatchString(dispatchID) || strings.Contains(dispatchID, "..")) {
		return toolOutput{}, fmt.Errorf("invalid dispatch_id %q", a.DispatchID)
	}
	origin := strings.TrimSpace(a.Origin)
	if origin != "" && (!safeTagIDRe.MatchString(origin) || strings.Contains(origin, "..")) {
		return toolOutput{}, fmt.Errorf("invalid origin %q", a.Origin)
	}

	baseRef := strings.TrimSpace(a.BaseRef)
	if baseRef == "" {
		baseRef = "HEAD~1"
	} else if !validGitRef(baseRef) {
		return toolOutput{}, fmt.Errorf("invalid base_ref %q", baseRef)
	}

	// Require a clean working tree (all deliverable changes committed) before format-patch.
	stRes, err := procx.Run(ctx, procx.Spec{
		Bin:     "git",
		Args:    []string{"status", "--porcelain=v1", "-uall"},
		Dir:     dir,
		Timeout: 10 * time.Second,
	})
	if err != nil || stRes.ExitCode != 0 {
		return toolOutput{}, fmt.Errorf("git status failed: %s", strings.TrimSpace(stRes.Stderr))
	}
	if dirty := strings.TrimSpace(stRes.Stdout); dirty != "" {
		return toolOutput{}, fmt.Errorf("working tree has uncommitted changes; commit or clean before patch.export:\n%s", capText(dirty, 600))
	}

	baseRes, err := procx.Run(ctx, procx.Spec{
		Bin:     "git",
		Args:    []string{"rev-parse", baseRef},
		Dir:     dir,
		Timeout: 10 * time.Second,
	})
	if err != nil || baseRes.ExitCode != 0 {
		return toolOutput{}, fmt.Errorf("resolve base_ref %q: %s", baseRef, strings.TrimSpace(baseRes.Stderr))
	}
	baseSHA := strings.TrimSpace(baseRes.Stdout)

	headSHA, treeHash := gitTreeFingerprint(ctx, dir)
	if headSHA == "" || headSHA == baseSHA {
		return toolOutput{}, fmt.Errorf("no committed changes between %s and HEAD", baseRef)
	}

	requireCI := true
	if a.RequireCI != nil {
		if s.role == RoleWorker && !*a.RequireCI {
			return toolOutput{}, fmt.Errorf("worker role cannot disable require_ci on patch.export")
		}
		requireCI = *a.RequireCI
	}
	receiptTok, hasReceipt := s.verifyCIReceipt(a.CIReceipt, a.Repo, headSHA, treeHash)
	if requireCI && !hasReceipt {
		return toolOutput{}, fmt.Errorf("tree-hash CI receipt missing for HEAD %s; run full `ci.run` (`pkgs` omitted) on the committed tree before `patch.export`", headSHA[:min(7, len(headSHA))])
	}

	// Tier 2 Hard Human Gate: unverified orchestrator export (`require_ci: false` without green receipt).
	if !requireCI && !hasReceipt && !s.opts.AutoApproveRisky {
		digest := CanonicalArgsDigest("patch.export", map[string]any{
			"repo":        a.Repo,
			"base_sha":    baseSHA,
			"head_sha":    headSHA,
			"branch":      branch,
			"title":       title,
			"dispatch_id": dispatchID,
			"origin":      origin,
			"require_ci":  false,
		})
		if strings.TrimSpace(a.ApprovalID) == "" {
			preview := map[string]any{
				"reason":   "unverified_patch_export",
				"repo":     a.Repo,
				"branch":   branch,
				"base_sha": baseSHA,
				"head_sha": headSHA,
				"title":    title,
			}
			if dispatchID != "" {
				preview["dispatch_id"] = dispatchID
			}
			if origin != "" {
				preview["origin"] = origin
			}
			return s.stageHumanApproval("patch.export", a.Repo, fmt.Sprintf("Export unverified patch on %s (%s) without green CI receipt", a.Repo, branch), digest, preview)
		}
		if vErr := s.vault.VerifyAndConsume(a.ApprovalID, a.ApprovalCode, "patch.export", digest); vErr != nil {
			return toolOutput{}, vErr
		}
	}

	fpRes, err := procx.Run(ctx, procx.Spec{
		Bin:     "git",
		Args:    []string{"format-patch", "--stdout", "--binary", baseSHA + "..HEAD"},
		Dir:     dir,
		Timeout: 30 * time.Second,
	})
	if err != nil || fpRes.ExitCode != 0 {
		return toolOutput{}, fmt.Errorf("git format-patch failed: %s", strings.TrimSpace(fpRes.Stderr))
	}
	if len(fpRes.Stdout) > 10_000_000 {
		return toolOutput{}, fmt.Errorf("formatted patch (%d bytes) exceeds 10 MB Workflow v3 limit", len(fpRes.Stdout))
	}
	for _, m := range tree.GraderVerdictMarkers {
		if strings.Contains(fpRes.Stdout, m) {
			return toolOutput{}, fmt.Errorf("formatted patch contains forbidden grader-verdict marker %q", m)
		}
	}

	outDir := strings.TrimSpace(s.opts.OutDir)
	if outDir == "" {
		outDir = filepath.Join(os.TempDir(), "charness-mcp-exports")
	}
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		return toolOutput{}, fmt.Errorf("create export dir: %w", err)
	}

	tmpPatch, err := os.CreateTemp(outDir, ".raw-*.patch")
	if err != nil {
		return toolOutput{}, err
	}
	tmpPath := tmpPatch.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if _, err := tmpPatch.WriteString(fpRes.Stdout); err != nil {
		_ = tmpPatch.Close()
		return toolOutput{}, err
	}
	_ = tmpPatch.Close()

	// Ensure AtomicWrite can write cleanly inside outDir.
	_ = fsx.AtomicWrite
	patchPath, metaPath, err := godev.ExportGemPatch(godev.GemExportOptions{
		OutDir:          outDir,
		RepoName:        a.Repo,
		Branch:          branch,
		BaseSHA:         baseSHA,
		FormatPatchPath: tmpPath,
		PRTitle:         title,
		PRBody:          strings.TrimSpace(a.Body),
		CIPassed:        hasReceipt,
		DispatchID:      dispatchID,
		Origin:          origin,
		Timestamp:       s.now().UTC(),
	})
	if err != nil {
		return toolOutput{}, err
	}

	if s.opts.Activity != nil {
		s.opts.Activity.Milestone(fmt.Sprintf("exported %s (%s, ci_passed=%v)", filepath.Base(patchPath), branch, hasReceipt), true)
	}

	data := map[string]any{
		"status":     "exported",
		"repo":       a.Repo,
		"branch":     branch,
		"base_sha":   baseSHA,
		"head_sha":   headSHA,
		"ci_passed":  hasReceipt,
		"patch_path": patchPath,
		"meta_path":  metaPath,
	}
	if receiptTok != "" {
		data["ci_receipt"] = receiptTok
	}
	if dispatchID != "" {
		data["dispatch_id"] = dispatchID
	}
	if origin != "" {
		data["origin"] = origin
	}
	summary := fmt.Sprintf("Exported `%s` + `%s` (`ci_passed=%v`).", filepath.Base(patchPath), filepath.Base(metaPath), hasReceipt)
	return toolOutput{Summary: summary, Data: data}, nil
}
