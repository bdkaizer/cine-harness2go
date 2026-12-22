package prompts_test

import (
	"strings"
	"testing"

	"github.com/bdkaizer/cine-harness2go/internal/core/prompts"
	"github.com/bdkaizer/cine-harness2go/internal/core/spec"
)

func TestAgyPromptsRenderAllStages(t *testing.T) {
	t.Parallel()

	bp := spec.BenchPrompts{
		Work:            "implement and verify Go changes in a local git repository",
		DomainWord:      "domain",
		DeliverableWord: "patch",
		InvLevers:       "- keep edits minimal and verify with go test -race",
		DomLevers:       "- preserve exported Go APIs and error semantics",
		Yardstick:       "all unit tests and race checks pass with a clean diff",
		DomainGuidance:  "Follow idiomatic Go conventions.",
		SelectionChecks: "Prefer minimal, race-free diffs with regression tests.",
	}

	for _, dim := range []string{"INV", "DOM"} {
		out, err := prompts.Propose(bp, dim, "agy", prompts.ProposeOptions{K: 2, Index: 1})
		if err != nil {
			t.Fatalf("Propose(%s) failed: %v", dim, err)
		}
		if !strings.Contains(out, "scripts/<name>.go") || !strings.Contains(out, "go run ../scripts/check.go") {
			t.Fatalf("Propose(%s) missing Go/shell surface instructions", dim)
		}
		if strings.Contains(out, "python3") {
			t.Fatalf("Propose(%s) still mentions legacy python3:\n%s", dim, out)
		}
	}

	if _, err := prompts.Propose(bp, "INV", "opencode", prompts.ProposeOptions{K: 1, Index: 1}); err == nil {
		t.Fatalf("expected removed opencode surface to error")
	}

	agg, err := prompts.Aggregate(bp, "agy", 2, 1)
	if err != nil || !strings.Contains(agg, "KEEP_BASE") {
		t.Fatalf("Aggregate failed: err=%v", err)
	}

	comp, err := prompts.ComposeRound(bp, "agy", 1, 2)
	if err != nil || !strings.Contains(comp, "checkpoint 1 of 2") {
		t.Fatalf("ComposeRound failed: err=%v", err)
	}

	sel, err := prompts.Select(bp, 2, "finals", "")
	if err != nil || !strings.Contains(sel, "```choice") {
		t.Fatalf("Select failed: err=%v", err)
	}

	exp := prompts.Experience(bp)
	if !strings.Contains(exp, "<experience>") || !strings.Contains(exp, "NO_ENTRY") {
		t.Fatalf("Experience prompt missing expected blocks")
	}

	ttsBP := bp
	ttsBP.PromptPack = "tts"
	ttsOut, err := prompts.Propose(ttsBP, "INV", "agy", prompts.ProposeOptions{K: 1, Index: 1})
	if err != nil || !strings.Contains(ttsOut, "scripts/*.go") {
		t.Fatalf("TTS Propose failed: err=%v", err)
	}
}
