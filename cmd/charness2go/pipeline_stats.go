package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// PhaseResources captures compute, LLM token, spend, and artifact-footprint
// telemetry for one major pipeline stage (or aggregated across the whole run).
type PhaseResources struct {
	CPUUserSec      float64 `json:"cpu_user_sec,omitempty"`
	CPUSysSec       float64 `json:"cpu_sys_sec,omitempty"`
	CPUTotalSec     float64 `json:"cpu_total_sec,omitempty"`
	SelfPeakRSSMB   float64 `json:"self_peak_rss_mb,omitempty"`
	ChildPeakRSSMB  float64 `json:"child_peak_rss_mb,omitempty"`
	Rollouts        int     `json:"rollouts,omitempty"`
	Sessions        int     `json:"sessions,omitempty"`
	InputTokens     int64   `json:"input_tokens,omitempty"`
	OutputTokens    int64   `json:"output_tokens,omitempty"`
	ThinkingTokens  int64   `json:"thinking_tokens,omitempty"`
	CacheReadTokens int64   `json:"cache_read_tokens,omitempty"`
	TotalTokens     int64   `json:"total_tokens,omitempty"`
	SpendUSD        float64 `json:"spend_usd,omitempty"`
	ArtifactsBytes  int64   `json:"artifacts_bytes,omitempty"`
}

func (r *PhaseResources) add(other PhaseResources) {
	r.CPUUserSec += other.CPUUserSec
	r.CPUSysSec += other.CPUSysSec
	r.CPUTotalSec += other.CPUTotalSec
	if other.SelfPeakRSSMB > r.SelfPeakRSSMB {
		r.SelfPeakRSSMB = other.SelfPeakRSSMB
	}
	if other.ChildPeakRSSMB > r.ChildPeakRSSMB {
		r.ChildPeakRSSMB = other.ChildPeakRSSMB
	}
	r.Rollouts += other.Rollouts
	r.Sessions += other.Sessions
	r.InputTokens += other.InputTokens
	r.OutputTokens += other.OutputTokens
	r.ThinkingTokens += other.ThinkingTokens
	r.CacheReadTokens += other.CacheReadTokens
	r.TotalTokens = r.InputTokens + r.OutputTokens + r.ThinkingTokens
	r.SpendUSD = math.Round((r.SpendUSD+other.SpendUSD)*100) / 100
	r.ArtifactsBytes += other.ArtifactsBytes
}

type rusageSnap struct {
	selfUser  float64
	selfSys   float64
	selfRSSMB float64
	chUser    float64
	chSys     float64
	chRSSMB   float64
}

func captureRusage() rusageSnap {
	var selfRU, chRU syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &selfRU)
	_ = syscall.Getrusage(syscall.RUSAGE_CHILDREN, &chRU)
	tvSec := func(tv syscall.Timeval) float64 {
		return float64(tv.Sec) + float64(tv.Usec)/1e6
	}
	// On Linux, Maxrss is reported in KiB.
	return rusageSnap{
		selfUser:  tvSec(selfRU.Utime),
		selfSys:   tvSec(selfRU.Stime),
		selfRSSMB: float64(selfRU.Maxrss) / 1024.0,
		chUser:    tvSec(chRU.Utime),
		chSys:     tvSec(chRU.Stime),
		chRSSMB:   float64(chRU.Maxrss) / 1024.0,
	}
}

func diffRusage(before, after rusageSnap) PhaseResources {
	u := max(0.0, (after.selfUser-before.selfUser)+(after.chUser-before.chUser))
	s := max(0.0, (after.selfSys-before.selfSys)+(after.chSys-before.chSys))
	return PhaseResources{
		CPUUserSec:     round2f(u),
		CPUSysSec:      round2f(s),
		CPUTotalSec:    round2f(u + s),
		SelfPeakRSSMB:  round1f(after.selfRSSMB),
		ChildPeakRSSMB: round1f(after.chRSSMB),
	}
}

// collectRunPhaseUsage aggregates proposer/selector session and solver rollout
// tokens from task `summary.json` ledgers (which already include both R rollouts
// and P proposer sessions). For any task lacking a populated ledger, it falls
// back to parsing `executions/<ns>/<task>/*/trajectory.stream.jsonl`.
func collectRunPhaseUsage(runsDir, runNSDir string) PhaseResources {
	var res PhaseResources
	ns := filepath.Base(runNSDir)
	execDir := filepath.Join(runsDir, "executions", ns)
	countedTasks := make(map[string]bool)

	// 1. Primary source: `<runNSDir>/<task>/summary.json` ledgers (R rollouts + P sessions).
	summaries, _ := filepath.Glob(filepath.Join(runNSDir, "*", "summary.json"))
	for _, sp := range summaries {
		taskID := filepath.Base(filepath.Dir(sp))
		raw, err := os.ReadFile(sp)
		if err != nil {
			continue
		}
		var doc struct {
			Modes map[string]struct {
				Ledger struct {
					R               int     `json:"R"`
					P               int     `json:"P"`
					InputTokens     int64   `json:"input_tokens"`
					OutputTokens    int64   `json:"output_tokens"`
					ThinkingTokens  int64   `json:"thinking_tokens"`
					CacheReadTokens int64   `json:"cache_read_tokens"`
					USD             float64 `json:"usd"`
				} `json:"ledger"`
			} `json:"modes"`
			Selections map[string]struct {
				USD float64 `json:"usd"`
			} `json:"selections"`
		}
		if json.Unmarshal(raw, &doc) != nil {
			continue
		}
		var taskTok int64
		for _, m := range doc.Modes {
			res.Rollouts += m.Ledger.R
			res.Sessions += m.Ledger.P
			res.InputTokens += m.Ledger.InputTokens
			res.OutputTokens += m.Ledger.OutputTokens
			res.ThinkingTokens += m.Ledger.ThinkingTokens
			res.CacheReadTokens += m.Ledger.CacheReadTokens
			res.SpendUSD += m.Ledger.USD
			taskTok += m.Ledger.InputTokens + m.Ledger.OutputTokens + m.Ledger.ThinkingTokens + m.Ledger.CacheReadTokens
		}
		for _, sel := range doc.Selections {
			res.SpendUSD += sel.USD
		}
		if taskTok > 0 {
			countedTasks[taskID] = true
		}
	}

	// 2. Fallback for tasks without a populated ledger: scan execution streams.
	streams, _ := filepath.Glob(filepath.Join(execDir, "*", "*", "trajectory.stream.jsonl"))
	for _, stPath := range streams {
		taskID := filepath.Base(filepath.Dir(filepath.Dir(stPath)))
		if countedTasks[taskID] {
			continue
		}
		in, out, think, cache := parseStreamResultUsage(stPath)
		res.Rollouts++
		res.InputTokens += in
		res.OutputTokens += out
		res.ThinkingTokens += think
		res.CacheReadTokens += cache
	}

	res.TotalTokens = res.InputTokens + res.OutputTokens + res.ThinkingTokens
	res.SpendUSD = round2f(res.SpendUSD)
	res.ArtifactsBytes = dirSizeBytes(runNSDir) + dirSizeBytes(execDir)
	return res
}

// collectWorkPhaseUsage aggregates solver rollout tokens and artifact size from a `work` batch directory.
func collectWorkPhaseUsage(workDir string) PhaseResources {
	var res PhaseResources
	streams, _ := filepath.Glob(filepath.Join(workDir, "*", "rollout", "trajectory.stream.jsonl"))
	for _, stPath := range streams {
		in, out, think, cache := parseStreamResultUsage(stPath)
		res.Rollouts++
		res.InputTokens += in
		res.OutputTokens += out
		res.ThinkingTokens += think
		res.CacheReadTokens += cache
	}
	res.TotalTokens = res.InputTokens + res.OutputTokens + res.ThinkingTokens
	res.ArtifactsBytes = dirSizeBytes(workDir)
	return res
}

// collectCuratorAuditUsage aggregates curator proposer sessions written since startTime.
func collectCuratorAuditUsage(auditDir string, since time.Time) PhaseResources {
	var res PhaseResources
	metas, _ := filepath.Glob(filepath.Join(auditDir, "*.meta.json"))
	for _, mp := range metas {
		st, err := os.Stat(mp)
		if err != nil || st.ModTime().Before(since.Add(-2*time.Second)) {
			continue
		}
		raw, rErr := os.ReadFile(mp)
		if rErr != nil {
			continue
		}
		var doc struct {
			CostUSD float64 `json:"cost_usd"`
			Tokens  struct {
				InputTokens     int64 `json:"input_tokens"`
				OutputTokens    int64 `json:"output_tokens"`
				ThinkingTokens  int64 `json:"thinking_tokens"`
				CacheReadTokens int64 `json:"cache_read_tokens"`
			} `json:"tokens"`
		}
		if json.Unmarshal(raw, &doc) != nil {
			continue
		}
		res.Sessions++
		res.InputTokens += doc.Tokens.InputTokens
		res.OutputTokens += doc.Tokens.OutputTokens
		res.ThinkingTokens += doc.Tokens.ThinkingTokens
		res.CacheReadTokens += doc.Tokens.CacheReadTokens
		res.SpendUSD += doc.CostUSD
	}
	res.TotalTokens = res.InputTokens + res.OutputTokens + res.ThinkingTokens
	res.SpendUSD = round2f(res.SpendUSD)
	return res
}

// parseStreamResultUsage extracts usage counters from the terminal `{"event":"result", ...}`
// line of an `agy` rollout `trajectory.stream.jsonl`.
func parseStreamResultUsage(path string) (inTok, outTok, thinkTok, cacheTok int64) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, 0, 0
	}
	defer func() { _ = f.Close() }()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		ln := sc.Bytes()
		if !strings.Contains(string(ln), `"event":"result"`) {
			continue
		}
		var ev struct {
			Event  string `json:"event"`
			Result struct {
				Usage struct {
					InputTokens     int64 `json:"input_tokens"`
					OutputTokens    int64 `json:"output_tokens"`
					ThinkingTokens  int64 `json:"thinking_tokens"`
					CacheReadTokens int64 `json:"cache_read_tokens"`
				} `json:"usage"`
			} `json:"result"`
		}
		if json.Unmarshal(ln, &ev) == nil && ev.Event == "result" {
			u := ev.Result.Usage
			inTok = u.InputTokens
			outTok = u.OutputTokens
			thinkTok = u.ThinkingTokens
			cacheTok = u.CacheReadTokens
		}
	}
	return inTok, outTok, thinkTok, cacheTok
}

func fileSizeBytes(path string) int64 {
	if strings.TrimSpace(path) == "" {
		return 0
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return 0
	}
	return info.Size()
}

func dirSizeBytes(root string) int64 {
	if strings.TrimSpace(root) == "" {
		return 0
	}
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, iErr := d.Info(); iErr == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}

// RenderPipelineSummary formats a human-readable Markdown/console Ending Stat Summary
// showing wall-clock time, % share, CPU, peak RSS, rollouts/sessions, tokens, spend,
// and disk footprint for every major pipeline phase and the grand total.
func RenderPipelineSummary(rec PipelineRecord) string {
	var b strings.Builder
	status := "OK"
	if !rec.OK {
		status = "FAILED"
	}
	totPeak := math.Max(rec.TotalResources.ChildPeakRSSMB, rec.TotalResources.SelfPeakRSSMB)
	fmt.Fprintf(&b, "\n=== Workflow Ending Stat Summary: %s (%s) ===\n", rec.ID, status)
	fmt.Fprintf(&b, "Suite: %s | Wall Clock: %s | CPU (u+s): %.1fs | Peak RSS: %.1f MB (self %.1f / child %.1f)\n",
		rec.Suite, fmtDurSec(rec.DurationSec), rec.TotalResources.CPUTotalSec,
		totPeak, rec.TotalResources.SelfPeakRSSMB, rec.TotalResources.ChildPeakRSSMB)
	fmt.Fprintf(&b, "LLM: %d rollout(s), %d session(s) | Tokens: %s in / %s out / %s think / %s cache | Spend: $%.2f | Artifacts: %s\n\n",
		rec.TotalResources.Rollouts, rec.TotalResources.Sessions,
		fmtCount(rec.TotalResources.InputTokens), fmtCount(rec.TotalResources.OutputTokens),
		fmtCount(rec.TotalResources.ThinkingTokens), fmtCount(rec.TotalResources.CacheReadTokens),
		rec.TotalResources.SpendUSD, fmtBytes(rec.TotalResources.ArtifactsBytes))

	b.WriteString("| Phase | Status | Wall Time | Share | CPU (u+s) | Peak RSS | Rollouts/Sess | Tokens (in / out / think / cache) | Disk | Summary |\n")
	b.WriteString("| :--- | :---: | ---: | ---: | ---: | ---: | :---: | :--- | ---: | :--- |\n")

	totalDur := rec.DurationSec
	if totalDur <= 0 {
		for _, s := range rec.Steps {
			totalDur += s.DurationSec
		}
	}
	for _, st := range rec.Steps {
		stStatus := "ok"
		if !st.OK {
			stStatus = "FAIL"
		}
		share := "0.0%"
		if totalDur > 0 {
			share = fmt.Sprintf("%.1f%%", 100.0*st.DurationSec/totalDur)
		}
		r := st.Resources
		peakRSS := math.Max(r.ChildPeakRSSMB, r.SelfPeakRSSMB)
		rsStr := "—"
		if r.Rollouts > 0 || r.Sessions > 0 {
			rsStr = fmt.Sprintf("%dR / %dS", r.Rollouts, r.Sessions)
		}
		tokStr := "—"
		if r.InputTokens > 0 || r.OutputTokens > 0 || r.ThinkingTokens > 0 || r.CacheReadTokens > 0 {
			tokStr = fmt.Sprintf("%s / %s / %s / %s",
				fmtCount(r.InputTokens), fmtCount(r.OutputTokens),
				fmtCount(r.ThinkingTokens), fmtCount(r.CacheReadTokens))
		}
		note := st.Summary
		if !st.OK && st.Error != "" {
			note = st.Error
		}
		fmt.Fprintf(&b, "| `%s` | %s | %s | %s | %.1fs | %.0f MB | %s | %s | %s | %s |\n",
			st.Stage, stStatus, fmtDurSec(st.DurationSec), share,
			r.CPUTotalSec, peakRSS, rsStr, tokStr, fmtBytes(r.ArtifactsBytes), note)
	}
	fmt.Fprintf(&b, "| **TOTAL** | **%s** | **%s** | **100.0%%** | **%.1fs** | **%.0f MB** | **%dR / %dS** | **%s / %s / %s / %s** | **%s** | |\n",
		status, fmtDurSec(rec.DurationSec), rec.TotalResources.CPUTotalSec, totPeak,
		rec.TotalResources.Rollouts, rec.TotalResources.Sessions,
		fmtCount(rec.TotalResources.InputTokens), fmtCount(rec.TotalResources.OutputTokens),
		fmtCount(rec.TotalResources.ThinkingTokens), fmtCount(rec.TotalResources.CacheReadTokens),
		fmtBytes(rec.TotalResources.ArtifactsBytes))

	return b.String()
}

func fmtDurSec(sec float64) string {
	if sec < 0.05 {
		return "0s"
	}
	if sec < 1.0 {
		return fmt.Sprintf("%.2fs", sec)
	}
	return time.Duration(sec * float64(time.Second)).Round(time.Second).String()
}

func fmtCount(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.2fM", float64(n)/1e6)
	case n >= 1_000:
		return fmt.Sprintf("%.1fK", float64(n)/1e3)
	default:
		return fmt.Sprintf("%d", n)
	}
}

func fmtBytes(b int64) string {
	switch {
	case b <= 0:
		return "—"
	case b >= 1<<30:
		return fmt.Sprintf("%.2f GB", float64(b)/float64(1<<30))
	case b >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(b)/float64(1<<20))
	case b >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(b)/float64(1<<10))
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func round1f(v float64) float64 { return math.Round(v*10) / 10 }
func round2f(v float64) float64 { return math.Round(v*100) / 100 }
