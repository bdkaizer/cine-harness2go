package vmworker

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/fsx"
)

// Default GemVM bootstrap paths and pinned tool versions.
const (
	BootRev                    = "v4.0-h2go-pure"
	DefaultBinDir              = "/tmp/h2go/bin"
	DefaultRuntimeDir          = "/tmp/spannercg-runtime"
	DefaultSCIPDir             = "/tmp/cine-scip"
	DefaultZ3Dir               = "/tmp/z3-4.16.0"
	DefaultGolangciLintVersion = "v2.15.0"
	DefaultGoplsVersion        = "v0.25.0"

	bootUserAgent           = "Mozilla/5.0 (compatible; Google-Agent; +https://developers.google.com/crawling/docs/crawlers-fetchers/google-agent)"
	golangciLintV2150SHA256 = "9b7fe6a6bf6334b98decf8d86b11415ea7889afdabdd1959fdce23af2a9ebcea"
)

// BootOptions configures [Boot] (`h2go vm boot`).
type BootOptions struct {
	ReposDir            string
	Bundles             []string
	SCIPDir             string
	SCIPTars            []string
	ReposFilter         []string
	BinDir              string
	RuntimeDir          string
	RuntimeTar          string
	GraphDir            string
	BundlesDir          string // staging dir for extracted *.bundle + manifest.json (default /tmp/cine-bundles)
	StagingReposDir     string // staging dir for cloned repos (default /tmp/cine-gemvm-repos)
	PerRepo             bool
	Refresh             bool
	Force               bool
	NodeVersion         string
	GolangciLintVersion string
	GoplsVersion        string
	Z3Dir               string
	SkipGolangciLint    bool
	SkipGopls           bool
	SkipZ3              bool
	SkipNode            bool // skip Node/SpannerCG install & indexing (for offline/unit tests)
	Out                 io.Writer
	ErrOut              io.Writer
	HTTPClient          *http.Client // optional test override
	NodeDistBaseURL     string       // optional test override (default https://nodejs.org/dist)
	GolangciBaseURL     string       // optional test override (default https://github.com/golangci/golangci-lint/releases/download)
}

// BootResult summarizes one completed `h2go vm boot` invocation.
type BootResult struct {
	BinDir      string   `json:"bin_dir"`
	GraphDir    string   `json:"graph_dir,omitempty"`
	Repos       []string `json:"repos"`
	WarmHit     bool     `json:"warm_hit"`
	ElapsedSec  int      `json:"elapsed_sec"`
	BootLogPath string   `json:"boot_log_path"`
	EventsPath  string   `json:"events_path"`
	Z3Bin       string   `json:"z3_bin,omitempty"`
	Warnings    []string `json:"warnings,omitempty"`
}

type bootLogger struct {
	mu       sync.Mutex
	out      io.Writer
	errOut   io.Writer
	logPath  string
	stateDir string
	warnings []string
}

func (l *bootLogger) info(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.out != nil {
		_, _ = fmt.Fprintf(l.out, "[h2go-gemvm] %s\n", msg)
	}
	l.appendLogLine("INFO", msg)
}

func (l *bootLogger) warn(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	l.mu.Lock()
	l.warnings = append(l.warnings, msg)
	if l.errOut != nil {
		_, _ = fmt.Fprintf(l.errOut, "[h2go-gemvm] WARN: %s\n", msg)
	}
	l.appendLogLine("WARN", msg)
	l.mu.Unlock()
	_ = AppendBootEvent(l.stateDir, AuditEvent{
		Host:   "gemvm",
		Event:  "BOOT_WARN",
		Fields: []AuditKV{{Key: "msg", Value: msg}},
	})
}

func (l *bootLogger) errLine(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.errOut != nil {
		_, _ = fmt.Fprintf(l.errOut, "[h2go-gemvm] ERROR: %s\n", msg)
	}
	l.appendLogLine("ERROR", msg)
}

func (l *bootLogger) appendLogLine(level, msg string) {
	if l.logPath == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(l.logPath), 0o755)
	f, err := os.OpenFile(l.logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(f, "%s [%s] %s\n", time.Now().UTC().Format(time.RFC3339), level, msg)
	_ = f.Close()
}

func (l *bootLogger) event(ev string, fields ...AuditKV) {
	_ = AppendBootEvent(l.stateDir, AuditEvent{
		Host:   "gemvm",
		Event:  ev,
		Fields: fields,
	})
}

func (l *bootLogger) snapshotWarnings() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.warnings...)
}

// Boot executes the complete Gemini Sandbox VM toolchain bootstrap in pure Go:
// warm-boot stamp check, parallel Stage 1 (Node 22 + SpannerCG, golangci-lint,
// gopls, plus concurrent archive extraction & git cloning), unified shadow
// SpannerCG indexing, `convergence-queue` compilation, offline private
// `github.com/bdkaizer/*` GOMODCACHE hydration, pinned Z3 4.16.0 provisioning,
// and thin `/tmp/h2go/bin/{h2go-vm,cg-explore,gopls-mcp}` shims.
func Boot(ctx context.Context, opts BootOptions) (BootResult, error) {
	startTime := time.Now()
	cfg := normalizeBootOptions(opts)

	stateRoot := filepath.Dir(cfg.BinDir)
	stateDir := filepath.Join(stateRoot, "state")
	bootLogPath := filepath.Join(stateRoot, "boot.log")
	eventsPath := BootEventsLogPath(stateDir)
	stampPath := filepath.Join(stateRoot, ".boot-stamp")

	if err := os.MkdirAll(cfg.BinDir, 0o755); err != nil {
		return BootResult{}, fmt.Errorf("vmworker boot: create bin dir: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(cfg.RuntimeDir, "bin"), 0o755); err != nil {
		return BootResult{}, fmt.Errorf("vmworker boot: create runtime bin dir: %w", err)
	}
	if cfg.BinDir == DefaultBinDir {
		if _, err := os.Lstat("/tmp/cine-bin"); errors.Is(err, os.ErrNotExist) {
			_ = os.Symlink(DefaultBinDir, "/tmp/cine-bin")
		}
	}

	logger := &bootLogger{
		out:      cfg.Out,
		errOut:   cfg.ErrOut,
		logPath:  bootLogPath,
		stateDir: stateDir,
	}

	res := BootResult{
		BinDir:      cfg.BinDir,
		BootLogPath: bootLogPath,
		EventsPath:  eventsPath,
	}
	if !cfg.PerRepo {
		res.GraphDir = cfg.GraphDir
	}

	failBoot := func(err error) (BootResult, error) {
		elapsed := int(time.Since(startTime).Seconds())
		logger.errLine("%v", err)
		logger.event("BOOT_FAIL",
			AuditKV{Key: "elapsed_s", Value: strconv.Itoa(elapsed)},
			AuditKV{Key: "error", Value: err.Error()},
		)
		res.ElapsedSec = elapsed
		res.Warnings = logger.snapshotWarnings()
		return res, err
	}

	logger.event("BOOT_START",
		AuditKV{Key: "rev", Value: BootRev},
		AuditKV{Key: "bundles", Value: strconv.Itoa(len(cfg.Bundles))},
		AuditKV{Key: "scip_tars", Value: strconv.Itoa(len(cfg.SCIPTars))},
	)

	env := buildBootEnv(cfg)

	// Phase 1: Fast warm-boot check (<100ms when binary, archives, and flags are unchanged).
	stamp := computeBootStamp(cfg)
	if !cfg.Refresh && !cfg.Force && isWarmBootReady(cfg, stampPath, stamp) {
		elapsed := int(time.Since(startTime).Seconds())
		logger.info("GemVM toolchain warm-cached (<1s): %s", cfg.BinDir)
		logger.event("BOOT_WARM_HIT", AuditKV{Key: "elapsed_s", Value: strconv.Itoa(elapsed)})
		res.WarmHit = true
		res.ElapsedSec = elapsed
		res.Repos = discoverCachedRepoNames(cfg)
		res.Warnings = logger.snapshotWarnings()
		return res, nil
	}

	// Ensure binDir/h2go exists (symlink to current executable if invoked from outside binDir).
	ensureSelfBinaryInBinDir(cfg.BinDir)

	// Phase 2: Parallel Stage 1 — Node/SpannerCG, golangci-lint, gopls, AND archive hydration.
	stage1Start := time.Now()
	var (
		nodeErr    error
		glErr      error
		goplsErr   error
		extractErr error
		scipDir    = cfg.SCIPDir
		reposDir   = cfg.ReposDir
	)

	var wg sync.WaitGroup
	if !cfg.SkipNode {
		wg.Add(1)
		go func() {
			defer wg.Done()
			nodeErr = installNodeSpannerCG(ctx, cfg, env, logger)
		}()
	}
	if !cfg.SkipGolangciLint {
		wg.Add(1)
		go func() {
			defer wg.Done()
			glErr = installGolangciLint(ctx, cfg, env, logger)
		}()
	}
	if !cfg.SkipGopls {
		wg.Add(1)
		go func() {
			defer wg.Done()
			goplsErr = installGopls(ctx, cfg, env, logger)
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		scipDir, reposDir, extractErr = extractArchivesAndClone(ctx, cfg, env, logger)
	}()
	wg.Wait()

	stage1Elapsed := int(time.Since(stage1Start).Seconds())
	logger.event("BOOT_STAGE1",
		AuditKV{Key: "node_ok", Value: strconv.FormatBool(nodeErr == nil)},
		AuditKV{Key: "gl_ok", Value: strconv.FormatBool(glErr == nil)},
		AuditKV{Key: "gopls_ok", Value: strconv.FormatBool(goplsErr == nil)},
		AuditKV{Key: "elapsed_s", Value: strconv.Itoa(stage1Elapsed)},
	)
	if nodeErr != nil {
		return failBoot(fmt.Errorf("node/spannercg bootstrap failed: %w", nodeErr))
	}
	if glErr != nil {
		logger.warn("golangci-lint install failed (continuing): %v", glErr)
	}
	if goplsErr != nil {
		logger.warn("gopls install failed (continuing): %v", goplsErr)
	}
	if extractErr != nil {
		return failBoot(extractErr)
	}

	// Refresh PATH with newly installed Node & SpannerCG binaries.
	env = buildBootEnv(cfg)

	if reposDir == "" || !isDir(reposDir) {
		return failBoot(errors.New("provide --repos-dir <dir> (with hydrated repos) or --bundle <cine-workspace.tar.gz>"))
	}

	repoPaths := collectBootRepos(cfg.StagingReposDir, reposDir, cfg.ReposFilter)
	if len(repoPaths) == 0 {
		return failBoot(fmt.Errorf("no git repositories found in %s", reposDir))
	}
	repoNames := sortedMapKeys(repoPaths)
	res.Repos = repoNames

	// Phase 3: Install thin pure-Go shims in binDir (`h2go-vm`, `cg-explore`, `gopls-mcp`).
	if err := installBootShims(cfg); err != nil {
		return failBoot(fmt.Errorf("install bin shims: %w", err))
	}
	logger.info("Installed pure-Go shims in %s: h2go-vm, cg-explore, gopls-mcp", cfg.BinDir)

	// Phase 4: Run SpannerCG indexing + convergence-queue build + GOMODCACHE hydration + Z3 in parallel.
	var (
		indexErr error
		z3Bin    string
		z3Mu     sync.Mutex
		wg2      sync.WaitGroup
	)
	if !cfg.SkipNode {
		wg2.Add(1)
		go func() {
			defer wg2.Done()
			indexErr = indexSpannerCG(ctx, cfg, env, repoPaths, repoNames, scipDir, logger)
		}()
	}
	wg2.Add(1)
	go func() {
		defer wg2.Done()
		buildConvergenceQueue(ctx, cfg, env, repoPaths, logger)
	}()
	wg2.Add(1)
	go func() {
		defer wg2.Done()
		hydratePrivateGoModCache(ctx, env, repoPaths, repoNames, logger)
	}()
	if !cfg.SkipZ3 {
		wg2.Add(1)
		go func() {
			defer wg2.Done()
			if bin := provisionGoSMTZ3(ctx, cfg, env, repoPaths, logger); bin != "" {
				z3Mu.Lock()
				z3Bin = bin
				z3Mu.Unlock()
			}
		}()
	}
	wg2.Wait()
	if indexErr != nil {
		return failBoot(indexErr)
	}
	res.Z3Bin = z3Bin

	// Phase 5: Persist warm-boot stamp atomically.
	if err := fsx.AtomicWrite(stampPath, []byte(stamp+"\n"), 0o644); err != nil {
		logger.warn("failed to write warm-boot stamp: %v", err)
	}

	elapsed := int(time.Since(startTime).Seconds())
	res.ElapsedSec = elapsed
	res.Warnings = logger.snapshotWarnings()
	logger.event("BOOT_DONE",
		AuditKV{Key: "repos", Value: strconv.Itoa(len(repoNames))},
		AuditKV{Key: "graph", Value: cfg.GraphDir},
		AuditKV{Key: "elapsed_s", Value: strconv.Itoa(elapsed)},
	)
	logger.info("GemVM toolchain ready in %s (boot log: %s):", cfg.BinDir, bootLogPath)
	logger.info("  export PATH=%q", cfg.BinDir+":$PATH")
	return res, nil
}

func normalizeBootOptions(opts BootOptions) BootOptions {
	cfg := opts
	if strings.TrimSpace(cfg.BinDir) == "" {
		if envDir := strings.TrimSpace(os.Getenv("H2GO_BIN_DIR")); envDir != "" {
			cfg.BinDir = envDir
		} else if envDir := strings.TrimSpace(os.Getenv("CINE_BIN_DIR")); envDir != "" {
			cfg.BinDir = envDir
		} else {
			cfg.BinDir = DefaultBinDir
		}
	}
	if strings.TrimSpace(cfg.RuntimeDir) == "" {
		if envDir := strings.TrimSpace(os.Getenv("RUNTIME_DIR")); envDir != "" {
			cfg.RuntimeDir = envDir
		} else {
			cfg.RuntimeDir = DefaultRuntimeDir
		}
	}
	if strings.TrimSpace(cfg.GraphDir) == "" {
		if envDir := strings.TrimSpace(os.Getenv("GRAPH_DIR")); envDir != "" {
			cfg.GraphDir = envDir
		} else {
			cfg.GraphDir = DefaultGraphDir
		}
	}
	if strings.TrimSpace(cfg.BundlesDir) == "" {
		cfg.BundlesDir = DefaultBundlesDir
	}
	if strings.TrimSpace(cfg.StagingReposDir) == "" {
		cfg.StagingReposDir = DefaultReposRoot
	}
	if strings.TrimSpace(cfg.GolangciLintVersion) == "" {
		cfg.GolangciLintVersion = DefaultGolangciLintVersion
	}
	if strings.TrimSpace(cfg.GoplsVersion) == "" {
		cfg.GoplsVersion = DefaultGoplsVersion
	}
	if strings.TrimSpace(cfg.Z3Dir) == "" {
		if envDir := strings.TrimSpace(os.Getenv("GOSMT_Z3_DIR")); envDir != "" {
			cfg.Z3Dir = envDir
		} else {
			cfg.Z3Dir = DefaultZ3Dir
		}
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 60 * time.Second}
	}
	if strings.TrimSpace(cfg.NodeDistBaseURL) == "" {
		cfg.NodeDistBaseURL = "https://nodejs.org/dist"
	}
	if strings.TrimSpace(cfg.GolangciBaseURL) == "" {
		cfg.GolangciBaseURL = "https://github.com/golangci/golangci-lint/releases/download"
	}
	return cfg
}

func buildBootEnv(cfg BootOptions) []string {
	extraPaths := []string{
		cfg.BinDir,
		filepath.Join(cfg.RuntimeDir, "node", "bin"),
		filepath.Join(cfg.RuntimeDir, "spannercg", "node_modules", ".bin"),
		filepath.Join(cfg.RuntimeDir, "bin"),
	}
	if goBin := discoverPreferredGoBin(); goBin != "" {
		extraPaths = append(extraPaths, goBin)
	}
	env := prependEnvPath(os.Environ(), extraPaths...)
	if isDir("/home/spark") {
		gotmp := "/home/spark/gotmp"
		_ = os.MkdirAll(gotmp, 0o755)
		if !hasEnvKey(env, "GOTMPDIR") {
			env = append(env, "GOTMPDIR="+gotmp)
		}
		if !hasEnvKey(env, "TMPDIR") {
			env = append(env, "TMPDIR="+gotmp)
		}
	}
	if !hasEnvKey(env, "GOPRIVATE") {
		env = append(env, "GOPRIVATE=github.com/bdkaizer/*")
	}
	if !hasEnvKey(env, "GONOSUMDB") {
		env = append(env, "GONOSUMDB=github.com/bdkaizer/*")
	}
	if !hasEnvKey(env, "GOWORK") {
		env = append(env, "GOWORK=off")
	}
	return ensureGoToolchainAuto(env)
}

func discoverSparkGoBin() string {
	return discoverPreferredGoBin()
}

func discoverPreferredGoBin() string {
	return discoverPreferredGoBinIn(
		"/home/spark/go*/go/bin",
		"/home/spark/go*/bin",
		"/home/spark/sdk/go*/bin",
		"/usr/local/go[0-9]*/bin",
		"/opt/go*/bin",
	)
}

func discoverPreferredGoBinIn(patterns ...string) string {
	seen := map[string]struct{}{}
	var candidates []string
	for _, pat := range patterns {
		matches, _ := filepath.Glob(pat)
		for _, m := range matches {
			clean := filepath.Clean(m)
			if _, ok := seen[clean]; ok {
				continue
			}
			if isExec(filepath.Join(clean, "go")) {
				seen[clean] = struct{}{}
				candidates = append(candidates, clean)
			}
		}
	}
	if len(candidates) > 0 {
		slices.SortFunc(candidates, compareVersionStrings)
		return candidates[len(candidates)-1]
	}
	if isExec("/home/spark/sdk/go/bin/go") {
		return "/home/spark/sdk/go/bin"
	}
	return ""
}

// ensureGoToolchainAuto sets GOTOOLCHAIN=auto whenever GOTOOLCHAIN is unset,
// empty, or pinned to "local", so older VM system Go binaries (e.g. go1.24.3
// at /usr/local/go/bin/go) can automatically satisfy newer go.mod directives
// (e.g. go 1.26.0 in goplus-cmplt/std/go.mod).
func ensureGoToolchainAuto(env []string) []string {
	for _, kv := range env {
		if strings.HasPrefix(kv, "GOTOOLCHAIN=") {
			val := strings.TrimSpace(strings.TrimPrefix(kv, "GOTOOLCHAIN="))
			if val != "" && !strings.EqualFold(val, "local") {
				return env
			}
			return setEnvKV(env, "GOTOOLCHAIN", "auto")
		}
	}
	return append(env, "GOTOOLCHAIN=auto")
}

func compareVersionStrings(a, b string) int {
	// Compare numeric runs numerically (like `sort -V`).
	ia, ib := 0, 0
	for ia < len(a) && ib < len(b) {
		if isDigit(a[ia]) && isDigit(b[ib]) {
			ja := ia
			for ja < len(a) && isDigit(a[ja]) {
				ja++
			}
			jb := ib
			for jb < len(b) && isDigit(b[jb]) {
				jb++
			}
			na, _ := strconv.Atoi(a[ia:ja])
			nb, _ := strconv.Atoi(b[ib:jb])
			if na != nb {
				if na < nb {
					return -1
				}
				return 1
			}
			ia, ib = ja, jb
			continue
		}
		if a[ia] != b[ib] {
			if a[ia] < b[ib] {
				return -1
			}
			return 1
		}
		ia++
		ib++
	}
	switch {
	case len(a) < len(b):
		return -1
	case len(a) > len(b):
		return 1
	default:
		return 0
	}
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func computeBootStamp(cfg BootOptions) string {
	exeSHA := "unknown"
	if exe, err := os.Executable(); err == nil {
		exeSHA = bootFileSHA256(exe)
	}
	var bundleParts []string
	for _, b := range cfg.Bundles {
		bundleParts = append(bundleParts, b+":"+bootFileSHA256(b))
	}
	var scipParts []string
	for _, s := range cfg.SCIPTars {
		scipParts = append(scipParts, s+":"+bootFileSHA256(s))
	}
	return strings.Join([]string{
		BootRev,
		"exe=" + exeSHA,
		"bundle=" + strings.Join(bundleParts, ";"),
		"scip=" + strings.Join(scipParts, ";"),
		"scip_dir=" + cfg.SCIPDir,
		"repos_dir=" + cfg.ReposDir,
		"graph=" + cfg.GraphDir,
		"bin=" + cfg.BinDir,
		"rt=" + cfg.RuntimeDir,
		"filter=" + strings.Join(cfg.ReposFilter, ","),
		"per_repo=" + strconv.FormatBool(cfg.PerRepo),
		"gl=" + cfg.GolangciLintVersion,
		"gopls=" + cfg.GoplsVersion,
		"skip_gl=" + strconv.FormatBool(cfg.SkipGolangciLint),
		"skip_gopls=" + strconv.FormatBool(cfg.SkipGopls),
		"skip_z3=" + strconv.FormatBool(cfg.SkipZ3),
		"skip_node=" + strconv.FormatBool(cfg.SkipNode),
		"z3_dir=" + cfg.Z3Dir,
	}, "|")
}

func isWarmBootReady(cfg BootOptions, stampPath, wantStamp string) bool {
	raw, err := os.ReadFile(stampPath)
	if err != nil || strings.TrimSpace(string(raw)) != wantStamp {
		return false
	}
	if !isExec(filepath.Join(cfg.BinDir, "h2go-vm")) || !isExec(filepath.Join(cfg.BinDir, "cg-explore")) {
		return false
	}
	if !cfg.SkipNode && !cfg.PerRepo && !isDir(filepath.Join(cfg.GraphDir, ".spannercg")) {
		return false
	}
	if !cfg.SkipGolangciLint && !isExec(filepath.Join(cfg.BinDir, "golangci-lint")) {
		return false
	}
	if !cfg.SkipGopls && (!isExec(filepath.Join(cfg.BinDir, "gopls")) || !isExec(filepath.Join(cfg.BinDir, "gopls-mcp"))) {
		return false
	}
	if !cfg.SkipZ3 {
		setupScript := filepath.Join(cfg.StagingReposDir, "gosmt-cmplt", "scripts", "setup-z3.sh")
		if isFile(setupScript) && !isExec(filepath.Join(cfg.BinDir, "z3")) {
			return false
		}
	}
	return true
}

func discoverCachedRepoNames(cfg BootOptions) []string {
	reposDir := cfg.ReposDir
	if reposDir == "" {
		reposDir = cfg.StagingReposDir
	}
	return sortedMapKeys(collectBootRepos(cfg.StagingReposDir, reposDir, cfg.ReposFilter))
}

func ensureSelfBinaryInBinDir(binDir string) {
	target := filepath.Join(binDir, "h2go")
	if isExec(target) {
		return
	}
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return
	}
	if resolved, rErr := filepath.EvalSymlinks(exe); rErr == nil {
		exe = resolved
	}
	if filepath.Clean(exe) == filepath.Clean(target) {
		return
	}
	_ = os.Symlink(exe, target)
}

func installNodeSpannerCG(ctx context.Context, cfg BootOptions, env []string, logger *bootLogger) error {
	spannerBin := filepath.Join(cfg.RuntimeDir, "spannercg", "node_modules", ".bin", "spannercg")
	nodeBin := filepath.Join(cfg.RuntimeDir, "node", "bin", "node")

	if cfg.RuntimeTar != "" && isFile(cfg.RuntimeTar) && !isExec(spannerBin) {
		logger.info("Extracting pre-built runtime from %s...", cfg.RuntimeTar)
		if err := runBootCmd(ctx, "", env, "tar", "-xf", cfg.RuntimeTar, "-C", cfg.RuntimeDir); err != nil {
			return fmt.Errorf("extract runtime tar: %w", err)
		}
	}

	if !isExec(nodeBin) {
		if err := os.MkdirAll(filepath.Join(cfg.RuntimeDir, "node"), 0o755); err != nil {
			return err
		}
		nv := strings.TrimSpace(cfg.NodeVersion)
		if nv == "" {
			var err error
			nv, err = resolveLatestNode22(ctx, cfg.HTTPClient, cfg.NodeDistBaseURL)
			if err != nil {
				return fmt.Errorf("resolve Node v22.x version: %w", err)
			}
		}
		nodeArch := "x64"
		if runtime.GOARCH == "arm64" {
			nodeArch = "arm64"
		}
		tarURL := fmt.Sprintf("%s/%s/node-%s-linux-%s.tar.xz", strings.TrimRight(cfg.NodeDistBaseURL, "/"), nv, nv, nodeArch)
		logger.info("Installing Node %s (linux-%s) into %s/node...", nv, nodeArch, cfg.RuntimeDir)
		if err := downloadAndExtractTarXZ(ctx, cfg.HTTPClient, tarURL, filepath.Join(cfg.RuntimeDir, "node"), 1); err != nil {
			return fmt.Errorf("install Node %s: %w", nv, err)
		}
	}

	nodeEnv := prependEnvPath(env,
		filepath.Join(cfg.RuntimeDir, "node", "bin"),
		filepath.Join(cfg.RuntimeDir, "spannercg", "node_modules", ".bin"),
	)

	if !isExec(spannerBin) {
		scDir := filepath.Join(cfg.RuntimeDir, "spannercg")
		if err := os.MkdirAll(scDir, 0o755); err != nil {
			return err
		}
		logger.info("Installing @google-cloud/spannercg into %s...", scDir)
		npmBin := filepath.Join(cfg.RuntimeDir, "node", "bin", "npm")
		if !isExec(npmBin) {
			npmBin = "npm"
		}
		if err := runBootCmd(ctx, "", nodeEnv, npmBin, "install", "--prefix", scDir, "--no-audit", "--no-fund", "--loglevel=error", "@google-cloud/spannercg"); err != nil {
			return fmt.Errorf("npm install @google-cloud/spannercg: %w", err)
		}
	}

	_ = atomicSymlink(nodeBin, filepath.Join(cfg.BinDir, "node"))
	_ = atomicSymlink(spannerBin, filepath.Join(cfg.BinDir, "spannercg"))

	nodeVer, _ := runBootOut(ctx, "", nodeEnv, nodeBin, "-v")
	scVer, _ := runBootOut(ctx, "", nodeEnv, spannerBin, "--version")
	logger.info("Runtime ready: node %s, spannercg %s", strings.TrimSpace(nodeVer), strings.TrimSpace(scVer))
	return nil
}

func resolveLatestNode22(ctx context.Context, client *http.Client, baseURL string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/index.json", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", bootUserAgent)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d from nodejs index.json", resp.StatusCode)
	}
	var entries []struct {
		Version string `json:"version"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&entries); err != nil {
		return "", err
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Version, "v22.") {
			return e.Version, nil
		}
	}
	return "", errors.New("no v22.x release found in nodejs index.json")
}

func downloadAndExtractTarXZ(ctx context.Context, client *http.Client, rawURL, destDir string, stripComponents int) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", bootUserAgent)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d downloading %s", resp.StatusCode, rawURL)
	}

	tarArgs := []string{"-xJf", "-", "-C", destDir}
	if stripComponents > 0 {
		tarArgs = append(tarArgs, fmt.Sprintf("--strip-components=%d", stripComponents))
	}
	cmd := exec.CommandContext(ctx, "tar", tarArgs...)
	cmd.Stdin = resp.Body
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("tar extract %s: %w (%s)", rawURL, err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

var (
	goVersionMinorRe = regexp.MustCompile(`go1\.([0-9]+)`)
	builtWithMinorRe = regexp.MustCompile(`built with go1\.([0-9]+)`)
)

func golangciLintCompatible(ctx context.Context, bin string, env []string) (string, bool) {
	if !isExec(bin) {
		return "", false
	}
	out, err := runBootOut(ctx, "", env, bin, "--version")
	out = strings.TrimSpace(out)
	if err != nil || out == "" {
		return "", false
	}
	if goBin := resolveToolOnPath("go", env); goBin != "" {
		hostVer, _ := runBootOut(ctx, "", env, goBin, "env", "GOVERSION")
		hm := goVersionMinorRe.FindStringSubmatch(hostVer)
		lm := builtWithMinorRe.FindStringSubmatch(out)
		if len(hm) == 2 && len(lm) == 2 {
			hNum, _ := strconv.Atoi(hm[1])
			lNum, _ := strconv.Atoi(lm[1])
			if lNum < hNum {
				return out, false
			}
		}
	}
	return out, true
}

func installGolangciLint(ctx context.Context, cfg BootOptions, env []string, logger *bootLogger) error {
	target := filepath.Join(cfg.BinDir, "golangci-lint")
	glVer := cfg.GolangciLintVersion
	glVerNoV := strings.TrimPrefix(glVer, "v")

	installed := false
	if ver, ok := golangciLintCompatible(ctx, target, env); ok {
		logger.info("golangci-lint already ready: %s", ver)
		installed = true
	} else if existing := resolveToolOnPath("golangci-lint", env); existing != "" && filepath.Clean(existing) != filepath.Clean(target) {
		if ver, ok := golangciLintCompatible(ctx, existing, env); ok {
			_ = atomicSymlink(existing, target)
			logger.info("Linked existing golangci-lint into %s: %s", target, ver)
			installed = true
		}
	}

	if !installed {
		glArch := ""
		switch runtime.GOARCH {
		case "amd64", "arm64":
			glArch = runtime.GOARCH
		}
		if glArch != "" {
			dlURL := fmt.Sprintf("%s/%s/golangci-lint-%s-linux-%s.tar.gz",
				strings.TrimRight(cfg.GolangciBaseURL, "/"), glVer, glVerNoV, glArch)
			logger.info("Installing golangci-lint %s (linux-%s) from release tarball...", glVer, glArch)
			if err := downloadGolangciLintTarball(ctx, cfg.HTTPClient, dlURL, glVer, glArch, target, env, logger); err == nil {
				installed = true
			} else {
				logger.warn("golangci-lint tarball install failed (%v); falling back to go install", err)
			}
		}
	}

	if !installed {
		goBin := resolveToolOnPath("go", env)
		if goBin != "" && os.Getenv("GOPROXY") != "off" {
			logger.info("Installing golangci-lint %s via go install into %s...", glVer, cfg.BinDir)
			installEnv := setEnvKV(env, "GOBIN", cfg.BinDir)
			installEnv = setEnvKV(installEnv, "GOWORK", "off")
			if err := runBootCmd(ctx, "", installEnv, goBin, "install", "github.com/golangci/golangci-lint/v2/cmd/golangci-lint@"+glVer); err != nil {
				return fmt.Errorf("go install golangci-lint@%s: %w", glVer, err)
			}
			if ver, ok := golangciLintCompatible(ctx, target, env); ok {
				logger.info("Installed golangci-lint via go install: %s", ver)
				installed = true
			}
		}
	}

	if !installed {
		return fmt.Errorf("golangci-lint could not be installed into %s", target)
	}
	if isDir(filepath.Join(cfg.RuntimeDir, "bin")) {
		_ = atomicSymlink(target, filepath.Join(cfg.RuntimeDir, "bin", "golangci-lint"))
	}
	return nil
}

func downloadGolangciLintTarball(ctx context.Context, client *http.Client, rawURL, glVer, glArch, target string, env []string, logger *bootLogger) error {
	dlCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(dlCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", bootUserAgent)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d from %s", resp.StatusCode, rawURL)
	}

	tmpDir, err := os.MkdirTemp("", "golangci-lint-dl-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	tarPath := filepath.Join(tmpDir, "golangci-lint.tar.gz")
	f, err := os.Create(tarPath)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, cpErr := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, 100<<20))
	closeErr := f.Close()
	if cpErr != nil {
		return cpErr
	}
	if closeErr != nil {
		return closeErr
	}
	gotHash := hex.EncodeToString(h.Sum(nil))
	if glVer == "v2.15.0" && glArch == "amd64" && gotHash != golangciLintV2150SHA256 {
		return fmt.Errorf("tarball SHA-256 mismatch (got %s)", gotHash)
	}

	candPath := filepath.Join(tmpDir, "golangci-lint")
	if err := extractSingleBinaryFromTarGz(tarPath, "golangci-lint", candPath); err != nil {
		return err
	}
	if err := os.Chmod(candPath, 0o755); err != nil {
		return err
	}
	ver, ok := golangciLintCompatible(ctx, candPath, env)
	if !ok {
		return fmt.Errorf("prebuilt golangci-lint %s was built with an older Go toolchain", glVer)
	}
	if err := moveFileAtomic(candPath, target, 0o755); err != nil {
		return err
	}
	logger.info("Installed golangci-lint via tarball: %s", ver)
	return nil
}

func extractSingleBinaryFromTarGz(tarGzPath, wantBase, destPath string) error {
	f, err := os.Open(tarGzPath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	gzr, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer func() { _ = gzr.Close() }()
	tr := tar.NewReader(gzr)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag == tar.TypeReg && filepath.Base(hdr.Name) == wantBase {
			out, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
			if err != nil {
				return err
			}
			_, cpErr := io.Copy(out, io.LimitReader(tr, 200<<20))
			cErr := out.Close()
			if cpErr != nil {
				return cpErr
			}
			return cErr
		}
	}
	return fmt.Errorf("%s not found in %s", wantBase, tarGzPath)
}

func installGopls(ctx context.Context, cfg BootOptions, env []string, logger *bootLogger) error {
	target := filepath.Join(cfg.BinDir, "gopls")
	if isExec(target) {
		if ver, err := runBootOut(ctx, "", env, target, "version"); err == nil {
			logger.info("gopls already ready: %s", firstLine(ver))
			return nil
		}
	}

	var candidates []string
	if p := resolveToolOnPath("gopls", env); p != "" && filepath.Clean(p) != filepath.Clean(target) {
		candidates = append(candidates, p)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates,
			filepath.Join(home, "go", "bin", "gopls"),
			filepath.Join(home, ".local", "bin", "gopls"),
		)
	}
	for _, pat := range []string{"/home/spark/go*/go/bin/gopls", "/home/spark/go*/bin/gopls"} {
		m, _ := filepath.Glob(pat)
		candidates = append(candidates, m...)
	}
	candidates = append(candidates, "/home/spark/sdk/go/bin/gopls")

	for _, cand := range candidates {
		if !isExec(cand) || filepath.Clean(cand) == filepath.Clean(target) {
			continue
		}
		if runBootCmd(ctx, "", env, cand, "mcp", "-help") == nil {
			_ = atomicSymlink(cand, target)
			ver, _ := runBootOut(ctx, "", env, target, "version")
			logger.info("Linked existing gopls into %s: %s", target, firstLine(ver))
			return nil
		}
	}

	goBin := resolveToolOnPath("go", env)
	if goBin == "" || os.Getenv("GOPROXY") == "off" {
		return errors.New("gopls not found and GOPROXY=off (or go missing)")
	}
	logger.info("Installing golang.org/x/tools/gopls@%s into %s...", cfg.GoplsVersion, cfg.BinDir)
	installEnv := setEnvKV(env, "GOBIN", cfg.BinDir)
	installEnv = setEnvKV(installEnv, "GOWORK", "off")
	if err := runBootCmd(ctx, "", installEnv, goBin, "install", "golang.org/x/tools/gopls@"+cfg.GoplsVersion); err != nil {
		if err2 := runBootCmd(ctx, "", installEnv, goBin, "install", "golang.org/x/tools/gopls@latest"); err2 != nil {
			return fmt.Errorf("go install gopls failed: %w", err2)
		}
	}
	ver, _ := runBootOut(ctx, "", env, target, "version")
	logger.info("Installed gopls: %s", firstLine(ver))
	return nil
}

func extractArchivesAndClone(ctx context.Context, cfg BootOptions, env []string, logger *bootLogger) (scipDir, reposDir string, err error) {
	scipDir = cfg.SCIPDir
	reposDir = cfg.ReposDir

	if len(cfg.SCIPTars) > 0 {
		if scipDir == "" {
			scipDir = DefaultSCIPDir
		}
		if err := os.MkdirAll(scipDir, 0o755); err != nil {
			return "", "", fmt.Errorf("create scip dir: %w", err)
		}
		for _, st := range cfg.SCIPTars {
			if st == "" || !isFile(st) {
				continue
			}
			logger.info("Extracting SCIP archive %s into %s...", st, scipDir)
			if err := runBootCmd(ctx, "", env, "tar", "-xf", st, "-C", scipDir); err != nil {
				return "", "", fmt.Errorf("extract scip archive %s: %w", st, err)
			}
		}
	}

	if len(cfg.Bundles) > 0 {
		if err := os.MkdirAll(cfg.BundlesDir, 0o755); err != nil {
			return "", "", fmt.Errorf("create bundles dir: %w", err)
		}
		if err := os.MkdirAll(cfg.StagingReposDir, 0o755); err != nil {
			return "", "", fmt.Errorf("create staging repos dir: %w", err)
		}
		if oldManifests, _ := filepath.Glob(filepath.Join(cfg.BundlesDir, "manifest.*.json")); len(oldManifests) > 0 {
			for _, om := range oldManifests {
				_ = os.Remove(om)
			}
		}
		for _, bt := range cfg.Bundles {
			if bt == "" || !isFile(bt) {
				continue
			}
			logger.info("Extracting %s into %s...", bt, cfg.BundlesDir)
			if err := runBootCmd(ctx, "", env, "tar", "-xf", bt, "-C", cfg.BundlesDir); err != nil {
				return "", "", fmt.Errorf("extract bundle archive %s: %w", bt, err)
			}
			manifestPath := filepath.Join(cfg.BundlesDir, "manifest.json")
			if isFile(manifestPath) {
				stem := filepath.Base(bt)
				stem = strings.TrimSuffix(stem, ".tar.gz")
				stem = strings.TrimSuffix(stem, ".tar.xz")
				if raw, rErr := os.ReadFile(manifestPath); rErr == nil {
					_ = os.WriteFile(filepath.Join(cfg.BundlesDir, "manifest."+stem+".json"), raw, 0o644)
				}
			}
		}
		if err := mergeBundleManifests(cfg.BundlesDir); err != nil {
			logger.warn("merge bundle manifests: %v", err)
		}
		if scipDir == "" {
			scipDir = cfg.BundlesDir
		}

		bundles, _ := filepath.Glob(filepath.Join(cfg.BundlesDir, "*.bundle"))
		slices.Sort(bundles)
		for _, b := range bundles {
			rname := strings.TrimSuffix(filepath.Base(b), ".bundle")
			if reposDir != "" && isDir(filepath.Join(reposDir, rname, ".git")) {
				continue
			}
			dst := filepath.Join(cfg.StagingReposDir, rname)
			_ = os.RemoveAll(dst)
			if err := runBootCmd(ctx, "", env, "git", "clone", "-q", "--", b, dst); err != nil {
				return "", "", fmt.Errorf("clone bundle %s: %w", b, err)
			}
		}
		if reposDir == "" {
			reposDir = cfg.StagingReposDir
		}
	}

	return scipDir, reposDir, nil
}

func mergeBundleManifests(bundlesDir string) error {
	paths, err := filepath.Glob(filepath.Join(bundlesDir, "manifest.*.json"))
	if err != nil || len(paths) < 2 {
		return nil
	}
	slices.Sort(paths)

	type rawManifest struct {
		Version      int               `json:"version"`
		GeneratedUTC string            `json:"generated_utc"`
		Host         string            `json:"host,omitempty"`
		ReposRoot    string            `json:"repos_root,omitempty"`
		Repos        []json.RawMessage `json:"repos"`
	}

	merged := rawManifest{Version: 1}
	byName := map[string]json.RawMessage{}

	for _, p := range paths {
		raw, rErr := os.ReadFile(p)
		if rErr != nil {
			continue
		}
		var m rawManifest
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		if m.GeneratedUTC > merged.GeneratedUTC {
			merged.GeneratedUTC = m.GeneratedUTC
			if m.Host != "" {
				merged.Host = m.Host
			}
			if m.ReposRoot != "" {
				merged.ReposRoot = m.ReposRoot
			}
		}
		for _, r := range m.Repos {
			var probe struct {
				Name string `json:"name"`
			}
			if json.Unmarshal(r, &probe) == nil && strings.TrimSpace(probe.Name) != "" {
				byName[strings.TrimSpace(probe.Name)] = r
			}
		}
	}

	names := sortedMapKeys(byName)
	merged.Repos = make([]json.RawMessage, 0, len(names))
	for _, n := range names {
		merged.Repos = append(merged.Repos, byName[n])
	}
	encoded, err := json.MarshalIndent(merged, "", "  ")
	if err != nil {
		return err
	}
	return fsx.AtomicWrite(filepath.Join(bundlesDir, "manifest.json"), append(encoded, '\n'), 0o644)
}

func collectBootRepos(stagingReposDir, reposDir string, filter []string) map[string]string {
	allowed := func(name string) bool {
		if len(filter) == 0 {
			return true
		}
		return slices.Contains(filter, name)
	}
	out := map[string]string{}
	addFrom := func(root string) {
		if root == "" || !isDir(root) {
			return
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			return
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			dir := filepath.Join(root, e.Name())
			if isDir(filepath.Join(dir, ".git")) && allowed(e.Name()) {
				out[e.Name()] = dir
			}
		}
	}
	addFrom(stagingReposDir)
	addFrom(reposDir)
	return out
}

func indexSpannerCG(ctx context.Context, cfg BootOptions, env []string, repoPaths map[string]string, repoNames []string, scipDir string, logger *bootLogger) error {
	spannerBin := resolveToolOnPath("spannercg", env)
	if spannerBin == "" {
		return errors.New("spannercg binary not found on PATH")
	}

	if cfg.PerRepo {
		for _, rname := range repoNames {
			rdir := repoPaths[rname]
			ensureGitExcludeForSpannerCG(ctx, rdir, env)
			args := []string{"index"}
			if scipDir != "" {
				cand := filepath.Join(scipDir, rname+".scip")
				if isFile(cand) {
					args = append(args, "--scip", cand)
				}
			}
			logger.info("Indexing %s in-place (%s)...", rname, rdir)
			if err := runBootCmd(ctx, rdir, env, spannerBin, args...); err != nil {
				return fmt.Errorf("spannercg index %s: %w", rname, err)
			}
		}
		logger.info("Done (per-repo mode). Query with: %s/cg-explore <repo-dir> \"<query>\"", cfg.BinDir)
		return nil
	}

	// Unified cross-repo shadow workspace mode (default).
	if !cfg.Refresh || !isDir(filepath.Join(cfg.GraphDir, ".spannercg")) {
		_ = os.RemoveAll(cfg.GraphDir)
		if err := os.MkdirAll(cfg.GraphDir, 0o755); err != nil {
			return fmt.Errorf("create graph dir: %w", err)
		}
	}

	var scipArgs []string
	for _, rname := range repoNames {
		rdir := repoPaths[rname]
		dst := filepath.Join(cfg.GraphDir, rname)
		_ = os.RemoveAll(dst)
		if err := copyShadowRepo(rdir, dst); err != nil {
			return fmt.Errorf("copy shadow repo %s: %w", rname, err)
		}
		if scipDir != "" {
			cand := filepath.Join(scipDir, rname+".scip")
			if isFile(cand) {
				scipArgs = append(scipArgs, "--scip", cand)
			}
		}
	}

	logger.info("Prepared unified shadow workspace (%s) with %d repos: %s", cfg.GraphDir, len(repoNames), strings.Join(repoNames, " "))

	if !isDir(filepath.Join(cfg.GraphDir, ".git")) {
		if err := runBootCmd(ctx, cfg.GraphDir, env, "git", "init", "-q", "-b", "main"); err != nil {
			return fmt.Errorf("git init graph dir: %w", err)
		}
		_ = runBootCmd(ctx, cfg.GraphDir, env, "git", "config", "user.name", "gemvm")
		_ = runBootCmd(ctx, cfg.GraphDir, env, "git", "config", "user.email", "gemvm@local")
	}
	if err := runBootCmd(ctx, cfg.GraphDir, env, "git", "add", "-A"); err != nil {
		return fmt.Errorf("git add graph dir: %w", err)
	}
	if err := runBootCmd(ctx, cfg.GraphDir, env, "git", "commit", "-q", "--allow-empty", "-m", "workspace snapshot"); err != nil {
		return fmt.Errorf("git commit graph dir: %w", err)
	}

	if cfg.Refresh && isDir(filepath.Join(cfg.GraphDir, ".spannercg")) {
		logger.info("Refreshing unified cross-repo index...")
		syncArgs := append([]string{"sync"}, scipArgs...)
		if err := runBootCmd(ctx, cfg.GraphDir, env, spannerBin, syncArgs...); err != nil {
			idxArgs := append([]string{"index"}, scipArgs...)
			if err2 := runBootCmd(ctx, cfg.GraphDir, env, spannerBin, idxArgs...); err2 != nil {
				return fmt.Errorf("spannercg index fallback: %w", err2)
			}
		}
	} else {
		logger.info("Building unified cross-repo index...")
		idxArgs := append([]string{"index"}, scipArgs...)
		if err := runBootCmd(ctx, cfg.GraphDir, env, spannerBin, idxArgs...); err != nil {
			return fmt.Errorf("spannercg index: %w", err)
		}
	}

	logger.info("SpannerCG graph ready. Query across all %d repos with:", len(repoNames))
	logger.info("  %s/cg-explore %s \"<your question>\"", cfg.BinDir, cfg.GraphDir)
	return nil
}

func ensureGitExcludeForSpannerCG(ctx context.Context, repoDir string, env []string) {
	excl := filepath.Join(repoDir, ".git", "info", "exclude")
	_ = os.MkdirAll(filepath.Dir(excl), 0o755)
	raw, _ := os.ReadFile(excl)
	content := string(raw)
	changed := false
	addLine := func(line string) {
		for l := range strings.SplitSeq(content, "\n") {
			if strings.TrimSpace(l) == line {
				return
			}
		}
		if content != "" && !strings.HasSuffix(content, "\n") {
			content += "\n"
		}
		content += line + "\n"
		changed = true
	}
	addLine(".spannercg/")
	if runBootCmd(ctx, repoDir, env, "git", "ls-files", "--error-unmatch", "spannercg.json") != nil {
		addLine("spannercg.json")
	}
	if changed {
		_ = os.WriteFile(excl, []byte(content), 0o644)
	}
}

func copyShadowRepo(srcRoot, dstRoot string) error {
	skipTopDirs := map[string]bool{
		".git":       true,
		".spannercg": true,
		"runs":       true,
		"workloads":  true,
	}
	skipTopFiles := map[string]bool{
		"h2go":        true,
		"charness2go": true,
	}
	return filepath.WalkDir(srcRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(srcRoot, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return os.MkdirAll(dstRoot, 0o755)
		}
		slashRel := filepath.ToSlash(rel)
		if d.IsDir() {
			if !strings.Contains(slashRel, "/") && skipTopDirs[rel] {
				return filepath.SkipDir
			}
			if slashRel == "spec/lean/.lake" {
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(dstRoot, rel), 0o755)
		}
		if !strings.Contains(slashRel, "/") && skipTopFiles[rel] {
			return nil
		}
		// Skip compiled *.test binaries at depth <= 2 (matching legacy find -maxdepth 2).
		if strings.Count(slashRel, "/") <= 1 && strings.HasSuffix(d.Name(), ".test") {
			return nil
		}
		dst := filepath.Join(dstRoot, rel)
		if d.Type()&os.ModeSymlink != 0 {
			if linkTarget, lErr := os.Readlink(path); lErr == nil {
				_ = os.Symlink(linkTarget, dst)
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return copyFileMode(path, dst, info.Mode().Perm())
	})
}

func buildConvergenceQueue(ctx context.Context, cfg BootOptions, env []string, repoPaths map[string]string, logger *bootLogger) {
	target := filepath.Join(cfg.BinDir, "convergence-queue")
	if isExec(target) && !cfg.Force && cfg.Refresh {
		return
	}
	goBin := resolveToolOnPath("go", env)
	if goBin == "" {
		return
	}

	cqSrc := ""
	cqTmp := ""
	if p := repoPaths["cine-tools"]; p != "" && isDir(filepath.Join(p, "cmd", "convergence-queue")) {
		cqSrc = p
	} else if b := filepath.Join(cfg.BundlesDir, "cine-tools.bundle"); isFile(b) {
		if td, err := os.MkdirTemp("", "cine-tools-cq-*"); err == nil {
			cqTmp = td
			if runBootCmd(ctx, "", env, "git", "clone", "-q", "--", b, td) == nil {
				cqSrc = td
			}
		}
	}
	if cqTmp != "" {
		defer func() { _ = os.RemoveAll(cqTmp) }()
	}
	if cqSrc == "" || !isDir(filepath.Join(cqSrc, "cmd", "convergence-queue")) {
		return
	}
	buildEnv := setEnvKV(env, "GOWORK", "off")
	if err := runBootCmd(ctx, cqSrc, buildEnv, goBin, "build", "-o", target, "./cmd/convergence-queue"); err != nil {
		logger.warn("failed to build convergence-queue from %s: %v", cqSrc, err)
		return
	}
	logger.info("Built shared convergence-queue CLI: %s", target)
}

func hydratePrivateGoModCache(ctx context.Context, env []string, repoPaths map[string]string, repoNames []string, logger *bootLogger) {
	goBin := resolveToolOnPath("go", env)
	if goBin == "" {
		return
	}

	seenDeps := map[string]struct{}{}
	for _, rname := range repoNames {
		rdir := repoPaths[rname]
		if !isFile(filepath.Join(rdir, "go.mod")) {
			continue
		}
		out, err := runBootOut(ctx, rdir, setEnvKV(env, "GOWORK", "off"), goBin, "mod", "edit", "-json")
		if err != nil || strings.TrimSpace(out) == "" {
			continue
		}
		var parsed struct {
			Require []struct {
				Path    string `json:"Path"`
				Version string `json:"Version"`
			} `json:"Require"`
		}
		if json.Unmarshal([]byte(out), &parsed) != nil {
			continue
		}
		for _, req := range parsed.Require {
			if strings.HasPrefix(req.Path, "github.com/bdkaizer/") && req.Version != "" {
				seenDeps[req.Path+"@"+req.Version] = struct{}{}
			}
		}
	}
	if len(seenDeps) == 0 {
		return
	}

	modCache, _ := runBootOut(ctx, "", env, goBin, "env", "GOMODCACHE")
	modCache = strings.TrimSpace(modCache)

	specs := sortedMapKeys(seenDeps)
	for _, depSpec := range specs {
		modPath, modVer, ok := strings.Cut(depSpec, "@")
		if !ok {
			continue
		}
		if modCache != "" && isDir(filepath.Join(modCache, filepath.FromSlash(modPath)+"@"+modVer)) {
			continue
		}
		depRepo := strings.TrimPrefix(modPath, "github.com/bdkaizer/")
		if slash := strings.IndexByte(depRepo, '/'); slash >= 0 {
			depRepo = depRepo[:slash]
		}
		localDep := repoPaths[depRepo]
		if localDep == "" || !isDir(filepath.Join(localDep, ".git")) {
			logger.warn("Private Go dependency %s has no hydrated local repo for %s; skipping offline cache", depSpec, depRepo)
			continue
		}
		logger.info("Hydrating private Go module %s offline from %s...", depSpec, localDep)
		dlEnv := setEnvKV(env, "GIT_CONFIG_COUNT", "3")
		dlEnv = setEnvKV(dlEnv, "GIT_CONFIG_KEY_0", fmt.Sprintf("url.file://%s.insteadOf", localDep))
		dlEnv = setEnvKV(dlEnv, "GIT_CONFIG_VALUE_0", fmt.Sprintf("https://github.com/bdkaizer/%s.git", depRepo))
		dlEnv = setEnvKV(dlEnv, "GIT_CONFIG_KEY_1", fmt.Sprintf("url.file://%s.insteadOf", localDep))
		dlEnv = setEnvKV(dlEnv, "GIT_CONFIG_VALUE_1", fmt.Sprintf("https://github.com/bdkaizer/%s", depRepo))
		dlEnv = setEnvKV(dlEnv, "GIT_CONFIG_KEY_2", "protocol.file.allow")
		dlEnv = setEnvKV(dlEnv, "GIT_CONFIG_VALUE_2", "always")
		dlEnv = setEnvKV(dlEnv, "GOPRIVATE", "github.com/bdkaizer/*")
		dlEnv = setEnvKV(dlEnv, "GONOPROXY", "github.com/bdkaizer/*")
		dlEnv = setEnvKV(dlEnv, "GONOSUMDB", "github.com/bdkaizer/*")
		dlEnv = setEnvKV(dlEnv, "GOWORK", "off")
		if err := runBootCmd(ctx, "/tmp", dlEnv, goBin, "mod", "download", depSpec); err != nil {
			logger.warn("Offline go mod download failed for %s: %v", depSpec, err)
		}
	}
}

func provisionGoSMTZ3(ctx context.Context, cfg BootOptions, env []string, repoPaths map[string]string, logger *bootLogger) string {
	gosmtDir := repoPaths["gosmt-cmplt"]
	if gosmtDir == "" && isDir(filepath.Join(cfg.StagingReposDir, "gosmt-cmplt")) {
		gosmtDir = filepath.Join(cfg.StagingReposDir, "gosmt-cmplt")
	}
	if gosmtDir == "" {
		return ""
	}
	setupScript := filepath.Join(gosmtDir, "scripts", "setup-z3.sh")
	if !isFile(setupScript) {
		return ""
	}

	findZ3 := func() string {
		matches, _ := filepath.Glob(filepath.Join(cfg.Z3Dir, "z3-4.16.0-*", "bin", "z3"))
		for _, cand := range matches {
			if !isExec(cand) {
				continue
			}
			if out, err := runBootOut(ctx, "", env, cand, "--version"); err == nil && strings.Contains(out, "4.16.0") {
				return cand
			}
		}
		return ""
	}

	z3Bin := findZ3()
	if z3Bin == "" {
		logger.info("Provisioning pinned Z3 4.16.0 into %s via gosmt-cmplt/scripts/setup-z3.sh...", cfg.Z3Dir)
		if err := runBootCmd(ctx, gosmtDir, env, "bash", setupScript, cfg.Z3Dir); err != nil {
			logger.warn("gosmt-cmplt/scripts/setup-z3.sh failed; continuing without pinned Z3 4.16.0: %v", err)
			return ""
		}
		z3Bin = findZ3()
	}
	if z3Bin == "" {
		return ""
	}
	z3Root := filepath.Dir(filepath.Dir(z3Bin))
	_ = atomicSymlink(z3Bin, filepath.Join(cfg.BinDir, "z3"))
	z3EnvFile := filepath.Join(filepath.Dir(cfg.BinDir), "z3.env")
	z3EnvContent := fmt.Sprintf("export GOSMT_Z3=%q\nexport Z3_ROOT=%q\n", z3Bin, z3Root)
	_ = fsx.AtomicWrite(z3EnvFile, []byte(z3EnvContent), 0o644)
	logger.info("Pinned Z3 4.16.0 ready: %s (env: %s)", z3Bin, z3EnvFile)
	logger.event("BOOT_Z3", AuditKV{Key: "status", Value: "ok"}, AuditKV{Key: "bin", Value: z3Bin})
	return z3Bin
}

func installBootShims(cfg BootOptions) error {
	h2goVMShim := `#!/usr/bin/env bash
# h2go-vm — Pure-Go GemVM lifecycle & intelligence wrapper (` + "`h2go vm ...`" + `).
set -euo pipefail
SELF_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
_latest_go_bin="$(ls -d /home/spark/go*/go/bin /home/spark/go*/bin /home/spark/sdk/go*/bin /usr/local/go[0-9]*/bin /opt/go*/bin 2>/dev/null | sort -V | tail -n 1 || true)"
if [[ -n "$_latest_go_bin" && -x "$_latest_go_bin/go" ]]; then
  export PATH="${SELF_DIR}:/tmp/h2go/bin:${_latest_go_bin}:${PATH}"
elif [[ -x /home/spark/sdk/go/bin/go ]]; then
  export PATH="${SELF_DIR}:/tmp/h2go/bin:/home/spark/sdk/go/bin:${PATH}"
else
  export PATH="${SELF_DIR}:/tmp/h2go/bin:${PATH}"
fi
unset _latest_go_bin
if [[ -z "${GOTOOLCHAIN:-}" || "${GOTOOLCHAIN:-}" == "local" ]]; then
  export GOTOOLCHAIN="auto"
fi
if [[ -d /home/spark ]]; then
  mkdir -p /home/spark/gotmp
  export GOTMPDIR="${GOTMPDIR:-/home/spark/gotmp}"
  export TMPDIR="${TMPDIR:-/home/spark/gotmp}"
fi
export GOPRIVATE="${GOPRIVATE:-github.com/bdkaizer/*}"
export GONOSUMDB="${GONOSUMDB:-github.com/bdkaizer/*}"
export GOWORK="${GOWORK:-off}"
if [[ -z "${GOSMT_Z3:-}" && -f "$(dirname "${SELF_DIR}")/z3.env" ]]; then
  # shellcheck disable=SC1091
  source "$(dirname "${SELF_DIR}")/z3.env"
fi
exec "${SELF_DIR}/h2go" vm "$@"
`
	if err := fsx.AtomicWrite(filepath.Join(cfg.BinDir, "h2go-vm"), []byte(h2goVMShim), 0o755); err != nil {
		return err
	}

	cgExploreShim := `#!/usr/bin/env bash
# cg-explore — Pure-Go SpannerCG MCP query wrapper (` + "`h2go vm cg-explore`" + `).
set -euo pipefail
SELF_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
exec "${SELF_DIR}/h2go" vm cg-explore "$@"
`
	cgPath := filepath.Join(cfg.BinDir, "cg-explore")
	if err := fsx.AtomicWrite(cgPath, []byte(cgExploreShim), 0o755); err != nil {
		return err
	}
	if isDir(filepath.Join(cfg.RuntimeDir, "bin")) {
		_ = atomicSymlink(cgPath, filepath.Join(cfg.RuntimeDir, "bin", "cg-explore"))
	}

	if !cfg.SkipGopls {
		goplsMCPShim := `#!/usr/bin/env bash
# gopls-mcp — Pure-Go gopls MCP wrapper (` + "`h2go vm gopls-mcp`" + `).
set -euo pipefail
SELF_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
exec "${SELF_DIR}/h2go" vm gopls-mcp "$@"
`
		if err := fsx.AtomicWrite(filepath.Join(cfg.BinDir, "gopls-mcp"), []byte(goplsMCPShim), 0o755); err != nil {
			return err
		}
	}
	return nil
}

func runBootCmd(ctx context.Context, dir string, env []string, bin string, args ...string) error {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = env
	var combined bytes.Buffer
	cmd.Stdout = &combined
	cmd.Stderr = &combined
	if err := cmd.Run(); err != nil {
		tail := strings.TrimSpace(combined.String())
		if len(tail) > 2048 {
			tail = tail[len(tail)-2048:]
		}
		if tail != "" {
			return fmt.Errorf("%s %s: %w (%s)", filepath.Base(bin), strings.Join(args, " "), err, tail)
		}
		return fmt.Errorf("%s %s: %w", filepath.Base(bin), strings.Join(args, " "), err)
	}
	return nil
}

func runBootOut(ctx context.Context, dir string, env []string, bin string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), fmt.Errorf("%s %s: %w (%s)", filepath.Base(bin), strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

func setEnvKV(env []string, key, val string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	replaced := false
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			if !replaced {
				out = append(out, prefix+val)
				replaced = true
			}
			continue
		}
		out = append(out, kv)
	}
	if !replaced {
		out = append(out, prefix+val)
	}
	return out
}

func bootFileSHA256(p string) string {
	if strings.TrimSpace(p) == "" {
		return "none"
	}
	f, err := os.Open(p)
	if err != nil {
		return "none"
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "none"
	}
	return hex.EncodeToString(h.Sum(nil))
}

func atomicSymlink(target, linkPath string) error {
	tmp := fmt.Sprintf("%s.tmp.%d", linkPath, os.Getpid())
	_ = os.Remove(tmp)
	if err := os.Symlink(target, tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, linkPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func moveFileAtomic(src, dst string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err == nil {
		return os.Chmod(dst, mode)
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".move-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	in, err := os.Open(src)
	if err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	_, cpErr := io.Copy(tmp, in)
	_ = in.Close()
	cErr := tmp.Close()
	if cpErr != nil || cErr != nil {
		_ = os.Remove(tmpPath)
		if cpErr != nil {
			return cpErr
		}
		return cErr
	}
	if err := os.Chmod(tmpPath, mode); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	_ = os.Remove(src)
	return nil
}

func copyFileMode(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	_, cpErr := io.Copy(out, in)
	cErr := out.Close()
	if cpErr != nil {
		return cpErr
	}
	return cErr
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func isExec(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir() && st.Mode()&0o111 != 0
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if nl := strings.IndexByte(s, '\n'); nl >= 0 {
		return s[:nl]
	}
	return s
}

func sortedMapKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
