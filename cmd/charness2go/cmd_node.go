package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/atif"
	"github.com/bdkaizer/cine-harness2go/internal/broker"
	"github.com/bdkaizer/cine-harness2go/internal/config"
	"github.com/bdkaizer/cine-harness2go/internal/fsx"
	"github.com/bdkaizer/cine-harness2go/internal/mailbox"
	"github.com/bdkaizer/cine-harness2go/internal/preflight"
	"github.com/bdkaizer/cine-harness2go/internal/substrate/agy"
)

const nodeUsage = "Usage: charness2go node <post|plan|claim|beat|finish|status|ingest|messages> [flags]"

// runNodeCmd implements the remote work-session runner (`node`) and its
// coordinator helpers. Nodes call claim → beat (repeatedly, between work
// steps) → finish; the coordinator calls post, status, ingest, and messages.
func runNodeCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		_, _ = fmt.Fprintln(stdout, nodeUsage)
		return 0
	}
	sub, rest := args[0], args[1:]
	fs := flag.NewFlagSet("charness2go node "+sub, flag.ContinueOnError)
	fs.SetOutput(stderr)
	mbDir := fs.String("mailbox", "", "Mailbox root directory (required)")
	var run func(mb *mailbox.Mailbox) (any, error)
	switch sub {
	case "post":
		id := fs.String("task-id", "", "Task ID")
		repo := fs.String("repo", "", "Target repository")
		branch := fs.String("branch", "", "Target branch")
		title := fs.String("title", "", "Task title")
		briefFile := fs.String("brief-file", "", "Markdown brief file")
		leaseSec := fs.Int("lease-sec", 0, "Heartbeat lease window in seconds (default 1800)")
		seeds := fs.String("seeds", "", "Comma-separated seed symbols (Func or Type.Method) for code-graph pre-flight")
		graphPath := fs.String("graph", defaultGraphPath, "SQLite SpannerCG project path for pre-flight")
		depth := fs.Int("depth", preflight.DefaultDepth, "Pre-flight impact depth (1-4)")
		run = func(mb *mailbox.Mailbox) (any, error) {
			brief, err := readCappedFile(*briefFile, mailbox.MaxBriefBytes)
			if err != nil {
				return nil, err
			}
			t := mailbox.Task{TaskID: *id, Repo: *repo, Branch: *branch, Title: *title, Brief: string(brief), LeaseSeconds: *leaseSec}
			if strings.TrimSpace(*seeds) != "" {
				bin, _ := agy.ResolveSpannerCGBin("")
				g := preflight.CLIGraph{Bin: bin, ProjectPath: config.ResolveHomeOrConfigPath("", *graphPath)}
				rep, err := preflight.Analyze(ctx, g, preflight.Task{ID: t.TaskID, Repo: t.Repo, Seeds: splitList(*seeds)}, *depth)
				if err != nil {
					return nil, err
				}
				t.Preflight = &rep
				t.Brief = appendRadius(t.Brief, rep, mailbox.MaxBriefBytes)
			}
			if err := mb.Post(t); err != nil {
				return nil, err
			}
			return map[string]any{"posted": t.TaskID, "preflight": t.Preflight}, nil
		}
	case "plan":
		run = func(mb *mailbox.Mailbox) (any, error) { return planMailbox(mb) }
	case "claim":
		id := fs.String("task-id", "", "Task to claim (default: first claimable)")
		agentName := fs.String("agent", "gemini-vm", "Agent name recorded in the journal")
		repoDir := fs.String("repo-dir", "", "Optional checkout directory recorded as the session environment")
		run = func(mb *mailbox.Mailbox) (any, error) {
			sid := newSessionID()
			host, _ := os.Hostname()
			var env *atif.Environment
			if *repoDir != "" {
				env = &atif.Environment{OS: runtime.GOOS, Arch: runtime.GOARCH, Cwd: *repoDir}
			}
			s, t, err := mb.StartSession(*id, sid, host, atif.AgentMetadata{Name: *agentName, Role: "worker"}, env)
			if err != nil {
				return nil, err
			}
			return map[string]any{"session_id": s.SessionID, "task": t}, nil
		}
	case "beat":
		sid := fs.String("session", "", "Session ID from claim")
		id := fs.String("task-id", "", "Claimed task ID")
		status := fs.String("status", "", "Short progress message")
		window := fs.Int("window", 5, "Number of recent beats to summarise")
		run = func(mb *mailbox.Mailbox) (any, error) {
			s, err := mb.ResumeSession(*id, *sid)
			if err != nil {
				return nil, err
			}
			return s.Beat(*status, *window)
		}
	case "finish":
		sid := fs.String("session", "", "Session ID from claim")
		id := fs.String("task-id", "", "Claimed task ID")
		patch := fs.String("patch", "", "git format-patch file to deliver (omit to record failure)")
		ciExit := fs.Int("ci-exit", -1, "Exit status of scripts/ci.sh (-1 = not run)")
		note := fs.String("note", "", "Short outcome note")
		run = func(mb *mailbox.Mailbox) (any, error) {
			s, err := mb.ResumeSession(*id, *sid)
			if err != nil {
				return nil, err
			}
			var ci *int
			if *ciExit >= 0 {
				ci = ciExit
			}
			st, err := s.Finish(*patch, ci, *note)
			if err != nil {
				return nil, err
			}
			return map[string]string{"status": st, "patch": s.PatchPath()}, nil
		}
	case "status":
		run = func(mb *mailbox.Mailbox) (any, error) { return mb.Statuses() }
	case "ingest":
		cfgPath := fs.String("config", "", "Path to charness.json")
		dbFlag := fs.String("db", "", "SQLite database path override")
		run = func(mb *mailbox.Mailbox) (any, error) { return ingestMailbox(ctx, mb, *cfgPath, *dbFlag) }
	case "messages":
		cfgPath := fs.String("config", "", "Path to charness.json")
		dbFlag := fs.String("db", "", "SQLite database path override")
		sid := fs.String("session", "", "Optional session filter")
		limit := fs.Int("limit", 200, "Maximum messages")
		run = func(_ *mailbox.Mailbox) (any, error) {
			st, _, _, err := openCLIStore(*cfgPath, *dbFlag, "")
			if err != nil {
				return nil, err
			}
			defer func() { _ = st.Close() }()
			return st.ListMessages(ctx, *sid, *limit)
		}
	default:
		_, _ = fmt.Fprintf(stderr, "charness2go node: unknown subcommand %q\n%s\n", sub, nodeUsage)
		return 2
	}
	if err := fs.Parse(rest); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	var mb *mailbox.Mailbox
	if sub != "messages" {
		if strings.TrimSpace(*mbDir) == "" {
			_, _ = fmt.Fprintln(stderr, "charness2go node: --mailbox is required")
			return 2
		}
		var err error
		if mb, err = mailbox.Open(*mbDir, nil); err != nil {
			_, _ = fmt.Fprintf(stderr, "charness2go node %s: %v\n", sub, err)
			return 1
		}
	}
	out, err := run(mb)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "charness2go node %s: %v\n", sub, err)
		if errors.Is(err, mailbox.ErrLeaseLost) {
			return 3 // distinct code so agents stop working on a lost task
		}
		return 1
	}
	raw, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "charness2go node %s: %v\n", sub, err)
		return 1
	}
	_, _ = fmt.Fprintln(stdout, string(raw))
	return 0
}

var sessionSanitize = regexp.MustCompile(`[^a-z0-9-]+`)

func newSessionID() string {
	host, _ := os.Hostname()
	host = strings.Trim(sessionSanitize.ReplaceAllString(strings.ToLower(host), "-"), "-")
	if host == "" {
		host = "node"
	}
	if len(host) > 24 {
		host = host[:24]
	}
	return fmt.Sprintf("%s-%d-%s", host, os.Getpid(), strconv.FormatInt(time.Now().UnixNano(), 36))
}

func readCappedFile(path string, limit int64) ([]byte, error) {
	if path == "" {
		return nil, fmt.Errorf("file path required")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s exceeds %d bytes", path, limit)
	}
	return data, nil
}

type ingestedSession struct {
	SessionID  string `json:"session_id"`
	Trajectory string `json:"trajectory_file,omitempty"`
	Status     string `json:"status,omitempty"`
	Messages   int    `json:"messages_inserted"`
	Stale      bool   `json:"stale,omitempty"`
	Error      string `json:"error,omitempty"`
}

// ingestMailbox replays every session journal into SQLite (idempotent),
// writes its consolidated trajectories document, and flags sessions whose
// task lease is now held by a different session (stale).
func ingestMailbox(ctx context.Context, mb *mailbox.Mailbox, cfgPath, dbFlag string) ([]ingestedSession, error) {
	st, _, _, err := openCLIStore(cfgPath, dbFlag, "")
	if err != nil {
		return nil, err
	}
	defer func() { _ = st.Close() }()
	ids, err := mb.SessionIDs()
	if err != nil {
		return nil, err
	}
	out := make([]ingestedSession, 0, len(ids))
	for _, sid := range ids {
		res := ingestedSession{SessionID: sid}
		doc, err := mb.ReadSessionJournal(sid)
		if err == nil {
			res.Messages, err = broker.IngestJournal(ctx, doc, st)
		}
		if err == nil {
			var meta atif.DocumentMeta
			var recs []atif.Record
			meta, recs, err = atif.Consolidate(doc, atif.ConsolidateOptions{CreateTime: time.Now().UTC().Format(time.RFC3339)})
			if err == nil {
				for _, r := range recs {
					if r.Trajectory == nil {
						continue
					}
					res.Status = r.Trajectory.Status
					if l, ok, lErr := mb.Lease(r.TrajectoryID); lErr == nil && ok && l.SessionID != sid {
						res.Stale = true
					}
				}
				var buf bytes.Buffer
				if err = atif.WriteDocument(&buf, meta, recs); err == nil {
					path := filepath.Join(mb.SessionDir(sid), "trajectories.atif.jsonl")
					if err = fsx.AtomicWrite(path, buf.Bytes(), 0o600); err == nil {
						res.Trajectory = path
					}
				}
			}
		}
		if err != nil {
			res.Error = err.Error()
		}
		out = append(out, res)
	}
	return out, nil
}

const defaultGraphPath = "~/.local/share/cine-graph-all"

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// appendRadius adds a compact blast-radius section to a task brief, keeping
// the result within limit bytes by listing fewer files.
func appendRadius(brief string, rep preflight.Report, limit int) string {
	var b strings.Builder
	b.WriteString("\n\n## Pre-flight blast radius (code graph)\n\n")
	totalFiles := len(rep.Files) + rep.TruncatedFiles
	if rep.Degraded {
		fmt.Fprintf(&b, "Code graph unavailable (%s); scope the change conservatively.\n", rep.Warning)
	} else {
		fmt.Fprintf(&b, "Size %s; %d files across %s.", rep.Size, totalFiles, strings.Join(rep.Repos, ", "))
		if rep.CrossRepo {
			b.WriteString(" **Cross-repo**: keep all repos consistent in one batch.")
		}
		if rep.Warning != "" {
			fmt.Fprintf(&b, " Note: %s.", rep.Warning)
		}
		b.WriteString(" Review these dependents before editing:\n\n")
	}
	head := b.String()
	if len(brief)+len(head) > limit {
		return brief
	}
	room := limit - len(brief) - len(head) - 32
	if room <= 0 {
		return brief + head
	}
	var list strings.Builder
	shown := 0
	for _, f := range rep.Files {
		line := "- `" + f + "`\n"
		if list.Len()+len(line) > room {
			break
		}
		list.WriteString(line)
		shown++
	}
	if shown < totalFiles {
		fmt.Fprintf(&list, "- … %d more\n", totalFiles-shown)
	}
	return brief + head + list.String()
}

// planMailbox groups open (unleased or lapsed) tasks into dispatch lanes;
// tasks without a pre-flight report are treated as degraded (serialised).
func planMailbox(mb *mailbox.Mailbox) ([]preflight.Lane, error) {
	sts, err := mb.Statuses()
	if err != nil {
		return nil, err
	}
	var reports []preflight.Report
	for _, st := range sts {
		if st.State == "leased" {
			continue
		}
		t, err := mb.Task(st.Task.TaskID)
		if err != nil {
			return nil, err
		}
		if t.Preflight != nil {
			reports = append(reports, *t.Preflight)
		} else {
			reports = append(reports, preflight.Report{TaskID: t.TaskID, Degraded: true, Warning: "no pre-flight report"})
		}
	}
	lanes := preflight.Plan(reports)
	if lanes == nil {
		lanes = []preflight.Lane{}
	}
	return lanes, nil
}
