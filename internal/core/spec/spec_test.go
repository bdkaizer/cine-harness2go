package spec_test

import (
	"strings"
	"testing"

	"github.com/bdkaizer/cine-harness2go/internal/core/spec"
)

func TestBenchPromptsLeakGuard(t *testing.T) {
	t.Parallel()

	clean := spec.BenchPrompts{
		Work:       "reconcile signed ledger transactions",
		InvLevers:  "- verify sums deterministically",
		PromptPack: "adapt",
	}
	if err := clean.Validate(); err != nil {
		t.Fatalf("clean prompts rejected: %v", err)
	}

	for _, badWord := range spec.ForbiddenPromptLeakSubstrings {
		leaky := clean
		leaky.Yardstick = "Optimize for the " + strings.ToUpper(badWord) + " criteria."
		if err := leaky.Validate(); err == nil {
			t.Fatalf("expected leak word %q to be rejected", badWord)
		}
	}
}

func TestResolveChannelModelAndBenchSpecValidation(t *testing.T) {
	t.Parallel()

	if _, err := spec.ResolveChannelModel("agy", "", "agy", "gemini-4-neon-high"); err == nil {
		t.Fatalf("expected single-sided override to fail")
	}
	if _, err := spec.ResolveChannelModel("agy", "google/gemini-4", "agy", "gemini-4-neon-high"); err == nil {
		t.Fatalf("expected agy model with slash to fail")
	}
	cs, err := spec.ResolveChannelModel("agy", "gemini-4-neon-medium", "agy", "gemini-4-neon-high")
	if err != nil || cs.Model != "gemini-4-neon-medium" {
		t.Fatalf("unexpected resolved channel: %+v, err=%v", cs, err)
	}

	bs := spec.BenchSpec{
		Name:        "demo",
		RunsRoot:    "/tmp/runs",
		InstallMode: "agy_workspace",
		Prompts:     spec.BenchPrompts{Work: "reconcile ledgers"},
		Channels: map[string]spec.ChannelSpec{
			"proposer": cs,
			"selector": cs,
		},
		ReservedScripts: []string{"helper.go", "check.sh"},
	}
	if err := bs.Validate(); err != nil {
		t.Fatalf("valid BenchSpec rejected: %v", err)
	}

	badScript := bs
	badScript.ReservedScripts = []string{"scripts/helper.go"}
	if err := badScript.Validate(); err == nil {
		t.Fatalf("expected non-basename reserved script to fail")
	}
}
