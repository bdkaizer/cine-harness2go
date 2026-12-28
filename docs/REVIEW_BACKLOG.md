# cine-harness2go Review Backlog

Prioritized open findings from adversarial code reviews. Full evidence, repro steps, and verified-clean invariants live in [`docs/S1_REVIEW_SWEEP.md`](S1_REVIEW_SWEEP.md); session history lives in [`docs/REVIEW_LEDGER.md`](REVIEW_LEDGER.md).

**Baseline:** `main @ 0a24fcd` (S2 Hardening Pass, 2026-12-28)  
**Totals:** 0 P0 · 0 P1 · 0 P2 · 0 P3 (**0 open** — all 35 S1 findings resolved on `fix/s1-review-backlog-hardening`)

---

## P1 — High (Fix First)

| ID | Slice | Location | Summary | Minimal Fix | Status |
|---|---|---|---|---|---|
| `S1-1` | 1 | `internal/web/server.go:155-157,190-249`; `handlers.go:78-99,486-524` | Missing Origin/CSRF/Host and `Content-Type` protection on mutating & CLI-executing HTTP endpoints | Add mutating-method middleware enforcing loopback `Host`, `Origin`, `Sec-Fetch-Site != cross-site`, and `Content-Type: application/json` (or per-process CSRF token) | 🔧 fixed (`fix/s1-review-backlog-hardening`) |
| `S1-2` | 1 | `internal/web/handlers.go:513-682`; `handlers_gemvm_db.go:245-295` | Uncontained `work_dir`/`baseline_run` path overrides in `POST /api/jobs` and leading-`-` CLI flag injection in `handleGemVMIntegrate` | Enforce `containPath(runsDir, ...)` on `work_dir`/`baseline_run`; allowlist dispatch `id` (`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`) and pass `--` before positional `id` | 🔧 fixed (`fix/s1-review-backlog-hardening`) |
| `S1-3` | 2 | `internal/core/recursion/recursion.go:655,662,722-724` | Tainted harness tree written into retry workspace (`ct.Root/harness`) after grader-verdict rejection | Run `tree.AssertTreeHasNoGraderVerdicts(newTree)` before writeback at `L655` and `L662`; skip writeback on verdict failure | 🔧 fixed (`fix/s1-review-backlog-hardening`) |
| `S1-4` | 2 | `internal/core/promote/promote.go:359-414` | Promotion gates fail open for `JudgeScore == nil`, `CIOK == nil`, empty `LLMJudgeVerdict`, and `SelectedIDs` | Reject missing judge/CI/LLM fields when corresponding gates are enabled; enforce quality gates for `SelectedIDs` unless explicit override | 🔧 fixed (`fix/s1-review-backlog-hardening`) |
| `S1-5` | 2 | `internal/core/promote/promote.go:542,805-865,881-908` | `ApplyProposal` lacks `status == "staged"` guard, `AfterHarnessFP` tamper check, and rollback on partial failure | Require `prop.Status == "staged"`, propagate fingerprint error at `L542`, verify `AfterHarnessFP`, restore backup on save failure, check `rejected` in rollback | 🔧 fixed (`fix/s1-review-backlog-hardening`) |
| `S1-6` | 3 | `internal/fence/fence.go:121,190` | `RunFenceCLI` reads unbounded stdin under a 10s fail-open `PreToolUse` hook timeout | Cap stdin with `io.LimitReader(stdin, 1<<20+1)` and return explicit `deny` decision if exceeded | 🔧 fixed (`fix/s1-review-backlog-hardening`) |
| `S1-7` | 3 | `internal/fence/fence.go:41,151-153` | `EvaluateToolCall` omits `strings.TrimSpace` on tool name, diverging from `IsToolDenied` | Trim `name = strings.TrimSpace(name)` at `fence.go:151` before deny checks | 🔧 fixed (`fix/s1-review-backlog-hardening`) |
| `S1-8` | 3 | `internal/bench/godev/adapter.go:844-897` | `verifyEnv` leaks unsanitized parent env and appends duplicate `GOPROXY=off` | Start from `config.ScrubEnv(...)` and strip existing `GOPROXY=` before appending `"GOPROXY=off"` | 🔧 fixed (`fix/s1-review-backlog-hardening`) |
| `S1-9` | 3 | `internal/quota/quota.go:65-99,218-226` | `ParseUsageJSON` fails open on invalid `reset_time`, empty schema, and `NaN` fractions | Return error on non-empty unparseable `reset_time`, `NaN`/out-of-`[0,1]` fractions, or zero buckets | 🔧 fixed (`fix/s1-review-backlog-hardening`) |

---

## P2 — Medium (Hardening, Concurrency & Data Integrity)

| ID | Slice | Location | Summary | Minimal Fix | Status |
|---|---|---|---|---|---|
| `S1-10` | 1 | `internal/web/handlers_gemvm_db.go:39-41,209-211,259-261` | Silently discarded JSON decode errors & `io.LimitReader` truncation on mutating DB/GemVM endpoints | Use `http.MaxBytesReader` and return HTTP 400/413 on non-EOF decode errors | 🔧 fixed (`fix/s1-review-backlog-hardening`) |
| `S1-11` | 1 | `internal/web/jobs.go:165-180` | Scanner 1 MiB line limit causes pipe deadlock / goroutine leak in `JobManager.run` | Use `bufio.NewReader(pr).ReadString('\n')` with line cap or `defer _ = pr.Close()` and record `sc.Err()` | 🔧 fixed (`fix/s1-review-backlog-hardening`) |
| `S1-12` | 1 | `internal/web/server.go:155-175`; `jobs.go:161,196-211` | Abrupt `srv.Close()` and DB close race against active background jobs; missing HTTP timeouts | Set `ReadHeaderTimeout`, use `srv.Shutdown`, and wait on `JobManager` `WaitGroup` before `s.Close()` | 🔧 fixed (`fix/s1-review-backlog-hardening`) |
| `S1-13` | 1 | `internal/web/jobs.go:302,334-339,357-364`; `handlers.go:716-726` | Slow SSE clients can miss terminal `status` event on buffer overflow | Emit final `s.jobs.Get(id)` status on channel close in `handleJobEvents` | 🔧 fixed (`fix/s1-review-backlog-hardening`) |
| `S1-14` | 1 | `internal/core/store/backup.go:138-147,176-182` | `RestoreFrom` deletes live `-wal`/`-shm` before `AtomicWrite` and ignores malformed `.sha256` sidecars | Atomically swap DB before removing `-wal`/`-shm`; fail closed on empty/unreadable `.sha256` | 🔧 fixed (`fix/s1-review-backlog-hardening`) |
| `S1-15` | 1 | `internal/core/store/store.go:147-175` | `writePreMigrationBackup` copies live `.db` without checkpointing WAL | Run `PRAGMA wal_checkpoint(TRUNCATE)` or `VACUUM INTO` before copying | 🔧 fixed (`fix/s1-review-backlog-hardening`) |
| `S1-16` | 1 | `internal/core/store/dispatches.go:41-61,87-133` | `NextDispatchID` non-atomic under concurrent writers; `UpsertDispatch` overwrites collisions | Allocate and insert inside `BEGIN IMMEDIATE` transaction (or `INSERT` without `DO UPDATE` on create) | 🔧 fixed (`fix/s1-review-backlog-hardening`) |
| `S1-17` | 1 | `internal/web/server.go:115-119`; `handlers_gemvm_db.go:57-61,194-196`; `cmd_gemvm.go:143-544`; `store.go:134` | Silent swallowing of SQLite open, migration version query, and automatic `BackupTo` errors | Check/propagate `schema_migrations` error; log open/backup failures and surface `backup_error` | 🔧 fixed (`fix/s1-review-backlog-hardening`) |
| `S1-18` | 1 | `internal/core/store/backup.go:97-122` | `pruneOldSnapshots` matches any `charness-*.db` file rather than timestamped backups | Match strictly `^charness-\d{8}-\d{6}Z\.db$` | 🔧 fixed (`fix/s1-review-backlog-hardening`) |
| `S1-19` | 2 | `internal/core/tree/verdicts.go:24-33,53-55,87-89` | Grader-verdict content scanner skips `.go`, `.ts`, and other editable source extensions | Add `.go`, `.ts`, `.tsx`, `.jsx`, `.sql`, `.rb`, `.rs`, `.c`, `.h`, `.cpp` to `markerScanSuffixes` | 🔧 fixed (`fix/s1-review-backlog-hardening`) |
| `S1-20` | 2 | `internal/core/library/library.go:44-46,234-243`; `evidence.go:174,380,415,516` | Unsanitized `taskID`/`Decisions`/`Label` path components allow directory traversal (`library.Forget([".."])`) | Reject `.`/`..`/separators in `library.Slug` + verify containment; validate single segments in `evidence.go` | 🔧 fixed (`fix/s1-review-backlog-hardening`) |
| `S1-21` | 2 | `internal/core/schedule/schedule.go:931-955` | `selection.json` written before `SelectedAt`, `ChosenTreeIsBase`, and `HarnessFP` are populated | Populate fields before `ReflectAdoption` (or rewrite `selection.json` after `L954`) | 🔧 fixed (`fix/s1-review-backlog-hardening`) |
| `S1-22` | 3 | `internal/substrate/agy/mcp.go:402-405` | `ClampSpannerCGExploreRequest` int64 overflow bypasses `maxFiles` upper bound | Compare in `float64` (`!hasCur || math.IsNaN(cur) || cur <= 0 || cur > float64(maxFiles)`) | 🔧 fixed (`fix/s1-review-backlog-hardening`) |
| `S1-23` | 3 | `internal/substrate/agy/mcp.go:448-456,486-489` | `TrimSpannerCGResponse` checks per-item length and slices raw UTF-8 bytes | Track total remaining budget across items and align cuts on `utf8.RuneStart` | 🔧 fixed (`fix/s1-review-backlog-hardening`) |
| `S1-24` | 3 | `internal/substrate/agy/mcp.go:540-545,550-555` | `RunSpannerCGMCPProxy` ignores `bufio.Scanner` errors | Log `outSc.Err()` / `sc.Err()` and return non-zero on error | 🔧 fixed (`fix/s1-review-backlog-hardening`) |
| `S1-25` | 3 | `internal/bench/godev/adapter.go:483-489,524-533` | `VerifyPatch` skips `--exclude=*_test.go` when only `AbsTestFiles` is set | Guard `--exclude=*_test.go` on `task.AbsTestPatch != "" || len(task.AbsTestFiles) > 0` | 🔧 fixed (`fix/s1-review-backlog-hardening`) |
| `S1-26` | 3 | `internal/fence/fence.go:228-231,249-262` | `VerifyTranscriptFence` skips malformed `GENERIC` JSONL lines, desyncing positional `callIdx` | Fail closed with audit error on unparseable `{`-prefixed JSONL lines | 🔧 fixed (`fix/s1-review-backlog-hardening`) |
| `S1-27` | 3 | `internal/substrate/agy/gitbundle.go:102-106,143` | `PackBundle` uses non-unique `.tmp` path; `VerifyStandaloneBundle` reads whole bundle into RAM | Use `os.CreateTemp` in `PackBundle`; stream header only via `bufio.NewReader` | 🔧 fixed (`fix/s1-review-backlog-hardening`) |
| `S1-28` | 3 | `internal/bench/godev/cinetools.go:180-193` | `ExtractBundleFromWorkspaceTar` lacks `tar.TypeReg` check and `io.LimitReader` | Require `hdr.Typeflag == tar.TypeReg`, cap `manifest.json`, check errors, stream bundle to disk | 🔧 fixed (`fix/s1-review-backlog-hardening`) |

---

## P3 — Low (Polish, Determinism & Coverage)

| ID | Slice | Location | Summary | Minimal Fix | Status |
|---|---|---|---|---|---|
| `S1-29` | 1 | `internal/web/`, `internal/core/store/`, `cmd/charness2go/` | Low coverage / missing edge-case tests (`cmd/charness2go` 31.0%, `web` 56.9%, `store` 57.6%) | Add unit tests for `S1-1`–`S1-18` and `cmd_gemvm`/`cmd_db` subcommands | 🔧 fixed (`fix/s1-review-backlog-hardening`) |
| `S1-30` | 2 | `internal/core/judge/judge.go:279-286` | `judge.Merge` preserves stale graded row when both `RunID` and `SelectedAt` are empty | Require `prev.RunID != "" && prev.SelectedAt != ""` | 🔧 fixed (`fix/s1-review-backlog-hardening`) |
| `S1-31` | 2 | `internal/core/judge/judge.go:29-31,438-452` | `HasGrade` accepts negative `n_passed`; `intPtrFromAny` silently truncates floats | Require `*nPassed >= 0` and `math.Trunc(x) == x` | 🔧 fixed (`fix/s1-review-backlog-hardening`) |
| `S1-32` | 2 | `internal/core/eval/utility.go:265-278` | Non-deterministic Go map iteration in `taskMap` label fallback lookup | Sort candidate keys or fall back only on unique `(runID, taskID)` match | 🔧 fixed (`fix/s1-review-backlog-hardening`) |
| `S1-33` | 3 | `internal/procx/procx.go:177-186` | `procx.Run` unconditionally sends `SIGKILL` to `-pgid` in `defer` after clean exit | Gate `defer` `SIGKILL` on `waitErr != nil || runCtx.Err() != nil` | 🔧 fixed (`fix/s1-review-backlog-hardening`) |
| `S1-34` | 3 | `internal/bench/godev/adapter.go:915,931` | `resetPatchTargetsToHEAD` breaks on spaced filenames and ignores `cat-file` exec error | Parse with `git apply --numstat -z` and check `checkErr` at `L931` | 🔧 fixed (`fix/s1-review-backlog-hardening`) |
| `S1-35` | 3 | `spec/TRACEABILITY.md:11,64-66` | Four Go test names in `spec/TRACEABILITY.md` drifted from actual test function names | Update test names to `TestQuintITFTracesConformance`, `TestMaterialiseLayoutAnd24KBHardCeiling`, `TestGlobalToolFenceHookAndRolloutAudit`, `TestQuotaMonitorPauseAndWeeklyCleanStop` | 🔧 fixed (`fix/s1-review-backlog-hardening`) |

---

## Suggested Fix Batches (PR Roadmap)

1. **Batch 1 — Security & Isolation (`S1-1`, `S1-2`, `S1-6`, `S1-7`, `S1-8`, `S1-9`, `S1-10`):** Web CSRF/Origin/Host + path/flag containment + `MaxBytesReader`, `_fence` stdin cap + trim, `verifyEnv` scrub + `GOPROXY=off` dedupe, fail-closed `quota.ParseUsageJSON`.
2. **Batch 2 — Core Taint & Promotion Integrity (`S1-3`, `S1-4`, `S1-5`, `S1-19`, `S1-20`, `S1-21`):** Retry taint guard, fail-closed `promote` gates + `ApplyProposal` tamper/status/rollback checks, `.go`/`.ts` verdict scanning, `library`/`evidence` path containment, `selection.json` field ordering.
3. **Batch 3 — Concurrency, Store & MCP Proxy (`S1-11`..`S1-18`, `S1-22`..`S1-28`):** `JobManager` >1 MiB line & graceful shutdown & SSE terminal status, SQLite WAL backup/restore & atomic `NextDispatchID` & snapshot pruning, SpannerCG MCP overflow/UTF-8/scanner fixes, `VerifyPatch`/`PackBundle`/`ExtractBundleFromWorkspaceTar` hardening.
4. **Batch 4 — Polish & Coverage (`S1-29`..`S1-35`):** `judge`/`eval`/`procx`/`godev` edge fixes, `spec/TRACEABILITY.md` test names, and targeted regression tests.
