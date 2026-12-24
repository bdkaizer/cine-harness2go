// Package proposer runs agentic improver, selector, and reflection sessions
// against an isolated on-disk evidence workspace (`context/` + `MISSION.md`),
// providing content-addressed audit caching, directory harvesting, retry
// handling, and Antigravity CLI (`agy`) integration (`proposer.py` + §2.1).
package proposer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/config"
	"github.com/bdkaizer/cine-harness2go/internal/core/ledger"
	"github.com/bdkaizer/cine-harness2go/internal/core/spec"
	"github.com/bdkaizer/cine-harness2go/internal/fence"
	"github.com/bdkaizer/cine-harness2go/internal/fsx"
	"github.com/bdkaizer/cine-harness2go/internal/procx"
	"github.com/bdkaizer/cine-harness2go/internal/syncx"
)

// MaxSystemBytes is Antigravity CLI's hard 24,000-byte per-rule-file ceiling
// (`GEMINI.md`); oversized `CallRequest.System` strings fail closed instead of
// being truncated silently.
const MaxSystemBytes = 24000

var rxUnsafeLabel = regexp.MustCompile(`[^A-Za-z0-9_.-]+`)

// Error reports a proposer/selector session that exhausted its transport
// attempts without producing a usable non-blank reply.
type Error struct {
	Message  string
	Attempts int
	CostUSD  float64
	Tokens   ledger.Usage
}

// Error implements the error interface.
func (e *Error) Error() string {
	return e.Message
}

// CallRequest specifies the inputs and harvest/schema options for one session.
type CallRequest struct {
	Mission          string
	ContextDir       string
	Label            string
	System           string
	TimeoutSec       int // 0 defaults to ChannelSpec.Timeout
	MaxAttempts      int // 0 defaults to channel's configured Attempts
	Harvest          string
	JSONSchema       map[string]any
	FormatStructured func(structured map[string]any) string
}

// Reply captures the output, token/cost telemetry, and audit/harvest paths of
// one completed proposer or selector call.
type Reply struct {
	Label         string       `json:"label"`
	Text          string       `json:"text"`
	OK            bool         `json:"ok"`
	CostUSD       float64      `json:"cost_usd"`
	Tokens        ledger.Usage `json:"tokens"`
	WallS         float64      `json:"wall_s"`
	Attempts      int          `json:"attempts"`
	Cached        bool         `json:"cached"`
	Channel       string       `json:"channel"`
	Error         string       `json:"error,omitempty"`
	AuditPath     string       `json:"audit,omitempty"`
	WorkspacePath string       `json:"workspace,omitempty"`
}

// Channel is the pluggable improver/selector execution interface (`AgyChannel`
// in production, `DemoProposer` in `charness2go demo`, `MockChannel` in tests).
type Channel interface {
	Call(ctx context.Context, req CallRequest) (Reply, error)
	Calls() []Reply
}

// AgyOptions configures an Antigravity CLI (`agy`) proposer/selector channel.
type AgyOptions struct {
	Spec              spec.ChannelSpec
	AuditDir          string
	Attempts          int
	AgyBin            string
	OAuthTokenPath    string
	RequireOAuth      bool
	Sandbox           bool
	AllowSubagents    bool
	Concurrency       int
	RetryBaseDelay    time.Duration // 0 defaults to 10s; set negative to disable sleep in tests
	EnforceModelMatch bool
	Sem               *syncx.Weighted
	OnSession         func(ctx context.Context) error
}

// AgyChannel executes headless `agy -p ... --output-format json` sessions inside
// isolated temporary `.git`-bounded workspaces with per-session `HOME`.
type AgyChannel struct {
	spec              spec.ChannelSpec
	auditDir          string
	attempts          int
	agyBin            string
	oauthTokenPath    string
	requireOAuth      bool
	sandbox           bool
	allowSubagents    bool
	retryBaseDelay    time.Duration
	enforceModelMatch bool
	sem               *syncx.Weighted
	onSession         func(ctx context.Context) error

	mu    sync.Mutex
	calls []Reply
}

// NewAgyChannel validates opts and constructs an AgyChannel.
func NewAgyChannel(opts AgyOptions) (*AgyChannel, error) {
	if strings.TrimSpace(opts.Spec.Model) == "" {
		return nil, errors.New("proposer: set HARNESS2_PROPOSER_MODEL before starting model sessions")
	}
	tries := opts.Attempts
	if tries <= 0 {
		tries = 2
	}
	bin := opts.AgyBin
	if bin == "" {
		bin = "agy"
	}
	delay := opts.RetryBaseDelay
	if delay == 0 {
		delay = 10 * time.Second
	}
	sem := opts.Sem
	if sem == nil {
		conc := opts.Concurrency
		if conc <= 0 {
			conc = config.DefaultMaxConcurrency
		}
		sem = syncx.NewWeighted(int64(conc))
	}
	return &AgyChannel{
		spec:              opts.Spec,
		auditDir:          opts.AuditDir,
		attempts:          tries,
		agyBin:            bin,
		oauthTokenPath:    opts.OAuthTokenPath,
		requireOAuth:      opts.RequireOAuth,
		sandbox:           opts.Sandbox,
		allowSubagents:    opts.AllowSubagents,
		retryBaseDelay:    delay,
		enforceModelMatch: opts.EnforceModelMatch,
		sem:               sem,
		onSession:         opts.OnSession,
	}, nil
}

// Calls returns a snapshot of all Reply records appended on this channel.
func (c *AgyChannel) Calls() []Reply {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.calls)
}

func (c *AgyChannel) appendCall(r Reply) {
	c.mu.Lock()
	c.calls = append(c.calls, r)
	c.mu.Unlock()
}

// Call runs one proposer/selector session (or serves a content-addressed cache hit).
func (c *AgyChannel) Call(ctx context.Context, req CallRequest) (Reply, error) {
	cacheKey := RequestFingerprint(c.spec.Model, req)
	if cached, ok := c.readCached(req.Label, cacheKey, req.Harvest != ""); ok {
		c.appendCall(cached)
		return cached, nil
	}

	if len(req.System) > MaxSystemBytes {
		errMsg := fmt.Sprintf(
			"system prompt is %d bytes, exceeding Antigravity's %d-byte GEMINI.md rule cap",
			len(req.System), MaxSystemBytes,
		)
		failReply := Reply{
			Label:    req.Label,
			OK:       false,
			Attempts: 1,
			Channel:  c.spec.Kind,
			Error:    errMsg,
		}
		c.writeAudit(&failReply, req.Mission, req.System, cacheKey)
		c.appendCall(failReply)
		return failReply, &Error{
			Message:  fmt.Sprintf("[%s] %s/%s: %s", req.Label, c.spec.Kind, c.spec.Model, errMsg),
			Attempts: 1,
		}
	}

	wallSec := req.TimeoutSec
	if wallSec <= 0 {
		wallSec = c.spec.Timeout
	}
	if wallSec <= 0 {
		wallSec = 1800
	}
	tries := c.attempts
	if req.MaxAttempts > 0 {
		tries = req.MaxAttempts
	}

	var (
		lastErr      string
		spentUSD     float64
		spentTokens  ledger.Usage
		attemptsUsed int
	)
	t0 := time.Now()

	for attempt := 1; attempt <= tries; attempt++ {
		if err := ctx.Err(); err != nil {
			return Reply{}, err
		}
		if c.onSession != nil {
			if qErr := c.onSession(ctx); qErr != nil {
				return Reply{}, qErr
			}
		}
		if attempt > 1 && c.retryBaseDelay > 0 {
			waitDur := exponentialBackoff(c.retryBaseDelay, attempt)
			timer := time.NewTimer(waitDur)
			select {
			case <-ctx.Done():
				timer.Stop()
				return Reply{}, ctx.Err()
			case <-timer.C:
			}
			if err := ctx.Err(); err != nil {
				return Reply{}, err
			}
		}

		tmpDir, mkErr := os.MkdirTemp("", "harness2-prop-")
		if mkErr != nil {
			return Reply{}, fmt.Errorf("proposer: mkdtemp: %w", mkErr)
		}

		attemptsUsed = attempt
		text, cost, toks, runErr, retryable := c.runOnce(ctx, tmpDir, req, wallSec)
		spentUSD += cost
		spentTokens.InputTokens += toks.InputTokens
		spentTokens.OutputTokens += toks.OutputTokens
		spentTokens.ThinkingTokens += toks.ThinkingTokens
		spentTokens.CacheReadTokens += toks.CacheReadTokens

		if strings.TrimSpace(text) == "" {
			if runErr != "" {
				lastErr = runErr
			} else {
				lastErr = "empty reply"
			}
			_ = os.RemoveAll(tmpDir) // Clean up isolated temp workspace after failed attempt.
			if !retryable {
				break
			}
			continue
		}

		r := Reply{
			Label:    req.Label,
			Text:     text,
			OK:       true,
			CostUSD:  spentUSD,
			Tokens:   spentTokens,
			WallS:    round1(time.Since(t0).Seconds()),
			Attempts: attempt,
			Channel:  c.spec.Kind,
		}
		if req.Harvest != "" {
			ws, hErr := c.harvestSubdir(tmpDir, req.Harvest, req.Label, cacheKey)
			if hErr != nil || ws == "" {
				c.dropWorkspace(req.Label, cacheKey)
			} else {
				r.WorkspacePath = ws
			}
		}
		_ = os.RemoveAll(tmpDir) // Clean up isolated temp workspace after harvesting.
		c.writeAudit(&r, req.Mission, req.System, cacheKey)
		c.appendCall(r)
		return r, nil
	}

	if attemptsUsed <= 0 {
		attemptsUsed = tries
	}
	failReply := Reply{
		Label:    req.Label,
		Text:     "",
		OK:       false,
		CostUSD:  spentUSD,
		Tokens:   spentTokens,
		WallS:    round1(time.Since(t0).Seconds()),
		Attempts: attemptsUsed,
		Channel:  c.spec.Kind,
		Error:    lastErr,
	}
	c.writeAudit(&failReply, req.Mission, req.System, cacheKey)
	c.appendCall(failReply)
	return failReply, &Error{
		Message:  fmt.Sprintf("[%s] %s/%s: %s", req.Label, c.spec.Kind, c.spec.Model, lastErr),
		Attempts: attemptsUsed,
		CostUSD:  spentUSD,
		Tokens:   spentTokens,
	}
}

func exponentialBackoff(base time.Duration, attempt int) time.Duration {
	shift := min(max(0, attempt-2), 10)
	dur := base * time.Duration(1<<shift)
	const maxBackoff = 2 * time.Minute
	if dur > maxBackoff {
		dur = maxBackoff
	}
	jitterMax := int64(dur / 4)
	if jitterMax > 0 {
		dur += time.Duration(rand.Int64N(jitterMax + 1))
	}
	return dur
}

func (c *AgyChannel) runOnce(
	ctx context.Context,
	tmpDir string,
	req CallRequest,
	wallSec int,
) (text string, costUSD float64, toks ledger.Usage, errMsg string, retryable bool) {
	// 1. Initialize .git boundary so agy upward discovery terminates at tmpDir.
	if err := os.MkdirAll(filepath.Join(tmpDir, ".git"), 0o755); err != nil {
		return "", 0, toks, err.Error(), false
	}
	// 2. Initialize isolated HOME, OAuth token, and global PreToolUse tool fence.
	isolatedHome := filepath.Join(tmpDir, ".home")
	tmpSub := filepath.Join(tmpDir, ".tmp")
	if err := os.MkdirAll(isolatedHome, 0o700); err != nil {
		return "", 0, toks, err.Error(), false
	}
	if err := os.MkdirAll(tmpSub, 0o700); err != nil {
		return "", 0, toks, err.Error(), false
	}
	if err := CopyOAuthToken(c.oauthTokenPath, isolatedHome, c.requireOAuth); err != nil {
		return "", 0, toks, err.Error(), false
	}
	fenceOpts := fence.Options{
		AllowSubagents:    c.allowSubagents,
		AllowWeb:          false,
		Sandbox:           c.sandbox,
		EnforceModelMatch: c.enforceModelMatch,
	}
	if err := fence.InstallGlobalToolFence(isolatedHome, fenceOpts); err != nil {
		return "", 0, toks, err.Error(), false
	}

	// 3. Copy context/ evidence workspace, MISSION.md, optional GEMINI.md, and output/.
	if req.ContextDir != "" {
		if info, stErr := os.Stat(req.ContextDir); stErr == nil && info.IsDir() {
			if err := fsx.CopyTree(req.ContextDir, filepath.Join(tmpDir, "context"), nil); err != nil {
				return "", 0, toks, err.Error(), false
			}
		}
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "MISSION.md"), []byte(req.Mission), 0o644); err != nil {
		return "", 0, toks, err.Error(), false
	}
	if req.System != "" {
		if err := os.WriteFile(filepath.Join(tmpDir, "GEMINI.md"), []byte(req.System), 0o644); err != nil {
			return "", 0, toks, err.Error(), false
		}
	}
	outDir := filepath.Join(tmpDir, "output")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", 0, toks, err.Error(), false
	}

	prompt := "Read MISSION.md and explore context/ on disk first. Follow every instruction in MISSION.md. " +
		"Reply with the requested output as your final message AND save it verbatim to output/answer.md."
	args := []string{
		"-p", prompt,
		"--output-format", "json",
		"--model", c.spec.Model,
		"--dangerously-skip-permissions",
		"--print-timeout", fmt.Sprintf("%ds", wallSec),
	}
	if c.sandbox {
		args = append(args, "--sandbox")
	}
	if req.JSONSchema != nil {
		schemaBytes, mErr := json.Marshal(req.JSONSchema)
		if mErr != nil {
			return "", 0, toks, fmt.Sprintf("marshal json schema: %v", mErr), false
		}
		schemaPath := filepath.Join(tmpDir, ".schema.json")
		if err := os.WriteFile(schemaPath, schemaBytes, 0o644); err != nil {
			return "", 0, toks, err.Error(), false
		}
		args = append(args, "--json-schema", schemaPath)
	}

	if err := c.sem.Acquire(ctx, 1); err != nil {
		return "", 0, toks, err.Error(), false
	}
	defer c.sem.Release(1)

	envSlice := setEnvOverrides(config.ScrubEnv(nil, config.ProviderKeys(c.spec.Model)...), map[string]string{
		"HOME":            isolatedHome,
		"TMPDIR":          tmpSub,
		"XDG_CONFIG_HOME": filepath.Join(isolatedHome, ".config"),
		"XDG_CACHE_HOME":  filepath.Join(isolatedHome, ".cache"),
		"NO_COLOR":        "1",
	})

	res, execErr := procx.Run(ctx, procx.Spec{
		Bin:     c.agyBin,
		Args:    args,
		Dir:     tmpDir,
		Env:     envSlice,
		Timeout: time.Duration(wallSec+30) * time.Second,
	})
	if res.TimedOut {
		return "", 0, toks, fmt.Sprintf("timeout after %ds", wallSec), false
	}
	if execErr != nil && len(res.Stdout) == 0 && len(res.Stderr) == 0 {
		return "", 0, toks, execErr.Error(), res.ExitCode != 1
	}

	trailerErr, trailerRetryable := parseAgyErrorTrailer(res.Stderr)
	canRetry := res.ExitCode != 1
	if trailerRetryable != nil && !*trailerRetryable {
		canRetry = false
	}

	payload := parseAgyJSON(res.Stdout)
	topToks := extractTopUsage(payload)
	txAudit, txErr := InspectIsolatedTranscripts(isolatedHome, c.spec.Model, c.enforceModelMatch)
	if txAudit.SawTranscript {
		toks = txAudit.Tokens
		if topToks.ThinkingTokens > toks.ThinkingTokens {
			toks.ThinkingTokens = topToks.ThinkingTokens
		}
	} else {
		toks = topToks
	}

	if v, ok := payload["total_cost_usd"].(float64); ok {
		costUSD = v
	}

	// Post-hoc tool-fence verification across all isolated transcripts.
	fenceErr := verifyIsolatedFence(isolatedHome, fenceOpts)
	if fenceErr != nil {
		return "", costUSD, toks, fenceErr.Error(), false
	}
	if txErr != nil {
		if strings.Contains(txErr.Error(), "silent model fallback") {
			canRetry = false
		}
		return "", costUSD, toks, txErr.Error(), canRetry
	}
	if res.ExitCode != 0 {
		detail := strings.TrimSpace(res.Stderr)
		if trailerErr != "" {
			detail = trailerErr
		}
		return "", costUSD, toks, fmt.Sprintf("rc=%d: %s", res.ExitCode, tailStr(detail, 300)), canRetry
	}

	status, _ := payload["status"].(string)
	if status != "SUCCESS" {
		if status == "" {
			return "", costUSD, toks, "missing status in agy JSON output", canRetry
		}
		pErr, _ := payload["error"].(string)
		reason, _ := payload["finished_reason"].(string)
		if reason == "print_timeout" {
			canRetry = false
		}
		return "", costUSD, toks, fmt.Sprintf("agy status=%s (%s): %s", status, reason, tailStr(pErr, 240)), canRetry
	}

	// Precedence: when --json-schema is supplied, structured_output is authoritative (fail closed if absent).
	if req.JSONSchema != nil {
		so, ok := payload["structured_output"].(map[string]any)
		if !ok || len(so) == 0 {
			return "", costUSD, toks, "missing structured_output for --json-schema call", canRetry
		}
		if req.FormatStructured != nil {
			formatted := req.FormatStructured(so)
			if strings.TrimSpace(formatted) == "" {
				return "", costUSD, toks, "empty formatted structured_output for --json-schema call", canRetry
			}
			return formatted, costUSD, toks, "", true
		}
		rawSO, _ := json.Marshal(so)
		return string(rawSO), costUSD, toks, "", true
	}

	ansPath := filepath.Join(outDir, "answer.md")
	if ansBytes, rErr := os.ReadFile(ansPath); rErr == nil && strings.TrimSpace(string(ansBytes)) != "" {
		return string(ansBytes), costUSD, toks, "", true
	}
	if respStr, ok := payload["response"].(string); ok && strings.TrimSpace(respStr) != "" {
		return respStr, costUSD, toks, "", true
	}
	if resStr, ok := payload["result"].(string); ok && strings.TrimSpace(resStr) != "" {
		return resStr, costUSD, toks, "", true
	}
	return "", costUSD, toks, fmt.Sprintf("rc=%d: empty reply", res.ExitCode), canRetry
}

func verifyIsolatedFence(isolatedHome string, opts fence.Options) error {
	pattern := filepath.Join(isolatedHome, ".gemini", "antigravity-cli", "brain", "*", ".system_generated", "logs", "transcript_full.jsonl")
	matches, err := filepath.Glob(pattern)
	if err != nil {
		return fmt.Errorf("glob transcripts: %w", err)
	}
	slices.Sort(matches)
	for _, p := range matches {
		if fErr := fence.VerifyTranscriptFence(p, opts); fErr != nil {
			return fErr
		}
	}
	return nil
}

func parseAgyErrorTrailer(stderr string) (shortErr string, retryable *bool) {
	const prefix = "AGY_ERROR:"
	for _, line := range strings.Split(stderr, "\n") {
		ln := strings.TrimSpace(line)
		after, ok := strings.CutPrefix(ln, prefix)
		if !ok {
			continue
		}
		var doc map[string]any
		if json.Unmarshal([]byte(strings.TrimSpace(after)), &doc) != nil {
			continue
		}
		if s, ok := doc["short_error"].(string); ok {
			shortErr = s
		}
		if r, ok := doc["retryable"].(bool); ok {
			rCopy := r
			retryable = &rCopy
		}
	}
	return shortErr, retryable
}

// CopyOAuthToken copies srcTokenPath (`0600`) into
// `<isolatedHome>/.gemini/antigravity-cli/antigravity-oauth-token`.
func CopyOAuthToken(srcTokenPath, isolatedHome string, required bool) error {
	if srcTokenPath == "" {
		if required {
			return errors.New("proposer: OAuth token path is empty; run `agy login` first")
		}
		return nil
	}
	raw, err := os.ReadFile(srcTokenPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !required {
			return nil
		}
		return fmt.Errorf("proposer: read oauth token %s: %w (run `agy login`)", srcTokenPath, err)
	}
	dstDir := filepath.Join(isolatedHome, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(dstDir, 0o700); err != nil {
		return err
	}
	return fsx.AtomicWrite(filepath.Join(dstDir, "antigravity-oauth-token"), raw, 0o600)
}

// TranscriptAudit summarizes token usage and session-level error/model checks
// across all root and subagent `transcript_full.jsonl` files in an isolated HOME.
type TranscriptAudit struct {
	SawTranscript   bool
	Tokens          ledger.Usage
	ObservedModels  []string
	ConversationIDs []string
}

// InspectIsolatedTranscripts scans
// `<isolatedHome>/.gemini/antigravity-cli/brain/*/.system_generated/logs/transcript_full.jsonl`
// to sum root + subagent tokens, enforce the session-error vs tool-error boundary,
// and detect silent model fallback (`spec/agy-cli.lock.md` §3.2–3.3).
func InspectIsolatedTranscripts(isolatedHome, expectedModel string, enforceModel bool) (TranscriptAudit, error) {
	pattern := filepath.Join(isolatedHome, ".gemini", "antigravity-cli", "brain", "*", ".system_generated", "logs", "transcript_full.jsonl")
	matches, err := filepath.Glob(pattern)
	if err != nil {
		return TranscriptAudit{}, fmt.Errorf("glob transcripts: %w", err)
	}
	if len(matches) == 0 {
		if enforceModel {
			return TranscriptAudit{}, errors.New("agy transcript audit failed: missing transcript_full.jsonl under isolated HOME")
		}
		return TranscriptAudit{}, nil
	}
	slices.Sort(matches)

	var audit TranscriptAudit
	modelSet := make(map[string]struct{})
	for _, p := range matches {
		raw, rErr := os.ReadFile(p)
		if rErr != nil {
			return audit, fmt.Errorf("agy transcript audit failed: read %s: %w", p, rErr)
		}
		audit.SawTranscript = true
		parts := strings.Split(filepath.ToSlash(p), "/")
		for idx, seg := range parts {
			if seg == "brain" && idx+1 < len(parts) {
				audit.ConversationIDs = append(audit.ConversationIDs, parts[idx+1])
				break
			}
		}

		for _, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || line[0] != '{' {
				continue
			}
			var step map[string]any
			if jErr := json.Unmarshal([]byte(line), &step); jErr != nil {
				continue
			}
			typ, _ := step["type"].(string)
			switch typ {
			case "ERROR_MESSAGE":
				errTxt, _ := step["error"].(string)
				if errTxt == "" {
					errTxt, _ = step["content"].(string)
				}
				return audit, fmt.Errorf("agy fatal session ERROR_MESSAGE: %s", tailStr(errTxt, 240))
			case "PLANNER_RESPONSE":
				audit.Tokens.InputTokens += intField(step, "input_tokens")
				audit.Tokens.OutputTokens += intField(step, "output_tokens")
				audit.Tokens.ThinkingTokens += intField(step, "thinking_tokens")
				audit.Tokens.CacheReadTokens += intField(step, "cache_read_tokens")
				if mdl, _ := step["model"].(string); mdl != "" {
					modelSet[mdl] = struct{}{}
					if enforceModel && expectedModel != "" && mdl != expectedModel {
						return audit, fmt.Errorf("silent model fallback: requested %q, transcript recorded %q", expectedModel, mdl)
					}
				}
			case "GENERIC":
				// Recoverable tool error or non-zero command exit (`spec/agy-cli.lock.md` §3.2): explicitly permitted.
			}
		}
	}
	for m := range modelSet {
		audit.ObservedModels = append(audit.ObservedModels, m)
	}
	slices.Sort(audit.ObservedModels)
	return audit, nil
}

type auditPaths struct {
	mission   string
	system    string
	response  string
	meta      string
	workspace string
}

func (c *AgyChannel) pathsFor(label, cacheKey string) (auditPaths, bool) {
	if c.auditDir == "" {
		return auditPaths{}, false
	}
	if err := os.MkdirAll(c.auditDir, 0o755); err != nil {
		return auditPaths{}, false
	}
	safe := rxUnsafeLabel.ReplaceAllString(label, "_")
	if cacheKey != "" {
		safe = safe + "." + cacheKey
	}
	return auditPaths{
		mission:   filepath.Join(c.auditDir, safe+".mission.md"),
		system:    filepath.Join(c.auditDir, safe+".system.md"),
		response:  filepath.Join(c.auditDir, safe+".response.md"),
		meta:      filepath.Join(c.auditDir, safe+".meta.json"),
		workspace: filepath.Join(c.auditDir, safe+".workspace"),
	}, true
}

func (c *AgyChannel) readCached(label, cacheKey string, requireWorkspace bool) (Reply, bool) {
	p, ok := c.pathsFor(label, cacheKey)
	if !ok {
		return Reply{}, false
	}
	raw, err := os.ReadFile(p.response)
	if err != nil {
		return Reply{}, false
	}
	txt := string(raw)
	if strings.TrimSpace(txt) == "" {
		return Reply{}, false
	}
	wsDir := ""
	if info, stErr := os.Stat(p.workspace); stErr == nil && info.IsDir() {
		wsDir = p.workspace
	}
	if requireWorkspace && wsDir == "" {
		return Reply{}, false
	}
	return Reply{
		Label:         label,
		Text:          txt,
		OK:            true,
		CostUSD:       0.0,
		Attempts:      0,
		Cached:        true,
		Channel:       c.spec.Kind,
		AuditPath:     p.response,
		WorkspacePath: wsDir,
	}, true
}

func (c *AgyChannel) harvestSubdir(tmpDir, sub, label, cacheKey string) (string, error) {
	src := filepath.Join(tmpDir, filepath.FromSlash(sub))
	info, err := os.Stat(src)
	if err != nil || !info.IsDir() {
		return "", nil
	}
	baseDir := c.auditDir
	if baseDir == "" {
		var mkErr error
		baseDir, mkErr = os.MkdirTemp("", "harness2-harvest-")
		if mkErr != nil {
			return "", mkErr
		}
	} else if err := os.MkdirAll(baseDir, 0o755); err != nil {
		return "", err
	}
	safe := rxUnsafeLabel.ReplaceAllString(label, "_")
	if cacheKey != "" {
		safe = safe + "." + cacheKey
	}
	dest := filepath.Join(baseDir, safe+".workspace")

	tmpParent, err := os.MkdirTemp(baseDir, ".harvest-tmp-*")
	if err != nil {
		return "", err
	}
	defer func() {
		_ = os.RemoveAll(tmpParent) // Remove staging parent dir on exit.
	}()
	staged := filepath.Join(tmpParent, "ws")
	if err := fsx.CopyTree(src, staged, nil); err != nil {
		return "", err
	}
	_ = os.RemoveAll(dest) // Clear any prior workspace immediately before atomic rename.
	if err := os.Rename(staged, dest); err != nil {
		return "", err
	}
	return dest, nil
}

func (c *AgyChannel) dropWorkspace(label, cacheKey string) {
	if p, ok := c.pathsFor(label, cacheKey); ok {
		_ = os.RemoveAll(p.workspace) // Prevent stale workspace reuse on future cache lookups.
	}
}

func (c *AgyChannel) writeAudit(r *Reply, mission, system, cacheKey string) {
	p, ok := c.pathsFor(r.Label, cacheKey)
	if !ok {
		return
	}
	_ = fsx.AtomicWrite(p.mission, []byte(mission), 0o644) // Best-effort audit persistence.
	if system != "" {
		_ = fsx.AtomicWrite(p.system, []byte(system), 0o644) // Best-effort system prompt audit.
	}
	_ = fsx.AtomicWrite(p.response, []byte(r.Text), 0o644) // Best-effort response audit.
	meta := map[string]any{
		"label":             r.Label,
		"ok":                r.OK,
		"channel":           r.Channel,
		"model":             c.spec.Model,
		"effort":            c.spec.Effort,
		"attempts":          r.Attempts,
		"wall_s":            r.WallS,
		"cost_usd":          r.CostUSD,
		"input_tokens":      r.Tokens.InputTokens,
		"output_tokens":     r.Tokens.OutputTokens,
		"thinking_tokens":   r.Tokens.ThinkingTokens,
		"cache_read_tokens": r.Tokens.CacheReadTokens,
		"error":             r.Error,
	}
	if enc, err := json.MarshalIndent(meta, "", "  "); err == nil {
		_ = fsx.AtomicWrite(p.meta, append(enc, '\n'), 0o644) // Best-effort metadata audit.
	}
	r.AuditPath = p.response
}

// CallFingerprint computes a 16-hex-character SHA-256 cache key over label,
// mission, system, resolved contextDir path, and all non-`__pycache__` files
// inside contextDir (`proposer.py:_call_fingerprint`).
func CallFingerprint(label, mission, system, contextDir string) string {
	return RequestFingerprint("", CallRequest{
		Label:      label,
		Mission:    mission,
		System:     system,
		ContextDir: contextDir,
	})
}

// RequestFingerprint computes the 16-hex-character SHA-256 cache key for req on
// model, incorporating label, mission, system, model, optional JSONSchema,
// optional Harvest subpath, and all non-`__pycache__` files under ContextDir.
func RequestFingerprint(model string, req CallRequest) string {
	h := sha256.New()
	for _, s := range []string{req.Label, req.Mission, req.System} {
		_, _ = h.Write([]byte(s))
		_, _ = h.Write([]byte{0})
	}
	if model != "" {
		_, _ = h.Write([]byte("model:" + model))
		_, _ = h.Write([]byte{0})
	}
	if req.Harvest != "" {
		_, _ = h.Write([]byte("harvest:" + req.Harvest))
		_, _ = h.Write([]byte{0})
	}
	if req.JSONSchema != nil {
		if schemaBytes, err := json.Marshal(req.JSONSchema); err == nil {
			_, _ = h.Write([]byte("schema:"))
			_, _ = h.Write(schemaBytes)
			_, _ = h.Write([]byte{0})
		}
	}
	contextDir := req.ContextDir
	if contextDir != "" {
		resolved, err := filepath.Abs(contextDir)
		if err != nil {
			resolved = contextDir
		}
		if eval, eErr := filepath.EvalSymlinks(resolved); eErr == nil {
			resolved = eval
		}
		_, _ = h.Write([]byte(resolved))
		_, _ = h.Write([]byte{0})

		if rels, wErr := fsx.WalkFiles(contextDir, nil); wErr == nil {
			for _, rel := range rels {
				if strings.Contains("/"+rel+"/", "/__pycache__/") {
					continue
				}
				_, _ = h.Write([]byte(rel))
				_, _ = h.Write([]byte{0})
				data, rErr := os.ReadFile(filepath.Join(contextDir, filepath.FromSlash(rel)))
				if rErr != nil {
					_, _ = fmt.Fprintf(h, "<unreadable:%v>", rErr)
				} else {
					_, _ = h.Write(data)
				}
				_, _ = h.Write([]byte{0})
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// MockHandler generates a deterministic Reply (and optionally mutates a
// cloned workspace directory `workDir`, e.g. `<workDir>/context/harness/...`)
// for offline workflow and Quint conformance tests.
type MockHandler func(ctx context.Context, req CallRequest, workDir string) (text string, costUSD float64, err error)

// MockChannel implements Channel in-memory (with optional AuditDir caching and
// directory harvesting) without spawning external CLI processes.
type MockChannel struct {
	AuditDir string
	Handler  MockHandler

	mu    sync.Mutex
	calls []Reply
}

// Calls returns a snapshot of all Reply records appended on this MockChannel.
func (m *MockChannel) Calls() []Reply {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.calls)
}

// Call executes `m.Handler` against a temporary copy of `req.ContextDir`,
// supporting the exact same audit cache and `Harvest` semantics as `AgyChannel`.
func (m *MockChannel) Call(ctx context.Context, req CallRequest) (Reply, error) {
	helper := &AgyChannel{
		spec:     spec.ChannelSpec{Kind: "mock", Model: "mock"},
		auditDir: m.AuditDir,
	}
	cacheKey := RequestFingerprint("mock", req)
	if cached, ok := helper.readCached(req.Label, cacheKey, req.Harvest != ""); ok {
		m.mu.Lock()
		m.calls = append(m.calls, cached)
		m.mu.Unlock()
		return cached, nil
	}

	tmpDir, err := os.MkdirTemp("", "harness2-mock-")
	if err != nil {
		return Reply{}, err
	}
	defer func() {
		_ = os.RemoveAll(tmpDir) // Remove isolated mock workspace on return.
	}()

	if req.ContextDir != "" {
		if info, stErr := os.Stat(req.ContextDir); stErr == nil && info.IsDir() {
			if err := fsx.CopyTree(req.ContextDir, filepath.Join(tmpDir, "context"), nil); err != nil {
				return Reply{}, err
			}
		}
	}

	text, cost, hErr := m.Handler(ctx, req, tmpDir)
	if hErr != nil || strings.TrimSpace(text) == "" {
		if hErr != nil && (errors.Is(hErr, context.Canceled) || errors.Is(hErr, context.DeadlineExceeded)) {
			return Reply{}, hErr
		}
		msg := "empty reply"
		if hErr != nil {
			var pe *Error
			if errors.As(hErr, &pe) {
				fail := Reply{
					Label:    req.Label,
					OK:       false,
					CostUSD:  pe.CostUSD,
					Attempts: max(1, pe.Attempts),
					Channel:  "mock",
					Error:    pe.Message,
				}
				helper.writeAudit(&fail, req.Mission, req.System, cacheKey)
				m.mu.Lock()
				m.calls = append(m.calls, fail)
				m.mu.Unlock()
				return fail, pe
			}
			return Reply{}, hErr
		}
		tries := max(1, req.MaxAttempts)
		fail := Reply{
			Label:    req.Label,
			OK:       false,
			CostUSD:  cost,
			Attempts: tries,
			Channel:  "mock",
			Error:    msg,
		}
		helper.writeAudit(&fail, req.Mission, req.System, cacheKey)
		m.mu.Lock()
		m.calls = append(m.calls, fail)
		m.mu.Unlock()
		return fail, &Error{Message: msg, Attempts: tries, CostUSD: cost}
	}

	r := Reply{
		Label:    req.Label,
		Text:     text,
		OK:       true,
		CostUSD:  cost,
		Attempts: 1,
		Channel:  "mock",
	}
	if req.Harvest != "" {
		ws, wsErr := helper.harvestSubdir(tmpDir, req.Harvest, req.Label, cacheKey)
		if wsErr == nil && ws != "" {
			r.WorkspacePath = ws
		}
	}
	helper.writeAudit(&r, req.Mission, req.System, cacheKey)
	m.mu.Lock()
	m.calls = append(m.calls, r)
	m.mu.Unlock()
	return r, nil
}

func parseAgyJSON(stdout string) map[string]any {
	s := strings.TrimSpace(stdout)
	if s == "" {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(s), &out); err == nil && out != nil {
		return out
	}
	lines := strings.Split(s, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if strings.HasPrefix(line, "{") && strings.HasSuffix(line, "}") {
			if err := json.Unmarshal([]byte(line), &out); err == nil && out != nil {
				return out
			}
		}
	}
	i := strings.IndexByte(s, '{')
	j := strings.LastIndexByte(s, '}')
	if i >= 0 && j > i {
		if err := json.Unmarshal([]byte(s[i:j+1]), &out); err == nil && out != nil {
			return out
		}
	}
	return map[string]any{"response": s}
}

func extractTopUsage(payload map[string]any) ledger.Usage {
	u, ok := payload["usage"].(map[string]any)
	if !ok {
		return ledger.Usage{}
	}
	return ledger.Usage{
		InputTokens:     intField(u, "input_tokens"),
		OutputTokens:    intField(u, "output_tokens"),
		ThinkingTokens:  intField(u, "thinking_tokens"),
		CacheReadTokens: intField(u, "cache_read_tokens"),
	}
}

func intField(m map[string]any, key string) int {
	switch v := m[key].(type) {
	case float64:
		return int(v)
	case int64:
		return int(v)
	case int:
		return v
	default:
		return 0
	}
}

func setEnvOverrides(base []string, overrides map[string]string) []string {
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if _, replaced := overrides[k]; replaced {
			continue
		}
		out = append(out, kv)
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

func tailStr(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[len(s)-maxLen:]
}

func round1(v float64) float64 {
	return float64(int64(v*10+0.5)) / 10
}
