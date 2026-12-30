package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/bdkaizer/cine-harness2go/internal/config"
	"github.com/bdkaizer/cine-harness2go/internal/core/store"
	"github.com/bdkaizer/cine-harness2go/internal/ledgerdoc"
	"github.com/bdkaizer/cine-harness2go/internal/mcpcine"
)

const defaultReposRoot = "~/cine"

// runMCPCineCmd implements the hidden `_mcp-cine` stdio MCP server and
// cine-family Go MCP worker wrapper.
func runMCPCineCmd(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("charness2go _mcp-cine", flag.ContinueOnError)
	fs.SetOutput(stderr)
	role := fs.String("role", string(mcpcine.RoleWorker), "Tool role: worker (read-only ledgers) | orchestrator (ledger writes & async worker.dispatch)")
	reposRoot := fs.String("repos-root", defaultReposRoot, "Parent directory of the cine-family checkouts")
	repoOverride := fs.String("repo-override", "", "Optional <repo>=<dir> mapping overriding one repository checkout path")
	dbFlag := fs.String("db", "", "Optional SQLite charness.db path for lesson.search")
	graphFlag := fs.String("graph", "", "Optional SQLite SpannerCG project path for preflight.impact")
	mbFlag := fs.String("mailbox", "", "Optional mailbox root directory for worker.dispatch and cine://session/*")
	bundlesFlag := fs.String("bundles-dir", "", "Optional git bundles fallback directory (default /tmp/cine-bundles)")
	outDirFlag := fs.String("out-dir", "", "Optional Workflow v3 export staging directory for patch.export")
	gemRootFlag := fs.String("gem-root", "", "Optional Google Drive gem root directory for gdrive.status")
	stateDirFlag := fs.String("state-dir", "", "Optional 0700 state/approval vault directory override")
	autoApprove := fs.Bool("auto-approve-risky", false, "Bypass Tier 2 out-of-band human approvals (unattended overnight runs only)")
	agyBin := fs.String("agy-bin", "", "Optional agy CLI binary path for worker.dispatch")
	solverModel := fs.String("model", "", "Optional solver model ID for worker.dispatch")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	r, err := mcpcine.ParseRole(*role)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "charness2go _mcp-cine: %v\n", err)
		return 2
	}
	reg, err := ledgerdoc.NewRegistry(config.ResolveHomeOrConfigPath("", *reposRoot), nil)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "charness2go _mcp-cine: %v\n", err)
		return 2
	}
	if ov := strings.TrimSpace(*repoOverride); ov != "" {
		repoName, dirPath, ok := strings.Cut(ov, "=")
		if !ok || strings.TrimSpace(repoName) == "" || strings.TrimSpace(dirPath) == "" {
			_, _ = fmt.Fprintln(stderr, "charness2go _mcp-cine: --repo-override requires <repo>=<dir>")
			return 2
		}
		reg, err = reg.WithOverride(strings.TrimSpace(repoName), config.ResolveHomeOrConfigPath("", dirPath))
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "charness2go _mcp-cine: %v\n", err)
			return 2
		}
	}

	var st *store.Store
	if dbPath := strings.TrimSpace(*dbFlag); dbPath != "" {
		resolvedDB := config.ResolveHomeOrConfigPath("", dbPath)
		if _, stErr := os.Stat(resolvedDB); stErr == nil {
			if opened, oErr := store.Open(resolvedDB); oErr == nil {
				st = opened
				defer func() { _ = st.Close() }()
			}
		}
	}

	opts := mcpcine.Options{
		Store:            st,
		GraphPath:        resolveOptionalPath(*graphFlag),
		MailboxDir:       resolveOptionalPath(*mbFlag),
		BundlesDir:       resolveOptionalPath(*bundlesFlag),
		OutDir:           resolveOptionalPath(*outDirFlag),
		GemRoot:          resolveOptionalPath(*gemRootFlag),
		StateDir:         resolveOptionalPath(*stateDirFlag),
		AutoApproveRisky: *autoApprove,
		AgyBin:           strings.TrimSpace(*agyBin),
		SolverModel:      strings.TrimSpace(*solverModel),
	}
	srv, err := mcpcine.NewWithOptions(reg, r, opts)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "charness2go _mcp-cine: %v\n", err)
		return 2
	}
	if err := srv.Serve(ctx, stdin, stdout); err != nil && !errors.Is(err, context.Canceled) {
		_, _ = fmt.Fprintf(stderr, "charness2go _mcp-cine: %v\n", err)
		return 1
	}
	return 0
}

func resolveOptionalPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	return config.ResolveHomeOrConfigPath("", p)
}

// runConfigMCPSnippet prints an `mcpServers` JSON entry registering cine-mcp,
// suitable for merging into an interactive agent's mcp_config.json. It never
// writes configuration files itself.
func runConfigMCPSnippet(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("charness2go config mcp-snippet", flag.ContinueOnError)
	fs.SetOutput(stderr)
	role := fs.String("role", string(mcpcine.RoleOrchestrator), "Role for the registered server: worker | orchestrator")
	reposRoot := fs.String("repos-root", defaultReposRoot, "Parent directory of the cine-family checkouts")
	mbFlag := fs.String("mailbox", "", "Optional mailbox directory to attach to the snippet")
	dbFlag := fs.String("db", "", "Optional SQLite charness.db path to attach to the snippet")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if _, err := mcpcine.ParseRole(*role); err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}
	exe, err := os.Executable()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: resolve executable: %v\n", err)
		return 1
	}
	if resolved, rErr := filepath.EvalSymlinks(exe); rErr == nil {
		exe = resolved
	}
	mcpArgs := []string{"_mcp-cine", "--role", *role, "--repos-root", config.ResolveHomeOrConfigPath("", *reposRoot)}
	if strings.TrimSpace(*mbFlag) != "" {
		mcpArgs = append(mcpArgs, "--mailbox", config.ResolveHomeOrConfigPath("", *mbFlag))
	}
	if strings.TrimSpace(*dbFlag) != "" {
		mcpArgs = append(mcpArgs, "--db", config.ResolveHomeOrConfigPath("", *dbFlag))
	}
	doc := map[string]any{"mcpServers": map[string]any{"cine": map[string]any{
		"command": exe,
		"args":    mcpArgs,
	}}}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprintln(stdout, string(raw))
	return 0
}
