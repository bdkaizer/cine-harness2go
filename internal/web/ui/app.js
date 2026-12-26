(() => {
  const state = {
    config: null,
    suites: [],
    runs: [],
    evals: [],
    lastEvalMarkdown: "",
    libraries: null,
    promotions: [],
    selectedPromo: null,
    harnesses: [],
    currentHarness: null,
    currentHarnessFile: null,
    targetHarnessData: null,
    pruneRemoveLines: {}, // file -> Set<number>
    pruneDeleteFiles: new Set(),
    currentJobID: null,
    eventSource: null,
    lastPackedBrief: null,
    vmDispatches: [],
  };
  const ALWAYS_ON_FILES = new Set(["system.md", "guardrails.md", "memory.md", "tool_guidance.md"]);

  const $ = (id) => document.getElementById(id);

  function esc(str) {
    return String(str ?? "")
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;");
  }

  function fmtDur(sec) {
    if (!sec || sec <= 0) return "—";
    const s = Math.round(sec);
    const h = Math.floor(s / 3600);
    const m = Math.floor((s % 3600) / 60);
    const r = s % 60;
    if (h > 0) return `${h}h ${m}m ${r}s`;
    if (m > 0) return `${m}m ${r}s`;
    return `${r}s`;
  }

  function toast(msg) {
    const el = $("toast");
    el.textContent = msg;
    el.classList.remove("hidden");
    clearTimeout(toast._t);
    toast._t = setTimeout(() => el.classList.add("hidden"), 3500);
  }

  async function api(url, opts = {}) {
    const res = await fetch(url, {
      headers: { "Content-Type": "application/json", ...(opts.headers || {}) },
      ...opts,
    });
    const text = await res.text();
    let data = {};
    try { data = text ? JSON.parse(text) : {}; } catch { data = { error: text }; }
    if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
    return data;
  }

  function renderDiffHTML(diffText) {
    if (!diffText) return `<span class="muted">(no diff)</span>`;
    return diffText.split("\n").map((ln) => {
      if (ln.startsWith("+++") || ln.startsWith("---") || ln.startsWith("@@")) {
        return `<span class="diff-hdr">${esc(ln)}</span>`;
      }
      if (ln.startsWith("+")) return `<span class="diff-add">${esc(ln)}</span>`;
      if (ln.startsWith("-")) return `<span class="diff-del">${esc(ln)}</span>`;
      return esc(ln) + "\n";
    }).join("");
  }

  function statusPill(status) {
    const cls = status === "ok" || status === "applied" || status === "verified" || status === "integrated" ? "pill-ok"
      : status === "running" || status === "staged" || status === "packed" || status === "ingested" ? "pill-info"
      : status === "rolled_back" || status === "superseded" ? "pill-warn"
      : "pill-err";
    return `<span class="pill ${cls}">${esc(status)}</span>`;
  }

  // Navigation
  const viewMeta = {
    pipeline: ["Pipeline & Jobs", "Launch charness2go workflows and stream live milestone logs"],
    config: ["Config & Suites", "Edit charness.json profiles and inspect bundled Go suites"],
    eval: ["Runs & Eval Compare", "Compare sweeps and work batches across score, CI, coverage, LOC, and timing"],
    promote: ["Lessons & Promote", "Review EXPERIENCE.md lessons, stage diffs, validate Always-On budget, apply or rollback"],
    harnesses: ["Harnesses", "Inspect, edit, and validate base harnesses (skills, subagents, Go scripts, hooks)"],
    gemvm: ["Gemini VM & SQLite DB", "Pack VM briefs for `connect`, ingest/verify `out/` patches, query FTS5 lessons, and manage Drive backups"],
  };

  function switchView(view) {
    document.querySelectorAll(".nav-item").forEach((b) => b.classList.toggle("active", b.dataset.view === view));
    document.querySelectorAll(".view").forEach((s) => s.classList.toggle("active", s.id === `view-${view}`));
    $("view-title").textContent = viewMeta[view][0];
    $("view-subtitle").textContent = viewMeta[view][1];
  }

  $("nav").addEventListener("click", (e) => {
    const btn = e.target.closest(".nav-item");
    if (btn) switchView(btn.dataset.view);
  });

  // 1. Overview & Jobs
  async function loadOverview() {
    const ov = await api("/api/overview");
    $("model-badge").textContent = `solver: ${ov.models?.solver || "default"}`;
    $("active-jobs-badge").textContent = `${ov.active_jobs} active`;
    $("active-jobs-badge").className = `pill ${ov.active_jobs > 0 ? "pill-info" : ""}`;
    $("sidebar-meta").textContent = ov.config_path || "";

    const kpis = [
      ["Suites", ov.suite_count],
      ["Runs & Work", ov.run_count],
      ["VM Dispatches", ov.vm_dispatch_count ?? 0],
      ["Saved Evals", ov.eval_count],
      ["Libraries", ov.library_count],
      ["Promotions", ov.proposal_count],
      ["Active Jobs", ov.active_jobs],
    ];
    $("overview-kpis").innerHTML = kpis.map(([k, v]) => `
      <div class="kpi-card">
        <div class="kpi-label">${esc(k)}</div>
        <div class="kpi-val">${esc(v)}</div>
      </div>`).join("");
  }

  async function loadJobs() {
    const data = await api("/api/jobs");
    const jobs = data.jobs || [];
    const el = $("jobs-list");
    if (!jobs.length) {
      el.innerHTML = `<div class="muted small">No jobs launched yet.</div>`;
      return;
    }
    el.innerHTML = jobs.map((j) => `
      <div class="list-item ${state.currentJobID === j.id ? "selected" : ""}" data-job="${esc(j.id)}">
        <div style="display:flex;justify-content:space-between;align-items:center">
          <strong class="mono">${esc(j.kind)} · ${esc(j.id)}</strong>
          ${statusPill(j.status)}
        </div>
        <div class="mono muted small" style="margin-top:4px">${esc((j.args || []).join(" "))}</div>
        <div class="muted small" style="margin-top:2px">${esc(j.started_at)} · ${fmtDur(j.duration_sec)}</div>
      </div>`).join("");

    el.querySelectorAll(".list-item").forEach((item) => {
      item.addEventListener("click", () => attachJobStream(item.dataset.job));
    });
  }

  function attachJobStream(jobID) {
    if (state.eventSource) {
      state.eventSource.close();
      state.eventSource = null;
    }
    state.currentJobID = jobID;
    $("job-log-title").textContent = `Job Console — ${jobID}`;
    $("job-log-output").textContent = "";
    $("job-log-status").textContent = "connecting…";
    $("btn-cancel-job").classList.remove("hidden");

    const es = new EventSource(`/api/jobs/${encodeURIComponent(jobID)}/events`);
    state.eventSource = es;
    es.onmessage = (ev) => {
      const msg = JSON.parse(ev.data);
      if (msg.type === "log") {
        $("job-log-output").textContent += msg.line + "\n";
        $("job-log-output").scrollTop = $("job-log-output").scrollHeight;
      } else if (msg.type === "status") {
        $("job-log-status").textContent = msg.status;
        $("job-log-status").className = `pill ${msg.status === "ok" ? "pill-ok" : msg.status === "running" ? "pill-info" : "pill-err"}`;
        if (msg.status !== "running") {
          $("btn-cancel-job").classList.add("hidden");
          es.close();
          refreshAll();
        }
      }
    };
    es.onerror = () => {
      es.close();
    };
    loadJobs();
  }

  // Pipeline Stages Popup Picker
  function getSelectedStages() {
    return [...document.querySelectorAll("#stages-checklist input[type='checkbox']:checked")].map((c) => c.value);
  }

  function updateStagesSummary() {
    const stages = getSelectedStages();
    $("stages-picker-summary").textContent = stages.length ? stages.join(" → ") : "(none selected)";
    $("stages-count-label").textContent = `${stages.length} stage${stages.length === 1 ? "" : "s"} selected`;
  }

  $("stages-picker-btn").addEventListener("click", (e) => {
    e.stopPropagation();
    $("stages-popup").classList.toggle("hidden");
  });

  $("btn-stages-done").addEventListener("click", (e) => {
    e.stopPropagation();
    $("stages-popup").classList.add("hidden");
  });

  $("stages-popup").addEventListener("click", (e) => e.stopPropagation());
  document.addEventListener("click", () => $("stages-popup").classList.add("hidden"));

  $("stages-checklist").addEventListener("change", updateStagesSummary);
  document.querySelectorAll("[data-stage-preset]").forEach((btn) => {
    btn.addEventListener("click", () => {
      const want = new Set(btn.dataset.stagePreset.split(","));
      document.querySelectorAll("#stages-checklist input[type='checkbox']").forEach((cb) => {
        cb.checked = want.has(cb.value);
      });
      updateStagesSummary();
    });
  });

  function syncStagesVisibility() {
    const isPipe = $("job-kind").value === "pipeline";
    $("wrap-job-stages").style.opacity = isPipe ? "1" : "0.55";
  }
  $("job-kind").addEventListener("change", syncStagesVisibility);
  updateStagesSummary();
  syncStagesVisibility();

  $("btn-launch-job").addEventListener("click", async () => {
    try {
      const kind = $("job-kind").value;
      const stages = getSelectedStages();
      if (kind === "pipeline" && !stages.length) {
        toast("Select at least one pipeline stage.");
        return;
      }
      const job = await api("/api/jobs", {
        method: "POST",
        body: JSON.stringify({
          kind,
          suite: $("job-suite").value,
          stages,
          only_tasks: $("job-only-tasks").value.trim(),
          tag: $("job-tag").value.trim(),
          work_dir: $("job-workdir").value.trim(),
          integrate_branch: $("job-int-branch").value.trim(),
          workers: Number($("job-workers").value) || 0,
          offline: $("job-offline").checked,
          dry_run: $("job-dryrun").checked,
          bases: $("job-bases").checked,
          auto_apply: $("job-autoapply").checked,
          llm_judge: $("job-llm-judge").checked,
          fail_first_judge: $("job-fail-first").checked,
        }),
      });
      toast(`Started ${job.kind} (${job.id})`);
      attachJobStream(job.id);
    } catch (err) {
      toast("Launch failed: " + err.message);
    }
  });

  $("btn-quick-check").addEventListener("click", async () => {
    try {
      const job = await api("/api/jobs", {
        method: "POST",
        body: JSON.stringify({ kind: "check", suite: $("job-suite").value, offline: true }),
      });
      toast(`Started offline check (${job.id})`);
      attachJobStream(job.id);
    } catch (err) {
      toast("Check failed: " + err.message);
    }
  });

  $("btn-cancel-job").addEventListener("click", async () => {
    if (!state.currentJobID) return;
    await api(`/api/jobs/${encodeURIComponent(state.currentJobID)}/cancel`, { method: "POST" });
    toast(`Cancelled ${state.currentJobID}`);
  });

  $("btn-reload-jobs").addEventListener("click", loadJobs);

  // 2. Config & Suites
  async function loadConfigAndSuites() {
    const [cfgResp, suiteResp] = await Promise.all([api("/api/config"), api("/api/suites")]);
    state.config = cfgResp.config;
    state.suites = suiteResp.suites || [];
    $("cfg-path-label").textContent = cfgResp.path || "charness.json";
    populateConfigForm(state.config);
    $("cfg-json-editor").value = JSON.stringify(state.config, null, 2);

    const sel = $("job-suite");
    const prev = sel.value;
    sel.innerHTML = state.suites.map((s) => `<option value="${esc(s.name)}">${esc(s.name)} (${s.task_count} tasks)</option>`).join("");
    if (prev && state.suites.some((s) => s.name === prev)) sel.value = prev;

    const sc = $("suites-container");
    if (!state.suites.length) {
      sc.innerHTML = `<div class="muted small">No suites defined in charness.json.</div>`;
    } else {
      sc.innerHTML = state.suites.map((s) => `
        <div class="lesson-card">
          <div style="display:flex;justify-content:space-between;align-items:center">
            <div>
              <strong>${esc(s.name)}</strong>
              <span class="pill" style="margin-left:6px">${s.task_count} tasks</span>
              ${s.issue_count ? `<span class="pill">${s.issue_count} issues</span>` : ""}
              ${s.suite.tag ? `<span class="pill pill-info">tag: ${esc(s.suite.tag)}</span>` : ""}
            </div>
            <div class="btn-row" style="margin:0">
              <button class="btn btn-sm btn-secondary" data-inspect-suite="${esc(s.name)}">Inspect Tasks</button>
              <button class="btn btn-sm btn-ghost" data-check-suite="${esc(s.name)}">Check Offline</button>
            </div>
          </div>
          <div class="muted small" style="margin-top:4px">${esc(s.suite.description || "")}</div>
          <div class="mono muted small" style="margin-top:4px">manifest: ${esc(s.suite.manifest || "—")} · repo: ${esc(s.suite.repo || "—")}</div>
        </div>`).join("");

      sc.querySelectorAll("[data-inspect-suite]").forEach((b) => {
        b.addEventListener("click", async () => {
          const det = await api(`/api/suites/${encodeURIComponent(b.dataset.inspectSuite)}`);
          const text = (det.tasks || []).map((t) =>
            `=== ${t.id} (domain=${t.domain}, timeout=${t.timeout_sec}s) ===\n${t.prompt}\n`
          ).join("\n");
          openModal(`Suite Tasks — ${det.name}`, text || JSON.stringify(det, null, 2), false);
        });
      });
      sc.querySelectorAll("[data-check-suite]").forEach((b) => {
        b.addEventListener("click", async () => {
          const job = await api("/api/jobs", {
            method: "POST",
            body: JSON.stringify({ kind: "check", suite: b.dataset.checkSuite, offline: true }),
          });
          switchView("pipeline");
          attachJobStream(job.id);
        });
      });
    }
  }

  function populateConfigForm(c) {
    $("cfg-runs-dir").value = c.runtime?.runs_dir || "";
    $("cfg-base-harness").value = c.runtime?.base_harness || "";
    $("cfg-max-conc").value = c.runtime?.max_concurrency || 2;
    $("cfg-model-solver").value = c.runtime?.models?.solver || "";
    $("cfg-model-proposer").value = c.runtime?.models?.proposer || "";
    $("cfg-model-selector").value = c.runtime?.models?.selector || "";
    $("cfg-model-judge").value = c.runtime?.models?.judge || "";
    $("cfg-goproxy-off").checked = !!c.runtime?.go_proxy_off;
    $("cfg-agy-sandbox").checked = !!c.runtime?.agy_sandbox;

    $("cfg-verify-timeout").value = c.verify?.timeout_sec || 300;
    $("cfg-verify-race").checked = !!c.verify?.race;
    $("cfg-verify-vet").checked = !!c.verify?.vet;
    $("cfg-verify-lint").checked = !!c.verify?.lint;
    $("cfg-verify-ci").checked = !!c.verify?.ci_script;
    $("cfg-verify-cov").checked = !!c.verify?.collect_coverage;
    $("cfg-verify-static").checked = c.verify?.static_audit !== false;
    $("cfg-verify-static-mode").value = c.verify?.static_audit_mode || "advisory";
    $("cfg-verify-llm").checked = !!c.verify?.llm_judge;
    $("cfg-verify-ff").checked = !!c.verify?.fail_first_judge;
    $("cfg-verify-llm-gate").value = c.verify?.llm_judge_gate || "fail_first_blocking";
    $("cfg-work-maxfix").value = c.work?.max_fix_passes || 0;

    $("cfg-eval-mincov").value = c.eval?.min_coverage_pct ?? 85;
    $("cfg-eval-maxreg").value = c.eval?.max_score_regression_pct ?? 0.5;

    $("cfg-work-mode").value = c.work?.mode || "fast";
    $("cfg-work-workers").value = c.work?.workers || 2;
    $("cfg-work-reqver").checked = !!c.work?.require_verified;
    $("cfg-deliv-out").value = c.work?.delivery?.export_gem_out || "";
    $("cfg-deliv-apply").checked = !!c.work?.delivery?.gem_apply;
    $("cfg-deliv-nopush").checked = !!c.work?.delivery?.no_push;
    $("cfg-deliv-merge").checked = !!c.work?.delivery?.merge;
    $("cfg-deliv-pack").checked = !!c.work?.delivery?.pack;

    $("cfg-promo-target").value = c.promote?.target_harness || "";
    $("cfg-promo-mode").value = c.promote?.mode || "direct";
    $("cfg-promo-curator").value = c.promote?.curator_model || "";
    $("cfg-promo-minscore").value = c.promote?.min_score_frac ?? 0.95;
    $("cfg-promo-minconf").value = c.promote?.min_confidence || "medium";
    $("cfg-promo-budget").value = c.promote?.always_on_budget_bytes || 22000;
    $("cfg-promo-reqci").checked = !!c.promote?.require_ci_pass;
  }

  function readConfigFromCurrentTab() {
    if (!$("cfg-json-pane").classList.contains("hidden")) {
      return JSON.parse($("cfg-json-editor").value);
    }
    const c = structuredClone(state.config || { schema_version: 1 });
    c.runtime = c.runtime || {};
    c.runtime.models = c.runtime.models || {};
    c.runtime.runs_dir = $("cfg-runs-dir").value.trim();
    c.runtime.base_harness = $("cfg-base-harness").value.trim();
    c.runtime.max_concurrency = Number($("cfg-max-conc").value) || 2;
    c.runtime.models.solver = $("cfg-model-solver").value.trim();
    c.runtime.models.proposer = $("cfg-model-proposer").value.trim();
    c.runtime.models.selector = $("cfg-model-selector").value.trim();
    c.runtime.models.judge = $("cfg-model-judge").value.trim();
    c.runtime.go_proxy_off = $("cfg-goproxy-off").checked;
    c.runtime.agy_sandbox = $("cfg-agy-sandbox").checked;

    c.verify = c.verify || {};
    c.verify.timeout_sec = Number($("cfg-verify-timeout").value) || 300;
    c.verify.race = $("cfg-verify-race").checked;
    c.verify.vet = $("cfg-verify-vet").checked;
    c.verify.lint = $("cfg-verify-lint").checked;
    c.verify.ci_script = $("cfg-verify-ci").checked;
    c.verify.collect_coverage = $("cfg-verify-cov").checked;
    c.verify.static_audit = $("cfg-verify-static").checked;
    c.verify.static_audit_mode = $("cfg-verify-static-mode").value;
    c.verify.llm_judge = $("cfg-verify-llm").checked;
    c.verify.fail_first_judge = $("cfg-verify-ff").checked;
    c.verify.llm_judge_gate = $("cfg-verify-llm-gate").value;

    c.eval = c.eval || {};
    c.eval.min_coverage_pct = Number($("cfg-eval-mincov").value) || 0;
    c.eval.max_score_regression_pct = Number($("cfg-eval-maxreg").value) || 0;

    c.work = c.work || {};
    c.work.delivery = c.work.delivery || {};
    c.work.mode = $("cfg-work-mode").value;
    c.work.workers = Number($("cfg-work-workers").value) || 1;
    c.work.max_fix_passes = Number($("cfg-work-maxfix").value) || 0;
    c.work.require_verified = $("cfg-work-reqver").checked;
    c.work.delivery.export_gem_out = $("cfg-deliv-out").value.trim();
    c.work.delivery.gem_apply = $("cfg-deliv-apply").checked;
    c.work.delivery.no_push = $("cfg-deliv-nopush").checked;
    c.work.delivery.merge = $("cfg-deliv-merge").checked;
    c.work.delivery.pack = $("cfg-deliv-pack").checked;

    c.promote = c.promote || {};
    c.promote.target_harness = $("cfg-promo-target").value.trim();
    c.promote.mode = $("cfg-promo-mode").value;
    c.promote.curator_model = $("cfg-promo-curator").value.trim();
    c.promote.min_score_frac = Number($("cfg-promo-minscore").value) || 0;
    c.promote.min_confidence = $("cfg-promo-minconf").value;
    c.promote.always_on_budget_bytes = Number($("cfg-promo-budget").value) || 22000;
    c.promote.require_ci_pass = $("cfg-promo-reqci").checked;
    return c;
  }

  $("btn-cfg-tab-form").addEventListener("click", () => {
    try {
      const parsed = JSON.parse($("cfg-json-editor").value);
      state.config = parsed;
      populateConfigForm(parsed);
    } catch { /* keep form */ }
    $("cfg-form-pane").classList.remove("hidden");
    $("cfg-json-pane").classList.add("hidden");
    $("btn-cfg-tab-form").className = "btn btn-sm btn-secondary";
    $("btn-cfg-tab-json").className = "btn btn-sm btn-ghost";
  });

  $("btn-cfg-tab-json").addEventListener("click", () => {
    const c = readConfigFromCurrentTab();
    $("cfg-json-editor").value = JSON.stringify(c, null, 2);
    $("cfg-form-pane").classList.add("hidden");
    $("cfg-json-pane").classList.remove("hidden");
    $("btn-cfg-tab-json").className = "btn btn-sm btn-secondary";
    $("btn-cfg-tab-form").className = "btn btn-sm btn-ghost";
  });

  $("btn-cfg-validate").addEventListener("click", async () => {
    const banner = $("cfg-validation-banner");
    try {
      const cfg = readConfigFromCurrentTab();
      const res = await api("/api/config/validate", { method: "POST", body: JSON.stringify(cfg) });
      banner.classList.remove("hidden");
      if (res.valid) {
        banner.className = "banner banner-ok";
        banner.textContent = `Valid configuration (${res.suites} suite(s)).`;
      } else {
        banner.className = "banner banner-err";
        banner.textContent = res.error;
      }
    } catch (err) {
      banner.className = "banner banner-err";
      banner.classList.remove("hidden");
      banner.textContent = err.message;
    }
  });

  $("btn-cfg-save").addEventListener("click", async () => {
    try {
      const cfg = readConfigFromCurrentTab();
      const res = await api("/api/config", { method: "PUT", body: JSON.stringify(cfg) });
      state.config = res.config;
      $("cfg-json-editor").value = JSON.stringify(res.config, null, 2);
      toast(`Saved ${res.path}`);
      await loadOverview();
      await loadConfigAndSuites();
    } catch (err) {
      toast("Save failed: " + err.message);
    }
  });

  // 3. Runs & Eval Compare
  async function loadRunsAndEvals() {
    const [rData, eData] = await Promise.all([api("/api/runs"), api("/api/evals")]);
    state.runs = rData.runs || [];
    state.evals = eData.evals || [];

    const tb = $("runs-tbody");
    tb.innerHTML = state.runs.map((r, idx) => `
      <tr>
        <td><input type="checkbox" class="run-chk" data-idx="${idx}" /></td>
        <td class="mono"><strong>${esc(r.id)}</strong></td>
        <td><span class="pill ${r.kind === "run" ? "pill-info" : ""}">${esc(r.kind)}</span></td>
        <td>${esc(r.mode || "—")}</td>
        <td class="mono small">${esc(r.solver_model || "—")}</td>
        <td>${r.graded}/${r.tasks}</td>
        <td><strong>${r.mean_score_pct ? r.mean_score_pct.toFixed(2) + "%" : "—"}</strong></td>
        <td class="mono">${fmtDur(r.duration_sec)}</td>
        <td>
          <button class="btn btn-ghost btn-sm" data-inspect-run="${idx}">Inspect</button>
          <button class="btn btn-ghost btn-sm" data-diagnose-run="${idx}">Diagnose</button>
          ${r.kind === "work" ? `<button class="btn btn-ghost btn-sm" data-judge-work="${esc(r.path)}">Re-Judge</button>` : ""}
        </td>
      </tr>`).join("");

    tb.querySelectorAll("[data-inspect-run]").forEach((b) => {
      b.addEventListener("click", async () => {
        const r = state.runs[Number(b.dataset.inspectRun)];
        const snap = await api(`/api/runs/${encodeURIComponent(r.kind)}/${encodeURIComponent(r.id)}`);
        renderComparison({
          id: snap.id,
          runs: [snap],
          task_order: snap.task_order,
          rows: (snap.task_order || []).map((tid) => ({
            task_id: tid,
            domain: snap.tasks[tid]?.domain || "",
            cells: { [snap.label]: snap.tasks[tid] },
            best_label: snap.label,
          })),
          regressions: [],
        }, "");
      });
    });
    tb.querySelectorAll("[data-diagnose-run]").forEach((b) => {
      b.addEventListener("click", async () => {
        const r = state.runs[Number(b.dataset.diagnoseRun)];
        const d = await api(`/api/runs/${encodeURIComponent(r.kind)}/${encodeURIComponent(r.id)}/diagnose`);
        const list = d.diagnostics || [];
        if (!list.length) {
          toast(`No failures or prompt gaps in ${r.id}`);
          return;
        }
        const text = list.map((x) =>
          `[${x.category.toUpperCase()}] ${x.task_id} (${x.score_summary})\n  Detail: ${x.detail}\n  Action: ${x.suggested_action}\n`
        ).join("\n");
        const failedIDs = list.filter((x) => x.rerun_recommended).map((x) => x.task_id).join(",");
        if (failedIDs) {
          $("job-only-tasks").value = failedIDs;
          if (d.suite) $("job-suite").value = d.suite;
        }
        openModal(`Diagnostics — ${r.id} (pre-filled Only Tasks: ${failedIDs || "none"})`, text, false);
      });
    });
    tb.querySelectorAll("[data-judge-work]").forEach((b) => {
      b.addEventListener("click", async () => {
        const job = await api("/api/jobs", {
          method: "POST",
          body: JSON.stringify({ kind: "judge", work_dir: b.dataset.judgeWork }),
        });
        switchView("pipeline");
        attachJobStream(job.id);
      });
    });

    const el = $("saved-evals-list");
    if (!state.evals.length) {
      el.innerHTML = `<div class="muted small">No saved eval reports yet. Select 2+ runs above and click Compare Selected.</div>`;
    } else {
      el.innerHTML = state.evals.map((ev) => `
        <div class="list-item" data-eval-id="${esc(ev.id)}" style="margin-bottom:8px">
          <div style="display:flex;justify-content:space-between;align-items:center">
            <strong class="mono">${esc(ev.id)}</strong>
            <div>
              <span class="pill">${ev.tasks} tasks</span>
              ${ev.regressions > 0 ? `<span class="pill pill-warn">${ev.regressions} finding(s)</span>` : `<span class="pill pill-ok">0 regressions</span>`}
            </div>
          </div>
          <div class="muted small" style="margin-top:4px">Runs: ${esc((ev.run_labels || []).join(" vs "))} · ${esc(ev.created_at)}</div>
        </div>`).join("");
      el.querySelectorAll("[data-eval-id]").forEach((item) => {
        item.addEventListener("click", async () => {
          const data = await api(`/api/evals/${encodeURIComponent(item.dataset.evalId)}`);
          renderComparison(data.report, data.markdown);
        });
      });
    }
  }

  $("btn-compare-runs").addEventListener("click", async () => {
    const selected = [...document.querySelectorAll(".run-chk:checked")].map((c) => state.runs[Number(c.dataset.idx)]);
    if (selected.length < 2) {
      toast("Select at least 2 runs to compare.");
      return;
    }
    try {
      const data = await api("/api/evals/compare", {
        method: "POST",
        body: JSON.stringify({
          runs: selected.map((r) => ({ kind: r.kind, id: r.id, label: r.id })),
          save: $("eval-save-toggle").checked,
        }),
      });
      renderComparison(data.report, data.markdown);
      toast(`Compared ${selected.length} runs (${data.report.id})`);
      if ($("eval-save-toggle").checked) await loadRunsAndEvals();
    } catch (err) {
      toast("Compare failed: " + err.message);
    }
  });

  function renderComparison(rep, md) {
    state.lastEvalMarkdown = md || "";
    $("eval-result-card").classList.remove("hidden");
    $("eval-result-title").textContent = `Eval Matrix — ${rep.id}`;

    const regEl = $("eval-regressions");
    if (rep.regressions && rep.regressions.length) {
      regEl.innerHTML = `<div class="banner banner-warn">${rep.regressions.map((r) =>
        `<div><strong>[${esc(r.kind)}]</strong> <span class="mono">${esc(r.task_id)}</span> (${esc(r.run_label)}): ${esc(r.detail)}</div>`
      ).join("")}</div>`;
    } else {
      regEl.innerHTML = "";
    }

    const runs = rep.runs || [];
    let html = `<table class="data-table"><thead><tr><th>Task</th><th>Domain</th>`;
    for (const r of runs) {
      html += `<th>${esc(r.label)}<div class="muted small">${esc(r.kind)} · ${fmtDur(r.duration_sec)}</div></th>`;
    }
    html += `<th>Best</th></tr></thead><tbody>`;

    for (const row of rep.rows || []) {
      html += `<tr><td class="mono"><strong>${esc(row.task_id)}</strong></td><td>${esc(row.domain || "—")}</td>`;
      for (const r of runs) {
        const c = row.cells?.[r.label];
        if (!c) {
          html += `<td class="muted">—</td>`;
          continue;
        }
        const score = c.graded && c.score_pct != null ? `<strong>${c.score_pct.toFixed(1)}%</strong> (${c.n_passed}/${c.n_criteria})` : (c.error ? "ERR" : "ungraded");
        const ci = c.ci_ok === true ? `<span class="pill pill-ok">CI ok</span>` : c.ci_ok === false ? `<span class="pill pill-err">CI fail</span>` : "";
        const cov = c.coverage_pct != null ? `<span class="pill">cov ${c.coverage_pct.toFixed(1)}%</span>` : "";
        const l2 = c.static_blocking > 0 ? `<span class="pill pill-err">L2:${c.static_blocking}!</span>` : (c.static_advisory > 0 ? `<span class="pill pill-warn">L2:${c.static_advisory}</span>` : "");
        const l3 = c.fail_first_repros > 0 ? `<span class="pill pill-err">FF:${c.fail_first_repros}!</span>`
          : (c.llm_judge_verdict ? `<span class="pill ${c.llm_judge_verdict === "pass" ? "pill-ok" : "pill-warn"}">L3:${esc(c.llm_judge_verdict)}</span>` : "");
        const hasFindings = (c.findings && c.findings.length > 0) || c.static_blocking > 0 || c.static_advisory > 0 || c.llm_blocking > 0 || c.llm_minor > 0 || c.fail_first_repros > 0;
        const loc = c.prod_loc ? `<span class="muted small">${c.prod_loc} LOC</span>` : "";
        const dur = c.duration_sec ? `<span class="muted small">${fmtDur(c.duration_sec)}</span>` : "";
        html += `<td>
          <div>${score} ${ci} ${cov} ${l2} ${l3}</div>
          <div style="margin-top:4px;display:flex;gap:8px;align-items:center">
            ${loc} ${dur}
            ${c.patch_path ? `<button class="btn btn-ghost btn-sm" data-patch-kind="${esc(r.kind)}" data-patch-run="${esc(r.id)}" data-patch-task="${esc(row.task_id)}">Patch</button>` : ""}
            ${hasFindings ? `<button class="btn btn-ghost btn-sm" data-findings-kind="${esc(r.kind)}" data-findings-run="${esc(r.id)}" data-findings-task="${esc(row.task_id)}">Findings</button>` : ""}
          </div>
        </td>`;
      }
      html += `<td class="mono">${row.best_label ? `<span class="pill pill-ok">${esc(row.best_label)}</span>` : "—"}</td></tr>`;
    }
    html += `</tbody></table>`;
    $("eval-matrix-wrap").innerHTML = html;

    $("eval-matrix-wrap").querySelectorAll("[data-patch-task]").forEach((b) => {
      b.addEventListener("click", async () => {
        try {
          const p = await api(`/api/runs/${encodeURIComponent(b.dataset.patchKind)}/${encodeURIComponent(b.dataset.patchRun)}/patch/${encodeURIComponent(b.dataset.patchTask)}`);
          openModal(`Patch — ${b.dataset.patchRun} / ${b.dataset.patchTask}`, p.patch || "(empty patch)", true);
        } catch (err) {
          toast("Patch unavailable: " + err.message);
        }
      });
    });
    $("eval-matrix-wrap").querySelectorAll("[data-findings-task]").forEach((b) => {
      b.addEventListener("click", async () => {
        try {
          const res = await api(`/api/runs/${encodeURIComponent(b.dataset.findingsKind)}/${encodeURIComponent(b.dataset.findingsRun)}/findings?task_id=${encodeURIComponent(b.dataset.findingsTask)}`);
          const list = res.findings || [];
          const text = list.length ? list.map((f) => [
            `[${(f.severity || "").toUpperCase()} | ${f.layer} | ${f.rule_id || f.axis}] ${f.file_path || ""}${f.line_num ? ":" + f.line_num : ""} — ${f.title || ""}`,
            f.req_ref ? `  Req: ${f.req_ref}` : "",
            f.detail ? `  Detail: ${f.detail}` : "",
            f.suggested_fix ? `  Fix: ${f.suggested_fix}` : "",
            f.test_name ? `  Test: ${f.test_name} (${f.test_status})` : "",
            f.test_output ? `  Output:\n${f.test_output}` : "",
          ].filter(Boolean).join("\n")).join("\n\n---\n\n") : "No layered judge findings recorded.";
          openModal(`Judge Findings — ${b.dataset.findingsRun} / ${b.dataset.findingsTask}`, text, false);
        } catch (err) {
          toast("Findings unavailable: " + err.message);
        }
      });
    });
  }

  $("btn-copy-eval-md").addEventListener("click", async () => {
    if (!state.lastEvalMarkdown) return;
    await navigator.clipboard.writeText(state.lastEvalMarkdown);
    toast("Copied Markdown report to clipboard");
  });

  // 4. Lessons & Promote
  async function loadLessonsAndPromotions() {
    const inc = $("promo-include-confounded").checked ? "true" : "false";
    const showDismissed = $("promo-show-dismissed").checked;
    const [libData, promoData] = await Promise.all([
      api(`/api/libraries?include_confounded=${inc}`),
      api("/api/promotions"),
    ]);
    await loadUtilityPanel();
    state.libraries = libData;
    state.promotions = promoData.promotions || [];

    const eligibleSet = new Set((libData.eligible || []).map((c) => c.id));
    const skippedMap = new Map((libData.skipped || []).map((s) => [s.id, s.reason]));
    const dismissedSet = new Set(libData.dismissed_ids || []);
    const allLessons = libData.lessons || [];
    const lessons = showDismissed ? allLessons : allLessons.filter((c) => !dismissedSet.has(c.id));
    const lc = $("lessons-container");

    if (!lessons.length) {
      lc.innerHTML = `<div class="muted small">${allLessons.length ? "All lessons are dismissed (toggle 'Show dismissed' to view)." : "No EXPERIENCE.md entries found under runs/library/."}</div>`;
    } else {
      lc.innerHTML = lessons.map((c) => {
        const isElig = eligibleSet.has(c.id);
        const isDismissed = dismissedSet.has(c.id);
        const skipReason = skippedMap.get(c.id);
        const score = c.judge_score ? `${(c.judge_score.frac * 100).toFixed(1)}% (${c.judge_score.n_passed}/${c.judge_score.n_criteria})` : "unscored";
        const helped = (c.edits || []).filter((e) => e.verdict === "helped");
        return `
          <div class="lesson-card ${isDismissed ? "dismissed" : ""}">
            <div style="display:flex;justify-content:space-between;align-items:flex-start;gap:10px">
              <label class="inline-check">
                <input type="checkbox" class="lesson-chk" value="${esc(c.id)}" ${isElig && !isDismissed ? "checked" : ""} />
                <strong class="mono">${esc(c.id)}</strong>
              </label>
              <div style="display:flex;gap:6px;flex-wrap:wrap;align-items:center">
                ${isDismissed ? `<span class="pill">dismissed</span>` : ""}
                ${isElig ? `<span class="pill pill-ok">eligible</span>` : `<span class="pill pill-warn" title="${esc(skipReason || "")}">skipped: ${esc(skipReason || "policy")}</span>`}
                <span class="pill">conf: ${esc(c.confidence_level)}</span>
                <span class="pill">score: ${esc(score)}</span>
                <span class="pill pill-info">${helped.length} helped edit(s) · ${(c.modified_files || []).length} file(s)</span>
                <button class="btn btn-ghost btn-sm" data-dismiss-lesson="${esc(c.id)}" data-dismiss-next="${isDismissed ? "false" : "true"}">${isDismissed ? "Restore" : "Dismiss"}</button>
              </div>
            </div>
            <div class="small" style="margin-top:6px"><strong>Cue:</strong> ${esc(c.cue)}</div>
            <div class="small" style="margin-top:4px"><strong>Lesson:</strong> ${esc(c.lesson)}</div>
            ${helped.length ? `<div class="small muted" style="margin-top:4px"><strong>Helped components:</strong> ${helped.map((h) => `<span class="mono">${esc(h.component)}</span>`).join(", ")}</div>` : ""}
          </div>`;
      }).join("");

      lc.querySelectorAll("[data-dismiss-lesson]").forEach((btn) => {
        btn.addEventListener("click", async () => {
          const dismissed = btn.dataset.dismissNext === "true";
          await api("/api/libraries/dismiss", {
            method: "POST",
            body: JSON.stringify({ id: btn.dataset.dismissLesson, dismissed }),
          });
          toast(dismissed ? "Lesson dismissed" : "Lesson restored");
          await loadLessonsAndPromotions();
        });
      });
    }

    const pl = $("promotions-list");
    if (!state.promotions.length) {
      pl.innerHTML = `<div class="muted small">No staged promotions yet.</div>`;
    } else {
      pl.innerHTML = state.promotions.map((p) => `
        <div class="list-item ${state.selectedPromo?.id === p.id ? "selected" : ""}" data-promo="${esc(p.id)}">
          <div style="display:flex;justify-content:space-between;align-items:center">
            <strong class="mono">${esc(p.id)}</strong>
            ${statusPill(p.status)}
          </div>
          <div class="muted small" style="margin-top:4px">
            mode=${esc(p.mode)} · ${(p.diffs || []).length} file(s) · always-on ${p.validation?.always_on_bytes_after || 0}/${p.validation?.always_on_budget_bytes || 22000} B
          </div>
        </div>`).join("");
      pl.querySelectorAll("[data-promo]").forEach((it) => {
        it.addEventListener("click", async () => {
          const prop = await api(`/api/promotions/${encodeURIComponent(it.dataset.promo)}`);
          renderPromoDetail(prop);
        });
      });
    }

    await loadPruneTargetHarness();
  }

  async function loadPruneTargetHarness() {
    const targetPath = state.config?.promote?.target_harness || "cine-base";
    const hName = targetPath.replace(/\\/g, "/").split("/").filter(Boolean).pop() || "cine-base";
    try {
      const h = await api(`/api/harnesses/${encodeURIComponent(hName)}`);
      state.targetHarnessData = h;
      const sel = $("prune-file-select");
      const prev = sel.value;
      const files = h.files || [];
      sel.innerHTML = files.map((f) => `<option value="${esc(f)}">${esc(f)}</option>`).join("");
      if (prev && files.includes(prev)) {
        sel.value = prev;
      } else if (files.includes("guardrails.md")) {
        sel.value = "guardrails.md";
      }
      renderPruneLines();
      renderPruneFiles();
      updatePruneBadge();
    } catch { /* ignore if target harness missing */ }
  }

  function renderPruneLines() {
    const h = state.targetHarnessData;
    const f = $("prune-file-select").value;
    const el = $("prune-lines-list");
    if (!h || !f) {
      el.innerHTML = `<div class="muted small" style="padding:10px">No target harness files found.</div>`;
      return;
    }
    const content = h.contents?.[f] || "";
    const lines = content.replace(/\r\n/g, "\n").replace(/\n$/, "").split("\n");
    const marked = state.pruneRemoveLines[f] || new Set();
    el.innerHTML = lines.map((ln, idx) => {
      const num = idx + 1;
      const isMarked = marked.has(num);
      return `
        <label class="rule-line-row ${isMarked ? "marked" : ""}" data-line-row="${num}">
          <input type="checkbox" class="prune-line-chk" data-line="${num}" ${isMarked ? "checked" : ""} />
          <span class="rule-line-num">${num}</span>
          <span style="white-space:pre-wrap;word-break:break-word">${esc(ln || " ")}</span>
        </label>`;
    }).join("");

    el.querySelectorAll(".prune-line-chk").forEach((cb) => {
      cb.addEventListener("change", () => {
        const num = Number(cb.dataset.line);
        if (!state.pruneRemoveLines[f]) state.pruneRemoveLines[f] = new Set();
        if (cb.checked) state.pruneRemoveLines[f].add(num);
        else state.pruneRemoveLines[f].delete(num);
        cb.closest(".rule-line-row").classList.toggle("marked", cb.checked);
        updatePruneBadge();
      });
    });
  }

  function renderPruneFiles() {
    const h = state.targetHarnessData;
    const el = $("prune-files-list");
    if (!h) return;
    const removable = (h.files || []).filter((f) => !ALWAYS_ON_FILES.has(f));
    if (!removable.length) {
      el.innerHTML = `<div class="muted small">No removable non-always-on files in target harness.</div>`;
      return;
    }
    el.innerHTML = removable.map((f) => `
      <label class="list-item inline-check" style="margin-bottom:0">
        <input type="checkbox" class="prune-file-chk" value="${esc(f)}" ${state.pruneDeleteFiles.has(f) ? "checked" : ""} />
        <span class="mono small">${esc(f)}</span>
      </label>`).join("");
    el.querySelectorAll(".prune-file-chk").forEach((cb) => {
      cb.addEventListener("change", () => {
        if (cb.checked) state.pruneDeleteFiles.add(cb.value);
        else state.pruneDeleteFiles.delete(cb.value);
        updatePruneBadge();
      });
    });
  }

  function updatePruneBadge() {
    let lineCount = 0;
    for (const s of Object.values(state.pruneRemoveLines)) lineCount += s.size;
    const fileCount = state.pruneDeleteFiles.size;
    const total = lineCount + fileCount;
    $("prune-selected-badge").textContent = `${lineCount} line(s), ${fileCount} file(s)`;
    $("prune-selected-badge").className = `pill ${total > 0 ? "pill-warn" : ""}`;
  }

  $("prune-file-select").addEventListener("change", renderPruneLines);
  $("btn-prune-tab-lines").addEventListener("click", () => {
    $("prune-lines-pane").classList.remove("hidden");
    $("prune-files-pane").classList.add("hidden");
    $("btn-prune-tab-lines").className = "btn btn-sm btn-secondary";
    $("btn-prune-tab-files").className = "btn btn-sm btn-ghost";
  });
  $("btn-prune-tab-files").addEventListener("click", () => {
    $("prune-lines-pane").classList.add("hidden");
    $("prune-files-pane").classList.remove("hidden");
    $("btn-prune-tab-files").className = "btn btn-sm btn-secondary";
    $("btn-prune-tab-lines").className = "btn btn-sm btn-ghost";
  });

  $("btn-stage-prune").addEventListener("click", async () => {
    const removeLines = {};
    for (const [f, set] of Object.entries(state.pruneRemoveLines)) {
      if (set.size > 0) removeLines[f] = [...set].sort((a, b) => a - b);
    }
    const deleteFiles = [...state.pruneDeleteFiles];
    if (!deleteFiles.length && !Object.keys(removeLines).length) {
      toast("Select at least one rule line or file to remove.");
      return;
    }
    try {
      const res = await api("/api/promotions/prune", {
        method: "POST",
        body: JSON.stringify({
          delete_files: deleteFiles,
          remove_lines: removeLines,
          rationale: $("prune-rationale").value.trim(),
        }),
      });
      state.pruneRemoveLines = {};
      state.pruneDeleteFiles = new Set();
      $("prune-rationale").value = "";
      toast(`Staged removal proposal ${res.proposal.id}`);
      renderPromoDetail(res.proposal);
      await loadLessonsAndPromotions();
    } catch (err) {
      toast("Stage removal failed: " + err.message);
    }
  });

  function renderPromoDetail(p) {
    state.selectedPromo = p;
    $("promo-detail-title").textContent = `Promotion ${p.id}`;
    $("btn-apply-promo").classList.toggle("hidden", !(p.status === "staged" && p.validation?.valid));
    $("btn-rollback-promo").classList.toggle("hidden", p.status !== "applied");

    const v = p.validation || {};
    const pct = Math.min(100, Math.round(((v.always_on_bytes_after || 0) / (v.always_on_budget_bytes || 22000)) * 100));
    const diffsHTML = (p.diffs || []).map((d) => `
      <div style="margin-top:10px">
        <div class="mono small" style="margin-bottom:4px"><strong>[${esc(d.status)}] ${esc(d.path)}</strong> (${d.bytes_delta >= 0 ? "+" : ""}${d.bytes_delta} B)</div>
        <pre class="diff-view">${renderDiffHTML(d.unified_diff)}</pre>
      </div>`).join("");

    $("promo-detail-body").innerHTML = `
      <div class="banner ${v.valid ? "banner-ok" : "banner-err"}">
        ${v.valid ? "Validation PASSED (tree.Validate + Go scripts + Always-On cap)" : "Validation FAILED: " + esc((v.errors || []).join("; "))}
      </div>
      <div class="small mono">Target: ${esc(p.target_harness)}</div>
      <div class="small mono" style="margin:4px 0">Always-on: ${v.always_on_bytes_before} -> ${v.always_on_bytes_after} / ${v.always_on_budget_bytes} B (${pct}%)</div>
      <div class="budget-bar-wrap"><div class="budget-bar" style="width:${pct}%;background:${pct > 90 ? "var(--warn)" : "var(--ok)"}"></div></div>
      ${p.rationale ? `<div class="small" style="margin-bottom:8px;white-space:pre-wrap">${esc(p.rationale)}</div>` : ""}
      ${diffsHTML || `<div class="muted small">No file differences from target harness.</div>`}
    `;
  }

  async function stagePromotion(mode) {
    const ids = [...document.querySelectorAll(".lesson-chk:checked")].map((c) => c.value);
    if (!ids.length) {
      toast("Select at least one lesson first.");
      return;
    }
    try {
      const res = await api("/api/promotions/plan", {
        method: "POST",
        body: JSON.stringify({
          mode,
          lesson_ids: ids,
          include_confounded: $("promo-include-confounded").checked,
        }),
      });
      if (res.async && res.job) {
        toast(`Started AI curator job (${res.job.id})`);
        switchView("pipeline");
        attachJobStream(res.job.id);
      } else if (res.proposal) {
        toast(`Staged ${res.proposal.id}`);
        renderPromoDetail(res.proposal);
        await loadLessonsAndPromotions();
      }
    } catch (err) {
      toast("Stage failed: " + err.message);
    }
  }

  $("btn-stage-direct").addEventListener("click", () => stagePromotion("direct"));
  $("btn-stage-curator").addEventListener("click", () => stagePromotion("curator"));
  $("promo-include-confounded").addEventListener("change", loadLessonsAndPromotions);
  $("promo-show-dismissed").addEventListener("change", loadLessonsAndPromotions);
  $("btn-reload-promos").addEventListener("click", loadLessonsAndPromotions);

  $("btn-apply-promo").addEventListener("click", async () => {
    if (!state.selectedPromo) return;
    try {
      const p = await api(`/api/promotions/${encodeURIComponent(state.selectedPromo.id)}/apply`, { method: "POST" });
      toast(`Applied ${p.id} to base harness`);
      renderPromoDetail(p);
      await loadLessonsAndPromotions();
      await loadHarnesses();
    } catch (err) {
      toast("Apply failed: " + err.message);
    }
  });

  $("btn-rollback-promo").addEventListener("click", async () => {
    if (!state.selectedPromo) return;
    try {
      const p = await api(`/api/promotions/${encodeURIComponent(state.selectedPromo.id)}/rollback`, { method: "POST" });
      toast(`Rolled back ${p.id}`);
      renderPromoDetail(p);
      await loadLessonsAndPromotions();
      await loadHarnesses();
    } catch (err) {
      toast("Rollback failed: " + err.message);
    }
  });

  // 5. Harnesses
  async function loadHarnesses() {
    const data = await api("/api/harnesses");
    state.harnesses = data.harnesses || [];
    const sel = $("harnesses-selector");
    sel.innerHTML = state.harnesses.map((h) => `
      <div class="list-item ${state.currentHarness?.name === h.name ? "selected" : ""}" data-hname="${esc(h.name)}" style="margin-bottom:6px">
        <strong>${esc(h.name)}</strong>
        <div class="muted small">${esc(h.inventory)}</div>
      </div>`).join("");
    sel.querySelectorAll("[data-hname]").forEach((el) => {
      el.addEventListener("click", () => openHarness(el.dataset.hname));
    });
    if (!state.currentHarness && state.harnesses.length) {
      await openHarness(state.harnesses[0].name);
    }
  }

  async function openHarness(name) {
    const h = await api(`/api/harnesses/${encodeURIComponent(name)}`);
    state.currentHarness = h;
    const pct = Math.min(100, Math.round((h.always_on_bytes / h.always_on_max) * 100));
    $("harness-budget-meta").textContent = `${h.name} · ${h.inventory} · ${h.always_on_bytes} / ${h.always_on_max} B (${pct}%)`;
    $("harness-budget-bar").style.width = `${pct}%`;
    $("harness-budget-bar").style.background = pct > 90 ? "var(--warn)" : "var(--ok)";
    $("harness-val-banner").classList.add("hidden");

    const fl = $("harness-files-list");
    fl.innerHTML = (h.files || []).map((f) => `
      <button class="file-btn ${state.currentHarnessFile === f ? "active" : ""}" data-hfile="${esc(f)}">${esc(f)}</button>`).join("");
    fl.querySelectorAll("[data-hfile]").forEach((b) => {
      b.addEventListener("click", () => {
        state.currentHarnessFile = b.dataset.hfile;
        $("harness-editor-title").textContent = `${h.name} / ${state.currentHarnessFile}`;
        $("harness-file-editor").value = h.contents[state.currentHarnessFile] ?? "";
        $("btn-delete-harness-file").classList.toggle("hidden", ALWAYS_ON_FILES.has(state.currentHarnessFile));
        fl.querySelectorAll(".file-btn").forEach((x) => x.classList.toggle("active", x.dataset.hfile === state.currentHarnessFile));
      });
    });
    if (h.files?.length) {
      const pick = h.files.includes(state.currentHarnessFile) ? state.currentHarnessFile : h.files[0];
      state.currentHarnessFile = pick;
      $("harness-editor-title").textContent = `${h.name} / ${pick}`;
      $("harness-file-editor").value = h.contents[pick] ?? "";
      $("btn-delete-harness-file").classList.toggle("hidden", ALWAYS_ON_FILES.has(pick));
      fl.querySelectorAll(".file-btn").forEach((x) => x.classList.toggle("active", x.dataset.hfile === pick));
    }
  }

  $("btn-delete-harness-file").addEventListener("click", async () => {
    if (!state.currentHarness || !state.currentHarnessFile || ALWAYS_ON_FILES.has(state.currentHarnessFile)) return;
    if (!confirm(`Delete ${state.currentHarness.name}/${state.currentHarnessFile}?`)) return;
    try {
      await api(`/api/harnesses/${encodeURIComponent(state.currentHarness.name)}/file`, {
        method: "PUT",
        body: JSON.stringify({ path: state.currentHarnessFile, delete: true }),
      });
      toast(`Deleted ${state.currentHarness.name}/${state.currentHarnessFile}`);
      state.currentHarnessFile = null;
      await openHarness(state.currentHarness.name);
      await loadPruneTargetHarness();
    } catch (err) {
      toast("Delete failed: " + err.message);
    }
  });

  $("btn-save-harness-file").addEventListener("click", async () => {
    if (!state.currentHarness || !state.currentHarnessFile) return;
    try {
      await api(`/api/harnesses/${encodeURIComponent(state.currentHarness.name)}/file`, {
        method: "PUT",
        body: JSON.stringify({
          path: state.currentHarnessFile,
          content: $("harness-file-editor").value,
        }),
      });
      toast(`Saved ${state.currentHarness.name}/${state.currentHarnessFile}`);
      await openHarness(state.currentHarness.name);
    } catch (err) {
      toast("Save failed: " + err.message);
    }
  });

  $("btn-validate-harness").addEventListener("click", async () => {
    if (!state.currentHarness) return;
    const banner = $("harness-val-banner");
    try {
      const res = await api(`/api/harnesses/${encodeURIComponent(state.currentHarness.name)}/validate`, { method: "POST" });
      banner.classList.remove("hidden");
      if (res.valid) {
        banner.className = "banner banner-ok";
        banner.textContent = `VALID (${res.components_after}; always-on ${res.always_on_bytes_after}/${res.always_on_budget_bytes} B)`;
      } else {
        banner.className = "banner banner-err";
        banner.textContent = (res.errors || []).join("; ");
      }
    } catch (err) {
      banner.className = "banner banner-err";
      banner.classList.remove("hidden");
      banner.textContent = err.message;
    }
  });

  // 6. Gemini VM & SQLite DB
  async function loadGemVMAndDB() {
    await Promise.all([
      loadDBStatus(),
      loadGemVMRepos(),
      loadGemVMDispatches(),
      searchDBLessons(),
    ]);
  }

  async function loadDBStatus() {
    try {
      const st = await api("/api/db/status");
      const kb = (st.file_bytes / 1024).toFixed(1);
      const walKB = (st.wal_bytes / 1024).toFixed(1);
      $("db-path-meta").textContent = `${st.path} · schema v${st.schema_version} · ${kb} KB (+ ${walKB} KB WAL)${st.last_backfill_at ? " · last backfill " + st.last_backfill_at : ""}`;
      const kpis = [
        ["Runs", st.runs],
        ["Tasks", st.task_results],
        ["Lessons (FTS5)", st.lessons],
        ["VM Dispatches", st.vm_dispatches],
        ["Promotions", st.promotions],
        ["Web Jobs", st.web_jobs],
      ];
      $("db-status-kpis").innerHTML = kpis.map(([k, v]) => `
        <div class="kpi-card">
          <div class="kpi-label">${esc(k)}</div>
          <div class="kpi-val">${esc(v)}</div>
        </div>`).join("");
    } catch (err) {
      $("db-path-meta").textContent = "DB unavailable: " + err.message;
    }
  }

  async function loadGemVMRepos() {
    try {
      const data = await api("/api/gemvm/repos");
      const repos = data.repos || [];
      const sel = $("gemvm-repo");
      const prev = sel.value;
      if (repos.length) {
        $("gemvm-ws-meta").textContent = `${data.workspace_tar} · ${repos.length} repos · packed ${data.generated_utc || ""}`;
        sel.innerHTML = repos.map((r) => {
          const sha = (r.head_sha || "").slice(0, 7);
          return `<option value="${esc(r.name)}">${esc(r.name)} (${esc(sha)})</option>`;
        }).join("");
        if (prev && repos.some((r) => r.name === prev)) sel.value = prev;
      } else {
        $("gemvm-ws-meta").textContent = data.error ? `Manifest warning: ${data.error}` : "No cine-workspace.tar.gz repos discovered";
        const fallback = ["cine-fx", "cine-domain", "cine-tools", "cine-dock", "cine-harness2go", "staged", "staged-tools"];
        sel.innerHTML = fallback.map((n) => `<option value="${esc(n)}">${esc(n)}</option>`).join("");
      }
    } catch (err) {
      $("gemvm-ws-meta").textContent = "Manifest check failed: " + err.message;
    }
  }

  async function loadGemVMDispatches() {
    const status = $("gemvm-status-filter")?.value || "";
    const qs = status ? `?status=${encodeURIComponent(status)}` : "";
    const data = await api(`/api/gemvm/dispatches${qs}`);
    state.vmDispatches = data.dispatches || [];
    const tbody = $("gemvm-dispatches-tbody");
    if (!state.vmDispatches.length) {
      tbody.innerHTML = `<tr><td colspan="7" class="muted small">No Gemini VM dispatches yet. Pack a brief above or click "Ingest out/ &amp; Verify".</td></tr>`;
      return;
    }
    tbody.innerHTML = state.vmDispatches.map((d) => {
      const sha = (d.base_sha || "").slice(0, 7) || "—";
      const staleBadge = d.stale_base ? ` <span class="pill pill-warn">STALE</span>` : "";
      const canIntegrate = d.status === "verified";
      return `
        <tr>
          <td class="mono">${esc(d.dispatch_id)}</td>
          <td>${statusPill(d.status)}${staleBadge}</td>
          <td class="mono">${esc(d.repo)}</td>
          <td class="mono">${esc(d.branch)}</td>
          <td class="mono">${esc(sha)}</td>
          <td class="muted small">${esc((d.updated_at || "").replace("T", " ").replace("Z", ""))}</td>
          <td>
            <div class="btn-row" style="margin:0">
              <button class="btn btn-ghost btn-sm" data-vm-inspect="${esc(d.dispatch_id)}">Inspect</button>
              ${canIntegrate ? `<button class="btn btn-primary btn-sm" data-vm-integrate="${esc(d.dispatch_id)}">Integrate</button>` : ""}
            </div>
          </td>
        </tr>`;
    }).join("");

    tbody.querySelectorAll("[data-vm-inspect]").forEach((btn) => {
      btn.addEventListener("click", async () => {
        try {
          const det = await api(`/api/gemvm/dispatches/${encodeURIComponent(btn.dataset.vmInspect)}`);
          const d = det.dispatch || {};
          const parts = [
            `Dispatch: ${d.dispatch_id}  [${d.status}]${d.stale_base ? " [STALE BASE]" : ""}`,
            `Repo:     ${d.repo} @ ${d.base_sha} -> ${d.branch}`,
            `Domain:   ${d.domain}`,
            d.in_brief_path ? `Brief:    ${d.in_brief_path}` : "",
            d.ingested_patch_path ? `Patch:    ${d.ingested_patch_path}` : "",
            d.error ? `Error:    ${d.error}` : "",
            d.verify_score_json ? `\n=== Local Verification ===\n${d.verify_score_json}` : "",
            d.prompt_text ? `\n=== Prompt ===\n${d.prompt_text}` : "",
            det.patch_text ? `\n=== Patch Diff ===\n${det.patch_text}` : "",
          ].filter(Boolean).join("\n");
          openModal(`VM Dispatch — ${d.dispatch_id}`, parts, Boolean(det.patch_text));
        } catch (err) {
          toast("Inspect failed: " + err.message);
        }
      });
    });

    tbody.querySelectorAll("[data-vm-integrate]").forEach((btn) => {
      btn.addEventListener("click", async () => {
        const id = btn.dataset.vmIntegrate;
        try {
          const job = await api(`/api/gemvm/dispatches/${encodeURIComponent(id)}/integrate`, {
            method: "POST",
            body: JSON.stringify({
              merge: $("gemvm-int-merge").checked,
              pack: $("gemvm-int-pack").checked,
            }),
          });
          toast(`Started gemvm integrate ${id} (${job.id})`);
          switchView("pipeline");
          attachJobStream(job.id);
        } catch (err) {
          toast("Integrate failed: " + err.message);
        }
      });
    });
  }

  async function runGemVMPack(dryRun) {
    const repo = $("gemvm-repo").value;
    const prompt = $("gemvm-prompt").value.trim();
    if (!repo || !prompt) {
      toast("Repository and prompt are required");
      return;
    }
    try {
      const res = await api("/api/gemvm/pack", {
        method: "POST",
        body: JSON.stringify({
          repo,
          domain: $("gemvm-domain").value.trim() || "general",
          branch: $("gemvm-branch").value.trim(),
          pr_title: $("gemvm-pr-title").value.trim(),
          prompt,
          use_spannercg: $("gemvm-spannercg").checked,
          max_lessons: Number($("gemvm-max-lessons").value) || 5,
          dry_run: dryRun,
        }),
      });
      state.lastPackedBrief = res;
      const box = $("gemvm-pack-result");
      box.classList.remove("hidden");
      box.className = `banner ${res.stale_workspace_warning ? "banner-warn" : "banner-ok"}`;
      const warnHTML = res.stale_workspace_warning ? `<div><strong>Warning:</strong> ${esc(res.stale_workspace_warning)}</div>` : "";
      box.innerHTML = `
        <div><strong>${dryRun ? "Dry-Run Preview" : "Packed"} ${esc(res.dispatch.dispatch_id)}</strong> · ${esc(res.dispatch.repo)} @ ${esc((res.dispatch.base_sha || "").slice(0, 7))} · ${res.lessons_included} FTS5 lesson(s)</div>
        ${warnHTML}
        ${!dryRun ? `<div class="mono small" style="margin-top:4px">Brief: ${esc(res.brief_path)}</div>` : ""}
        <div class="mono small" style="margin-top:6px">VM Prompt (or simply <code>connect</code> when sole brief in in/):<br/><code>${esc(res.connect_command)}</code></div>
        <div class="btn-row" style="margin-top:8px">
          <button type="button" class="btn btn-secondary btn-sm" id="btn-copy-vm-cmd">Copy Connect Prompt</button>
          <button type="button" class="btn btn-ghost btn-sm" id="btn-preview-vm-brief">View Full Brief</button>
        </div>`;
      $("btn-copy-vm-cmd").addEventListener("click", async () => {
        try {
          await navigator.clipboard.writeText(res.connect_command);
          toast("Copied VM connect prompt");
        } catch {
          toast("Clipboard unavailable; copy from banner");
        }
      });
      $("btn-preview-vm-brief").addEventListener("click", () => {
        openModal(`VM Brief — ${res.dispatch.dispatch_id}`, res.brief_markdown, false);
      });
      if (!dryRun) {
        toast(`Packed ${res.dispatch.dispatch_id} to gdrive/in/`);
        await loadDBStatus();
        await loadGemVMDispatches();
        await loadOverview();
      }
    } catch (err) {
      toast("Pack failed: " + err.message);
    }
  }

  async function searchDBLessons() {
    try {
      const q = $("db-lesson-query")?.value.trim() || "";
      const domain = $("db-lesson-domain")?.value.trim() || "";
      const helped = $("db-lesson-helped")?.checked ? "1" : "0";
      const params = new URLSearchParams({ limit: "25", only_helped: helped });
      if (q) params.set("q", q);
      if (domain) params.set("domain", domain);
      const data = await api(`/api/db/lessons?${params.toString()}`);
      const list = data.lessons || [];
      const el = $("db-lessons-results");
      if (!list.length) {
        el.innerHTML = `<div class="muted small">No matching lessons in SQLite. Run "Migrate / Backfill" if you haven't indexed disk libraries yet.</div>`;
        return;
      }
      el.innerHTML = list.map((l) => `
        <div class="lesson-card" style="margin-bottom:8px">
          <div style="display:flex;justify-content:space-between;align-items:center;gap:8px">
            <strong class="mono small">${esc(l.domain)} · ${esc(l.source_task || l.lesson_id)}</strong>
            <div>
              ${statusPill(l.verdict || "unknown")}
              <span class="pill">${esc(l.confidence_level || "unknown")}</span>
            </div>
          </div>
          <div class="small" style="margin-top:4px">${esc(l.lesson)}</div>
          ${l.cue ? `<div class="muted small" style="margin-top:3px"><em>Cue:</em> ${esc(l.cue.slice(0, 180))}${l.cue.length > 180 ? "…" : ""}</div>` : ""}
        </div>`).join("");
    } catch (err) {
      $("db-lessons-results").innerHTML = `<div class="muted small">Search error: ${esc(err.message)}</div>`;
    }
  }

  $("btn-gemvm-dryrun").addEventListener("click", () => runGemVMPack(true));
  $("btn-gemvm-pack").addEventListener("click", () => runGemVMPack(false));
  $("btn-gemvm-reload").addEventListener("click", loadGemVMDispatches);
  $("gemvm-status-filter").addEventListener("change", loadGemVMDispatches);
  $("btn-db-search-lessons").addEventListener("click", searchDBLessons);
  $("db-lesson-query").addEventListener("keydown", (e) => {
    if (e.key === "Enter") searchDBLessons();
  });

  $("btn-gemvm-ingest").addEventListener("click", async () => {
    try {
      const job = await api("/api/gemvm/ingest", {
        method: "POST",
        body: JSON.stringify({
          llm_judge: $("gemvm-ingest-llm").checked,
          fail_first_judge: $("gemvm-ingest-ff").checked,
        }),
      });
      toast(`Started gemvm ingest (${job.id})`);
      switchView("pipeline");
      attachJobStream(job.id);
    } catch (err) {
      toast("Ingest failed: " + err.message);
    }
  });

  $("btn-db-backup").addEventListener("click", async () => {
    const banner = $("db-action-banner");
    try {
      const res = await api("/api/db/backup", { method: "POST" });
      banner.className = "banner banner-ok";
      banner.classList.remove("hidden");
      banner.textContent = `Backed up via VACUUM INTO -> ${res.latest_path} (${(res.size_bytes / 1024).toFixed(1)} KB, sha256=${(res.sha256 || "").slice(0, 12)})`;
      toast("SQLite backup written to Drive");
    } catch (err) {
      banner.className = "banner banner-err";
      banner.classList.remove("hidden");
      banner.textContent = "Backup failed: " + err.message;
    }
  });

  $("btn-db-migrate").addEventListener("click", async () => {
    const banner = $("db-action-banner");
    try {
      const res = await api("/api/db/migrate", { method: "POST", body: JSON.stringify({ backup: true }) });
      const b = res.backfill || {};
      banner.className = "banner banner-ok";
      banner.classList.remove("hidden");
      banner.textContent = `Migrated runs=${b.runs_upserted} tasks=${b.tasks_upserted} lessons=${b.lessons_upserted} promos=${b.promos_upserted} jobs=${b.jobs_upserted} vm=${b.vm_upserted}` +
        (res.backup ? ` · backed up (${(res.backup.size_bytes / 1024).toFixed(1)} KB)` : "");
      toast("SQLite migration + backup complete");
      await loadGemVMAndDB();
      await loadOverview();
      await loadRunsAndEvals();
    } catch (err) {
      banner.className = "banner banner-err";
      banner.classList.remove("hidden");
      banner.textContent = "Migrate failed: " + err.message;
    }
  });

  async function loadUtilityPanel() {
    const tbody = $("utility-components-tbody");
    if (!tbody) return;
    const kind = $("utility-kind-filter")?.value || "";
    try {
      const data = await api(`/api/eval/utility?kind=${encodeURIComponent(kind)}`);
      const rep = data.report || {};
      $("utility-summary").textContent =
        `Tasks analyzed: ${rep.total_tasks || 0} · Components: ${rep.total_components || 0} · Promoted lessons: ${rep.total_promoted_lessons || 0} · Prune candidates: ${(rep.prune_candidates || []).length}`;

      const comps = rep.components || [];
      if (!comps.length) {
        tbody.innerHTML = `<tr><td colspan="9" class="muted small">No usage telemetry yet. Run DB Migrate in the Gemini VM / DB tab to backfill historical trajectories.</td></tr>`;
      } else {
        const tagPill = (tag) => {
          if (tag === "high_value") return `<span class="pill pill-ok">high_value</span>`;
          if (tag === "unused_prune_candidate") return `<span class="pill pill-warn">unused_prune</span>`;
          if (tag === "review_regression") return `<span class="pill pill-err">regression</span>`;
          return `<span class="pill">${esc(tag || "active")}</span>`;
        };
        tbody.innerHTML = comps.map((c, idx) => {
          const passStr = c.activated_all_pass_pct != null ? `${c.activated_all_pass_pct.toFixed(1)}%` : "—";
          const deltaStr = c.pass_rate_delta_pct != null ? ` (${c.pass_rate_delta_pct >= 0 ? "+" : ""}${c.pass_rate_delta_pct.toFixed(1)}%)` : "";
          const defStr = c.activated_defect_rate_pct != null ? `${c.activated_defect_rate_pct.toFixed(1)}%` : "—";
          const bytesStr = `${c.file_bytes || 0} B${c.trigger_line_bytes ? ` (+${c.trigger_line_bytes} B trig)` : ""}`;
          const canPrune = c.in_current_harness && c.kind !== "always_on" && (c.tag === "unused_prune_candidate" || c.activated_tasks === 0);
          return `<tr>
            <td class="mono">${esc(c.component_path)}</td>
            <td>${esc(c.kind)}</td>
            <td>${tagPill(c.tag)}</td>
            <td>${c.activated_tasks} / ${c.eligible_tasks} (${(c.activation_rate_pct || 0).toFixed(1)}%)</td>
            <td>${c.total_calls}</td>
            <td>${passStr}${deltaStr}</td>
            <td>${defStr}</td>
            <td class="mono small">${bytesStr}</td>
            <td>${canPrune ? `<button class="btn btn-danger btn-sm" data-quick-prune="${idx}">Stage Prune</button>` : "—"}</td>
          </tr>`;
        }).join("");

        tbody.querySelectorAll("[data-quick-prune]").forEach((btn) => {
          btn.addEventListener("click", async () => {
            const c = comps[Number(btn.dataset.quickPrune)];
            if (!c) return;
            const removeLines = {};
            if (c.trigger_line_num > 0) {
              removeLines["guardrails.md"] = [c.trigger_line_num];
            }
            try {
              const prop = await api("/api/promotions/prune", {
                method: "POST",
                body: JSON.stringify({
                  delete_files: [c.component_path],
                  remove_lines: removeLines,
                  rationale: `Prune unused component ${c.component_path} (0 activations across ${c.eligible_tasks} eligible tasks)`,
                }),
              });
              toast(`Staged prune proposal ${prop.id} (reversible)`);
              await loadLessonsAndPromotions();
              await selectPromotion(prop.id);
            } catch (err) {
              toast("Stage prune failed: " + err.message);
            }
          });
        });
      }

      const promos = rep.promotions || [];
      const pWrap = $("utility-promotions-wrap");
      if (!promos.length) {
        pWrap.innerHTML = "";
      } else {
        pWrap.innerHTML = `<div class="section-label">Promotion Cohort Before/After Impact</div>` +
          promos.map((p) => {
            const pre = p.pre_all_pass_pct != null ? `${p.pre_tasks} tasks (${p.pre_all_pass_pct.toFixed(1)}%)` : `${p.pre_tasks} tasks`;
            const post = p.post_all_pass_pct != null ? `${p.post_tasks} tasks (${p.post_all_pass_pct.toFixed(1)}%)` : `${p.post_tasks} tasks`;
            const delta = p.delta_all_pass_pct != null ? `${p.delta_all_pass_pct >= 0 ? "+" : ""}${p.delta_all_pass_pct.toFixed(1)}%` : "n/a";
            return `<div class="list-item" style="margin-bottom:6px">
              <div style="display:flex;justify-content:space-between;align-items:center">
                <strong class="mono">${esc(p.proposal_id)}</strong>
                <span class="pill pill-info">post activations: ${p.component_activations_post}</span>
              </div>
              <div class="muted small" style="margin-top:4px">
                ${esc(p.applied_at)} · mode=${esc(p.mode)} · ${p.changed_files_count} files · Pre: ${pre} → Post: ${post} · Pass Delta: <strong>${delta}</strong>
              </div>
            </div>`;
          }).join("");
      }
    } catch (err) {
      $("utility-summary").textContent = "Utility unavailable: " + err.message;
    }
  }

  $("btn-reload-utility")?.addEventListener("click", loadUtilityPanel);
  $("utility-kind-filter")?.addEventListener("change", loadUtilityPanel);

  // Modal
  function openModal(title, content, isDiff) {
    $("modal-title").textContent = title;
    if (isDiff) {
      $("modal-body").innerHTML = renderDiffHTML(content);
    } else {
      $("modal-body").textContent = content;
    }
    $("modal-backdrop").classList.remove("hidden");
  }
  $("btn-close-modal").addEventListener("click", () => $("modal-backdrop").classList.add("hidden"));
  $("modal-backdrop").addEventListener("click", (e) => {
    if (e.target === $("modal-backdrop")) $("modal-backdrop").classList.add("hidden");
  });

  async function refreshAll() {
    await Promise.all([
      loadOverview(),
      loadJobs(),
      loadConfigAndSuites(),
      loadRunsAndEvals(),
      loadLessonsAndPromotions(),
      loadHarnesses(),
      loadGemVMAndDB(),
    ]);
  }

  $("btn-refresh-all").addEventListener("click", async () => {
    await refreshAll();
    toast("Refreshed all views");
  });

  refreshAll().catch((err) => toast("Init error: " + err.message));
})();
