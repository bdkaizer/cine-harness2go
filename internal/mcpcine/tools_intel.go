package mcpcine

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/bdkaizer/cine-harness2go/internal/core/store"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
	"github.com/bdkaizer/cine-harness2go/internal/preflight"
)

func runPreflightImpact(ctx context.Context, s *Server, args json.RawMessage, _ *TaskHandle) (toolOutput, error) {
	var a struct {
		Repo  string   `json:"repo"`
		Seeds []string `json:"seeds"`
		Depth int      `json:"depth"`
	}
	if err := decode(args, &a); err != nil {
		return toolOutput{}, err
	}
	if _, err := s.reg.RepoDir(a.Repo); err != nil {
		return toolOutput{}, err
	}
	if len(a.Seeds) == 0 {
		return toolOutput{}, fmt.Errorf("seeds must contain at least one symbol")
	}
	if len(a.Seeds) > preflight.MaxSeeds {
		return toolOutput{}, fmt.Errorf("at most %d seeds allowed", preflight.MaxSeeds)
	}
	cleanSeeds := make([]string, 0, len(a.Seeds))
	for _, sym := range a.Seeds {
		sym = strings.TrimSpace(sym)
		if !preflight.ValidSymbol(sym) {
			return toolOutput{}, fmt.Errorf("invalid seed symbol %q (want Func or Type.Method)", sym)
		}
		cleanSeeds = append(cleanSeeds, sym)
	}
	depth := a.Depth
	if depth <= 0 {
		depth = preflight.DefaultDepth
	}

	g, _ := s.resolveGraph()
	rep, err := preflight.Analyze(ctx, g, preflight.Task{
		ID:    "mcp-impact",
		Repo:  a.Repo,
		Seeds: cleanSeeds,
	}, depth)
	if err != nil {
		return toolOutput{}, err
	}

	files := rep.Files
	if len(files) > 32 {
		files = files[:32]
	}
	data := map[string]any{
		"repo":            a.Repo,
		"seeds":           cleanSeeds,
		"size":            rep.Size,
		"cross_repo":      rep.CrossRepo,
		"degraded":        rep.Degraded,
		"warning":         rep.Warning,
		"repos":           rep.Repos,
		"files":           files,
		"total_files":     len(rep.Files) + rep.TruncatedFiles,
		"truncated_files": rep.TruncatedFiles + max(0, len(rep.Files)-len(files)),
	}

	var md strings.Builder
	if rep.Degraded {
		fmt.Fprintf(&md, "Preflight degraded (%s); scope edits conservatively.", rep.Warning)
	} else {
		fmt.Fprintf(&md, "Blast radius **%s** (%d files across %s).", rep.Size, len(rep.Files)+rep.TruncatedFiles, strings.Join(rep.Repos, ", "))
		if rep.CrossRepo {
			md.WriteString(" **Cross-repo impact detected** — verify downstream callers.")
		}
		for _, f := range files[:min(12, len(files))] {
			fmt.Fprintf(&md, "\n- `%s`", f)
		}
		if rem := len(rep.Files) + rep.TruncatedFiles - min(12, len(files)); rem > 0 {
			fmt.Fprintf(&md, "\n- … %d more", rem)
		}
	}
	return toolOutput{Summary: md.String(), Data: data}, nil
}

type lessonEntry struct {
	LessonID  string `json:"lesson_id"`
	Domain    string `json:"domain"`
	Component string `json:"component,omitempty"`
	Cue       string `json:"cue"`
	Lesson    string `json:"lesson"`
}

func runLessonSearch(ctx context.Context, s *Server, args json.RawMessage, _ *TaskHandle) (toolOutput, error) {
	var a struct {
		Domain     string `json:"domain"`
		Query      string `json:"query"`
		OnlyHelped *bool  `json:"only_helped"`
		Limit      int    `json:"limit"`
	}
	if err := decode(args, &a); err != nil {
		return toolOutput{}, err
	}
	if s.opts.Store == nil {
		return toolOutput{
			Summary: "Lesson store not configured on this cine-mcp instance.",
			Data: map[string]any{
				"available": false,
				"count":     0,
				"lessons":   []lessonEntry{},
			},
		}, nil
	}
	limit := a.Limit
	if limit <= 0 {
		limit = 5
	}
	if limit > 10 {
		limit = 10
	}
	onlyHelped := true
	if a.OnlyHelped != nil {
		onlyHelped = *a.OnlyHelped
	}
	recs, err := s.opts.Store.SearchLessons(ctx, store.LessonSearchOptions{
		Domain:     strings.TrimSpace(a.Domain),
		Query:      strings.TrimSpace(a.Query),
		Limit:      limit,
		OnlyHelped: onlyHelped,
	})
	if err != nil {
		return toolOutput{}, fmt.Errorf("search lessons: %w", err)
	}

	items := make([]lessonEntry, 0, len(recs))
	var md strings.Builder
	for _, r := range recs {
		// Enforce answer-free taint guard: never emit any field carrying grader markers.
		cue := capText(strings.TrimSpace(r.Cue), 220)
		les := capText(strings.TrimSpace(r.Lesson), 420)
		if containsGraderVerdictMarker(cue) || containsGraderVerdictMarker(les) {
			continue
		}
		items = append(items, lessonEntry{
			LessonID:  r.LessonID,
			Domain:    r.Domain,
			Component: r.Component,
			Cue:       cue,
			Lesson:    les,
		})
		fmt.Fprintf(&md, "- **[%s]** *Cue:* %s — %s\n", r.Domain, cue, les)
	}
	if len(items) == 0 {
		md.WriteString("No matching promoted lessons found.")
	}
	return toolOutput{
		Summary: strings.TrimSpace(md.String()),
		Data: map[string]any{
			"available": true,
			"count":     len(items),
			"lessons":   items,
		},
	}, nil
}

func containsGraderVerdictMarker(s string) bool {
	for _, m := range tree.GraderVerdictMarkers {
		if strings.Contains(s, m) {
			return true
		}
	}
	return false
}
