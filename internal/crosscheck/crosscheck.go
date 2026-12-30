// Package crosscheck parses Antigravity session and subagent JSONL transcripts
// (`~/.gemini/antigravity/brain/<conv-id>/.system_generated/logs/transcript.jsonl`)
// read-only to extract Pass 2 / Pass 3 reviewer token usage, model IDs, tool-call
// counts, and wall-clock durations for `h2go crosscheck`.
package crosscheck

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var (
	rxConvUUID      = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	rxTimestampLine = regexp.MustCompile(`(?m)^(?:Created At|Completed At):[^\n]*\n`)
)

// DefaultBrainRoot returns the user's local Antigravity brain directory
// (`~/.gemini/antigravity/brain`), or an empty string when `HOME` is unset.
func DefaultBrainRoot() string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".gemini", "antigravity", "brain")
}

// SubagentTelemetry summarizes token consumption, model IDs, tool calls, and
// wall-clock elapsed time extracted from one subagent's `transcript.jsonl`.
type SubagentTelemetry struct {
	ConversationID  string   `json:"conversation_id"`
	TranscriptPath  string   `json:"transcript_path"`
	Role            string   `json:"role,omitempty"`
	PassNum         int      `json:"pass_num,omitempty"`
	Models          []string `json:"models,omitempty"`
	PlannerTurns    int      `json:"planner_turns"`
	ToolCalls       int      `json:"tool_calls"`
	InputTokens     int      `json:"input_tokens"`
	OutputTokens    int      `json:"output_tokens"`
	CacheReadTokens int      `json:"cache_read_tokens"`
	StartedAt       string   `json:"started_at,omitempty"`
	FinishedAt      string   `json:"finished_at,omitempty"`
	DurationSec     float64  `json:"duration_sec"`
	EstCostUSD      float64  `json:"est_cost_usd"`
}

// AggregatedTelemetry combines telemetry across one or more Pass 2 / Pass 3 subagents.
type AggregatedTelemetry struct {
	Subagents       []SubagentTelemetry `json:"subagents"`
	SubagentIDs     []string            `json:"subagent_ids"`
	Models          []string            `json:"models"`
	InputTokens     int                 `json:"input_tokens"`
	OutputTokens    int                 `json:"output_tokens"`
	CacheReadTokens int                 `json:"cache_read_tokens"`
	ToolCalls       int                 `json:"tool_calls"`
	DurationSec     float64             `json:"duration_sec"`
	EstCostUSD      float64             `json:"est_cost_usd"`
}

// DiscoveredSubagent represents one `invoke_subagent` launch discovered inside a
// parent conversation's `transcript.jsonl`.
type DiscoveredSubagent struct {
	ConversationID string            `json:"conversation_id"`
	TypeName       string            `json:"type_name"`
	Role           string            `json:"role"`
	PassNum        int               `json:"pass_num"`
	CreatedAt      string            `json:"created_at,omitempty"`
	PromptPreview  string            `json:"prompt_preview,omitempty"`
	Telemetry      SubagentTelemetry `json:"telemetry"`
}

// ValidateConversationID checks that convID is a safe single-segment UUID or slug
// with zero path-traversal characters before joining under brainRoot.
func ValidateConversationID(convID string) error {
	id := strings.TrimSpace(convID)
	if id == "" {
		return errors.New("crosscheck: conversation ID is empty")
	}
	if strings.ContainsAny(id, `/\`) || id == "." || id == ".." || strings.Contains(id, "..") {
		return fmt.Errorf("crosscheck: invalid conversation ID %q", convID)
	}
	return nil
}

// ResolveTranscriptPath returns `<brainRoot>/<convID>/.system_generated/logs/transcript.jsonl`
// (falling back to `transcript_full.jsonl` when `transcript.jsonl` is absent),
// enforcing symlink-resolved containment inside `brainRoot`.
func ResolveTranscriptPath(brainRoot, convID string) (string, error) {
	if err := ValidateConversationID(convID); err != nil {
		return "", err
	}
	root := strings.TrimSpace(brainRoot)
	if root == "" {
		root = DefaultBrainRoot()
	}
	if root == "" {
		return "", errors.New("crosscheck: brain root directory is not configured")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	evalRoot := absRoot
	if resolvedRoot, rErr := filepath.EvalSymlinks(absRoot); rErr == nil && resolvedRoot != "" {
		evalRoot = resolvedRoot
	}
	logsDir := filepath.Join(evalRoot, strings.TrimSpace(convID), ".system_generated", "logs")
	rel, rErr := filepath.Rel(evalRoot, logsDir)
	if rErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("crosscheck: conversation path escapes brain root %q", evalRoot)
	}
	for _, name := range []string{"transcript.jsonl", "transcript_full.jsonl"} {
		cand := filepath.Join(logsDir, name)
		st, sErr := os.Stat(cand)
		if sErr != nil || !st.Mode().IsRegular() {
			continue
		}
		resolvedCand, eErr := filepath.EvalSymlinks(cand)
		if eErr != nil {
			continue
		}
		candRel, cErr := filepath.Rel(evalRoot, resolvedCand)
		if cErr != nil || candRel == ".." || strings.HasPrefix(candRel, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("crosscheck: symlinked transcript %q escapes brain root %q", cand, evalRoot)
		}
		return resolvedCand, nil
	}
	return "", fmt.Errorf("crosscheck: transcript not found under %s", logsDir)
}

// InspectSubagentTranscript parses one subagent's `transcript.jsonl` and returns
// its exact token totals, distinct planner model IDs, tool-call count, wall-clock
// duration, and estimated USD cost.
func InspectSubagentTranscript(brainRoot, convID string) (SubagentTelemetry, error) {
	p, err := ResolveTranscriptPath(brainRoot, convID)
	if err != nil {
		return SubagentTelemetry{}, err
	}
	tel, err := ParseTranscriptFile(p)
	if err != nil {
		return SubagentTelemetry{}, err
	}
	tel.ConversationID = strings.TrimSpace(convID)
	return tel, nil
}

// ParseTranscriptFile extracts telemetry directly from a JSONL transcript path.
func ParseTranscriptFile(path string) (SubagentTelemetry, error) {
	f, err := os.Open(path)
	if err != nil {
		return SubagentTelemetry{}, err
	}
	defer func() { _ = f.Close() }()

	var (
		tel       = SubagentTelemetry{TranscriptPath: path}
		modelSeen = map[string]struct{}{}
		firstTS   time.Time
		lastTS    time.Time
		totalUSD  float64
	)

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for sc.Scan() {
		ln := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(ln, "{") {
			continue
		}
		var ev map[string]any
		if json.Unmarshal([]byte(ln), &ev) != nil || ev == nil {
			continue
		}

		if tsStr, _ := ev["created_at"].(string); tsStr != "" {
			if ts, pErr := time.Parse(time.RFC3339Nano, tsStr); pErr == nil {
				if firstTS.IsZero() || ts.Before(firstTS) {
					firstTS = ts
				}
				if lastTS.IsZero() || ts.After(lastTS) {
					lastTS = ts
				}
			}
		}

		stepType, _ := ev["type"].(string)
		if stepType != "PLANNER_RESPONSE" {
			continue
		}
		tel.PlannerTurns++
		model, _ := ev["model"].(string)
		model = strings.TrimSpace(model)
		if model != "" {
			if _, ok := modelSeen[model]; !ok {
				modelSeen[model] = struct{}{}
				tel.Models = append(tel.Models, model)
			}
		}

		inTok := intField(ev, "input_tokens")
		outTok := intField(ev, "output_tokens")
		cacheTok := intField(ev, "cache_read_tokens")
		tel.InputTokens += inTok
		tel.OutputTokens += outTok
		tel.CacheReadTokens += cacheTok
		totalUSD += EstimateModelStepUSD(model, inTok, outTok, cacheTok)

		if tcs, ok := ev["tool_calls"].([]any); ok {
			tel.ToolCalls += len(tcs)
		}
	}
	if sErr := sc.Err(); sErr != nil {
		return tel, sErr
	}

	slices.Sort(tel.Models)
	if !firstTS.IsZero() {
		tel.StartedAt = firstTS.UTC().Format(time.RFC3339)
	}
	if !lastTS.IsZero() {
		tel.FinishedAt = lastTS.UTC().Format(time.RFC3339)
	}
	if !firstTS.IsZero() && !lastTS.IsZero() && lastTS.After(firstTS) {
		tel.DurationSec = math.Round(lastTS.Sub(firstTS).Seconds()*10) / 10
	}
	tel.EstCostUSD = math.Round(totalUSD*10000) / 10000
	return tel, nil
}

// InspectSubagents aggregates telemetry across multiple subagent conversation IDs.
func InspectSubagents(brainRoot string, convIDs []string) (AggregatedTelemetry, error) {
	agg := AggregatedTelemetry{}
	modelSet := map[string]struct{}{}
	seenID := map[string]struct{}{}

	for _, rawID := range convIDs {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		if _, dup := seenID[id]; dup {
			continue
		}
		seenID[id] = struct{}{}

		tel, err := InspectSubagentTranscript(brainRoot, id)
		if err != nil {
			return agg, err
		}
		agg.Subagents = append(agg.Subagents, tel)
		agg.SubagentIDs = append(agg.SubagentIDs, id)
		agg.InputTokens += tel.InputTokens
		agg.OutputTokens += tel.OutputTokens
		agg.CacheReadTokens += tel.CacheReadTokens
		agg.ToolCalls += tel.ToolCalls
		agg.DurationSec += tel.DurationSec
		agg.EstCostUSD += tel.EstCostUSD
		for _, m := range tel.Models {
			modelSet[m] = struct{}{}
		}
	}
	for m := range modelSet {
		agg.Models = append(agg.Models, m)
	}
	slices.Sort(agg.Models)
	agg.DurationSec = math.Round(agg.DurationSec*10) / 10
	agg.EstCostUSD = math.Round(agg.EstCostUSD*10000) / 10000
	return agg, nil
}

// ScanParentSubagents inspects a parent Antigravity conversation's `transcript.jsonl`
// for `invoke_subagent` calls and pairs each launched `research` subagent with its
// returned `conversationId` and parsed subagent telemetry.
func ScanParentSubagents(brainRoot, parentConvID string) ([]DiscoveredSubagent, error) {
	parentPath, err := ResolveTranscriptPath(brainRoot, parentConvID)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(parentPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	type pendingCall struct {
		typeName  string
		role      string
		prompt    string
		createdAt string
	}
	var (
		pending []pendingCall
		out     []DiscoveredSubagent
		seenID  = map[string]struct{}{}
	)

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for sc.Scan() {
		ln := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(ln, "{") {
			continue
		}
		var ev map[string]any
		if json.Unmarshal([]byte(ln), &ev) != nil || ev == nil {
			continue
		}

		stepType, _ := ev["type"].(string)
		createdAt, _ := ev["created_at"].(string)

		if stepType == "PLANNER_RESPONSE" {
			// Clear any unmatched pending calls from an earlier turn that errored before returning a subagent ID.
			pending = nil
			tcs, _ := ev["tool_calls"].([]any)
			for _, rawTC := range tcs {
				tc, _ := rawTC.(map[string]any)
				if name, _ := tc["name"].(string); name != "invoke_subagent" {
					continue
				}
				args, _ := tc["args"].(map[string]any)
				pending = append(pending, pendingCall{
					typeName:  unquoteArg(args["TypeName"]),
					role:      unquoteArg(args["Role"]),
					prompt:    unquoteArg(args["Prompt"]),
					createdAt: createdAt,
				})
			}
			continue
		}

		if stepType == "GENERIC" && len(pending) > 0 {
			content, _ := ev["content"].(string)
			cid := extractSubagentResultConversationID(content)
			if cid == "" {
				continue
			}
			call := pending[0]
			pending = pending[1:]
			if _, dup := seenID[cid]; dup {
				continue
			}
			seenID[cid] = struct{}{}

			passNum := inferPassNum(call.role, call.prompt)
			preview := strings.TrimSpace(strings.ReplaceAll(call.prompt, "\n", " "))
			if len(preview) > 160 {
				preview = preview[:160] + "..."
			}
			disc := DiscoveredSubagent{
				ConversationID: cid,
				TypeName:       call.typeName,
				Role:           call.role,
				PassNum:        passNum,
				CreatedAt:      call.createdAt,
				PromptPreview:  preview,
			}
			if tel, tErr := InspectSubagentTranscript(brainRoot, cid); tErr == nil {
				tel.Role = call.role
				tel.PassNum = passNum
				disc.Telemetry = tel
			}
			out = append(out, disc)
		}
	}
	if sErr := sc.Err(); sErr != nil {
		return out, sErr
	}
	return out, nil
}

// ParseFindingSpec parses a compact CLI `--finding` flag string of the form:
//
//	`<severity>|<axis>|<h2go_gap>|<file[:line]>|<title>[|<disposition>]`
//
// Example:
//
//	`blocking|env_hermeticity|gap_harness_skill|cmd/h2go/main_test.go:139|go test fails without gopls`
func ParseFindingSpec(spec string, defaultPass int) (Severity, Axis, H2GoGap, FilePath string, LineNum int, Title, Disposition string, Err error) {
	parts := strings.Split(strings.TrimSpace(spec), "|")
	if len(parts) < 5 {
		Err = fmt.Errorf("crosscheck: invalid --finding %q (expected severity|axis|h2go_gap|file[:line]|title[|disposition])", spec)
		return
	}
	Severity = strings.ToLower(strings.TrimSpace(parts[0]))
	switch Severity {
	case "blocking", "minor", "nit":
	default:
		Err = fmt.Errorf("crosscheck: invalid finding severity %q (want blocking, minor, or nit)", Severity)
		return
	}
	Axis = strings.TrimSpace(parts[1])
	if Axis == "" {
		Axis = "spec_completeness"
	}
	H2GoGap = strings.TrimSpace(parts[2])
	if H2GoGap == "" {
		H2GoGap = "unclassified"
	}
	loc := strings.TrimSpace(parts[3])
	if idx := strings.LastIndexByte(loc, ':'); idx > 0 {
		if n, nErr := strconv.Atoi(loc[idx+1:]); nErr == nil && n >= 0 {
			FilePath = loc[:idx]
			LineNum = n
		} else {
			FilePath = loc
		}
	} else {
		FilePath = loc
	}
	Title = strings.TrimSpace(parts[4])
	if Title == "" {
		Err = fmt.Errorf("crosscheck: finding title is empty in %q", spec)
		return
	}
	Disposition = "fixed"
	if len(parts) > 6 {
		Err = fmt.Errorf("crosscheck: invalid --finding %q (too many '|' segments; expected at most 6)", spec)
		return
	}
	if len(parts) == 6 && strings.TrimSpace(parts[5]) != "" {
		Disposition = strings.ToLower(strings.TrimSpace(parts[5]))
		switch Disposition {
		case "fixed", "deferred", "false_positive":
		default:
			Err = fmt.Errorf("crosscheck: invalid finding disposition %q (want fixed, deferred, or false_positive)", Disposition)
			return
		}
	}
	_ = defaultPass
	return
}

// EstimateModelStepUSD returns an approximate USD token cost for one planner turn
// using standard per-1M-token rates across Gemini Flash/Helium, Pro/Carbon, and
// Frontier/Neon tiers (cached input billed at 10% of uncached input rate).
func EstimateModelStepUSD(model string, inputToks, outputToks, cacheReadToks int) float64 {
	low := strings.ToLower(strings.TrimSpace(model))
	var inPerM, outPerM float64
	switch {
	case strings.Contains(low, "flash-lite") || strings.Contains(low, "lite"):
		inPerM, outPerM = 0.10, 0.40
	case strings.Contains(low, "flash") || strings.Contains(low, "helium") || strings.Contains(low, "hydrogen-low"):
		inPerM, outPerM = 0.30, 2.50
	case strings.Contains(low, "neon-high") || strings.Contains(low, "xhigh"):
		inPerM, outPerM = 2.00, 12.00
	default:
		// Pro / Carbon / Neon-Low / Hydrogen-Medium standard tier.
		inPerM, outPerM = 1.25, 10.00
	}
	return (float64(max(0, inputToks))*inPerM +
		float64(max(0, cacheReadToks))*(inPerM*0.10) +
		float64(max(0, outputToks))*outPerM) / 1_000_000.0
}

func intField(m map[string]any, key string) int {
	switch v := m[key].(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return 0
		}
		return int(v)
	case int:
		return max(0, v)
	default:
		return 0
	}
}

func unquoteArg(v any) string {
	s, _ := v.(string)
	s = strings.TrimSpace(s)
	if len(s) >= 2 && strings.HasPrefix(s, `"`) && strings.HasSuffix(s, `"`) {
		var unq string
		if json.Unmarshal([]byte(s), &unq) == nil {
			return unq
		}
	}
	return s
}

func extractSubagentResultConversationID(content string) string {
	// Match only genuine `invoke_subagent` tool results (either prefixed with
	// "Created the following subagent:" or a top-level JSON object containing
	// `conversationId`), never arbitrary `read_file` / `grep` outputs that happen
	// to contain the string `"conversationId"`.
	body := rxTimestampLine.ReplaceAllString(content, "")
	body = strings.TrimSpace(body)
	if strings.HasPrefix(body, "Created the following subagent:") {
		body = strings.TrimSpace(strings.TrimPrefix(body, "Created the following subagent:"))
		if idx := strings.IndexByte(body, '{'); idx >= 0 {
			if end := strings.LastIndexByte(body, '}'); end > idx {
				body = body[idx : end+1]
			}
		}
	}
	if !strings.HasPrefix(body, "{") {
		return ""
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(body), &obj); err != nil {
		return ""
	}
	cid, _ := obj["conversationId"].(string)
	cid = strings.TrimSpace(cid)
	if rxConvUUID.MatchString(cid) {
		return cid
	}
	return ""
}

func inferPassNum(role, prompt string) int {
	combined := strings.ToLower(role + " " + prompt)
	if strings.Contains(combined, "pass 3") || strings.Contains(combined, "pass3") {
		return 3
	}
	if strings.Contains(combined, "pass 2") || strings.Contains(combined, "pass2") {
		return 2
	}
	return 2
}
