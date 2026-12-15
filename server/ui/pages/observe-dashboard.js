// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { api, apiText } from "../api.js";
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
import {
  fail as hostFail,
  live as hostLive,
  page as hostPage,
  requirePrometheus as hostRequirePrometheus,
} from "../observe-plugin-host.js";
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
import { navigate } from "../router.js";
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

/**
 * Load a plugin ES module from the catalog API (same-origin; CSP script-src 'self').
 * Relative imports (`./metrics.js`) resolve to sibling `/dashboards/{job}/{slug}` URLs.
 * Warm the session with apiText first so 401 can prompt for a token before import().
 */
async function importPluginModule(bucketId, job, slug) {
  const path = `/api/buckets/${bucketId}/dashboards/${encodeURIComponent(job)}/${encodeURIComponent(slug)}`;
  await apiText(path);
  const mod = await import(/* @vite-ignore */ path);
  return mod;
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
    api,
    esc,
    emptyStateHtml,
    bindEmptyActions,
    createPromClient,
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

  let mod;
  try {
    mod = await importPluginModule(id, job, slug);
  } catch (e) {
    root.innerHTML = emptyStateHtml({
      title: "Could not load dashboard",
      body: esc(e?.message || String(e)),
      actions: [
        { label: "Retry", id: "retry", primary: true },
        { label: "Dashboards", href: monitoringHref },
      ],
    });
    bindEmptyActions(root, { retry: () => renderObserveDashboard() });
    return;
  }

  const render = typeof mod.default === "function" ? mod.default : null;
  if (!render) {
    root.innerHTML = emptyStateHtml({
      title: "Invalid dashboard plugin",
      body: "Plugin must <span class=\"mono\">export default</span> an async render function.",
      actions: [{ label: "Dashboards", href: monitoringHref, primary: true }],
    });
    return;
  }

  const meta = mod.meta && typeof mod.meta === "object" ? mod.meta : {};
  const title = typeof meta.title === "string" && meta.title.trim() ? meta.title.trim() : slug;
  const stopFns = [];
  const onStop = (fn) => {
    if (typeof fn === "function") stopFns.push(fn);
  };

  const prom = createPromClient(id);
  prom.escInstance = escInstance;

  const ctx = {
    bucketId: id,
    job,
    slug,
    instance,
    meta,
    title,
    root,
    prom,
    kit: buildKit(id),
    navigate,
    onStop,
    href: {
      monitoring: monitoringHref,
      plugin: (j, s, inst) => pluginHref(id, j || job, s, inst),
    },
  };
  Object.assign(ctx, dashboardLinks({ href: ctx.href, job }));
  ctx.requirePrometheus = (opts) => hostRequirePrometheus(ctx, opts);
  ctx.fail = (failTitle, err, opts) => hostFail(ctx, failTitle, err, opts);
  ctx.page = (opts) => hostPage(ctx, opts);
  ctx.live = (tick, opts) => hostLive(ctx, tick, opts);

  state.observeDashboardStop = () => {
    while (stopFns.length) {
      try {
        stopFns.pop()();
      } catch {
        /* ignore plugin cleanup errors */
      }
    }
    // Free the browser's per-origin sockets so Health/Logs are not queued
    // behind this dashboard's in-flight Prometheus proxy requests.
    prom.abort();
  };

  try {
    await render(ctx);
    rememberDashboard(id, { job, slug, title });
  } catch (e) {
    stopDashboardPlugin();
    root.innerHTML = emptyStateHtml({
      title: "Dashboard failed",
      body: esc(e?.message || String(e)),
      actions: [
        { label: "Retry", id: "retry", primary: true },
        { label: "Dashboards", href: monitoringHref },
      ],
    });
    bindEmptyActions(root, { retry: () => renderObserveDashboard() });
  }
}
