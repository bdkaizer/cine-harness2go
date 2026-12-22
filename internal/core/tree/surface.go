// Package tree models the editable c1..c8 harness component tree, path
// normalization and escape rejection, surface whitelists, static validation
// (including Antigravity hooks.json and UTF-8 byte caps), skill autotriggering,
// diversity metrics, and grader-verdict tripwires.
package tree

// Tree maps normalized slash-separated relative paths to UTF-8 file contents.
type Tree map[string]string

// DefaultReservedScripts names runtime-provided helper scripts allowed to be
// referenced without shipping inside the editable harness tree.
var DefaultReservedScripts []string

// AgyReservedSubagents lists built-in Antigravity subagent names that a harness
// proposal must never shadow.
var AgyReservedSubagents = []string{
	"self",
	"research",
	"browser",
	"image-generator",
	"firestore-rules-author",
}

// AgyAllowedTools lists canonical Antigravity tool identifiers and documented
// subagent frontmatter aliases permitted in `agents/<name>.md`.
var AgyAllowedTools = []string{
	// Documented subagent aliases (migrate-agent-settings).
	"read_file",
	"edit_file",
	"write_file",
	"run_command",
	"manage_task",
	"search_web",
	// Canonical init.tools identifiers (agy 1.5.22).
	"view_file",
	"write_to_file",
	"replace_file_content",
	"multi_replace_file_content",
	"sed_file",
	"grep_search",
	"find_by_name",
	"list_dir",
	"command_status",
	"send_command_input",
	"read_url_content",
	"notebook_edit",
	"notebook_execution",
	"wait",
	"wait_5_seconds",
	"invoke_subagent",
}

// StubFile pairs a relative stub README path with its default explanatory text.
type StubFile struct {
	Path string
	Body string
}

// SurfaceSpec parameterizes the editable file layout and static validation rules
// of an execution substrate ("agy", "opencode", or "codex").
type SurfaceSpec struct {
	Name                 string
	AlwaysOn             []string
	AlwaysOnMax          int
	AlwaysOnCapReason    string
	CapInChars           bool // false = UTF-8 bytes (Decision D3 for agy); true = rune count (legacy parity)
	SkillDir             string
	SkillNameRule        string // "must_match" or "overrides_dir"
	AllowSkillDocSubdirs bool   // true on agy (`references/`, `resources/`, `examples/`)
	TriggerHint          string // contains `{name}` placeholder(s)
	AutotriggerFile      string
	TriggerLine          string // contains `{name}` and `{desc}`
	SubagentDir          string
	SubagentFlatMD       bool // true = `<SubagentDir>/<name>.md`; false = `<SubagentDir>/<name>/AGENT.md`
	SubagentRequiresMode bool
	SubagentAgySchema    bool
	ReservedSubagents    []string
	PluginDir            string // empty if plugins unsupported
	HooksFile            string // empty if hooks unsupported
	HooksSchema          string // "agy" or "claude"
	HookEvents           []string
	CompileSkillScripts  bool
	RejectEmptyAlwaysOn  bool
	Stubs                []StubFile
}

// AgySurface returns the primary Antigravity CLI (`agy`) editable surface (§2.2).
// Editable paths deliberately avoid live `.agents/` or `GEMINI.md` filenames so
// a proposer's own `agy` session never discovers the harness under edit.
func AgySurface() SurfaceSpec {
	return SurfaceSpec{
		Name:                 "agy",
		AlwaysOn:             []string{"system.md", "guardrails.md", "memory.md", "tool_guidance.md"},
		AlwaysOnMax:          22000,
		AlwaysOnCapReason:    "agy caps composed GEMINI.md at 24,000 UTF-8 bytes; move procedures into on-demand skills",
		CapInChars:           false,
		SkillDir:             "skills",
		SkillNameRule:        "must_match",
		AllowSkillDocSubdirs: true,
		TriggerHint:          `Fix it by adding a trigger line naming ` + "`{name}`" + ` to system.md or guardrails.md, e.g. "When <the situation this skill handles>, activate the ` + "`{name}`" + ` skill."`,
		AutotriggerFile:      "guardrails.md",
		TriggerLine:          "- When {desc}, activate the `{name}` skill.\n",
		SubagentDir:          "agents",
		SubagentFlatMD:       true,
		SubagentAgySchema:    true,
		ReservedSubagents:    AgyReservedSubagents,
		HooksFile:            "hooks.json",
		HooksSchema:          "agy",
		HookEvents: []string{
			"SessionStart",
			"PreToolUse",
			"PostToolUse",
			"PreInvocation",
			"PostInvocation",
			"Stop",
		},
		CompileSkillScripts: true,
		RejectEmptyAlwaysOn: false,
		Stubs: []StubFile{
			{Path: "scripts/README.md", Body: "# Helper scripts\nPlace snake_case `.go` or `.sh` helpers here.\n"},
			{Path: "skills/README.md", Body: "# On-demand skills\nPlace `<name>/SKILL.md` directories here.\n"},
			{Path: "agents/README.md", Body: "# Subagents\nPlace `<name>.md` subagent definitions here.\n"},
		},
	}
}
