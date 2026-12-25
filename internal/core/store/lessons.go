package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// LessonRecord is a distilled domain-library or VM-reported lesson indexed in FTS5.
type LessonRecord struct {
	LessonID           string `json:"lesson_id"`
	Suite              string `json:"suite,omitempty"`
	LibraryRoot        string `json:"library_root,omitempty"`
	Mode               string `json:"mode,omitempty"`
	Domain             string `json:"domain"`
	SourceRun          string `json:"source_run,omitempty"`
	SourceTask         string `json:"source_task,omitempty"`
	TaskSlug           string `json:"task_slug,omitempty"`
	AdoptedLabel       string `json:"adopted_label,omitempty"`
	Component          string `json:"component,omitempty"`
	Verdict            string `json:"verdict,omitempty"`
	Confidence         string `json:"confidence,omitempty"`
	ConfidenceLevel    string `json:"confidence_level,omitempty"`
	Cue                string `json:"cue"`
	Lesson             string `json:"lesson"`
	Evidence           string `json:"evidence"`
	EditsJSON          string `json:"edits_json,omitempty"`
	JudgeScoreJSON     string `json:"judge_score_json,omitempty"`
	ModifiedFilesJSON  string `json:"modified_files_json,omitempty"`
	HarnessDir         string `json:"harness_dir,omitempty"`
	ExperiencePath     string `json:"experience_path,omitempty"`
	Why                string `json:"why,omitempty"`
	ComponentsSummary  string `json:"components_summary,omitempty"`
	PromotedProposalID string `json:"promoted_proposal_id,omitempty"`
	CreatedAt          string `json:"created_at,omitempty"`
	UpdatedAt          string `json:"updated_at,omitempty"`
}

// LessonSearchOptions configures FTS5/filtered lesson retrieval.
type LessonSearchOptions struct {
	Domain     string
	Verdict    string // optional exact verdict filter (e.g., "helped")
	Query      string // free-text search terms for FTS5 MATCH
	Limit      int
	OnlyHelped bool
}

// UpsertLesson inserts or updates a LessonRecord by lesson_id.
func (s *Store) UpsertLesson(ctx context.Context, l LessonRecord) error {
	if strings.TrimSpace(l.LessonID) == "" {
		l.LessonID = SHA256Hex([]byte(l.Suite + "|" + l.Domain + "|" + l.SourceTask + "|" + l.Lesson))[:16]
	}
	if strings.TrimSpace(l.Lesson) == "" {
		return errors.New("store: lesson text is required")
	}
	now := nowRFC3339()
	if l.CreatedAt == "" {
		l.CreatedAt = now
	}
	if l.UpdatedAt == "" {
		l.UpdatedAt = now
	}
	if l.EditsJSON == "" {
		l.EditsJSON = "[]"
	}
	if l.ModifiedFilesJSON == "" {
		l.ModifiedFilesJSON = "[]"
	}
	if l.ConfidenceLevel == "" {
		l.ConfidenceLevel = "unknown"
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO lessons(
			lesson_id, suite, library_root, mode, domain, source_run, source_task, task_slug,
			adopted_label, component, verdict, confidence, confidence_level,
			cue, lesson, evidence, edits_json, judge_score_json, modified_files_json,
			harness_dir, experience_path, why, components_summary, promoted_proposal_id,
			created_at, updated_at
		) VALUES (
			?, ?, ?, ?, ?, ?, ?, ?,
			?, ?, ?, ?, ?,
			?, ?, ?, ?, ?, ?,
			?, ?, ?, ?, ?,
			?, ?
		)
		ON CONFLICT(lesson_id) DO UPDATE SET
			suite=excluded.suite,
			library_root=excluded.library_root,
			mode=excluded.mode,
			domain=excluded.domain,
			source_run=excluded.source_run,
			source_task=excluded.source_task,
			task_slug=excluded.task_slug,
			adopted_label=excluded.adopted_label,
			component=excluded.component,
			verdict=excluded.verdict,
			confidence=excluded.confidence,
			confidence_level=excluded.confidence_level,
			cue=excluded.cue,
			lesson=excluded.lesson,
			evidence=excluded.evidence,
			edits_json=excluded.edits_json,
			judge_score_json=excluded.judge_score_json,
			modified_files_json=excluded.modified_files_json,
			harness_dir=excluded.harness_dir,
			experience_path=excluded.experience_path,
			why=excluded.why,
			components_summary=excluded.components_summary,
			promoted_proposal_id=CASE WHEN excluded.promoted_proposal_id != '' THEN excluded.promoted_proposal_id ELSE lessons.promoted_proposal_id END,
			updated_at=excluded.updated_at`,
		l.LessonID, l.Suite, l.LibraryRoot, l.Mode, l.Domain, l.SourceRun, l.SourceTask, l.TaskSlug,
		l.AdoptedLabel, l.Component, l.Verdict, l.Confidence, l.ConfidenceLevel,
		l.Cue, l.Lesson, l.Evidence, l.EditsJSON, l.JudgeScoreJSON, l.ModifiedFilesJSON,
		l.HarnessDir, l.ExperiencePath, l.Why, l.ComponentsSummary, l.PromotedProposalID,
		l.CreatedAt, l.UpdatedAt,
	)
	return err
}

// MarkLessonPromoted links lessonID to an applied promotion proposal.
func (s *Store) MarkLessonPromoted(ctx context.Context, lessonID, proposalID string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE lessons SET promoted_proposal_id = ?, updated_at = ? WHERE lesson_id = ?`,
		proposalID, nowRFC3339(), lessonID,
	)
	return err
}

// SearchLessons queries lessons using FTS5 BM25 ranking when opts.Query yields
// searchable tokens, falling back to recency/confidence ordering otherwise.
func (s *Store) SearchLessons(ctx context.Context, opts LessonSearchOptions) ([]LessonRecord, error) {
	limit := opts.Limit
	if limit <= 0 {
		limit = 20
	}
	ftsExpr := buildFTSQuery(opts.Query)

	var conds []string
	var args []any
	if d := strings.TrimSpace(opts.Domain); d != "" {
		conds = append(conds, "l.domain = ?")
		args = append(args, d)
	}
	if opts.OnlyHelped {
		conds = append(conds, "LOWER(l.verdict) = 'helped'")
	} else if v := strings.TrimSpace(opts.Verdict); v != "" {
		conds = append(conds, "LOWER(l.verdict) = LOWER(?)")
		args = append(args, v)
	}

	var q string
	if ftsExpr != "" {
		q = `SELECT l.lesson_id, l.suite, l.library_root, l.mode, l.domain, l.source_run, l.source_task, l.task_slug,
		            l.adopted_label, l.component, l.verdict, l.confidence, l.confidence_level,
		            l.cue, l.lesson, l.evidence, l.edits_json, l.judge_score_json, l.modified_files_json,
		            l.harness_dir, l.experience_path, l.why, l.components_summary, l.promoted_proposal_id,
		            l.created_at, l.updated_at
		     FROM lessons_fts f
		     JOIN lessons l ON l.rowid_id = f.rowid
		     WHERE lessons_fts MATCH ?`
		args = append([]any{ftsExpr}, args...)
		if len(conds) > 0 {
			q += " AND " + strings.Join(conds, " AND ")
		}
		q += fmt.Sprintf(" ORDER BY bm25(lessons_fts) ASC, l.updated_at DESC LIMIT %d", limit)
	} else {
		q = `SELECT l.lesson_id, l.suite, l.library_root, l.mode, l.domain, l.source_run, l.source_task, l.task_slug,
		            l.adopted_label, l.component, l.verdict, l.confidence, l.confidence_level,
		            l.cue, l.lesson, l.evidence, l.edits_json, l.judge_score_json, l.modified_files_json,
		            l.harness_dir, l.experience_path, l.why, l.components_summary, l.promoted_proposal_id,
		            l.created_at, l.updated_at
		     FROM lessons l`
		if len(conds) > 0 {
			q += " WHERE " + strings.Join(conds, " AND ")
		}
		q += fmt.Sprintf(` ORDER BY
			CASE LOWER(l.verdict) WHEN 'helped' THEN 0 WHEN 'confounded' THEN 1 ELSE 2 END ASC,
			CASE LOWER(l.confidence_level) WHEN 'high' THEN 0 WHEN 'medium' THEN 1 WHEN 'low' THEN 2 ELSE 3 END ASC,
			l.updated_at DESC LIMIT %d`, limit)
	}

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []LessonRecord
	for rows.Next() {
		var l LessonRecord
		if err := rows.Scan(
			&l.LessonID, &l.Suite, &l.LibraryRoot, &l.Mode, &l.Domain, &l.SourceRun, &l.SourceTask, &l.TaskSlug,
			&l.AdoptedLabel, &l.Component, &l.Verdict, &l.Confidence, &l.ConfidenceLevel,
			&l.Cue, &l.Lesson, &l.Evidence, &l.EditsJSON, &l.JudgeScoreJSON, &l.ModifiedFilesJSON,
			&l.HarnessDir, &l.ExperiencePath, &l.Why, &l.ComponentsSummary, &l.PromotedProposalID,
			&l.CreatedAt, &l.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// buildFTSQuery extracts safe alphanumeric tokens from raw text and joins up to
// 12 distinct terms with OR so FTS5 never fails on punctuation or operators.
func buildFTSQuery(raw string) string {
	stop := map[string]bool{
		"the": true, "and": true, "for": true, "with": true, "from": true,
		"that": true, "this": true, "into": true, "your": true, "should": true,
		"must": true, "using": true, "have": true, "when": true, "not": true,
	}
	seen := make(map[string]bool)
	var terms []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() == 0 {
			return
		}
		tok := strings.ToLower(cur.String())
		cur.Reset()
		if len(tok) < 3 || stop[tok] || seen[tok] {
			return
		}
		seen[tok] = true
		terms = append(terms, `"`+tok+`"`)
	}
	for _, r := range raw {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			cur.WriteRune(r)
		} else {
			flush()
			if len(terms) >= 12 {
				break
			}
		}
	}
	if len(terms) < 12 {
		flush()
	}
	return strings.Join(terms, " OR ")
}
