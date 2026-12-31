// Package vmworker implements the pure-Go Gemini Sandbox VM worker lifecycle
// (`h2go vm <status|start|export>`, aliased as `h2go-vm` inside GemVM):
//   - Case 1 (dispatched from Gram): hydrate an isolated stage clone from a
//     `vm-<id>.md` brief at its exact `base_sha`, persist stage bookkeeping in
//     `<stateDir>/stages/<stage-id>.json`, and export verified `.patch`,
//     `.meta.json`, and `.result.json` outputs in a single command.
//   - Case 2 (interactive / ad-hoc session): initialize an isolated stage clone
//     with a collision-free stage ID, let the user/agent work freely, and pack
//     diffs with auto-branching, formatting, AST diff audit, CI verification,
//     and per-stage outbound artifact emission.
package vmworker

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var (
	safeStageIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	safeSHARe     = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
	safeGitRefRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/~^-]{0,127}$`)
)

// ValidSHA reports whether s is a 7..40 lowercase hexadecimal git commit SHA.
func ValidSHA(s string) bool {
	return safeSHARe.MatchString(s)
}

// ValidGitRef reports whether ref is a safe git ref (no leading '-', '..', or whitespace).
func ValidGitRef(ref string) bool {
	return safeGitRefRe.MatchString(ref) && !strings.Contains(ref, "..")
}

// BriefFrontmatter holds the YAML frontmatter fields parsed from a `vm-*.md`
// dispatch brief emitted by `h2go gemvm pack`.
type BriefFrontmatter struct {
	DispatchID string `json:"dispatch_id"`
	Repo       string `json:"repo"`
	Domain     string `json:"domain,omitempty"`
	Branch     string `json:"branch"`
	BaseSHA    string `json:"base_sha"`
	PRTitle    string `json:"pr_title"`
	Workflow   string `json:"workflow,omitempty"`
	SpannerCG  bool   `json:"spannercg,omitempty"`
	VerifyCmd  string `json:"verify_cmd,omitempty"`
}

// ParseBriefFile reads path and parses its YAML frontmatter.
func ParseBriefFile(path string) (BriefFrontmatter, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return BriefFrontmatter{}, fmt.Errorf("vmworker: read brief %q: %w", path, err)
	}
	return ParseBriefMarkdown(string(raw))
}

// ParseBriefMarkdown parses YAML frontmatter delimited by leading `---` lines.
// Double-quoted values are decoded with [strconv.Unquote] so escaped quotes in
// `pr_title` are preserved faithfully.
func ParseBriefMarkdown(md string) (BriefFrontmatter, error) {
	text := strings.ReplaceAll(md, "\r\n", "\n")
	lines := strings.Split(text, "\n")
	if len(lines) < 3 || strings.TrimSpace(lines[0]) != "---" {
		return BriefFrontmatter{}, errors.New("vmworker: brief missing YAML frontmatter opening '---'")
	}
	endIdx := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			endIdx = i
			break
		}
	}
	if endIdx < 0 {
		return BriefFrontmatter{}, errors.New("vmworker: brief missing YAML frontmatter closing '---'")
	}

	var fm BriefFrontmatter
	for _, rawLine := range lines[1:endIdx] {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = unquoteYAMLValue(strings.TrimSpace(val))
		switch key {
		case "dispatch_id":
			fm.DispatchID = val
		case "repo":
			fm.Repo = val
		case "domain":
			fm.Domain = val
		case "branch":
			fm.Branch = val
		case "base_sha":
			fm.BaseSHA = strings.ToLower(val)
		case "pr_title":
			fm.PRTitle = val
		case "workflow":
			fm.Workflow = val
		case "spannercg":
			fm.SpannerCG = strings.EqualFold(val, "true")
		case "verify_cmd":
			fm.VerifyCmd = val
		}
	}
	if strings.TrimSpace(fm.Repo) == "" {
		return BriefFrontmatter{}, errors.New("vmworker: brief frontmatter missing required 'repo' field")
	}
	return fm, nil
}

func unquoteYAMLValue(v string) string {
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		if u, err := strconv.Unquote(v); err == nil {
			return u
		}
		return v[1 : len(v)-1]
	}
	if len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'' {
		return strings.ReplaceAll(v[1:len(v)-1], "''", "'")
	}
	return v
}

// ExtractDispatchIDFromBriefName returns the dispatch ID stem from a brief
// filename such as `vm-20261231-001.md` (or empty string if not a `vm-*.md` file).
func ExtractDispatchIDFromBriefName(name string) string {
	base := filepath.Base(strings.TrimSpace(name))
	if !strings.HasPrefix(base, "vm-") || !strings.HasSuffix(base, ".md") {
		return ""
	}
	id := strings.TrimSuffix(base, ".md")
	if !ValidStageID(id) {
		return ""
	}
	return id
}

// ValidStageID reports whether id is a safe single-component stage identifier.
func ValidStageID(id string) bool {
	return safeStageIDRe.MatchString(id) && !strings.Contains(id, "..")
}
