// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { startLiveLoop } from "./observe-live.js";
import { isTimeoutError } from "./prom.js";
import { bindEmptyActions, emptyStateHtml, esc } from "./ui-kit.js";

function defaultBackHref(ctx) {
  return ctx?.href?.monitoring || "";
}

function bodyFromErr(errOrBody) {
  if (errOrBody == null) return "Request failed";
  if (typeof errOrBody === "string") return errOrBody;
  return esc(errOrBody.message || String(errOrBody) || "Request failed");
}

/**
 * Render a standard error empty state into ctx.root.
 * @param {object} ctx
 * @param {string} title
 * @param {string|Error} errOrBody — Error messages are escaped; HTML strings pass through.
 * @param {{ retry?: () => void, backHref?: string, backLabel?: string }} [opts]
 */
export function fail(ctx, title, errOrBody, { retry, backHref, backLabel } = {}) {
  const root = ctx.root;
  if (!root) return;
  const back = backHref || defaultBackHref(ctx);
  const label = backLabel || "Dashboards";
  const actions = [];
  if (typeof retry === "function") {
    actions.push({ label: "Retry", id: "retry", primary: true });
  }
  if (back) {
    actions.push({ label, href: back, primary: typeof retry !== "function" });
  }
  root.innerHTML = emptyStateHtml({
    title,
    body: bodyFromErr(errOrBody),
    actions,
  });
  if (typeof retry === "function") {
    bindEmptyActions(root, { retry });
  }
}

/**
 * Ensure Prometheus is configured for the bucket. Renders empty states on failure.
 * @returns {Promise<boolean>}
 */
export async function requirePrometheus(
  ctx,
  { retry, backHref, backLabel, errorTitle = "Could not load dashboard" } = {}
) {
  const back = backHref || defaultBackHref(ctx);
  const label = backLabel || "Dashboards";
  let configured;
  try {
    configured = await ctx.prom.isConfigured();
  } catch (e) {
    if (isTimeoutError(e)) {
      fail(
        ctx,
        "Prometheus timed out",
        "The control plane waited 15 seconds for Prometheus. Retry, or check that Prometheus is reachable.",
        { retry, backHref: back, backLabel: label }
      );
      return false;
    }
    fail(ctx, errorTitle, e, { retry, backHref: back, backLabel: label });
    return false;
  }
  if (!configured) {
    const root = ctx.root;
    if (!root) return false;
    const actions = [
      { label: "Settings", href: `#/buckets/${ctx.bucketId}/settings`, primary: true },
    ];
    if (back) actions.push({ label, href: back });
    root.innerHTML = emptyStateHtml({
      title: "Prometheus not configured",
      body: 'Set <span class="mono">observe.conf</span> <span class="mono">prometheus.url</span> or allocate a Prometheus job, then deploy.',
      actions,
    });
    return false;
  }
  return true;
}

function crumbsHtml(crumbs) {
  if (!Array.isArray(crumbs) || !crumbs.length) return "";
  const parts = [];
  crumbs.forEach((c, i) => {
    if (i > 0) {
      parts.push('<span class="obs-crumb-sep" aria-hidden="true">/</span>');
    }
    const label = esc(c.label || "");
    if (c.href) {
      parts.push(`<a data-link href="${esc(c.href)}">${label}</a>`);
    } else {
      parts.push(`<span class="obs-crumb-current" aria-current="page">${label}</span>`);
    }
  });
  return `<nav class="obs-crumbs" aria-label="Dashboard">${parts.join("")}</nav>`;
}

/**
 * Render dashboard page chrome (crumbs, title, lead) plus body into ctx.root.
 * @param {object} ctx
 * @param {{
 *   title?: string,
 *   lead?: string,
 *   crumbs?: { label: string, href?: string }[],
 *   body?: string,
 *   rootClass?: string,
 *   headClass?: string,
 *   titleClass?: string,
 *   titleId?: string,
 * }} opts
 */
export function page(
  ctx,
  {
    title = "",
    lead = "",
    crumbs = [],
    body = "",
    rootClass = "",
    headClass = "",
    titleClass = "",
    titleId = "",
  } = {}
) {
  const root = ctx.root;
  if (!root) return;
  const headCls = ["page-head", headClass].filter(Boolean).join(" ");
  const h2Attrs = [
    titleId ? `id="${esc(titleId)}"` : "",
    titleClass ? `class="${esc(titleClass)}"` : "",
  ]
    .filter(Boolean)
    .join(" ");
  const titleHtml = title
    ? `<h2${h2Attrs ? ` ${h2Attrs}` : ""}>${esc(title)}</h2>`
    : "";
  const leadHtml = lead ? `<p class="lead">${lead}</p>` : "";
  const headInner = `${crumbsHtml(crumbs)}${titleHtml}${leadHtml}`;
  const head = `<div class="${esc(headCls)}"><div>${headInner}</div></div>`;
  const inner = `${head}${body || ""}`;
  root.innerHTML = rootClass ? `<div class="${esc(rootClass)}">${inner}</div>` : inner;
}

/**
 * Start a live refresh loop and register cleanup via ctx.onStop.
 * @returns {() => void} stop function
 */
export function live(ctx, tick, { summary, errorText = "Metrics refresh failed", intervalMs, immediate } = {}) {
  const stop = startLiveLoop(tick, {
    intervalMs,
    immediate,
    onError: () => {
      if (!summary || !ctx.root) return;
      const el = typeof summary === "string" ? ctx.root.querySelector(summary) : summary;
      if (el) el.textContent = errorText;
    },
  });
  if (typeof ctx.onStop === "function") ctx.onStop(stop);
  return stop;
}
