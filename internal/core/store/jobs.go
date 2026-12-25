package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// WebJobRecord persists one web.JobManager job in SQLite.
type WebJobRecord struct {
	JobID       string   `json:"job_id"`
	Kind        string   `json:"kind"`
	Args        []string `json:"args"`
	Status      string   `json:"status"`
	ExitCode    int      `json:"exit_code"`
	StartedAt   string   `json:"started_at"`
	FinishedAt  string   `json:"finished_at,omitempty"`
	DurationSec float64  `json:"duration_sec"`
	Error       string   `json:"error,omitempty"`
	UpdatedAt   string   `json:"updated_at,omitempty"`
	Logs        []string `json:"logs,omitempty"`
}

// UpsertWebJob inserts or updates a WebJobRecord and optionally replaces its logs
// when j.Logs is non-nil.
func (s *Store) UpsertWebJob(ctx context.Context, j WebJobRecord) error {
	if strings.TrimSpace(j.JobID) == "" {
		return errors.New("store: job_id is required")
	}
	now := nowRFC3339()
	if j.StartedAt == "" {
		j.StartedAt = now
	}
	if j.UpdatedAt == "" {
		j.UpdatedAt = now
	}
	argsJSON := "[]"
	if len(j.Args) > 0 {
		if b, err := json.Marshal(j.Args); err == nil {
			argsJSON = string(b)
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO web_jobs(
			job_id, kind, args_json, status, exit_code,
			started_at, finished_at, duration_sec, error, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(job_id) DO UPDATE SET
			kind=excluded.kind,
			args_json=excluded.args_json,
			status=excluded.status,
			exit_code=excluded.exit_code,
			started_at=excluded.started_at,
			finished_at=excluded.finished_at,
			duration_sec=excluded.duration_sec,
			error=excluded.error,
			updated_at=excluded.updated_at`,
		j.JobID, j.Kind, argsJSON, j.Status, j.ExitCode,
		j.StartedAt, j.FinishedAt, j.DurationSec, j.Error, j.UpdatedAt,
	); err != nil {
		return err
	}

	if j.Logs != nil {
		if _, err := tx.ExecContext(ctx, `DELETE FROM web_job_logs WHERE job_id = ?`, j.JobID); err != nil {
			return err
		}
		stmt, err := tx.PrepareContext(ctx, `INSERT INTO web_job_logs(job_id, seq, line, logged_at) VALUES (?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer func() { _ = stmt.Close() }()
		for i, line := range j.Logs {
			if _, err := stmt.ExecContext(ctx, j.JobID, i, line, now); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// ListWebJobs returns persisted web jobs newest-first, hydrating their log lines.
func (s *Store) ListWebJobs(ctx context.Context, limit int) ([]WebJobRecord, error) {
	q := `SELECT job_id, kind, args_json, status, exit_code,
	             started_at, finished_at, duration_sec, error, updated_at
	      FROM web_jobs ORDER BY started_at DESC, job_id DESC`
	if limit > 0 {
		q += fmt.Sprintf(" LIMIT %d", limit)
	}
	rows, err := s.db.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	var out []WebJobRecord
	for rows.Next() {
		var j WebJobRecord
		var argsJSON string
		if err := rows.Scan(
			&j.JobID, &j.Kind, &argsJSON, &j.Status, &j.ExitCode,
			&j.StartedAt, &j.FinishedAt, &j.DurationSec, &j.Error, &j.UpdatedAt,
		); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = json.Unmarshal([]byte(argsJSON), &j.Args)
		out = append(out, j)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		logs, lErr := s.listWebJobLogs(ctx, out[i].JobID)
		if lErr != nil {
			return nil, lErr
		}
		out[i].Logs = logs
	}
	return out, nil
}

func (s *Store) listWebJobLogs(ctx context.Context, jobID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT line FROM web_job_logs WHERE job_id = ? ORDER BY seq ASC`, jobID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	logs := []string{}
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return nil, err
		}
		logs = append(logs, line)
	}
	return logs, rows.Err()
}
