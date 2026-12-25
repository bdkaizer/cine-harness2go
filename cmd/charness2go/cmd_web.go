package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/bdkaizer/cine-harness2go/internal/web"
)

func runWebCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("charness2go web", flag.ContinueOnError)
	fs.SetOutput(stderr)

	cfgPath := fs.String("config", "", "Path to charness.json (defaults to ./charness.json)")
	dbFlag := fs.String("db", "", "SQLite database path override")
	addr := fs.String("addr", "", "Listen address (defaults to config web.addr or 127.0.0.1:8787)")
	allowRemote := fs.Bool("allow-remote", false, "Allow binding to non-loopback network interfaces")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	cwd, err := os.Getwd()
	if err != nil {
		cwd = "."
	}

	srv, err := web.NewServer(web.Options{
		ConfigPath:  strings.TrimSpace(*cfgPath),
		BaseDir:     cwd,
		DBPath:      strings.TrimSpace(*dbFlag),
		Addr:        strings.TrimSpace(*addr),
		AllowRemote: *allowRemote,
		Dispatch: func(jctx context.Context, jargs []string, jout, jerr io.Writer) int {
			return dispatch(jctx, jargs, strings.NewReader(""), jout, jerr)
		},
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	_, _ = fmt.Fprintf(stdout, "charness2go web console listening on http://%s\nPress Ctrl+C to stop.\n", srv.Addr())
	if err := srv.ListenAndServe(ctx); err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	return 0
}
