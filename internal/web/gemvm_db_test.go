package web

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/config"
	"github.com/bdkaizer/cine-harness2go/internal/core/store"
	"github.com/bdkaizer/cine-harness2go/internal/procx"
)

func TestWebGemVMAndSQLiteDBEndpoints(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "charness.db")
	backupDir := filepath.Join(tmp, "state")
	inDir := filepath.Join(tmp, "gem-in")
	outDir := filepath.Join(tmp, "gem-out")
	reposRoot := filepath.Join(tmp, "repos")
	repoDir := filepath.Join(reposRoot, "demo-repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Create a tiny git repo so PackVMDispatch resolves base_sha cleanly.
	ctx := context.Background()
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"config", "user.name", "Test"},
		{"config", "user.email", "test@example.com"},
	} {
		if res, err := procx.Run(ctx, procx.Spec{Bin: "git", Args: args, Dir: repoDir, Timeout: 10 * time.Second}); err != nil || res.ExitCode != 0 {
			t.Fatalf("git %v: %v %s", args, err, res.Stderr)
		}
	}
	_ = os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("hello\n"), 0o644)
	if res, err := procx.Run(ctx, procx.Spec{Bin: "git", Args: []string{"add", "."}, Dir: repoDir, Timeout: 10 * time.Second}); err != nil || res.ExitCode != 0 {
		t.Fatalf("git add: %v %s", err, res.Stderr)
	}
	if res, err := procx.Run(ctx, procx.Spec{Bin: "git", Args: []string{"commit", "-m", "init"}, Dir: repoDir, Timeout: 10 * time.Second}); err != nil || res.ExitCode != 0 {
		t.Fatalf("git commit: %v %s", err, res.Stderr)
	}

	cfg := config.DefaultProjectConfig()
	cfg.Runtime.RunsDir = filepath.Join(tmp, "runs")
	cfg.Runtime.DBPath = dbPath
	cfg.Runtime.DBBackupDir = backupDir
	cfg.Work.Delivery.ReposRoot = reposRoot
	cfg.Work.Delivery.GemPackOut = ""
	cfg.GemVM.InDir = inDir
	cfg.GemVM.OutDir = outDir
	cfgPath := filepath.Join(tmp, "charness.json")
	if err := config.SaveProjectConfig(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}

	srv, err := NewServer(Options{
		ConfigPath: cfgPath,
		BaseDir:    tmp,
		DBPath:     dbPath,
		Dispatch: func(_ context.Context, _ []string, stdout, _ io.Writer) int {
			_, _ = io.WriteString(stdout, "ok\n")
			return 0
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer func() { _ = srv.Close() }()

	// Seed a lesson directly into SQLite to test FTS5 API.
	if err := srv.db.UpsertLesson(ctx, store.LessonRecord{
		LessonID:        "l-web-1",
		Domain:          "fx-math",
		Verdict:         "helped",
		ConfidenceLevel: "high",
		Cue:             "polar singularity geodesy",
		Lesson:          "Test exact polar axis inputs directly.",
		Evidence:        "100% pass",
	}); err != nil {
		t.Fatal(err)
	}

	// 1. GET /api/db/status
	getLoopback := func(target string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		r.Host = "127.0.0.1:8787"
		return r
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, getLoopback("/api/db/status"))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"lessons": 1`) {
		t.Fatalf("GET /api/db/status = %d %s", rec.Code, rec.Body.String())
	}

	// 2. GET /api/db/lessons?q=polar
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, getLoopback("/api/db/lessons?q=polar&only_helped=1"))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "l-web-1") {
		t.Fatalf("GET /api/db/lessons = %d %s", rec.Code, rec.Body.String())
	}

	// 2b. GET /api/db/crosschecks
	if _, err := srv.db.UpsertCrossCheck(ctx, store.CrossCheckRecord{
		Repo:             "demo-repo",
		Branch:           "feat/web-xc",
		Workflow:         "interactive_build",
		CIPassedBeforeP2: true,
		PassesRun:        3,
		EarlyTerminated:  false,
		Pass2Blocking:    1,
		FixedCount:       1,
		Findings: []store.CrossCheckFindingRecord{
			{PassNum: 2, Severity: "blocking", Axis: "cli_config_wiring", Title: "Dropped flag", H2GoGap: "gap_layer2_ast"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, getLoopback("/api/db/crosschecks?repo=demo-repo&findings=1"))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "feat/web-xc") || !strings.Contains(rec.Body.String(), "gap_layer2_ast") {
		t.Fatalf("GET /api/db/crosschecks = %d %s", rec.Code, rec.Body.String())
	}

	// 3. POST /api/gemvm/pack
	packBody, _ := json.Marshal(map[string]any{
		"repo":          "demo-repo",
		"domain":        "fx-math",
		"branch":        "feat/web-vm",
		"prompt":        "Implement polar helper",
		"use_spannercg": true,
	})
	rec = httptest.NewRecorder()
	packReq := httptest.NewRequest(http.MethodPost, "/api/gemvm/pack", bytes.NewReader(packBody))
	packReq.Host = "127.0.0.1:8787"
	packReq.Header.Set("Content-Type", "application/json")
	srv.Handler().ServeHTTP(rec, packReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/gemvm/pack = %d %s", rec.Code, rec.Body.String())
	}
	var packResp struct {
		Dispatch struct {
			DispatchID string `json:"dispatch_id"`
		} `json:"dispatch"`
		ConnectCommand  string `json:"connect_command"`
		LessonsIncluded int    `json:"lessons_included"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &packResp); err != nil {
		t.Fatal(err)
	}
	if packResp.Dispatch.DispatchID == "" || packResp.LessonsIncluded != 1 || !strings.Contains(packResp.ConnectCommand, "connect demo-repo+") {
		t.Fatalf("unexpected packResp: %+v", packResp)
	}

	// 4. GET /api/gemvm/dispatches + GET /api/gemvm/dispatches/{id}
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, getLoopback("/api/gemvm/dispatches"))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), packResp.Dispatch.DispatchID) {
		t.Fatalf("GET /api/gemvm/dispatches = %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, getLoopback("/api/gemvm/dispatches/"+packResp.Dispatch.DispatchID))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Implement polar helper") {
		t.Fatalf("GET /api/gemvm/dispatches/{id} = %d %s", rec.Code, rec.Body.String())
	}

	// 5. POST /api/db/backup
	rec = httptest.NewRecorder()
	bakReq := httptest.NewRequest(http.MethodPost, "/api/db/backup", nil)
	bakReq.Host = "127.0.0.1:8787"
	bakReq.Header.Set("Content-Type", "application/json")
	srv.Handler().ServeHTTP(rec, bakReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "charness-latest.db") {
		t.Fatalf("POST /api/db/backup = %d %s", rec.Code, rec.Body.String())
	}

	// 6. Verify embedded index.html serves the new Gemini VM & DB tab
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, getLoopback("/"))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `data-view="gemvm"`) {
		t.Fatalf("GET / missing gemvm tab: %d", rec.Code)
	}
}
