// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { api, apiResponse, apiPoll } from "./api.js";
import { bridge } from "./bridge.js";
import { syncShipBusy } from "./ship-busy.js";
import { state } from "./state.js";
import {
  $,
  announce,
  bucketScopeLabel,
  formatRunError,
  opLabel,
  clearStatus,
  clearToasts,
  releaseStatusHold,
  setStatus,
  setStatusRecovery,
  toast,
} from "./ui-kit.js";

const LOG_FOLLOW_IDS = ["logs-live", "bucket-logs"];
const LOG_FOLLOW_BTN_IDS = ["btn-logs-follow", "btn-bucket-logs-follow"];
const NEAR_BOTTOM_PX = 40;
/** Keep Activity DOM bounded so long streams cannot freeze the tab. */
const MAX_LOG_CHARS = 400_000;
const LOGS_HEIGHT_KEY = "kive.logsHeight";
const LOG_SIZE_LEVELS = [
  { className: "logs-open-sm", ratio: 0.25, label: "Small" },
  { className: "logs-open-md", ratio: 0.38, label: "Medium" },
  { className: "logs-open-lg", ratio: 0.58, label: "Large" },
  { className: "logs-open-xl", ratio: 0.78, label: "Extra large" },
];

/** Suppress Follow auto-toggle while we programmatically rewrite/scroll log panes. */
let muteFollowScroll = 0;

function isNearBottom(el) {
  return el.scrollHeight - el.scrollTop - el.clientHeight <= NEAR_BOTTOM_PX;
}

function withFollowScrollMuted(fn) {
  muteFollowScroll += 1;
  try {
    return fn();
  } finally {
    muteFollowScroll -= 1;
  }
}

function syncFollowButtons() {
  for (const id of LOG_FOLLOW_BTN_IDS) {
    const btn = $(id);
    if (!btn) continue;
    const following = state.logsFollow;
    btn.textContent = following ? "Pause" : "Follow";
    btn.setAttribute("aria-pressed", following ? "true" : "false");
    btn.title = following ? "Pause auto-scroll" : "Resume auto-scroll";
  }
}

export function setLogsFollow(on) {
  state.logsFollow = !!on;
  syncFollowButtons();
  if (state.logsFollow) scrollLogsIfFollowing();
}

function scrollLogsIfFollowing() {
  if (!state.logsFollow) return;
  withFollowScrollMuted(() => {
    for (const id of LOG_FOLLOW_IDS) {
      const el = $(id);
      if (el) el.scrollTop = el.scrollHeight;
    }
  });
}

function onLogsScroll(e) {
  if (muteFollowScroll) return;
  const el = e.currentTarget;
  if (!(el instanceof HTMLElement)) return;
  const near = isNearBottom(el);
  if (near === state.logsFollow) return;
  setLogsFollow(near);
}

function trimLogText(text) {
  if (!text || text.length <= MAX_LOG_CHARS) return text;
  const sliced = text.slice(text.length - MAX_LOG_CHARS);
  const nl = sliced.indexOf("\n");
  const body = nl === -1 ? sliced : sliced.slice(nl + 1);
  return `…(earlier logs truncated)\n${body}`;
}

function writeLogText(el, text) {
  withFollowScrollMuted(() => {
    el.textContent = text;
  });
}

function appendLogText(el, chunk) {
  withFollowScrollMuted(() => {
    el.textContent = trimLogText(el.textContent + chunk);
  });
}

export function bindLogsFollowElement(el) {
  if (!el || el.dataset.logsFollowBound === "1") return;
  el.dataset.logsFollowBound = "1";
  el.addEventListener("scroll", onLogsScroll, { passive: true });
}

export function initLogsFollow() {
  bindLogsFollowElement($("logs-live"));
  syncFollowButtons();
}

/** Call after overview renders (bucket-logs is recreated). */
export function bindBucketLogsFollow() {
  bindLogsFollowElement($("bucket-logs"));
  const btn = $("btn-bucket-logs-follow");
  if (btn) btn.onclick = () => setLogsFollow(!state.logsFollow);
  syncFollowButtons();
}

function clearLogsWaiting(el) {
  if (!el || el.dataset.waiting !== "1") return;
  writeLogText(el, "");
  delete el.dataset.waiting;
  el.classList.remove("logs-waiting");
}

export function setLogsWaiting(on) {
  for (const id of LOG_FOLLOW_IDS) {
    const el = $(id);
    if (!el) continue;
    if (on) {
      if (el.textContent.trim() && el.dataset.waiting !== "1") continue;
      el.dataset.waiting = "1";
      el.classList.add("logs-waiting");
      writeLogText(el, "Waiting for first log…\n");
    } else {
      clearLogsWaiting(el);
    }
  }
}

let pendingLogChunk = "";
let pendingLogRaf = 0;

function flushPendingLiveLog() {
  if (pendingLogRaf) {
    cancelAnimationFrame(pendingLogRaf);
    pendingLogRaf = 0;
  }
  const chunk = pendingLogChunk;
  pendingLogChunk = "";
  if (!chunk) return;
  for (const id of LOG_FOLLOW_IDS) {
    const el = $(id);
    if (!el) continue;
    if (el.dataset.waiting === "1") clearLogsWaiting(el);
    appendLogText(el, chunk);
  }
  scrollLogsIfFollowing();
}

export function appendLiveLog(lines) {
  if (!lines?.length) return;
  pendingLogChunk += lines.join("\n") + "\n";
  if (!pendingLogRaf) pendingLogRaf = requestAnimationFrame(flushPendingLiveLog);
}

export function clearLiveLogs() {
  if (pendingLogRaf) {
    cancelAnimationFrame(pendingLogRaf);
    pendingLogRaf = 0;
  }
  pendingLogChunk = "";
  withFollowScrollMuted(() => {
    for (const id of LOG_FOLLOW_IDS) {
      const el = $(id);
      if (!el) continue;
      el.textContent = "";
      delete el.dataset.waiting;
      el.classList.remove("logs-waiting");
    }
  });
  const runLabel = $("logs-run-label");
  if (runLabel) runLabel.textContent = "";
  const bucketLabel = $("bucket-logs-label");
  if (bucketLabel) bucketLabel.textContent = "";
  setLogsFollow(true);
}

function runStatusDetail(bucketId, runId) {
  const scope = bucketScopeLabel(bucketId);
  const short = runId ? `${String(runId).slice(0, 8)}…` : "";
  if (scope && short) return `${scope} · ${short}`;
  return scope || short;
}

function recoveryForFailedRun() {
  const actions = [];
  if (state.lastRunAction?.retry) {
    actions.push({
      label: "Retry",
      run: () => {
        const retry = state.lastRunAction?.retry;
        if (retry) retry().catch(() => {});
      },
    });
  }
  actions.push({
    label: "Open Activity",
    run: () => openLogsPanel(),
  });
  setStatusRecovery(actions);
}

export async function copyLiveLogs() {
  flushPendingLiveLog();
  const text = $("logs-live")?.textContent || "";
  if (!text.trim()) return toast("Nothing to copy");
  try {
    await navigator.clipboard.writeText(text);
    toast("Copied");
  } catch {
    toast("Copy failed", "err");
  }
}

export function syncBucketLogsFromLive() {
  flushPendingLiveLog();
  const live = $("logs-live");
  const bucket = $("bucket-logs");
  if (!live || !bucket) return;
  writeLogText(bucket, live.textContent);
  scrollLogsIfFollowing();
  const bucketLabel = $("bucket-logs-label");
  if (bucketLabel) bucketLabel.textContent = $("logs-run-label")?.textContent || "";
}

/** Hide Overview inline Activity while the bottom dock is open (dock wins). */
export function syncOverviewActivityVisibility() {
  const panel = document.querySelector(".bucket-logs-panel");
  if (!panel) return;
  const dock = $("logs-panel");
  const dockOpen = !!(dock && !dock.classList.contains("collapsed"));
  if (dockOpen) {
    panel.classList.add("hidden");
    panel.setAttribute("aria-hidden", "true");
    panel.inert = true;
    return;
  }
  panel.classList.remove("hidden");
  panel.setAttribute("aria-hidden", "false");
  panel.inert = false;
  syncBucketLogsFromLive();
}

export function abortLogPoll() {
  ++state.pollGen;
  if (state.logAbort) {
    state.logAbort.abort();
    state.logAbort = null;
  }
  state.runActive = false;
  setActivityCancelEnabled(false);
  syncShipBusy();
}

export function resetActivityUI() {
  clearLiveLogs();
  setActivityCancelEnabled(false);
  collapseLogsPanel();
  clearStatus();
  clearToasts();
}

function setActivityAvailable(on) {
  document.documentElement.classList.toggle("activity-available", !!on);
}

/** Keep live run attach scoped to the current bucket; dock stays visible everywhere. */
export function syncActivityScope(route) {
  if (!route || route.name !== "bucket" || !route.id) {
    abortLogPoll();
    resetActivityUI();
    state.runId = null;
    state.runBucketId = null;
    state.runOp = null;
    state.activityBucketId = null;
    state.activityPinned = false;
    setActivityAvailable(false);
    return;
  }
  if (state.activityBucketId !== route.id) {
    abortLogPoll();
    resetActivityUI();
    state.runId = null;
    state.runBucketId = null;
    state.runOp = null;
    state.activityPinned = false;
    state.activityBucketId = route.id;
  }
  setActivityAvailable(true);
}

function setPanelExpanded(expanded) {
  const on = !!expanded;
  $("btn-logs-toggle")?.setAttribute("aria-expanded", on ? "true" : "false");
  $("btn-status-open")?.setAttribute("aria-expanded", on ? "true" : "false");
}

function storedLogsHeight() {
  const panel = $("logs-panel");
  const fromDom = Number(panel?.dataset.height);
  if (fromDom > 0) return fromDom;
  try {
    const fromStore = Number(localStorage.getItem(LOGS_HEIGHT_KEY));
    if (fromStore > 0) return fromStore;
  } catch {
    /* private mode */
  }
  return 0;
}

function persistLogsHeight(h) {
  try {
    localStorage.setItem(LOGS_HEIGHT_KEY, String(h));
  } catch {
    /* private mode */
  }
}

export function openLogsPanel() {
  const p = $("logs-panel");
  if (!p) return;
  p.classList.remove("collapsed");
  p.inert = false;
  p.setAttribute("aria-hidden", "false");
  $("logs-resize")?.setAttribute("tabindex", "0");
  setPanelExpanded(true);
  const stored = storedLogsHeight();
  setLogsHeight(stored > 0 ? stored : Math.round(window.innerHeight * 0.38));
  syncOverviewActivityVisibility();
}

/** Opens the panel only when Auto-open is enabled (runs / failures). */
export function maybeOpenLogsPanel() {
  if (state.logsAutoOpen) openLogsPanel();
}

export function collapseLogsPanel() {
  const panel = $("logs-panel");
  if (!panel) return;
  panel.classList.remove("resizing");
  document.body.classList.remove("logs-resizing");
  panel.classList.add("collapsed");
  panel.inert = true;
  panel.setAttribute("aria-hidden", "true");
  $("logs-resize")?.setAttribute("tabindex", "-1");
  setPanelExpanded(false);
  if (panel.contains(document.activeElement)) $("btn-logs-toggle")?.focus();
  document.documentElement.classList.remove("logs-open-sm", "logs-open-md", "logs-open-lg", "logs-open-xl");
  document.documentElement.style.removeProperty("--logs-h");
  syncOverviewActivityVisibility();
}

export function toggleLogsPanel() {
  const p = $("logs-panel");
  if (!p) return;
  if (p.classList.contains("collapsed")) openLogsPanel();
  else collapseLogsPanel();
}

export function setLogsHeight(px, { announceSize = false } = {}) {
  const p = $("logs-panel");
  if (!p) return;
  const min = 120;
  const chrome = $("status-bar")?.getBoundingClientRect().height || 0;
  const max = Math.round(window.innerHeight * 0.85);
  const h = Math.max(min, Math.min(max, Math.round(px)));
  p.dataset.height = String(h);
  persistLogsHeight(h);
  // Mid-drag Escape/collapse must not resurrect page padding via --logs-h.
  if (p.classList.contains("collapsed")) return;
  document.documentElement.style.setProperty("--logs-h", `${h}px`);
  const ratio = h / Math.max(window.innerHeight - chrome, 1);
  const pct = Math.round(ratio * 100);
  const cls = ratio <= 0.3
    ? "logs-open-sm"
    : ratio <= 0.5
      ? "logs-open-md"
      : ratio <= 0.68
        ? "logs-open-lg"
        : "logs-open-xl";
  document.documentElement.classList.remove("logs-open-sm", "logs-open-md", "logs-open-lg", "logs-open-xl");
  document.documentElement.classList.add(cls);
  const level = LOG_SIZE_LEVELS.find((entry) => entry.className === cls) || LOG_SIZE_LEVELS[0];
  const handle = $("logs-resize");
  if (handle) {
    handle.setAttribute("aria-valuemin", "25");
    handle.setAttribute("aria-valuemax", "78");
    handle.setAttribute("aria-valuenow", String(pct));
    handle.setAttribute("aria-valuetext", `${level.label}, ${pct} percent of viewport`);
  }
  if (announceSize) announce(`Activity panel size ${level.label}`);
}

export function initLogsResize() {
  const handle = $("logs-resize");
  const panel = $("logs-panel");
  if (!handle || !panel || handle.dataset.logsResizeBound === "1") return;
  handle.dataset.logsResizeBound = "1";
  let dragging = false;
  let pendingY = null;
  let rafId = 0;

  const chromeHeight = () => $("status-bar")?.getBoundingClientRect().height || 0;
  const heightFromTop = (clientY) => window.innerHeight - clientY - chromeHeight();

  const flushMove = () => {
    rafId = 0;
    if (!dragging || pendingY == null) return;
    const y = pendingY;
    pendingY = null;
    setLogsHeight(heightFromTop(y));
  };
  const onMove = (clientY) => {
    if (!dragging || panel.classList.contains("collapsed")) return;
    pendingY = clientY;
    if (!rafId) rafId = requestAnimationFrame(flushMove);
  };
  const onUp = () => {
    if (!dragging) return;
    dragging = false;
    window.removeEventListener("pointermove", onWindowMove);
    window.removeEventListener("pointerup", onUp);
    window.removeEventListener("pointercancel", onUp);
    if (rafId) {
      cancelAnimationFrame(rafId);
      rafId = 0;
    }
    if (pendingY != null && !panel.classList.contains("collapsed")) {
      setLogsHeight(heightFromTop(pendingY));
    }
    pendingY = null;
    panel.classList.remove("resizing");
    document.body.classList.remove("logs-resizing");
  };
  const onWindowMove = (e) => onMove(e.clientY);

  handle.addEventListener("pointerdown", (e) => {
    if (panel.classList.contains("collapsed")) return;
    e.preventDefault();
    dragging = true;
    panel.classList.add("resizing");
    document.body.classList.add("logs-resizing");
    handle.setPointerCapture?.(e.pointerId);
    window.addEventListener("pointermove", onWindowMove);
    window.addEventListener("pointerup", onUp);
    window.addEventListener("pointercancel", onUp);
  });
  handle.addEventListener("pointermove", (e) => onMove(e.clientY));
  handle.addEventListener("pointerup", onUp);
  handle.addEventListener("pointercancel", onUp);
  handle.addEventListener("keydown", (e) => {
    if (panel.classList.contains("collapsed")) return;
    const currentIndex = Math.max(
      0,
      LOG_SIZE_LEVELS.findIndex((entry) => document.documentElement.classList.contains(entry.className))
    );
    let nextIndex = null;
    if (e.key === "ArrowUp") nextIndex = currentIndex + 1;
    else if (e.key === "ArrowDown") nextIndex = currentIndex - 1;
    else if (e.key === "PageUp") nextIndex = currentIndex + 2;
    else if (e.key === "PageDown") nextIndex = currentIndex - 2;
    else if (e.key === "Home") nextIndex = 0;
    else if (e.key === "End") nextIndex = LOG_SIZE_LEVELS.length - 1;
    if (nextIndex == null) return;
    e.preventDefault();
    const level = LOG_SIZE_LEVELS[Math.max(0, Math.min(LOG_SIZE_LEVELS.length - 1, nextIndex))];
    // Size against usable viewport (minus status chrome) so aria-valuenow matches level ratios.
    setLogsHeight((window.innerHeight - chromeHeight()) * level.ratio, { announceSize: true });
  });
  window.addEventListener("resize", () => {
    if (panel.classList.contains("collapsed")) return;
    const cur = panel.getBoundingClientRect().height;
    setLogsHeight(cur);
  });
  panel.inert = panel.classList.contains("collapsed");
}

export async function refreshOverviewMetrics(bucketId) {
  if (!bucketId || !$("overview-stats")) return;
  const info = await api(`/api/buckets/${bucketId}/info`).catch(() => null);
  if (!info) return;
  const set = (key, val) => {
    const el = document.querySelector(`#overview-stats [data-metric="${key}"]`);
    if (el) el.textContent = val ?? "—";
  };
  set("workers", info.workers);
  set("jobs", info.jobs);
  set("allocations", info.allocations);
  set("deployments", info.deployments);
  const genEl = $("overview-generation");
  if (genEl && info.generation != null) {
    genEl.textContent = String(info.generation);
  }
  if (state.bucket?.id === bucketId && info.generation != null) {
    state.bucket.generation = info.generation;
  }
}

export function setActivityCancelEnabled(on) {
  ["btn-logs-cancel", "btn-bucket-logs-cancel"].forEach((id) => {
    const btn = $(id);
    if (btn) btn.disabled = !on;
  });
}

export async function cancelCurrentRun() {
  const runId = state.runId;
  const bucketId = state.runBucketId || state.bucket?.id;
  if (!runId || !bucketId || !state.runActive) return toast("No active run to cancel");
  try {
    await api(`/api/buckets/${bucketId}/runs/${runId}/cancel`, { method: "POST", body: "{}" });
    toast("Cancel requested");
    releaseStatusHold();
    setStatus("Cancelling", runId, "run");
  } catch (e) {
    toast(e.message, "err");
  }
}

export async function loadRunHistory(bucketId, runId, { pin = false } = {}) {
  if (state.runActive && state.runBucketId === bucketId && state.runId === runId) return;
  if (state.runActive && state.runId !== runId) {
    return toast("Wait for the active run to finish before loading history");
  }
  state.activityPinned = !!pin;
  const historyGen = ++state.pollGen;
  if (state.logAbort) {
    state.logAbort.abort();
    state.logAbort = null;
  }
  try {
    const st = await api(`/api/buckets/${bucketId}/runs/${runId}`);
    if (state.pollGen !== historyGen) return;
    if (st.status === "running") {
      return pollRun(bucketId, runId, st.op);
    }
    state.runId = runId;
    state.runBucketId = bucketId;
    state.runOp = st.op || null;
    state.runActive = false;
    state.logCursor = 0;
    clearLiveLogs();
    setLogsFollow(true);
    const shortId = runId.slice(0, 8) + "…";
    const runLabel = $("logs-run-label");
    if (runLabel) runLabel.textContent = shortId;
    const bucketLabel = $("bucket-logs-label");
    if (bucketLabel) bucketLabel.textContent = shortId;
    setActivityCancelEnabled(false);

    while (true) {
      if (state.pollGen !== historyGen) return;
      const q = new URLSearchParams({ after: String(state.logCursor), timeout: "1" });
      const data = await api(`/api/buckets/${bucketId}/runs/${runId}/logs?${q}`);
      if (state.pollGen !== historyGen) return;
      if (typeof data?.cursor === "number") state.logCursor = data.cursor;
      appendLiveLog(Array.isArray(data?.lines) ? data.lines : []);
      if (data?.eof) break;
    }
    if (state.pollGen !== historyGen) return;
    const label = opLabel(st.op);
    if (st.status === "succeeded") {
      clearStatus();
    } else if (st.status === "failed") {
      const { summary, detail } = formatRunError(st.error);
      setStatus(`${label} failed`, summary || "See Activity for details", "err");
      const detailEl = $("status-detail");
      if (detailEl && detail) detailEl.title = detail;
      recoveryForFailedRun();
    } else {
      setStatus(`${label} cancelled`, "", "err");
      setStatusRecovery([{ label: "Open Activity", run: () => openLogsPanel() }]);
    }
    syncBucketLogsFromLive();
  } catch (e) {
    if (state.pollGen !== historyGen) return;
    const { summary, detail } = formatRunError(e.message);
    setStatus("History unavailable", summary || e.message, "err");
    const detailEl = $("status-detail");
    if (detailEl && detail) detailEl.title = detail;
    toast(summary || e.message, "err");
    setStatusRecovery([{ label: "Open Activity", run: () => openLogsPanel() }]);
  }
}

export async function resumeActiveRun(bucketId) {
  if (!bucketId) return false;
  try {
    const runs = await api(`/api/buckets/${bucketId}/runs`);
    const list = Array.isArray(runs)
      ? runs.slice().sort((a, b) => String(b.started_at || "").localeCompare(String(a.started_at || "")))
      : [];
    const active = list.find((run) => run?.status === "running");
    if (!active?.id) return false;
    if (state.runActive && state.runBucketId === bucketId && state.runId === active.id) return true;
    pollRun(bucketId, active.id, active.op);
    return true;
  } catch {
    return false;
  }
}

function refreshOverviewRunsList({ resetPage = false } = {}) {
  if (typeof state.refreshBucketRuns !== "function") return Promise.resolve();
  return state.refreshBucketRuns(undefined, { resetPage });
}

function shouldRefreshDeployments(op) {
  return (
    op === "deploy" ||
    op === "scheduled_deploy" ||
    op === "build" ||
    op === "promote" ||
    op === "job_stop_forget" ||
    op === "job_stop" ||
    op === "job_start" ||
    op === "job_restart"
  );
}

/** Reload Health page when mounted. */
export async function refreshHealthIfMounted(op) {
  if (op && op !== "health_check") return;
  if (typeof state.healthReload !== "function") return;
  await state.healthReload().catch(() => {});
}

/** Reload Deployments Jobs/Allocations/History when that page is mounted. */
export async function refreshDeploymentsIfMounted(op) {
  if (op && !shouldRefreshDeployments(op)) return;
  if (typeof state.deploymentsReload !== "function") return;
  await state.deploymentsReload().catch(() => {});
}

/** Reload Promotion Setup/History/Markers when that page is mounted. */
export async function refreshPromotionIfMounted(op) {
  if (op && op !== "promote") return;
  if (typeof state.promotionReload !== "function") return;
  await state.promotionReload().catch(() => {});
}

const CATALOG_REFRESH_TABS = new Set(["workers", "jobs", "allocations", "catalog"]);

function shouldRefreshCatalogViews(op) {
  return op === "build" || op === "deploy" || op === "scheduled_deploy" || op === "promote";
}

/**
 * After a terminal run, refresh overview metrics / run list and remount catalog
 * tabs so other sessions (and attached tabs) pick up build/deploy results.
 */
export async function refreshBucketViewsAfterRun(bucketId, op, status) {
  await refreshDeploymentsIfMounted(op);
  await refreshHealthIfMounted(op);
  await refreshPromotionIfMounted(op);
  await refreshOverviewRunsList({ resetPage: true });
  if (status !== "succeeded" || !shouldRefreshCatalogViews(op)) return;
  if (bucketId) await refreshOverviewMetrics(bucketId);
  if (CATALOG_REFRESH_TABS.has(state.route?.tab)) {
    bridge.render().catch(() => {});
  }
}

let activeRunWatchBucket = null;
let activeRunWatchSyncedId = null;
let activeRunWatchAbort = null;
/** Server long-poll horizon; kept under the server WriteTimeout (90s). */
const RUNS_WATCH_WAIT = 25;
/** Fallback cadence when the endpoint is non-conditional (no ETag / ignores wait). */
const RUNS_WATCH_FALLBACK_MS = 1500;

async function processRunsList(bucketId, list) {
  // Keep Overview Log history fresh without requiring Refresh.
  if (typeof state.refreshBucketRuns === "function") {
    await state.refreshBucketRuns(list).catch(() => {});
  }
  const active = list.find((run) => run?.status === "running" && run.op !== "health_check");
  // A pinned history view stays put when an automatic deploy is the running run.
  if (active?.id && !(state.activityPinned && active.op === "scheduled_deploy")) {
    activeRunWatchSyncedId = active.id;
    if (!(state.runActive && state.runBucketId === bucketId && state.runId === active.id)) {
      pollRun(bucketId, active.id, active.op);
    }
    return;
  }
  const newest = list[0];
  if (!newest?.id) return;
  // First tick: remember current newest without reloading (page render already set Activity).
  if (activeRunWatchSyncedId == null) {
    activeRunWatchSyncedId = newest.id;
    return;
  }
  // Run finished between polls: surface its history in Activity.
  if (newest.id === activeRunWatchSyncedId) return;
  if (state.runActive && state.runBucketId === bucketId) return;
  activeRunWatchSyncedId = newest.id;
  // Scheduled health samples stay off Activity unless the user opens them.
  // A pinned history view stays put when an automatic deploy finishes.
  if (newest.op === "health_check" || (state.activityPinned && newest.op === "scheduled_deploy")) {
    await refreshBucketViewsAfterRun(bucketId, newest.op, newest.status);
    return;
  }
  await loadRunHistory(bucketId, newest.id);
  await refreshBucketViewsAfterRun(bucketId, newest.op, newest.status);
}

async function runWatchLoop(bucketId, signal) {
  let etag = "";
  while (activeRunWatchBucket === bucketId && !signal.aborted) {
    try {
      const { notModified, etag: nextEtag, body } = await apiPoll(
        `/api/buckets/${bucketId}/runs?wait=${RUNS_WATCH_WAIT}`,
        { etag, signal },
      );
      if (activeRunWatchBucket !== bucketId || signal.aborted) return;
      if (notModified) {
        etag = nextEtag || etag;
        continue;
      }
      // No ETag means the server did not honor long-poll (or a test mock);
      // pace with a fallback interval so we do not tight-loop on instant 200s.
      const conditional = !!nextEtag;
      etag = nextEtag || etag;
      const list = Array.isArray(body)
        ? body.slice().sort((a, b) => String(b.started_at || "").localeCompare(String(a.started_at || "")))
        : [];
      await processRunsList(bucketId, list);
      if (!conditional) {
        if (activeRunWatchBucket !== bucketId || signal.aborted) return;
        await sleep(RUNS_WATCH_FALLBACK_MS);
      }
    } catch (e) {
      if (e?.name === "AbortError" || signal.aborted || activeRunWatchBucket !== bucketId) return;
      // Transient failure (e.g. server restart); back off, then resume.
      await sleep(1500);
    }
  }
}

export function startActiveRunWatcher(bucketId) {
  stopActiveRunWatcher();
  if (!bucketId) return;
  activeRunWatchBucket = bucketId;
  activeRunWatchSyncedId = null;
  activeRunWatchAbort = new AbortController();
  runWatchLoop(bucketId, activeRunWatchAbort.signal).catch(() => {});
}

export function stopActiveRunWatcher() {
  if (activeRunWatchAbort) {
    activeRunWatchAbort.abort();
    activeRunWatchAbort = null;
  }
  activeRunWatchBucket = null;
  activeRunWatchSyncedId = null;
}

function sleep(ms) {
  return new Promise((r) => setTimeout(r, ms));
}

export async function pollRun(bucketId, runId, knownOp) {
  // Idempotent attach: watcher + resume can race on the same run.
  if (state.runActive && state.runBucketId === bucketId && state.runId === runId) return;
  state.activityPinned = false;
  state.runId = runId;
  state.runBucketId = bucketId;
  state.runOp = knownOp || null;
  state.runActive = true;
  syncShipBusy();
  const pollGen = ++state.pollGen;
  state.logCursor = 0;
  clearLiveLogs();
  setLogsFollow(true);
  setLogsWaiting(true);
  const shortId = runId.slice(0, 8) + "…";
  const runLabel = $("logs-run-label");
  if (runLabel) runLabel.textContent = shortId;
  const bucketLabel = $("bucket-logs-label");
  if (bucketLabel) bucketLabel.textContent = shortId;
  if (state.route?.tab !== "overview") maybeOpenLogsPanel();
  else syncBucketLogsFromLive();
  setStatus("Running", runStatusDetail(bucketId, runId), "run");
  setActivityCancelEnabled(true);
  refreshOverviewRunsList({ resetPage: true }).catch(() => {});
  if (state.logAbort) state.logAbort.abort();
  state.logAbort = new AbortController();
  const abortSignal = state.logAbort.signal;

  const pollStatus = async () => {
    let failures = 0;
    while (true) {
      if (state.pollGen !== pollGen) return null;
      try {
        const st = await api(`/api/buckets/${bucketId}/runs/${runId}`);
        if (state.pollGen !== pollGen) return null;
        failures = 0;
        state.runOp = st.op || state.runOp || null;
        syncShipBusy();
        const label = opLabel(st.op);
        if (st.status === "running") {
          setStatus(`${label} running`, runStatusDetail(bucketId, runId), "run");
        } else if (st.status === "succeeded") {
          clearStatus();
        } else if (st.status === "failed") {
          const { summary, detail } = formatRunError(st.error);
          setStatus(`${label} failed`, summary || "See Activity for details", "err");
          const detailEl = $("status-detail");
          if (detailEl && detail) detailEl.title = detail;
          recoveryForFailedRun();
        } else if (st.status === "cancelled") {
          setStatus(`${label} cancelled`, "", "err");
          setStatusRecovery([{ label: "Open Activity", run: () => openLogsPanel() }]);
        }
        if (["succeeded", "failed", "cancelled"].includes(st.status)) return st;
      } catch (e) {
        if (state.pollGen !== pollGen) return null;
        failures += 1;
        // Enough consecutive failures likely means the run is gone — surface and stop.
        if (failures >= 8) throw e;
      }
      await sleep(900);
    }
  };
  const pollLogs = async () => {
    let failures = 0;
    while (true) {
      if (state.pollGen !== pollGen) return;
      try {
        const q = new URLSearchParams({ after: String(state.logCursor), timeout: "20" });
        const res = await apiResponse(`/api/buckets/${bucketId}/runs/${runId}/logs?${q}`, {
          signal: abortSignal,
        });
        if (state.pollGen !== pollGen) return;
        failures = 0;
        const data = await res.json();
        if (state.pollGen !== pollGen) return;
        if (typeof data?.cursor === "number") state.logCursor = data.cursor;
        appendLiveLog(Array.isArray(data?.lines) ? data.lines : []);
        if (data?.eof) return;
      } catch (e) {
        if (e.name === "AbortError" || state.pollGen !== pollGen) return;
        failures += 1;
        // Give up on the stream; status polling remains the source of truth.
        if (failures >= 8) return;
        await sleep(1000);
      }
    }
  };
  const releaseAttach = () => {
    if (state.pollGen !== pollGen) return false;
    state.runActive = false;
    state.runOp = null;
    setActivityCancelEnabled(false);
    syncShipBusy();
    if (state.logAbort) {
      state.logAbort.abort();
      state.logAbort = null;
    }
    // Stop a peer loop if the other side ended Promise.all early.
    if (state.pollGen === pollGen) ++state.pollGen;
    return true;
  };

  try {
    const [st] = await Promise.all([pollStatus(), pollLogs()]);
    if (state.pollGen !== pollGen) return;
    if (st && ["succeeded", "failed", "cancelled"].includes(st.status)) {
      // Release before refresh/toasts so history clicks are not blocked on idle UI work.
      releaseAttach();
      const label = opLabel(st.op);
      if (st.status === "succeeded") {
        toast(`${label} succeeded`, "ok");
      } else if (st.status === "failed") {
        const { summary } = formatRunError(st.error);
        toast(summary || `${label} failed`, "err");
        maybeOpenLogsPanel();
      } else if (st.status === "cancelled") {
        toast(`${label} cancelled`, "err");
      }
      await refreshBucketViewsAfterRun(bucketId, st.op, st.status);
    }
  } catch (e) {
    if (e.name !== "AbortError" && state.pollGen === pollGen) {
      const { summary, detail } = formatRunError(e.message);
      setStatus("Error", summary || e.message, "err");
      const detailEl = $("status-detail");
      if (detailEl && detail) detailEl.title = detail;
      toast(summary || e.message, "err");
      maybeOpenLogsPanel();
      recoveryForFailedRun();
    }
  } finally {
    releaseAttach();
  }
}
