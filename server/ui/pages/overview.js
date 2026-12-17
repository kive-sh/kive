// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { api } from "../api.js";
import {
  bindBucketLogsFollow,
  cancelCurrentRun,
  clearLiveLogs,
  copyLiveLogs,
  loadRunHistory,
  pollRun,
  setActivityCancelEnabled,
  syncBucketLogsFromLive,
  syncOverviewActivityVisibility,
} from "../logs.js";
import { syncShipBusy } from "../ship-busy.js";
import { startShip } from "../shell.js";
import { state } from "../state.js";
import { $, emptyStateHtml, esc, opLabel, toast, whenHtml } from "../ui-kit.js";

export async function renderOverview() {
  const id = state.bucket.id;
  const base = `#/buckets/${id}`;
  const [info, runs] = await Promise.all([
    api(`/api/buckets/${id}/info`).catch(() => null),
    api(`/api/buckets/${id}/runs`).catch(() => []),
  ]);
  const runList = Array.isArray(runs)
    ? runs.slice().sort((a, b) => String(b.started_at || "").localeCompare(String(a.started_at || "")))
    : [];
  const observeEnabled = state.bucket?.features?.observe === true;
  $("app").innerHTML = `
    <h1>${esc(state.bucket.project)} <span class="muted">/</span> ${esc(state.bucket.name)}</h1>
    <p class="lead mono" id="overview-bucket-meta">${esc(id)} <span class="muted">(generation <span id="overview-generation">${esc(info?.generation ?? state.bucket?.generation ?? "—")}</span>)</span></p>
    <div class="stat-row" id="overview-stats">
      <a class="stat" href="${esc(base)}/workers" data-link>
        <div class="n" data-metric="workers">${esc(info?.workers ?? "—")}</div>
        <div class="l">Workers</div>
      </a>
      <a class="stat" href="${esc(base)}/deployments" data-link>
        <div class="n" data-metric="deployments">${esc(info?.deployments ?? "—")}</div>
        <div class="l">Deployments</div>
      </a>
      <a class="stat" href="${esc(base)}/jobs" data-link>
        <div class="n" data-metric="jobs">${esc(info?.jobs ?? "—")}</div>
        <div class="l">Jobs</div>
      </a>
      <a class="stat" href="${esc(base)}/allocations" data-link>
        <div class="n" data-metric="allocations">${esc(info?.allocations ?? "—")}</div>
        <div class="l">Placements</div>
      </a>
    </div>
    <div class="hero-actions">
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
    <div id="overview-empty" class="empty-host${runList.length ? " hidden" : ""}">${emptyStateHtml({
      title: "Ready for the first run",
      body: `Push source into this bucket, then use <strong>Build</strong> above to populate workers and jobs. After that, <strong>Deploy</strong> to place work on the fleet.`,
    })}</div>
    <div class="panel bucket-logs-panel">
      <div class="panel-head">
        <div>
          <h2 class="flush">Activity</h2>
          <span class="muted" id="bucket-logs-label"></span>
        </div>
        <div class="row-gap">
          <button type="button" class="btn btn-ghost btn-sm" id="btn-bucket-logs-cancel" disabled>Cancel</button>
          <button type="button" class="btn btn-ghost btn-sm" id="btn-bucket-logs-follow" aria-pressed="true" title="Pause auto-scroll">Pause</button>
          <button type="button" class="btn btn-ghost btn-sm" id="btn-bucket-logs-copy">Copy</button>
          <button type="button" class="btn btn-ghost btn-sm" id="btn-bucket-logs-clear">Clear</button>
        </div>
      </div>
      <pre id="bucket-logs" class="logs-body bucket-logs" role="region" tabindex="0" aria-label="Activity log output"></pre>
    </div>
    <div class="panel">
      <div class="panel-head">
        <h2 class="flush">Log</h2>
        <div class="row-gap">
          <button type="button" class="btn btn-ghost btn-sm" id="btn-bucket-runs-refresh">Refresh</button>
          <a
            class="btn btn-ghost btn-sm btn-icon"
            href="${esc(base)}/calendar"
            data-link
            aria-label="Calendar"
            title="Calendar"
          >
            <svg class="btn-icon-svg" width="16" height="16" viewBox="0 0 16 16" aria-hidden="true" focusable="false">
              <path fill="currentColor" d="M5 1.25a.75.75 0 0 1 .75.75v.5h4.5V2a.75.75 0 0 1 1.5 0v.5H13a1.75 1.75 0 0 1 1.75 1.75V13A1.75 1.75 0 0 1 13 14.75H3A1.75 1.75 0 0 1 1.25 13V4.25A1.75 1.75 0 0 1 3 2.5h1.25V2A.75.75 0 0 1 5 1.25Zm8 4.25H3v7.25c0 .138.112.25.25.25h9.5a.25.25 0 0 0 .25-.25V5.5ZM3 4h10V4.25a.25.25 0 0 0-.25.25H3.25A.25.25 0 0 0 3 4.25V4Z"/>
            </svg>
          </a>
        </div>
      </div>
      <p class="muted section-note">Recent runs. Click a row for Activity.</p>
      <div id="bucket-runs-list" class="bucket-runs-list"></div>
      <div class="bucket-runs-pager" id="bucket-runs-pager">
        <button type="button" class="btn btn-ghost btn-sm" id="btn-runs-prev">Previous</button>
        <span class="muted" id="bucket-runs-page-label"></span>
        <button type="button" class="btn btn-ghost btn-sm" id="btn-runs-next">Next</button>
      </div>
    </div>
  `;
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
  $("btn-bucket-logs-clear").onclick = clearLiveLogs;
  $("btn-bucket-logs-copy").onclick = () => copyLiveLogs();
  $("btn-bucket-logs-cancel").onclick = () => cancelCurrentRun();
  bindBucketLogsFollow();
  syncOverviewActivityVisibility();
  setActivityCancelEnabled(!!(state.runActive && state.runBucketId === id));
  syncShipBusy();

  const pageSize = 5;
  let runsCache = runList;
  let runsPage = 0;

  const paintRunsPage = () => {
    const box = $("bucket-runs-list");
    const pager = $("bucket-runs-pager");
    const total = runsCache.length;
    const pages = Math.max(1, Math.ceil(total / pageSize));
    if (runsPage >= pages) runsPage = pages - 1;
    if (runsPage < 0) runsPage = 0;
    const start = runsPage * pageSize;
    const pageItems = runsCache.slice(start, start + pageSize);

    if (!total) {
      box.innerHTML = `<div class="muted">No runs yet — Build starts the first entry here.</div>`;
      pager.classList.add("hidden");
      return;
    }
    pager.classList.remove("hidden");
    $("bucket-runs-page-label").textContent = `Page ${runsPage + 1} of ${pages} · ${total} runs`;
    $("btn-runs-prev").disabled = runsPage <= 0;
    $("btn-runs-next").disabled = runsPage >= pages - 1;

    box.innerHTML = "";
    for (const r of pageItems) {
      const row = document.createElement("div");
      row.className = "bucket-run-row";
      const st = r.status || "—";
      const badge = st === "succeeded" ? "ok" : st === "failed" || st === "cancelled" ? "warn" : "";
      const audit = Array.isArray(r.audit) ? r.audit.filter(Boolean) : [];
      const auditPreview = audit.slice(0, 3);
      const more = audit.length > auditPreview.length ? audit.length - auditPreview.length : 0;
      const runId = String(r.id || "");
      const shortId = runId ? runId.slice(0, 8) : "—";
      const op = r.op || "—";
      const actor = String(r.initiated_by || "").trim();
      const actorHtml = actor ? `<span class="mono muted bucket-run-actor">by ${esc(actor)}</span>` : "";
      const auditHtml = auditPreview.length
        ? `<div class="bucket-run-audit mono">${auditPreview.map((line) => `<div>${esc(line)}</div>`).join("")}${
            more ? `<div class="bucket-run-more">+${more} more</div>` : ""
          }</div>`
        : `<div class="bucket-run-audit mono muted">${esc(r.error || "—")}</div>`;
      row.innerHTML = `
        <button type="button" class="bucket-run-open">
          <div class="bucket-run-line1">
            <span class="bucket-run-title">
              <strong title="${esc(op)}">${esc(opLabel(op))}</strong>
              <span class="mono muted bucket-run-id" title="${esc(runId)}">${esc(shortId)}</span>
            </span>
            <span class="bucket-run-meta">
              ${actorHtml}
              <span class="badge ${badge}">${esc(st)}</span>
            </span>
          </div>
          ${auditHtml}
        </button>
        ${whenHtml(r.started_at, { className: "mono muted bucket-run-when" })}`;
      row.querySelector(".bucket-run-open").onclick = () => {
        if (!r.id) return;
        if (r.status === "running") pollRun(id, r.id, r.op);
        else loadRunHistory(id, r.id, { pin: true });
      };
      box.appendChild(row);
    }
  };

  const applyRuns = (next, resetPage = false) => {
    runsCache = Array.isArray(next)
      ? next.slice().sort((a, b) => String(b.started_at || "").localeCompare(String(a.started_at || "")))
      : [];
    if (resetPage) runsPage = 0;
    $("overview-empty")?.classList.toggle("hidden", runsCache.length > 0);
    paintRunsPage();
  };

  const loadRuns = async (resetPage = false) => {
    const next = await api(`/api/buckets/${id}/runs`);
    applyRuns(next, resetPage);
  };

  state.refreshBucketRuns = async (preloaded, opts = {}) => {
    const resetPage = !!opts.resetPage;
    if (Array.isArray(preloaded)) {
      applyRuns(preloaded, resetPage);
      return;
    }
    await loadRuns(resetPage);
  };

  paintRunsPage();
  $("btn-runs-prev").onclick = () => {
    runsPage -= 1;
    paintRunsPage();
  };
  $("btn-runs-next").onclick = () => {
    runsPage += 1;
    paintRunsPage();
  };
  const attachNewestRunning = () => {
    const running = runsCache.find((r) => r?.status === "running" && r.op !== "health_check");
    if (!running?.id) return false;
    if (state.runActive && state.runBucketId === id && state.runId === running.id) {
      syncBucketLogsFromLive();
      setActivityCancelEnabled(true);
      return true;
    }
    pollRun(id, running.id, running.op);
    return true;
  };

  $("btn-bucket-runs-refresh").onclick = async () => {
    try {
      await loadRuns(true);
      attachNewestRunning();
    } catch (e) {
      toast(e.message, "err");
    }
  };

  const latest = runsCache.find((r) => r?.id && r.op !== "health_check");
  if (!attachNewestRunning()) {
    if (latest?.id) {
      loadRunHistory(id, latest.id);
    } else {
      syncBucketLogsFromLive();
    }
  }
}
