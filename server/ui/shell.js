// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { api, signOut } from "./api.js";
import { navigate } from "./router.js";
import { runAction } from "./run-action.js";
import { state } from "./state.js";
import { $, esc, link, toast } from "./ui-kit.js";

function bindTokenButton() {
  const btn = $("btn-server-token");
  if (!btn || btn.dataset.bound) return;
  btn.dataset.bound = "1";
  btn.onclick = async () => {
    try {
      await signOut();
      location.reload();
    } catch (e) {
      toast(e.message, "err");
    }
  };
}

function bucketTabPath(route) {
  if (!route || route.name !== "bucket") return "overview";
  if (route.tab === "catalog") return `catalog/${route.panel || "ports"}`;
  if (route.tab === "observe") {
    const panel = route.panel || "logs";
    let path = panel === "logs" ? "observe/logs" : `observe/${panel}`;
    if (panel === "dashboards" && route.job && route.slug) {
      path += `/${encodeURIComponent(route.job)}/${encodeURIComponent(route.slug)}`;
      if (route.instance) path += `/${encodeURIComponent(route.instance)}`;
    }
    return path;
  }
  if (route.tab === "alerts") {
    const panel = route.panel || "alerts";
    return panel === "alerts" ? "alerts" : `alerts/${panel}`;
  }
  return route.tab || "overview";
}

function bucketSwitcherHtml(currentId) {
  const buckets = [...(state.buckets || [])].sort((a, b) => {
    const p = String(a.project || "").localeCompare(String(b.project || ""));
    if (p) return p;
    return String(a.name || "").localeCompare(String(b.name || ""));
  });
  if (buckets.length < 2) return "";
  const opts = buckets
    .map((b) => {
      const id = b.id || "";
      const label = b.project && b.name ? `${b.project} / ${b.name}` : b.name || id;
      const selected = id === currentId ? " selected" : "";
      return `<option value="${esc(id)}"${selected}>${esc(label)}</option>`;
    })
    .join("");
  return `
    <label class="sr-only" for="bucket-switcher">Switch bucket</label>
    <select id="bucket-switcher" class="bucket-switcher" aria-label="Switch bucket">${opts}</select>`;
}

function bindBucketSwitcher() {
  const sel = $("bucket-switcher");
  if (!sel || sel.dataset.bound) return;
  sel.dataset.bound = "1";
  sel.onchange = () => {
    const next = sel.value;
    if (!next || next === state.route?.id) return;
    const tab = bucketTabPath(state.route);
    navigate(`#/buckets/${next}/${tab}`);
  };
}

export async function ensureBucket(id) {
  if (state.bucket?.id === id) return state.bucket;
  state.bucket = await api(`/api/buckets/${id}`);
  return state.bucket;
}

function alertsNavCount(bucketId) {
  if (
    state.firingAlertCountBucketId === bucketId &&
    typeof state.firingAlertCount === "number" &&
    state.firingAlertCount > 0
  ) {
    return state.firingAlertCount;
  }
  return 0;
}

function alertsNavInnerHtml(bucketId) {
  const n = alertsNavCount(bucketId);
  if (n > 0) {
    return `Alerts (<span class="nav-alert-count">${esc(String(n))}</span>)`;
  }
  return "Alerts";
}

function alertsNavHref(bucketId) {
  return `#/buckets/${bucketId}/alerts`;
}

function alertsNavLink(bucketId, active) {
  const cls = active ? "active" : "";
  const current = active ? ` aria-current="page"` : "";
  return `<a href="${esc(alertsNavHref(bucketId))}" class="${esc(cls)}" data-link data-nav-alerts${current}>${alertsNavInnerHtml(bucketId)}</a>`;
}

/** Update cached firing count and the side-nav Alerts label when present. */
export function setFiringAlertCount(bucketId, count) {
  const n = Math.max(0, Number(count) || 0);
  state.firingAlertCount = n;
  state.firingAlertCountBucketId = bucketId;
  const a = document.querySelector("#side-nav a[data-nav-alerts]");
  if (!a) return;
  const html = alertsNavInnerHtml(bucketId);
  if (a.innerHTML !== html) a.innerHTML = html;
}

function countFiringAlerts(data) {
  if (!data?.configured || !Array.isArray(data.alerts)) return 0;
  return data.alerts.filter((a) => String(a?.state || "").toLowerCase() === "firing").length;
}

const FIRING_ALERT_POLL_MS = 15_000;
let firingAlertFetchGen = 0;
let firingAlertPollTimer = null;
let firingAlertPollBucketId = "";
let firingAlertInFlight = false;

function stopFiringAlertPoll() {
  if (firingAlertPollTimer != null) {
    clearInterval(firingAlertPollTimer);
    firingAlertPollTimer = null;
  }
  firingAlertPollBucketId = "";
}

async function refreshFiringAlertCount(bucketId) {
  if (!bucketId || firingAlertInFlight) return;
  firingAlertInFlight = true;
  const gen = ++firingAlertFetchGen;
  try {
    const data = await api(`/api/buckets/${bucketId}/observe/alerts`);
    if (gen !== firingAlertFetchGen) return;
    if (state.route?.name !== "bucket" || state.route?.id !== bucketId) return;
    setFiringAlertCount(bucketId, countFiringAlerts(data));
  } catch {
    if (gen !== firingAlertFetchGen) return;
    if (state.route?.name !== "bucket" || state.route?.id !== bucketId) return;
    setFiringAlertCount(bucketId, 0);
  } finally {
    firingAlertInFlight = false;
  }
}

/** Keep the side-nav Alerts (N) badge fresh while a bucket is open. */
function startFiringAlertPoll(bucketId) {
  if (!bucketId) {
    stopFiringAlertPoll();
    return;
  }
  if (firingAlertPollTimer != null && firingAlertPollBucketId === bucketId) {
    refreshFiringAlertCount(bucketId);
    return;
  }
  stopFiringAlertPoll();
  firingAlertPollBucketId = bucketId;
  refreshFiringAlertCount(bucketId);
  firingAlertPollTimer = setInterval(() => {
    if (state.route?.name !== "bucket" || state.route?.id !== bucketId) {
      stopFiringAlertPoll();
      return;
    }
    refreshFiringAlertCount(bucketId);
  }, FIRING_ALERT_POLL_MS);
}

if (typeof document !== "undefined") {
  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState !== "visible") return;
    if (state.route?.name !== "bucket" || !state.route.id) return;
    if (state.bucket?.features?.observe !== true) return;
    refreshFiringAlertCount(state.route.id);
  });
}

export function renderNav() {
  const nav = $("side-nav");
  const r = state.route;
  if (r.name !== "bucket") {
    stopFiringAlertPoll();
    state.firingAlertCount = null;
    state.firingAlertCountBucketId = null;
    nav.innerHTML = `
      <div class="nav-label">Main</div>
      ${link("#/", "Buckets", r.name === "home" ? "active" : "")}
    `;
    return;
  }
  const base = `#/buckets/${r.id}`;
  const item = (t, label) => link(`${base}/${t}`, label, r.tab === t ? "active" : "");
  const catItem = (panel, label) =>
    link(`${base}/catalog/${panel}`, label, r.tab === "catalog" && r.panel === panel ? "active" : "");
  const promotionEnabled = Boolean(state.bucket?.features?.promotion);
  const observeEnabled = state.bucket?.features?.observe === true;
  nav.innerHTML = `
    <div class="nav-label">Main</div>
    ${link("#/", "All buckets")}
    <div class="nav-label">Bucket</div>
    ${item("overview", "Home")}
    ${item("deployments", "Deployments")}
    ${item("connect", "Connect")}
    ${observeEnabled ? item("health", "Health") : ""}
    ${observeEnabled ? alertsNavLink(r.id, r.tab === "alerts") : ""}
    ${observeEnabled ? link(`${base}/observe`, "Observe", r.tab === "observe" ? "active" : "") : ""}
    ${item("settings", "Settings")}
    <div class="nav-label">Catalog</div>
    ${catItem("kv", "KV")}
    ${catItem("certs", "Certs")}
    ${catItem("ports", "Ports")}
    ${catItem("settings", "Conf")}
    <div class="nav-label">Ops</div>
    ${item("hooks", "Hooks")}
    ${item("gc", "GC")}
    ${item("run_command", "Run command")}
    ${promotionEnabled ? item("promotion", "Promotion") : ""}
    <div class="nav-label">Workspace</div>
    ${item("workers", "Workers")}
    ${item("jobs", "Jobs")}
    ${item("allocations", "Placements")}
  `;
  if (observeEnabled) startFiringAlertPoll(r.id);
  else stopFiringAlertPoll();
}

export function renderCrumbs() {
  const el = $("crumbs");
  const r = state.route;
  if (r.name === "home") {
    el.innerHTML = `<strong>Buckets</strong>`;
    $("topbar-actions").innerHTML = `<button type="button" class="btn btn-ghost btn-sm" id="btn-server-token">Sign out</button>`;
    bindTokenButton();
    return;
  }
  const bucket = state.bucket;
  el.innerHTML = `
    ${link("#/", "Buckets")}
    <span class="sep">/</span>
    <strong>${esc(bucket?.project || "…")}</strong>
    <span class="sep">/</span>
    <span>${esc(bucket?.name || r.id.slice(0, 8))}</span>
  `;
  $("topbar-actions").innerHTML = `
    ${bucketSwitcherHtml(r.id)}
    <button type="button" class="btn btn-ghost btn-sm" id="btn-server-token">Sign out</button>`;
  bindBucketSwitcher();
  bindTokenButton();
}

export async function startShip(kind, opts = {}) {
  if (!state.bucket) return;
  const id = state.bucket.id;
  const path = kind === "health" ? "health_check" : kind;
  const body = {};
  if (opts.jobs) body.jobs = String(opts.jobs);
  if (opts.force) body.force = true;
  if (opts.dry_run) body.dry_run = true;
  if (kind === "health" && opts.verbose) {
    body.verbose = true;
  }
  const detail = [opts.verbose && "verbose", opts.force && "force"].filter(Boolean);
  const detailSuffix = detail.length ? ` (${detail.join(", ")})` : "";
  const scope = opts.jobs ? ` ${opts.jobs}` : "";
  try {
    await runAction({
      bucketId: id,
      label: kind,
      exclusive: kind !== "health",
      startedMessage: `${kind}${scope}${detailSuffix} started`,
      request: () =>
        api(`/api/buckets/${id}/${path}`, {
          method: "POST",
          body: JSON.stringify(body),
        }),
    });
  } catch {
    /* reported by runAction */
  }
}
