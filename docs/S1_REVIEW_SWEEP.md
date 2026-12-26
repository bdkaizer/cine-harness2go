# S1 Adversarial Review Sweep — `cine-harness2go`

**Baseline:** `main @ 9829794` (PR #13) · **Date:** 2026-12-26 · **Branch:** `docs/s1-review-backlog`  
**Prioritized Actionable Backlog:** [`docs/REVIEW_BACKLOG.md`](REVIEW_BACKLOG.md)

## Executive Summary

| Severity | Count | Slice 1 (CLI/Web/Store) | Slice 2 (Core/Judge/Promote) | Slice 3 (Substrate/Fence/Spec) |
|---|---:|---:|---:|---:|
| **P0** (Critical) | 0 | 0 | 0 | 0 |
| **P1** (High) | 9 | 2 | 3 | 4 |
| **P2** (Medium) | 19 | 9 | 3 | 7 |
| **P3** (Low) | 7 | 1 | 3 | 3 |
| **Total** | **35** | **12** | **9** | **14** |

No `P0` remote-code-execution or data-destruction bugs were found on default localhost configurations, but **9 `P1` issues** warrant immediate remediation: browser-reachable CSRF/Host/path-override/flag-injection exposure on the local web UI (`S1-1`, `S1-2`), retry-workspace taint writeback (`S1-3`), fail-open promotion gates and unverified staged-harness apply (`S1-4`, `S1-5`), fail-open `_fence` stdin/whitespace gaps (`S1-6`, `S1-7`), unsanitized parent env leak in `godev.VerifyPatch` (`S1-8`), and fail-open quota JSON parsing (`S1-9`).

---

## Slice 1 — CLI, Local Web UI, Config, SQLite Store & Migrations
**Scope:** `cmd/charness2go/`, `internal/web/`, `internal/config/`, `internal/core/store/`, `internal/core/migrate/`

### Findings

- **`S1-1` [P1] Missing Origin/CSRF/Host protection and `Content-Type` enforcement on mutating and CLI-executing HTTP endpoints**
  - **Location:** `internal/web/server.go:155-157,190-249`; `internal/web/handlers.go:78-99,486-524`
  - **Trigger / Repro:** `Server.ListenAndServe` mounts `s.mux` directly with no CSRF token, `Origin`/`Sec-Fetch-Site` check, `Host` allowlist, or `Content-Type: application/json` gate. Loopback binding does not stop a cross-origin HTML form/fetch (`Content-Type: text/plain`) or DNS-rebinding page from invoking `POST /api/jobs`, `POST /api/gemvm/ingest`, `POST /api/gemvm/dispatches/{id}/integrate`, `POST /api/promotions/{id}/apply`, or `PUT /api/config`.
  - **Impact:** Any untrusted webpage visited by the local operator can mutate `charness.json` (including executable paths such as `runtime.agy_bin`, `work.delivery.gem_pack_bin`, `work.delivery.gem_apply_bin`, and `runtime.spannercg.bin`), edit harness files, apply promotions, or launch CLI jobs.
  - **Minimal Fix:** Add middleware on mutating HTTP methods verifying loopback `Host` (unless `--allow-remote`), matching `Origin` (when present), `Sec-Fetch-Site != cross-site`, and `Content-Type: application/json` (or a per-process random CSRF token header).

- **`S1-2` [P1] Uncontained filesystem path overrides and CLI flag injection in web job/integrate handlers**
  - **Location:** `internal/web/handlers.go:513-682`; `internal/web/handlers_gemvm_db.go:245-295`
  - **Trigger / Repro:** `handleStartJob` forwards `req.WorkDir` (`handlers.go:581-583,602-604,629-631,653-655`) and `req.BaselineRun` (`handlers.go:635-637`) verbatim to `work`/`judge`/`pipeline`/`integrate` without `containPath(runsDir, ...)`. In `handleGemVMIntegrate` (`handlers_gemvm_db.go:287`), `id` is appended as a positional CLI arg without rejecting a leading `-` or inserting `--`, so `flag.FlagSet.Parse` interprets `-...` IDs as CLI flags (e.g., `--force`, `--gem-apply-bin=...`).
  - **Impact:** Callers can target arbitrary host directories outside `runs_dir` and inject unintended CLI flags into `gemvm integrate`.
  - **Minimal Fix:** Enforce `containPath(runsDir, ...)` on `req.WorkDir` and `req.BaselineRun`; validate dispatch `id` against `^[a-zA-Z0-9][a-zA-Z0-9._-]*$` and pass `"--"` before positional `id`.

- **`S1-10` [P2] Silently discarded JSON decode errors and `io.LimitReader` truncation on mutating DB/GemVM endpoints**
  - **Location:** `internal/web/handlers_gemvm_db.go:39-41,209-211,259-261`
  - **Trigger / Repro:** `handleDBMigrate`, `handleGemVMIngest`, and `handleGemVMIntegrate` ignore `json.NewDecoder(...).Decode(&req)` errors; malformed JSON, type mismatches (e.g., `{"dry_run": "true"}`), or >64 KiB payloads execute live mutations with zero-value booleans. No handler uses `http.MaxBytesReader`.
  - **Impact:** Malformed/oversized requests fail open with unintended default flags instead of returning HTTP 400/413.
  - **Minimal Fix:** Use `http.MaxBytesReader` and return HTTP 400/413 on non-EOF decode errors.

- **`S1-11` [P2] Scanner 1 MiB line limit causes pipe deadlock / goroutine leak in `JobManager.run`**
  - **Location:** `internal/web/jobs.go:165-180`
  - **Trigger / Repro:** Any single stdout/stderr line >1 MiB causes `bufio.Scanner` (`sc.Scan()`) to exit with unchecked `bufio.ErrTooLong` without closing `pr`; subsequent `jm.dispatch` writes to `pw` block indefinitely.
  - **Impact:** Job goroutine deadlocks and leaks until server shutdown.
  - **Minimal Fix:** Read with `bufio.NewReader(pr).ReadString('\n')` (truncating overlong lines) or `defer _ = pr.Close()` and record `sc.Err()`.

- **`S1-12` [P2] Abrupt HTTP shutdown and DB close race against running background jobs**
  - **Location:** `internal/web/server.go:155-175`; `internal/web/jobs.go:161,196-211`
  - **Trigger / Repro:** `http.Server` sets no `ReadHeaderTimeout`/`IdleTimeout`; on `<-ctx.Done()`, `ListenAndServe` calls `srv.Close()`, `s.jobs.CancelAll()`, and immediately `s.Close()` without waiting for running `JobManager.run` goroutines to exit.
  - **Impact:** Active jobs finish after `s.db.Close()`, causing final `jm.persist(lj)` to fail silently and leaving persisted job status stuck at `running`.
  - **Minimal Fix:** Set `ReadHeaderTimeout`, use `srv.Shutdown(shutdownCtx)`, and wait on a `JobManager` `sync.WaitGroup` (with bounded timeout) before `s.Close()`.

- **`S1-13` [P2] `JobManager.finish` / `appendLog` silently drop SSE terminal status event for slow clients**
  - **Location:** `internal/web/jobs.go:302,334-339,357-364`; `internal/web/handlers.go:716-726`
  - **Trigger / Repro:** When a subscriber's 128-slot buffered channel fills under a log burst, `finish()` drops the terminal `status` event via non-blocking `select` and closes `ch`.
  - **Impact:** Web UI clients disconnect without a terminal status update and appear stuck as running.
  - **Minimal Fix:** Emit a final `status` snapshot from `s.jobs.Get(id)` in `handleJobEvents` when `ch` closes (or deliver terminal status via a dedicated channel).

- **`S1-14` [P2] `store.RestoreFrom` deletes live `-wal`/`-shm` before atomic DB replacement and ignores malformed `.sha256` sidecars**
  - **Location:** `internal/core/store/backup.go:138-147,176-182`
  - **Trigger / Repro:** `os.Remove(absTarget+"-wal")` and `"-shm"` run before `fsx.AtomicWrite(absTarget, ...)`. Empty or unreadable (non-`os.ErrNotExist`) `.sha256` sidecars skip checksum verification.
  - **Impact:** A failed `AtomicWrite` leaves the live DB missing uncheckpointed WAL transactions; corrupt/empty sidecars pass silently.
  - **Minimal Fix:** Atomically replace `absTarget` before removing stale `-wal`/`-shm` (or roll back on failure) and fail closed on empty/unreadable `.sha256` files.

- **`S1-15` [P2] `store.writePreMigrationBackup` copies live `.db` without checkpointing WAL**
  - **Location:** `internal/core/store/store.go:147-175`
  - **Trigger / Repro:** Upgrading a WAL-mode v1/v2 database copies `s.path` with `os.ReadFile` without `PRAGMA wal_checkpoint(TRUNCATE)` or `VACUUM INTO`.
  - **Impact:** `.v1.bak`/`.v2.bak` pre-migration backups can miss uncheckpointed commits.
  - **Minimal Fix:** Checkpoint WAL (`PRAGMA wal_checkpoint(TRUNCATE)`) or use `VACUUM INTO` before copying.

- **`S1-16` [P2] `store.NextDispatchID` is non-atomic under concurrent writers and `UpsertDispatch` silently overwrites collisions**
  - **Location:** `internal/core/store/dispatches.go:41-61,87-133`
  - **Trigger / Repro:** Concurrent CLI `gemvm pack` and Web `POST /api/gemvm/pack` compute the same `vm-YYYYMMDD-NNN` ID outside a transaction; `ON CONFLICT(dispatch_id) DO UPDATE` overwrites the first record.
  - **Impact:** Silent loss/overwrite of a packed dispatch record under concurrent CLI + web usage.
  - **Minimal Fix:** Allocate and insert inside a single `BEGIN IMMEDIATE` transaction (or `INSERT` without `DO UPDATE` for new dispatches, retrying on `UNIQUE` violation).

- **`S1-17` [P2] Silent swallowing of SQLite open, migration version query, and automatic `BackupTo` errors**
  - **Location:** `internal/web/server.go:115-119`; `internal/web/handlers_gemvm_db.go:57-61,194-196`; `cmd/charness2go/cmd_gemvm.go:143-145,257-259,417-419,542-544`; `internal/core/store/store.go:134`
  - **Trigger / Repro:** `web.NewServer` discards `store.Open` errors; `handleDBMigrate` returns 200 OK even when `BackupTo` fails; `cmd_gemvm.go` discards auto-backup errors; `store.migrate` discards the `SELECT COALESCE(MAX(version), 0)` scan error.
  - **Impact:** Silent backup loss, opaque nil-DB errors in web UI, and unintended re-migration on transient read errors.
  - **Minimal Fix:** Check and propagate `schema_migrations` scan errors; log open/backup failures and surface `backup_error` in `handleDBMigrate`.

- **`S1-18` [P2] `pruneOldSnapshots` matches any `charness-*.db` file rather than timestamped snapshots**
  - **Location:** `internal/core/store/backup.go:97-122`
  - **Trigger / Repro:** Any manually retained `charness-manual.db` file in `db_backup_dir` is matched by `HasPrefix("charness-") && HasSuffix(".db")` and deleted once count > `keep`.
  - **Impact:** Unintended deletion of manually saved snapshots.
  - **Minimal Fix:** Restrict matching to `^charness-\d{8}-\d{6}Z\.db$`.

- **`S1-29` [P3] Concrete test coverage gaps on risky CLI/web/store paths**
  - **Location:** `internal/web/web_test.go`, `internal/core/store/store_test.go`, `cmd/charness2go/cmd_{gemvm,db,integrate,pipeline,web,config}.go`
  - **Trigger / Repro:** Current coverage is 31.0% (`cmd/charness2go`), 56.9% (`internal/web`), 57.6% (`internal/core/store`), with no unit tests for malformed web JSON, >1 MiB job lines, `RestoreFrom` sidecar failures, concurrent `NextDispatchID`, or `cmd_gemvm`/`cmd_db` subcommands.
  - **Impact:** Regressions in security and recovery paths are unguarded.
  - **Minimal Fix:** Add targeted unit tests covering each `S1-1`–`S1-18` scenario.

### Slice 1 Verified-Clean Invariants
- Loopback bind guard rejects non-loopback addresses without `--allow-remote` (`internal/web/server.go:57-73`).
- `containPath` properly blocks `..` traversal (`internal/web/server.go:271-288`) and guards `resolveRunDir`, `handleGetTaskPatch`, `handleGetEval`, and harness file endpoints (`internal/web/handlers.go:252-267,447-452,749-754,1140-1229`).
- `handlePutHarnessFile` enforces `tree.NormalizeRel` and `tree.IsAllowed` (`internal/web/handlers.go:1189-1194`).
- `store.Open` blocks live SQLite DBs on Drive/FUSE paths via `IsDrivePath`, sets `busy_timeout(5000)`, `foreign_keys(1)`, `WAL`, `NORMAL`, and `SetMaxOpenConns(1)` (`internal/core/store/store.go:61-95`).
- `store.RestoreFrom` verifies `IsDrivePath` and runs `PRAGMA integrity_check` on a temporary local SSD copy before touching target (`internal/core/store/backup.go:131-171`).
- `store.SearchLessons` parameterizes queries and sanitizes FTS5 tokens (`internal/core/store/lessons.go:138-244`).
- Multi-statement SQLite writes and migrations run inside transactions with `defer tx.Rollback()` (`store.go:177-243`, `jobs.go:45-87`, `findings.go:57-96`, `usage.go:53-150`).
- `config.ParseProjectConfig` uses `DisallowUnknownFields()` and rejects trailing JSON tokens (`internal/config/file.go:309-329`).
- `internal/web/ui/app.js` escapes HTML via `esc()` (`app.js:26-32`) with no inline `onclick=`/`onerror=`/`onload=` handlers.

---

## Slice 2 — Core Engine, Judging, Promotion, Evidence & Surface Validation
**Scope:** `internal/core/{recursion,schedule,selection,proposer,prompts,evidence,judge,eval,promote,ledger,library,report,runmark,spec,tree}/`

### Findings

- **`S1-3` [P1] Tainted harness tree written into retry workspace after grader-verdict rejection**
  - **Location:** `internal/core/recursion/recursion.go:655,662,722-724`
  - **Trigger / Repro:** Attempt 1 returns a `newTree` containing a grader-verdict marker. `acceptTree` rejects it at `L722`, but `L662` (and `L655` on off-surface rejection) unconditionally writes `newTree` into `filepath.Join(ct.Root, "harness")` before attempt 2 runs `proposer.Call` against `ct.Root` without re-running `evidence.AssertNoGraderVerdicts`.
  - **Impact:** Breaks answer-free taint isolation across retry attempts by persisting verdict-bearing files into the proposer's live retry workspace.
  - **Minimal Fix:** Run `tree.AssertTreeHasNoGraderVerdicts(newTree)` before writing back to `ct.Root/harness` at `L655` and `L662`; skip writeback on verdict failure.

- **`S1-4` [P1] Promotion policy gates silently bypassed for ungraded candidates, nil `CIOK`, empty `LLMJudgeVerdict`, and explicit `SelectedIDs`**
  - **Location:** `internal/core/promote/promote.go:359-414`
  - **Trigger / Repro:** `MinScoreFrac`, `RequireCIPass`, `RequireCleanStatic`, `FailFirstRepros`, `RequireLLMJudgePass`, and `MaxBlockingFindings` are nested inside `if c.JudgeScore != nil` (`L368-414`), so `JudgeScore == nil` skips all six gates. `CIOK == nil` (`L376`) and `LLMJudgeVerdict == ""` (`L397`) also pass. `SelectedIDs` (`L359-366`) appends and `continue`s, bypassing all gates.
  - **Impact:** Fails open during lesson promotion—ungraded, CI-unknown, LLM-judge-errored, or ID-selected candidates with blocking findings can pass `FilterCandidates`.
  - **Minimal Fix:** Reject `JudgeScore == nil`, `CIOK == nil`, or `LLMJudgeVerdict == ""` whenever the corresponding gate is enabled, and enforce quality gates even when `SelectedIDs` is set (unless an explicit override flag is passed).

- **`S1-5` [P1] `ApplyProposal` lacks status guard, staged-tree tamper check, and rollback on partial failure**
  - **Location:** `internal/core/promote/promote.go:542,805-865,881-908`
  - **Trigger / Repro:** `ApplyProposal` only rejects `prop.Status == "applied"` (`L805`), allowing `"rolled_back"`/`"rejected"` proposals to be re-applied; never verifies `runmark.Fingerprint(prop.StagedHarnessDir) == prop.AfterHarnessFP` (and `StageProposal` discards the fingerprint error at `L542`); mutates `TargetHarness` before `saveProposalFiles`/`appendLedger` without restoring `backupDir` on failure. `RollbackProposal` ignores `rejected` from `tree.ReadTree`.
  - **Impact:** Tampered or previously rejected staged harnesses can be applied, and partial I/O failures desynchronize target harness, proposal status, and ledger.
  - **Minimal Fix:** Require `prop.Status == "staged"`, propagate fingerprint error at `L542`, verify `AfterHarnessFP` before writing, restore `backupDir` if `saveProposalFiles` fails, and fail on non-empty `rejected` in `RollbackProposal`.

- **`S1-19` [P2] Grader-verdict content scanner skips `.go`, `.ts`, and other editable source extensions**
  - **Location:** `internal/core/tree/verdicts.go:24-33,53-55,87-89`
  - **Trigger / Repro:** Embed any `GraderVerdictMarkers` token inside a `.go` script or `.ts` plugin; `markerScanSuffixes` omits `.go` and `.ts`, so `AssertTreeHasNoGraderVerdicts` and `AssertDirHasNoGraderVerdicts` skip the file body.
  - **Impact:** Grader verdicts in `.go` or `.ts` harness scripts pass taint checks undetected.
  - **Minimal Fix:** Add `.go`, `.ts`, `.tsx`, `.jsx`, `.sql`, `.rb`, `.rs`, `.c`, `.h`, `.cpp` to `markerScanSuffixes` (or scan all non-binary UTF-8 files).

- **`S1-20` [P2] Unsanitized `taskID` / `Decisions` / `Label` path components allow directory traversal in `library` and `evidence`**
  - **Location:** `internal/core/library/library.go:44-46,102-104,234-243`; `internal/core/evidence/evidence.go:174,380,415,516`
  - **Trigger / Repro:** `library.Slug("..")` returns `".."`, so `EntryDir("..")` resolves to `<Dir>/` and `Forget([]string{".."})` calls `os.RemoveAll` on the domain library directory itself. `evidence.go` joins unsanitized `l`, `r.Label`, and `item.Label` into `filepath.Join`.
  - **Impact:** Malformed `taskID` can wipe the domain library directory; malformed labels can write outside intended subdirectories.
  - **Minimal Fix:** Reject empty, `.`, `..`, and separator characters in `library.Slug` and verify containment via `filepath.Rel`; validate single path segments in `evidence.go`.

- **`S1-21` [P2] `selection.json` written before `SelectedAt`, `ChosenTreeIsBase`, and `HarnessFP` are populated**
  - **Location:** `internal/core/schedule/schedule.go:931-955`
  - **Trigger / Repro:** `selection.ReflectAdoption` (`L931`) writes `selection.json` before `sel.SelectedAt` (`L938`), `sel.ChosenTreeIsBase` (`L948`), and `sel.HarnessFP` (`L952`) are set.
  - **Impact:** On-disk `selection.json` diverges from `summary.json`, omitting generation and fingerprint metadata.
  - **Minimal Fix:** Populate those fields before `ReflectAdoption` (or re-persist `selection.json` after `L954`).

- **`S1-30` [P3] `judge.Merge` preserves stale graded row when both `RunID` and `SelectedAt` are empty**
  - **Location:** `internal/core/judge/judge.go:279-286`
  - **Trigger / Repro:** When both `prev` and `r` have empty `RunID` and `SelectedAt`, `prev.RunID == r.RunID && prev.SelectedAt == r.SelectedAt` is `true`, keeping the stale grade.
  - **Impact:** Failed re-judge without identity metadata retains a stale score.
  - **Minimal Fix:** Require `prev.RunID != "" && prev.SelectedAt != ""`.

- **`S1-31` [P3] `judge.HasGrade` accepts negative `n_passed` and `intPtrFromAny` silently truncates floats**
  - **Location:** `internal/core/judge/judge.go:29-31,438-452`
  - **Trigger / Repro:** `HasGrade(-1, 5)` returns `true`; `intPtrFromAny(float64(1.9))` returns `1`.
  - **Impact:** Invalid negative counts or fractional JSON numbers pass as valid integer grades.
  - **Minimal Fix:** Require `*nPassed >= 0` in `HasGrade` and `math.Trunc(x) == x` in `intPtrFromAny`.

- **`S1-32` [P3] Non-deterministic label fallback lookup in `eval/utility.go`**
  - **Location:** `internal/core/eval/utility.go:265-278`
  - **Trigger / Repro:** Fallback iterates Go map `taskMap` and binds to the first matching `(runID, taskID)` regardless of `Label`.
  - **Impact:** Non-deterministic component utility attribution when multiple labels exist for a task.
  - **Minimal Fix:** Sort candidate keys deterministically or only fall back on a unique `(runID, taskID)` match.

### Slice 2 Verified-Clean Invariants
- `NormalizeRel` iterates to fixpoint and rejects leading `/`, `..`, and unnormalized `\` (`internal/core/tree/tree.go:34-51`).
- `AgySurface()` enforces `AlwaysOnMax: 22000` in UTF-8 bytes in both `tree.Validate` and `promote.ValidateStagedTree` (`tree.go:411-418,524-535`; `surface.go:94-96`; `promote.go:780-783`).
- `ValidateAgyHooksAST` rejects duplicate JSON keys and shell metacharacters (`internal/core/tree/hooks.go:28-41,112-242`).
- `evidence.Build` runs `AssertNoLeakPaths` and `AssertNoGraderVerdicts`, and `ValidateRunArtifactPath` blocks symlink escapes (`internal/core/evidence/evidence.go:230-235,621-674`).
- `judge` records errors/empty scores as ungraded (`nil`), never `0.0` (`internal/core/judge/judge.go:72-109,144-193`).
- `runmark` and `schedule.tryResume` require strict non-empty `inputs` and `harness_fingerprint` matches (`runmark.go:164-194`; `schedule.go:1001-1049`).
- `schedule.RunDomain` isolates libraries per mode and enforces causal prefix `lib.Retain(taskIDs[:i])` (`schedule.go:559-603`).
- `boundedMapE` + `ledger.AssertIdentity` enforce race-free deterministic drain and `R == 4k`, `P == 3k` (`recursion.go:825-884`; `ledger.go:276-319`).
- `selection` anonymization, strict `ParseChoice`, and pre-call taint checks (`selection.go:98-109,257-267`; `orchestrate.go:205-210,342-367`).
- `proposer` enforces `MaxSystemBytes = 24000` fail-closed and verifies isolated transcript tool fences (`proposer.go:189-207,466-470`).

---

## Slice 3 — Substrate, Tool Fence, Process/FS/Quota, Benchmarks & Formal Specs
**Scope:** `internal/substrate/`, `internal/fence/`, `internal/fsx/`, `internal/procx/`, `internal/quota/`, `internal/syncx/`, `internal/detrand/`, `internal/bench/`, `internal/conformance/`, `spec/`

### Findings

- **`S1-6` [P1] `RunFenceCLI` reads unbounded stdin under a 10s fail-open `PreToolUse` hook timeout**
  - **Location:** `internal/fence/fence.go:121,190`
  - **Trigger / Repro:** An oversized or stalled payload on `charness2go _fence <policyPath>` blocks or allocates without bound in `io.ReadAll(stdin)` until the 10s hook timeout kills `_fence`.
  - **Impact:** Because `agy` `PreToolUse` hooks fail open on crash/timeout (`spec/agy-cli.lock.md:200`), stalling or OOMing `_fence` lets a denied tool execute before post-hoc audit catches it.
  - **Minimal Fix:** Cap reads with `io.LimitReader(stdin, maxFencePayloadBytes+1)` (e.g., 1 MiB) and return `{"decision":"deny","reason":"hook payload too large"}` if exceeded.

- **`S1-7` [P1] `EvaluateToolCall` omits `strings.TrimSpace` on tool name, diverging from `IsToolDenied`**
  - **Location:** `internal/fence/fence.go:41,151-153`
  - **Trigger / Repro:** `{"toolCall":{"name":" search_web","args":{}}}` bypasses `EvaluateToolCall` (which checks raw `name`) while `IsToolDenied` trims whitespace.
  - **Impact:** Whitespace-padded denied tool names can bypass pre-tool denial if `agy` trims tool names downstream.
  - **Minimal Fix:** Apply `name = strings.TrimSpace(name)` at `fence.go:151`.

- **`S1-8` [P1] `verifyEnv` leaks unsanitized parent env and appends duplicate `GOPROXY=off`**
  - **Location:** `internal/bench/godev/adapter.go:844-897`
  - **Trigger / Repro:** `verifyEnv` copies `os.Environ()` without calling `config.ScrubEnv` and blindly appends `"GOPROXY=off"` (`L895`) without removing any pre-existing `GOPROXY=` entry.
  - **Impact:** Untrusted candidate tests/scripts receive host secrets, and duplicate `GOPROXY=` keys leave proxy blocking dependent on env-lookup order.
  - **Minimal Fix:** Base `verifyEnv` on `config.ScrubEnv(...)` and strip existing `GOPROXY=` entries before appending `"GOPROXY=off"`.

- **`S1-9` [P1] `ParseUsageJSON` silently ignores invalid `reset_time`, empty schema, and `NaN` fractions**
  - **Location:** `internal/quota/quota.go:65-99,218-226`
  - **Trigger / Repro:** Unparseable `reset_time` drops the parse error (`L87-89`, leaving zero `time.Time`), empty/changed JSON `{}` yields zero buckets with `nil` error, and `NaN` `RemainingFraction` evaluates `< minWeekly`/`< min5h` as `false`.
  - **Impact:** Fails open, silently disabling 5-hour pause and weekly clean-stop quota guardrails.
  - **Minimal Fix:** Return an error on non-empty unparseable `reset_time`, `NaN`/out-of-range `[0,1]` fractions, or zero parsed buckets.

- **`S1-22` [P2] `ClampSpannerCGExploreRequest` integer overflow bypasses `maxFiles` upper bound**
  - **Location:** `internal/substrate/agy/mcp.go:402-405`
  - **Trigger / Repro:** `arguments.maxFiles` set to `1e20` (or `>= 2^63` / `NaN`) wraps `int(cur)` to `math.MinInt64 <= maxFiles` on 64-bit platforms.
  - **Impact:** Bypasses the `maxFiles` clamp protecting `agy`'s 10 KB inline tool cap.
  - **Minimal Fix:** Compare in `float64`: `!hasCur || math.IsNaN(cur) || cur <= 0 || cur > float64(maxFiles)`.

- **`S1-23` [P2] `TrimSpannerCGResponse` checks per-item length and slices raw UTF-8 bytes**
  - **Location:** `internal/substrate/agy/mcp.go:448-456,486-489`
  - **Trigger / Repro:** Multiple `content` text items each `<= maxChars` can collectively exceed `maxChars`; single-line multi-byte UTF-8 text sliced at `cleaned[:min(budget, len(cleaned))]` can split a UTF-8 rune.
  - **Impact:** Exceeds `agy`'s 10 KB inline tool cap or emits invalid UTF-8.
  - **Minimal Fix:** Track total remaining budget across all text items and align cuts on `utf8.RuneStart`.

- **`S1-24` [P2] `RunSpannerCGMCPProxy` ignores `bufio.Scanner` errors**
  - **Location:** `internal/substrate/agy/mcp.go:540-545,550-555`
  - **Trigger / Repro:** A line >16 MiB or I/O error causes `outSc.Scan()`/`sc.Scan()` to exit without checking `.Err()`.
  - **Impact:** Proxy silently drops MCP traffic and can exit `0`.
  - **Minimal Fix:** Log `outSc.Err()` and `sc.Err()` to `stderr` and return non-zero on error.

- **`S1-25` [P2] `VerifyPatch` skips `--exclude=*_test.go` when only `AbsTestFiles` is set**
  - **Location:** `internal/bench/godev/adapter.go:483-489,524-533`
  - **Trigger / Repro:** Tasks with `AbsTestFiles` (and empty `AbsTestPatch`) skip `--exclude=*_test.go` (`L484`), allowing candidate patches to alter tests; `AbsTestFiles` also flattens destinations to repo root via `filepath.Base(tf)` (`L529`).
  - **Impact:** Candidate patches can manipulate test assertions on `AbsTestFiles`-only tasks.
  - **Minimal Fix:** Guard `--exclude=*_test.go` on `task.AbsTestPatch != "" || len(task.AbsTestFiles) > 0`.

- **`S1-26` [P2] `VerifyTranscriptFence` skips malformed `GENERIC` JSONL lines, shifting positional mapping**
  - **Location:** `internal/fence/fence.go:228-231,249-262`
  - **Trigger / Repro:** A corrupted `GENERIC` JSONL line mid-turn is skipped via `continue`, desynchronizing `callIdx` against the turn's `tool_calls`.
  - **Impact:** Positional audit desync on corrupted mid-turn transcript lines.
  - **Minimal Fix:** Fail closed with an audit error when a `{`-prefixed JSONL line fails to unmarshal.

- **`S1-27` [P2] `PackBundle` uses non-unique temp filename and `VerifyStandaloneBundle` reads entire bundle into RAM**
  - **Location:** `internal/substrate/agy/gitbundle.go:102-106,143`
  - **Trigger / Repro:** Concurrent `PackBundle` calls collide on `absOut + ".tmp"`; `VerifyStandaloneBundle` calls `os.ReadFile` on the full bundle just to inspect the ASCII header.
  - **Impact:** Temp-file race on concurrent packing; unnecessary RAM spike on large bundles.
  - **Minimal Fix:** Use `os.CreateTemp` in `PackBundle` and stream only header lines via `bufio.NewReader` in `VerifyStandaloneBundle`.

- **`S1-28` [P2] `ExtractBundleFromWorkspaceTar` lacks `tar.TypeReg` check and `io.LimitReader`**
  - **Location:** `internal/bench/godev/cinetools.go:180-193`
  - **Trigger / Repro:** Crafted/malformed tarball containing a symlink/dir named `manifest.json`/`<repo>.bundle` or an oversized entry hits unbounded `io.ReadAll(tr)`, and `L183` ignores read error.
  - **Impact:** Unbounded RAM allocation and non-regular tar entry matching.
  - **Minimal Fix:** Require `hdr.Typeflag == tar.TypeReg`, cap `manifest.json` with `io.LimitReader`, check errors, and stream bundle writes to disk.

- **`S1-33` [P3] `procx.Run` unconditionally sends `SIGKILL` to `-pgid` in `defer` after clean exit**
  - **Location:** `internal/procx/procx.go:177-186`
  - **Trigger / Repro:** After a normal exit (`waitErr == nil`), OS PID reuse before `defer` runs `syscall.Kill(-pgid, SIGKILL)` could signal an unrelated process group.
  - **Impact:** Low-probability kill on rapid PID reuse.
  - **Minimal Fix:** Gate `defer` `SIGKILL` on `waitErr != nil || runCtx.Err() != nil` (or document as intentional descendant reaping).

- **`S1-34` [P3] `resetPatchTargetsToHEAD` breaks on quoted/spaced filenames and ignores `cat-file` exec error**
  - **Location:** `internal/bench/godev/adapter.go:915,931`
  - **Trigger / Repro:** A hidden `test_patch` with spaces in a filename is mis-split by `strings.Fields`; `L931` ignores `procx.Run` exec error from `git cat-file -e`.
  - **Impact:** Spaced filenames fail to reset cleanly to `HEAD`.
  - **Minimal Fix:** Use `git apply --numstat -z` (or quoted header parsing) and check `checkErr` at `L931`.

- **`S1-35` [P3] `spec/TRACEABILITY.md` test target name drift**
  - **Location:** `spec/TRACEABILITY.md:11,64-66`; `internal/conformance/quint_trace_test.go:255-265`
  - **Trigger / Repro:** `TRACEABILITY.md` cites `TestQuintITFConformance`, `TestAgyMaterialiseByteCapAndLayout`, `TestAgyToolFenceAndPostHocAudit`, and `TestQuotaPollerPauseAndCleanStop`, whereas actual tests are `TestQuintITFTracesConformance`, `TestMaterialiseLayoutAnd24KBHardCeiling`, `TestGlobalToolFenceHookAndRolloutAudit`, and `TestQuotaMonitorPauseAndWeeklyCleanStop`.
  - **Impact:** Stale traceability pointers.
  - **Minimal Fix:** Update the four test names in `spec/TRACEABILITY.md`.

### Slice 3 Verified-Clean Invariants
- `EvaluateToolCall` fails closed (`deny`) on malformed/nil JSON or non-object `toolCall`, and rewrites `BypassSandbox: true` to `false` (`internal/fence/fence.go:139-165`).
- `VerifyTranscriptFence` catches denied tool calls missing a `GENERIC` hook-denial step at both turn boundaries and EOF (`internal/fence/fence.go:235-239,266-270`).
- `shellQuote` safely escapes single quotes in generated `hooks.json` (`internal/fence/fence.go:274-276`).
- `procx.Run` isolates subprocesses with `Setpgid: true`, `Pdeathsig: SIGKILL`, `SIGTERM` → grace → `SIGKILL` escalation, and mutex-guarded `killTimer` (`internal/procx/procx.go:144-183`).
- `internal/conformance/quint_trace_test.go` verifies `runmark.IsComplete`, `evidence.AssertNoGraderVerdicts`, `judge.Selections`/`Merge`, and `library` causal/domain isolation against Quint states (`quint_trace_test.go:843-957,1044-1107`).
- `spec/dafny/Surface.dfy`, `spec/lean/Harness2/Budget.lean`, and `spec/quint/{stage,schedule,runmark}.qnt` match the documented invariants in `spec/TRACEABILITY.md`.

---

## Audit Coverage Notes

- `cmd/charness2go/main.go`, `cmd_{config,eval,promote}.go`, `pipeline_stats.go`, and `internal/web/ui/{app.js,index.html}` were audited via targeted scans rather than full line-by-line inspection.
- `internal/core/prompts/templates/*.md` (18 prompt templates) were not individually line-audited.
- `internal/fsx/fsx.go:204-230` (`AtomicWrite`) uses `O_CREATE|O_WRONLY|O_EXCL` sibling temp files with cleanup on error, without `f.Sync()` / parent-dir `Sync()` (acceptable for local scratch/config, noted for durability awareness).
