// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { state } from "../state.js";
import { esc } from "../ui-kit.js";

function observeTab(href, label, active) {
  return `<a href="${esc(href)}" class="tab${active ? " active" : ""}" data-link role="tab" aria-selected="${active ? "true" : "false"}"${active ? ` aria-current="page"` : ""}>${esc(label)}</a>`;
}

export function observeLogsHref(bucketId, query) {
  const id = bucketId || "";
  let href = `#/buckets/${id}/observe/logs`;
  if (query && String(query)) href += `?${query}`;
  return href;
}

export function observeDashboardsHref(bucketId, job, slug, instance) {
  const id = bucketId || "";
  let href = `#/buckets/${id}/observe/dashboards`;
  if (job && slug) {
    href += `/${encodeURIComponent(job)}/${encodeURIComponent(slug)}`;
    if (instance) href += `/${encodeURIComponent(instance)}`;
  }
  return href;
}

/** Page heading plus Logs | Dashboards hash tabs. Optional headExtra sits on the tab row (status chips). */
export function observeChromeHtml({ panel = "logs", headExtra = "" } = {}) {
  const id = state.bucket?.id || "";
  const base = `#/buckets/${id}/observe`;
  const active = panel === "dashboards" ? "dashboards" : "logs";
  return `
    <div class="observe-chrome-tabs">
      <h1>Observe</h1>
      <div class="tabs" role="tablist" aria-label="Observe">
        ${observeTab(`${base}/logs`, "Logs", active === "logs")}
        ${observeTab(`${base}/dashboards`, "Dashboards", active === "dashboards")}
      </div>
      ${headExtra}
    </div>`;
}
