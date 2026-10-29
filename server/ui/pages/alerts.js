// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { api } from "../api.js";
import { statsRowHtml, updateStats } from "../observe-stats.js";
import { setFiringAlertCount } from "../shell.js";
import { state } from "../state.js";
import {
  $,
  bindEmptyActions,
  createPager,
  debounce,
  emptyStateHtml,
  esc,
  pagerHtml,
  toast,
  toolbarHtml,
  whenHtml,
} from "../ui-kit.js";

const ALERTS_POLL_MS = 15_000;

function alertsTab(href, label, active) {
  return `<a href="${esc(href)}" class="tab${active ? " active" : ""}" data-link role="tab" aria-selected="${active ? "true" : "false"}"${active ? ` aria-current="page"` : ""}>${esc(label)}</a>`;
}

/** Alerts page head + Alerts | Runbooks hash tabs. */
export function alertsChromeHtml({ panel = "alerts" } = {}) {
  const id = state.bucket?.id || "";
  const base = `#/buckets/${id}/alerts`;
  const active = !panel || panel === "alerts" ? "alerts" : panel;
  return `
    <div class="page-head">
      <div>
        <h1>Alerts</h1>
        <p class="lead">Firing and pending alerts from Prometheus, with runbooks from the catalog.</p>
      </div>
    </div>
    <div class="tabs" role="tablist" aria-label="Alerts">
      ${alertsTab(base, "Alerts", active === "alerts")}
      ${alertsTab(`${base}/history`, "History", active === "history")}
      ${alertsTab(`${base}/analytics`, "Analytics", active === "analytics")}
      ${alertsTab(`${base}/runbooks`, "Runbooks", active === "runbooks")}
    </div>`;
}

function annotationText(annotations) {
  if (!annotations || typeof annotations !== "object") return "";
  return String(annotations.summary || annotations.description || "").trim();
}

function stateBadge(alertState) {
  const s = String(alertState || "").toLowerCase();
  if (s === "firing") return `<span class="badge err">firing</span>`;
  if (s === "pending") return `<span class="badge warn">pending</span>`;
  return `<span class="badge">${esc(s || "—")}</span>`;
}

function runbookHref(job, slug) {
  const id = state.bucket?.id || "";
  const base = `#/buckets/${id}/alerts/runbooks`;
  const j = String(job || "").trim();
  const s = String(slug || "").trim();
  if (j && s) return `${base}/${encodeURIComponent(j)}/${encodeURIComponent(s)}`;
  if (j) return `${base}/${encodeURIComponent(j)}`;
  return base;
}

/** Resolve catalog job for a runbook slug using alert labels when possible. */
function resolveRunbookJob(slug, labels, catalog) {
  const bySlug = catalog.filter((e) => e.slug === slug);
  if (!bySlug.length) return "";
  const candidates = [
    String(labels?.kive_job || "").trim(),
    String(labels?.job || "").trim(),
  ].filter(Boolean);
  for (const job of candidates) {
    if (bySlug.some((e) => e.job === job)) return job;
  }
  if (bySlug.length === 1) return bySlug[0].job;
  return "";
}

function runbookLinkHtml(slug, job) {
  if (!slug) return `<span class="muted">—</span>`;
  const href = runbookHref(job, slug);
  // Show slug; full job/slug lives in the tooltip.
  const title = job
    ? `${job}/${slug}`
    : "Multiple jobs match this runbook; open the index to choose";
  return `<a href="${esc(href)}" class="mono alerts-runbook-link" data-link title="${esc(title)}">${esc(slug)}</a>`;
}

function alertLabels(a) {
  return a?.labels && typeof a.labels === "object" ? a.labels : {};
}

function alertAnnotations(a) {
  return a?.annotations && typeof a.annotations === "object" ? a.annotations : {};
}

function alertName(a) {
  const labels = alertLabels(a);
  return String(a?.name || labels.alertname || "—").trim() || "—";
}

/** Raw container identity from alert labels, if any. */
function rawContainerLabel(labels) {
  for (const key of ["container_id", "container", "container_name", "pod"]) {
    const v = String(labels?.[key] || "").trim();
    if (v) return v;
  }
  return "";
}

/** Shorten cgroup-style ids: /docker/name → name, k8s/ns/pod → pod. */
function shortContainerLabel(containerId) {
  if (!containerId) return "";
  const id = String(containerId);
  if (id.startsWith("k8s/")) {
    const parts = id.split("/");
    return parts.length >= 3 ? parts[parts.length - 1] : id;
  }
  if (id.startsWith("/docker/")) return id.slice(8);
  const parts = id.split("/").filter(Boolean);
  return parts.length ? parts[parts.length - 1] : id;
}

function hostLabel(labels, annotations) {
  const instance = String(labels?.instance || "").trim();
  if (instance) return instance;
  const node = String(labels?.node || "").trim();
  if (node) return node;
  return annotationText(annotations);
}

/** Container (if present) plus host; otherwise instance, node, or summary. */
function instanceLabel(labels, annotations) {
  const host = hostLabel(labels, annotations);
  const short = shortContainerLabel(rawContainerLabel(labels));
  if (short && host) return `${short} (${host})`;
  if (short) return short;
  return host;
}

function childSummaryTitle(labels, annotations) {
  const raw = rawContainerLabel(labels);
  if (raw) return raw;
  return instanceLabel(labels, annotations);
}

function stateRank(alertState) {
  const s = String(alertState || "").toLowerCase();
  if (s === "firing") return 0;
  if (s === "pending") return 1;
  return 2;
}

function severityRank(severity) {
  const s = String(severity || "").toLowerCase();
  if (s === "critical") return 0;
  if (s === "warning") return 1;
  if (s === "info") return 2;
  if (s) return 3;
  return 4;
}

function parseActiveMs(raw) {
  if (!raw) return NaN;
  const ms = new Date(raw).getTime();
  return Number.isNaN(ms) ? NaN : ms;
}

function severityBadge(severity) {
  const s = String(severity || "").trim().toLowerCase();
  if (!s) return `<span class="muted">—</span>`;
  let cls = "badge alerts-sev";
  if (s === "critical") cls += " err";
  else if (s === "warning") cls += " warn";
  else if (s === "info") cls += " ok";
  return `<span class="${cls}">${esc(s)}</span>`;
}

function valueCell(value) {
  return value != null && value !== "" ? esc(String(value)) : `<span class="muted">—</span>`;
}

function summaryCell(text) {
  return text ? esc(text) : `<span class="muted">—</span>`;
}

function activeAtCell(raw) {
  return whenHtml(raw);
}

/** Shared runbook when every alert in the group resolves to the same slug/job. */
function sharedRunbook(items, catalog) {
  let slug = null;
  let job = null;
  for (const a of items) {
    const labels = alertLabels(a);
    const annotations = alertAnnotations(a);
    const s = String(annotations.runbook || "").trim();
    const j = s ? resolveRunbookJob(s, labels, catalog) : "";
    if (slug === null) {
      slug = s;
      job = j;
      continue;
    }
    if (slug !== s || job !== j) return { slug: "", job: "" };
  }
  return { slug: slug || "", job: job || "" };
}

/** Group alerts by alertname; worst state/severity and earliest active_at at group level. */
function groupAlertsByName(alerts) {
  const byName = new Map();
  for (const a of alerts) {
    const name = alertName(a);
    if (!byName.has(name)) byName.set(name, []);
    byName.get(name).push(a);
  }

  const groups = [];
  for (const [name, items] of byName) {
    items.sort((a, b) => {
      const ia = instanceLabel(alertLabels(a), alertAnnotations(a));
      const ib = instanceLabel(alertLabels(b), alertAnnotations(b));
      return ia.localeCompare(ib);
    });

    let state = "";
    let bestState = Infinity;
    let severity = "";
    let bestSev = Infinity;
    let earliestActiveAt = "";
    let earliestMs = Infinity;
    const summaries = [];
    const identities = [];

    for (const a of items) {
      const labels = alertLabels(a);
      const annotations = alertAnnotations(a);
      const sr = stateRank(a?.state);
      if (sr < bestState) {
        bestState = sr;
        state = a?.state;
      }
      const sev = String(labels.severity || "").trim();
      const svr = severityRank(sev);
      if (sev && svr < bestSev) {
        bestSev = svr;
        severity = sev;
      }
      const ms = parseActiveMs(a?.active_at);
      if (!Number.isNaN(ms) && ms < earliestMs) {
        earliestMs = ms;
        earliestActiveAt = a.active_at;
      }
      const summary = annotationText(annotations);
      if (summary) summaries.push(summary);
      const identity = instanceLabel(labels, annotations);
      if (identity) identities.push(identity);
    }

    const search = [name, state, severity, ...summaries, ...identities].join(" ").toLowerCase();
    groups.push({ name, alerts: items, state, severity, earliestActiveAt, _q: search });
  }

  groups.sort((a, b) => {
    const sr = stateRank(a.state) - stateRank(b.state);
    if (sr !== 0) return sr;
    return a.name.localeCompare(b.name);
  });
  return groups;
}

function alertMetaHtml(state, severity, runbook) {
  return `<div class="alerts-alert-meta">
      ${stateBadge(state)}
      ${severityBadge(severity)}
      <span class="alerts-runbook">${runbook}</span>
    </div>`;
}

function alertRowHtml({
  state,
  alertCell,
  severity,
  summary,
  runbook,
  activeAt,
  value,
  rowClass = "",
  attrs = "",
}) {
  const cls = rowClass ? ` class="${esc(rowClass)}"` : "";
  return `<tr${cls}${attrs}>
      <td>
        <div class="alerts-alert-cell">
          <div class="alerts-alert-primary">${alertCell}</div>
          ${alertMetaHtml(state, severity, runbook)}
        </div>
      </td>
      <td>${summary}</td>
      <td class="mono">${activeAtCell(activeAt)}</td>
      <td class="mono">${valueCell(value)}</td>
    </tr>`;
}

function singleAlertRowHtml(a, catalog) {
  const labels = alertLabels(a);
  const annotations = alertAnnotations(a);
  const severity = String(labels.severity || "").trim();
  const summary = annotationText(annotations);
  const slug = String(annotations.runbook || "").trim();
  const job = slug ? resolveRunbookJob(slug, labels, catalog) : "";
  return alertRowHtml({
    state: a?.state,
    alertCell: `<span class="mono cell-clip" title="${esc(alertName(a))}">${esc(alertName(a))}</span>`,
    severity,
    summary: `<span class="cell-clip" title="${esc(summary)}">${summaryCell(summary)}</span>`,
    runbook: runbookLinkHtml(slug, job),
    activeAt: a?.active_at,
    value: a?.value,
  });
}

/** Remember which alert-name groups the user expanded (survives soft remounts). */
const expandedAlertGroups = new Set();

function groupRowsHtml(group, catalog) {
  const items = group.alerts;
  if (items.length === 1) return singleAlertRowHtml(items[0], catalog);

  const gid = group.name;
  const expanded = expandedAlertGroups.has(gid);
  const shared = sharedRunbook(items, catalog);
  const parent = alertRowHtml({
    state: group.state,
    alertCell: `<button type="button" class="alerts-group-toggle" aria-expanded="${expanded ? "true" : "false"}" data-alerts-group="${esc(gid)}" aria-label="${expanded ? "Collapse" : "Expand"} ${esc(group.name)}, ${items.length} alerts">
        <span class="alerts-group-chevron" aria-hidden="true"></span>
        <span class="mono">${esc(group.name)}</span>
        <span class="alerts-group-count badge">${items.length}</span>
      </button>`,
    severity: group.severity,
    summary: `<span class="muted">${items.length} instances</span>`,
    runbook: runbookLinkHtml(shared.slug, shared.job),
    activeAt: group.earliestActiveAt,
    value: "",
    rowClass: "alerts-group-parent",
  });

  const children = items
    .map((a) => {
      const labels = alertLabels(a);
      const annotations = alertAnnotations(a);
      const severity = String(labels.severity || "").trim();
      const summary = instanceLabel(labels, annotations);
      const title = childSummaryTitle(labels, annotations);
      const slug = String(annotations.runbook || "").trim();
      const job = slug ? resolveRunbookJob(slug, labels, catalog) : "";
      return alertRowHtml({
        state: a?.state,
        alertCell: `<span class="muted">—</span>`,
        severity,
        summary: `<span class="mono cell-clip" title="${esc(title)}">${summaryCell(summary)}</span>`,
        runbook: runbookLinkHtml(slug, job),
        activeAt: a?.active_at,
        value: a?.value,
        rowClass: "alerts-child",
        attrs: ` data-alerts-group-child="${esc(gid)}"${expanded ? "" : " hidden"}`,
      });
    })
    .join("");

  return parent + children;
}

function bindAlertGroupToggles(root) {
  if (!root) return;
  root.querySelectorAll(".alerts-group-toggle").forEach((btn) => {
    btn.addEventListener("click", (ev) => {
      ev.preventDefault();
      ev.stopPropagation();
      const gid = btn.getAttribute("data-alerts-group");
      if (gid == null || gid === "") return;
      const expanded = btn.getAttribute("aria-expanded") === "true";
      const next = !expanded;
      btn.setAttribute("aria-expanded", next ? "true" : "false");
      if (next) expandedAlertGroups.add(gid);
      else expandedAlertGroups.delete(gid);
      const name = btn.querySelector(".mono")?.textContent || gid;
      const count = btn.querySelector(".alerts-group-count")?.textContent || "";
      btn.setAttribute(
        "aria-label",
        `${next ? "Collapse" : "Expand"} ${name}${count ? `, ${count} alerts` : ""}`,
      );
      root.querySelectorAll("tr.alerts-child").forEach((row) => {
        if (row.getAttribute("data-alerts-group-child") === gid) row.hidden = !next;
      });
    });
  });
}

function countFiring(data) {
  if (!data?.configured || !Array.isArray(data.alerts)) return 0;
  return data.alerts.filter((a) => String(a?.state || "").toLowerCase() === "firing").length;
}

function stopAlertsPoll() {
  if (state.alertsPollTimer != null) {
    clearInterval(state.alertsPollTimer);
    state.alertsPollTimer = null;
  }
}

function groupRunbooks(entries) {
  const byJob = new Map();
  for (const e of entries) {
    const job = String(e?.job || "").trim();
    const slug = String(e?.slug || "").trim();
    if (!job || !slug) continue;
    if (!byJob.has(job)) byJob.set(job, []);
    byJob.get(job).push(slug);
  }
  for (const slugs of byJob.values()) slugs.sort((a, b) => a.localeCompare(b));
  return [...byJob.entries()].sort((a, b) => a[0].localeCompare(b[0]));
}

function runbooksIndexSectionsHtml(entries) {
  const groups = groupRunbooks(entries);
  return groups
    .map(([job, slugs]) => {
      const items = slugs
        .map((slug) => {
          const search = `${job} ${slug}`.toLowerCase();
          return `<li data-search="${esc(search)}"><a href="${esc(runbookHref(job, slug))}" data-link class="mono">${esc(slug)}</a></li>`;
        })
        .join("");
      return `<section class="runbook-group index-group" data-job="${esc(job)}">
        <h2 class="mono">${esc(job)}</h2>
        <ul class="runbook-list">${items}</ul>
      </section>`;
    })
    .join("");
}

function bindRunbookFilter(initialQuery = "") {
  const input = $("runbook-filter");
  const countEl = $("runbook-filter-count");
  if (!input) return;
  const apply = () => {
    const q = (input.value || "").trim().toLowerCase();
    const groups = Array.from(document.querySelectorAll("#runbook-groups .index-group"));
    let visible = 0;
    let total = 0;
    groups.forEach((group) => {
      const items = Array.from(group.querySelectorAll("li[data-search]"));
      let shown = 0;
      items.forEach((li) => {
        total++;
        const hay = li.getAttribute("data-search") || "";
        const match = !q || hay.includes(q);
        li.hidden = !match;
        if (match) {
          shown++;
          visible++;
        }
      });
      group.hidden = shown === 0;
    });
    if (countEl) countEl.textContent = q ? `${visible} of ${total}` : "";
  };
  if (initialQuery) input.value = initialQuery;
  input.addEventListener("input", debounce(apply, 160));
  apply();
  if (initialQuery) {
    const section = Array.from(document.querySelectorAll("#runbook-groups .index-group")).find(
      (el) => el.getAttribute("data-job") === initialQuery,
    );
    section?.scrollIntoView({ block: "nearest" });
  }
}

function runbookDetailHtml(detail) {
  const job = String(detail?.job || "");
  const slug = String(detail?.slug || "");
  const indexHref = runbookHref("", "");
  const jobHref = runbookHref(job, "");
  return `
    <div class="runbook-detail">
      <nav class="runbook-crumbs" aria-label="Runbook">
        <a href="${esc(indexHref)}" data-link>Runbooks</a>
        <span class="runbook-crumb-sep" aria-hidden="true">/</span>
        ${
          job
            ? `<a href="${esc(jobHref)}" data-link class="mono">${esc(job)}</a>`
            : `<span class="mono muted">—</span>`
        }
        <span class="runbook-crumb-sep" aria-hidden="true">/</span>
        <span class="mono runbook-crumb-current" aria-current="page">${esc(slug)}</span>
      </nav>
      <article class="runbook-body">${detail?.html || ""}</article>
    </div>`;
}

function paintRunbooksIndex(root, entries, focusJob = "") {
  const list = Array.isArray(entries) ? entries : [];
  if (!list.length) {
    root.innerHTML = emptyStateHtml({
      title: "No runbooks",
      body: `Add markdown under <span class="mono">_prometheus/runbooks/</span> for a job, then build and push.`,
    });
    return;
  }
  root.innerHTML = `
    <div class="runbooks-browser list-chrome">
      <div class="runbooks-toolbar">
        ${toolbarHtml({
          inputId: "runbook-filter",
          placeholder: "Filter by job or runbook…",
          reloadId: "runbooks-reload",
          label: "Filter runbooks",
        })}
        <span class="muted" id="runbook-filter-count" aria-live="polite"></span>
      </div>
      <div id="runbook-groups">${runbooksIndexSectionsHtml(list)}</div>
    </div>`;
  bindRunbookFilter(focusJob);
}

export async function renderAlerts() {
  stopAlertsPoll();
  state.alertsAbort?.abort();
  state.alertsAbort = new AbortController();
  const abortSignal = state.alertsAbort.signal;
  const id = state.bucket.id;
  const settingsHref = `#/buckets/${id}/settings`;

  $("app").innerHTML =
    alertsChromeHtml({ panel: "alerts" }) +
    `<div id="alerts-empty" class="hidden"></div>
     <div id="alerts-chrome" class="list-chrome">
       ${toolbarHtml({
         inputId: "alerts-filter",
         placeholder: "Filter alert, severity, summary…",
         reloadId: "alerts-reload",
         label: "Filter alerts",
       })}
       <div class="alerts-live panel">
         <div class="table-scroll">
           <table class="data alerts-live-table">
             <thead>
               <tr>
                 <th>Alert</th>
                 <th>Summary</th>
                 <th>Active</th>
                 <th>Value</th>
               </tr>
             </thead>
             <tbody id="alerts-tbody"><tr><td colspan="4" class="muted">Loading alerts…</td></tr></tbody>
           </table>
         </div>
         ${pagerHtml("alerts")}
       </div>
     </div>`;

  const emptyHost = $("alerts-empty");
  const chrome = $("alerts-chrome");
  const tbody = $("alerts-tbody");
  const pager = createPager("alerts");
  let dataCache = null;
  let catalogCache = [];
  let groupsCache = [];

  const showEmpty = (html) => {
    emptyHost.classList.remove("hidden");
    chrome.classList.add("is-empty-hidden");
    emptyHost.innerHTML = html;
  };

  const showChrome = () => {
    emptyHost.classList.add("hidden");
    chrome.classList.remove("is-empty-hidden");
  };

  const filteredGroups = () => {
    const q = ($("alerts-filter")?.value || "").trim().toLowerCase();
    if (!q) return groupsCache;
    return groupsCache.filter((g) => (g._q || "").includes(q));
  };

  const paintTable = () => {
    if (!dataCache?.configured) return;
    const alerts = Array.isArray(dataCache.alerts) ? dataCache.alerts : [];
    if (!alerts.length) {
      showEmpty(
        emptyStateHtml({
          title: "No firing or pending alerts",
          body: "Prometheus is configured. The alert set is quiet right now.",
        }),
      );
      pager.paintControls("alerts", { total: 0, page: 0, pages: 1, items: [] });
      return;
    }
    showChrome();
    groupsCache = groupAlertsByName(alerts);
    const matched = filteredGroups();
    const sliced = pager.slice(matched);
    if (!sliced.total) {
      tbody.innerHTML = `<tr><td colspan="4" class="muted">No alerts match.</td></tr>`;
      pager.paintControls("alerts", sliced);
      return;
    }
    tbody.innerHTML = sliced.items.map((g) => groupRowsHtml(g, catalogCache)).join("");
    bindAlertGroupToggles(tbody);
    pager.paintControls("alerts", sliced);
  };

  const applyData = (data, catalog) => {
    dataCache = data;
    catalogCache = Array.isArray(catalog) ? catalog : [];
    setFiringAlertCount(id, countFiring(data));

    if (!data?.configured) {
      showEmpty(
        emptyStateHtml({
          title: "Prometheus not configured",
          body: `Set <span class="mono">prometheus.url</span> in <span class="mono">observe.conf</span> and push, or allocate and deploy a Prometheus job.`,
          actions: [{ label: "Settings", href: settingsHref, primary: true }],
        }),
      );
      return;
    }
    paintTable();
  };

  let loadBusy = false;
  const load = async ({ soft = false } = {}) => {
    if (loadBusy) return;
    loadBusy = true;
    try {
      const [data, catalog] = await Promise.all([
        api(`/api/buckets/${id}/observe/alerts`, { signal: abortSignal }),
        api(`/api/buckets/${id}/runbooks`, { signal: abortSignal }).catch((err) => {
          if (err?.name === "AbortError") throw err;
          return [];
        }),
      ]);
      applyData(data, catalog);
    } catch (err) {
      if (err?.name === "AbortError") return;
      if (soft && dataCache) {
        toast(err?.message || String(err), "err");
        return;
      }
      setFiringAlertCount(id, 0);
      const msg = String(err?.message || err || "");
      const timedOut = msg.toLowerCase().includes("timed out");
      const starting = /not reachable yet|starting after deploy/i.test(msg);
      showEmpty(
        emptyStateHtml({
          title: timedOut
            ? "Prometheus timed out"
            : starting
              ? "Prometheus is not reachable yet"
              : "Could not load alerts",
          body: timedOut
            ? "The control plane waited 10 seconds for Prometheus. Retry, or check that Prometheus is reachable."
            : esc(msg),
          actions: [{ label: "Retry", id: "retry", primary: true }],
        }),
      );
      bindEmptyActions(emptyHost, {
        retry: () => {
          emptyHost.innerHTML = `<p class="muted">Loading alerts…</p>`;
          load();
        },
      });
    } finally {
      loadBusy = false;
    }
  };

  pager.bind(paintTable);
  $("alerts-filter")?.addEventListener(
    "input",
    debounce(() => {
      pager.reset();
      paintTable();
    }, 160),
  );
  $("alerts-reload")?.addEventListener("click", () => load({ soft: true }));

  await load();

  stopAlertsPoll();
  state.alertsPollTimer = setInterval(() => {
    if (
      state.route?.tab !== "alerts" ||
      state.route?.panel === "runbooks" ||
      state.route?.panel === "history" ||
      state.route?.panel === "analytics"
    ) {
      stopAlertsPoll();
      return;
    }
    load({ soft: true });
  }, ALERTS_POLL_MS);
}

export async function renderAlertsRunbooks() {
  stopAlertsPoll();
  state.alertsAbort?.abort();
  state.alertsAbort = new AbortController();
  const abortSignal = state.alertsAbort.signal;
  const job = String(state.route?.job || "").trim();
  const slug = String(state.route?.slug || "").trim();
  $("app").innerHTML = alertsChromeHtml({ panel: "runbooks" }) + `<div id="runbooks-root"></div>`;
  const root = $("runbooks-root");
  root.innerHTML = `<p class="muted">Loading runbooks…</p>`;
  const id = state.bucket.id;

  if (job && slug) {
    try {
      const detail = await api(
        `/api/buckets/${id}/runbooks/${encodeURIComponent(job)}/${encodeURIComponent(slug)}`,
        { signal: abortSignal },
      );
      root.innerHTML = runbookDetailHtml(detail);
    } catch (err) {
      if (err?.name === "AbortError") return;
      root.innerHTML = emptyStateHtml({
        title: "Runbook not found",
        body: esc(err?.message || String(err)),
        actions: [
          {
            label: "Back to runbooks",
            href: `#/buckets/${id}/alerts/runbooks`,
            primary: true,
          },
        ],
      });
    }
    return;
  }

  const loadIndex = async ({ soft = false } = {}) => {
    try {
      const entries = await api(`/api/buckets/${id}/runbooks`, { signal: abortSignal });
      paintRunbooksIndex(root, Array.isArray(entries) ? entries : [], job);
      $("runbooks-reload")?.addEventListener("click", () => loadIndex({ soft: true }));
    } catch (err) {
      if (err?.name === "AbortError") return;
      if (soft) {
        toast(err?.message || String(err), "err");
        return;
      }
      root.innerHTML = emptyStateHtml({
        title: "Could not load runbooks",
        body: esc(err?.message || String(err)),
        actions: [{ label: "Retry", id: "retry", primary: true }],
      });
      bindEmptyActions(root, {
        retry: () => {
          root.innerHTML = `<p class="muted">Loading runbooks…</p>`;
          loadIndex();
        },
      });
    }
  };

  await loadIndex();
}

export async function renderAlertsHistory() {
  stopAlertsPoll();
  state.alertsAbort?.abort();
  state.alertsAbort = new AbortController();
  const abortSignal = state.alertsAbort.signal;
  const id = state.bucket.id;

  $("app").innerHTML =
    alertsChromeHtml({ panel: "history" }) +
    `<div id="alerts-history-empty" class="hidden"></div>
     <div id="alerts-history-chrome" class="list-chrome">
       ${toolbarHtml({
         inputId: "alerts-history-filter",
         placeholder: "Filter name, severity, summary…",
         reloadId: "alerts-history-reload",
         label: "Filter alert history",
       })}
       <div class="alerts-live panel">
         <div class="table-scroll">
           <table class="data alerts-history-table">
             <thead>
               <tr>
                 <th>Time</th>
                 <th>Alert</th>
                 <th>State</th>
                 <th>Severity</th>
                 <th>Summary</th>
               </tr>
             </thead>
             <tbody id="alerts-history-tbody"><tr><td colspan="5" class="muted">Loading history…</td></tr></tbody>
           </table>
         </div>
         ${pagerHtml("alerts-history")}
       </div>
     </div>`;

  const emptyHost = $("alerts-history-empty");
  const chrome = $("alerts-history-chrome");
  const tbody = $("alerts-history-tbody");
  const pager = createPager("alerts-history");
  let rowsCache = [];

  const showEmpty = (html) => {
    emptyHost.classList.remove("hidden");
    chrome.classList.add("is-empty-hidden");
    emptyHost.innerHTML = html;
  };
  const showChrome = () => {
    emptyHost.classList.add("hidden");
    chrome.classList.remove("is-empty-hidden");
  };

  const filteredRows = () => {
    const q = ($("alerts-history-filter")?.value || "").trim().toLowerCase();
    if (!q) return rowsCache;
    return rowsCache.filter((row) => (row._q || "").includes(q));
  };

  const paintTable = () => {
    const matched = filteredRows();
    const sliced = pager.slice(matched);
    if (!sliced.total) {
      tbody.innerHTML = `<tr><td colspan="5" class="muted">No history matches.</td></tr>`;
      pager.paintControls("alerts-history", sliced);
      return;
    }
    tbody.innerHTML = sliced.items
      .map((row) => {
        const summary = annotationText(row.annotations);
        return `<tr>
          <td class="mono">${whenHtml(row.observed_at)}</td>
          <td class="mono">${esc(row.name || "—")}</td>
          <td>${stateBadge(row.state)}</td>
          <td>${esc(row.severity || "—")}</td>
          <td>${summary ? `<span class="cell-clip" title="${esc(summary)}">${esc(summary)}</span>` : "—"}</td>
        </tr>`;
      })
      .join("");
    pager.paintControls("alerts-history", sliced);
  };

  const load = async () => {
    try {
      const data = await api(`/api/buckets/${id}/observe/alerts/history`, { signal: abortSignal });
      const history = Array.isArray(data?.history) ? data.history : [];
      rowsCache = history.map((row) => {
        const labels = row.labels && typeof row.labels === "object" ? row.labels : {};
        const annotations = row.annotations && typeof row.annotations === "object" ? row.annotations : {};
        const summary = annotationText(annotations);
        return {
          ...row,
          labels,
          annotations,
          _q: [
            row.name,
            row.state,
            row.severity,
            summary,
            ...Object.values(labels),
          ]
            .join(" ")
            .toLowerCase(),
        };
      });
      if (!rowsCache.length) {
        showEmpty(
          emptyStateHtml({
            title: "No alert history yet",
            body: "Transitions are recorded when Prometheus is configured and ClickHouse is available.",
          }),
        );
        pager.paintControls("alerts-history", { total: 0, page: 0, pages: 1, items: [] });
        return;
      }
      showChrome();
      pager.reset();
      paintTable();
    } catch (err) {
      if (err.name === "AbortError") return;
      showEmpty(
        emptyStateHtml({
          title: "Could not load alert history",
          body: esc(err.message || "Request failed"),
        }),
      );
    }
  };

  pager.bind(paintTable);
  $("alerts-history-filter")?.addEventListener(
    "input",
    debounce(() => {
      pager.reset();
      paintTable();
    }, 160),
  );
  $("alerts-history-reload")?.addEventListener("click", () => load());
  await load();
}

const ANALYTICS_WINDOWS = [
  { key: "24h", label: "24h" },
  { key: "7d", label: "7 days" },
  { key: "30d", label: "30 days" },
];

function formatResolveMs(ms) {
  const n = Number(ms);
  if (!Number.isFinite(n) || n < 0) return "—";
  if (n < 1000) return `${Math.round(n)}ms`;
  const sec = Math.round(n / 1000);
  if (sec < 60) return `${sec}s`;
  const min = Math.floor(sec / 60);
  const rem = sec % 60;
  if (min < 60) return rem ? `${min}m ${rem}s` : `${min}m`;
  const hr = Math.floor(min / 60);
  const mrem = min % 60;
  if (hr < 48) return mrem ? `${hr}h ${mrem}m` : `${hr}h`;
  const days = Math.floor(hr / 24);
  const hrem = hr % 24;
  return hrem ? `${days}d ${hrem}h` : `${days}d`;
}

function analyticsBucketLabel(bucket, unit) {
  const raw = String(bucket || "");
  if ((unit === "hour" || unit === "8h") && /^\d{4}-\d{2}-\d{2}T\d{2}$/.test(raw)) return `${raw}:00Z`;
  if (/^\d{4}-\d{2}-\d{2}$/.test(raw)) return raw;
  return raw || "—";
}

/** Short axis label. Hours are UTC, matching the bucket key. */
function analyticsTickLabel(bucket, unit) {
  const raw = String(bucket || "");
  if (unit === "8h" && raw.length >= 13) return `${raw.slice(5, 10)} ${raw.slice(11, 13)}:00`;
  if (unit === "hour" && raw.length >= 13) return `${raw.slice(11, 13)}:00`;
  if (raw.length >= 10) return raw.slice(5);
  return raw;
}

function analyticsAxisLabels(series, unit) {
  if (!series.length) return [];
  const indexes = [0];
  if (series.length > 2) indexes.push(Math.floor((series.length - 1) / 2));
  if (series.length > 1) indexes.push(series.length - 1);
  return indexes.map((i) => analyticsTickLabel(series[i].bucket, unit));
}

const ANALYTICS_UNITS = 8;

/** Split a bar into integer flex units that sum to `units`. */
function analyticsSegUnits(parts, units) {
  const total = parts.reduce((sum, part) => sum + part.n, 0);
  if (!total || units <= 0) return [];
  const rows = parts.map((part) => {
    const exact = (part.n / total) * units;
    return { ...part, u: Math.floor(exact), frac: exact - Math.floor(exact) };
  });
  let left = units - rows.reduce((sum, row) => sum + row.u, 0);
  rows
    .map((row, index) => ({ index, frac: row.frac }))
    .sort((a, b) => b.frac - a.frac)
    .forEach((row) => {
      if (left <= 0) return;
      rows[row.index].u += 1;
      left -= 1;
    });
  return rows.filter((row) => row.u > 0);
}

function analyticsWindowPhrase(windowKey) {
  if (windowKey === "7d") return "in 7 days";
  if (windowKey === "30d") return "in 30 days";
  return "in 24h";
}

function analyticsBoardHints(windowKey) {
  const when = analyticsWindowPhrase(windowKey);
  return {
    "alerts-analytics-firing-hint": `transitions ${when}`,
    "alerts-analytics-pending-hint": `transitions ${when}`,
    "alerts-analytics-resolved-hint": `transitions ${when}`,
    "alerts-analytics-alerts-hint": when,
  };
}

function analyticsBoardDefs(windowKey) {
  const hints = analyticsBoardHints(windowKey);
  return [
    { id: "alerts-analytics-firing", label: "Firing", swatch: "firing", hintId: "alerts-analytics-firing-hint", hint: hints["alerts-analytics-firing-hint"], value: "—" },
    { id: "alerts-analytics-pending", label: "Pending", swatch: "pending", hintId: "alerts-analytics-pending-hint", hint: hints["alerts-analytics-pending-hint"], value: "—" },
    { id: "alerts-analytics-resolved", label: "Resolved", swatch: "resolved", hintId: "alerts-analytics-resolved-hint", hint: hints["alerts-analytics-resolved-hint"], value: "—" },
    { id: "alerts-analytics-alerts", label: "Alert names", hintId: "alerts-analytics-alerts-hint", hint: hints["alerts-analytics-alerts-hint"], value: "—" },
    { id: "alerts-analytics-resolve", label: "Median time to resolve", hint: "firing to resolved", value: "—" },
  ];
}

function analyticsHasTransitions(data) {
  const totals = data?.totals || {};
  return (Number(totals.pending) || 0) + (Number(totals.firing) || 0) + (Number(totals.resolved) || 0) > 0;
}

function analyticsChartHtml(data) {
  const series = Array.isArray(data?.series) ? data.series : [];
  const unit = data?.unit === "day" ? "day" : data?.unit === "8h" ? "8h" : "hour";
  let max = 0;
  for (const row of series) {
    const total = (Number(row.pending) || 0) + (Number(row.firing) || 0) + (Number(row.resolved) || 0);
    if (total > max) max = total;
  }
  const bars = series
    .map((row, index) => {
      const pending = Number(row.pending) || 0;
      const firing = Number(row.firing) || 0;
      const resolved = Number(row.resolved) || 0;
      const total = pending + firing + resolved;
      const when = analyticsBucketLabel(row.bucket, unit);
      const label = `${when}, pending ${pending}, firing ${firing}, resolved ${resolved}`;
      const latest = index === series.length - 1 ? " is-latest" : "";
      if (!total || !max) {
        return `<div class="alerts-analytics-col is-empty${latest}" role="listitem" aria-label="${esc(label)}" title="${esc(label)}"><span class="alerts-analytics-seg is-zero"></span></div>`;
      }
      const barUnits = Math.max(1, Math.round((total / max) * ANALYTICS_UNITS));
      const segs = analyticsSegUnits(
        [
          { cls: "resolved", n: resolved },
          { cls: "pending", n: pending },
          { cls: "firing", n: firing },
        ].filter((part) => part.n > 0),
        barUnits,
      );
      const gap = ANALYTICS_UNITS - barUnits;
      const gapHtml = gap > 0 ? `<span class="alerts-analytics-gap h-${gap}"></span>` : "";
      const segHtml = segs
        .map((part) => `<span class="alerts-analytics-seg ${part.cls} h-${part.u}"></span>`)
        .join("");
      return `<div class="alerts-analytics-col${latest}" role="listitem" aria-label="${esc(label)}" title="${esc(label)}">${gapHtml}${segHtml}</div>`;
    })
    .join("");
  const ticks = analyticsAxisLabels(series, unit)
    .map((label) => `<span>${esc(label)}</span>`)
    .join("");
  const unitLabel = unit === "day" ? "day" : unit === "8h" ? "8 hours" : "hour";
  return `<section class="alerts-analytics-chart">
    <div class="alerts-analytics-head">
      <h2>Transitions <span class="alerts-analytics-unit">per ${unitLabel}, UTC</span></h2>
      <div class="alerts-analytics-legend">
        <span><i class="alerts-analytics-swatch firing"></i>Firing</span>
        <span><i class="alerts-analytics-swatch pending"></i>Pending</span>
        <span><i class="alerts-analytics-swatch resolved"></i>Resolved</span>
      </div>
    </div>
    <div class="alerts-analytics-plot">
      <div class="alerts-analytics-scale" aria-hidden="true"><span>${esc(String(max))}</span><span>0</span></div>
      <div>
        <div class="alerts-analytics-bars${unit === "day" ? " is-day" : ""}" role="list" aria-label="Alert transitions by ${unitLabel}">${bars}</div>
        <div class="alerts-analytics-axis" aria-hidden="true">${ticks}</div>
      </div>
    </div>
  </section>`;
}

function analyticsTopSectionHtml() {
  return `<section class="alerts-analytics-top">
    <h2>Noisiest alerts</h2>
    ${toolbarHtml({
      inputId: "alerts-analytics-filter",
      placeholder: "Filter alert name…",
      reloadId: "alerts-analytics-reload",
      label: "Filter alert names",
    })}
    <div class="table-scroll">
      <table class="data alerts-analytics-table">
        <thead>
          <tr>
            <th class="col-alert">Alert</th>
            <th class="col-sev">Severity</th>
            <th class="num">Firing</th>
            <th class="num">Resolved</th>
            <th class="num num-wide">Median resolve</th>
          </tr>
        </thead>
        <tbody id="alerts-analytics-tbody"><tr><td colspan="5" class="muted">Loading analytics…</td></tr></tbody>
      </table>
    </div>
    ${pagerHtml("alerts-analytics")}
  </section>`;
}

function analyticsTopRowHtml(row) {
  const name = row.name || "—";
  return `<tr>
        <td class="mono col-alert" title="${esc(name)}">${esc(name)}</td>
        <td class="col-sev">${severityBadge(row.severity)}</td>
        <td class="num">${esc(String(row.firing ?? 0))}</td>
        <td class="num">${esc(String(row.resolved ?? 0))}</td>
        <td class="num num-wide">${row.median_resolve_ms == null ? "—" : esc(formatResolveMs(row.median_resolve_ms))}</td>
      </tr>`;
}

export async function renderAlertsAnalytics() {
  stopAlertsPoll();
  state.alertsAbort?.abort();
  state.alertsAbort = null;
  const id = state.bucket.id;
  let windowKey = "24h";

  const windowTabs = ANALYTICS_WINDOWS.map((w) => {
    const selected = w.key === windowKey;
    return `<button type="button" class="health-window-tab" role="radio" id="alerts-analytics-window-${esc(w.key)}" data-alerts-analytics-window="${esc(w.key)}" aria-checked="${selected ? "true" : "false"}">${esc(w.label)}</button>`;
  }).join("");

  $("app").innerHTML =
    alertsChromeHtml({ panel: "analytics" }) +
    `<div class="alerts-analytics">
      <div class="health-window-tabs alerts-analytics-windows" role="radiogroup" aria-label="Analytics window">${windowTabs}</div>
      <div id="alerts-analytics-empty" class="hidden"></div>
      <div id="alerts-analytics-body">
        ${statsRowHtml(analyticsBoardDefs(windowKey))}
        <div id="alerts-analytics-chart"><p class="muted">Loading analytics…</p></div>
        <div id="alerts-analytics-table">${analyticsTopSectionHtml()}</div>
      </div>
    </div>`;

  const emptyHost = $("alerts-analytics-empty");
  const body = $("alerts-analytics-body");
  const pager = createPager("alerts-analytics");
  let topCache = [];

  const showEmpty = (html) => {
    emptyHost.classList.remove("hidden");
    body.classList.add("hidden");
    emptyHost.innerHTML = html;
  };
  const showBody = () => {
    emptyHost.classList.add("hidden");
    emptyHost.innerHTML = "";
    body.classList.remove("hidden");
  };

  const filteredTop = () => {
    const q = ($("alerts-analytics-filter")?.value || "").trim().toLowerCase();
    if (!q) return topCache;
    return topCache.filter((row) => String(row.name || "").toLowerCase().includes(q));
  };

  const paintTable = () => {
    const tbody = $("alerts-analytics-tbody");
    if (!tbody) return;
    const q = ($("alerts-analytics-filter")?.value || "").trim();
    const sliced = pager.slice(filteredTop());
    if (!sliced.total) {
      tbody.innerHTML = `<tr><td colspan="5" class="muted">${q ? "No alerts match." : "No alerts in this window."}</td></tr>`;
      pager.paintControls("alerts", sliced);
      return;
    }
    tbody.innerHTML = sliced.items.map((row) => analyticsTopRowHtml(row)).join("");
    pager.paintControls("alerts", sliced);
  };

  const paint = (data) => {
    if (!analyticsHasTransitions(data)) {
      topCache = [];
      pager.reset();
      showEmpty(
        emptyStateHtml({
          title: "No alert history yet",
          body: "Transitions are recorded when Prometheus is configured and ClickHouse is available.",
        }),
      );
      return;
    }
    showBody();
    const totals = data.totals || {};
    updateStats(body, {
      "alerts-analytics-firing": String(totals.firing ?? 0),
      "alerts-analytics-pending": String(totals.pending ?? 0),
      "alerts-analytics-resolved": String(totals.resolved ?? 0),
      "alerts-analytics-alerts": String(totals.alerts ?? 0),
      "alerts-analytics-resolve":
        data.median_resolve_ms == null ? "—" : formatResolveMs(data.median_resolve_ms),
      ...analyticsBoardHints(windowKey),
    });
    $("alerts-analytics-chart").innerHTML = analyticsChartHtml(data);
    topCache = Array.isArray(data?.top) ? data.top : [];
    pager.reset();
    paintTable();
  };

  const load = async () => {
    state.alertsAbort?.abort();
    state.alertsAbort = new AbortController();
    const signal = state.alertsAbort.signal;
    try {
      const data = await api(
        `/api/buckets/${id}/observe/alerts/analytics?window=${encodeURIComponent(windowKey)}`,
        { signal },
      );
      if (signal.aborted || !$("alerts-analytics-body")) return;
      paint(data);
    } catch (err) {
      if (err?.name === "AbortError" || signal.aborted) return;
      showEmpty(
        emptyStateHtml({
          title: "Could not load alert analytics",
          body: esc(err?.message || "Request failed"),
          actions: [{ label: "Retry", id: "retry", primary: true }],
        }),
      );
      bindEmptyActions(emptyHost, {
        retry: () => {
          emptyHost.innerHTML = `<p class="muted">Loading analytics…</p>`;
          load();
        },
      });
    }
  };

  pager.bind(paintTable);
  $("alerts-analytics-filter")?.addEventListener(
    "input",
    debounce(() => {
      pager.reset();
      paintTable();
    }, 160),
  );
  $("alerts-analytics-reload")?.addEventListener("click", () => load());

  $("app").querySelector(".health-window-tabs")?.addEventListener("click", (ev) => {
    const tab = ev.target.closest("[data-alerts-analytics-window]");
    if (!tab) return;
    const next = tab.getAttribute("data-alerts-analytics-window") || "24h";
    if (next === windowKey) return;
    windowKey = next;
    $("app")
      .querySelectorAll("[data-alerts-analytics-window]")
      .forEach((el) => {
        el.setAttribute("aria-checked", el === tab ? "true" : "false");
      });
    load();
  });

  await load();
}
