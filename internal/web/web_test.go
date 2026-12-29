package web_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bdkaizer/cine-harness2go/internal/config"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
	"github.com/bdkaizer/cine-harness2go/internal/web"
)

func TestCheckBindAddrGuard(t *testing.T) {
	t.Parallel()

	if err := web.CheckBindAddr("127.0.0.1:8787", false); err != nil {
		t.Fatalf("loopback should be allowed: %v", err)
	}
	if err := web.CheckBindAddr("localhost:8787", false); err != nil {
		t.Fatalf("localhost should be allowed: %v", err)
	}
	if err := web.CheckBindAddr("0.0.0.0:8787", false); err == nil {
		t.Fatalf("0.0.0.0 should be rejected without allowRemote")
	}
	if err := web.CheckBindAddr("0.0.0.0:8787", true); err != nil {
		t.Fatalf("0.0.0.0 should be allowed with allowRemote: %v", err)
	}
}

func TestWebAPIConfigHarnessJobsAndUI(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	surf := tree.AgySurface()

	// Seed a valid base harness under tmp/harnesses/demo-base.
	hDir := filepath.Join(tmp, "harnesses", "demo-base")
	baseTree := tree.Tree{
		"system.md":        "# System\nBe concise.\n",
		"guardrails.md":    "# Guardrails\n",
		"memory.md":        "# Memory\n",
		"tool_guidance.md": "# Tools\n",
	}
	if err := tree.WriteTree(surf, baseTree, hDir, false); err != nil {
		t.Fatal(err)
	}

	// Seed a valid charness.json.
	cfg := config.DefaultProjectConfig()
	cfg.Runtime.BaseHarness = "./harnesses/demo-base"
	cfg.Promote.TargetHarness = "./harnesses/demo-base"
	cfg.Promote.MinScoreFrac = 0
	cfg.Promote.RequireCIPass = false
	cfg.Promote.RequireCleanStatic = false
	cfg.Promote.RequireLLMJudgePass = false
	cfg.Promote.MaxBlockingFindings = nil
	cfgPath := filepath.Join(tmp, "charness.json")
	if err := config.SaveProjectConfig(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}

	// Seed a fake library entry for lesson discovery + promotion staging.
	libEntryDir := filepath.Join(tmp, "runs", "library", "demo", "k1-agy", "agg", "core", "harnesses", "task-1")
	candTree := tree.Tree{
		"system.md":                 baseTree["system.md"],
		"guardrails.md":             baseTree["guardrails.md"],
		"memory.md":                 baseTree["memory.md"],
		"tool_guidance.md":          baseTree["tool_guidance.md"],
		"skills/go-checks/SKILL.md": "---\nname: go-checks\ndescription: Go checks skill\n---\n\nAlways run go test -race.\n",
	}
	if err := tree.WriteTree(surf, candTree, filepath.Join(libEntryDir, "harness"), false); err != nil {
		t.Fatal(err)
	}
	expMD := "# task-1\n\n- adopted: `agg1`\n\n## What each edit did\ncomponent: skills/go-checks/SKILL.md\ncandidates: agg1\nchange: Added go-checks skill.\nobserved: Helped.\nverdict: helped\n\n## Transferable lesson\n- **cue**: Running Go tests.\n- **lesson**: Run go test -race.\n- **evidence**: 2/2 runs.\n- **confidence**: high\n"
	if err := os.WriteFile(filepath.Join(libEntryDir, "EXPERIENCE.md"), []byte(expMD), 0o644); err != nil {
		t.Fatal(err)
	}

	srv, err := web.NewServer(web.Options{
		ConfigPath: cfgPath,
		BaseDir:    tmp,
		Addr:       "127.0.0.1:0",
		Dispatch: func(_ context.Context, args []string, stdout, _ io.Writer) int {
			_, _ = fmt.Fprintf(stdout, "ran args: %s\n", strings.Join(args, " "))
			return 0
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Embedded UI serves index.html.
	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "charness2go") {
		t.Fatalf("UI index failed: status=%d", resp.StatusCode)
	}

	// 2. Overview & Config GET/PUT/validate.
	getJSON := func(path string) map[string]any {
		t.Helper()
		r, gErr := http.Get(ts.URL + path)
		if gErr != nil {
			t.Fatalf("GET %s: %v", path, gErr)
		}
		defer func() { _ = r.Body.Close() }()
		if r.StatusCode != http.StatusOK {
			b, _ := io.ReadAll(r.Body)
			t.Fatalf("GET %s status=%d body=%s", path, r.StatusCode, string(b))
		}
		var out map[string]any
		if uErr := json.NewDecoder(r.Body).Decode(&out); uErr != nil {
			t.Fatalf("decode %s: %v", path, uErr)
		}
		return out
	}

	ov := getJSON("/api/overview")
	if ov["library_count"] != float64(1) {
		t.Fatalf("expected library_count=1, got %+v", ov)
	}

	// PUT invalid config returns 400.
	badReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/config", strings.NewReader(`{"schema_version":99}`))
	badReq.Header.Set("Content-Type", "application/json")
	badResp, err := http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid config, got %d", badResp.StatusCode)
	}

	// 3. Harness list, edit file, and validate.
	harnesses := getJSON("/api/harnesses")
	if len(harnesses["harnesses"].([]any)) != 1 {
		t.Fatalf("expected 1 harness, got %+v", harnesses)
	}
	putFileBody, _ := json.Marshal(map[string]any{
		"path":    "memory.md",
		"content": "# Memory\n- Prefer pure Go.\n",
	})
	putReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/harnesses/demo-base/file", bytes.NewReader(putFileBody))
	putReq.Header.Set("Content-Type", "application/json")
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil || putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT harness file failed: resp=%v err=%v", putResp, err)
	}
	_ = putResp.Body.Close()

	valResp, err := http.Post(ts.URL+"/api/harnesses/demo-base/validate", "application/json", nil)
	if err != nil || valResp.StatusCode != http.StatusOK {
		t.Fatalf("validate harness failed: resp=%v err=%v", valResp, err)
	}
	var valDoc map[string]any
	_ = json.NewDecoder(valResp.Body).Decode(&valDoc)
	_ = valResp.Body.Close()
	if valid, _ := valDoc["valid"].(bool); !valid {
		t.Fatalf("expected valid harness, got %+v", valDoc)
	}

	// 4. Libraries & Promotion plan -> apply -> rollback.
	libs := getJSON("/api/libraries")
	if len(libs["eligible"].([]any)) != 1 {
		t.Fatalf("expected 1 eligible lesson, got %+v", libs)
	}

	planResp, err := http.Post(ts.URL+"/api/promotions/plan", "application/json", strings.NewReader(`{"mode":"direct"}`))
	if err != nil || planResp.StatusCode != http.StatusOK {
		t.Fatalf("plan promotion failed: resp=%v err=%v", planResp, err)
	}
	var planDoc struct {
		Proposal struct {
			ID string `json:"id"`
		} `json:"proposal"`
	}
	_ = json.NewDecoder(planResp.Body).Decode(&planDoc)
	_ = planResp.Body.Close()
	if planDoc.Proposal.ID == "" {
		t.Fatalf("missing staged proposal ID")
	}

	applyResp, err := http.Post(ts.URL+"/api/promotions/"+planDoc.Proposal.ID+"/apply", "application/json", nil)
	if err != nil || applyResp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(applyResp.Body)
		t.Fatalf("apply promotion failed: status=%d body=%s err=%v", applyResp.StatusCode, string(b), err)
	}
	_ = applyResp.Body.Close()

	if _, err := os.Stat(filepath.Join(hDir, "skills", "go-checks", "SKILL.md")); err != nil {
		t.Fatalf("expected skill applied to harness: %v", err)
	}

	rbResp, err := http.Post(ts.URL+"/api/promotions/"+planDoc.Proposal.ID+"/rollback", "application/json", nil)
	if err != nil || rbResp.StatusCode != http.StatusOK {
		t.Fatalf("rollback failed: resp=%v err=%v", rbResp, err)
	}
	_ = rbResp.Body.Close()

	// 5. Async Job launch + SSE stream.
	jobResp, err := http.Post(ts.URL+"/api/jobs", "application/json", strings.NewReader(`{"kind":"check","offline":true}`))
	if err != nil || jobResp.StatusCode != http.StatusAccepted {
		t.Fatalf("start job failed: resp=%v err=%v", jobResp, err)
	}
	var startedJob struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(jobResp.Body).Decode(&startedJob)
	_ = jobResp.Body.Close()

	evResp, err := http.Get(ts.URL + "/api/jobs/" + startedJob.ID + "/events")
	if err != nil || evResp.StatusCode != http.StatusOK {
		t.Fatalf("SSE events failed: resp=%v err=%v", evResp, err)
	}
	evBytes, _ := io.ReadAll(evResp.Body)
	_ = evResp.Body.Close()
	if !strings.Contains(string(evBytes), "ran args: check") {
		t.Fatalf("expected job log in SSE stream, got:\n%s", string(evBytes))
	}

	// 6. Dismiss lesson + Stage Prune removal proposal.
	disResp, err := http.Post(ts.URL+"/api/libraries/dismiss", "application/json", strings.NewReader(`{"id":"k1-agy/agg/core/task-1","dismissed":true}`))
	if err != nil || disResp.StatusCode != http.StatusOK {
		t.Fatalf("dismiss lesson failed: resp=%v err=%v", disResp, err)
	}
	_ = disResp.Body.Close()

	pruneResp, err := http.Post(ts.URL+"/api/promotions/prune", "application/json", strings.NewReader(`{"remove_lines":{"memory.md":[2]},"rationale":"Drop test rule"}`))
	if err != nil || pruneResp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(pruneResp.Body)
		t.Fatalf("prune endpoint failed: status=%d body=%s err=%v", pruneResp.StatusCode, string(b), err)
	}
	_ = pruneResp.Body.Close()
}

func TestWebAPIEvalUtility(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	surf := tree.AgySurface()

	hDir := filepath.Join(tmp, "harnesses", "demo-base")
	baseTree := tree.Tree{
		"system.md":                    "# System\nBe concise.\n",
		"guardrails.md":                "# Guardrails\n- Trigger `unused-skill` when needed.\n",
		"memory.md":                    "# Memory\n",
		"tool_guidance.md":             "# Tools\n",
		"skills/unused-skill/SKILL.md": "---\nname: unused-skill\ndescription: Unused skill\n---\n\nBody.\n",
	}
	if err := tree.WriteTree(surf, baseTree, hDir, false); err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultProjectConfig()
	cfg.Runtime.BaseHarness = "./harnesses/demo-base"
	cfg.Promote.TargetHarness = "./harnesses/demo-base"
	cfgPath := filepath.Join(tmp, "charness.json")
	if err := config.SaveProjectConfig(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}

	srv, err := web.NewServer(web.Options{
		ConfigPath: cfgPath,
		BaseDir:    tmp,
		DBPath:     filepath.Join(tmp, "charness.db"),
		Addr:       "127.0.0.1:0",
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/eval/utility?min_eligible=1")
	if err != nil {
		t.Fatalf("GET /api/eval/utility: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, string(b))
	}
	var doc struct {
		Report struct {
			Components []struct {
				ComponentPath  string `json:"component_path"`
				TriggerLineNum int    `json:"trigger_line_num"`
			} `json:"components"`
		} `json:"report"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(doc.Report.Components) != 1 || doc.Report.Components[0].ComponentPath != "skills/unused-skill/SKILL.md" || doc.Report.Components[0].TriggerLineNum != 2 {
		t.Fatalf("unexpected components in utility response: %+v", doc.Report.Components)
	}
}

func TestWebAPIRoutesAndReadEndpoints(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	surf := tree.AgySurface()

	hDir := filepath.Join(tmp, "harnesses", "demo-base")
	if err := tree.WriteTree(surf, tree.Tree{
		"system.md":        "# System\n",
		"guardrails.md":    "# Guardrails\n",
		"memory.md":        "# Memory\n",
		"tool_guidance.md": "# Tools\n",
	}, hDir, false); err != nil {
		t.Fatal(err)
	}

	// Seed a work run directory so /api/runs, /api/runs/{kind}/{id}, findings, diagnose, and compare work.
	runDir := filepath.Join(tmp, "runs", "work-demo-1")
	if err := os.MkdirAll(filepath.Join(runDir, "t1", "rollout"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runDir, "t1", "rollout", "patch.diff"), []byte("diff --git a/a.go b/a.go\n+func A() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	workSummary := `{"suite":"demo","mode":"fast","results":[{"id":"t1","domain":"core","mode":"fast","duration_sec":12}]}`
	if err := os.WriteFile(filepath.Join(runDir, "work_summary.json"), []byte(workSummary), 0o644); err != nil {
		t.Fatal(err)
	}
	judged := `[{"task_id":"t1","mode":"work","label":"fast","n_passed":4,"n_criteria":5,"all_pass":false,"raw":{"failed_tests":["TestX"]}}]`
	if err := os.WriteFile(filepath.Join(runDir, "judged.json"), []byte(judged), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultProjectConfig()
	cfg.Runtime.BaseHarness = "./harnesses/demo-base"
	cfg.Promote.TargetHarness = "./harnesses/demo-base"
	cfg.Suites = map[string]config.SuiteConfig{
		"demo": {Manifest: "./tasks.json", BaseHarness: "./harnesses/demo-base"},
	}
	cfgPath := filepath.Join(tmp, "charness.json")
	if err := config.SaveProjectConfig(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}

	srv, err := web.NewServer(web.Options{
		ConfigPath: cfgPath,
		BaseDir:    tmp,
		DBPath:     filepath.Join(tmp, "charness.db"),
		Addr:       "127.0.0.1:0",
		Dispatch: func(_ context.Context, args []string, stdout, _ io.Writer) int {
			_, _ = fmt.Fprintf(stdout, "ok %s\n", strings.Join(args, " "))
			return 0
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer func() { _ = srv.Close() }()
	if srv.Addr() != "127.0.0.1:0" {
		t.Fatalf("unexpected Addr: %q", srv.Addr())
	}

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	getExpect := func(path string, wantStatus int) {
		t.Helper()
		resp, gErr := http.Get(ts.URL + path)
		if gErr != nil {
			t.Fatalf("GET %s: %v", path, gErr)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != wantStatus {
			t.Fatalf("GET %s: status=%d want=%d body=%s", path, resp.StatusCode, wantStatus, string(b))
		}
	}

	getExpect("/api/config", http.StatusOK)
	getExpect("/api/config/schema", http.StatusOK)
	getExpect("/api/suites", http.StatusOK)
	getExpect("/api/suites/demo", http.StatusOK)
	getExpect("/api/suites/missing", http.StatusNotFound)
	getExpect("/api/runs", http.StatusOK)
	getExpect("/api/runs/work/work-demo-1", http.StatusOK)
	getExpect("/api/runs/work/work-demo-1/findings", http.StatusOK)
	getExpect("/api/runs/work/work-demo-1/diagnose", http.StatusOK)
	getExpect("/api/runs/work/work-demo-1/patch/t1", http.StatusOK)
	getExpect("/api/jobs", http.StatusOK)
	getExpect("/api/jobs/nonexistent", http.StatusNotFound)
	getExpect("/api/evals", http.StatusOK)
	getExpect("/api/evals/nonexistent", http.StatusNotFound)
	getExpect("/api/promotions", http.StatusOK)
	getExpect("/api/promotions/ledger", http.StatusOK)
	getExpect("/api/promotions/nonexistent", http.StatusNotFound)
	getExpect("/api/harnesses/demo-base", http.StatusOK)
	getExpect("/api/gemvm/repos", http.StatusOK)

	// POST /api/config/validate and POST /api/evals/compare.
	postJSON := func(path string, body string, wantStatus int) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, ts.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, pErr := http.DefaultClient.Do(req)
		if pErr != nil {
			t.Fatalf("POST %s: %v", path, pErr)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != wantStatus {
			t.Fatalf("POST %s: status=%d want=%d body=%s", path, resp.StatusCode, wantStatus, string(b))
		}
	}
	cfgRaw, _ := os.ReadFile(cfgPath)
	postJSON("/api/config/validate", string(cfgRaw), http.StatusOK)
	postJSON("/api/evals/compare", fmt.Sprintf(`{"runs":[{"path":%q,"label":"r1"},{"path":%q,"label":"r2"}]}`, runDir, runDir), http.StatusOK)
}
