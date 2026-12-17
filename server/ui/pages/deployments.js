// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { api } from "../api.js";
import { resumeActiveRun } from "../logs.js";
import { runAction } from "../run-action.js";
import { startShip } from "../shell.js";
import { state } from "../state.js";
import {
  $,
  bindTabs,
  createPager,
  debounce,
  emptyStateHtml,
  esc,
  filterIndexed,
  indexSearch,
  pagerHtml,
  toast,
  toolbarHtml,
  whenHtml,
} from "../ui-kit.js";

/** Remember which job groups the user expanded (survives soft remounts). */
const expandedAllocGroups = new Set();

function deployScheduleLine(schedule) {
  if (!schedule?.configured) return "";
  if (schedule.opening_started) {
    return `<p class="meta" id="deploy-schedule-status">Automatic deploy already started for this window.</p>`;
  }
  if (schedule.open_now) {
    return `<p class="meta" id="deploy-schedule-status">Automatic deploy is due in the current window.</p>`;
  }
  if (schedule.next_window_start) {
    return `<p class="meta" id="deploy-schedule-status">Next automatic deploy ${whenHtml(schedule.next_window_start)}.</p>`;
  }
  return "";
}

/** Group allocations by job name; children sorted by worker. */
function groupAllocationsByJob(rows) {
  const byJob = new Map();
  for (const r of Array.isArray(rows) ? rows : []) {
    const name = String(r?.job || "").trim() || "—";
    if (!byJob.has(name)) byJob.set(name, []);
    byJob.get(name).push(r);
  }

  const groups = [];
  for (const [name, items] of byJob) {
    items.sort((a, b) =>
      String(a?.worker_ip || "").localeCompare(String(b?.worker_ip || ""))
    );
    groups.push({
      name,
      allocations: items,
      statuses: items.map((r) => r.rollout),
    });
  }
  groups.sort((a, b) => a.name.localeCompare(b.name));
  return groups;
}

function bindAllocGroupToggles(root) {
  if (!root) return;
  root.querySelectorAll(".dep-alloc-group-toggle").forEach((btn) => {
    btn.addEventListener("click", (ev) => {
      ev.preventDefault();
      ev.stopPropagation();
      const gid = btn.getAttribute("data-dep-alloc-group");
      if (gid == null || gid === "") return;
      const expanded = btn.getAttribute("aria-expanded") === "true";
      const next = !expanded;
      btn.setAttribute("aria-expanded", next ? "true" : "false");
      if (next) expandedAllocGroups.add(gid);
      else expandedAllocGroups.delete(gid);
      const name = btn.querySelector(".dep-alloc-job-name")?.textContent || gid;
      const count = btn.querySelector(".dep-alloc-group-count")?.textContent || "";
      btn.setAttribute(
        "aria-label",
        `${next ? "Collapse" : "Expand"} ${name}${count ? `, ${count} allocations` : ""}`
      );
      root.querySelectorAll("tr.dep-alloc-child").forEach((row) => {
        if (row.getAttribute("data-dep-alloc-group-child") === gid) row.hidden = !next;
      });
    });
  });
}

export async function renderDeployments() {
  const id = state.bucket.id;
  const [rows, historyRows, schedule] = await Promise.all([
    api(`/api/buckets/${id}/cat/deployments`).catch(() => []),
    api(`/api/buckets/${id}/deploy-history`).catch(() => []),
    api(`/api/buckets/${id}/deploy-schedule`).catch(() => null),
  ]);
  const observeEnabled = state.bucket?.features?.observe === true;
  $("app").innerHTML = `
    <div class="page-head">
      <div>
        <h1>Deployments</h1>
        <p class="lead">Build, deploy, and operate jobs (<span class="mono">kive cat deployments</span>).</p>
        ${deployScheduleLine(schedule)}
      </div>
      <div class="row-gap ship-actions">
        <button type="button" class="btn btn-primary" data-act="build">Build</button>
        <span class="btn-split health-split">
          <button type="button" class="btn btn-primary" data-act="deploy">Deploy</button>
          <button type="button" class="btn btn-primary btn-split-toggle" data-deploy-menu aria-expanded="false" aria-haspopup="menu" aria-label="More deploy options">▾</button>
          <div class="btn-split-menu hidden" role="menu">
            <button type="button" role="menuitem" data-act="deploy" data-force>Deploy (force)</button>
          </div>
        </span>
        ${observeEnabled ? `<span class="btn-split health-split">
          <button type="button" class="btn" data-act="health">Health check</button>
          <button type="button" class="btn btn-split-toggle" data-health-menu aria-expanded="false" aria-haspopup="menu" aria-label="More health check options">▾</button>
          <div class="btn-split-menu hidden" role="menu">
            <button type="button" role="menuitem" data-act="health" data-verbose>Health check (verbose)</button>
          </div>
        </span>` : ""}
      </div>
    </div>
    <div class="tabs" id="dep-tabs" role="tablist">
      <button type="button" class="tab active" data-dep-tab="jobs" role="tab" aria-selected="true">Jobs</button>
      <button type="button" class="tab" data-dep-tab="rollout" role="tab" aria-selected="false">Allocations</button>
      <button type="button" class="tab" data-dep-tab="history" role="tab" aria-selected="false">History</button>
    </div>
    <div id="dep-toolbar" class="list-chrome">
    ${toolbarHtml({
      inputId: "dep-q",
      placeholder: "Search job, status",
      reloadId: "btn-dep-reload",
    })}
    </div>
    <div class="panel" id="dep-pane-jobs" data-dep-pane="jobs">
      <div id="dep-jobs-empty" class="hidden"></div>
      <div id="dep-jobs-body" class="list-chrome">
      <p class="muted section-note">Start, stop, restart, and health. <strong>Stop (forget)</strong> clears promoted state for the next deploy.</p>
      <div class="table-scroll">
      <table class="data dep-jobs-table">
        <thead>
          <tr>
            <th class="col-dep-job">Job</th>
            <th class="col-dep-workers">Allocations</th>
            <th class="col-dep-status">Status</th>
            <th class="col-actions"><span class="sr-only">Actions</span></th>
          </tr>
        </thead>
        <tbody id="dep-jobs-body-rows"></tbody>
      </table>
      </div>
      ${pagerHtml("dep-jobs")}
      </div>
    </div>
    <div class="panel hidden" id="dep-pane-rollout" data-dep-pane="rollout">
      <div id="dep-rollout-empty" class="hidden"></div>
      <div id="dep-rollout-body" class="list-chrome">
      <p class="muted section-note">Per-allocation hash match and versions.</p>
      <div class="table-scroll">
      <table class="data dep-rollout-table">
        <thead>
          <tr>
            <th class="col-dep-job">Job</th>
            <th class="col-dep-worker">Worker</th>
            <th class="col-dep-status">Status</th>
            <th class="col-dep-cur">Current ver</th>
            <th class="col-dep-new">New ver</th>
            <th class="col-actions"><span class="sr-only">Actions</span></th>
          </tr>
        </thead>
        <tbody id="dep-body"></tbody>
      </table>
      </div>
      ${pagerHtml("dep-rollout")}
      </div>
    </div>
    <div class="panel hidden" id="dep-pane-history" data-dep-pane="history">
      <div id="dep-history-empty" class="hidden"></div>
      <div id="dep-history-body" class="list-chrome">
      <p class="muted section-note">Deploy history (<span class="mono">kive cat deploy-history</span>). Expand a row for job outcomes.</p>
      <div class="table-scroll">
      <table class="data dep-history-table">
        <thead>
          <tr>
            <th class="col-dep-when">When</th>
            <th class="col-dep-seq">Generation</th>
            <th class="col-dep-status">Status</th>
            <th class="col-dep-changed">Changed</th>
            <th class="col-dep-src">Source</th>
            <th class="col-dep-jobs">Jobs</th>
          </tr>
        </thead>
        <tbody id="dep-history-body-rows"></tbody>
      </table>
      </div>
      ${pagerHtml("dep-history")}
      </div>
    </div>
  `;

  const jobsPager = createPager("dep-jobs");
  const rolloutPager = createPager("dep-rollout");
  const historyPager = createPager("dep-history");
  let activeTab = "jobs";
  let expandedHistory = new Set();
  const toolbar = $("dep-toolbar");
  const jobsEmpty = $("dep-jobs-empty");
  const rolloutEmpty = $("dep-rollout-empty");
  const historyEmpty = $("dep-history-empty");
  const jobsBodyChrome = $("dep-jobs-body");
  const rolloutBodyChrome = $("dep-rollout-body");
  const historyBodyChrome = $("dep-history-body");
  const jobsPane = $("dep-pane-jobs");
  const rolloutPane = $("dep-pane-rollout");
  const historyPane = $("dep-pane-history");
  /** Filled after catalog caches are created. */
  let syncDepEmpty = () => {};

  const { show: showTab } = bindTabs({
    root: $("app"),
    tabAttr: "dep-tab",
    paneAttr: "dep-pane",
    onChange: (tab) => {
      activeTab = tab;
      const q = $("dep-q");
      if (q) {
        q.placeholder =
          tab === "jobs"
            ? "Search job, status"
            : tab === "history"
              ? "Search status, job, source, run"
              : "Search job, worker, status, version";
      }
      syncDepEmpty();
    },
  });

  const hashStatusBadge = (rollout) => {
    const r = String(rollout || "");
    if (r === "promoted") return `<span class="badge ok">${esc(r)}</span>`;
    if (r === "new" || r === "restart" || r === "disabled_restart") return `<span class="badge warn">${esc(r)}</span>`;
    if (r === "health_failed" || r === "removed" || r === "disabled") return `<span class="badge warn">${esc(r)}</span>`;
    return `<span class="badge">${esc(r || "—")}</span>`;
  };

  const historyStatusBadge = (status) => {
    const s = String(status || "");
    if (s === "succeeded") return `<span class="badge ok">${esc(s)}</span>`;
    if (s === "failed" || s === "cancelled") return `<span class="badge warn">${esc(s)}</span>`;
    return `<span class="badge">${esc(s || "—")}</span>`;
  };

  const outcomeBadge = (outcome) => {
    const o = String(outcome || "");
    if (o === "deployed") return `<span class="badge accent">${esc(o)}</span>`;
    if (o === "failed" || o === "aborted") return `<span class="badge warn">${esc(o)}</span>`;
    return `<span class="badge">${esc(o || "—")}</span>`;
  };

  const summarizeStatuses = (statuses) => {
    const uniq = [...new Set(statuses.filter(Boolean))];
    if (!uniq.length) return "—";
    if (uniq.length === 1) return hashStatusBadge(uniq[0]);
    return uniq.map((s) => hashStatusBadge(s)).join(" ");
  };

  const indexDep = (list) =>
    indexSearch(list, (r) =>
      `${r.job || ""} ${r.worker_ip || ""} ${r.rollout || ""} ${r.applied_version || ""} ${r.version || ""} ${r.disabled ? "disabled" : ""} ${r.removed ? "removed" : ""}`.toLowerCase()
    );

  const indexHistory = (list) =>
    indexSearch(list, (r) => {
      const jobs = Array.isArray(r.jobs)
        ? r.jobs.map((j) => `${j.job || ""} ${j.outcome || ""} ${j.reason || ""} ${j.version || ""}`).join(" ")
        : "";
      return `${r.status || ""} ${r.generation || ""} ${r.run_id || ""} ${r.source_revision || ""} ${r.source_revision_label || ""} ${r.jobs_filter || ""} ${r.changed ? "changed" : ""} ${jobs}`.toLowerCase();
    });

  /** Aggregate jobs once per filter change; pagers reuse the snapshot. */
  let filteredCache = [];
  let jobNames = [];
  let byJob = new Map();
  let cache = indexDep(rows);
  let historyCache = indexHistory(Array.isArray(historyRows) ? historyRows : []);
  let filteredHistory = [];

  syncDepEmpty = () => {
    const catalogEmpty = !cache.length;
    const histEmpty = !historyCache.length;
    const hideToolbar = activeTab === "history" ? histEmpty : catalogEmpty;
    toolbar.classList.toggle("is-empty-hidden", hideToolbar);

    const setPane = (pane, emptyEl, bodyEl, isEmpty, html) => {
      pane.classList.toggle("is-teach-empty", isEmpty);
      emptyEl.classList.toggle("hidden", !isEmpty);
      bodyEl.classList.toggle("is-empty-hidden", isEmpty);
      if (isEmpty) emptyEl.innerHTML = html;
    };

    setPane(
      jobsPane,
      jobsEmpty,
      jobsBodyChrome,
      catalogEmpty,
      emptyStateHtml({
        title: "No jobs to operate",
        body: "After build and deploy, jobs show here for start, stop, restart, and health checks.",
        actions: [
          { label: "Go to Home", href: `#/buckets/${id}/overview`, primary: true },
          { label: "Jobs catalog", href: `#/buckets/${id}/jobs` },
        ],
      })
    );
    setPane(
      rolloutPane,
      rolloutEmpty,
      rolloutBodyChrome,
      catalogEmpty,
      emptyStateHtml({
        title: "No deployments yet",
        body: "Build jobs and workers first, then Deploy from the toolbar. Allocations appear after a successful deploy.",
        actions: [
          { label: "Go to Home", href: `#/buckets/${id}/overview`, primary: true },
          { label: "Workers", href: `#/buckets/${id}/workers` },
        ],
      })
    );
    setPane(
      historyPane,
      historyEmpty,
      historyBodyChrome,
      histEmpty,
      emptyStateHtml({
        title: "No deploy history yet",
        body: "History appears after Deploy completes. Use Build then Deploy from the toolbar.",
        actions: [{ label: "Go to Home", href: `#/buckets/${id}/overview`, primary: true }],
      })
    );
  };

  const recomputeFilter = (list) => {
    filteredCache = filterIndexed(Array.isArray(list) ? list : [], $("dep-q")?.value);
    byJob = new Map();
    for (const r of filteredCache) {
      const name = r.job;
      if (!name) continue;
      let entry = byJob.get(name);
      if (!entry) {
        entry = {
          workers: new Set(),
          statuses: [],
        };
        byJob.set(name, entry);
      }
      if (r.worker_ip) entry.workers.add(r.worker_ip);
      entry.statuses.push(r.rollout);
    }
    jobNames = [...byJob.keys()].sort();
  };

  const recomputeHistoryFilter = (list) => {
    filteredHistory = filterIndexed(Array.isArray(list) ? list : [], $("dep-q")?.value);
  };

  const jobActionButtons = (name, worker = "") => {
    const wAttr = worker ? ` data-worker="${esc(worker)}"` : "";
    return `
      <span class="btn-split">
        <button type="button" class="btn btn-sm" data-job-control-menu aria-expanded="false" aria-haspopup="menu">Job Control</button>
        <button type="button" class="btn btn-sm btn-split-toggle" data-job-control-menu aria-expanded="false" aria-haspopup="menu" aria-label="More job control options">▾</button>
        <div class="btn-split-menu hidden" role="menu">
          <button type="button" role="menuitem" data-a="start" data-job="${esc(name)}"${wAttr}>Start</button>
          <button type="button" role="menuitem" data-a="stop" data-job="${esc(name)}"${wAttr}>Stop</button>
          <button type="button" role="menuitem" data-a="stop" data-forget data-job="${esc(name)}"${wAttr}>Stop (forget)</button>
          <button type="button" role="menuitem" data-a="restart" data-job="${esc(name)}"${wAttr}>Restart</button>
          <button type="button" role="menuitem" data-a="status" data-job="${esc(name)}"${wAttr}>Status</button>
        </div>
      </span>
      ${observeEnabled ? `<span class="btn-split">
        <button type="button" class="btn btn-sm" data-health data-job="${esc(name)}"${wAttr}>Health</button>
        <button type="button" class="btn btn-sm btn-split-toggle" data-health-menu aria-expanded="false" aria-haspopup="menu" aria-label="More health check options">▾</button>
        <div class="btn-split-menu hidden" role="menu">
          <button type="button" role="menuitem" data-health data-verbose data-job="${esc(name)}"${wAttr}>Health (verbose)</button>
        </div>
      </span>` : ""}`;
  };

  const allocRowHtml = ({
    jobCell,
    workerCell,
    status,
    cur,
    neu,
    actions,
    rowClass = "",
    attrs = "",
  }) => {
    const cls = rowClass ? ` class="${esc(rowClass)}"` : "";
    return `<tr${cls}${attrs}>
      <td class="col-dep-job">${jobCell}</td>
      <td class="mono col-dep-worker">${workerCell}</td>
      <td class="col-dep-status">${status}</td>
      <td class="mono col-dep-cur">${cur}</td>
      <td class="mono col-dep-new">${neu}</td>
      <td class="col-actions">${actions}</td>
    </tr>`;
  };

  const versionCell = (v) => {
    const text = v || "—";
    return `<span class="cell-clip" title="${esc(text === "—" ? "" : text)}">${esc(text)}</span>`;
  };

  const allocJobNameHtml = (name) => {
    const label = name || "—";
    return `<span class="mono dep-alloc-job-name" title="${esc(label === "—" ? "" : label)}">${esc(label)}</span>`;
  };

  const singleAllocRowHtml = (r) => {
    const job = r.job || "—";
    const worker = r.worker_ip || "—";
    return allocRowHtml({
      jobCell: `<span class="dep-alloc-job">
        <span class="dep-alloc-job-spacer" aria-hidden="true"></span>
        ${allocJobNameHtml(job)}
      </span>`,
      workerCell: `<span class="cell-clip" title="${esc(worker === "—" ? "" : worker)}">${esc(worker)}</span>`,
      status: hashStatusBadge(r.rollout),
      cur: versionCell(r.applied_version),
      neu: versionCell(r.version),
      actions: jobActionButtons(r.job || "", r.worker_ip || ""),
    });
  };

  const groupAllocRowsHtml = (group) => {
    const items = group.allocations;
    if (items.length === 1) return singleAllocRowHtml(items[0]);

    const gid = group.name;
    const expanded = expandedAllocGroups.has(gid);
    const parent = allocRowHtml({
      jobCell: `<button type="button" class="dep-alloc-job dep-alloc-group-toggle" aria-expanded="${expanded ? "true" : "false"}" data-dep-alloc-group="${esc(gid)}" aria-label="${expanded ? "Collapse" : "Expand"} ${esc(group.name)}, ${items.length} allocations">
        <span class="dep-alloc-group-chevron" aria-hidden="true"></span>
        ${allocJobNameHtml(group.name)}
        <span class="dep-alloc-group-count badge">${items.length}</span>
      </button>`,
      workerCell: `<span class="muted">${items.length} workers</span>`,
      status: summarizeStatuses(group.statuses),
      cur: `<span class="muted">—</span>`,
      neu: `<span class="muted">—</span>`,
      actions: jobActionButtons(group.name),
      rowClass: "dep-alloc-group-parent",
    });

    const children = items
      .map((r) => {
        const worker = r.worker_ip || "—";
        return allocRowHtml({
          jobCell: `<span class="muted">—</span>`,
          workerCell: `<span class="cell-clip" title="${esc(worker === "—" ? "" : worker)}">${esc(worker)}</span>`,
          status: hashStatusBadge(r.rollout),
          cur: versionCell(r.applied_version),
          neu: versionCell(r.version),
          actions: jobActionButtons(r.job || group.name, r.worker_ip || ""),
          rowClass: "dep-alloc-child",
          attrs: ` data-dep-alloc-group-child="${esc(gid)}"${expanded ? "" : " hidden"}`,
        });
      })
      .join("");

    return parent + children;
  };

  const paintRollout = () => {
    const tbody = $("dep-body");
    if (!tbody) return;
    syncDepEmpty();
    if (!cache.length) {
      rolloutPager.paintControls("rows", { total: 0, page: 0, pages: 1, items: [] });
      return;
    }
    const groups = groupAllocationsByJob(filteredCache);
    const sliced = rolloutPager.slice(groups);
    if (!sliced.total) {
      tbody.innerHTML = `<tr><td colspan="6" class="muted">No deployments match.</td></tr>`;
    } else {
      tbody.innerHTML = sliced.items.map((g) => groupAllocRowsHtml(g)).join("");
      bindAllocGroupToggles(tbody);
    }
    rolloutPager.paintControls("rows", sliced);
  };

  const paintJobs = () => {
    const jobsBody = $("dep-jobs-body-rows");
    if (!jobsBody) return;
    syncDepEmpty();
    if (!cache.length) {
      jobsPager.paintControls("jobs", { total: 0, page: 0, pages: 1, items: [] });
      return;
    }
    const sliced = jobsPager.slice(jobNames);
    if (!sliced.total) {
      jobsBody.innerHTML = `<tr><td colspan="4" class="muted">No jobs match.</td></tr>`;
    } else {
      jobsBody.innerHTML = sliced.items
        .map((name) => {
          const entry = byJob.get(name);
          return `<tr>
          <td class="col-dep-job"><span class="cell-clip" title="${esc(name)}"><strong>${esc(name)}</strong></span></td>
          <td class="mono col-dep-workers">${esc(entry.workers.size)}</td>
          <td class="col-dep-status">${summarizeStatuses(entry.statuses)}</td>
          <td class="col-actions">${jobActionButtons(name)}</td></tr>`;
        })
        .join("");
    }
    jobsPager.paintControls("jobs", sliced);
  };

  const paintHistory = () => {
    const tbody = $("dep-history-body-rows");
    if (!tbody) return;
    syncDepEmpty();
    const sliced = historyPager.slice(filteredHistory);
    if (!historyCache.length) {
      historyPager.paintControls("deploys", sliced);
      return;
    }
    if (!sliced.total) {
      tbody.innerHTML = `<tr><td colspan="6" class="muted">No history matches.</td></tr>`;
      historyPager.paintControls("deploys", sliced);
      return;
    }
    const html = [];
    for (const r of sliced.items) {
      const runId = r.run_id || "";
      const open = expandedHistory.has(runId);
      const jobs = Array.isArray(r.jobs) ? r.jobs : [];
      const jobCount = jobs.length;
      const src = String(r.source_revision || "").trim();
      const srcLabel = String(r.source_revision_label || "").trim();
      const srcCell = !src
        ? "—"
        : srcLabel
          ? `${esc(src)} (${esc(srcLabel)})`
          : esc(src);
      html.push(`<tr data-history-run="${esc(runId)}">
        <td class="mono col-dep-when"><span class="dep-history-when"><button type="button" class="dep-history-toggle" data-history-toggle="${esc(runId)}" aria-expanded="${open ? "true" : "false"}" aria-label="${open ? "Collapse" : "Expand"} job outcomes"><span class="dep-history-chevron" aria-hidden="true"></span></button>${whenHtml(r.ended_at)}</span></td>
        <td class="mono col-dep-seq">${esc(String(r.generation ?? "—"))}</td>
        <td class="col-dep-status">${historyStatusBadge(r.status)}</td>
        <td class="col-dep-changed">${r.changed ? '<span class="badge ok">yes</span>' : '<span class="badge">no</span>'}</td>
        <td class="mono col-dep-src"><span class="cell-clip">${srcCell}</span></td>
        <td class="col-dep-jobs">${esc(String(jobCount))} job${jobCount === 1 ? "" : "s"}${r.jobs_filter ? ` <span class="muted">(filter: ${esc(r.jobs_filter)})</span>` : ""}</td>
      </tr>`);
      if (open) {
        if (!jobs.length) {
          html.push(`<tr class="dep-history-detail"><td colspan="6" class="muted">No job outcomes.</td></tr>`);
        } else {
          for (const j of jobs) {
            const outcome = String(j.outcome || "");
            const rowClass =
              outcome === "deployed"
                ? "dep-history-detail is-deployed"
                : outcome === "failed" || outcome === "aborted"
                  ? "dep-history-detail is-failed"
                  : "dep-history-detail is-skipped";
            const reasonText = String(j.reason || "").trim();
            const reason = reasonText
              ? `<span class="dep-history-reason" title="${esc(reasonText)}">(${esc(reasonText)})</span>`
              : "";
            const jobName =
              outcome === "deployed"
                ? `<strong>${esc(j.job || "—")}</strong>`
                : `<span class="muted">${esc(j.job || "—")}</span>`;
            html.push(`<tr class="${rowClass}">
              <td colspan="2" class="col-dep-job"><span class="cell-clip" title="${esc(j.job || "")}">${jobName}</span></td>
              <td class="col-dep-status">${outcomeBadge(outcome)}${reason}</td>
              <td class="col-dep-changed muted">—</td>
              <td class="mono col-dep-src"><span class="cell-clip" title="${esc(j.version || "")}">${esc(j.version || "—")}</span></td>
              <td class="mono col-dep-jobs">${esc(String(j.deployment_order ?? "—"))}</td>
            </tr>`);
          }
        }
      }
    }
    tbody.innerHTML = html.join("");
    tbody.onclick = (ev) => {
      const btn = ev.target.closest("[data-history-toggle]");
      if (!btn) return;
      const runId = btn.getAttribute("data-history-toggle");
      if (!runId) return;
      if (expandedHistory.has(runId)) expandedHistory.delete(runId);
      else expandedHistory.add(runId);
      paintHistory();
    };
    historyPager.paintControls("deploys", sliced);
  };

  const paint = (list) => {
    recomputeFilter(list);
    paintJobs();
    paintRollout();
  };

  const paintAll = () => {
    paint(cache);
    recomputeHistoryFilter(historyCache);
    paintHistory();
  };

  const reloadDeployments = async () => {
    const [next, nextHistory, nextSchedule] = await Promise.all([
      api(`/api/buckets/${id}/cat/deployments`).catch(() => []),
      api(`/api/buckets/${id}/deploy-history`).catch(() => []),
      api(`/api/buckets/${id}/deploy-schedule`).catch(() => null),
    ]);
    const scheduleHtml = deployScheduleLine(nextSchedule);
    const existing = $("deploy-schedule-status");
    if (scheduleHtml) {
      if (existing) existing.outerHTML = scheduleHtml;
      else document.querySelector("#app .page-head .lead")?.insertAdjacentHTML("afterend", scheduleHtml);
    } else {
      existing?.remove();
    }
    cache = indexDep(Array.isArray(next) ? next : []);
    historyCache = indexHistory(Array.isArray(nextHistory) ? nextHistory : []);
    jobsPager.reset();
    rolloutPager.reset();
    historyPager.reset();
    paintAll();
    await resumeActiveRun(id);
  };
  state.deploymentsReload = reloadDeployments;

  // Event delegation — bind once, not on every paint.
  const onJobActionClick = async (ev) => {
    const b = ev.target.closest("[data-a], [data-health]");
    if (!b) return;
    const name = b.dataset.job;
    if (!name) return;
    const worker = (b.dataset.worker || "").trim();
    const menuRoot = b.closest(".btn-menu, .btn-split");
    if (menuRoot) {
      menuRoot.querySelector(".btn-split-menu")?.classList.add("hidden");
      menuRoot.querySelector("[aria-haspopup='menu']")?.setAttribute("aria-expanded", "false");
    }
    const scopeLabel = worker ? `${name} @ ${worker}` : name;
    try {
      if (b.hasAttribute("data-health")) {
        const body = { jobs: name };
        if (b.hasAttribute("data-verbose")) body.verbose = true;
        await runAction({
          bucketId: id,
          label: "Health",
          exclusive: false,
          startedMessage: body.verbose ? `Health ${name} (verbose) started` : `Health ${name} started`,
          request: () =>
            api(`/api/buckets/${id}/health_check`, {
              method: "POST",
              body: JSON.stringify(body),
            }),
        });
        return;
      }
      const action = b.dataset.a;
      const forget = b.hasAttribute("data-forget");
      if (forget) {
        const where = worker ? `${name} on ${worker}` : name;
        const ok = confirm(
          `Stop ${where} and forget promoted state? Next deploy skips pre-batch health.`
        );
        if (!ok) return;
      }
      const body = {};
      if (forget) body.forget = true;
      if (worker) body.allocations = worker;
      await runAction({
        bucketId: id,
        label: forget ? "Stop (forget)" : `Job ${action}`,
        startedMessage: forget ? `stop --forget ${scopeLabel} started` : `${action} ${scopeLabel} started`,
        request: () =>
          api(`/api/buckets/${id}/jobs/${encodeURIComponent(name)}/${action}`, {
            method: "POST",
            body: JSON.stringify(body),
          }),
      });
    } catch {
      /* reported by runAction */
    }
  };
  $("dep-jobs-body-rows").onclick = onJobActionClick;
  $("dep-body").onclick = onJobActionClick;

  paintAll();
  jobsPager.bind(paintJobs);
  rolloutPager.bind(paintRollout);
  historyPager.bind(paintHistory);
  showTab(activeTab);

  $("btn-dep-reload").onclick = () => reloadDeployments().catch((e) => toast(e.message, "err"));
  $("dep-q").oninput = debounce(() => {
    jobsPager.reset();
    rolloutPager.reset();
    historyPager.reset();
    paintAll();
  });
  $("app").querySelectorAll("[data-act]").forEach((b) => {
    b.onclick = () => {
      const menuRoot = b.closest(".btn-split, .btn-menu");
      if (menuRoot) {
        menuRoot.querySelector(".btn-split-menu")?.classList.add("hidden");
        menuRoot.querySelector("[aria-haspopup='menu']")?.setAttribute("aria-expanded", "false");
      }
      startShip(b.dataset.act, {
        verbose: b.hasAttribute("data-verbose"),
        force: b.hasAttribute("data-force"),
      });
    };
  });
}
