// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { api } from "../api.js";
import { recentDashboards, readObserveContext, writeObserveContext } from "../observe-context.js";
import { navigate } from "../router.js";
import { state } from "../state.js";
import {
  $,
  bindEmptyActions,
  debounce,
  emptyStateHtml,
  esc,
  filterIndexed,
  indexSearch,
  toolbarHtml,
} from "../ui-kit.js";
import { observeChromeHtml, observeDashboardsHref, observeLogsHref } from "./observe.js";

function pluginHref(bucketId, job, slug) {
  return observeDashboardsHref(bucketId, job, slug);
}

/** Plugins shown on the hub (exclude detail/lib modules). */
function hubEntries(entries) {
  return (entries || []).filter((e) => {
    const kind = String(e?.kind || "").toLowerCase();
    return kind !== "detail" && kind !== "lib";
  });
}

/** Remember which job groups the user collapsed (survives soft remounts). */
const collapsedPromGroups = new Set();

/** Group hub entries by job; jobs sorted alphabetically, dashboards keep API order. */
function groupByJob(entries) {
  const byJob = new Map();
  for (const row of entries) {
    const job = String(row?.job || "");
    if (!byJob.has(job)) byJob.set(job, []);
    byJob.get(job).push(row);
  }
  return [...byJob.entries()]
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([job, dashboards]) => ({ job, dashboards }));
}

function prometheusChipHtml(status) {
  if (status?.configured && status?.ok) {
    const hint =
      status.source === "observe.conf"
        ? "Using this bucket’s Prometheus"
        : status.source === "allocation"
          ? "Using allocated Prometheus"
          : "Connected";
    return `<span class="observe-conn is-ok" title="${esc(hint)}">${esc(hint)}</span>`;
  }
  if (status?.configured) {
    const err = status.error || "Prometheus unreachable";
    return `<span class="observe-conn is-warn" title="${esc(err)}">Prometheus unreachable</span>`;
  }
  const err = status?.error || "Prometheus not configured";
  return `<span class="observe-conn is-warn" title="${esc(err)}">Prometheus not configured</span>`;
}

function dashboardItemHtml(id, job, row) {
  const slug = String(row.slug || "");
  const title = String(row.title || slug);
  const href = id && job && slug ? pluginHref(id, job, slug) : "";
  const titleCell = href ? `<a data-link href="${esc(href)}">${esc(title)}</a>` : esc(title);
  const classes = ["prom-hub-item"];
  if (href) classes.push("clickable");
  const hrefAttr = href ? ` data-href="${esc(href)}" tabindex="0"` : "";
  return `<li class="${classes.join(" ")}"${hrefAttr}>
    <div class="prom-hub-item-main">${titleCell}</div>
    <div class="prom-hub-item-slug mono muted">${esc(slug)}</div>
  </li>`;
}

function recentsHtml(id, recents) {
  if (!recents.length) return "";
  const items = recents
    .map((row) => {
      const job = String(row.job || "");
      const slug = String(row.slug || "");
      const title = String(row.title || slug);
      const href = id && job && slug ? pluginHref(id, job, slug) : "";
      if (!href) return "";
      return `<li class="prom-hub-item clickable" data-href="${esc(href)}" tabindex="0">
        <div class="prom-hub-item-main"><a data-link href="${esc(href)}">${esc(title)}</a></div>
        <div class="prom-hub-item-slug mono muted">${esc(job)}</div>
      </li>`;
    })
    .filter(Boolean)
    .join("");
  if (!items) return "";
  return `<section class="prom-hub-recents" aria-label="Recent dashboards">
    <header class="prom-hub-job-head"><span>Recent</span></header>
    <ul class="prom-hub-job-list">${items}</ul>
  </section>`;
}

function jobSectionHtml(id, group, { highlight = false } = {}) {
  const { job, dashboards } = group;
  const count = dashboards.length;
  const expanded = !collapsedPromGroups.has(job);
  const logsHref = observeLogsHref(id);
  const highlightClass = highlight ? " is-context" : "";
  return `<section class="prom-hub-job${highlightClass}" data-prom-job="${esc(job)}">
    <header class="prom-hub-job-head">
      <button type="button" class="prom-hub-group-toggle" aria-expanded="${expanded ? "true" : "false"}" data-prom-group="${esc(job)}" aria-label="${expanded ? "Collapse" : "Expand"} ${esc(job)}, ${count} dashboards">
        <span class="prom-hub-group-chevron" aria-hidden="true"></span>
        <span class="mono">${esc(job)}</span>
        <span class="prom-hub-group-count badge">${count}</span>
      </button>
      <a class="prom-hub-job-logs" data-link data-observe-job="${esc(job)}" href="${esc(logsHref)}">Logs</a>
    </header>
    <ul class="prom-hub-job-list"${expanded ? "" : " hidden"}>${dashboards
      .map((row) => dashboardItemHtml(id, job, row))
      .join("")}</ul>
  </section>`;
}

function hubEmptyHtml() {
  const id = state.bucket?.id || "";
  return emptyStateHtml({
    title: "No dashboards",
    body:
      "Author a Markdown page under <span class=\"mono\">_prometheus/dashboards/&lt;slug&gt;.md</span> for a job, then build. Pages query Prometheus through the control plane and render Plot charts in Observe.",
    actions: id
      ? [
          { label: "Jobs", href: `#/buckets/${id}/jobs`, primary: true },
          { label: "Deployments", href: `#/buckets/${id}/deployments` },
        ]
      : [],
  });
}

function hubChromeHtml() {
  return `
    <div class="list-chrome">
      <div class="prom-hub">
        ${toolbarHtml({
          inputId: "prom-hub-q",
          placeholder: "Search job, title, slug",
          label: "Search dashboards",
        })}
        <div id="prom-hub-body" class="prom-hub-body"></div>
      </div>
    </div>`;
}

function hubBodyHtml(entries, { recents = [], highlightJob = "" } = {}) {
  const id = state.bucket?.id || "";
  if (!entries.length) {
    return `<p class="muted">No dashboards match.</p>`;
  }
  const sections = groupByJob(entries)
    .map((group) => jobSectionHtml(id, group, { highlight: highlightJob && group.job === highlightJob }))
    .join("");
  return `${recentsHtml(id, recents)}${sections}`;
}

function indexHubEntries(entries) {
  return indexSearch(hubEntries(entries), (r) =>
    `${r.job || ""} ${r.title || r.slug || ""} ${r.slug || ""}`.toLowerCase()
  );
}

function paintHubBody(host, indexed) {
  const body = host?.querySelector("#prom-hub-body");
  if (!body) return;
  const id = state.bucket?.id || "";
  const ctx = readObserveContext(id);
  body.innerHTML = hubBodyHtml(filterIndexed(indexed, $("prom-hub-q")?.value), {
    recents: $("prom-hub-q")?.value ? [] : recentDashboards(id),
    highlightJob: ctx.job || "",
  });
  bindHubRows(host);
  bindHubGroupToggles(host);
  bindHubLogsLinks(host);
  const highlight = ctx.job
    ? [...body.querySelectorAll("[data-prom-job]")].find((el) => el.getAttribute("data-prom-job") === ctx.job)
    : null;
  highlight?.scrollIntoView({ block: "nearest" });
}

function bindHubRows(host) {
  host?.querySelectorAll(".clickable[data-href]").forEach((row) => {
    const go = () => {
      const href = row.getAttribute("data-href");
      if (href) navigate(href);
    };
    row.addEventListener("click", (e) => {
      if (e.target.closest("a")) return;
      go();
    });
    row.addEventListener("keydown", (e) => {
      if (e.key === "Enter" || e.key === " ") {
        e.preventDefault();
        go();
      }
    });
  });
}

function bindHubLogsLinks(host) {
  const id = state.bucket?.id || "";
  host?.querySelectorAll("[data-observe-job]").forEach((a) => {
    a.addEventListener("click", () => {
      writeObserveContext(id, { job: a.getAttribute("data-observe-job") || "" });
    });
  });
}

function bindHubGroupToggles(host) {
  if (!host) return;
  host.querySelectorAll(".prom-hub-group-toggle").forEach((btn) => {
    btn.addEventListener("click", (ev) => {
      ev.preventDefault();
      ev.stopPropagation();
      const gid = btn.getAttribute("data-prom-group");
      if (gid == null || gid === "") return;
      const expanded = btn.getAttribute("aria-expanded") === "true";
      const next = !expanded;
      btn.setAttribute("aria-expanded", next ? "true" : "false");
      if (next) collapsedPromGroups.delete(gid);
      else collapsedPromGroups.add(gid);
      const name = btn.querySelector(".mono")?.textContent || gid;
      const count = btn.querySelector(".prom-hub-group-count")?.textContent || "";
      btn.setAttribute(
        "aria-label",
        `${next ? "Collapse" : "Expand"} ${name}${count ? `, ${count} dashboards` : ""}`,
      );
      const list = btn.closest(".prom-hub-job")?.querySelector(".prom-hub-job-list");
      if (list) list.hidden = !next;
    });
  });
}

function loadErrorHtml(message) {
  return emptyStateHtml({
    title: "Could not load dashboards",
    body: esc(message || "Request failed"),
    actions: [{ label: "Retry", id: "retry", primary: true }],
  });
}

/** Render the dashboard plugins hub into hostId (or replace #app content when embedChrome). */
export async function renderPrometheusHub({ hostId, embedObserveChrome = false } = {}) {
  const id = state.bucket.id;
  const loading = `<p class="muted">Loading dashboards…</p>`;

  if (embedObserveChrome) {
    $("app").innerHTML = observeChromeHtml({ panel: "dashboards" }) + `<div id="prom-hub-root">${loading}</div>`;
  } else {
    const host = hostId ? $(hostId) : null;
    if (host) host.innerHTML = loading;
    else $("app").innerHTML = loading;
  }

  const mount = (body, headExtra = "") => {
    if (embedObserveChrome) {
      $("app").innerHTML =
        observeChromeHtml({ panel: "dashboards", headExtra }) + `<div id="prom-hub-root">${body}</div>`;
      return $("prom-hub-root") || $("app");
    }
    const host = hostId ? $(hostId) : null;
    if (host) {
      host.innerHTML = body;
      return host;
    }
    $("app").innerHTML = body;
    return $("app");
  };

  try {
    const [rowsRaw, promStatus] = await Promise.all([
      api(`/api/buckets/${id}/dashboards`),
      api(`/api/buckets/${id}/observe/prometheus`).catch((err) => ({
        configured: false,
        ok: false,
        error: err?.message || String(err),
      })),
    ]);
    const indexed = indexHubEntries(Array.isArray(rowsRaw) ? rowsRaw : []);
    const chip = prometheusChipHtml(promStatus);
    if (!indexed.length) {
      mount(hubEmptyHtml(), chip);
      return;
    }
    const host = mount(hubChromeHtml(), chip);
    paintHubBody(host, indexed);
    const q = $("prom-hub-q");
    if (q) q.oninput = debounce(() => paintHubBody(host, indexed));
  } catch (err) {
    const host = mount(loadErrorHtml(err?.message || String(err)));
    bindEmptyActions(host, {
      retry: () => renderPrometheusHub({ hostId, embedObserveChrome }),
    });
  }
}

export async function renderObserveMonitoring() {
  await renderPrometheusHub({ embedObserveChrome: true });
}
