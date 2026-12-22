// Package spec defines the answer-free benchmark seam, channel specifications,
// prompt configuration slots, and rollout views shared across Harness².
package spec

import (
	"fmt"
	"slices"
	"strings"
)

// Deliverable visibility modes and default observation truncation limit.
const (
	// DeliverablesContents serves extracted per-file artifact text into evidence.
	DeliverablesContents = "contents"
	// DeliverablesNames serves only artifact filenames (`INDEX.md`) into evidence.
	DeliverablesNames = "names"
	// DefaultObsTrunc is the default per-observation character cap in trajectories.
	DefaultObsTrunc = 50000
	// InstallAgyWorkspace is the default AGY workspace install mode.
	InstallAgyWorkspace = "agy_workspace"
)

// Supported channel kinds, prompt packs, and installation modes.
var (
	// ValidChannels enumerates supported proposer/selector channel backends.
	ValidChannels = []string{"agy", "local"}
	// ValidPromptPacks enumerates supported stage prompt variants.
	ValidPromptPacks = []string{"adapt", "tts"}
	// ValidInstallModes enumerates supported substrate workspace materialisation modes.
	ValidInstallModes = []string{
		"agy_workspace",
	}
	// ForbiddenPromptLeakSubstrings lists evaluation-related substrings prohibited
	// inside model-visible BenchPrompts fields.
	ForbiddenPromptLeakSubstrings = []string{
		"benchmark",
		"evaluation",
		"grader",
		"rubric",
		"score",
	}
)

// ChannelSpec configures one model-invocation channel ("proposer" or "selector").
type ChannelSpec struct {
	Kind    string `json:"kind"`
	Model   string `json:"model"`
	Effort  string `json:"effort"`
	Steps   int    `json:"steps"`
	Timeout int    `json:"timeout"`
}

// NewChannelSpec validates and returns a ChannelSpec with standard defaults for
// omitted Effort ("high"), Steps (120), and Timeout (3600s).
func NewChannelSpec(kind, model string) (ChannelSpec, error) {
	cs := ChannelSpec{
		Kind:    kind,
		Model:   model,
		Effort:  "high",
		Steps:   120,
		Timeout: 3600,
	}
	if err := cs.Validate(); err != nil {
		return ChannelSpec{}, err
	}
	return cs, nil
}

// Validate checks that Kind is known and positive step/timeout bounds hold.
func (c ChannelSpec) Validate() error {
	if !slices.Contains(ValidChannels, c.Kind) {
		return fmt.Errorf("spec: unknown channel kind %q (valid: %v)", c.Kind, ValidChannels)
	}
	if c.Steps < 0 {
		return fmt.Errorf("spec: channel steps must be >= 0, got %d", c.Steps)
	}
	if c.Timeout < 0 {
		return fmt.Errorf("spec: channel timeout must be >= 0, got %d", c.Timeout)
	}
	return nil
}

// ResolveChannelModel resolves optional CLI overrides `(kindOverride, modelOverride)`
// against defaultKind and defaultModel, enforcing provider-syntax constraints.
func ResolveChannelModel(kindOverride, modelOverride, defaultKind, defaultModel string) (ChannelSpec, error) {
	hasKind := kindOverride != ""
	hasModel := modelOverride != ""
	if hasKind != hasModel {
		return ChannelSpec{}, fmt.Errorf("spec: channel kind and model overrides must be supplied together")
	}

	kind := defaultKind
	model := defaultModel
	if hasKind {
		kind = kindOverride
		model = strings.TrimSpace(modelOverride)
		if model == "" {
			return ChannelSpec{}, fmt.Errorf("spec: model override must not be empty")
		}
	}

	cs, err := NewChannelSpec(kind, model)
	if err != nil {
		return ChannelSpec{}, err
	}
	if cs.Model != "" {
		if cs.Kind == "opencode" && !strings.Contains(cs.Model, "/") {
			return ChannelSpec{}, fmt.Errorf("spec: opencode model %q must be provider/model", cs.Model)
		}
		if (cs.Kind == "claude_cli" || cs.Kind == "agy") && strings.Contains(cs.Model, "/") {
			return ChannelSpec{}, fmt.Errorf("spec: %s model %q must be a bare model ID without '/'", cs.Kind, cs.Model)
		}
	}
	return cs, nil
}

// BenchPrompts holds the benchmark-specific domain prose injected into stage prompts.
type BenchPrompts struct {
	Work                 string `json:"work"`
	DomainWord           string `json:"domain_word"`
	InvLevers            string `json:"inv_levers"`
	DomLevers            string `json:"dom_levers"`
	Yardstick            string `json:"yardstick"`
	DeliverableWord      string `json:"deliverable_word"`
	DomainGuidance       string `json:"domain_guidance"`
	SelectionChecks      string `json:"selection_checks"`
	SelectionLead        string `json:"selection_lead"`
	SelectionConformance string `json:"selection_conformance"`
	PromptPack           string `json:"prompt_pack"`
}

// WithDefaults fills standard default slot values (`domain_word="domain"`,
// `deliverable_word="deliverable"`, `selection_conformance="full"`, `prompt_pack="adapt"`).
func (bp BenchPrompts) WithDefaults() BenchPrompts {
	out := bp
	if out.DomainWord == "" {
		out.DomainWord = "domain"
	}
	if out.DeliverableWord == "" {
		out.DeliverableWord = "deliverable"
	}
	if out.SelectionConformance == "" {
		out.SelectionConformance = "full"
	}
	if out.PromptPack == "" {
		out.PromptPack = "adapt"
	}
	return out
}

// Validate checks prompt-pack validity and enforces the answer-free leak guard
// prohibiting evaluation/grader/rubric/score terminology in model-visible slots.
func (bp BenchPrompts) Validate() error {
	norm := bp.WithDefaults()
	if !slices.Contains(ValidPromptPacks, norm.PromptPack) {
		return fmt.Errorf("spec: unknown prompt_pack %q (expected adapt or tts)", norm.PromptPack)
	}
	visible := []struct {
		name string
		val  string
	}{
		{"work", norm.Work},
		{"inv_levers", norm.InvLevers},
		{"dom_levers", norm.DomLevers},
		{"yardstick", norm.Yardstick},
		{"domain_guidance", norm.DomainGuidance},
		{"selection_checks", norm.SelectionChecks},
	}
	for _, field := range visible {
		lower := strings.ToLower(field.val)
		for _, leak := range ForbiddenPromptLeakSubstrings {
			if strings.Contains(lower, leak) {
				return fmt.Errorf("spec: BenchPrompts.%s contains forbidden evaluation term %q", field.name, leak)
			}
		}
	}
	return nil
}

// BenchSpec configures a benchmark's workspace rules, channels, and leak guards.
type BenchSpec struct {
	Name                 string                 `json:"name"`
	RunsRoot             string                 `json:"runs_root"`
	InstallMode          string                 `json:"install_mode"`
	Prompts              BenchPrompts           `json:"prompts"`
	Channels             map[string]ChannelSpec `json:"channels"`
	DomainWord           string                 `json:"domain_word"`
	LeakGlobs            []string               `json:"leak_globs"`
	AllowSubagents       bool                   `json:"allow_subagents"`
	ReservedScripts      []string               `json:"reserved_scripts"`
	ProposerDeliverables string                 `json:"proposer_deliverables"`
	StateDeliverable     bool                   `json:"state_deliverable"`
	ObsTrunc             int                    `json:"obs_trunc"`
}

// WithDefaults populates standard defaults on BenchSpec (`DomainWord="domain"`,
// `ProposerDeliverables="contents"`, `ObsTrunc=50000`, and normalized `Prompts`).
func (bs BenchSpec) WithDefaults() BenchSpec {
	out := bs
	out.Prompts = out.Prompts.WithDefaults()
	if out.DomainWord == "" {
		out.DomainWord = "domain"
	}
	if out.ProposerDeliverables == "" {
		out.ProposerDeliverables = "contents"
	}
	if out.ObsTrunc == 0 {
		out.ObsTrunc = 50000
	}
	return out
}

// Validate checks every BenchSpec invariant matching spec.py:133-173.
func (bs BenchSpec) Validate() error {
	norm := bs.WithDefaults()
	if strings.TrimSpace(norm.Name) == "" {
		return fmt.Errorf("spec: BenchSpec.Name must not be empty")
	}
	if !slices.Contains(ValidInstallModes, norm.InstallMode) {
		return fmt.Errorf("spec: invalid install_mode %q", norm.InstallMode)
	}
	if norm.ProposerDeliverables != "contents" && norm.ProposerDeliverables != "names" {
		return fmt.Errorf("spec: proposer_deliverables must be \"contents\" or \"names\", got %q", norm.ProposerDeliverables)
	}
	if err := norm.Prompts.Validate(); err != nil {
		return err
	}
	for _, reqKey := range []string{"proposer", "selector"} {
		ch, ok := norm.Channels[reqKey]
		if !ok {
			return fmt.Errorf("spec: channels must include %q", reqKey)
		}
		if err := ch.Validate(); err != nil {
			return fmt.Errorf("spec: channel %q: %w", reqKey, err)
		}
	}
	if norm.ObsTrunc < 10000 {
		return fmt.Errorf("spec: obs_trunc must be >= 10000, got %d", norm.ObsTrunc)
	}
	for _, rs := range norm.ReservedScripts {
		validExt := (strings.HasSuffix(rs, ".go") && rs != ".go") || (strings.HasSuffix(rs, ".sh") && rs != ".sh")
		if strings.Contains(rs, "/") || strings.Contains(rs, "\\") || !validExt {
			return fmt.Errorf("spec: reserved_scripts entry %q must be a bare .go or .sh basename", rs)
		}
	}
	return nil
}

// RunView summarizes one finished solver rollout without ever carrying a judge score.
type RunView struct {
	Label       string  `json:"label"`
	RunID       string  `json:"run_id"`
	RunDir      string  `json:"run_dir"`
	OK          bool    `json:"ok"`
	Delivered   bool    `json:"delivered"`
	CostUSD     float64 `json:"cost_usd"`
	InputTokens int     `json:"input_tokens,omitempty"`
	TotalTokens int     `json:"total_tokens,omitempty"`
	WallSeconds float64 `json:"wall_s"`
	Error       string  `json:"error"`
}
