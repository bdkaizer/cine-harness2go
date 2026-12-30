// Package agy implements `AgySubstrate`, mapping `AGY_SURFACE` component trees
// onto Antigravity CLI (`agy`) workspace layouts (`GEMINI.md`, `.agents/skills/`,
// `.agents/agents/`, `.agents/hooks.json`, `scripts/`), enforcing the 24,000-byte
// `GEMINI.md` cap, installing and auditing the global `PreToolUse` tool fence,
// executing isolated `stream-json` solver rollouts, and rendering trajectories.
package agy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/config"
	"github.com/bdkaizer/cine-harness2go/internal/core/evidence"
	"github.com/bdkaizer/cine-harness2go/internal/core/ledger"
	"github.com/bdkaizer/cine-harness2go/internal/core/proposer"
	"github.com/bdkaizer/cine-harness2go/internal/core/runmark"
	"github.com/bdkaizer/cine-harness2go/internal/core/spec"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
	"github.com/bdkaizer/cine-harness2go/internal/fence"
	"github.com/bdkaizer/cine-harness2go/internal/fsx"
	"github.com/bdkaizer/cine-harness2go/internal/procx"
	"github.com/bdkaizer/cine-harness2go/internal/quota"
	"github.com/bdkaizer/cine-harness2go/internal/substrate"
	"github.com/bdkaizer/cine-harness2go/internal/syncx"
)

// ComposedGeminiMaxBytes is Antigravity CLI's hard 24,000-byte per-rule-file
// ceiling (`spec/agy-cli.lock.md` §4 / Decision D3). `Materialise` hard-fails
// above this limit so rule content can never be truncated silently.
const ComposedGeminiMaxBytes = 24000

// PinnedVersionPrefix is the compatible `agy --version` major.minor prefix verified in `spec/agy-cli.lock.md`.
const PinnedVersionPrefix = "1.5."

// PinnedMinPatch is the minimum `1.5.<patch>` version verified in `spec/agy-cli.lock.md`.
const PinnedMinPatch = 22

// DefaultMaxRetries is the maximum number of solver rollout retries on transient failure.
const DefaultMaxRetries = 2

var (
	rxHTMLComment = regexp.MustCompile(`(?s)<!--.*?-->`)
	rxTokenSlot   = regexp.MustCompile(`\{\{\s*([A-Za-z0-9_]+)\s*\}\}`)
)

// Options configures an `AgySubstrate`.
type Options struct {
	AgyBin            string
	GoBin             string
	FenceBin          string
	SolverModel       string
	RequiredModels    []string
	OAuthTokenPath    string
	RequireOAuth      bool
	Sandbox           bool
	AllowWeb          bool
	MaxRetries        int
	EnforceModelMatch bool
	KeepSessions      bool
	SpannerCG         SpannerCGOptions
	Gopls             GoplsOptions
	CineMCP           CineMCPOptions
	Launcher          substrate.Launcher
	Sem               *syncx.Weighted
	OnSession         func(ctx context.Context) error
}

// Substrate implements `substrate.Substrate` for the Antigravity CLI (`agy`).
type Substrate struct {
	opts Options
	sem  *syncx.Weighted
}

// New constructs a configured `AgySubstrate`.
func New(opts Options) *Substrate {
	if opts.AgyBin == "" {
		opts.AgyBin = "agy"
	}
	if opts.SolverModel == "" {
		opts.SolverModel = config.DefaultSolverModel
	}
	if opts.MaxRetries <= 0 {
		opts.MaxRetries = DefaultMaxRetries
	}
	sem := opts.Sem
	if sem == nil {
		sem = syncx.NewWeighted(int64(config.DefaultMaxConcurrency))
	}
	return &Substrate{opts: opts, sem: sem}
}

// Name returns `"agy"`, the canonical substrate token used in run namespaces.
func (s *Substrate) Name() string { return "agy" }

// Surface returns `tree.AgySurface()`.
func (s *Substrate) Surface() tree.SurfaceSpec { return tree.AgySurface() }

// Materialise stages an editable `AGY_SURFACE` directory into a temporary
// `adapt-agy-*` workspace overlay, composing `GEMINI.md` (<= 24,000 UTF-8 bytes)
// and mapping `skills/`, `agents/`, and `hooks.json` under `.agents/` (§2.2).
func (s *Substrate) Materialise(
	treeDir string,
	bs spec.BenchSpec,
	renderCtx map[string]string,
) (substrate.Install, error) {
	if bs.InstallMode != spec.InstallAgyWorkspace {
		return substrate.Install{}, fmt.Errorf(
			"agy: unsupported install_mode %q; AgySubstrate requires %q",
			bs.InstallMode, spec.InstallAgyWorkspace,
		)
	}
	surf := s.Surface()
	if !tree.IsTree(surf, treeDir) {
		return substrate.Install{}, fmt.Errorf("agy: %s is not an AGY harness tree (no always-on file present)", treeDir)
	}
	srcTree, rejected, err := tree.ReadTree(surf, treeDir)
	if err != nil {
		return substrate.Install{}, err
	}
	if len(rejected) > 0 {
		slices.Sort(rejected)
		return substrate.Install{}, fmt.Errorf("agy: tree contains off-surface files: %s", strings.Join(rejected, ", "))
	}

	staged, err := os.MkdirTemp("", "adapt-agy-")
	if err != nil {
		return substrate.Install{}, err
	}
	cleanupOnErr := true
	defer func() {
		if cleanupOnErr {
			_ = os.RemoveAll(staged) // Remove partial staging dir on Materialise failure.
		}
	}()

	// Collect top-level helper scripts, pre-compile Go scripts into `.agents/bin/`,
	// and map non-always-on surface files to live workspace paths.
	var scripts []string
	compiledBins := make(map[string]string) // treeRel -> `.agents/`-relative bin path (`./bin/<name>`)
	var rawHooks string
	hasHooks := false

	keys := make([]string, 0, len(srcTree))
	for k := range srcTree {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	alwaysOnSet := make(map[string]struct{}, len(surf.AlwaysOn))
	for _, ao := range surf.AlwaysOn {
		alwaysOnSet[ao] = struct{}{}
	}
	stagedPaths := make(map[string]struct{}, len(keys))

	for _, rel := range keys {
		if _, isAO := alwaysOnSet[rel]; isAO {
			continue
		}
		var dstRel string
		perm := os.FileMode(0o644)
		switch {
		case strings.HasPrefix(rel, "skills/"):
			dstRel = ".agents/" + rel
			if strings.HasSuffix(rel, ".sh") {
				perm = 0o755
			}
		case strings.HasPrefix(rel, "agents/"):
			dstRel = ".agents/" + rel
		case strings.HasPrefix(rel, "scripts/"):
			if strings.HasSuffix(rel, ".go") {
				// Keep raw .go helper sources under `.agents/scripts_src/` (dot-prefixed) so
				// `go test ./...` / `go vet ./...` in the target repo never collides with harness scripts.
				dstRel = ".agents/scripts_src/" + rel
			} else {
				dstRel = rel
			}
			if strings.HasSuffix(rel, ".sh") {
				perm = 0o755
			}
		case rel == "hooks.json":
			rawHooks = srcTree[rel]
			hasHooks = true
			continue // written after compiledBins is populated so Go hook commands are rewritten
		default:
			return substrate.Install{}, fmt.Errorf("agy: unmapped editable path %q", rel)
		}
		dstPath := filepath.Join(staged, filepath.FromSlash(dstRel))
		if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
			return substrate.Install{}, err
		}
		if err := os.WriteFile(dstPath, []byte(srcTree[rel]), perm); err != nil {
			return substrate.Install{}, err
		}
		stagedPaths[dstRel] = struct{}{}

		// Pre-compile any `.go` helper or skill script into `.agents/bin/<safeName>`.
		isTopGo := strings.HasPrefix(rel, "scripts/") && strings.HasSuffix(rel, ".go")
		isSkillGo := strings.HasPrefix(rel, "skills/") && strings.Contains(rel, "/scripts/") && strings.HasSuffix(rel, ".go")
		if isTopGo || isSkillGo {
			binName := compiledScriptBinName(rel)
			binDest := filepath.Join(staged, ".agents", "bin", binName)
			if err := os.MkdirAll(filepath.Dir(binDest), 0o755); err != nil {
				return substrate.Install{}, err
			}
			if err := tree.CompileGoScript(context.Background(), s.opts.GoBin, rel, srcTree[rel], binDest); err != nil {
				return substrate.Install{}, fmt.Errorf("agy: pre-compile %s: %w", rel, err)
			}
			if err := os.Chmod(binDest, 0o755); err != nil {
				return substrate.Install{}, err
			}
			compiledBins[rel] = "./bin/" + binName
			stagedPaths[".agents/bin/"+binName] = struct{}{}
			if isTopGo {
				scripts = append(scripts, fmt.Sprintf("%s (pre-compiled at `.agents/bin/%s`)", filepath.Base(rel), binName))
			}
		} else if strings.HasPrefix(rel, "scripts/") {
			scripts = append(scripts, filepath.Base(rel))
		}
	}

	if hasHooks {
		finalHooks, rErr := tree.RewriteAgyHookCommands(rawHooks, compiledBins)
		if rErr != nil {
			return substrate.Install{}, fmt.Errorf("agy: rewrite hooks.json: %w", rErr)
		}
		dstPath := filepath.Join(staged, ".agents", "hooks.json")
		if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
			return substrate.Install{}, err
		}
		if err := os.WriteFile(dstPath, []byte(finalHooks), 0o644); err != nil {
			return substrate.Install{}, err
		}
		stagedPaths[".agents/hooks.json"] = struct{}{}
	}

	// Stage benchmark-supplied `file:<rel>` integration files without allowing overwrites
	// of reserved harness paths (`GEMINI.md`, `.agents/*`, `scripts/*`, `.git/*`).
	extras := map[string]string{"install_mode": bs.InstallMode}
	for k, v := range renderCtx {
		if after, ok := strings.CutPrefix(k, "file:"); ok {
			norm, nErr := tree.NormalizeRel(after)
			if nErr != nil {
				return substrate.Install{}, fmt.Errorf("agy: invalid renderCtx %q: %w", k, nErr)
			}
			if isReservedStagedPath(norm) {
				return substrate.Install{}, fmt.Errorf("agy: renderCtx %q targets reserved harness surface path %q", k, norm)
			}
			if _, exists := stagedPaths[norm]; exists {
				return substrate.Install{}, fmt.Errorf("agy: renderCtx %q collides with staged path %q", k, norm)
			}
			p := filepath.Join(staged, filepath.FromSlash(norm))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return substrate.Install{}, err
			}
			if err := os.WriteFile(p, []byte(v), 0o644); err != nil {
				return substrate.Install{}, err
			}
			stagedPaths[norm] = struct{}{}
		} else {
			extras[k] = v
		}
	}

	composed := composeGeminiMD(surf, srcTree, scripts, renderCtx)
	if len(composed) > ComposedGeminiMaxBytes {
		return substrate.Install{}, fmt.Errorf(
			"agy: composed GEMINI.md is %d bytes, exceeding Antigravity's %d-byte rule cap",
			len(composed), ComposedGeminiMaxBytes,
		)
	}
	if err := os.WriteFile(filepath.Join(staged, "GEMINI.md"), []byte(composed), 0o644); err != nil {
		return substrate.Install{}, err
	}

	fp, err := runmark.Fingerprint(treeDir)
	if err != nil {
		return substrate.Install{}, err
	}
	cleanupOnErr = false
	return substrate.Install{
		StagingDir:  staged,
		Fingerprint: fp,
		Extras:      extras,
	}, nil
}

func composeGeminiMD(
	surf tree.SurfaceSpec,
	srcTree tree.Tree,
	scripts []string,
	renderCtx map[string]string,
) string {
	var parts []string
	for _, ao := range surf.AlwaysOn {
		raw := rxHTMLComment.ReplaceAllString(srcTree[ao], "")
		interpolated := rxTokenSlot.ReplaceAllStringFunc(raw, func(match string) string {
			sub := rxTokenSlot.FindStringSubmatch(match)
			if len(sub) == 2 && renderCtx != nil {
				if val, ok := renderCtx[sub[1]]; ok {
					return val
				}
			}
			return match
		})
		trimmed := strings.TrimSpace(interpolated)
		if trimmed != "" {
			parts = append(parts, trimmed)
		}
	}
	if len(scripts) > 0 {
		slices.Sort(scripts)
		parts = append(parts, fmt.Sprintf(
			"# Helper scripts\n\nAvailable at `scripts/`: %s\nRun shell scripts with `bash scripts/<name>.sh` and Go helpers via their pre-compiled binary in `.agents/bin/` (or `go run scripts/<name>.go`).",
			strings.Join(scripts, ", "),
		))
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "\n\n") + "\n"
}

// Execute delegates to the benchmark-configured `Launcher` when supplied.
func (s *Substrate) Execute(
	ctx context.Context,
	taskRef string,
	install substrate.Install,
	runIDs []string,
	timeoutSec int,
) ([]string, error) {
	if s.opts.Launcher == nil {
		return nil, errors.New("agy: AgySubstrate.Execute requires a Launcher (or call RunRollout directly)")
	}
	return s.opts.Launcher(ctx, substrate.RunRequest{
		TaskRef:    taskRef,
		RunIDs:     slices.Clone(runIDs),
		TimeoutSec: timeoutSec,
	}, install)
}

// ReadTrajectory renders an `agy` transcript or stream file into the shared grammar.
func (s *Substrate) ReadTrajectory(streamPath string, obsTrunc, maxChars, argsTrunc int) (string, error) {
	return ReadTrajectory(streamPath, obsTrunc, maxChars, argsTrunc)
}

func compiledScriptBinName(rel string) string {
	trimmed := strings.TrimSuffix(rel, ".go")
	return strings.ReplaceAll(trimmed, "/", "__")
}

func isReservedStagedPath(norm string) bool {
	return norm == "GEMINI.md" ||
		norm == ".agents" || strings.HasPrefix(norm, ".agents/") ||
		norm == "scripts" || strings.HasPrefix(norm, "scripts/") ||
		norm == ".git" || strings.HasPrefix(norm, ".git/")
}

// FenceOptions configures the global `$HOME/.gemini/config/hooks.json`
// `harness2-tool-fence` `PreToolUse` enforcement and post-hoc transcript audit.
type FenceOptions = fence.Options

// IsToolDenied reports whether `toolName` is prohibited under opts.
func IsToolDenied(toolName string, opts FenceOptions) bool {
	return fence.IsToolDenied(toolName, opts)
}

// InstallGlobalToolFence installs the pure-Go PreToolUse tool-fence hook (`h2go _fence`)
// and `<isolatedHome>/.gemini/config/hooks.json` under reserved name `"harness2-tool-fence"` (§2.5).
func InstallGlobalToolFence(isolatedHome string, opts FenceOptions) error {
	return fence.InstallGlobalToolFence(isolatedHome, opts)
}

// AuditRolloutTranscripts inspects all root and child `transcript_full.jsonl`
// logs in `isolatedHome`, summing token usage, verifying `PLANNER_RESPONSE.model`,
// rejecting fatal `ERROR_MESSAGE` records, and verifying that no denied tool
// slipped past a fail-open `PreToolUse` hook (`spec/agy-cli.lock.md` §5.1).
func AuditRolloutTranscripts(
	isolatedHome string,
	rootConvID string,
	expectedModel string,
	opts FenceOptions,
) (rootTranscriptPath string, usage ledger.Usage, err error) {
	txAudit, txErr := proposer.InspectIsolatedTranscripts(isolatedHome, expectedModel, opts.EnforceModelMatch)
	usage = txAudit.Tokens
	if txErr != nil {
		return "", usage, txErr
	}

	pattern := filepath.Join(isolatedHome, ".gemini", "antigravity-cli", "brain", "*", ".system_generated", "logs", "transcript_full.jsonl")
	matches, gErr := filepath.Glob(pattern)
	if gErr != nil {
		return "", usage, fmt.Errorf("glob rollout transcripts: %w", gErr)
	}
	slices.Sort(matches)
	if len(matches) == 0 {
		return "", usage, nil
	}

	// Select root conversation transcript (or first transcript when rootConvID is empty).
	rootTranscriptPath = matches[0]
	for _, p := range matches {
		if rootConvID != "" && strings.Contains(filepath.ToSlash(p), "/brain/"+rootConvID+"/") {
			rootTranscriptPath = p
		}
		if fErr := fence.VerifyTranscriptFence(p, opts); fErr != nil {
			return rootTranscriptPath, usage, fErr
		}
	}
	return rootTranscriptPath, usage, nil
}

// RolloutSpec describes a single isolated solver rollout executed via `RunRollout`.
type RolloutSpec struct {
	RunID            string
	Prompt           string
	BundlePath       string // Standalone git bundle used to initialize the isolated workspace.
	BundleRef        string // Optional bundle ref (defaults to refs/heads/base / HEAD / first head).
	WorkspaceSeedDir string // Optional flat seed directory when BundlePath is empty.
	LeakGlobs        []string
	Install          substrate.Install
	RunDir           string
	TimeoutSec       int
	AllowSubagents   bool
	AllowWeb         bool
	ExtraDenyTools   []string
	HarvestGit       bool   // Harvest patch.diff, changed_files.json, and result.bundle (auto-enabled when BundlePath != "").
	GoCacheDir       string // Optional shared GOCACHE directory (concurrency-safe).
	GoModCacheDir    string // Optional shared GOMODCACHE directory for offline builds.
	GoProxyOff       bool   // Set GOPROXY=off inside rollout for reproducible offline builds.
	MarkOnSuccess    bool
	InputsFP         string
}

// RolloutResult summarizes one finished `RunRollout` invocation.
type RolloutResult struct {
	RunDir           string
	WorkspaceDir     string
	TrajectoryPath   string
	BaseSHA          string
	PatchPath        string
	FormatPatchPath  string
	ResultBundlePath string
	ChangedFiles     []string
	HasChanges       bool
	ExitCode         int
	Status           string
	Usage            ledger.Usage
	OK               bool
	Error            string
}

// RunRollout stages an isolated `.git`-bounded workspace and `HOME`, runs
// `agy -p ... --output-format stream-json`, copies `trajectory.full.jsonl` and
// `trajectory.stream.jsonl` into `spec.RunDir`, audits the tool fence and model
// match, and retries up to `MaxRetries` on transient failure (§2.2 & §2.5).
func (s *Substrate) RunRollout(ctx context.Context, rs RolloutSpec) (RolloutResult, error) {
	if err := os.MkdirAll(rs.RunDir, 0o755); err != nil {
		return RolloutResult{}, err
	}
	wallSec := rs.TimeoutSec
	if wallSec <= 0 {
		wallSec = 1800
	}
	fenceOpts := FenceOptions{
		AllowSubagents:    rs.AllowSubagents,
		AllowWeb:          rs.AllowWeb || s.opts.AllowWeb,
		Sandbox:           s.opts.Sandbox,
		ExtraDenyTools:    rs.ExtraDenyTools,
		EnforceModelMatch: s.opts.EnforceModelMatch,
		FenceBin:          s.opts.FenceBin,
	}

	var last RolloutResult
	tries := max(1, s.opts.MaxRetries)

	for attempt := 1; attempt <= tries; attempt++ {
		if ctx.Err() != nil {
			return last, ctx.Err()
		}
		if s.opts.OnSession != nil {
			if qErr := s.opts.OnSession(ctx); qErr != nil {
				return RolloutResult{RunDir: rs.RunDir, Error: qErr.Error()}, qErr
			}
		}
		last = s.runRolloutAttempt(ctx, rs, wallSec, fenceOpts)
		if last.OK {
			if rs.MarkOnSuccess {
				_, _ = runmark.MarkComplete(rs.RunDir, rs.RunID, runmark.Options{ // Best-effort completion marker after verified rollout.
					HasInputs: rs.InputsFP != "",
					Inputs:    rs.InputsFP,
					Extra:     map[string]any{"harness": rs.Install.Fingerprint},
				})
			}
			return last, nil
		}
		// Never mark or retry past a hard wall timeout or silent model/fence violation.
		if strings.Contains(last.Error, "timeout") ||
			strings.Contains(last.Error, "silent model fallback") ||
			strings.Contains(last.Error, "tool-fence violation") {
			return last, errors.New(last.Error)
		}
	}
	return last, errors.New(last.Error)
}

func (s *Substrate) runRolloutAttempt(
	ctx context.Context,
	rs RolloutSpec,
	wallSec int,
	fenceOpts FenceOptions,
) RolloutResult {
	// Clear any stale artifacts in RunDir from an earlier retry attempt or partial run.
	_ = os.Remove(filepath.Join(rs.RunDir, "trajectory.full.jsonl"))
	_ = os.Remove(filepath.Join(rs.RunDir, "trajectory.stream.jsonl"))
	_ = os.Remove(filepath.Join(rs.RunDir, "patch.diff"))
	_ = os.Remove(filepath.Join(rs.RunDir, "format.patch"))
	_ = os.Remove(filepath.Join(rs.RunDir, "changed_files.json"))
	_ = os.Remove(filepath.Join(rs.RunDir, "result.bundle"))
	_ = os.RemoveAll(filepath.Join(rs.RunDir, "changed"))
	_ = os.RemoveAll(filepath.Join(rs.RunDir, "output"))

	sessionRoot, err := os.MkdirTemp("", "harness2-agy-roll-")
	if err != nil {
		return RolloutResult{RunDir: rs.RunDir, Error: err.Error()}
	}
	if !s.opts.KeepSessions {
		defer func() {
			_ = os.RemoveAll(sessionRoot) // Destroy isolated HOME, TMPDIR, and workspace unless KeepSessions is enabled.
		}()
	}

	wsDir := filepath.Join(sessionRoot, "ws")
	isolatedHome := filepath.Join(sessionRoot, "home")
	tmpSub := filepath.Join(sessionRoot, "tmp")
	goCache := rs.GoCacheDir
	if goCache == "" {
		goCache = filepath.Join(sessionRoot, "gocache")
	}
	goModCache := rs.GoModCacheDir
	if goModCache == "" {
		goModCache = detectHostGoEnv("GOMODCACHE")
	}
	goPath := detectHostGoEnv("GOPATH")

	initDirs := []string{
		wsDir,
		isolatedHome,
		tmpSub,
		goCache,
	}
	if rs.BundlePath == "" {
		initDirs = append(initDirs, filepath.Join(wsDir, ".git"), filepath.Join(wsDir, "output"))
	}
	for _, d := range initDirs {
		if mkErr := os.MkdirAll(d, 0o755); mkErr != nil {
			return RolloutResult{RunDir: rs.RunDir, Error: mkErr.Error()}
		}
	}

	if err := proposer.CopyOAuthToken(s.opts.OAuthTokenPath, isolatedHome, s.opts.RequireOAuth); err != nil {
		return RolloutResult{RunDir: rs.RunDir, Error: err.Error()}
	}
	if err := InstallGlobalToolFence(isolatedHome, fenceOpts); err != nil {
		return RolloutResult{RunDir: rs.RunDir, Error: err.Error()}
	}
	if err := InstallRolloutMCPsWithCine(isolatedHome, wsDir, s.opts.SpannerCG, s.opts.Gopls, s.opts.CineMCP, goCache, goModCache, goPath, rs.GoProxyOff); err != nil {
		return RolloutResult{RunDir: rs.RunDir, Error: err.Error()}
	}

	// Initialize workspace from standalone git bundle (preferred) or flat seed directory.
	var baseSHA string
	if rs.BundlePath != "" {
		sha, bErr := UnpackBundle(ctx, rs.BundlePath, rs.BundleRef, wsDir)
		if bErr != nil {
			return RolloutResult{RunDir: rs.RunDir, Error: bErr.Error()}
		}
		baseSHA = sha
		if err := evidence.AssertNoLeakPaths(wsDir, rs.LeakGlobs); err != nil {
			return RolloutResult{RunDir: rs.RunDir, Error: err.Error()}
		}
		if err := HideHarnessOverlay(wsDir, nil); err != nil {
			return RolloutResult{RunDir: rs.RunDir, Error: err.Error()}
		}
	} else if rs.WorkspaceSeedDir != "" {
		if err := copySeedFiltered(rs.WorkspaceSeedDir, wsDir, rs.LeakGlobs); err != nil {
			return RolloutResult{RunDir: rs.RunDir, Error: err.Error()}
		}
		if err := evidence.AssertNoLeakPaths(wsDir, rs.LeakGlobs); err != nil {
			return RolloutResult{RunDir: rs.RunDir, Error: err.Error()}
		}
	}
	if rs.Install.StagingDir != "" {
		if err := fsx.CopyTree(rs.Install.StagingDir, wsDir, nil); err != nil {
			return RolloutResult{RunDir: rs.RunDir, Error: err.Error()}
		}
	}
	if err := SeedWorkspaceSpannerCG(wsDir, s.opts.SpannerCG); err != nil {
		return RolloutResult{RunDir: rs.RunDir, Error: err.Error()}
	}

	args := []string{
		"-p", rs.Prompt,
		"--output-format", "stream-json",
		"--model", s.opts.SolverModel,
		"--dangerously-skip-permissions",
		"--print-timeout", fmt.Sprintf("%ds", wallSec),
	}
	if s.opts.Sandbox {
		args = append(args, "--sandbox")
	}

	res, acquireErr, execErr := s.execBounded(ctx, procx.Spec{
		Bin:     s.opts.AgyBin,
		Args:    args,
		Dir:     wsDir,
		Env:     rolloutEnv(s.opts.SolverModel, isolatedHome, tmpSub, goCache, goModCache, goPath, rs.GoProxyOff, s.opts.SpannerCG),
		Timeout: time.Duration(wallSec+600) * time.Second,
	})
	if acquireErr != nil {
		return RolloutResult{RunDir: rs.RunDir, Error: acquireErr.Error()}
	}

	streamPath := filepath.Join(rs.RunDir, "trajectory.stream.jsonl")
	_ = fsx.AtomicWrite(streamPath, []byte(res.Stdout), 0o644) // Persist raw NDJSON stream for debugging/fallback.

	convID, status, resErrStr, topUsage := parseStreamResult(res.Stdout)
	rootTxPath, txUsage, auditErr := AuditRolloutTranscripts(isolatedHome, convID, s.opts.SolverModel, fenceOpts)
	usage := topUsage
	if rootTxPath != "" {
		usage = txUsage
		if topUsage.ThinkingTokens > usage.ThinkingTokens {
			usage.ThinkingTokens = topUsage.ThinkingTokens
		}
	}

	fullDest := filepath.Join(rs.RunDir, "trajectory.full.jsonl")
	trajPath := streamPath
	if rootTxPath != "" {
		if rawTx, rErr := os.ReadFile(rootTxPath); rErr == nil {
			_ = fsx.AtomicWrite(fullDest, rawTx, 0o644) // Copy root full transcript into runDir.
			trajPath = fullDest
		}
	}
	if acts, uErr := ExtractComponentUsageFromIsolatedHome(isolatedHome, trajPath); uErr == nil {
		_ = WriteRolloutComponentUsage(rs.RunDir, RolloutComponentUsage{
			HarnessFP:   rs.Install.Fingerprint,
			Source:      "isolated_transcripts",
			Activations: acts,
		})
	}

	var failReason string
	switch {
	case res.TimedOut:
		failReason = fmt.Sprintf("timeout after %ds", wallSec)
	case auditErr != nil:
		failReason = auditErr.Error()
	case status != "SUCCESS":
		if status == "" {
			failReason = "missing result status in stream-json output"
		} else {
			failReason = fmt.Sprintf("status=%s: %s", status, resErrStr)
		}
	case res.ExitCode != 0:
		failReason = fmt.Sprintf("exited with code %d: %s", res.ExitCode, strings.TrimSpace(res.Stderr))
	case execErr != nil:
		failReason = execErr.Error()
	}

	if failReason != "" {
		appendRunnerExit(trajPath, failReason)
		return RolloutResult{
			RunDir:         rs.RunDir,
			WorkspaceDir:   wsDir,
			TrajectoryPath: trajPath,
			ExitCode:       res.ExitCode,
			Status:         status,
			Usage:          usage,
			OK:             false,
			Error:          failReason,
		}
	}

	outRes := RolloutResult{
		RunDir:         rs.RunDir,
		WorkspaceDir:   wsDir,
		TrajectoryPath: trajPath,
		ExitCode:       0,
		Status:         "SUCCESS",
		Usage:          usage,
		OK:             true,
	}

	if (rs.HarvestGit || rs.BundlePath != "") && baseSHA != "" {
		harvest, hErr := HarvestGitDeliverables(ctx, wsDir, baseSHA, rs.RunDir)
		if hErr != nil {
			outRes.OK = false
			outRes.Error = fmt.Sprintf("harvest git deliverables: %v", hErr)
			return outRes
		}
		outRes.BaseSHA = harvest.BaseSHA
		outRes.PatchPath = harvest.PatchPath
		outRes.FormatPatchPath = harvest.FormatPatchPath
		outRes.ResultBundlePath = harvest.ResultBundlePath
		outRes.HasChanges = harvest.HasChanges
		for _, cf := range harvest.Files {
			outRes.ChangedFiles = append(outRes.ChangedFiles, cf.Path)
		}
	} else {
		// Legacy directory-based artifact harvest when BundlePath is unset.
		wsOut := filepath.Join(wsDir, "output")
		if entries, rErr := os.ReadDir(wsOut); rErr == nil && len(entries) > 0 {
			_ = fsx.CopyTree(wsOut, filepath.Join(rs.RunDir, "output"), nil)
		}
	}

	return outRes
}

// Preflight verifies `agy --version`, OAuth token presence, `agy models`
// membership, and `agy usage --json` weekly quota availability (§2.2).
func (s *Substrate) Preflight(ctx context.Context) error {
	verRes, err := procx.Run(ctx, procx.Spec{
		Bin:     s.opts.AgyBin,
		Args:    []string{"--version"},
		Env:     config.ScrubEnv(nil),
		Timeout: 10 * time.Second,
	})
	if err != nil || verRes.ExitCode != 0 {
		return fmt.Errorf("agy preflight: %s --version failed (%v); ensure agy is on PATH", s.opts.AgyBin, err)
	}
	verOut := strings.TrimSpace(verRes.Stdout)
	if !matchesPinnedSemver(verOut) {
		return fmt.Errorf("agy preflight: version %q does not match supported 1.5.%d+ (1.x) series", verOut, PinnedMinPatch)
	}

	if s.opts.RequireOAuth {
		if s.opts.OAuthTokenPath == "" {
			return errors.New("agy preflight: OAuth token path not configured; run `agy login`")
		}
		if _, stErr := os.Stat(s.opts.OAuthTokenPath); stErr != nil {
			return fmt.Errorf("agy preflight: missing OAuth token at %s; run `agy login`", s.opts.OAuthTokenPath)
		}
	}

	modRes, err := procx.Run(ctx, procx.Spec{
		Bin:     s.opts.AgyBin,
		Args:    []string{"models"},
		Env:     config.ScrubEnv(nil),
		Timeout: 15 * time.Second,
	})
	if err != nil || modRes.ExitCode != 0 {
		return fmt.Errorf("agy preflight: `%s models` failed (exit %d): %s", s.opts.AgyBin, modRes.ExitCode, strings.TrimSpace(modRes.Stderr))
	}
	knownModels := parseModelsOutput(modRes.Stdout)
	reqModels := append([]string{s.opts.SolverModel}, s.opts.RequiredModels...)
	for _, m := range reqModels {
		if m == "" {
			continue
		}
		if _, ok := knownModels[m]; !ok {
			return fmt.Errorf("agy preflight: model %q is not listed by `%s models`", m, s.opts.AgyBin)
		}
	}

	if s.opts.Gopls.Enabled {
		if _, gErr := ResolveGoplsBin(s.opts.Gopls.Bin); gErr != nil {
			return fmt.Errorf("agy preflight: %w", gErr)
		}
	}
	if s.opts.SpannerCG.Enabled {
		if _, spErr := ResolveSpannerCGBin(s.opts.SpannerCG.Bin); spErr != nil {
			return fmt.Errorf("agy preflight: %w", spErr)
		}
	}

	mon := quota.NewMonitor(quota.MonitorOptions{
		AgyBin:              s.opts.AgyBin,
		Models:              reqModels,
		FiveHourMinFraction: quota.DefaultFiveHourMinFraction,
		WeeklyMinFraction:   quota.DefaultWeeklyMinFraction,
	})
	if err := mon.Check(ctx); err != nil {
		return fmt.Errorf("agy preflight: %w", err)
	}
	return nil
}

func (s *Substrate) execBounded(ctx context.Context, ps procx.Spec) (procx.Result, error, error) {
	if err := s.sem.Acquire(ctx, 1); err != nil {
		return procx.Result{}, err, nil
	}
	defer s.sem.Release(1)
	res, execErr := procx.Run(ctx, ps)
	return res, nil, execErr
}

func matchesPinnedSemver(verOut string) bool {
	for _, field := range strings.Fields(verOut) {
		tok := strings.Trim(field, "(),;[]\"'")
		tok = strings.TrimPrefix(tok, "v")
		parts := strings.Split(tok, ".")
		if len(parts) < 3 {
			continue
		}
		maj, err1 := strconv.Atoi(parts[0])
		minVer, err2 := strconv.Atoi(parts[1])
		patchStr := parts[2]
		for idx := 0; idx < len(patchStr); idx++ {
			if patchStr[idx] < '0' || patchStr[idx] > '9' {
				patchStr = patchStr[:idx]
				break
			}
		}
		patch, err3 := strconv.Atoi(patchStr)
		if err1 == nil && err2 == nil && err3 == nil {
			if maj == 1 && (minVer > 5 || (minVer == 5 && patch >= PinnedMinPatch)) {
				return true
			}
		}
	}
	return false
}

func parseModelsOutput(out string) map[string]struct{} {
	known := make(map[string]struct{})
	for _, line := range strings.Split(out, "\n") {
		ln := strings.TrimSpace(line)
		if ln == "" {
			continue
		}
		slug, _, _ := strings.Cut(ln, "\t")
		slug, _, _ = strings.Cut(strings.TrimSpace(slug), " ")
		if slug != "" {
			known[slug] = struct{}{}
		}
	}
	return known
}

func copySeedFiltered(src, dst string, leakGlobs []string) error {
	rels, err := fsx.WalkFiles(src, nil)
	if err != nil {
		return err
	}
	for _, rel := range rels {
		if evidence.MatchesLeakGlob(rel, leakGlobs) {
			continue
		}
		data, rErr := os.ReadFile(filepath.Join(src, filepath.FromSlash(rel)))
		if rErr != nil {
			return rErr
		}
		target := filepath.Join(dst, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func detectHostGoEnv(key string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	res, err := procx.Run(context.Background(), procx.Spec{
		Bin:     "go",
		Args:    []string{"env", key},
		Timeout: 5 * time.Second,
	})
	if err != nil || res.ExitCode != 0 {
		return ""
	}
	return strings.TrimSpace(res.Stdout)
}

func rolloutEnv(model, home, tmpDir, goCache, goModCache, goPath string, goProxyOff bool, spannerCG SpannerCGOptions) []string {
	base := config.ScrubEnv(nil, config.ProviderKeys(model)...)
	overrides := map[string]string{
		"HOME":            home,
		"TMPDIR":          tmpDir,
		"XDG_CONFIG_HOME": filepath.Join(home, ".config"),
		"XDG_CACHE_HOME":  filepath.Join(home, ".cache"),
		"GOCACHE":         goCache,
		"NO_COLOR":        "1",
	}
	if goModCache != "" {
		overrides["GOMODCACHE"] = goModCache
	}
	if goPath != "" {
		overrides["GOPATH"] = goPath
	}
	if goProxyOff {
		overrides["GOPROXY"] = "off"
	}
	if spannerCG.Enabled {
		backend := strings.ToLower(strings.TrimSpace(spannerCG.Backend))
		if backend == "" {
			backend = "sqlite"
		}
		if backend != "sqlite" {
			overrides["SPANNERCG_SPANNER_BACKEND"] = backend
			if ep := strings.TrimSpace(spannerCG.Endpoint); ep != "" {
				overrides["SPANNERCG_SPANNER_ENDPOINT"] = ep
			} else if backend == "omni" {
				overrides["SPANNERCG_SPANNER_ENDPOINT"] = "127.0.0.1:15000"
			}
		}
	}
	out := make([]string, 0, len(base)+len(overrides))
	stripRemoteSpanner := !spannerCG.Enabled || strings.ToLower(strings.TrimSpace(spannerCG.Backend)) == "" || strings.ToLower(strings.TrimSpace(spannerCG.Backend)) == "sqlite"
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if stripRemoteSpanner && strings.HasPrefix(k, "SPANNERCG_") {
			continue
		}
		if _, replaced := overrides[k]; !replaced {
			out = append(out, kv)
		}
	}
	keys := make([]string, 0, len(overrides))
	for k := range overrides {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		out = append(out, k+"="+overrides[k])
	}
	return out
}

func parseStreamResult(stdout string) (convID, status, errStr string, usage ledger.Usage) {
	for _, line := range strings.Split(stdout, "\n") {
		ln := strings.TrimSpace(line)
		if !strings.HasPrefix(ln, "{") {
			continue
		}
		var ev map[string]any
		if json.Unmarshal([]byte(ln), &ev) != nil {
			continue
		}
		if cid, ok := ev["conversation_id"].(string); ok && cid != "" {
			convID = cid
		}
		resObj := ev
		if wrapped, ok := ev["result"].(map[string]any); ok {
			resObj = wrapped
		}
		if cid, ok := resObj["conversation_id"].(string); ok && cid != "" {
			convID = cid
		}
		if st, ok := resObj["status"].(string); ok && st != "" {
			status = st
		}
		if e, ok := resObj["error"].(string); ok && e != "" {
			errStr = e
		}
		if u, ok := resObj["usage"].(map[string]any); ok {
			inT, _ := floatField(u, "input_tokens")
			outT, _ := floatField(u, "output_tokens")
			thT, _ := floatField(u, "thinking_tokens")
			caT, _ := floatField(u, "cache_read_tokens")
			usage = ledger.Usage{
				InputTokens:     int(inT),
				OutputTokens:    int(outT),
				ThinkingTokens:  int(thT),
				CacheReadTokens: int(caT),
			}
		}
	}
	return convID, status, errStr, usage
}

func appendRunnerExit(trajPath, reason string) {
	rec, err := json.Marshal(map[string]string{"runner_exit": reason})
	if err != nil {
		return
	}
	f, err := os.OpenFile(trajPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	_, _ = f.Write(append(rec, '\n')) // Best-effort synthetic RunnerExit trailer.
	_ = f.Close()
}
