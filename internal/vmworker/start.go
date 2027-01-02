package vmworker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/procx"
	"github.com/bdkaizer/cine-harness2go/internal/v3drive"
)

// StartOptions configures [Start] (`h2go vm start`).
type StartOptions struct {
	BriefPath  string    // Case 1: path to downloaded vm-<id>.md brief
	Repo       string    // Case 2: repository name (e.g. cine-fx)
	Branch     string    // optional branch name (Case 1 defaults from brief; Case 2 optional)
	StageID    string    // optional stage directory name (Case 1 defaults to dispatch_id; Case 2 auto-generated)
	BundlesDir string    // directory containing <repo>.bundle (default /tmp/cine-bundles)
	WorkRoot   string    // parent directory for isolated clones (default /tmp/work)
	StateDir   string    // directory for stage bookkeeping (default /tmp/h2go/state)
	Now        time.Time // optional clock override for deterministic tests
}

// StartResult summarizes an initialized isolated VM stage workspace.
type StartResult struct {
	StageID           string   `json:"stage_id"`
	StageDir          string   `json:"stage_dir"`
	Repo              string   `json:"repo"`
	Branch            string   `json:"branch,omitempty"`
	BaseSHA           string   `json:"base_sha"`
	MainSHA           string   `json:"main_sha"`
	DispatchID        string   `json:"dispatch_id,omitempty"`
	PRTitle           string   `json:"pr_title,omitempty"`
	BriefPath         string   `json:"brief_path,omitempty"`
	AgentsMDPath      string   `json:"agents_md_path,omitempty"`
	RulesPaths        []string `json:"rules_paths,omitempty"`
	OpenDeferredCount int      `json:"open_deferred_count"`
	Warnings          []string `json:"warnings,omitempty"`
	ExportCommand     string   `json:"export_command"`
}

// Start initializes an isolated `/tmp/work/<stage-id>` clone from a local Git
// bundle for either Case 1 (`BriefPath`) or Case 2 (`Repo`), persists stage
// bookkeeping in `<StateDir>/stages/<stage-id>.json`, and returns a concise
// workspace card.
func Start(ctx context.Context, opts StartOptions) (StartResult, error) {
	now := opts.Now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	bundlesDirRaw := strings.TrimSpace(opts.BundlesDir)
	if bundlesDirRaw == "" {
		bundlesDirRaw = DefaultBundlesDir
	}
	bundlesDir, err := filepath.Abs(bundlesDirRaw)
	if err != nil {
		return StartResult{}, fmt.Errorf("vmworker start: resolve bundles dir: %w", err)
	}
	workRootRaw := strings.TrimSpace(opts.WorkRoot)
	if workRootRaw == "" {
		workRootRaw = DefaultWorkRoot
	}
	workRoot, err := filepath.Abs(workRootRaw)
	if err != nil {
		return StartResult{}, fmt.Errorf("vmworker start: resolve work root: %w", err)
	}
	stateDirRaw := strings.TrimSpace(opts.StateDir)
	if stateDirRaw == "" {
		stateDirRaw = DefaultStateDir
	}
	stateDir, err := filepath.Abs(stateDirRaw)
	if err != nil {
		return StartResult{}, fmt.Errorf("vmworker start: resolve state dir: %w", err)
	}

	var (
		repo       = strings.TrimSpace(opts.Repo)
		branch     = strings.TrimSpace(opts.Branch)
		stageID    = strings.TrimSpace(opts.StageID)
		dispatchID string
		prTitle    string
		wantBase   string
		briefAbs   string
	)

	if bp := strings.TrimSpace(opts.BriefPath); bp != "" {
		abs, err := filepath.Abs(bp)
		if err != nil {
			return StartResult{}, fmt.Errorf("vmworker start: resolve brief path: %w", err)
		}
		fm, err := ParseBriefFile(abs)
		if err != nil {
			return StartResult{}, err
		}
		briefAbs = abs
		if repo == "" {
			repo = fm.Repo
		} else if repo != fm.Repo {
			return StartResult{}, fmt.Errorf("vmworker start: --repo %q does not match brief repo %q", repo, fm.Repo)
		}
		if branch == "" {
			branch = fm.Branch
		}
		dispatchID = strings.TrimSpace(fm.DispatchID)
		if dispatchID == "" {
			dispatchID = ExtractDispatchIDFromBriefName(abs)
		}
		prTitle = fm.PRTitle
		wantBase = strings.ToLower(strings.TrimSpace(fm.BaseSHA))
		if stageID == "" && dispatchID != "" {
			stageID = dispatchID
		}
	}

	if repo == "" {
		return StartResult{}, errors.New("vmworker start: provide either --brief <vm-id.md> or --repo <name>")
	}
	if err := v3drive.ValidateRepoName(repo); err != nil {
		return StartResult{}, fmt.Errorf("vmworker start: %w", err)
	}
	if dispatchID != "" && !ValidStageID(dispatchID) {
		return StartResult{}, fmt.Errorf("vmworker start: invalid dispatch_id %q", dispatchID)
	}
	if wantBase != "" && !ValidSHA(wantBase) {
		return StartResult{}, fmt.Errorf("vmworker start: invalid brief base_sha %q (want 7..40 lowercase hex chars)", wantBase)
	}
	if branch != "" {
		if branch == "main" || branch == "master" {
			return StartResult{}, fmt.Errorf("vmworker start: target branch must not be %q (omit --branch to start on main cleanly)", branch)
		}
		if err := v3drive.ValidateRef(branch); err != nil {
			return StartResult{}, fmt.Errorf("vmworker start: invalid branch %q: %w", branch, err)
		}
	}
	if stageID == "" {
		stageID = GenerateStageID(repo, now)
	}
	if !ValidStageID(stageID) {
		return StartResult{}, fmt.Errorf("vmworker start: invalid stage id %q", stageID)
	}

	bundlePath := filepath.Join(bundlesDir, repo+".bundle")
	if st, err := os.Stat(bundlePath); err != nil || st.IsDir() {
		prof := v3drive.ProfileForRepo(repo)
		hint := fmt.Sprintf("run /tmp/h2go/bin/h2go vm boot --bundle downloads/%s", prof.ArchiveFilename)
		if prof.Name != "cine" {
			hint = fmt.Sprintf("download %s and %s, then re-run /tmp/h2go/bin/h2go vm boot --bundle downloads/%s --bundle downloads/cine-workspace.tar.gz --scip-tar downloads/%s",
				prof.ArchiveFilename, prof.SCIPFilename, prof.ArchiveFilename, prof.SCIPFilename)
		}
		retErr := fmt.Errorf("vmworker start: bundle not found at %s (%s)", bundlePath, hint)
		_ = AppendBootEvent(stateDir, AuditEvent{
			Timestamp: now,
			Host:      "gemvm",
			Stage:     stageID,
			Repo:      repo,
			Branch:    branch,
			Event:     "START_FAIL",
			Fields:    []AuditKV{{Key: "reason", Value: "bundle_missing"}, {Key: "error", Value: retErr.Error()}},
		})
		return StartResult{}, retErr
	}

	if err := os.MkdirAll(workRoot, 0o755); err != nil {
		return StartResult{}, fmt.Errorf("vmworker start: create work root %s: %w", workRoot, err)
	}
	stageDir := filepath.Join(workRoot, stageID)
	if _, err := os.Stat(stageDir); err == nil {
		return StartResult{}, fmt.Errorf("vmworker start: stage dir %s already exists (refusing to overwrite; pass a new --stage id or reuse existing dir)", stageDir)
	}

	if err := runGitOK(ctx, workRoot, "clone", "-q", "--", bundlePath, stageDir); err != nil {
		retErr := fmt.Errorf("vmworker start: clone %s: %w", bundlePath, err)
		_ = AppendBootEvent(stateDir, AuditEvent{
			Timestamp: now,
			Host:      "gemvm",
			Stage:     stageID,
			Repo:      repo,
			Branch:    branch,
			Event:     "START_FAIL",
			Fields:    []AuditKV{{Key: "reason", Value: "clone_failed"}, {Key: "error", Value: retErr.Error()}},
		})
		return StartResult{}, retErr
	}
	// Clean up partial stage directory if any post-clone initialization step fails.
	clonedOK := false
	defer func() {
		if !clonedOK {
			_ = os.RemoveAll(stageDir)
		}
	}()
	if err := runGitOK(ctx, stageDir, "config", "user.name", "bdkaizer"); err != nil {
		return StartResult{}, fmt.Errorf("vmworker start: git config user.name: %w", err)
	}
	if err := runGitOK(ctx, stageDir, "config", "user.email", "bdkaizer@gmail.com"); err != nil {
		return StartResult{}, fmt.Errorf("vmworker start: git config user.email: %w", err)
	}

	mainSHA, err := runGitOut(ctx, stageDir, "rev-parse", "HEAD")
	if err != nil {
		return StartResult{}, fmt.Errorf("vmworker start: resolve HEAD: %w", err)
	}
	baseSHA := mainSHA
	var warnings []string

	if wantBase != "" {
		resolved, rErr := runGitOut(ctx, stageDir, "rev-parse", "--verify", "--end-of-options", wantBase+"^{commit}")
		if rErr != nil {
			retErr := fmt.Errorf("vmworker start: brief base_sha %s not found in %s (main=%s); repack workspace first", wantBase, bundlePath, shortSHA(mainSHA))
			_ = AppendBootEvent(stateDir, AuditEvent{
				Timestamp: now,
				Host:      "gemvm",
				Stage:     stageID,
				Repo:      repo,
				Branch:    branch,
				Event:     "START_FAIL",
				Fields:    []AuditKV{{Key: "reason", Value: "base_sha_missing"}, {Key: "error", Value: retErr.Error()}},
			})
			return StartResult{}, retErr
		}
		baseSHA = resolved
		if !strings.HasPrefix(mainSHA, wantBase) && !strings.HasPrefix(resolved, mainSHA) {
			warnings = append(warnings, fmt.Sprintf("brief base_sha (%s) differs from bundle main (%s); checked out exact base_sha", shortSHA(resolved), shortSHA(mainSHA)))
		}
	}

	if branch != "" {
		if err := runGitOK(ctx, stageDir, "checkout", "-q", "-b", branch, baseSHA); err != nil {
			return StartResult{}, fmt.Errorf("vmworker start: checkout -b %s %s: %w", branch, shortSHA(baseSHA), err)
		}
	} else if baseSHA != mainSHA {
		if err := runGitOK(ctx, stageDir, "checkout", "-q", baseSHA); err != nil {
			return StartResult{}, fmt.Errorf("vmworker start: checkout %s: %w", shortSHA(baseSHA), err)
		}
	}

	if modWarn := checkPrivateModCache(ctx, stageDir); modWarn != "" {
		warnings = append(warnings, modWarn)
	}

	agentsMD := ""
	if st, sErr := os.Stat(filepath.Join(stageDir, "AGENTS.md")); sErr == nil && !st.IsDir() {
		agentsMD = filepath.Join(stageDir, "AGENTS.md")
	}
	rulesPaths := listRuleFiles(stageDir)

	nowStr := now.Format(time.RFC3339)
	stRec := StageState{
		StageID:      stageID,
		StageDir:     stageDir,
		Repo:         repo,
		Branch:       branch,
		BaseSHA:      baseSHA,
		DispatchID:   dispatchID,
		PRTitle:      prTitle,
		BriefPath:    briefAbs,
		Status:       StageStatusActive,
		StartedAtUTC: nowStr,
		UpdatedAtUTC: nowStr,
	}
	if err := SaveStageState(stateDir, stRec); err != nil {
		return StartResult{}, err
	}
	clonedOK = true

	exportCmd := fmt.Sprintf("h2go-vm export %q", stageDir)
	if dispatchID == "" {
		if branch == "" {
			exportCmd = fmt.Sprintf("h2go-vm export %q --branch <prefix>/<slug> --title \"<pr-title>\"", stageDir)
		} else {
			exportCmd = fmt.Sprintf("h2go-vm export %q --title \"<pr-title>\"", stageDir)
		}
	}

	return StartResult{
		StageID:           stageID,
		StageDir:          stageDir,
		Repo:              repo,
		Branch:            branch,
		BaseSHA:           baseSHA,
		MainSHA:           mainSHA,
		DispatchID:        dispatchID,
		PRTitle:           prTitle,
		BriefPath:         briefAbs,
		AgentsMDPath:      agentsMD,
		RulesPaths:        rulesPaths,
		OpenDeferredCount: countOpenDeferred(stageDir),
		Warnings:          warnings,
		ExportCommand:     exportCmd,
	}, nil
}

// FormatStart renders a compact workspace card for StartResult.
func FormatStart(res StartResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Stage ready: %s\n", res.StageDir)
	fmt.Fprintf(&b, "  repo:     %s (base=%s, branch=%s)\n", res.Repo, shortSHA(res.BaseSHA), defaultDash(res.Branch))
	if res.DispatchID != "" {
		fmt.Fprintf(&b, "  dispatch: %s (%q)\n", res.DispatchID, res.PRTitle)
	}
	if res.AgentsMDPath != "" {
		fmt.Fprintf(&b, "  agents:   %s\n", res.AgentsMDPath)
	}
	if len(res.RulesPaths) > 0 {
		fmt.Fprintf(&b, "  rules:    %s\n", strings.Join(res.RulesPaths, ", "))
	}
	fmt.Fprintf(&b, "  deferred: %d open item(s) in docs/REVIEW_BACKLOG.md\n", res.OpenDeferredCount)
	for _, w := range res.Warnings {
		fmt.Fprintf(&b, "  WARN:     %s\n", w)
	}
	fmt.Fprintf(&b, "  export:   %s\n", res.ExportCommand)
	return b.String()
}

func listRuleFiles(stageDir string) []string {
	rulesDir := filepath.Join(stageDir, ".agents", "rules")
	entries, err := os.ReadDir(rulesDir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
			out = append(out, filepath.Join(rulesDir, e.Name()))
		}
	}
	slices.Sort(out)
	return out
}

func checkPrivateModCache(ctx context.Context, stageDir string) string {
	goModPath := filepath.Join(stageDir, "go.mod")
	if _, err := os.Stat(goModPath); err != nil {
		return ""
	}
	res, err := procx.Run(ctx, procx.Spec{
		Bin:     "go",
		Args:    []string{"mod", "edit", "-json"},
		Dir:     stageDir,
		Timeout: 10 * time.Second,
	})
	if err != nil || res.ExitCode != 0 {
		return ""
	}
	var parsed struct {
		Require []struct {
			Path    string `json:"Path"`
			Version string `json:"Version"`
		} `json:"Require"`
	}
	if json.Unmarshal([]byte(res.Stdout), &parsed) != nil {
		return ""
	}
	var privateDeps []string
	for _, r := range parsed.Require {
		if strings.HasPrefix(r.Path, "github.com/bdkaizer/") {
			privateDeps = append(privateDeps, r.Path+"@"+r.Version)
		}
	}
	if len(privateDeps) == 0 {
		return ""
	}
	envRes, err := procx.Run(ctx, procx.Spec{
		Bin:     "go",
		Args:    []string{"env", "GOMODCACHE"},
		Dir:     stageDir,
		Timeout: 5 * time.Second,
	})
	if err != nil || envRes.ExitCode != 0 {
		return ""
	}
	modCache := strings.TrimSpace(envRes.Stdout)
	if modCache == "" {
		return ""
	}
	var missing []string
	for _, dep := range privateDeps {
		modPath, ver, _ := strings.Cut(dep, "@")
		cand := filepath.Join(modCache, filepath.FromSlash(modPath)+"@"+ver)
		if _, sErr := os.Stat(cand); sErr != nil {
			missing = append(missing, dep)
		}
	}
	if len(missing) > 0 {
		return fmt.Sprintf("private Go deps not yet in GOMODCACHE (%s); rerun /tmp/h2go/bin/h2go vm boot to hydrate offline cache", strings.Join(missing, ", "))
	}
	return ""
}

func runGitOK(ctx context.Context, dir string, args ...string) error {
	res, err := procx.Run(ctx, procx.Spec{
		Bin:     "git",
		Args:    args,
		Dir:     dir,
		Timeout: 30 * time.Second,
	})
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		msg := strings.TrimSpace(res.Stderr)
		if msg == "" {
			msg = strings.TrimSpace(res.Stdout)
		}
		return fmt.Errorf("git %s failed (exit %d): %s", strings.Join(args, " "), res.ExitCode, msg)
	}
	return nil
}

func runGitOut(ctx context.Context, dir string, args ...string) (string, error) {
	res, err := procx.Run(ctx, procx.Spec{
		Bin:     "git",
		Args:    args,
		Dir:     dir,
		Timeout: 30 * time.Second,
	})
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 {
		msg := strings.TrimSpace(res.Stderr)
		if msg == "" {
			msg = strings.TrimSpace(res.Stdout)
		}
		return "", fmt.Errorf("git %s failed (exit %d): %s", strings.Join(args, " "), res.ExitCode, msg)
	}
	return strings.TrimSpace(res.Stdout), nil
}
