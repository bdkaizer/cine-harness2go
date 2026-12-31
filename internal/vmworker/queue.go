package vmworker

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"
)

// NextOptions configures [Next] (`h2go vm next`), the Case 1 sequential queue
// driver with optional `--only` multi-tab lane pinning.
type NextOptions struct {
	InDir      string    // local directory containing downloaded vm-*.md briefs
	InNames    []string  // optional Drive in/ filenames
	OutDir     string    // optional local outbox directory
	OutNames   []string  // optional Drive out/ filenames
	Only       []string  // optional dispatch_id allowlist for multi-tab lane pinning
	BundlesDir string    // default /tmp/cine-bundles
	ReposRoot  string    // default /tmp/cine-gemvm-repos
	WorkRoot   string    // default /tmp/work
	StateDir   string    // default /tmp/h2go/state
	Out        io.Writer // optional writer for single-line audit events
	Now        time.Time
}

// NextResult summarizes one Case 1 queue progression step.
type NextResult struct {
	QueueComplete  bool         `json:"queue_complete"`
	Idle           bool         `json:"idle"`
	QueueIndex     int          `json:"queue_index,omitempty"`
	QueueTotal     int          `json:"queue_total,omitempty"`
	CompletedCount int          `json:"completed_count"`
	FailedCount    int          `json:"failed_count"`
	Started        *StartResult `json:"started,omitempty"`
	BriefBody      string       `json:"brief_body,omitempty"`
	OutputFiles    []string     `json:"output_files,omitempty"`
}

// Next selects the next unanswered Case 1 `vm-*.md` brief (filtered by
// `opts.Only` when set), clones it at exact `base_sha` via [Start], emits
// `event=START`, and returns the full brief body + dynamic guidance inline.
// When all matching briefs are complete, it emits `event=QUEUE_COMPLETE` and
// returns the combined upload list across all completed stages.
func Next(ctx context.Context, opts NextOptions) (NextResult, error) {
	now := opts.Now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	stateDir := strings.TrimSpace(opts.StateDir)
	if stateDir == "" {
		stateDir = DefaultStateDir
	}

	stRes, err := Status(ctx, StatusOptions{
		BundlesDir: opts.BundlesDir,
		ReposRoot:  opts.ReposRoot,
		StateDir:   stateDir,
		InDir:      opts.InDir,
		InNames:    opts.InNames,
		OutDir:     opts.OutDir,
		OutNames:   opts.OutNames,
	})
	if err != nil {
		return NextResult{}, fmt.Errorf("vmworker next: %w", err)
	}

	onlySet := make(map[string]bool, len(opts.Only))
	for _, id := range opts.Only {
		if t := strings.TrimSpace(id); t != "" {
			onlySet[t] = true
		}
	}
	matchesOnly := func(dispatchID string) bool {
		if len(onlySet) == 0 {
			return true
		}
		return onlySet[strings.TrimSpace(dispatchID)]
	}

	var pending []PendingBrief
	for _, pb := range stRes.PendingBriefs {
		if matchesOnly(pb.DispatchID) {
			pending = append(pending, pb)
		}
	}

	completedCount := 0
	failedCount := 0
	var allOutputs []string
	var lastStage, lastRepo, lastBranch string
	for _, st := range stRes.ExportedStages {
		if st.DispatchID == "" || !matchesOnly(st.DispatchID) {
			continue
		}
		completedCount++
		lastStage = st.StageID
		lastRepo = st.Repo
		lastBranch = st.Branch
		allOutputs = append(allOutputs, st.ExportedFiles...)
	}
	for _, st := range stRes.ActiveStages {
		if st.DispatchID == "" || !matchesOnly(st.DispatchID) {
			continue
		}
		if st.Status == StageStatusFailed {
			failedCount++
		}
	}

	if len(pending) == 0 {
		if completedCount > 0 || failedCount > 0 {
			slices.Sort(allOutputs)
			allOutputs = slices.Compact(allOutputs)
			_ = AppendAuditEvent(stateDir, lastStage, opts.Out, AuditEvent{
				Timestamp: now,
				Host:      "gemvm",
				Stage:     lastStage,
				Repo:      lastRepo,
				Branch:    lastBranch,
				Event:     "QUEUE_COMPLETE",
				Fields: []AuditKV{
					{Key: "completed", Value: fmt.Sprintf("%d", completedCount)},
					{Key: "failed", Value: fmt.Sprintf("%d", failedCount)},
				},
			})
			return NextResult{
				QueueComplete:  true,
				CompletedCount: completedCount,
				FailedCount:    failedCount,
				OutputFiles:    allOutputs,
			}, nil
		}
		return NextResult{Idle: true}, nil
	}

	nextBrief := pending[0]
	if strings.TrimSpace(nextBrief.Path) == "" {
		return NextResult{}, fmt.Errorf("vmworker next: pending brief %s has no local file path (download into --in-dir first)", nextBrief.DispatchID)
	}

	queueIdx := completedCount + 1
	queueTotal := completedCount + len(pending)

	startRes, err := Start(ctx, StartOptions{
		BriefPath:  nextBrief.Path,
		BundlesDir: opts.BundlesDir,
		WorkRoot:   opts.WorkRoot,
		StateDir:   stateDir,
		Now:        now,
	})
	if err != nil {
		return NextResult{}, err
	}

	_ = AppendAuditEvent(stateDir, startRes.StageID, opts.Out, AuditEvent{
		Timestamp: now,
		Host:      "gemvm",
		Stage:     startRes.StageID,
		Repo:      startRes.Repo,
		Branch:    startRes.Branch,
		Event:     "START",
		Fields: []AuditKV{
			{Key: "queue", Value: fmt.Sprintf("%d/%d", queueIdx, queueTotal)},
			{Key: "base", Value: shortSHA(startRes.BaseSHA)},
		},
	})

	rawBrief, rErr := os.ReadFile(nextBrief.Path)
	briefBody := ""
	if rErr == nil {
		briefBody = strings.TrimSpace(string(rawBrief))
	}

	return NextResult{
		QueueIndex:     queueIdx,
		QueueTotal:     queueTotal,
		CompletedCount: completedCount,
		FailedCount:    failedCount,
		Started:        &startRes,
		BriefBody:      briefBody,
	}, nil
}

// FormatNext renders a concise inline briefing for one [Next] step (or the
// combined upload checklist on `QUEUE_COMPLETE`).
func FormatNext(res NextResult) string {
	var b strings.Builder
	if res.QueueComplete {
		fmt.Fprintf(&b, "QUEUE_COMPLETE (completed=%d failed=%d)\n", res.CompletedCount, res.FailedCount)
		if len(res.OutputFiles) > 0 {
			b.WriteString("\nUpload all files below to gdrive/gem/git/out/ (mime_type: application/octet-stream):\n")
			for _, p := range res.OutputFiles {
				fmt.Fprintf(&b, "  - %s\n", p)
			}
		}
		b.WriteString("\nALL DONE — on Gram run h2go land\n")
		return b.String()
	}
	if res.Idle {
		return "No pending vm-*.md briefs.\n"
	}
	if res.Started != nil {
		fmt.Fprintf(&b, "=== Queue [%d/%d] ===\n", res.QueueIndex, res.QueueTotal)
		b.WriteString(FormatStart(*res.Started))
		b.WriteString("\nPure-Go h2go-vm tools:\n")
		b.WriteString("  h2go-vm vocab [term] | impact <stage> <Sym...> | plan <stage> [sec] | backlog <stage> | audit <stage>\n")
		if res.BriefBody != "" {
			b.WriteString("\n--- Brief Body ---\n")
			b.WriteString(res.BriefBody)
			b.WriteByte('\n')
		}
	}
	return b.String()
}
