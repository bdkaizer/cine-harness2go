// Package store implements a pure-Go (modernc.org/sqlite) WAL + FTS5 local
// SQLite source-of-truth database for cine-harness2go runs, task verification
// metrics, domain lessons, Gemini VM dispatches, promotion proposals/ledger,
// and web job history, with atomic VACUUM INTO backups for Google Drive.
package store

const currentSchemaVersion = 5

const schemaV1SQL = `
CREATE TABLE IF NOT EXISTS schema_migrations (
	version    INTEGER PRIMARY KEY,
	applied_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS runs (
	run_id          TEXT PRIMARY KEY,
	kind            TEXT NOT NULL,          -- 'run' | 'work' | 'gemvm'
	origin          TEXT NOT NULL,          -- 'local-adapt' | 'local-work' | 'gemvm'
	label           TEXT NOT NULL DEFAULT '',
	path            TEXT NOT NULL DEFAULT '',
	suite           TEXT NOT NULL DEFAULT '',
	mode            TEXT NOT NULL DEFAULT '',
	k               INTEGER NOT NULL DEFAULT 0,
	tag             TEXT NOT NULL DEFAULT '',
	solver_model    TEXT NOT NULL DEFAULT '',
	proposer_model  TEXT NOT NULL DEFAULT '',
	selector_model  TEXT NOT NULL DEFAULT '',
	library_root    TEXT NOT NULL DEFAULT '',
	base_harness_fp TEXT NOT NULL DEFAULT '',
	status          TEXT NOT NULL DEFAULT 'ok',
	tasks_total     INTEGER NOT NULL DEFAULT 0,
	tasks_graded    INTEGER NOT NULL DEFAULT 0,
	mean_score_pct  REAL,
	all_pass_pct    REAL,
	mean_cov_pct    REAL,
	ci_pass_count   INTEGER NOT NULL DEFAULT 0,
	ci_total_count  INTEGER NOT NULL DEFAULT 0,
	total_tests     INTEGER NOT NULL DEFAULT 0,
	total_prod_loc  INTEGER NOT NULL DEFAULT 0,
	total_test_loc  INTEGER NOT NULL DEFAULT 0,
	duration_sec    REAL NOT NULL DEFAULT 0,
	spend_usd       REAL NOT NULL DEFAULT 0,
	started_at      TEXT NOT NULL DEFAULT '',
	finished_at     TEXT NOT NULL DEFAULT '',
	updated_at      TEXT NOT NULL,
	meta_json       TEXT NOT NULL DEFAULT '{}'
);

CREATE INDEX IF NOT EXISTS idx_runs_kind_updated ON runs(kind, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_runs_suite ON runs(suite);

CREATE TABLE IF NOT EXISTS task_results (
	run_id            TEXT NOT NULL,
	task_id           TEXT NOT NULL,
	label             TEXT NOT NULL DEFAULT '',
	domain            TEXT NOT NULL DEFAULT '',
	repo              TEXT NOT NULL DEFAULT '',
	branch            TEXT NOT NULL DEFAULT '',
	base_sha          TEXT NOT NULL DEFAULT '',
	run_dir           TEXT NOT NULL DEFAULT '',
	patch_path        TEXT NOT NULL DEFAULT '',
	patch_sha256      TEXT NOT NULL DEFAULT '',
	patch_text        TEXT NOT NULL DEFAULT '',
	chosen            INTEGER NOT NULL DEFAULT 1,
	chosen_is_base    INTEGER NOT NULL DEFAULT 0,
	ok                INTEGER NOT NULL DEFAULT 0,
	graded            INTEGER NOT NULL DEFAULT 0,
	all_pass          INTEGER NOT NULL DEFAULT 0,
	n_passed          INTEGER NOT NULL DEFAULT 0,
	n_criteria        INTEGER NOT NULL DEFAULT 0,
	score_pct         REAL,
	test_passed       INTEGER NOT NULL DEFAULT 0,
	test_total        INTEGER NOT NULL DEFAULT 0,
	vet_ok            INTEGER,
	lint_ok           INTEGER,
	ci_ok             INTEGER,
	coverage_pct      REAL,
	prod_loc          INTEGER NOT NULL DEFAULT 0,
	test_loc          INTEGER NOT NULL DEFAULT 0,
	changed_files_json TEXT NOT NULL DEFAULT '[]',
	duration_sec      REAL NOT NULL DEFAULT 0,
	input_tokens      INTEGER NOT NULL DEFAULT 0,
	output_tokens     INTEGER NOT NULL DEFAULT 0,
	thinking_tokens   INTEGER NOT NULL DEFAULT 0,
	cache_read_tokens INTEGER NOT NULL DEFAULT 0,
	transcript_path   TEXT NOT NULL DEFAULT '',
	transcript_sha256 TEXT NOT NULL DEFAULT '',
	error             TEXT NOT NULL DEFAULT '',
	updated_at        TEXT NOT NULL,
	PRIMARY KEY (run_id, task_id, label),
	FOREIGN KEY (run_id) REFERENCES runs(run_id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_task_results_domain ON task_results(domain);
CREATE INDEX IF NOT EXISTS idx_task_results_patch_sha ON task_results(patch_sha256);

CREATE TABLE IF NOT EXISTS lessons (
	rowid_id             INTEGER PRIMARY KEY AUTOINCREMENT,
	lesson_id            TEXT NOT NULL UNIQUE,
	suite                TEXT NOT NULL DEFAULT '',
	library_root         TEXT NOT NULL DEFAULT '',
	mode                 TEXT NOT NULL DEFAULT '',
	domain               TEXT NOT NULL DEFAULT '',
	source_run           TEXT NOT NULL DEFAULT '',
	source_task          TEXT NOT NULL DEFAULT '',
	task_slug            TEXT NOT NULL DEFAULT '',
	adopted_label        TEXT NOT NULL DEFAULT '',
	component            TEXT NOT NULL DEFAULT '',
	verdict              TEXT NOT NULL DEFAULT '',
	confidence           TEXT NOT NULL DEFAULT '',
	confidence_level     TEXT NOT NULL DEFAULT 'unknown',
	cue                  TEXT NOT NULL DEFAULT '',
	lesson               TEXT NOT NULL DEFAULT '',
	evidence             TEXT NOT NULL DEFAULT '',
	edits_json           TEXT NOT NULL DEFAULT '[]',
	judge_score_json     TEXT NOT NULL DEFAULT '',
	modified_files_json  TEXT NOT NULL DEFAULT '[]',
	harness_dir          TEXT NOT NULL DEFAULT '',
	experience_path      TEXT NOT NULL DEFAULT '',
	why                  TEXT NOT NULL DEFAULT '',
	components_summary   TEXT NOT NULL DEFAULT '',
	promoted_proposal_id TEXT NOT NULL DEFAULT '',
	created_at           TEXT NOT NULL,
	updated_at           TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_lessons_domain_verdict ON lessons(domain, verdict);
CREATE INDEX IF NOT EXISTS idx_lessons_suite ON lessons(suite);

CREATE VIRTUAL TABLE IF NOT EXISTS lessons_fts USING fts5(
	domain,
	component,
	cue,
	lesson,
	evidence,
	content='lessons',
	content_rowid='rowid_id'
);

CREATE TRIGGER IF NOT EXISTS lessons_ai AFTER INSERT ON lessons BEGIN
	INSERT INTO lessons_fts(rowid, domain, component, cue, lesson, evidence)
	VALUES (new.rowid_id, new.domain, new.component, new.cue, new.lesson, new.evidence);
END;

CREATE TRIGGER IF NOT EXISTS lessons_ad AFTER DELETE ON lessons BEGIN
	INSERT INTO lessons_fts(lessons_fts, rowid, domain, component, cue, lesson, evidence)
	VALUES ('delete', old.rowid_id, old.domain, old.component, old.cue, old.lesson, old.evidence);
END;

CREATE TRIGGER IF NOT EXISTS lessons_au AFTER UPDATE ON lessons BEGIN
	INSERT INTO lessons_fts(lessons_fts, rowid, domain, component, cue, lesson, evidence)
	VALUES ('delete', old.rowid_id, old.domain, old.component, old.cue, old.lesson, old.evidence);
	INSERT INTO lessons_fts(rowid, domain, component, cue, lesson, evidence)
	VALUES (new.rowid_id, new.domain, new.component, new.cue, new.lesson, new.evidence);
END;

CREATE TABLE IF NOT EXISTS vm_dispatches (
	dispatch_id            TEXT PRIMARY KEY,
	repo                   TEXT NOT NULL,
	domain                 TEXT NOT NULL DEFAULT 'general',
	branch                 TEXT NOT NULL,
	base_sha               TEXT NOT NULL DEFAULT '',
	workspace_manifest_sha TEXT NOT NULL DEFAULT '',
	pr_title               TEXT NOT NULL DEFAULT '',
	use_spannercg          INTEGER NOT NULL DEFAULT 1,
	harness_fp             TEXT NOT NULL DEFAULT '',
	prompt_sha256          TEXT NOT NULL DEFAULT '',
	prompt_text            TEXT NOT NULL DEFAULT '',
	lessons_json           TEXT NOT NULL DEFAULT '[]',
	in_brief_path          TEXT NOT NULL DEFAULT '',
	status                 TEXT NOT NULL DEFAULT 'packed', -- 'packed'|'ingested'|'verified'|'integrated'|'superseded'|'failed'
	ingested_patch_path    TEXT NOT NULL DEFAULT '',
	ingested_patch_sha256  TEXT NOT NULL DEFAULT '',
	ingested_meta_json     TEXT NOT NULL DEFAULT '',
	vm_result_json         TEXT NOT NULL DEFAULT '',
	verify_score_json      TEXT NOT NULL DEFAULT '',
	run_id                 TEXT NOT NULL DEFAULT '',
	stale_base             INTEGER NOT NULL DEFAULT 0,
	error                  TEXT NOT NULL DEFAULT '',
	created_at             TEXT NOT NULL,
	updated_at             TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_vm_dispatches_repo_branch ON vm_dispatches(repo, branch);
CREATE INDEX IF NOT EXISTS idx_vm_dispatches_status ON vm_dispatches(status, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_vm_dispatches_patch_sha ON vm_dispatches(ingested_patch_sha256);

CREATE TABLE IF NOT EXISTS promotions (
	proposal_id        TEXT PRIMARY KEY,
	status             TEXT NOT NULL,
	mode               TEXT NOT NULL DEFAULT '',
	target_harness     TEXT NOT NULL DEFAULT '',
	promotions_root    TEXT NOT NULL DEFAULT '',
	staged_harness_dir TEXT NOT NULL DEFAULT '',
	backup_harness_dir TEXT NOT NULL DEFAULT '',
	diff_path          TEXT NOT NULL DEFAULT '',
	always_on_before   INTEGER NOT NULL DEFAULT 0,
	always_on_after    INTEGER NOT NULL DEFAULT 0,
	valid              INTEGER NOT NULL DEFAULT 0,
	proposal_json      TEXT NOT NULL DEFAULT '{}',
	created_at         TEXT NOT NULL,
	updated_at         TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS promotion_ledger (
	entry_id       TEXT PRIMARY KEY,
	timestamp      TEXT NOT NULL,
	action         TEXT NOT NULL,
	proposal_id    TEXT NOT NULL,
	target_harness TEXT NOT NULL DEFAULT '',
	mode           TEXT NOT NULL DEFAULT '',
	lesson_ids_json TEXT NOT NULL DEFAULT '[]',
	changed_files_json TEXT NOT NULL DEFAULT '[]',
	always_on_bytes INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_promotion_ledger_ts ON promotion_ledger(timestamp DESC);

CREATE TABLE IF NOT EXISTS web_jobs (
	job_id       TEXT PRIMARY KEY,
	kind         TEXT NOT NULL,
	args_json    TEXT NOT NULL DEFAULT '[]',
	status       TEXT NOT NULL,
	exit_code    INTEGER NOT NULL DEFAULT 0,
	started_at   TEXT NOT NULL,
	finished_at  TEXT NOT NULL DEFAULT '',
	duration_sec REAL NOT NULL DEFAULT 0,
	error        TEXT NOT NULL DEFAULT '',
	updated_at   TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_web_jobs_started ON web_jobs(started_at DESC);

CREATE TABLE IF NOT EXISTS web_job_logs (
	id       INTEGER PRIMARY KEY AUTOINCREMENT,
	job_id   TEXT NOT NULL,
	seq      INTEGER NOT NULL,
	line     TEXT NOT NULL,
	logged_at TEXT NOT NULL,
	FOREIGN KEY (job_id) REFERENCES web_jobs(job_id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_web_job_logs_job_seq ON web_job_logs(job_id, seq);

CREATE TABLE IF NOT EXISTS backfill_log (
	id             INTEGER PRIMARY KEY AUTOINCREMENT,
	source_path    TEXT NOT NULL,
	runs_upserted  INTEGER NOT NULL DEFAULT 0,
	tasks_upserted INTEGER NOT NULL DEFAULT 0,
	lessons_upserted INTEGER NOT NULL DEFAULT 0,
	promos_upserted INTEGER NOT NULL DEFAULT 0,
	jobs_upserted  INTEGER NOT NULL DEFAULT 0,
	vm_upserted    INTEGER NOT NULL DEFAULT 0,
	ran_at         TEXT NOT NULL
);
`

const schemaV2SQL = `
CREATE TABLE IF NOT EXISTS judge_findings (
	finding_id    TEXT PRIMARY KEY,
	run_id        TEXT NOT NULL,
	task_id       TEXT NOT NULL,
	label         TEXT NOT NULL DEFAULT '',
	layer         TEXT NOT NULL,             -- 'static' | 'llm_rubric' | 'fail_first'
	axis          TEXT NOT NULL DEFAULT '',  -- 'spec_completeness' | 'concurrency_shutdown' | 'security_input_bounds' | 'test_edge_coverage' | 'static'
	rule_id       TEXT NOT NULL DEFAULT '',  -- 'AP-01'..'AP-05' or 'JF-01'
	severity      TEXT NOT NULL,             -- 'blocking' | 'minor' | 'advisory'
	file_path     TEXT NOT NULL DEFAULT '',
	line_num      INTEGER NOT NULL DEFAULT 0,
	req_ref       TEXT NOT NULL DEFAULT '',
	title         TEXT NOT NULL DEFAULT '',
	detail        TEXT NOT NULL DEFAULT '',
	suggested_fix TEXT NOT NULL DEFAULT '',
	test_name     TEXT NOT NULL DEFAULT '',
	test_status   TEXT NOT NULL DEFAULT '',  -- 'failed_repro' | 'passed_no_repro' | 'compile_error' | 'timeout' | 'not_run'
	test_code     TEXT NOT NULL DEFAULT '',
	test_output   TEXT NOT NULL DEFAULT '',
	created_at    TEXT NOT NULL,
	FOREIGN KEY (run_id) REFERENCES runs(run_id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_judge_findings_run_task ON judge_findings(run_id, task_id);
CREATE INDEX IF NOT EXISTS idx_judge_findings_sev_layer ON judge_findings(severity, layer);
`

var schemaV2AlterColumns = []struct {
	table  string
	column string
	ddl    string
}{
	{"runs", "judge_model", `ALTER TABLE runs ADD COLUMN judge_model TEXT NOT NULL DEFAULT ''`},
	{"runs", "llm_judge_mode", `ALTER TABLE runs ADD COLUMN llm_judge_mode TEXT NOT NULL DEFAULT ''`},
	{"runs", "total_static_blocking", `ALTER TABLE runs ADD COLUMN total_static_blocking INTEGER NOT NULL DEFAULT 0`},
	{"runs", "total_llm_blocking", `ALTER TABLE runs ADD COLUMN total_llm_blocking INTEGER NOT NULL DEFAULT 0`},
	{"runs", "total_fail_first_repros", `ALTER TABLE runs ADD COLUMN total_fail_first_repros INTEGER NOT NULL DEFAULT 0`},
	{"task_results", "static_blocking", `ALTER TABLE task_results ADD COLUMN static_blocking INTEGER NOT NULL DEFAULT 0`},
	{"task_results", "static_advisory", `ALTER TABLE task_results ADD COLUMN static_advisory INTEGER NOT NULL DEFAULT 0`},
	{"task_results", "llm_judge_model", `ALTER TABLE task_results ADD COLUMN llm_judge_model TEXT NOT NULL DEFAULT ''`},
	{"task_results", "llm_judge_verdict", `ALTER TABLE task_results ADD COLUMN llm_judge_verdict TEXT NOT NULL DEFAULT ''`},
	{"task_results", "llm_blocking", `ALTER TABLE task_results ADD COLUMN llm_blocking INTEGER NOT NULL DEFAULT 0`},
	{"task_results", "llm_minor", `ALTER TABLE task_results ADD COLUMN llm_minor INTEGER NOT NULL DEFAULT 0`},
	{"task_results", "fail_first_repros", `ALTER TABLE task_results ADD COLUMN fail_first_repros INTEGER NOT NULL DEFAULT 0`},
	{"task_results", "judge_json", `ALTER TABLE task_results ADD COLUMN judge_json TEXT NOT NULL DEFAULT ''`},
}

const schemaV3SQL = `
CREATE TABLE IF NOT EXISTS component_usage (
	run_id         TEXT NOT NULL,
	task_id        TEXT NOT NULL,
	label          TEXT NOT NULL DEFAULT '',
	component_path TEXT NOT NULL,
	kind           TEXT NOT NULL,            -- 'skill' | 'script' | 'subagent' | 'hook'
	call_count     INTEGER NOT NULL DEFAULT 1,
	first_step     INTEGER NOT NULL DEFAULT 0,
	harness_fp     TEXT NOT NULL DEFAULT '',
	source         TEXT NOT NULL DEFAULT 'transcript',
	recorded_at    TEXT NOT NULL,
	PRIMARY KEY (run_id, task_id, label, component_path),
	FOREIGN KEY (run_id) REFERENCES runs(run_id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_component_usage_comp ON component_usage(component_path, recorded_at DESC);

CREATE TABLE IF NOT EXISTS lesson_usage (
	run_id         TEXT NOT NULL,
	task_id        TEXT NOT NULL,
	label          TEXT NOT NULL DEFAULT '',
	lesson_id      TEXT NOT NULL,
	proposal_id    TEXT NOT NULL DEFAULT '',
	component_path TEXT NOT NULL DEFAULT '',
	usage_kind     TEXT NOT NULL,            -- 'activated_component' | 'gemvm_brief'
	call_count     INTEGER NOT NULL DEFAULT 1,
	recorded_at    TEXT NOT NULL,
	PRIMARY KEY (run_id, task_id, label, lesson_id, usage_kind),
	FOREIGN KEY (run_id) REFERENCES runs(run_id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_lesson_usage_lesson ON lesson_usage(lesson_id, recorded_at DESC);
`

var schemaV3AlterColumns = []struct {
	table  string
	column string
	ddl    string
}{
	{"task_results", "harness_fp", `ALTER TABLE task_results ADD COLUMN harness_fp TEXT NOT NULL DEFAULT ''`},
	{"promotions", "after_harness_fp", `ALTER TABLE promotions ADD COLUMN after_harness_fp TEXT NOT NULL DEFAULT ''`},
}

// schemaV4SQL adds the agent-broker message log. Rows are keyed by envelope
// ID so re-ingesting a remote session journal is idempotent.
const schemaV4SQL = `
CREATE TABLE IF NOT EXISTS broker_messages (
	envelope_id    TEXT PRIMARY KEY,
	session_id     TEXT NOT NULL,
	seq            INTEGER NOT NULL,
	sent_at        TEXT NOT NULL,
	sender         TEXT NOT NULL,
	sender_role    TEXT NOT NULL,
	recipient      TEXT NOT NULL,
	recipient_role TEXT NOT NULL,
	kind           TEXT NOT NULL,
	ref            TEXT NOT NULL DEFAULT '',
	body           TEXT NOT NULL DEFAULT '',
	recorded_at    TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_broker_messages_session ON broker_messages(session_id, seq);
`

// schemaV5SQL adds multi-pass review cross-check tracking (`review_crosschecks`
// and `review_crosscheck_findings`) so interactive Pass 2/3 subagent audits,
// Fast-Flow Token Saver runs, and GemVM review sweeps are measured for token/time
// ROI and mapped to `h2go` verification blind spots (`h2go_gap`).
const schemaV5SQL = `
CREATE TABLE IF NOT EXISTS review_crosschecks (
	check_id            TEXT PRIMARY KEY,
	repo                TEXT NOT NULL,
	branch              TEXT NOT NULL,
	base_sha            TEXT NOT NULL DEFAULT '',
	landed_sha          TEXT NOT NULL DEFAULT '',
	pr_url              TEXT NOT NULL DEFAULT '',
	workflow            TEXT NOT NULL DEFAULT 'interactive_build',
	linked_run_id       TEXT NOT NULL DEFAULT '',
	ci_passed_before_p2 INTEGER NOT NULL DEFAULT 1,
	passes_run          INTEGER NOT NULL DEFAULT 2,
	early_terminated    INTEGER NOT NULL DEFAULT 1,
	pass2_blocking      INTEGER NOT NULL DEFAULT 0,
	pass2_minor         INTEGER NOT NULL DEFAULT 0,
	pass3_blocking      INTEGER NOT NULL DEFAULT 0,
	pass3_minor         INTEGER NOT NULL DEFAULT 0,
	false_positives     INTEGER NOT NULL DEFAULT 0,
	fixed_count         INTEGER NOT NULL DEFAULT 0,
	deferred_count      INTEGER NOT NULL DEFAULT 0,
	reviewer_models     TEXT NOT NULL DEFAULT '',
	subagent_ids_json   TEXT NOT NULL DEFAULT '[]',
	parent_conv_id      TEXT NOT NULL DEFAULT '',
	input_tokens        INTEGER NOT NULL DEFAULT 0,
	output_tokens       INTEGER NOT NULL DEFAULT 0,
	cache_read_tokens   INTEGER NOT NULL DEFAULT 0,
	tool_calls          INTEGER NOT NULL DEFAULT 0,
	duration_sec        REAL NOT NULL DEFAULT 0,
	est_cost_usd        REAL NOT NULL DEFAULT 0,
	outcome             TEXT NOT NULL DEFAULT 'clean_pass2',
	notes               TEXT NOT NULL DEFAULT '',
	created_at          TEXT NOT NULL,
	updated_at          TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_review_crosschecks_repo_created ON review_crosschecks(repo, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_review_crosschecks_repo_branch ON review_crosschecks(repo, branch);
CREATE INDEX IF NOT EXISTS idx_review_crosschecks_workflow ON review_crosschecks(workflow, created_at DESC);

CREATE TABLE IF NOT EXISTS review_crosscheck_findings (
	finding_id      TEXT PRIMARY KEY,
	check_id        TEXT NOT NULL,
	pass_num        INTEGER NOT NULL DEFAULT 2,
	severity        TEXT NOT NULL,
	disposition     TEXT NOT NULL DEFAULT 'fixed',
	axis            TEXT NOT NULL DEFAULT 'spec_completeness',
	file_path       TEXT NOT NULL DEFAULT '',
	line_num        INTEGER NOT NULL DEFAULT 0,
	title           TEXT NOT NULL DEFAULT '',
	detail          TEXT NOT NULL DEFAULT '',
	h2go_gap        TEXT NOT NULL DEFAULT 'unclassified',
	remediation_ref TEXT NOT NULL DEFAULT '',
	created_at      TEXT NOT NULL,
	FOREIGN KEY (check_id) REFERENCES review_crosschecks(check_id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_review_crosscheck_findings_check ON review_crosscheck_findings(check_id, pass_num);
CREATE INDEX IF NOT EXISTS idx_review_crosscheck_findings_gap ON review_crosscheck_findings(h2go_gap, severity);
`
