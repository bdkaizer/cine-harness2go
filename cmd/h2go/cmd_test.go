package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/config"
	"github.com/bdkaizer/cine-harness2go/internal/core/eval"
	"github.com/bdkaizer/cine-harness2go/internal/core/judge"
	"github.com/bdkaizer/cine-harness2go/internal/core/schedule"
	"github.com/bdkaizer/cine-harness2go/internal/core/store"
)

func runCLICapture(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var outBuf, errBuf bytes.Buffer
	code := dispatch(context.Background(), args, strings.NewReader(""), &outBuf, &errBuf)
	return code, outBuf.String(), errBuf.String()
}

func writeTestConfig(t *testing.T, dir string) (string, string, string, string) {
	t.Helper()
	runsDir := filepath.Join(dir, "runs")
	dbPath := filepath.Join(dir, "charness.db")
	backupDir := filepath.Join(dir, "backups")
	harnessDir := filepath.Join(dir, "base-harness")
	if err := os.MkdirAll(filepath.Join(harnessDir, "skills", "existing"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(harnessDir, "system.md"), []byte("# Base System\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(harnessDir, "skills", "existing", "SKILL.md"), []byte("---\nname: existing\ndescription: base skill\n---\n# Existing\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultProjectConfig()
	cfg.Runtime.RunsDir = runsDir
	cfg.Runtime.DBPath = dbPath
	cfg.Runtime.DBBackupDir = backupDir
	cfg.Runtime.BaseHarness = harnessDir
	cfg.Promote.TargetHarness = harnessDir
	cfg.Promote.Mode = "direct"
	cfg.Promote.MinScoreFrac = 0.0
	cfg.Promote.RequireCIPass = false
	cfg.Promote.RequireCleanStatic = false
	cfg.Promote.RequireLLMJudgePass = false
	cfg.Promote.MinConfidence = "low"
	cfg.Eval.OutputDir = filepath.Join(runsDir, "evals")

	cfgPath := filepath.Join(dir, "charness.json")
	if err := config.SaveProjectConfig(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	return cfgPath, runsDir, dbPath, harnessDir
}

func seedWorkRunDir(t *testing.T, runsDir, name string, allPass bool, ciOK bool) string {
	t.Helper()
	runDir := filepath.Join(runsDir, name)
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		t.Fatal(err)
	}
	meta := map[string]any{
		"suite":        "cine-replay",
		"mode":         "fast",
		"solver_model": "gemini-4-neon-low",
		"started_at":   "2026-12-28T10:00:00Z",
		"finished_at":  "2026-12-28T10:01:00Z",
		"duration_sec": 60.0,
		"results": []map[string]any{
			{
				"id":           "t1",
				"domain":       "core",
				"mode":         "fast",
				"duration_sec": 60.0,
			},
		},
	}
	metaBytes, _ := json.Marshal(meta)
	if err := os.WriteFile(filepath.Join(runDir, "work_summary.json"), metaBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	nPassed := 5
	nCrit := 5
	raw := map[string]any{
		"ci_ok":        ciOK,
		"coverage_pct": 91.5,
		"vet_ok":       true,
		"lint_ok":      true,
	}
	if !allPass {
		nPassed = 3
		raw["failed_tests"] = []any{"TestEdgeCase"}
	}
	if !ciOK {
		raw["ci_output"] = "==> gofmt\nbad.go not formatted\n"
	}
	rows := []judge.Scored{
		{
			TaskID:    "t1",
			Mode:      "work",
			Label:     "work",
			NPassed:   &nPassed,
			NCriteria: &nCrit,
			AllPass:   allPass,
			Raw:       raw,
		},
	}
	jBytes, _ := json.Marshal(rows)
	if err := os.WriteFile(filepath.Join(runDir, "judged.json"), jBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	return runDir
}

func seedLibraryFixture(t *testing.T, runsDir, suite, variant, taskID string) string {
	t.Helper()
	libRoot := filepath.Join(runsDir, "library", suite, variant)
	taskDir := filepath.Join(libRoot, "core", "harnesses", taskID)
	hDir := filepath.Join(taskDir, "harness", "skills", "new-skill")
	if err := os.MkdirAll(hDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(taskDir, "harness", "system.md"), []byte("# Base System\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hDir, "SKILL.md"), []byte("---\nname: new-skill\ndescription: learned skill\n---\n# Learned Skill\nCheck boundaries.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	expMD := "# " + taskID + "\n\n" +
		"- adopted: `agg1`  (run `" + suite + "-agy-agg1/" + taskID + "/agg1`)\n" +
		"- components: 1 skills, 0 sub_agents, 0 scripts, 0 hooks; 100 always-on bytes\n\n" +
		"## Why this was chosen\nCleaner diff.\n\n" +
		"## What each edit did\n" +
		"component: skills/new-skill/SKILL.md\n" +
		"candidates: agg1\n" +
		"change: Added boundary check guidance.\n" +
		"observed: Prevented regression.\n" +
		"verdict: helped\n\n" +
		"## Transferable lesson\n" +
		"- **cue**: Writing boundary tests.\n" +
		"- **lesson**: Always assert boundary inputs explicitly.\n" +
		"- **evidence**: Passed 5/5 checks.\n" +
		"- **confidence**: high — deterministic check.\n"
	if err := os.WriteFile(filepath.Join(taskDir, "EXPERIENCE.md"), []byte(expMD), 0o644); err != nil {
		t.Fatal(err)
	}
	return libRoot
}

func TestCLIConfigSubcommands(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()

	if code, out, _ := runCLICapture(t, "config", "--help"); code != 0 || !strings.Contains(out, "Usage:") {
		t.Fatalf("config --help: code=%d out=%q", code, out)
	}
	if code, _, errOut := runCLICapture(t, "config", "bogus"); code != 2 || !strings.Contains(errOut, "unknown action") {
		t.Fatalf("config bogus: code=%d err=%q", code, errOut)
	}

	outCfg := filepath.Join(tmp, "starter.json")
	if code, out, errOut := runCLICapture(t, "config", "init", "--out", outCfg); code != 0 || !strings.Contains(out, "Wrote starter config") {
		t.Fatalf("config init: code=%d out=%q err=%q", code, out, errOut)
	}
	// Conflict without --force.
	if code, _, errOut := runCLICapture(t, "config", "init", "--out", outCfg); code != 1 || !strings.Contains(errOut, "already exists") {
		t.Fatalf("config init duplicate: code=%d err=%q", code, errOut)
	}
	// Overwrite with --force.
	if code, _, errOut := runCLICapture(t, "config", "init", "--out", outCfg, "--force"); code != 0 {
		t.Fatalf("config init --force: code=%d err=%q", code, errOut)
	}

	// validate (valid + invalid).
	if code, out, errOut := runCLICapture(t, "config", "validate", "--config", outCfg); code != 0 || !strings.Contains(out, "VALID:") {
		t.Fatalf("config validate: code=%d out=%q err=%q", code, out, errOut)
	}
	badCfg := filepath.Join(tmp, "bad.json")
	if err := os.WriteFile(badCfg, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := runCLICapture(t, "config", "validate", "--config", badCfg); code != 1 || !strings.Contains(errOut, "INVALID:") {
		t.Fatalf("config validate bad: code=%d err=%q", code, errOut)
	}

	// show & schema.
	if code, out, errOut := runCLICapture(t, "config", "show", "--config", outCfg); code != 0 || !strings.Contains(out, `"schema_version"`) {
		t.Fatalf("config show: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, errOut := runCLICapture(t, "config", "schema"); code != 0 || !strings.Contains(out, `"properties"`) {
		t.Fatalf("config schema: code=%d out=%q err=%q", code, out, errOut)
	}

	// install --copy to temp dest.
	destCfg := filepath.Join(tmp, "central", "charness.json")
	if code, out, errOut := runCLICapture(t, "config", "install", "--src", outCfg, "--dest", destCfg, "--copy"); code != 0 || !strings.Contains(out, "Installed config") {
		t.Fatalf("config install: code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestCLIDBSubcommands(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	cfgPath, runsDir, dbPath, harnessDir := writeTestConfig(t, tmp)
	seedWorkRunDir(t, runsDir, "work-20261228-a", true, true)
	seedLibraryFixture(t, runsDir, "cine-replay", "k1-agy-test", "t1")

	if code, out, _ := runCLICapture(t, "db", "--help"); code != 0 || !strings.Contains(out, "Usage:") {
		t.Fatalf("db --help: code=%d out=%q", code, out)
	}
	if code, _, errOut := runCLICapture(t, "db", "bogus"); code != 2 || !strings.Contains(errOut, "unknown subcommand") {
		t.Fatalf("db bogus: code=%d err=%q", code, errOut)
	}

	// migrate + --backup + text & --json.
	if code, out, errOut := runCLICapture(t, "db", "migrate", "--config", cfgPath, "--db", dbPath, "--runs-dir", runsDir, "--base-harness", harnessDir, "--backup"); code != 0 || !strings.Contains(out, "Migrated into") {
		t.Fatalf("db migrate: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, errOut := runCLICapture(t, "db", "migrate", "--config", cfgPath, "--db", dbPath, "--runs-dir", runsDir, "--json"); code != 0 || !strings.Contains(out, `"backfill"`) {
		t.Fatalf("db migrate --json: code=%d out=%q err=%q", code, out, errOut)
	}

	// status --json & backup --json.
	if code, out, errOut := runCLICapture(t, "db", "status", "--config", cfgPath, "--db", dbPath, "--json"); code != 0 || !strings.Contains(out, `"schema_version"`) {
		t.Fatalf("db status --json: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, errOut := runCLICapture(t, "db", "backup", "--config", cfgPath, "--db", dbPath, "--json"); code != 0 || !strings.Contains(out, `"latest_path"`) {
		t.Fatalf("db backup --json: code=%d out=%q err=%q", code, out, errOut)
	}

	// restore round-trip + invalid source.
	restoredDB := filepath.Join(tmp, "restored.db")
	if code, out, errOut := runCLICapture(t, "db", "restore", "--config", cfgPath, "--db", restoredDB); code != 0 || !strings.Contains(out, "Restored verified SQLite snapshot") {
		t.Fatalf("db restore: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, _, _ := runCLICapture(t, "db", "restore", "--config", cfgPath, "--from", filepath.Join(tmp, "missing.db"), "--db", restoredDB); code != 1 {
		t.Fatalf("expected db restore failure for missing snapshot, got %d", code)
	}

	// lessons (text & --json).
	if code, _, errOut := runCLICapture(t, "db", "lessons", "--config", cfgPath, "--db", dbPath); code != 0 {
		t.Fatalf("db lessons: code=%d err=%q", code, errOut)
	}
	if code, out, errOut := runCLICapture(t, "db", "lessons", "--config", cfgPath, "--db", dbPath, "--json"); code != 0 || !strings.Contains(out, "[") {
		t.Fatalf("db lessons --json: code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestCLIEvalSubcommands(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	cfgPath, runsDir, dbPath, harnessDir := writeTestConfig(t, tmp)
	runA := seedWorkRunDir(t, runsDir, "work-20261228-a", true, true)
	runB := seedWorkRunDir(t, runsDir, "work-20261228-b", false, false)
	libRoot := seedLibraryFixture(t, runsDir, "cine-replay", "k1-agy-test", "t1")

	// Backfill DB so store-backed eval list/inspect/utility also exercise SQLite paths.
	if code, _, errOut := runCLICapture(t, "db", "migrate", "--config", cfgPath, "--db", dbPath, "--runs-dir", runsDir); code != 0 {
		t.Fatalf("db migrate: code=%d err=%q", code, errOut)
	}

	if code, out, _ := runCLICapture(t, "eval", "--help"); code != 0 || !strings.Contains(out, "Usage:") {
		t.Fatalf("eval --help: code=%d out=%q", code, out)
	}
	if code, _, errOut := runCLICapture(t, "eval", "bogus"); code != 2 || !strings.Contains(errOut, "unknown action") {
		t.Fatalf("eval bogus: code=%d err=%q", code, errOut)
	}

	// list (text & --json).
	if code, out, errOut := runCLICapture(t, "eval", "list", "--config", cfgPath, "--db", dbPath, "--runs-dir", runsDir); code != 0 || !strings.Contains(out, "work-20261228-a") {
		t.Fatalf("eval list: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, errOut := runCLICapture(t, "eval", "list", "--config", cfgPath, "--db", dbPath, "--runs-dir", runsDir, "--json"); code != 0 || !strings.Contains(out, "work-20261228-b") {
		t.Fatalf("eval list --json: code=%d out=%q err=%q", code, out, errOut)
	}

	// inspect (missing --run, disk text, disk --json, store fallback).
	if code, _, _ := runCLICapture(t, "eval", "inspect", "--config", cfgPath); code != 2 {
		t.Fatalf("expected exit 2 for missing --run, got %d", code)
	}
	if code, out, errOut := runCLICapture(t, "eval", "inspect", "--config", cfgPath, "--run", runA); code != 0 || !strings.Contains(out, "Eval Comparison Report") {
		t.Fatalf("eval inspect text: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, errOut := runCLICapture(t, "eval", "inspect", "--config", cfgPath, "--db", dbPath, "--run", "work-20261228-a", "--json"); code != 0 || !strings.Contains(out, `"work-20261228-a"`) {
		t.Fatalf("eval inspect store --json: code=%d out=%q err=%q", code, out, errOut)
	}

	// compare (<2 runs error, --no-save text, save + --json).
	if code, _, _ := runCLICapture(t, "eval", "compare", "--config", cfgPath, "--run", runA); code != 2 {
		t.Fatalf("expected exit 2 for <2 runs, got %d", code)
	}
	if code, out, errOut := runCLICapture(t, "eval", "compare", "--config", cfgPath, "--run", runA, "--run", runB, "--label", "A,B", "--no-save"); code != 0 || !strings.Contains(out, "Eval Comparison Report") {
		t.Fatalf("eval compare --no-save: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, errOut := runCLICapture(t, "eval", "compare", "--config", cfgPath, "--run", runA+","+runB, "--json"); code != 0 || !strings.Contains(out, `"rows"`) {
		t.Fatalf("eval compare save --json: code=%d out=%q err=%q", code, out, errOut)
	}

	// diagnose (clean run, failing run text & --json, missing --run).
	if code, _, _ := runCLICapture(t, "eval", "diagnose"); code != 2 {
		t.Fatalf("expected exit 2 for diagnose without --run, got %d", code)
	}
	if code, out, errOut := runCLICapture(t, "eval", "diagnose", "--run", runA); code != 0 || !strings.Contains(out, "No failures or prompt gaps") {
		t.Fatalf("eval diagnose clean: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, errOut := runCLICapture(t, "eval", "diagnose", "--run", runB); code != 0 || !strings.Contains(out, "[CI_FAILURE]") {
		t.Fatalf("eval diagnose fail: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, errOut := runCLICapture(t, "eval", "diagnose", "--run", runB, "--json"); code != 0 || !strings.Contains(out, `"ci_failure"`) {
		t.Fatalf("eval diagnose --json: code=%d out=%q err=%q", code, out, errOut)
	}

	// lessons (explicit --library & auto-discovery, text & --json).
	if code, out, errOut := runCLICapture(t, "eval", "lessons", "--config", cfgPath, "--library", libRoot, "--base-harness", harnessDir); code != 0 || !strings.Contains(out, "Always assert boundary inputs") {
		t.Fatalf("eval lessons explicit: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, errOut := runCLICapture(t, "eval", "lessons", "--config", cfgPath, "--json"); code != 0 || !strings.Contains(out, "skills/new-skill/SKILL.md") {
		t.Fatalf("eval lessons auto --json: code=%d out=%q err=%q", code, out, errOut)
	}

	// utility (text & --json).
	if code, out, errOut := runCLICapture(t, "eval", "utility", "--config", cfgPath, "--db", dbPath, "--target-harness", harnessDir); code != 0 || !strings.Contains(out, "Utility") {
		t.Fatalf("eval utility text: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, errOut := runCLICapture(t, "eval", "utility", "--config", cfgPath, "--db", dbPath, "--target-harness", harnessDir, "--json"); code != 0 || !strings.Contains(out, `"components"`) {
		t.Fatalf("eval utility --json: code=%d out=%q err=%q", code, out, errOut)
	}

	// multiStringFlag String/Set.
	var mf multiStringFlag
	_ = mf.Set("a, b ,c")
	if mf.String() != "a,b,c" {
		t.Fatalf("unexpected multiStringFlag: %q", mf.String())
	}
}

func TestCLIPromoteLifecycle(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	cfgPath, runsDir, _, harnessDir := writeTestConfig(t, tmp)
	libRoot := seedLibraryFixture(t, runsDir, "cine-replay", "k1-agy-test", "t1")

	// Also place a matching adapt judged.json so matchJudgedForLibrary is exercised.
	adaptDir := filepath.Join(runsDir, "adapt", "cine-replay-agy-agg1-test")
	if err := os.MkdirAll(adaptDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(adaptDir, "judged.json"), []byte("[]"), 0o644); err != nil {
		t.Fatal(err)
	}
	matched := matchJudgedForLibrary(runsDir, eval.LibrarySummary{Suite: "cine-replay", Variant: "k1-agy-test"})
	if !strings.HasSuffix(matched, "judged.json") {
		t.Fatalf("expected matchJudgedForLibrary to find judged.json, got %q", matched)
	}

	if code, out, _ := runCLICapture(t, "promote", "--help"); code != 0 || !strings.Contains(out, "Usage:") {
		t.Fatalf("promote --help: code=%d out=%q", code, out)
	}
	if code, _, errOut := runCLICapture(t, "promote", "bogus"); code != 2 || !strings.Contains(errOut, "unknown action") {
		t.Fatalf("promote bogus: code=%d err=%q", code, errOut)
	}

	// list (text & --json).
	if code, out, errOut := runCLICapture(t, "promote", "list", "--config", cfgPath, "--library", libRoot); code != 0 || !strings.Contains(out, "[ELIGIBLE]") {
		t.Fatalf("promote list: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, errOut := runCLICapture(t, "promote", "list", "--config", cfgPath, "--json"); code != 0 || !strings.Contains(out, `"eligible"`) {
		t.Fatalf("promote list --json: code=%d out=%q err=%q", code, out, errOut)
	}

	// plan (direct mode, --json to capture proposal ID).
	code, out, errOut := runCLICapture(t, "promote", "plan", "--config", cfgPath, "--library", libRoot, "--mode", "direct", "--json")
	if code != 0 {
		t.Fatalf("promote plan: code=%d out=%q err=%q", code, out, errOut)
	}
	var prop struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(out), &prop); err != nil || prop.ID == "" {
		t.Fatalf("failed to parse proposal ID from %q: %v", out, err)
	}

	// show (text & --json & missing arg).
	if code, _, _ := runCLICapture(t, "promote", "show", "--config", cfgPath); code != 2 {
		t.Fatalf("expected exit 2 for show without ID, got %d", code)
	}
	if code, out, errOut := runCLICapture(t, "promote", "show", "--config", cfgPath, prop.ID); code != 0 || !strings.Contains(out, prop.ID) {
		t.Fatalf("promote show: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, errOut := runCLICapture(t, "promote", "show", "--config", cfgPath, "--json", prop.ID); code != 0 || !strings.Contains(out, prop.ID) {
		t.Fatalf("promote show --json: code=%d out=%q err=%q", code, out, errOut)
	}

	// apply.
	if code, out, errOut := runCLICapture(t, "promote", "apply", "--config", cfgPath, prop.ID); code != 0 || !strings.Contains(out, "Applied "+prop.ID) {
		t.Fatalf("promote apply: code=%d out=%q err=%q", code, out, errOut)
	}
	if _, err := os.Stat(filepath.Join(harnessDir, "skills", "new-skill", "SKILL.md")); err != nil {
		t.Fatalf("expected promoted skill in target harness: %v", err)
	}

	// history (text & --json).
	if code, out, errOut := runCLICapture(t, "promote", "history", "--config", cfgPath); code != 0 || !strings.Contains(out, prop.ID) {
		t.Fatalf("promote history: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, errOut := runCLICapture(t, "promote", "history", "--config", cfgPath, "--json"); code != 0 || !strings.Contains(out, prop.ID) {
		t.Fatalf("promote history --json: code=%d out=%q err=%q", code, out, errOut)
	}

	// rollback.
	if code, out, errOut := runCLICapture(t, "promote", "rollback", "--config", cfgPath, prop.ID); code != 0 || !strings.Contains(out, "Rolled back "+prop.ID) {
		t.Fatalf("promote rollback: code=%d out=%q err=%q", code, out, errOut)
	}
	if _, err := os.Stat(filepath.Join(harnessDir, "skills", "new-skill", "SKILL.md")); !os.IsNotExist(err) {
		t.Fatalf("expected promoted skill to be removed after rollback, err=%v", err)
	}
}

func TestCLIGemVMAndMainHelpers(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	cfgPath, _, dbPath, _ := writeTestConfig(t, tmp)

	// Seed a VM dispatch in SQLite and verify `gemvm status` text & --json.
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertDispatch(context.Background(), store.VMDispatchRecord{
		DispatchID: "d-001",
		Repo:       "cine-fx",
		Branch:     "feat/test",
		Status:     "verified",
		CreatedAt:  "2026-12-28T10:00:00Z",
		UpdatedAt:  "2026-12-28T10:05:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	if code, out, _ := runCLICapture(t, "gemvm", "--help"); code != 0 || !strings.Contains(out, "Usage:") {
		t.Fatalf("gemvm --help: code=%d out=%q", code, out)
	}
	if code, _, errOut := runCLICapture(t, "gemvm", "bogus"); code != 2 || !strings.Contains(errOut, "unknown subcommand") {
		t.Fatalf("gemvm bogus: code=%d err=%q", code, errOut)
	}
	if code, out, errOut := runCLICapture(t, "gemvm", "status", "--config", cfgPath, "--db", dbPath); code != 0 || !strings.Contains(out, "d-001") {
		t.Fatalf("gemvm status: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, errOut := runCLICapture(t, "gemvm", "status", "--config", cfgPath, "--db", dbPath, "--json"); code != 0 || !strings.Contains(out, "d-001") {
		t.Fatalf("gemvm status --json: code=%d out=%q err=%q", code, out, errOut)
	}

	// shouldAutoBackup & buildGemVMLLMJudgeOptions.
	cfg := config.DefaultProjectConfig()
	if !shouldAutoBackup(cfg) {
		t.Fatalf("expected default shouldAutoBackup=true")
	}
	fVal := false
	cfg.GemVM.AutoBackup = &fVal
	if shouldAutoBackup(cfg) {
		t.Fatalf("expected shouldAutoBackup=false when explicitly disabled")
	}
	rt := cfg.ToRuntime(tmp)
	opts, err := buildGemVMLLMJudgeOptions(cfg, rt, false, false, "", "", true)
	if err != nil || opts != nil {
		t.Fatalf("expected nil options when judge disabled, got (%+v, %v)", opts, err)
	}
	opts, err = buildGemVMLLMJudgeOptions(cfg, rt, true, true, "", "", true)
	if err != nil || opts == nil || !opts.FailFirst {
		t.Fatalf("expected enabled offline LLMJudgeOptions, got (%+v, %v)", opts, err)
	}

	// printVerifyFailures.
	var vfBuf bytes.Buffer
	printVerifyFailures(&vfBuf, map[string]any{
		"n_passed":     2,
		"n_criteria":   4,
		"failed_tests": []string{"TestOne", "TestTwo"},
	})
	if !strings.Contains(vfBuf.String(), "2/4") || !strings.Contains(vfBuf.String(), "TestOne") {
		t.Fatalf("unexpected printVerifyFailures output: %q", vfBuf.String())
	}

	// parseOptionalInt & parseIntCSV.
	if p, err := parseOptionalInt(""); err != nil || p != nil {
		t.Fatalf("parseOptionalInt empty: (%v, %v)", p, err)
	}
	if p, err := parseOptionalInt("42"); err != nil || p == nil || *p != 42 {
		t.Fatalf("parseOptionalInt 42: (%v, %v)", p, err)
	}
	if _, err := parseOptionalInt("nope"); err == nil {
		t.Fatalf("expected error on invalid int")
	}
	if ks, err := parseIntCSV("1, 2, 3"); err != nil || len(ks) != 3 || ks[2] != 3 {
		t.Fatalf("parseIntCSV valid: (%v, %v)", ks, err)
	}
	if _, err := parseIntCSV("1,0"); err == nil {
		t.Fatalf("expected error on non-positive int in parseIntCSV")
	}

	// checkOrWriteIdentity (write, match, mismatch).
	idDir := filepath.Join(tmp, "id-check")
	cf1 := &cellFlags{solverModel: "m1", proposerModel: "p1", selectorModel: "s1", judgeModel: "j1"}
	cf2 := &cellFlags{solverModel: "m2", proposerModel: "p1", selectorModel: "s1", judgeModel: "j1"}
	stream := schedule.OrderedStream{
		DomainOrder: []string{"core"},
		ByDomain:    map[string][]string{"core": {"t1"}},
	}
	seed := 7
	if err := checkOrWriteIdentity(idDir, cf1, "dev", stream, 1, []string{"core"}, &seed); err != nil {
		t.Fatalf("checkOrWriteIdentity initial: %v", err)
	}
	if err := checkOrWriteIdentity(idDir, cf1, "dev", stream, 1, []string{"core"}, &seed); err != nil {
		t.Fatalf("checkOrWriteIdentity match: %v", err)
	}
	if err := checkOrWriteIdentity(idDir, cf2, "dev", stream, 1, []string{"core"}, &seed); err == nil {
		t.Fatalf("expected identity mismatch error")
	}

	// fileSizeBytes & collectCuratorAuditUsage.
	if fileSizeBytes("") != 0 || fileSizeBytes(tmp) != 0 {
		t.Fatalf("expected 0 for empty/dir in fileSizeBytes")
	}
	auditDir := filepath.Join(tmp, "curator-audit")
	if err := os.MkdirAll(auditDir, 0o755); err != nil {
		t.Fatal(err)
	}
	metaPath := filepath.Join(auditDir, "s1.meta.json")
	if err := os.WriteFile(metaPath, []byte(`{"cost_usd":0.25,"tokens":{"input_tokens":100,"output_tokens":50,"thinking_tokens":20,"cache_read_tokens":10}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if fileSizeBytes(metaPath) == 0 {
		t.Fatalf("expected non-zero fileSizeBytes for regular file")
	}
	usage := collectCuratorAuditUsage(auditDir, time.Now().Add(-time.Minute))
	if usage.Sessions != 1 || usage.TotalTokens != 170 || usage.SpendUSD != 0.25 {
		t.Fatalf("unexpected curator audit usage: %+v", usage)
	}
}

func TestCLIIntegratePackWorkspaceAndReport(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	cfgPath, runsDir, _, harnessDir := writeTestConfig(t, tmp)

	// 1. `integrate` with a temp git repo and a worker branch.
	repoDir := filepath.Join(tmp, "int-repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, repoDir, "init", "-q")
	runGit(t, repoDir, "config", "user.name", "Test")
	runGit(t, repoDir, "config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(repoDir, "go.mod"), []byte("module example.com/int\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "a.go"), []byte("package intpkg\n\nfunc A() int { return 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repoDir, "add", "-A")
	runGit(t, repoDir, "commit", "-q", "-m", "base")
	baseBranch := runGit(t, repoDir, "rev-parse", "--abbrev-ref", "HEAD")

	runGit(t, repoDir, "checkout", "-q", "-b", "worker-1")
	if err := os.WriteFile(filepath.Join(repoDir, "b.go"), []byte("package intpkg\n\nfunc B() int { return 2 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repoDir, "add", "-A")
	runGit(t, repoDir, "commit", "-q", "-m", "add B")
	runGit(t, repoDir, "checkout", "-q", baseBranch)

	if code, _, _ := runCLICapture(t, "integrate", "--help"); code != 0 {
		t.Fatalf("integrate --help failed: %d", code)
	}
	if code, out, errOut := runCLICapture(t, "integrate",
		"--config", cfgPath,
		"--repo", repoDir,
		"--base-ref", baseBranch,
		"--branch", "feat/integrated",
		"--branches", "worker-1",
		"--skip-ci",
	); code != 0 || !strings.Contains(out, "Integrated 1 branch(es)") {
		t.Fatalf("integrate failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, errOut := runCLICapture(t, "integrate",
		"--config", cfgPath,
		"--repo", repoDir,
		"--base-ref", baseBranch,
		"--branch", "feat/integrated-json",
		"--branches", "worker-1",
		"--skip-ci",
		"--json",
	); code != 0 || !strings.Contains(out, `"feat/integrated-json"`) {
		t.Fatalf("integrate --json failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// 2. `pack-workspace` using hermetic stub binaries.
	fakePack := filepath.Join(tmp, "fake-gem-pack.sh")
	fakeSync := filepath.Join(tmp, "fake-graph-sync.sh")
	if err := os.WriteFile(fakePack, []byte("#!/usr/bin/env bash\necho \"packed ok\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fakeSync, []byte("#!/usr/bin/env bash\necho \"synced ok\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := runCLICapture(t, "pack-workspace", "--help"); code != 0 {
		t.Fatalf("pack-workspace --help failed: %d", code)
	}
	if code, out, errOut := runCLICapture(t, "pack-workspace",
		"--config", cfgPath,
		"--bin", fakePack,
		"--graph-sync-bin", fakeSync,
		"--repos", tmp,
		"--out", filepath.Join(tmp, "ws.tar.gz"),
		"--scip-out", filepath.Join(tmp, "scip.tar.xz"),
		"--no-fetch",
	); code != 0 || !strings.Contains(out, "packed ok") || !strings.Contains(out, "synced ok") {
		t.Fatalf("pack-workspace failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// 3. `report` and `judge` on a packed manifest.
	bundlePath := filepath.Join(tmp, "int.bundle")
	manifestPath := filepath.Join(tmp, "tasks.json")
	if code, _, errOut := runCLICapture(t, "pack",
		"--repo", repoDir,
		"--out", bundlePath,
		"--manifest", manifestPath,
		"--id", "int-1",
		"--domain", "core",
		"--prompt", "Add C() returning 3.",
	); code != 0 {
		t.Fatalf("pack failed: code=%d err=%q", code, errOut)
	}
	if code, _, _ := runCLICapture(t, "report", "--help"); code != 0 {
		t.Fatalf("report --help failed: %d", code)
	}
	if code, _, _ := runCLICapture(t, "report", "--k", "bad"); code != 2 {
		t.Fatalf("expected exit 2 for bad --k in report, got %d", code)
	}
	if code, _, errOut := runCLICapture(t, "report",
		"--config", cfgPath,
		"--manifest", manifestPath,
		"--base-harness", harnessDir,
		"--runs-dir", runsDir,
		"--k", "1",
		"--modes", "parallel",
	); code != 1 || !strings.Contains(errOut, "nothing to report") {
		t.Fatalf("expected 'nothing to report' for empty run, got code=%d err=%q", code, errOut)
	}
	// Seed a judged.json under adapt/godev-agy-agg1 and re-run `report`.
	nsDir := filepath.Join(runsDir, "adapt", "godev-agy-agg1")
	if err := os.MkdirAll(nsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	np, nc := 4, 4
	jBytes, _ := json.Marshal([]judge.Scored{{
		TaskID:    "int-1",
		Mode:      "agg",
		K:         1,
		Label:     "agg1",
		NPassed:   &np,
		NCriteria: &nc,
		AllPass:   true,
	}})
	if err := os.WriteFile(filepath.Join(nsDir, "judged.json"), jBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := runCLICapture(t, "report",
		"--config", cfgPath,
		"--manifest", manifestPath,
		"--base-harness", harnessDir,
		"--runs-dir", runsDir,
		"--k", "1",
		"--modes", "parallel",
	); code != 0 || !strings.Contains(out, "k=1") {
		t.Fatalf("report seeded run failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, _, _ := runCLICapture(t, "judge", "--help"); code != 0 {
		t.Fatalf("judge --help failed: %d", code)
	}
	if code, _, _ := runCLICapture(t, "judge", "--k", "0"); code == 0 {
		t.Fatalf("expected non-zero exit for invalid --k in judge, got 0")
	}

	// 4. `gemvm` subcommand help and validation paths.
	for _, sub := range []string{"pack", "ingest", "integrate", "land"} {
		if code, _, _ := runCLICapture(t, "gemvm", sub, "--help"); code != 0 {
			t.Fatalf("gemvm %s --help failed: %d", sub, code)
		}
	}
	if code, _, _ := runCLICapture(t, "gemvm", "pack", "--config", cfgPath); code != 2 {
		t.Fatalf("expected exit 2 for gemvm pack without repo/prompt, got %d", code)
	}
	if code, _, _ := runCLICapture(t, "gemvm", "integrate", "--config", cfgPath); code != 2 {
		t.Fatalf("expected exit 2 for gemvm integrate without dispatch id, got %d", code)
	}
}
