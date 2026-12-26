package agy

import (
	"bufio"
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/bdkaizer/cine-harness2go/internal/fsx"
)

// ComponentUsageFile is the per-rollout sidecar JSON written inside each runDir.
const ComponentUsageFile = "component_usage.json"

var (
	rxSkillPath    = regexp.MustCompile(`(?i)(?:^|[/\\])(?:\.agents[/\\])?skills[/\\]([a-z0-9][a-z0-9-]*)[/\\](?:SKILL\.md|references[/\\]|resources[/\\]|examples[/\\])`)
	rxBinScript    = regexp.MustCompile(`(?:\.agents[/\\]bin[/\\])((?:scripts|skills)__[A-Za-z0-9_]+)`)
	rxDirectScript = regexp.MustCompile(`(?:^|[\s"'/\\])(scripts/[A-Za-z0-9_.-]+\.(?:go|sh))`)
	rxGuardHook    = regexp.MustCompile(`guard_(git|oracle_fence)`)
)

// ComponentActivation summarizes how often one harness component (skill, script,
// subagent, or hook) was activated during a rollout.
type ComponentActivation struct {
	ComponentPath string `json:"component_path"`
	Kind          string `json:"kind"` // "skill" | "script" | "subagent" | "hook"
	CallCount     int    `json:"call_count"`
	FirstStep     int    `json:"first_step"`
}

// RolloutComponentUsage is persisted to `<runDir>/component_usage.json`.
type RolloutComponentUsage struct {
	HarnessFP   string                `json:"harness_fp,omitempty"`
	Source      string                `json:"source,omitempty"` // "isolated_transcripts" | "trajectory"
	Activations []ComponentActivation `json:"activations,omitempty"`
}

// ExtractComponentUsageFromIsolatedHome scans root and child subagent
// `transcript_full.jsonl` files under isolatedHome (falling back to fallbackPath
// when none exist) and returns aggregated, sorted component activations.
func ExtractComponentUsageFromIsolatedHome(isolatedHome, fallbackPath string) ([]ComponentActivation, error) {
	pattern := filepath.Join(isolatedHome, ".gemini", "antigravity-cli", "brain", "*", ".system_generated", "logs", "transcript_full.jsonl")
	matches, err := filepath.Glob(pattern)
	if err != nil {
		return nil, err
	}
	slices.Sort(matches)
	if len(matches) == 0 && strings.TrimSpace(fallbackPath) != "" {
		if st, sErr := os.Stat(fallbackPath); sErr == nil && st.Mode().IsRegular() {
			matches = []string{fallbackPath}
		}
	}
	return ExtractComponentUsageFiles(matches)
}

// ExtractComponentUsage scans one trajectory/transcript JSONL file (`trajectory.full.jsonl`,
// `trajectory.stream.jsonl`, or `transcript_full.jsonl`) and returns aggregated component activations.
func ExtractComponentUsage(path string) ([]ComponentActivation, error) {
	return ExtractComponentUsageFiles([]string{path})
}

// ExtractComponentUsageFiles scans one or more JSONL transcript files and merges activations.
func ExtractComponentUsageFiles(paths []string) ([]ComponentActivation, error) {
	byPath := make(map[string]*ComponentActivation)
	record := func(compPath, kind string, step int) {
		norm := filepath.ToSlash(strings.TrimSpace(compPath))
		if norm == "" {
			return
		}
		cur, exists := byPath[norm]
		if !exists {
			byPath[norm] = &ComponentActivation{
				ComponentPath: norm,
				Kind:          kind,
				CallCount:     1,
				FirstStep:     step,
			}
			return
		}
		cur.CallCount++
		if step > 0 && (cur.FirstStep == 0 || step < cur.FirstStep) {
			cur.FirstStep = step
		}
	}

	for _, p := range paths {
		if strings.TrimSpace(p) == "" {
			continue
		}
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64*1024), 8*1024*1024)
		lineIdx := 0
		for sc.Scan() {
			lineIdx++
			ln := strings.TrimSpace(sc.Text())
			if !strings.HasPrefix(ln, "{") {
				continue
			}
			var ev map[string]any
			if json.Unmarshal([]byte(ln), &ev) != nil || ev == nil {
				continue
			}
			step := lineIdx
			if si, ok := ev["step_index"].(float64); ok && int(si) > 0 {
				step = int(si)
			}

			// 1. Native agy transcript_full.jsonl tool calls (`PLANNER_RESPONSE.tool_calls`).
			if tcs, ok := ev["tool_calls"].([]any); ok {
				for _, rawTC := range tcs {
					tc, okM := rawTC.(map[string]any)
					if !okM {
						continue
					}
					name, _ := tc["name"].(string)
					args, _ := tc["args"].(map[string]any)
					scanToolCallActivation(name, args, step, record)
				}
			}

			// 2. stream-json fallback (`event == "tool_use"`).
			if evName, _ := ev["event"].(string); evName == "tool_use" {
				name, _ := ev["tool_name"].(string)
				if name == "" {
					name, _ = ev["name"].(string)
				}
				args, _ := ev["arguments"].(map[string]any)
				if args == nil {
					args, _ = ev["args"].(map[string]any)
				}
				scanToolCallActivation(name, args, step, record)
			}

			// 3. Hook trigger observations (`GENERIC` / `SYSTEM_MESSAGE`).
			if stype, _ := ev["type"].(string); stype == "GENERIC" || stype == "SYSTEM_MESSAGE" {
				content, _ := ev["content"].(string)
				if strings.Contains(content, "guard_git") || strings.Contains(content, "guard_oracle_fence") {
					for _, m := range rxGuardHook.FindAllStringSubmatch(content, -1) {
						if len(m) >= 2 {
							record("scripts/guard_"+m[1]+".go", "hook", step)
						}
					}
				}
			}
		}
		_ = f.Close()
	}

	out := make([]ComponentActivation, 0, len(byPath))
	for _, v := range byPath {
		out = append(out, *v)
	}
	slices.SortFunc(out, func(a, b ComponentActivation) int {
		if c := cmp.Compare(a.Kind, b.Kind); c != 0 {
			return c
		}
		return cmp.Compare(a.ComponentPath, b.ComponentPath)
	})
	return out, nil
}

func scanToolCallActivation(name string, args map[string]any, step int, record func(path, kind string, step int)) {
	lowName := strings.ToLower(strings.TrimSpace(name))
	switch lowName {
	case "invoke_subagent":
		if tn := stringArg(args, "TypeName", "type_name", "typeName"); tn != "" {
			// Skip built-in generic subagents that are not custom harness agents/*.md.
			switch strings.ToLower(tn) {
			case "self", "research", "browser", "image-generator", "firestore-rules-author":
			default:
				record("agents/"+tn+".md", "subagent", step)
			}
		}
	case "read_file", "view_file", "view_file_outline":
		if p := stringArg(args, "Path", "AbsolutePath", "path", "file_path"); p != "" {
			if m := rxSkillPath.FindStringSubmatch(p); len(m) >= 2 {
				record("skills/"+strings.ToLower(m[1])+"/SKILL.md", "skill", step)
			}
		}
	case "run_command":
		cmd := stringArg(args, "CommandLine", "command", "cmd")
		if cmd == "" {
			return
		}
		for _, m := range rxBinScript.FindAllStringSubmatch(cmd, -1) {
			if len(m) >= 2 {
				if mapped := mapCompiledBinToHarnessPath(m[1]); mapped != "" {
					record(mapped, "script", step)
				}
			}
		}
		for _, m := range rxDirectScript.FindAllStringSubmatch(cmd, -1) {
			if len(m) >= 2 {
				cand := filepath.ToSlash(m[1])
				if cand != "scripts/ci.sh" {
					record(cand, "script", step)
				}
			}
		}
		// Catch shell reads of SKILL.md via cat/head/sed.
		for _, m := range rxSkillPath.FindAllStringSubmatch(cmd, -1) {
			if len(m) >= 2 {
				record("skills/"+strings.ToLower(m[1])+"/SKILL.md", "skill", step)
			}
		}
	}
}

func mapCompiledBinToHarnessPath(binName string) string {
	// e.g. scripts__diff_summary -> scripts/diff_summary.go
	//      skills__foo__scripts__bar -> skills/foo/scripts/bar.go
	if rest, ok := strings.CutPrefix(binName, "scripts__"); ok && rest != "" {
		return "scripts/" + rest + ".go"
	}
	if rest, ok := strings.CutPrefix(binName, "skills__"); ok && rest != "" {
		parts := strings.Split(rest, "__")
		if len(parts) >= 3 && parts[1] == "scripts" {
			return "skills/" + parts[0] + "/scripts/" + strings.Join(parts[2:], "_") + ".go"
		}
	}
	return ""
}

func stringArg(args map[string]any, keys ...string) string {
	if len(args) == 0 {
		return ""
	}
	for _, k := range keys {
		if v, ok := args[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// WriteRolloutComponentUsage atomically writes `<runDir>/component_usage.json`.
func WriteRolloutComponentUsage(runDir string, doc RolloutComponentUsage) error {
	enc, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return fsx.AtomicWrite(filepath.Join(runDir, ComponentUsageFile), append(enc, '\n'), 0o644)
}

// LoadOrExtractComponentUsage reads `<runDir>/component_usage.json` if present,
// or extracts component activations retroactively from `trajectory.full.jsonl` /
// `trajectory.stream.jsonl` / `transcript_full.jsonl` plus `.adapt_complete`.
func LoadOrExtractComponentUsage(runDir string) (RolloutComponentUsage, string) {
	if strings.TrimSpace(runDir) == "" {
		return RolloutComponentUsage{}, ""
	}
	txPath := FindRolloutTranscriptPath(runDir)
	harnessFP := ReadRunDirHarnessFP(runDir)

	if raw, err := os.ReadFile(filepath.Join(runDir, ComponentUsageFile)); err == nil {
		var doc RolloutComponentUsage
		if json.Unmarshal(raw, &doc) == nil {
			if doc.HarnessFP == "" {
				doc.HarnessFP = harnessFP
			}
			return doc, txPath
		}
	}

	if txPath == "" {
		return RolloutComponentUsage{HarnessFP: harnessFP}, ""
	}
	acts, err := ExtractComponentUsage(txPath)
	if err != nil {
		return RolloutComponentUsage{HarnessFP: harnessFP}, txPath
	}
	return RolloutComponentUsage{
		HarnessFP:   harnessFP,
		Source:      "trajectory",
		Activations: acts,
	}, txPath
}

// FindRolloutTranscriptPath returns the best available transcript path inside runDir.
func FindRolloutTranscriptPath(runDir string) string {
	if strings.TrimSpace(runDir) == "" {
		return ""
	}
	for _, name := range []string{"trajectory.full.jsonl", "trajectory.stream.jsonl", "transcript_full.jsonl"} {
		cand := filepath.Join(runDir, name)
		if st, err := os.Stat(cand); err == nil && st.Mode().IsRegular() {
			return cand
		}
	}
	return ""
}

// ReadRunDirHarnessFP reads the 16-hex-char `harness` fingerprint from `<runDir>/.adapt_complete`.
func ReadRunDirHarnessFP(runDir string) string {
	raw, err := os.ReadFile(filepath.Join(runDir, ".adapt_complete"))
	if err != nil {
		return ""
	}
	var m struct {
		Harness string `json:"harness"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	return strings.TrimSpace(m.Harness)
}
