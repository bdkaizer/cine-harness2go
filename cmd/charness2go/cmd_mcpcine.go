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
	"github.com/bdkaizer/cine-harness2go/internal/ledgerdoc"
	"github.com/bdkaizer/cine-harness2go/internal/mcpcine"
)

const defaultReposRoot = "~/cine"

// runMCPCineCmd implements the hidden `_mcp-cine` stdio MCP server.
func runMCPCineCmd(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("charness2go _mcp-cine", flag.ContinueOnError)
	fs.SetOutput(stderr)
	role := fs.String("role", string(mcpcine.RoleWorker), "Tool role: worker (read-only ledgers) | orchestrator (ledger writes)")
	reposRoot := fs.String("repos-root", defaultReposRoot, "Parent directory of the cine-family checkouts")
	repoOverride := fs.String("repo-override", "", "Optional <repo>=<dir> mapping overriding one repository checkout path")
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
	srv, err := mcpcine.New(reg, r, nil)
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

// runConfigMCPSnippet prints an `mcpServers` JSON entry registering cine-mcp,
// suitable for merging into an interactive agent's mcp_config.json. It never
// writes configuration files itself.
func runConfigMCPSnippet(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("charness2go config mcp-snippet", flag.ContinueOnError)
	fs.SetOutput(stderr)
	role := fs.String("role", string(mcpcine.RoleOrchestrator), "Role for the registered server: worker | orchestrator")
	reposRoot := fs.String("repos-root", defaultReposRoot, "Parent directory of the cine-family checkouts")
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
	doc := map[string]any{"mcpServers": map[string]any{"cine": map[string]any{
		"command": exe,
		"args":    []string{"_mcp-cine", "--role", *role, "--repos-root", config.ResolveHomeOrConfigPath("", *reposRoot)},
	}}}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprintln(stdout, string(raw))
	return 0
}
