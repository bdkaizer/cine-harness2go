package mcpcine

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/config"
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
// timeout).
type ExecCIRunner struct{}

// Run implements [CIRunner].
func (ExecCIRunner) Run(ctx context.Context, req CIRequest) (CIResult, error) {
	res, err := procx.Run(ctx, procx.Spec{
		Bin: req.Bin, Args: req.Args, Dir: req.Dir, Env: req.Env,
		Timeout: req.Timeout, Grace: 5 * time.Second,
	})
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
	env := make([]string, 0, len(base)+1)
	for _, kv := range base {
		if strings.HasPrefix(kv, "BASH_ENV=") || strings.HasPrefix(kv, "GOWORK=") {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "BASH_ENV=", "GOWORK=off")
}

func runCI(ctx context.Context, s *Server, args json.RawMessage) (any, error) {
	var a struct {
		Repo       string   `json:"repo"`
		Pkgs       []string `json:"pkgs"`
		TimeoutSec int      `json:"timeout_sec"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	dir, err := s.reg.RepoDir(a.Repo)
	if err != nil {
		return nil, err
	}
	if len(a.Pkgs) > maxCIPkgs {
		return nil, fmt.Errorf("at most %d package patterns", maxCIPkgs)
	}
	timeout := DefaultCITimeout
	if a.TimeoutSec > 0 {
		timeout = min(time.Duration(a.TimeoutSec)*time.Second, MaxCITimeout)
	}
	req := CIRequest{Dir: dir, Env: ciEnv(), Timeout: timeout}
	if len(a.Pkgs) == 0 {
		req.Bin, req.Args = "bash", []string{"scripts/ci.sh"}
	} else {
		for _, p := range a.Pkgs {
			if !validPkg(p) {
				return nil, fmt.Errorf("invalid package pattern %q", p)
			}
		}
		req.Bin = "go"
		// Patterns are validated to start with "./", so they can never be read
		// as flags; `--` must not be used because `go test` would forward the
		// patterns to the test binary instead of treating them as packages.
		req.Args = append([]string{"test", "-race", "-count=1"}, a.Pkgs...)
	}
	ciMu.Lock()
	res, err := s.ci.Run(ctx, req)
	ciMu.Unlock()
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"repo":        a.Repo,
		"command":     strings.TrimSpace(req.Bin + " " + strings.Join(req.Args, " ")),
		"passed":      res.ExitCode == 0 && !res.TimedOut,
		"exit_code":   res.ExitCode,
		"timed_out":   res.TimedOut,
		"duration_ms": res.Duration.Milliseconds(),
		"summary":     SummarizeCI(res.Output, res.ExitCode == 0 && !res.TimedOut),
	}, nil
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
