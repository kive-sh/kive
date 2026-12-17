// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { apiText } from "../api.js";
import { mountSandboxedObserveDashboard } from "../observe-dashboard-sandbox-host.js";
import { rememberDashboard } from "../observe-context.js";
import { createPromClient } from "../prom.js";
import { state } from "../state.js";
import { $, bindEmptyActions, emptyStateHtml, esc } from "../ui-kit.js";
import { observeChromeHtml, observeDashboardsHref } from "./observe.js";

function stopDashboardPlugin() {
  if (typeof state.observeDashboardStop === "function") {
    state.observeDashboardStop();
    state.observeDashboardStop = null;
  }
}

async function warmPluginPath(bucketId, job, slug) {
  const path = `/api/buckets/${bucketId}/dashboards/${encodeURIComponent(job)}/${encodeURIComponent(slug)}`;
  await apiText(path);
}

/**
 * Load a job dashboard plugin from the catalog and render it into Observe.
 * The plugin and its kit (observe-dashboard-kit.js) run in a sandboxed iframe.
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

  try {
    await warmPluginPath(id, job, slug);
    state.observeDashboardStop = await mountSandboxedObserveDashboard(root, {
      bucketId: id,
      job,
      slug,
      instance,
      title: slug,
      monitoringHref,
      prom: createPromClient(id),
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
