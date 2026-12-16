// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { apiText } from "../api.js";
import { mountSandboxedObserveDashboard } from "../observe-dashboard-sandbox-host.js";
import { formatCount, kiveJobSelector } from "../observe-build.js";
import {
  runMarkdownPage,
  html as mdHtml,
  loadPlot,
  card,
  twoCol,
  columns,
  stat,
  dashboardLinks,
} from "../observe-md.js";
import { setLiveText, startLiveLoop } from "../observe-live.js";
import { bindMetricTable, metricTableHtml } from "../observe-metric-table.js";
import { statsRowHtml, updateStats } from "../observe-stats.js";
import { readObserveContext, rememberDashboard, writeObserveContext } from "../observe-context.js";
import { bindTimeBar, resolveDashboardRange, timeBarHtml } from "../observe-time.js";
import {
  createPromClient,
  escInstance,
  formatAxisDiskThroughput,
  formatAxisGB,
  formatAxisIops,
  formatAxisLatencyMs,
  formatAxisMbps,
  formatAxisPercent,
  formatDiskThroughput,
  formatGB,
  formatIops,
  formatLatencyMs,
  formatNetSpeed,
  formatPercent,
  formatUptime,
  pickTopSeriesKeys,
} from "../prom.js";
import { state } from "../state.js";
import { $, bindEmptyActions, emptyStateHtml, esc } from "../ui-kit.js";
import { observeChromeHtml, observeDashboardsHref } from "./observe.js";

function stopDashboardPlugin() {
  if (typeof state.observeDashboardStop === "function") {
    state.observeDashboardStop();
    state.observeDashboardStop = null;
  }
}

function pluginHref(bucketId, job, slug, instance) {
  return observeDashboardsHref(bucketId, job, slug, instance);
}

async function warmPluginPath(bucketId, job, slug) {
  const path = `/api/buckets/${bucketId}/dashboards/${encodeURIComponent(job)}/${encodeURIComponent(slug)}`;
  await apiText(path);
}

function wrapTimeBar(bucketId, kitTimeBarHtml, kitBindTimeBar) {
  return {
    timeBarHtml: (opts = {}) =>
      kitTimeBarHtml({
        ...opts,
        initial: resolveDashboardRange(opts.initial ?? readObserveContext(bucketId).range),
      }),
    bindTimeBar: (root, opts = {}) =>
      kitBindTimeBar(root, {
        ...opts,
        initial: resolveDashboardRange(opts.initial ?? readObserveContext(bucketId).range),
        onChange: (win) => {
          if (win?.label && win.label !== "zoom") {
            writeObserveContext(bucketId, { range: win.label });
          }
          opts.onChange?.(win);
        },
      }),
  };
}

function buildKit(bucketId) {
  const time = wrapTimeBar(bucketId, timeBarHtml, bindTimeBar);
  return {
    esc,
    emptyStateHtml,
    bindEmptyActions,
    escInstance,
    formatPercent,
    formatNetSpeed,
    formatUptime,
    formatGB,
    formatIops,
    formatLatencyMs,
    formatDiskThroughput,
    formatAxisPercent,
    formatAxisGB,
    formatAxisIops,
    formatAxisLatencyMs,
    formatAxisMbps,
    formatAxisDiskThroughput,
    pickTopSeriesKeys,
    loadPlot,
    startLiveLoop,
    setLiveText,
    statsRowHtml,
    updateStats,
    metricTableHtml,
    bindMetricTable,
    timeBarHtml: time.timeBarHtml,
    bindTimeBar: time.bindTimeBar,
    runMarkdownPage,
    html: mdHtml,
    card,
    twoCol,
    columns,
    stat,
    dashboardLinks,
    kiveJobSelector,
    formatCount,
  };
}

/**
 * Load a job dashboard plugin from the catalog and render it into Observe.
 * Route: #/buckets/:id/observe/dashboards/:job/:slug[/:instance]
 */
export async function renderObserveDashboard() {
  stopDashboardPlugin();

  const id = state.bucket.id;
  const job = String(state.route.job || "").trim();
  const slug = String(state.route.slug || "").trim();
  const instance = state.route.instance ? String(state.route.instance) : "";
  const monitoringHref = observeDashboardsHref(id);

  $("app").innerHTML =
    observeChromeHtml({ panel: "dashboards" }) +
    `<div id="obs-dashboard-root"><p class="muted">Loading dashboard…</p></div>`;

  const root = $("obs-dashboard-root");

  if (!job || !slug) {
    root.innerHTML = emptyStateHtml({
      title: "Missing dashboard",
      body: "Open a dashboard from Dashboards.",
      actions: [{ label: "Dashboards", href: monitoringHref, primary: true }],
    });
    return;
  }

  const prom = createPromClient(id);
  prom.escInstance = escInstance;
  const kit = buildKit(id);

  try {
    await warmPluginPath(id, job, slug);
    state.observeDashboardStop = await mountSandboxedObserveDashboard(root, {
      bucketId: id,
      job,
      slug,
      instance,
      meta: {},
      title: slug,
      monitoringHref,
      kit,
      prom,
      pluginHref,
    });
    rememberDashboard(id, { job, slug, title: slug });
  } catch (e) {
    stopDashboardPlugin();
    root.innerHTML = emptyStateHtml({
      title: "Could not load dashboard",
      body: esc(e?.message || String(e)),
      actions: [
        { label: "Retry", id: "retry", primary: true },
        { label: "Dashboards", href: monitoringHref },
      ],
    });
    bindEmptyActions(root, { retry: () => renderObserveDashboard() });
  }
}
