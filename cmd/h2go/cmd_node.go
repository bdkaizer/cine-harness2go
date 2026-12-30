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
	"github.com/bdkaizer/cine-harness2go/internal/procx"
	"github.com/bdkaizer/cine-harness2go/internal/substrate/agy"
)

const nodeUsage = "Usage: h2go node <post|plan|run|cancel|status|ingest|messages> [flags]"

// runNodeCmd implements the remote work-session runner (`node`) and its
// coordinator helpers. Workers execute tasks under client-context supervision
// via `node run` (activity-gated lease renewal + immediate context teardown on
// lease loss/cancel/stall); the coordinator calls `post`, `plan`, `cancel`,
// `status`, `ingest`, and `messages`.
func runNodeCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if handled, code := isSubcommandHelp("node", args, ctx, stdout, stderr); handled {
		return code
	}
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		_, _ = fmt.Fprintln(stdout, nodeUsage)
		return 0
	}
	sub, rest := args[0], args[1:]
	fs := flag.NewFlagSet("h2go node "+sub, flag.ContinueOnError)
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
	case "cancel":
		id := fs.String("task-id", "", "Task ID to cancel (required)")
		reason := fs.String("reason", "", "Optional cancellation reason")
		run = func(mb *mailbox.Mailbox) (any, error) {
			l, err := mb.Cancel(*id, *reason)
			if err != nil {
				return nil, err
			}
			return map[string]any{"canceled": l.TaskID, "lease": l}, nil
		}
	case "run":
		id := fs.String("task-id", "", "Task to claim (default: first claimable)")
		agentName := fs.String("agent", "gemini-vm", "Agent name recorded in the journal")
		repoDir := fs.String("repo-dir", "", "Optional checkout directory (working dir for worker command, git harvest, and CI)")
		patchFile := fs.String("patch-file", "", "Optional path where worker writes git format-patch (auto-harvested from --repo-dir HEAD when omitted)")
		runCI := fs.Bool("run-ci", false, "Run `GOWORK=off BASH_ENV= bash scripts/ci.sh` inside --repo-dir under supervision before finishing")
		agyBin := fs.String("agy-bin", "agy", "Antigravity CLI binary when no explicit `-- <cmd> [args...]` worker command is given")
		model := fs.String("model", config.DefaultSolverModel, "Solver model ID when invoking default agy worker")
		turnStall := fs.Duration("turn-stall", mailbox.DefaultTurnStall, "Max silent model-turn wait before stall abort")
		toolStall := fs.Duration("tool-stall", mailbox.DefaultToolStall, "Max active tool duration before stall abort")
		idleToolStall := fs.Duration("idle-tool-stall", mailbox.DefaultIdleToolStall, "Max 0-output / 0-CPU-IO tool idle duration before stall abort")
		maxWall := fs.Duration("max-wall", mailbox.DefaultMaxWall, "Hard total wall-clock cap for the session")
		renewEvery := fs.Duration("renew-interval", 0, "Optional explicit lease renewal interval (default LeaseTTL/3)")
		note := fs.String("note", "", "Optional outcome note")
		run = func(mb *mailbox.Mailbox) (any, error) {
			return runSupervisedNode(ctx, mb, nodeRunOptions{
				taskID:        *id,
				agentName:     *agentName,
				repoDir:       *repoDir,
				patchFile:     *patchFile,
				runCI:         *runCI,
				agyBin:        *agyBin,
				model:         *model,
				cmdArgs:       fs.Args(),
				note:          *note,
				turnStall:     *turnStall,
				toolStall:     *toolStall,
				idleToolStall: *idleToolStall,
				maxWall:       *maxWall,
				renewInterval: *renewEvery,
			})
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
		_, _ = fmt.Fprintf(stderr, "h2go node: unknown subcommand %q\n%s\n", sub, nodeUsage)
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
			_, _ = fmt.Fprintln(stderr, "h2go node: --mailbox is required")
			return 2
		}
		var err error
		if mb, err = mailbox.Open(*mbDir, nil); err != nil {
			_, _ = fmt.Fprintf(stderr, "h2go node %s: %v\n", sub, err)
			return 1
		}
	}
	out, err := run(mb)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "h2go node %s: %v\n", sub, err)
		if errors.Is(err, mailbox.ErrLeaseLost) {
			return 3 // distinct code so supervisors/wrappers stop retrying a lost or canceled task
		}
		return 1
	}
	raw, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "h2go node %s: %v\n", sub, err)
		return 1
	}
	_, _ = fmt.Fprintln(stdout, string(raw))
	return 0
}

type nodeRunOptions struct {
	taskID        string
	agentName     string
	repoDir       string
	patchFile     string
	runCI         bool
	agyBin        string
	model         string
	cmdArgs       []string
	note          string
	turnStall     time.Duration
	toolStall     time.Duration
	idleToolStall time.Duration
	maxWall       time.Duration
	renewInterval time.Duration
}

type nodeRunResult struct {
	SessionID string          `json:"session_id"`
	TaskID    string          `json:"task_id"`
	Status    string          `json:"status"`
	Patch     string          `json:"patch,omitempty"`
	Summary   mailbox.Summary `json:"summary"`
}

func runSupervisedNode(ctx context.Context, mb *mailbox.Mailbox, opts nodeRunOptions) (nodeRunResult, error) {
	sid := newSessionID()
	host, _ := os.Hostname()
	workDir := strings.TrimSpace(opts.repoDir)
	var env *atif.Environment
	if workDir != "" {
		absDir, err := filepath.Abs(workDir)
		if err != nil {
			return nodeRunResult{}, fmt.Errorf("resolve --repo-dir: %w", err)
		}
		workDir = absDir
		env = &atif.Environment{OS: runtime.GOOS, Arch: runtime.GOARCH, Cwd: workDir}
	}

	sess, task, err := mb.StartSession(
		opts.taskID,
		sid,
		host,
		atif.AgentMetadata{Name: opts.agentName, Role: "worker"},
		env,
	)
	if err != nil {
		return nodeRunResult{}, err
	}
	defer func() { _ = sess.Close() }()

	sup, err := mailbox.NewSupervisor(sess, mailbox.WatchdogConfig{
		RenewInterval: opts.renewInterval,
		TurnStall:     opts.turnStall,
		ToolStall:     opts.toolStall,
		IdleToolStall: opts.idleToolStall,
		MaxWall:       opts.maxWall,
	})
	if err != nil {
		_ = sess.Abort("supervisor_init", err.Error(), true)
		return nodeRunResult{}, err
	}

	var tempHarvestPatch string
	defer func() {
		if tempHarvestPatch != "" {
			_ = os.Remove(tempHarvestPatch)
		}
	}()

	status, runErr := sup.Run(ctx, func(wctx context.Context, rep mailbox.ActivityReporter) (mailbox.Outcome, error) {
		sb, _ := mailbox.StartSidebandServer(rep)
		if sb != nil {
			defer func() { _ = sb.Close() }()
		}
		var baseSHA string
		if workDir != "" && opts.patchFile == "" {
			baseSHA = gitRevParseHEAD(wctx, workDir)
		}

		isCustomCmd := len(opts.cmdArgs) > 0
		var bin string
		var args []string
		if isCustomCmd {
			bin = opts.cmdArgs[0]
			args = opts.cmdArgs[1:]
		} else {
			bin = opts.agyBin
			if strings.TrimSpace(bin) == "" {
				bin = "agy"
			}
			wallSec := max(60, int(opts.maxWall.Seconds()))
			args = []string{
				"-p", task.Brief,
				"--output-format", "stream-json",
				"--model", opts.model,
				"--dangerously-skip-permissions",
				"--print-timeout", fmt.Sprintf("%ds", wallSec),
			}
		}

		childEnv := append(os.Environ(),
			"CHARNESS_TASK_ID="+task.TaskID,
			"CHARNESS_SESSION_ID="+sess.SessionID,
			"CHARNESS_TASK_REPO="+task.Repo,
			"CHARNESS_TASK_BRANCH="+task.Branch,
		)
		if opts.patchFile != "" {
			childEnv = append(childEnv, "CHARNESS_PATCH_FILE="+opts.patchFile)
		}
		if sb != nil {
			childEnv = append(childEnv, mailbox.SidebandEnvVar+"="+sb.SocketPath())
		}

		if isCustomCmd {
			rep.EnterTool(filepath.Base(bin), strings.Join(args, " "))
		}
		res, execErr := procx.Run(wctx, procx.Spec{
			Bin:  bin,
			Args: args,
			Dir:  workDir,
			Env:  childEnv,
			OnStart: func(pgid int) {
				rep.SetPGID(pgid)
			},
			OnOutput: func(n int) {
				rep.TouchOutput(n)
			},
			OnStdoutLine: func(line string) {
				mailbox.ParseAgyStreamLine(line, rep)
			},
		})
		rep.SetPGID(0)
		if isCustomCmd {
			rep.ExitTool(filepath.Base(bin))
		}
		if wctx.Err() != nil {
			return mailbox.Outcome{}, wctx.Err()
		}
		if execErr != nil {
			return mailbox.Outcome{}, execErr
		}
		if res.ExitCode != 0 {
			msg := strings.TrimSpace(res.Stderr)
			if msg == "" {
				msg = fmt.Sprintf("worker command %s exited %d", filepath.Base(bin), res.ExitCode)
			}
			return mailbox.Outcome{Note: msg}, fmt.Errorf("worker exited with code %d: %s", res.ExitCode, msg)
		}

		var ciExit *int
		if opts.runCI && workDir != "" {
			rep.EnterTool("scripts/ci.sh", "GOWORK=off BASH_ENV= bash scripts/ci.sh")
			ciEnv := append(config.ScrubEnv(nil), "GOWORK=off", "BASH_ENV=")
			ciRes, ciErr := procx.Run(wctx, procx.Spec{
				Bin:  "bash",
				Args: []string{"scripts/ci.sh"},
				Dir:  workDir,
				Env:  ciEnv,
				OnStart: func(pgid int) {
					rep.SetPGID(pgid)
				},
				OnOutput: func(n int) {
					rep.TouchOutput(n)
				},
			})
			rep.SetPGID(0)
			rep.ExitTool("scripts/ci.sh")
			if wctx.Err() != nil {
				return mailbox.Outcome{}, wctx.Err()
			}
			if ciErr != nil {
				return mailbox.Outcome{}, ciErr
			}
			code := ciRes.ExitCode
			ciExit = &code
			rep.Milestone(fmt.Sprintf("scripts/ci.sh exited %d", code), true)
		}

		patchPath := strings.TrimSpace(opts.patchFile)
		if patchPath != "" {
			if _, stErr := os.Stat(patchPath); stErr != nil {
				patchPath = ""
			}
		} else if workDir != "" && baseSHA != "" {
			if harvested, hErr := harvestRepoFormatPatch(wctx, workDir, baseSHA); hErr == nil && harvested != "" {
				patchPath = harvested
				tempHarvestPatch = harvested
			}
		}

		note := strings.TrimSpace(opts.note)
		if note == "" {
			if patchPath != "" {
				note = "patch delivered"
			} else {
				note = "no patch produced"
			}
		}
		return mailbox.Outcome{
			PatchPath: patchPath,
			CIExit:    ciExit,
			Note:      note,
		}, nil
	})

	out := nodeRunResult{
		SessionID: sid,
		TaskID:    task.TaskID,
		Status:    status,
		Summary:   sess.Summary(5),
	}
	if status == "completed" {
		out.Patch = sess.PatchPath()
	}
	if runErr != nil {
		return out, runErr
	}
	return out, nil
}

func gitRevParseHEAD(ctx context.Context, repoDir string) string {
	res, err := procx.Run(ctx, procx.Spec{
		Bin:     "git",
		Args:    []string{"rev-parse", "HEAD"},
		Dir:     repoDir,
		Timeout: 10 * time.Second,
	})
	if err != nil || res.ExitCode != 0 {
		return ""
	}
	return strings.TrimSpace(res.Stdout)
}

func harvestRepoFormatPatch(ctx context.Context, repoDir, baseSHA string) (string, error) {
	headSHA := gitRevParseHEAD(ctx, repoDir)
	if headSHA == "" {
		return "", nil
	}
	var patchBytes []byte
	if headSHA != baseSHA {
		res, err := procx.Run(ctx, procx.Spec{
			Bin:     "git",
			Args:    []string{"format-patch", "--stdout", "--binary", baseSHA + "..HEAD"},
			Dir:     repoDir,
			Timeout: 30 * time.Second,
		})
		if err != nil || res.ExitCode != 0 {
			return "", fmt.Errorf("git format-patch: %v", err)
		}
		patchBytes = []byte(res.Stdout)
	} else {
		res, err := procx.Run(ctx, procx.Spec{
			Bin:     "git",
			Args:    []string{"diff", "--binary", "HEAD"},
			Dir:     repoDir,
			Timeout: 30 * time.Second,
		})
		if err != nil || res.ExitCode != 0 {
			return "", fmt.Errorf("git diff: %v", err)
		}
		patchBytes = []byte(res.Stdout)
	}
	if len(bytes.TrimSpace(patchBytes)) == 0 {
		return "", nil
	}
	f, err := os.CreateTemp("", "charness-node-patch-*.patch")
	if err != nil {
		return "", err
	}
	path := f.Name()
	if _, err := f.Write(patchBytes); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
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
