package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/bdkaizer/cine-harness2go/internal/config"
	"github.com/bdkaizer/cine-harness2go/internal/mcpcine"
)

const approveUsage = `Usage:
  h2go approve <approval-id> [--state-dir <dir>] [--json]
  h2go approve list [--all] [--state-dir <dir>] [--json]
  h2go approve reject <approval-id> [--state-dir <dir>] [--json]`

func newApproveFlagSet(w io.Writer) (*flag.FlagSet, *string, *bool, *bool) {
	fs := flag.NewFlagSet("h2go approve", flag.ContinueOnError)
	fs.SetOutput(w)
	stateDir := fs.String("state-dir", "", "Optional 0700 state/approval vault directory override")
	includeAll := fs.Bool("all", false, "Include consumed, rejected, and expired records in `approve list`")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	return fs, stateDir, includeAll, asJSON
}

// runApproveCmd implements the out-of-band human operator CLI for Tier 2
// cine-mcp approvals (`h2go approve`). Agents running inside `agy`
// cannot invoke this command because `harness2-tool-fence` blocks it inside
// `run_command`.
func runApproveCmd(args []string, stdout, stderr io.Writer) int {
	for _, a := range args {
		if a == "-h" || a == "--help" || a == "help" {
			_, _ = fmt.Fprintln(stdout, approveUsage)
			_, _ = fmt.Fprintln(stdout, "")
			_, _ = fmt.Fprintln(stdout, "Flags:")
			fs, _, _, _ := newApproveFlagSet(stdout)
			fs.PrintDefaults()
			return 0
		}
	}
	if len(args) == 0 {
		_, _ = fmt.Fprintln(stdout, approveUsage)
		_, _ = fmt.Fprintln(stdout, "")
		_, _ = fmt.Fprintln(stdout, "Flags:")
		fs, _, _, _ := newApproveFlagSet(stdout)
		fs.PrintDefaults()
		return 0
	}

	mode := "grant"
	targetID := ""
	rest := args
	switch args[0] {
	case "list":
		mode = "list"
		rest = args[1:]
	case "reject":
		mode = "reject"
		rest = args[1:]
	case "grant":
		mode = "grant"
		rest = args[1:]
	default:
		if !strings.HasPrefix(args[0], "-") {
			targetID = args[0]
			rest = args[1:]
		}
	}

	// Extract flags vs positional <approval-id> in any order so
	// `h2go approve reject <id> --state-dir <dir>` works naturally.
	var flagArgs []string
	for i := 0; i < len(rest); i++ {
		tok := rest[i]
		if strings.HasPrefix(tok, "-") {
			flagArgs = append(flagArgs, tok)
			// Consume value token for flags taking a string argument (`--state-dir <dir>`).
			if (tok == "--state-dir" || tok == "-state-dir") && i+1 < len(rest) {
				i++
				flagArgs = append(flagArgs, rest[i])
			}
			continue
		}
		if targetID == "" {
			targetID = tok
		} else {
			flagArgs = append(flagArgs, tok)
		}
	}

	fs, stateDir, includeAll, asJSON := newApproveFlagSet(stderr)
	if err := fs.Parse(flagArgs); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if targetID == "" && fs.NArg() > 0 {
		targetID = fs.Arg(0)
	}

	resolvedDir := ""
	if strings.TrimSpace(*stateDir) != "" {
		resolvedDir = config.ResolveHomeOrConfigPath("", *stateDir)
	}
	vault, err := mcpcine.OpenApprovalVault(resolvedDir, nil)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "h2go approve: %v\n", err)
		return 1
	}

	switch mode {
	case "list":
		items, lErr := vault.List(*includeAll)
		if lErr != nil {
			_, _ = fmt.Fprintf(stderr, "h2go approve list: %v\n", lErr)
			return 1
		}
		if *asJSON {
			raw, _ := json.MarshalIndent(items, "", "  ")
			_, _ = fmt.Fprintln(stdout, string(raw))
			return 0
		}
		if len(items) == 0 {
			_, _ = fmt.Fprintln(stdout, "No pending approval requests.")
			return 0
		}
		for _, it := range items {
			_, _ = fmt.Fprintf(stdout, "%s  %-10s  %-18s  %s (expires %s)\n",
				it.ApprovalID, it.Status, it.Tool, it.Summary, it.ExpiresAt)
		}
		return 0

	case "reject":
		if strings.TrimSpace(targetID) == "" {
			_, _ = fmt.Fprintln(stderr, "h2go approve reject: <approval-id> is required")
			return 2
		}
		rec, rErr := vault.Reject(targetID)
		if rErr != nil {
			_, _ = fmt.Fprintf(stderr, "h2go approve reject: %v\n", rErr)
			return 1
		}
		if *asJSON {
			raw, _ := json.MarshalIndent(rec, "", "  ")
			_, _ = fmt.Fprintln(stdout, string(raw))
			return 0
		}
		_, _ = fmt.Fprintf(stdout, "Rejected %s (%s: %s)\n", rec.ApprovalID, rec.Tool, rec.Summary)
		return 0

	default: // grant
		if strings.TrimSpace(targetID) == "" {
			_, _ = fmt.Fprintf(stderr, "h2go approve: <approval-id> is required\n%s\n", approveUsage)
			return 2
		}
		rec, code, aErr := vault.Approve(targetID)
		if aErr != nil {
			_, _ = fmt.Fprintf(stderr, "h2go approve: %v\n", aErr)
			return 1
		}
		if *asJSON {
			raw, _ := json.MarshalIndent(map[string]any{
				"approval_id":   rec.ApprovalID,
				"status":        rec.Status,
				"tool":          rec.Tool,
				"approval_code": code,
				"expires_at":    rec.ExpiresAt,
			}, "", "  ")
			_, _ = fmt.Fprintln(stdout, string(raw))
			return 0
		}
		_, _ = fmt.Fprintf(stdout, "Approved %s (%s: %s)\nApproval code (optional for chat): %s\n",
			rec.ApprovalID, rec.Tool, rec.Summary, code)
		return 0
	}
}
