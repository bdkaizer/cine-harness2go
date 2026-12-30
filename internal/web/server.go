// Package web provides a self-contained, loopback-only local HTTP server and
// embedded single-page management console (`h2go web`) for configuring
// `charness.json`, launching/streaming workflow jobs, comparing eval reports,
// curating and applying lesson promotions, and inspecting base harnesses.
package web

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/config"
	"github.com/bdkaizer/cine-harness2go/internal/core/store"
)

//go:embed ui/*
var embeddedUI embed.FS

// DispatchFunc invokes a `h2go` CLI subcommand in-process for background jobs.
type DispatchFunc func(ctx context.Context, args []string, stdout, stderr io.Writer) int

// Options configures a local web management Server.
type Options struct {
	ConfigPath  string
	BaseDir     string
	DBPath      string
	Addr        string
	AllowRemote bool
	Dispatch    DispatchFunc
}

// Server serves the REST API, SSE job stream, and embedded SPA UI.
type Server struct {
	configPath  string
	baseDir     string
	addr        string
	allowRemote bool

	cfgMu   sync.RWMutex
	cfg     config.ProjectConfig
	promoMu sync.Mutex

	db   *store.Store
	jobs *JobManager
	mux  *http.ServeMux
}

// CheckBindAddr ensures addr binds to loopback unless allowRemote is true.
func CheckBindAddr(addr string, allowRemote bool) error {
	if allowRemote {
		return nil
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("web: invalid listen address %q: %w", addr, err)
	}
	if host == "localhost" || host == "127.0.0.1" || host == "::1" {
		return nil
	}
	ip := net.ParseIP(host)
	if ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("web: refusing non-loopback bind address %q without --allow-remote", addr)
}

// NewServer constructs a Server loaded with the project's effective charness.json.
func NewServer(opts Options) (*Server, error) {
	baseDir := strings.TrimSpace(opts.BaseDir)
	if baseDir == "" {
		baseDir = "."
	}
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return nil, err
	}

	cfg, resolvedDir, loadedPath, err := config.LoadEffectiveConfig(absBase, opts.ConfigPath)
	if err != nil {
		return nil, err
	}
	cfgPath := loadedPath
	if cfgPath == "" {
		if strings.TrimSpace(opts.ConfigPath) != "" {
			cfgPath, _ = filepath.Abs(opts.ConfigPath)
		} else {
			cfgPath = filepath.Join(absBase, config.DefaultConfigFileName)
		}
	}

	addr := strings.TrimSpace(opts.Addr)
	if addr == "" {
		addr = strings.TrimSpace(cfg.Web.Addr)
	}
	if addr == "" {
		addr = "127.0.0.1:8787"
	}
	if err := CheckBindAddr(addr, opts.AllowRemote); err != nil {
		return nil, err
	}

	runsDir := cfg.ToRuntime(resolvedDir).RunsDir
	dbPath := strings.TrimSpace(opts.DBPath)
	if dbPath == "" {
		dbPath = config.ResolveDBPath("", "", cfg, resolvedDir, "")
	}
	db, dbErr := store.Open(dbPath)
	if dbErr != nil {
		log.Printf("web: open sqlite store %s: %v (falling back to runsDir)", dbPath, dbErr)
		fallbackPath := filepath.Join(runsDir, "charness.db")
		var fbErr error
		db, fbErr = store.Open(fallbackPath)
		if fbErr != nil {
			log.Printf("web: open fallback sqlite store %s: %v", fallbackPath, fbErr)
		}
	}
	jm := NewJobManagerWithStore(filepath.Join(runsDir, "_web_jobs"), db, opts.Dispatch)

	s := &Server{
		configPath:  cfgPath,
		baseDir:     resolvedDir,
		addr:        addr,
		allowRemote: opts.AllowRemote,
		cfg:         cfg,
		db:          db,
		jobs:        jm,
		mux:         http.NewServeMux(),
	}
	s.registerRoutes()
	return s, nil
}

// Close releases the underlying SQLite store held by the Server.
func (s *Server) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// Addr returns the configured TCP listen address.
func (s *Server) Addr() string { return s.addr }

// Handler returns the root http.Handler wrapped with security middleware.
func (s *Server) Handler() http.Handler { return s.securityMiddleware(s.mux) }

func isLoopbackHost(hostport string) bool {
	h := strings.TrimSpace(hostport)
	if h == "" {
		return false
	}
	if parsedHost, _, err := net.SplitHostPort(h); err == nil {
		h = parsedHost
	} else {
		h = strings.Trim(h, "[]")
	}
	if strings.EqualFold(h, "localhost") || h == "127.0.0.1" || h == "::1" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func (s *Server) securityMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Enforce loopback Host on all methods (including GET/HEAD) when allowRemote is false
		// to block DNS-rebinding exfiltration of local config, runs, patches, and DB data.
		if !s.allowRemote && !isLoopbackHost(r.Host) {
			writeError(w, http.StatusForbidden, "forbidden host header")
			return
		}
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
			if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
				writeError(w, http.StatusForbidden, "cross-site request blocked")
				return
			}
			if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
				u, err := url.Parse(origin)
				if err != nil || u.Host == "" {
					writeError(w, http.StatusForbidden, "invalid origin header")
					return
				}
				if !s.allowRemote && !isLoopbackHost(u.Host) {
					writeError(w, http.StatusForbidden, "cross-origin request blocked")
					return
				}
				if r.Host != "" && !strings.EqualFold(u.Host, r.Host) {
					writeError(w, http.StatusForbidden, "origin host mismatch")
					return
				}
			}
			ct := strings.TrimSpace(r.Header.Get("Content-Type"))
			mediaType, _, mErr := mime.ParseMediaType(ct)
			if mErr != nil || !strings.EqualFold(mediaType, "application/json") {
				writeError(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// ListenAndServe starts the HTTP server and gracefully shuts down when ctx cancels.
func (s *Server) ListenAndServe(ctx context.Context) error {
	ln, err := net.Listen("tcp", s.addr)
	if err != nil {
		return fmt.Errorf("web: listen %s: %w", s.addr, err)
	}
	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		if sErr := srv.Serve(ln); sErr != nil && !errors.Is(sErr, http.ErrServerClosed) {
			errCh <- sErr
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
		s.jobs.CancelAll()
		_ = s.jobs.Wait(shutdownCtx)
		_ = s.Close()
		return nil
	case sErr := <-errCh:
		s.jobs.CancelAll()
		waitCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.jobs.Wait(waitCtx)
		_ = s.Close()
		return sErr
	}
}

func (s *Server) currentConfig() (config.ProjectConfig, string) {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfg, s.baseDir
}

func (s *Server) setConfig(cfg config.ProjectConfig) {
	s.cfgMu.Lock()
	s.cfg = cfg
	s.cfgMu.Unlock()
}

func (s *Server) registerRoutes() {
	// Overview & Config
	s.mux.HandleFunc("GET /api/overview", s.handleOverview)
	s.mux.HandleFunc("GET /api/config", s.handleGetConfig)
	s.mux.HandleFunc("PUT /api/config", s.handlePutConfig)
	s.mux.HandleFunc("POST /api/config/validate", s.handleValidateConfig)
	s.mux.HandleFunc("GET /api/config/schema", s.handleConfigSchema)

	// Suites
	s.mux.HandleFunc("GET /api/suites", s.handleListSuites)
	s.mux.HandleFunc("GET /api/suites/{name}", s.handleGetSuite)

	// Runs & Patches
	s.mux.HandleFunc("GET /api/runs", s.handleListRuns)
	s.mux.HandleFunc("GET /api/runs/{kind}/{id}", s.handleGetRun)
	s.mux.HandleFunc("GET /api/runs/{kind}/{id}/findings", s.handleGetRunFindings)
	s.mux.HandleFunc("GET /api/runs/{kind}/{id}/diagnose", s.handleDiagnoseRun)
	s.mux.HandleFunc("GET /api/runs/{kind}/{id}/patch/{taskID}", s.handleGetTaskPatch)

	// Jobs & SSE streaming
	s.mux.HandleFunc("GET /api/jobs", s.handleListJobs)
	s.mux.HandleFunc("POST /api/jobs", s.handleStartJob)
	s.mux.HandleFunc("GET /api/jobs/{id}", s.handleGetJob)
	s.mux.HandleFunc("GET /api/jobs/{id}/events", s.handleJobEvents)
	s.mux.HandleFunc("POST /api/jobs/{id}/cancel", s.handleCancelJob)

	// Evals
	s.mux.HandleFunc("GET /api/evals", s.handleListEvals)
	s.mux.HandleFunc("POST /api/evals/compare", s.handleCompareEvals)
	s.mux.HandleFunc("GET /api/evals/{id}", s.handleGetEval)
	s.mux.HandleFunc("GET /api/eval/utility", s.handleEvalUtility)

	// Libraries & Promotions
	s.mux.HandleFunc("GET /api/libraries", s.handleListLibraries)
	s.mux.HandleFunc("POST /api/libraries/dismiss", s.handleDismissLesson)
	s.mux.HandleFunc("GET /api/promotions", s.handleListPromotions)
	s.mux.HandleFunc("GET /api/promotions/ledger", s.handleGetPromotionLedger)
	s.mux.HandleFunc("POST /api/promotions/plan", s.handlePlanPromotion)
	s.mux.HandleFunc("POST /api/promotions/prune", s.handlePrunePromotion)
	s.mux.HandleFunc("GET /api/promotions/{id}", s.handleGetPromotion)
	s.mux.HandleFunc("POST /api/promotions/{id}/apply", s.handleApplyPromotion)
	s.mux.HandleFunc("POST /api/promotions/{id}/rollback", s.handleRollbackPromotion)

	// Harnesses
	s.mux.HandleFunc("GET /api/harnesses", s.handleListHarnesses)
	s.mux.HandleFunc("GET /api/harnesses/{name}", s.handleGetHarness)
	s.mux.HandleFunc("PUT /api/harnesses/{name}/file", s.handlePutHarnessFile)
	s.mux.HandleFunc("POST /api/harnesses/{name}/validate", s.handleValidateHarness)

	// SQLite Store & Gemini VM Dispatches
	s.mux.HandleFunc("GET /api/db/status", s.handleDBStatus)
	s.mux.HandleFunc("POST /api/db/backup", s.handleDBBackup)
	s.mux.HandleFunc("POST /api/db/migrate", s.handleDBMigrate)
	s.mux.HandleFunc("GET /api/db/lessons", s.handleDBLessons)
	s.mux.HandleFunc("GET /api/db/crosschecks", s.handleDBCrossChecks)
	s.mux.HandleFunc("GET /api/gemvm/repos", s.handleGemVMRepos)
	s.mux.HandleFunc("GET /api/gemvm/dispatches", s.handleListVMDispatches)
	s.mux.HandleFunc("GET /api/gemvm/dispatches/{id}", s.handleGetVMDispatch)
	s.mux.HandleFunc("POST /api/gemvm/pack", s.handleGemVMPack)
	s.mux.HandleFunc("POST /api/gemvm/ingest", s.handleGemVMIngest)
	s.mux.HandleFunc("POST /api/gemvm/dispatches/{id}/integrate", s.handleGemVMIntegrate)

	// Embedded static SPA UI
	uiSub, err := fs.Sub(embeddedUI, "ui")
	if err == nil {
		fileSrv := http.FileServer(http.FS(uiSub))
		s.mux.Handle("GET /", fileSrv)
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(payload)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}

func containPath(root, target string) (string, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(absRoot, absTarget)
	if err != nil {
		return "", err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q escapes root %q", target, root)
	}
	return absTarget, nil
}
