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
)

func newLoopbackJSONRequest(method, target, body string) *http.Request {
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, r)
	req.Host = "127.0.0.1:8787"
	req.Header.Set("Content-Type", "application/json")
	return req
}

func TestSecurityMiddlewareCSRFHostOriginAndContentType(t *testing.T) {
	tmp := t.TempDir()
	srv, err := NewServer(Options{
		BaseDir: tmp,
		DBPath:  filepath.Join(tmp, "test.db"),
		Dispatch: func(_ context.Context, _ []string, _, _ io.Writer) int {
			return 0
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()

	cases := []struct {
		name       string
		host       string
		origin     string
		secFetch   string
		ct         string
		wantStatus int
	}{
		{
			name:       "non-loopback host blocked",
			host:       "evil.example.com",
			ct:         "application/json",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "cross-site Sec-Fetch-Site blocked",
			host:       "127.0.0.1:8787",
			secFetch:   "cross-site",
			ct:         "application/json",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "cross-origin Origin blocked",
			host:       "127.0.0.1:8787",
			origin:     "https://evil.example.com",
			ct:         "application/json",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "mismatched port Origin blocked",
			host:       "127.0.0.1:8787",
			origin:     "http://127.0.0.1:9999",
			ct:         "application/json",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "text/plain Content-Type blocked",
			host:       "127.0.0.1:8787",
			ct:         "text/plain",
			wantStatus: http.StatusUnsupportedMediaType,
		},
		{
			name:       "missing Content-Type blocked",
			host:       "127.0.0.1:8787",
			ct:         "",
			wantStatus: http.StatusUnsupportedMediaType,
		},
		{
			name:       "valid same-origin loopback JSON allowed",
			host:       "127.0.0.1:8787",
			origin:     "http://127.0.0.1:8787",
			secFetch:   "same-origin",
			ct:         "application/json; charset=utf-8",
			wantStatus: http.StatusAccepted,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/jobs", strings.NewReader(`{"kind":"check"}`))
			req.Host = tc.host
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if tc.secFetch != "" {
				req.Header.Set("Sec-Fetch-Site", tc.secFetch)
			}
			if tc.ct != "" {
				req.Header.Set("Content-Type", tc.ct)
			}
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
		})
	}

	// DNS-rebinding guard: non-loopback Host must also be blocked on GET endpoints.
	t.Run("non-loopback GET blocked", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/config", nil)
		req.Host = "evil.example.com:8787"
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for non-loopback GET Host, got %d (body=%s)", rec.Code, rec.Body.String())
		}
	})
	t.Run("loopback GET allowed", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/config", nil)
		req.Host = "127.0.0.1:8787"
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 for loopback GET Host, got %d (body=%s)", rec.Code, rec.Body.String())
		}
	})
}

func TestStartJobPathContainmentAndIntegrateFlagInjection(t *testing.T) {
	tmp := t.TempDir()
	var gotArgs []string
	srv, err := NewServer(Options{
		BaseDir: tmp,
		DBPath:  filepath.Join(tmp, "test.db"),
		Dispatch: func(_ context.Context, args []string, _, _ io.Writer) int {
			gotArgs = append([]string(nil), args...)
			return 0
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()

	// S1-2: Uncontained work_dir rejected.
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, newLoopbackJSONRequest(http.MethodPost, "/api/jobs", `{"kind":"work","work_dir":"/etc"}`))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("uncontained work_dir: status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
	}

	// S1-2: Uncontained baseline_run rejected.
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, newLoopbackJSONRequest(http.MethodPost, "/api/jobs", `{"kind":"pipeline","baseline_run":"../../etc"}`))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("uncontained baseline_run: status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
	}

	// S1-2: Leading '-' dispatch ID rejected.
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, newLoopbackJSONRequest(http.MethodPost, "/api/gemvm/dispatches/--force/integrate", `{}`))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("flag-like dispatch id: status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
	}

	// S1-2: Valid dispatch ID passes "--" before positional id.
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, newLoopbackJSONRequest(http.MethodPost, "/api/gemvm/dispatches/vm-20261228-001/integrate", `{"dry_run":true}`))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("valid integrate: status = %d, want 202 (body=%s)", rec.Code, rec.Body.String())
	}
	waitCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = srv.jobs.Wait(waitCtx)
	if len(gotArgs) < 2 || gotArgs[len(gotArgs)-2] != "--" || gotArgs[len(gotArgs)-1] != "vm-20261228-001" {
		t.Fatalf("integrate args missing '--' separator: %v", gotArgs)
	}
}

func TestMalformedAndOversizedJSONRejected(t *testing.T) {
	tmp := t.TempDir()
	srv, err := NewServer(Options{
		BaseDir: tmp,
		DBPath:  filepath.Join(tmp, "test.db"),
		Dispatch: func(_ context.Context, _ []string, _, _ io.Writer) int {
			return 0
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()

	// S1-10: Malformed JSON returns 400 instead of silently running with zero-value booleans.
	badPayloads := map[string]string{
		"/api/db/migrate":   `{"backup":"not-a-bool"}`,
		"/api/gemvm/ingest": `{"skip_verify":"not-a-bool"}`,
		"/api/gemvm/dispatches/vm-20261228-001/integrate": `{"dry_run":"not-a-bool"}`,
	}
	for ep, body := range badPayloads {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, newLoopbackJSONRequest(http.MethodPost, ep, body))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s malformed JSON: status = %d, want 400", ep, rec.Code)
		}
	}

	// S1-10: Oversized JSON (>64 KiB) returns 413.
	huge := `{"repo":"` + strings.Repeat("a", 70*1024) + `"}`
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, newLoopbackJSONRequest(http.MethodPost, "/api/gemvm/ingest", huge))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized ingest JSON: status = %d, want 413 (body=%s)", rec.Code, rec.Body.String())
	}
}

func TestJobManagerOverlongLineDoesNotDeadlockAndSSEEmitsTerminalStatus(t *testing.T) {
	tmp := t.TempDir()
	// S1-11: Emit a >2 MiB single line without newline, followed by a normal line.
	jm := NewJobManager(tmp, func(_ context.Context, _ []string, stdout, _ io.Writer) int {
		_, _ = stdout.Write(bytes.Repeat([]byte("X"), 2*1024*1024))
		_, _ = io.WriteString(stdout, "\nafter-big-line\n")
		return 0
	})
	job, err := jm.Start("check", []string{"check"})
	if err != nil {
		t.Fatal(err)
	}
	waitCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := jm.Wait(waitCtx); err != nil {
		t.Fatalf("job deadlocked on >1 MiB line: %v", err)
	}
	got, ok := jm.Get(job.ID)
	if !ok || got.Status != "ok" {
		t.Fatalf("job status = %q (ok=%v), want ok", got.Status, ok)
	}
	if len(got.Logs) < 2 || !strings.HasSuffix(got.Logs[0], "...[truncated]") || got.Logs[1] != "after-big-line" {
		t.Fatalf("unexpected logs: len=%d first_tail=%q second=%q", len(got.Logs), got.Logs[0][max(0, len(got.Logs[0])-20):], got.Logs[len(got.Logs)-1])
	}

	// S1-13: Verify handleJobEvents emits terminal status even when subscriber buffer overflows.
	srv, err := NewServer(Options{
		BaseDir: tmp,
		DBPath:  filepath.Join(tmp, "sse.db"),
		Dispatch: func(_ context.Context, _ []string, stdout, _ io.Writer) int {
			for i := 0; i < 300; i++ {
				_, _ = io.WriteString(stdout, "burst line\n")
			}
			return 0
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, newLoopbackJSONRequest(http.MethodPost, "/api/jobs", `{"kind":"check"}`))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("start job: %d %s", rec.Code, rec.Body.String())
	}
	var started Job
	_ = json.Unmarshal(rec.Body.Bytes(), &started)

	sseRec := httptest.NewRecorder()
	sseReq := httptest.NewRequest(http.MethodGet, "/api/jobs/"+started.ID+"/events", nil)
	sseReq.Host = "127.0.0.1:8787"
	srv.Handler().ServeHTTP(sseRec, sseReq)
	if !strings.Contains(sseRec.Body.String(), `"type":"status"`) {
		t.Fatalf("SSE stream missing terminal status event: %s", sseRec.Body.String())
	}

	// S1-17: handleDBMigrate surfaces backup_error when backup dir is invalid.
	badFile := filepath.Join(tmp, "not-a-dir")
	_ = os.WriteFile(badFile, []byte("x"), 0o600)
	cfg, _ := srv.currentConfig()
	cfg.Runtime.DBBackupDir = badFile
	srv.setConfig(cfg)
	migRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(migRec, newLoopbackJSONRequest(http.MethodPost, "/api/db/migrate", `{"backup":true}`))
	if migRec.Code != http.StatusOK || !strings.Contains(migRec.Body.String(), `"backup_error"`) {
		t.Fatalf("expected backup_error in migrate response, got %d %s", migRec.Code, migRec.Body.String())
	}
}
