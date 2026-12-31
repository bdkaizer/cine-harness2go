package mcpcine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/config"
	"github.com/bdkaizer/cine-harness2go/internal/mailbox"
	"github.com/bdkaizer/cine-harness2go/internal/procx"
)

// CI timeouts.
const (
	DefaultCITimeout = 30 * time.Minute
	MaxCITimeout     = 60 * time.Minute
	maxCIPkgs        = 32
	maxSummaryLines  = 80
	tailLines        = 15
)

// CIRequest describes one CI invocation inside an absolute repository dir.
type CIRequest struct {
	Dir     string
	Bin     string
	Args    []string
	Env     []string
	Timeout time.Duration
}

// CIResult is the raw outcome of a CI invocation.
type CIResult struct {
	ExitCode int
	Output   string
	Duration time.Duration
	TimedOut bool
}

// CIRunner executes CI requests. Implementations must honour ctx.
type CIRunner interface {
	Run(ctx context.Context, req CIRequest) (CIResult, error)
}

// ExecCIRunner runs requests as subprocesses via procx (process-group kill on
// timeout) and forwards live `-pgid` and output byte activity into Activity
// when attached to a [mailbox.Supervisor].
type ExecCIRunner struct {
	Activity mailbox.ActivityReporter
}

// Run implements [CIRunner].
func (r ExecCIRunner) Run(ctx context.Context, req CIRequest) (CIResult, error) {
	spec := procx.Spec{
		Bin:     req.Bin,
		Args:    req.Args,
		Dir:     req.Dir,
		Env:     req.Env,
		Timeout: req.Timeout,
		Grace:   5 * time.Second,
	}
	if r.Activity != nil {
		spec.OnStart = func(pgid int) {
			r.Activity.SetPGID(pgid)
		}
		spec.OnOutput = func(n int) {
			r.Activity.TouchOutput(n)
		}
	}
	res, err := procx.Run(ctx, spec)
	if r.Activity != nil {
		r.Activity.SetPGID(0)
	}
	out := CIResult{ExitCode: res.ExitCode, Output: res.Stdout + res.Stderr, Duration: res.Duration, TimedOut: res.TimedOut}
	if err != nil && !res.TimedOut && (res.ExitCode == 0 || out.Output == "") {
		return out, fmt.Errorf("mcpcine: run %s: %w", req.Bin, err)
	}
	return out, nil
}

// ciMu serialises CI runs process-wide so concurrent tool calls cannot
// overload the host.
var ciMu sync.Mutex

var pkgRe = regexp.MustCompile(`^\./[A-Za-z0-9_./-]*$`)

// validPkg accepts relative patterns like `./...`, `./internal/x`, `./x/...`
// and rejects traversal or flag-like input.
func validPkg(p string) bool {
	if !pkgRe.MatchString(p) {
		return false
	}
	for seg := range strings.SplitSeq(strings.TrimPrefix(p, "./"), "/") {
		if seg == ".." || (strings.HasPrefix(seg, ".") && seg != "..." && seg != "") {
			return false
		}
	}
	return true
}

func ciEnv() []string {
	base := config.ScrubEnv(nil)
	env := make([]string, 0, len(base)+2)
	for _, kv := range base {
		if strings.HasPrefix(kv, "BASH_ENV=") || strings.HasPrefix(kv, "GOWORK=") {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "BASH_ENV=", "GOWORK=off")
}

func runCI(ctx context.Context, s *Server, args json.RawMessage, th *TaskHandle) (toolOutput, error) {
	var a struct {
		Repo       string   `json:"repo"`
		Pkgs       []string `json:"pkgs"`
		TimeoutSec int      `json:"timeout_sec"`
	}
	if err := decode(args, &a); err != nil {
		return toolOutput{}, err
	}
	dir, err := s.reg.RepoDir(a.Repo)
	if err != nil {
		return toolOutput{}, err
	}
	if len(a.Pkgs) > maxCIPkgs {
		return toolOutput{}, fmt.Errorf("at most %d package patterns", maxCIPkgs)
	}
	timeout := DefaultCITimeout
	if a.TimeoutSec > 0 {
		timeout = min(time.Duration(a.TimeoutSec)*time.Second, MaxCITimeout)
	}
	isFullCI := len(a.Pkgs) == 0
	req := CIRequest{Dir: dir, Env: ciEnv(), Timeout: timeout}
	if isFullCI {
		req.Bin, req.Args = "bash", []string{"scripts/ci.sh"}
	} else {
		for _, p := range a.Pkgs {
			if !validPkg(p) {
				return toolOutput{}, fmt.Errorf("invalid package pattern %q", p)
			}
		}
		req.Bin = "go"
		// Patterns are validated to start with "./", so they can never be read
		// as flags; `--` must not be used because `go test` would forward the
		// patterns to the test binary instead of treating them as packages.
		req.Args = append([]string{"test", "-race", "-count=1"}, a.Pkgs...)
	}
	cmdDesc := strings.TrimSpace(req.Bin + " " + strings.Join(req.Args, " "))
	if th != nil {
		th.UpdateStatus("running " + cmdDesc + " in " + a.Repo)
	}
	if s.opts.Activity != nil {
		s.opts.Activity.EnterTool("cine:ci.run", a.Repo+": "+cmdDesc)
		defer s.opts.Activity.ExitTool("cine:ci.run")
	}

	preHead, preTree := gitTreeFingerprint(ctx, dir)

	ciMu.Lock()
	res, err := s.ci.Run(ctx, req)
	ciMu.Unlock()
	if err != nil {
		return toolOutput{}, err
	}
	passed := res.ExitCode == 0 && !res.TimedOut
	var receiptToken string
	if passed && isFullCI {
		postHead, postTree := gitTreeFingerprint(ctx, dir)
		if postHead != "" && postHead == preHead && postTree == preTree {
			receiptToken = s.recordCIReceipt(a.Repo, postHead, postTree)
		}
	}
	if s.opts.Activity != nil {
		verdict := "passed"
		if !passed {
			verdict = fmt.Sprintf("failed (exit %d)", res.ExitCode)
		}
		s.opts.Activity.Milestone(fmt.Sprintf("ci.run %s (%s): %s", a.Repo, cmdDesc, verdict), true)
	}

	summaryText := SummarizeCI(res.Output, passed)
	data := map[string]any{
		"repo":        a.Repo,
		"command":     cmdDesc,
		"full_ci":     isFullCI,
		"passed":      passed,
		"exit_code":   res.ExitCode,
		"timed_out":   res.TimedOut,
		"duration_ms": res.Duration.Milliseconds(),
		"summary":     summaryText,
	}
	if receiptToken != "" {
		data["ci_receipt"] = receiptToken
	}
	return toolOutput{Data: data}, nil
}

// GitTreeFingerprint returns (HEAD SHA, sha256(HEAD + status + diff)) when dir
// is a git checkout, or ("", "") otherwise.
func GitTreeFingerprint(ctx context.Context, dir string) (headSHA, treeHash string) {
	return gitTreeFingerprint(ctx, dir)
}

// gitTreeFingerprint returns (HEAD SHA, sha256(HEAD + status + diff)) when dir
// is a git checkout, or ("", "") otherwise.
func gitTreeFingerprint(ctx context.Context, dir string) (headSHA, treeHash string) {
	hRes, err := procx.Run(ctx, procx.Spec{
		Bin:     "git",
		Args:    []string{"rev-parse", "HEAD"},
		Dir:     dir,
		Timeout: 5 * time.Second,
	})
	if err != nil || hRes.ExitCode != 0 {
		return "", ""
	}
	head := strings.TrimSpace(hRes.Stdout)
	if head == "" {
		return "", ""
	}
	stRes, _ := procx.Run(ctx, procx.Spec{
		Bin:     "git",
		Args:    []string{"status", "--porcelain=v1", "-uall"},
		Dir:     dir,
		Timeout: 5 * time.Second,
	})
	dRes, _ := procx.Run(ctx, procx.Spec{
		Bin:     "git",
		Args:    []string{"diff", "--binary", "HEAD"},
		Dir:     dir,
		Timeout: 10 * time.Second,
	})
	sum := sha256.New()
	_, _ = sum.Write([]byte(head + "\n"))
	_, _ = sum.Write([]byte(stRes.Stdout + "\n"))
	_, _ = sum.Write([]byte(dRes.Stdout))
	return head, hex.EncodeToString(sum.Sum(nil))
}

var failLine = regexp.MustCompile(`(--- FAIL|^FAIL|^panic:|WARNING: DATA RACE|^ERROR|^error|[Ee]rror:|\.go:\d+:\d*:?|^\s*\S+\.go:\d+)`)

// SummarizeCI reduces raw CI output to failing tests and error lines plus a
// short tail. Passing runs return only the tail. The result is bounded by
// maxSummaryLines and [MaxToolTextBytes]/2 bytes.
func SummarizeCI(output string, passed bool) string {
	lines := strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n")
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	var picked []string
	seen := map[string]bool{}
	add := func(ln string) {
		if ln = strings.TrimRight(ln, " \t"); ln == "" || seen[ln] {
			return
		}
		seen[ln] = true
		picked = append(picked, ln)
	}
	if !passed {
		for _, ln := range lines {
			if failLine.MatchString(ln) {
				add(ln)
			}
			if len(picked) >= maxSummaryLines-tailLines {
				break
			}
		}
	}
	start := max(0, len(lines)-tailLines)
	for _, ln := range lines[start:] {
		add(ln)
	}
	return capText(strings.Join(picked, "\n"), MaxToolTextBytes/2)
}
