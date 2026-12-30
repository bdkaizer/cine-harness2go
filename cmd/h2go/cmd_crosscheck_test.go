package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLICrossCheckRecordStatsGapsLinkResolveAndHelp(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "charness.db")
	brain := filepath.Join(tmp, "brain")
	subID := "44444444-4444-4444-4444-444444444444"
	parentID := "55555555-5555-5555-5555-555555555555"

	writeLog := func(id, content string) {
		p := filepath.Join(brain, id, ".system_generated", "logs", "transcript.jsonl")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeLog(subID, strings.Join([]string{
		`{"step_index":0,"type":"SYSTEM_MESSAGE","created_at":"2026-12-30T17:00:00Z","content":"review"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-30T17:00:45Z","model":"gemini-4-carbon-low","input_tokens":24000,"cache_read_tokens":10000,"output_tokens":800,"tool_calls":[{"name":"read_file"}]}`,
	}, "\n")+"\n")
	writeLog(parentID, strings.Join([]string{
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-30T16:59:59Z","model":"gemini-4-neon-high","tool_calls":[{"name":"invoke_subagent","args":{"TypeName":"\"research\"","Role":"\"Pass 2 Reviewer\"","Prompt":"\"Review diff\""}}]}`,
		`{"step_index":2,"type":"GENERIC","created_at":"2026-12-30T17:00:00Z","content":"{\n \"conversationId\": \"` + subID + `\"\n}"}`,
	}, "\n")+"\n")

	run := func(args ...string) (int, string, string) {
		t.Helper()
		var out, errBuf bytes.Buffer
		code := dispatch(ctx, args, strings.NewReader(""), &out, &errBuf)
		return code, out.String(), errBuf.String()
	}

	// 1. `h2go help crosscheck` documents all subcommands.
	if code, out, errOut := run("help", "crosscheck"); code != 0 || !strings.Contains(out, "--- crosscheck record ---") || !strings.Contains(out, "--- crosscheck gaps ---") {
		t.Fatalf("help crosscheck failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// 2. `h2go crosscheck inspect-conv` discovers subID from parent transcript.
	if code, out, errOut := run("crosscheck", "inspect-conv", "--brain-root", brain, "--conv", parentID); code != 0 || !strings.Contains(out, subID) {
		t.Fatalf("inspect-conv failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// 3. `h2go crosscheck record` auto-extracts subagent tokens & findings.
	code, recOut, errOut := run(
		"crosscheck", "record",
		"--db", dbPath,
		"--brain-root", brain,
		"--repo", "cine-harness2go",
		"--branch", "feat/land-cli",
		"--base-sha", "beeb8f2",
		"--subagents", subID,
		"--parent-conv", parentID,
		"--finding", "blocking|cli_config_wiring|gap_layer2_ast|cmd/h2go/cmd_help_land.go:240|h2go land --config flag failed on gdrive route",
	)
	if code != 0 || !strings.Contains(recOut, "p2=1b/0m") || !strings.Contains(recOut, "tokens=24000 in/800 out") {
		t.Fatalf("crosscheck record failed: code=%d out=%q err=%q", code, recOut, errOut)
	}

	// 4. `h2go crosscheck stats`, `gaps`, `link`, `resolve`, and `list`.
	if code, out, errOut := run("crosscheck", "stats", "--db", dbPath); code != 0 || !strings.Contains(out, "blocking=1 across 1/1 checks") {
		t.Fatalf("crosscheck stats failed: code=%d out=%q err=%q", code, out, errOut)
	}

	code, gapsJSON, errOut := run("crosscheck", "gaps", "--db", dbPath, "--json")
	if code != 0 {
		t.Fatalf("crosscheck gaps --json failed: code=%d err=%q", code, errOut)
	}
	var gaps []struct {
		H2GoGap  string `json:"h2go_gap"`
		Findings []struct {
			FindingID string `json:"finding_id"`
		} `json:"findings"`
	}
	if err := json.Unmarshal([]byte(gapsJSON), &gaps); err != nil || len(gaps) != 1 || len(gaps[0].Findings) != 1 {
		t.Fatalf("unexpected gaps json: %s (err=%v)", gapsJSON, err)
	}
	fid := gaps[0].Findings[0].FindingID

	if code, out, errOut := run("crosscheck", "link", "--db", dbPath, "--repo", "cine-harness2go", "--branch", "feat/land-cli", "--landed-sha", "6042301", "--pr-url", "#34"); code != 0 || !strings.Contains(out, "Stamped 1") {
		t.Fatalf("crosscheck link failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, errOut := run("crosscheck", "list", "--db", dbPath); code != 0 || !strings.Contains(out, "landed=6042301") {
		t.Fatalf("crosscheck list failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, _, errOut := run("crosscheck", "resolve", "--db", dbPath, "--finding-id", fid, "--ref", "AP-06"); code != 0 {
		t.Fatalf("crosscheck resolve failed: code=%d err=%q", code, errOut)
	}
	if code, out, errOut := run("crosscheck", "gaps", "--db", dbPath, "--open"); code != 0 || !strings.Contains(out, "No matching h2go cross-check gaps.") {
		t.Fatalf("expected 0 open gaps after resolve, got code=%d out=%q err=%q", code, out, errOut)
	}

	// 5. Dispositions `false_positive` and `deferred` auto-populate counts, and positional args / bad dispositions fail closed.
	if code, _, _ := run("crosscheck", "record", "positional-arg", "--db", dbPath, "--branch", "feat/bad"); code != 2 {
		t.Fatalf("expected exit 2 on unexpected positional arg, got %d", code)
	}
	if code, _, _ := run("crosscheck", "record", "--db", dbPath, "--repo", "cine-fx", "--branch", "feat/bad", "--finding", "minor|axis|gap|a.go:1|title|bogus_disp"); code != 2 {
		t.Fatalf("expected exit 2 on invalid disposition, got %d", code)
	}
	if code, out, errOut := run(
		"crosscheck", "record",
		"--db", dbPath,
		"--repo", "cine-fx",
		"--branch", "feat/disp-test",
		"--finding", "minor|spec_completeness|gap_layer3_rubric|pkg/a.go:10|Deferred item|deferred",
		"--finding", "minor|spec_completeness|unclassified|pkg/b.go:20|Not a bug|false_positive",
	); code != 0 || !strings.Contains(out, "p2=0b/1m, fixed=0") {
		t.Fatalf("disposition auto-count failed: code=%d out=%q err=%q", code, out, errOut)
	}
}
