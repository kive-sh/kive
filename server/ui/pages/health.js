// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { api } from "../api.js";
import { runAction } from "../run-action.js";
import { navigate } from "../router.js";
import { state } from "../state.js";
import {
  $,
  bindTabs,
  createPager,
  emptyStateHtml,
  esc,
  getTimeDisplayMode,
  pagerHtml,
  toast,
  toggleTimeDisplayMode,
  whenHtml,
} from "../ui-kit.js";

const HEALTH_POLL_MS = 15_000;

const DAY_CODE_GREEN = "g";
const DAY_CODE_YELLOW = "y";
const DAY_CODE_RED = "r";

const BANNERS = {
  operational: { label: "All systems operational", color: "green" },
  degraded: { label: "Degraded performance", color: "yellow" },
  outage: { label: "Service outage", color: "red" },
  unknown: { label: "No health data yet", color: "gray" },
};

const HEALTH_WINDOWS = [
  { key: "today", label: "Today", unit: "hour", count: 24 },
  { key: "last_7d", label: "7 days", unit: "day", count: 7 },
  { key: "last_30d", label: "30 days", unit: "day", count: 30 },
];

const DEFAULT_WINDOW = "today";

/** Worst first so page 1 holds problems; healthy jobs sink to the bottom. */
const COLOR_RANK = { red: 0, yellow: 1, gray: 2, green: 3 };

function compareHealthJobs(a, b) {
  const rankA = COLOR_RANK[a?.color] ?? COLOR_RANK.gray;
  const rankB = COLOR_RANK[b?.color] ?? COLOR_RANK.gray;
  if (rankA !== rankB) return rankA - rankB;
  return String(a?.job || "").localeCompare(String(b?.job || ""));
}

function windowByKey(key) {
  return HEALTH_WINDOWS.find((w) => w.key === key) || HEALTH_WINDOWS[0];
}

function colorClass(color) {
  switch (color) {
    case "green":
      return "ok";
    case "yellow":
      return "warn";
    case "red":
      return "err";
    default:
      return "none";
  }
}

function colorLabel(color) {
  switch (color) {
    case "green":
      return "Up";
    case "yellow":
      return "Degraded";
    case "red":
      return "Down";
    case "gray":
    default:
      return "Unknown";
  }
}

function allocStatusLabel(status) {
  switch (status) {
    case "healthy":
      return "Healthy";
    case "unhealthy":
      return "Unhealthy";
    default:
      return "Unknown";
  }
}

function reasonLabel(reason) {
  switch (reason) {
    case "deploying":
      return "Deploying";
    case "never_checked":
      return "Not checked";
    case "no_allocations":
      return "No allocations";
    default:
      return "";
  }
}

function statusDot(color, extraClass = "") {
  const cls = ["health-dot", colorClass(color), extraClass].filter(Boolean).join(" ");
  return `<span class="${cls}" aria-hidden="true"></span>`;
}

function statusPill(color, label) {
  const text = label || colorLabel(color);
  return `<span class="health-status">${statusDot(color)}<span class="health-status-text">${esc(text)}</span></span>`;
}

/** Percentages read as 100.00% when perfect, otherwise with three decimals. */
function uptimeText(value) {
  if (value == null || Number.isNaN(Number(value))) return "—";
  const n = Number(value);
  return `${n.toFixed(n === 100 ? 2 : 3)}%`;
}

/** Overall uptime keeps three decimals so the columns line up. */
function overallUptimeText(value) {
  if (value == null || Number.isNaN(Number(value))) return "—";
  return `${Number(value).toFixed(3)}%`;
}

function dayColor(code) {
  switch (code) {
    case DAY_CODE_GREEN:
      return "green";
    case DAY_CODE_YELLOW:
      return "yellow";
    case DAY_CODE_RED:
      return "red";
    default:
      return "gray";
  }
}

function addDays(iso, count) {
  const d = new Date(`${iso}T00:00:00Z`);
  if (Number.isNaN(d.getTime())) return "";
  d.setUTCDate(d.getUTCDate() + count);
  return d.toISOString().slice(0, 10);
}

function addHours(iso, count) {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  d.setUTCHours(d.getUTCHours() + count);
  return d.toISOString().slice(0, 13);
}

function pad2(n) {
  return String(n).padStart(2, "0");
}

function shortZoneName(d = new Date()) {
  try {
    const parts = new Intl.DateTimeFormat(undefined, { timeZoneName: "short" }).formatToParts(d);
    return (parts.find((p) => p.type === "timeZoneName") || {}).value || "";
  } catch {
    return "";
  }
}

function healthStatusQuery() {
  if (getTimeDisplayMode() !== "local") return "";
  try {
    const tz = Intl.DateTimeFormat().resolvedOptions().timeZone;
    if (!tz) return "";
    return `?tz=${encodeURIComponent(tz)}`;
  } catch {
    return "";
  }
}

function healthStatusURL(id, suffix = "") {
  return `/api/buckets/${id}/health/status${suffix}${healthStatusQuery()}`;
}

function hourKeyToDate(hourKey) {
  if (!hourKey || hourKey.length < 13) return null;
  const d = new Date(`${hourKey.slice(0, 13)}:00:00Z`);
  return Number.isNaN(d.getTime()) ? null : d;
}

function utcHourKey(d) {
  return d.toISOString().slice(0, 13);
}

/** Today strip: 24 slots from hours_start (UTC or local-midnight UTC, matching the payload). */
function hourSlots(series) {
  const codes = series.codes || "";
  const nowKey = utcHourKey(new Date());
  const slots = [];
  for (let i = 0; i < codes.length; i += 1) {
    const key = series.start ? addHours(series.start, i) : "";
    slots.push({ key, code: codes[i] || ".", now: Boolean(key) && key === nowKey });
  }
  return slots;
}

function hourLabel(hourKey) {
  const d = hourKeyToDate(hourKey);
  if (!d) return hourKey || "Unknown time";
  if (getTimeDisplayMode() === "local") {
    const stamp = `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())} ${pad2(d.getHours())}:00`;
    const zone = shortZoneName(d);
    return zone ? `${stamp} ${zone}` : stamp;
  }
  return `${hourKey.slice(0, 10)} ${hourKey.slice(11, 13)}:00 UTC`;
}

function dayLabel(dayKey) {
  if (!dayKey) return "Unknown date";
  return dayKey;
}

function bucketLabel(key) {
  if (!key) return "";
  return key.includes("T") ? hourLabel(key) : dayLabel(key);
}

function windowCaptionFor(window, mode) {
  const unit = window.unit === "hour" ? "hour" : "day";
  if (mode === "local") {
    const zone = shortZoneName();
    return zone ? `Each bar is one ${unit} (${zone})` : `Each bar is one local ${unit}`;
  }
  return `Each bar is one ${unit} (UTC)`;
}

function windowCaption(window) {
  return windowCaptionFor(window, getTimeDisplayMode());
}

function windowCaptionTitle(window) {
  const mode = getTimeDisplayMode();
  const other = mode === "local" ? "utc" : "local";
  const formatted = windowCaptionFor(window, other);
  return other === "local" ? `Local: ${formatted}` : `UTC: ${formatted}`;
}

function windowCaptionAria() {
  return getTimeDisplayMode() === "local" ? "Show time in UTC" : "Show time in local timezone";
}

function healthWindowCaptionHtml() {
  return `<p class="muted health-window-caption"><button type="button" class="kive-when" id="health-window-caption"></button></p>`;
}

function bindWindowCaptionToggle() {
  $("health-window-caption")?.addEventListener("click", (ev) => {
    ev.preventDefault();
    toggleTimeDisplayMode();
  });
}

function barTitle(when, code, detail) {
  const label = when || "Unknown date";
  if (!code || code === ".") return `${label}: no checks recorded`;
  if (detail) {
    const healthy = Number(detail.healthy) || 0;
    const unhealthy = Number(detail.unhealthy) || 0;
    const total = healthy + unhealthy;
    return `${label}: ${unhealthy} of ${total} check${total === 1 ? "" : "s"} failed`;
  }
  return `${label}: all checks passed`;
}

function seriesForWindow(row, window) {
  if (window.key === "today") {
    return {
      codes: typeof row.hours === "string" ? row.hours : "",
      start: typeof row.hours_start === "string" ? row.hours_start : "",
      details: row.hour_details && typeof row.hour_details === "object" ? row.hour_details : {},
      unit: "hour",
    };
  }
  const days = typeof row.days === "string" ? row.days : "";
  const start = typeof row.days_start === "string" ? row.days_start : "";
  const offset = Math.max(0, days.length - window.count);
  return {
    codes: days.slice(-window.count),
    start: start ? addDays(start, offset) : "",
    details: row.day_details && typeof row.day_details === "object" ? row.day_details : {},
    unit: "day",
  };
}

/** Render one job's strip for the selected window, oldest slot first. */
function barsHtml(row, window, selectedBucket) {
  const series = seriesForWindow(row, window);
  if (!series.codes) return `<div class="health-bars" aria-hidden="true"></div>`;
  const job = String(row.job || "");
  const bars = [];
  if (series.unit === "hour") {
    for (const slot of hourSlots(series)) {
      const when = hourLabel(slot.key);
      const title = barTitle(when, slot.code, series.details[slot.key]);
      const nowCls = window.key === "today" && slot.now ? " is-now" : "";
      const selectedCls = slot.key && slot.key === selectedBucket ? " selected" : "";
      bars.push(
        `<button type="button" class="health-bar ${colorClass(dayColor(slot.code))}${nowCls}${selectedCls}" data-health-job="${esc(job)}" data-health-bucket="${esc(slot.key)}" title="${esc(title)}" aria-label="${esc(title)}"></button>`
      );
    }
  } else {
    for (let i = 0; i < series.codes.length; i += 1) {
      const code = series.codes[i];
      const key = series.start ? addDays(series.start, i) : "";
      const when = dayLabel(key);
      const title = barTitle(when, code, series.details[key]);
      const selectedCls = key && key === selectedBucket ? " selected" : "";
      bars.push(
        `<button type="button" class="health-bar ${colorClass(dayColor(code))}${selectedCls}" data-health-job="${esc(job)}" data-health-bucket="${esc(key)}" title="${esc(title)}" aria-label="${esc(title)}"></button>`
      );
    }
  }
  return `<div class="health-bars" role="group" aria-label="Uptime for ${esc(job)}">${bars.join("")}</div>`;
}

function historyMatchesBucket(entry, bucket) {
  if (!bucket) return true;
  const at = typeof entry.checked_at === "string" ? entry.checked_at : "";
  if (!at) return false;
  if (bucket.includes("T")) return at.startsWith(bucket);
  if (getTimeDisplayMode() === "local") {
    const d = new Date(at);
    if (Number.isNaN(d.getTime())) return false;
    return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}` === bucket;
  }
  return at.startsWith(bucket);
}

function fleetWorkers(data) {
  const row = data?.workers;
  if (!row || typeof row !== "object" || Array.isArray(row)) return null;
  return row;
}

function workersPillLabel(row) {
  const total = Number(row?.workers_total) || 0;
  const down = Number(row?.workers_unhealthy) || 0;
  if (down > 0) return `${down} down`;
  if (total > 0 && row?.color === "green") return `${total} up`;
  return colorLabel(row?.color);
}

function healthOverviewHref(id) {
  return `#/buckets/${id}/health`;
}

function healthWorkersHref(id) {
  return `#/buckets/${id}/health/workers`;
}

function healthJobHref(id, job) {
  return `#/buckets/${id}/health/job/${encodeURIComponent(job)}`;
}

function parseHealthDetail(route) {
  const panel = String(route?.panel || "");
  if (!panel) return { kind: "overview", job: "" };
  if (panel === "workers") return { kind: "workers", job: "" };
  if (panel === "job") return { kind: "job", job: String(route?.job || "").trim() };
  return { kind: "unknown", job: "" };
}

function defaultDetailTab(kind) {
  return kind === "workers" ? "hosts" : "allocations";
}

function resolveDetailTab(kind, stored) {
  if (stored === "history") return "history";
  return defaultDetailTab(kind);
}

function openHealthWorkers(id, bucket = "") {
  state.healthSelectedBucket = bucket;
  state.healthDetailTab = bucket ? "history" : "hosts";
  navigate(healthWorkersHref(id));
}

function openHealthJob(id, job, bucket = "") {
  state.healthSelectedBucket = bucket;
  state.healthDetailTab = bucket ? "history" : "allocations";
  navigate(healthJobHref(id, job));
}

function healthRefreshHtml() {
  return `<span id="health-refresh" class="muted" role="status" aria-live="off">Last updated <span id="health-refresh-when">—</span> | Next update in <span id="health-refresh-eta">—</span> sec.</span>`;
}

function paintRefreshLine(lastUpdated, nextRefreshAt) {
  const whenHost = $("health-refresh-when");
  const eta = $("health-refresh-eta");
  if (!whenHost && !eta) return;
  const iso = lastUpdated ? lastUpdated.toISOString() : "";
  if (whenHost && whenHost.dataset.isoStamp !== iso) {
    whenHost.dataset.isoStamp = iso;
    whenHost.innerHTML = lastUpdated ? whenHtml(iso) : "—";
  }
  const secs = Math.max(0, Math.ceil((nextRefreshAt - Date.now()) / 1000));
  if (eta) eta.textContent = String(secs);
}

function paintMeta(data) {
  const meta = $("health-meta");
  if (meta && data) {
    const parts = [];
    if (data.poll_enabled) {
      parts.push(`Poll every ${data.poll_interval_seconds}s`);
    } else {
      parts.push("Scheduled polling disabled — set health.poll_interval_seconds (e.g. 60) so the strips fill");
    }
    if (data.running) parts.push("Health check running");
    meta.textContent = parts.join(" · ");
  }

  const note = $("health-deploy-note");
  if (note) {
    if (data?.deploy_in_progress) {
      note.classList.remove("hidden");
      note.textContent =
        "Deploy in progress — jobs in that deploy show no live health status.";
    } else {
      note.classList.add("hidden");
      note.textContent = "";
    }
  }
}

function paintBanner(data) {
  const box = $("health-banner");
  if (!box) return;
  const banner = BANNERS[data?.banner] || BANNERS.unknown;
  let label = banner.label;
  if (banner === BANNERS.unknown && data && !data.poll_enabled) {
    label =
      "No health data yet — set health.poll_interval_seconds (e.g. 60) so the strips fill";
  }
  box.className = `panel health-banner ${colorClass(banner.color)}`;
  box.innerHTML = `
      <span class="health-banner-dot health-dot ${colorClass(banner.color)}" aria-hidden="true"></span>
      <span class="health-banner-text">${esc(label)}</span>`;
}

function paintWindows(selectedWindow, uptime) {
  const host = $("health-windows");
  const caption = $("health-window-caption");
  const window = windowByKey(selectedWindow);
  if (caption) {
    caption.textContent = windowCaption(window);
    caption.title = windowCaptionTitle(window);
    caption.setAttribute("aria-label", windowCaptionAria());
  }
  if (!host) return;
  const values = uptime && typeof uptime === "object" ? uptime : {};
  host.innerHTML = HEALTH_WINDOWS.map((w) => {
    const selected = w.key === selectedWindow;
    return `
        <button type="button" class="health-window-tab" role="radio" id="health-window-${esc(w.key)}" data-health-window="${esc(w.key)}" aria-checked="${selected ? "true" : "false"}">
          <span class="health-window-value">${esc(overallUptimeText(values[w.key]))}</span>
          <span class="health-window-label">${esc(w.label)}</span>
        </button>`;
  }).join("");
}

function healthRunButtons() {
  return `
      <div class="row-gap">
        <button type="button" class="btn" data-health-run>Run now</button>
        <button type="button" class="btn btn-ghost" data-health-run-verbose>Run now (verbose)</button>
      </div>`;
}

function bindHealthRun(id, refresh) {
  const runHealth = (verbose) => {
    runAction({
      bucketId: id,
      label: "Health",
      exclusive: false,
      startedMessage: verbose ? "Health check (verbose) started" : "Health check started",
      request: () =>
        api(`/api/buckets/${id}/health_check`, {
          method: "POST",
          body: JSON.stringify(verbose ? { verbose: true } : {}),
        }),
      onSuccess: () => refresh(),
    }).catch(() => {});
  };
  $("app").querySelector("[data-health-run]")?.addEventListener("click", () => runHealth(false));
  $("app")
    .querySelector("[data-health-run-verbose]")
    ?.addEventListener("click", () => runHealth(true));
}

function startHealthTimers({ id, renderGen, refresh, onTick, onTimeDisplay }) {
  let pollTimer = null;
  let countdownTimer = null;
  const onMode = () => {
    if (stale()) {
      stopTimers();
      return;
    }
    onTimeDisplay?.();
  };
  const stopTimers = () => {
    if (pollTimer != null) clearInterval(pollTimer);
    if (countdownTimer != null) clearInterval(countdownTimer);
    pollTimer = null;
    countdownTimer = null;
    window.removeEventListener("kive:time-display", onMode);
    if (state.healthReload === refresh) state.healthReload = null;
  };
  const stale = () =>
    state.healthRenderGen !== renderGen ||
    state.route?.tab !== "health" ||
    state.route?.id !== id;

  state.healthReload = refresh;
  pollTimer = setInterval(() => {
    if (stale()) {
      stopTimers();
      return;
    }
    refresh().catch(() => {});
  }, HEALTH_POLL_MS);
  countdownTimer = setInterval(() => {
    if (stale()) {
      stopTimers();
      return;
    }
    onTick();
  }, 1000);
  window.addEventListener("kive:time-display", onMode);
}

function bindActivity(root, id) {
  root?.addEventListener("click", (ev) => {
    const btn = ev.target.closest("[data-health-run-id]");
    if (!btn?.dataset.healthRunId) return;
    import("../logs.js").then(({ loadRunHistory }) => {
      loadRunHistory(id, btn.dataset.healthRunId, { pin: true }).catch(() => {});
    });
  });
}

function unknownHealthHtml(id) {
  return `
    <div class="health-detail-page">
      <nav class="health-detail-back" aria-label="Health">
        <a href="${esc(healthOverviewHref(id))}" data-link>Health</a>
      </nav>
      ${emptyStateHtml({
        title: "Job not found",
        body: "This health details link does not match a workers or job check.",
        actions: [{ label: "Back to Health", href: healthOverviewHref(id), primary: true }],
      })}
    </div>`;
}

async function renderHealthOverview(id, renderGen) {
  $("app").innerHTML = `
    <div class="page-head">
      <div>
        <h1>Health</h1>
        <p class="lead">Status page fed by background health samples.</p>
      </div>
      ${healthRunButtons()}
    </div>
    <div class="health-refresh-row">
      ${healthRefreshHtml()}
      <span id="health-meta" class="muted"></span>
    </div>
    <div id="health-deploy-note" class="hidden callout callout-warn section-note"></div>

    <div id="health-banner" class="panel health-banner">
      <span class="health-banner-dot health-dot none" aria-hidden="true"></span>
      <span class="health-banner-text">Loading status…</span>
    </div>

    <div class="panel health-uptime-panel">
      <div class="panel-head health-uptime-head">
        <div>
          <h2 class="flush">Uptime</h2>
          ${healthWindowCaptionHtml()}
        </div>
        <div id="health-windows" class="health-window-tabs" role="radiogroup" aria-label="Uptime window"></div>
      </div>
      <div id="health-uptime-rows" class="health-uptime-rows"></div>
      ${pagerHtml("health-jobs")}
    </div>
  `;

  let selectedWindow = windowByKey(state.healthWindow).key;
  state.healthWindow = selectedWindow;
  let summaryCache = null;
  const jobsPager = createPager("health-jobs");
  let lastUpdated = null;
  let nextRefreshAt = 0;

  const paintUptimeRows = (data) => {
    const host = $("health-uptime-rows");
    if (!host) return;
    const window = windowByKey(selectedWindow);
    const workers = fleetWorkers(data);
    const jobs = Array.isArray(data?.jobs) ? data.jobs : [];
    if (!workers && !jobs.length) {
      const hint =
        data && !data.poll_enabled
          ? " Set health.poll_interval_seconds (e.g. 60) so the strips fill."
          : "";
      host.innerHTML = `<p class="muted health-uptime-empty">No workers or jobs with health checks configured.${hint}</p>`;
      jobsPager.paintControls("jobs", { total: 0, page: 0, pages: 1, items: [] });
      return;
    }
    const parts = [];
    if (workers) {
      const uptime = workers.uptime && typeof workers.uptime === "object" ? workers.uptime : {};
      const barRow = { ...workers, job: "workers" };
      parts.push(`<div class="health-uptime-group" role="presentation"><h3 class="health-uptime-group-title">Workers</h3></div>`);
      parts.push(`
        <div class="health-uptime-row" data-health-workers>
          <button type="button" class="health-uptime-name" data-health-workers>Workers</button>
          <span class="health-uptime-pct">${esc(uptimeText(uptime[window.key]))}</span>
          ${barsHtml(barRow, window, "")}
          <span class="health-uptime-state">${statusPill(workers.color, workersPillLabel(workers))}</span>
        </div>`);
    }
    if (jobs.length) {
      const ranked = [...jobs].sort(compareHealthJobs);
      const sliced = jobsPager.slice(ranked);
      parts.push(`<div class="health-uptime-group" role="presentation"><h3 class="health-uptime-group-title">Jobs</h3></div>`);
      for (const row of sliced.items) {
        const job = String(row.job || "");
        const reason = reasonLabel(row.reason);
        const uptime = row.uptime && typeof row.uptime === "object" ? row.uptime : {};
        parts.push(`
          <div class="health-uptime-row" data-health-job="${esc(job)}">
            <button type="button" class="health-uptime-name mono" data-health-job="${esc(job)}">${esc(job)}</button>
            <span class="health-uptime-pct">${esc(uptimeText(uptime[window.key]))}</span>
            ${barsHtml(row, window, "")}
            <span class="health-uptime-state">${statusPill(row.color, reason || colorLabel(row.color))}</span>
          </div>`);
      }
      jobsPager.paintControls("jobs", sliced);
      if (sliced.pages <= 1) $("health-jobs-pager")?.classList.add("hidden");
    } else if (workers) {
      parts.push(`<p class="muted health-uptime-empty">No jobs with health checks configured.</p>`);
      jobsPager.paintControls("jobs", { total: 0, page: 0, pages: 1, items: [] });
    }
    host.innerHTML = parts.join("");
  };

  const refresh = async () => {
    try {
      summaryCache = await api(healthStatusURL(id));
      if (state.healthRenderGen !== renderGen) return;
      lastUpdated = new Date();
      nextRefreshAt = Date.now() + HEALTH_POLL_MS;
      paintRefreshLine(lastUpdated, nextRefreshAt);
      paintMeta(summaryCache);
      paintBanner(summaryCache);
      paintWindows(selectedWindow, summaryCache?.overall_uptime);
      paintUptimeRows(summaryCache);
    } catch (e) {
      if (state.healthRenderGen !== renderGen) return;
      toast(e.message, "err");
    }
  };

  const selectWindow = (key) => {
    selectedWindow = windowByKey(key).key;
    state.healthWindow = selectedWindow;
    state.healthSelectedBucket = "";
    paintWindows(selectedWindow, summaryCache?.overall_uptime);
    paintUptimeRows(summaryCache || { jobs: [] });
  };

  jobsPager.bind(() => paintUptimeRows(summaryCache || { jobs: [] }));
  $("health-windows")?.addEventListener("click", (ev) => {
    const tab = ev.target.closest("[data-health-window]");
    if (!tab) return;
    selectWindow(tab.dataset.healthWindow || DEFAULT_WINDOW);
  });
  $("health-uptime-rows")?.addEventListener("click", (ev) => {
    const bar = ev.target.closest("[data-health-bucket]");
    if (bar) {
      ev.preventDefault();
      if (bar.closest("[data-health-workers]")) {
        openHealthWorkers(id, bar.dataset.healthBucket || "");
        return;
      }
      openHealthJob(id, bar.dataset.healthJob || "", bar.dataset.healthBucket || "");
      return;
    }
    if (ev.target.closest("[data-health-workers]")) {
      openHealthWorkers(id);
      return;
    }
    const row = ev.target.closest("[data-health-job]");
    if (!row) return;
    openHealthJob(id, row.dataset.healthJob || "");
  });

  bindWindowCaptionToggle();
  bindHealthRun(id, refresh);
  await refresh();
  if (state.healthRenderGen !== renderGen) return;
  startHealthTimers({
    id,
    renderGen,
    refresh,
    onTick: () => paintRefreshLine(lastUpdated, nextRefreshAt),
    onTimeDisplay: () => {
      refresh().catch(() => {});
    },
  });
}

async function renderHealthDetail(id, detail, renderGen) {
  if (detail.kind === "unknown" || (detail.kind === "job" && !detail.job)) {
    $("app").innerHTML = unknownHealthHtml(id);
    return;
  }

  const isWorkers = detail.kind === "workers";
  const title = isWorkers ? "Workers" : detail.job;
  const hostsTab = isWorkers ? "hosts" : "allocations";
  const hostsLabel = isWorkers ? "Hosts" : "Allocations";
  const initialTab = resolveDetailTab(detail.kind, state.healthDetailTab);
  state.healthDetailTab = initialTab;
  let selectedWindow = windowByKey(state.healthWindow).key;
  state.healthWindow = selectedWindow;
  let selectedBucket = typeof state.healthSelectedBucket === "string" ? state.healthSelectedBucket : "";
  let summaryCache = null;
  let detailCache = null;
  const historyPager = createPager("health-history");
  let lastUpdated = null;
  let nextRefreshAt = 0;
  let showTab = () => {};
  let disposed = false;

  const titleHtml = isWorkers
    ? esc(title)
    : `<span class="mono">${esc(title)}</span>`;

  $("app").innerHTML = `
    <div class="health-detail-page">
      <nav class="health-detail-back" aria-label="Health">
        <a href="${esc(healthOverviewHref(id))}" data-link>Health</a>
      </nav>
      <div class="page-head">
        <div>
          <div class="health-detail-title">
            <h1>${titleHtml}</h1>
            <span id="health-detail-pill"></span>
          </div>
          <p id="health-detail-lead" class="lead">Loading…</p>
        </div>
        ${healthRunButtons()}
      </div>
      <div class="health-refresh-row">
        ${healthRefreshHtml()}
        <span id="health-meta" class="muted"></span>
      </div>
      <div id="health-deploy-note" class="hidden callout callout-warn section-note"></div>

      <div class="panel health-uptime-panel">
        <div class="panel-head health-uptime-head">
          <div>
            <h2 class="flush">Uptime</h2>
            ${healthWindowCaptionHtml()}
          </div>
          <div id="health-windows" class="health-window-tabs" role="radiogroup" aria-label="Uptime window"></div>
        </div>
        <div id="health-uptime-rows" class="health-uptime-rows"></div>
      </div>

      <div class="tabs" role="tablist" aria-label="${esc(title)} health">
        <button type="button" class="tab${initialTab === hostsTab ? " active" : ""}" data-health-tab="${esc(hostsTab)}" role="tab" aria-selected="${initialTab === hostsTab ? "true" : "false"}">${esc(hostsLabel)}</button>
        <button type="button" class="tab${initialTab === "history" ? " active" : ""}" data-health-tab="history" role="tab" aria-selected="${initialTab === "history" ? "true" : "false"}">History</button>
      </div>
      <div class="panel${initialTab === hostsTab ? "" : " hidden"}" data-health-pane="${esc(hostsTab)}" ${initialTab === hostsTab ? "" : "hidden"}>
        <div id="health-hosts-body"><p class="muted">Loading…</p></div>
      </div>
      <div class="panel${initialTab === "history" ? "" : " hidden"}" data-health-pane="history" ${initialTab === "history" ? "" : "hidden"}>
        <div id="health-history-body"><p class="muted">Loading…</p></div>
      </div>
    </div>
  `;

  const { show } = bindTabs({
    root: $("app"),
    tabAttr: "health-tab",
    paneAttr: "health-pane",
    onChange: (tab) => {
      state.healthDetailTab = tab;
    },
  });
  showTab = show;
  showTab(initialTab);

  const entityRow = () => {
    if (isWorkers) {
      const workers = fleetWorkers(summaryCache);
      return workers ? { ...workers, job: "workers" } : null;
    }
    const jobs = Array.isArray(summaryCache?.jobs) ? summaryCache.jobs : [];
    return jobs.find((row) => String(row.job || "") === detail.job) || null;
  };

  const paintStrip = () => {
    const host = $("health-uptime-rows");
    if (!host) return;
    const window = windowByKey(selectedWindow);
    const row = entityRow();
    if (!row) {
      host.innerHTML = `<p class="muted health-uptime-empty">No uptime samples yet.</p>`;
      return;
    }
    const uptime = row.uptime && typeof row.uptime === "object" ? row.uptime : {};
    const workersAttr = isWorkers ? " data-health-workers" : "";
    const jobAttr = isWorkers ? "" : ` data-health-job="${esc(detail.job)}"`;
    host.innerHTML = `
      <div class="health-uptime-row selected"${workersAttr}${jobAttr}>
        <span class="health-uptime-name${isWorkers ? "" : " mono"}">${esc(isWorkers ? "Workers" : detail.job)}</span>
        <span class="health-uptime-pct">${esc(uptimeText(uptime[window.key]))}</span>
        ${barsHtml(row, window, selectedBucket)}
        <span class="health-uptime-state">${statusPill(
          row.color,
          isWorkers ? workersPillLabel(row) : reasonLabel(row.reason) || colorLabel(row.color)
        )}</span>
      </div>`;
  };

  const paintHead = () => {
    const pill = $("health-detail-pill");
    const lead = $("health-detail-lead");
    const row = entityRow();
    const data = detailCache;
    const color = data?.color || row?.color;
    const label = isWorkers
      ? workersPillLabel(data || row)
      : reasonLabel(data?.reason || row?.reason) || colorLabel(color);
    if (pill) pill.innerHTML = statusPill(color, label);
    if (lead) {
      if (isWorkers) {
        lead.textContent = "SSH reachability on ssh.port";
      } else {
        const allocs = Array.isArray(data?.allocations) ? data.allocations : [];
        const healthy = allocs.filter((a) => a.status === "healthy").length;
        lead.textContent = allocs.length
          ? `${healthy} of ${allocs.length} allocation${allocs.length === 1 ? "" : "s"} healthy`
          : "No deployed allocations.";
      }
    }
  };

  const paintHosts = () => {
    const box = $("health-hosts-body");
    if (!box) return;
    if (!detailCache) {
      box.innerHTML = `<p class="muted">Loading…</p>`;
      return;
    }
    if (isWorkers) {
      const hosts = Array.isArray(detailCache.hosts) ? detailCache.hosts : [];
      const hostRows = hosts.length
        ? hosts
            .map(
              (h) => `
          <tr>
            <td class="mono">${esc(h.worker_ip || "—")}</td>
            <td>${statusPill(h.color, colorLabel(h.color))}</td>
            <td class="muted">${esc(h.detail || allocStatusLabel(h.status))}</td>
          </tr>`
            )
            .join("")
        : `<tr><td colspan="3" class="muted">No catalog workers.</td></tr>`;
      box.innerHTML = `
      <div class="table-scroll" role="region" aria-label="Worker SSH health">
        <table class="data">
          <thead><tr><th>Worker</th><th>Status</th><th>Detail</th></tr></thead>
          <tbody>${hostRows}</tbody>
        </table>
      </div>`;
      return;
    }
    const allocs = Array.isArray(detailCache.allocations) ? detailCache.allocations : [];
    const allocRows = allocs.length
      ? allocs
          .map(
            (a) => `
          <tr>
            <td class="mono">${esc(a.worker_ip || "—")}</td>
            <td>${statusPill(a.color, allocStatusLabel(a.status))}</td>
            <td>${esc(a.liveness || "—")} / ${esc(a.readiness || "—")}</td>
            <td class="muted">${esc(a.detail || "—")}</td>
          </tr>`
          )
          .join("")
      : `<tr><td colspan="4" class="muted">No deployed allocations.</td></tr>`;
    box.innerHTML = `
      <div class="table-scroll" role="region" aria-label="Allocation health">
        <table class="data">
          <thead><tr><th>Worker</th><th>Status</th><th>Liveness / Readiness</th><th>Detail</th></tr></thead>
          <tbody>${allocRows}</tbody>
        </table>
      </div>`;
  };

  const paintHistory = () => {
    const box = $("health-history-body");
    if (!box) return;
    if (!detailCache) {
      box.innerHTML = `<p class="muted">Loading…</p>`;
      return;
    }
    const history = Array.isArray(detailCache.history) ? detailCache.history : [];
    const filtered = history.filter((h) => historyMatchesBucket(h, selectedBucket));
    const sliced = historyPager.slice(filtered);
    const historyRows = sliced.total
      ? sliced.items
          .map((h) => {
            if (isWorkers) {
              return `
          <li class="health-history-item">
            ${statusPill(h.color, colorLabel(h.color))}
            <span class="mono">${esc(h.worker_ip || "")}</span>
            <span class="muted">${whenHtml(h.checked_at)}</span>
            <span class="muted">${esc(h.detail || allocStatusLabel(h.status))}</span>
            <button type="button" class="btn btn-ghost btn-sm" data-health-run-id="${esc(h.run_id || "")}">Activity</button>
          </li>`;
            }
            const healthy = Number(h.allocations_healthy) || 0;
            const unhealthy = Number(h.allocations_unhealthy) || 0;
            return `
          <li class="health-history-item">
            ${statusPill(h.color, colorLabel(h.color))}
            <span class="muted">${whenHtml(h.checked_at)}</span>
            <span class="muted">${esc(String(healthy))}/${esc(String(healthy + unhealthy))} healthy</span>
            <button type="button" class="btn btn-ghost btn-sm" data-health-run-id="${esc(h.run_id || "")}">Activity</button>
          </li>`;
          })
          .join("")
      : `<li class="muted">${
          selectedBucket
            ? "No checks in this window in the recent history."
            : "No history yet."
        }</li>`;
    const historyTitle = selectedBucket
      ? `History — ${bucketLabel(selectedBucket)}`
      : "History";
    box.innerHTML = `
      <h4 class="flush">${esc(historyTitle)}</h4>
      <ul class="health-history-list">${historyRows}</ul>
      ${pagerHtml("health-history")}`;
    historyPager.paintControls("checks", sliced);
    if (sliced.pages <= 1) $("health-history-pager")?.classList.add("hidden");
    historyPager.bind(() => paintHistory());
  };

  const paintUnknownJob = () => {
    disposed = true;
    $("app").innerHTML = unknownHealthHtml(id);
  };

  const refresh = async () => {
    try {
      const detailPath = isWorkers
        ? healthStatusURL(id, "/workers")
        : healthStatusURL(id, `/${encodeURIComponent(detail.job)}`);
      const [summary, body] = await Promise.all([
        api(healthStatusURL(id)),
        api(detailPath),
      ]);
      if (state.healthRenderGen !== renderGen) return;
      summaryCache = summary;
      lastUpdated = new Date();
      nextRefreshAt = Date.now() + HEALTH_POLL_MS;
      if (!isWorkers) {
        const jobs = Array.isArray(summary?.jobs) ? summary.jobs : [];
        const found = jobs.some((row) => String(row.job || "") === detail.job);
        if (!found) {
          paintUnknownJob();
          return;
        }
      }
      detailCache = body;
      paintRefreshLine(lastUpdated, nextRefreshAt);
      paintMeta(summaryCache);
      const row = entityRow();
      const uptime = row?.uptime && typeof row.uptime === "object" ? row.uptime : {};
      paintWindows(selectedWindow, uptime);
      paintStrip();
      paintHead();
      paintHosts();
      paintHistory();
    } catch (e) {
      if (state.healthRenderGen !== renderGen) return;
      toast(e.message, "err");
      if (!isWorkers && !detailCache) {
        detailCache = { color: "gray", reason: "never_checked", allocations: [], history: [] };
        paintHead();
        paintHosts();
        paintHistory();
      } else if (isWorkers && !detailCache) {
        detailCache = { color: "gray", reason: "never_checked", history: [] };
        paintHead();
        paintHosts();
        paintHistory();
      }
    }
  };

  const selectWindow = (key) => {
    selectedWindow = windowByKey(key).key;
    selectedBucket = "";
    state.healthWindow = selectedWindow;
    state.healthSelectedBucket = "";
    const row = entityRow();
    const uptime = row?.uptime && typeof row.uptime === "object" ? row.uptime : {};
    paintWindows(selectedWindow, uptime);
    paintStrip();
    paintHistory();
  };

  $("health-windows")?.addEventListener("click", (ev) => {
    const tab = ev.target.closest("[data-health-window]");
    if (!tab) return;
    selectWindow(tab.dataset.healthWindow || DEFAULT_WINDOW);
  });
  $("health-uptime-rows")?.addEventListener("click", (ev) => {
    const bar = ev.target.closest("[data-health-bucket]");
    if (!bar) return;
    ev.preventDefault();
    selectedBucket = bar.dataset.healthBucket || "";
    state.healthSelectedBucket = selectedBucket;
    state.healthDetailTab = "history";
    historyPager.reset();
    paintStrip();
    showTab("history");
    paintHistory();
  });

  bindWindowCaptionToggle();
  bindHealthRun(id, refresh);
  bindActivity($("app")?.querySelector(".health-detail-page"), id);
  await refresh();
  if (disposed || state.healthRenderGen !== renderGen) return;
  startHealthTimers({
    id,
    renderGen,
    refresh,
    onTick: () => paintRefreshLine(lastUpdated, nextRefreshAt),
    onTimeDisplay: () => {
      refresh().catch(() => {});
    },
  });
}

export async function renderHealth() {
  const id = state.bucket.id;
  const renderGen = (state.healthRenderGen = (state.healthRenderGen || 0) + 1);
  const detail = parseHealthDetail(state.route);
  if (detail.kind === "overview") {
    await renderHealthOverview(id, renderGen);
    return;
  }
  await renderHealthDetail(id, detail, renderGen);
}
