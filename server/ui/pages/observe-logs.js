// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { api } from "../api.js";
import { state } from "../state.js";
import {
  $,
  emptyStateHtml,
  esc,
  getTimeDisplayMode,
  toast,
  toggleTimeDisplayMode,
  whenHtml,
} from "../ui-kit.js";
import { readObserveContext, writeObserveContext } from "../observe-context.js";
import { observeChromeHtml, observeLogsHref } from "./observe.js";

// Guided-mode presets are resolved server-side (job/allocation/time-range are
// sent as fields, never concatenated into SQL text client-side) — see
// observePresetErrors in server/observe_clickhouse.go.
const PRESETS = {
  recent: { label: "All" },
  errors: { label: "Errors" },
};

const TIME_RANGES = [
  { id: "15m", label: "15m", ms: 15 * 60 * 1000 },
  { id: "1h", label: "1h", ms: 60 * 60 * 1000 },
  { id: "6h", label: "6h", ms: 6 * 60 * 60 * 1000 },
  { id: "24h", label: "24h", ms: 24 * 60 * 60 * 1000 },
  { id: "7d", label: "7d", ms: 7 * 24 * 60 * 60 * 1000 },
  { id: "custom", label: "Custom", ms: null },
];

function pad2(n) {
  return String(n).padStart(2, "0");
}

function toLocalInputValue(d) {
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}T${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
}

/** Date → ClickHouse UTC DateTime string. */
function dateToClickHouseUTC(d) {
  return `${d.getUTCFullYear()}-${pad2(d.getUTCMonth() + 1)}-${pad2(d.getUTCDate())} ${pad2(d.getUTCHours())}:${pad2(d.getUTCMinutes())}:${pad2(d.getUTCSeconds())}`;
}

/** Local datetime-local value → ClickHouse UTC DateTime string. */
function localInputToClickHouseUTC(value) {
  const raw = String(value || "").trim();
  const m = raw.match(/^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})(?::(\d{2}))?$/);
  if (!m) return "";
  const d = new Date(
    Number(m[1]),
    Number(m[2]) - 1,
    Number(m[3]),
    Number(m[4]),
    Number(m[5]),
    Number(m[6] || "0")
  );
  if (Number.isNaN(d.getTime())) return "";
  return dateToClickHouseUTC(d);
}

function formatUTCClock(d) {
  return `${pad2(d.getUTCHours())}:${pad2(d.getUTCMinutes())}`;
}

function formatLocalClock(d) {
  return `${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
}

function localZoneShort(d = new Date()) {
  try {
    const parts = new Intl.DateTimeFormat(undefined, { timeZoneName: "short" }).formatToParts(d);
    return (parts.find((p) => p.type === "timeZoneName") || {}).value || "local";
  } catch {
    return "local";
  }
}

function localZoneIana() {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "";
  } catch {
    return "";
  }
}

function formatUTCRangeLabel(from, to) {
  const sameDay =
    from.getUTCFullYear() === to.getUTCFullYear() &&
    from.getUTCMonth() === to.getUTCMonth() &&
    from.getUTCDate() === to.getUTCDate();
  const day = `${from.getUTCFullYear()}-${pad2(from.getUTCMonth() + 1)}-${pad2(from.getUTCDate())}`;
  if (sameDay) {
    return `${formatUTCClock(from)}–${formatUTCClock(to)} UTC`;
  }
  return `${day} ${formatUTCClock(from)} → ${to.getUTCFullYear()}-${pad2(to.getUTCMonth() + 1)}-${pad2(to.getUTCDate())} ${formatUTCClock(to)} UTC`;
}

function formatLocalRangeLabel(from, to, { withIana = false } = {}) {
  const zone = localZoneShort(from);
  const iana = withIana ? localZoneIana() : "";
  const zoneLabel = iana ? `${zone} (${iana})` : zone;
  const sameDay =
    from.getFullYear() === to.getFullYear() &&
    from.getMonth() === to.getMonth() &&
    from.getDate() === to.getDate();
  const day = `${from.getFullYear()}-${pad2(from.getMonth() + 1)}-${pad2(from.getDate())}`;
  if (sameDay) {
    return `${formatLocalClock(from)}–${formatLocalClock(to)} ${zoneLabel}`;
  }
  return `${day} ${formatLocalClock(from)} → ${to.getFullYear()}-${pad2(to.getMonth() + 1)}-${pad2(to.getDate())} ${formatLocalClock(to)} ${zoneLabel}`;
}

function formatRangeLabel(from, to) {
  return getTimeDisplayMode() === "local" ? formatLocalRangeLabel(from, to) : formatUTCRangeLabel(from, to);
}

/** ClickHouse UTC DateTime string → ISO-8601 with Z (treat as UTC). */
function clickHouseUTCToIso(raw) {
  const text = String(raw || "").trim();
  const m = text.match(/^(\d{4}-\d{2}-\d{2})[ T](\d{2}:\d{2}:\d{2})(\.\d+)?/);
  if (!m) return "";
  const frac = m[3] || "";
  return `${m[1]}T${m[2]}${frac}Z`;
}

const LIVE_MAX_ROWS = 200;
const AUTO_LOAD_POLL_MS = 5000;
const MSG_PREVIEW_CHARS = 400;
const PAINT_CHUNK_SIZE = 40;
const OBSERVE_CACHE_TTL_MS = 30 * 60 * 1000;
const OBSERVE_CACHE_VERSION = 1;

/** @type {WeakMap<Element, string>} */
const msgFullText = new WeakMap();

/** Latest paintTimeSummary for the mounted observe-logs page. */
let paintObserveTimeSummary = null;

function ensureObserveTimeDisplayListener() {
  if (ensureObserveTimeDisplayListener.bound) return;
  ensureObserveTimeDisplayListener.bound = true;
  window.addEventListener("kive:time-display", () => {
    paintObserveTimeSummary?.();
  });
}

function messagePreview(text) {
  const full = String(text || "");
  if (full.length <= MSG_PREVIEW_CHARS) {
    return { full, preview: full, truncated: false };
  }
  return { full, preview: full.slice(0, MSG_PREVIEW_CHARS), truncated: true };
}

function colIndex(indexByName, name) {
  if (indexByName.has(name)) return indexByName.get(name);
  const lower = String(name).toLowerCase();
  for (const [col, i] of indexByName) {
    if (String(col).toLowerCase() === lower) return i;
  }
  return undefined;
}

function rowFingerprint(row, indexByName) {
  const cells = Array.isArray(row) ? row : [];
  return ["Timestamp", "job", "source_ip", "Body"]
    .map((name) => cellText(cells[colIndex(indexByName, name)]))
    .join("\0");
}

function timestampFromRow(row, rawColumns) {
  const idx = rawColumns.findIndex((c) => String(c).toLowerCase() === "timestamp");
  if (idx < 0 || !Array.isArray(row)) return "";
  return cellText(row[idx]);
}

function cellText(v) {
  if (v == null) return "";
  if (typeof v === "object") {
    try {
      return JSON.stringify(v);
    } catch {
      return String(v);
    }
  }
  return String(v);
}

function formatTimestampParts(raw) {
  const text = cellText(raw);
  if (!text) return { date: "", time: text };
  const m = text.match(/^(\d{4}-\d{2}-\d{2})[ T](\d{2}:\d{2}:\d{2})(\.\d+)?/);
  if (!m) return { date: "", time: text };
  const frac = m[3] ? m[3].slice(0, 4) : "";
  return { date: `${m[1]} (UTC)`, time: `${m[2]}${frac}` };
}

function bodyTone(text) {
  // Only scan a prefix — full bodies can be multi‑KB JSON.
  const u = String(text || "").slice(0, 512).toUpperCase();
  if (u.includes("[ERROR]") || /\bERROR\b/.test(u) || u.includes("LEVEL=ERROR")) return "err";
  if (u.includes("[WARN]") || /\bWARN(ING)?\b/.test(u) || u.includes("LEVEL=WARN")) return "warn";
  return "";
}

function scheduleIdle(fn) {
  if (typeof requestIdleCallback === "function") {
    return requestIdleCallback(() => fn(), { timeout: 120 });
  }
  return requestAnimationFrame(fn);
}

function friendlyColLabel(name) {
  const n = String(name || "").toLowerCase();
  if (n === "timestamp") return "Time";
  if (n === "body") return "Message";
  if (n === "source_ip") return "IP";
  if (n === "servicename") return "Service";
  if (n === "job") return "Job";
  return name;
}

let syncObserveMessages = () => {};
let onObserveExpandChange = () => {};
let resizeSyncTimer = 0;

function fullMessageText(msg) {
  return msgFullText.get(msg) ?? msg.textContent ?? "";
}

function syncMessageExpandState(msg) {
  const row = msg.closest("tr");
  if (!row) return;
  const full = fullMessageText(msg);
  const previewTruncated = full.length > MSG_PREVIEW_CHARS;
  const { preview } = messagePreview(full);
  const expanded = row.classList.contains("is-expanded");
  // Skip layout reads when length already proves the row can expand.
  const overflowed =
    !expanded && !previewTruncated && msg.scrollHeight > msg.clientHeight + 1;
  const truncatable = expanded || previewTruncated || overflowed;
  msg.classList.toggle("is-truncatable", truncatable);
  if (truncatable) {
    msg.setAttribute("role", "button");
    msg.setAttribute("tabindex", "0");
    msg.setAttribute("aria-expanded", expanded ? "true" : "false");
  } else {
    msg.removeAttribute("role");
    msg.removeAttribute("tabindex");
    msg.removeAttribute("aria-expanded");
  }
  if (expanded) {
    if (msg.textContent !== full) msg.textContent = full;
  } else if (msg.textContent !== preview) {
    msg.textContent = preview;
  }
  if (truncatable) {
    msg.title = expanded ? "Click to collapse" : "Click to expand";
  } else {
    msg.removeAttribute("title");
  }
}

function toggleMessageExpand(msg) {
  const row = msg.closest("tr");
  if (!row) return;
  const full = fullMessageText(msg);
  const previewTruncated = full.length > MSG_PREVIEW_CHARS;
  const expanded = row.classList.contains("is-expanded");
  const overflowed =
    !expanded && !previewTruncated && msg.scrollHeight > msg.clientHeight + 1;
  if (!expanded && !previewTruncated && !overflowed) return;
  row.classList.toggle("is-expanded");
  syncMessageExpandState(msg);
  onObserveExpandChange();
}

/** One delegated listener for the whole tbody instead of N per-row handlers. */
function ensureObserveExpandDelegation(tbody) {
  if (!tbody || tbody.dataset.expandBound === "1") return;
  tbody.dataset.expandBound = "1";
  tbody.addEventListener("click", (e) => {
    const msg = e.target.closest?.(".observe-msg");
    if (!msg || !tbody.contains(msg) || !msg.classList.contains("is-truncatable")) return;
    const sel = window.getSelection();
    if (sel && !sel.isCollapsed && msg.contains(sel.anchorNode)) return;
    e.preventDefault();
    toggleMessageExpand(msg);
  });
  tbody.addEventListener("keydown", (e) => {
    if (e.key !== "Enter" && e.key !== " ") return;
    const msg = e.target.closest?.(".observe-msg");
    if (!msg || !tbody.contains(msg) || !msg.classList.contains("is-truncatable")) return;
    e.preventDefault();
    toggleMessageExpand(msg);
  });
}

function bindMessageExpand(root) {
  const tbody = root?.id === "observe-body" ? root : root?.closest?.("tbody") || $("observe-body");
  ensureObserveExpandDelegation(tbody);
  syncObserveMessages = () => {
    if (!tbody) return;
    tbody.querySelectorAll(".observe-msg").forEach((msg) => syncMessageExpandState(msg));
  };
  // Defer layout reads so chunk inserts can settle.
  scheduleIdle(() => {
    requestAnimationFrame(() => syncObserveMessages());
  });
}

function attachFullMessages(trs, rows, indexByName) {
  const bodyIdx = colIndex(indexByName, "Body");
  trs.forEach((tr, i) => {
    const msg = tr.querySelector(".observe-msg");
    if (!msg || bodyIdx == null) return;
    const full = cellText(Array.isArray(rows[i]) ? rows[i][bodyIdx] : "");
    msgFullText.set(msg, full);
    if (full.length > MSG_PREVIEW_CHARS) msg.classList.add("is-truncatable");
  });
}

function insertRowsHtml(body, position, html) {
  if (!html) return;
  const tpl = document.createElement("template");
  tpl.innerHTML = html;
  if (position === "afterbegin") {
    body.insertBefore(tpl.content, body.firstChild);
  } else {
    body.appendChild(tpl.content);
  }
}

function markRowsNew(trs) {
  if (!trs?.length) return;
  const reduceMotion =
    typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
  for (const tr of trs) {
    if (reduceMotion) continue;
    tr.classList.add("is-new");
    const clear = () => {
      tr.classList.remove("is-new");
      tr.removeEventListener("animationend", clear);
    };
    tr.addEventListener("animationend", clear);
    // Fallback if animationend is skipped (display:none, tab backgrounded).
    setTimeout(clear, 700);
  }
}

function observeCacheKey(bucketId) {
  return `kive.observeCache.${bucketId}`;
}

function observeFiltersKey(bucketId) {
  return `kive.observeFilters.${bucketId}`;
}

function readStoredObserveFilters(bucketId) {
  try {
    const raw = localStorage.getItem(observeFiltersKey(bucketId));
    if (!raw) return null;
    const data = JSON.parse(raw);
    if (!data || data.v !== 1) return null;
    return data;
  } catch {
    return null;
  }
}

function buildObserveRowHtml(row, columns, indexByName, { isNew = false } = {}) {
  const cells = Array.isArray(row) ? row : [];
  const bodyIdx = colIndex(indexByName, "Body");
  const fullBody = cellText(bodyIdx != null ? cells[bodyIdx] : "");
  const tone = bodyTone(fullBody);
  const { preview } = messagePreview(fullBody);
  const cls = ["observe-row", tone ? `is-${tone}` : "", isNew ? "is-new" : ""].filter(Boolean).join(" ");
  return `<tr class="${cls}">${columns
    .map((name) => {
      const raw = cellText(cells[indexByName.get(name)]);
      const n = String(name || "").toLowerCase();
      if (n === "timestamp") {
        const iso = clickHouseUTCToIso(raw);
        if (iso) {
          return `<td class="mono col-observe-ts">${whenHtml(iso, {
            className: "observe-ts-toggle",
            layout: "stacked",
          })}</td>`;
        }
        const parts = formatTimestampParts(raw);
        return `<td class="mono col-observe-ts">
          <span class="observe-time">${esc(parts.time)}</span>
          ${parts.date ? `<span class="observe-date">${esc(parts.date)}</span>` : ""}
        </td>`;
      }
      if (n === "job" || n === "servicename") {
        return `<td class="mono col-observe-svc"><span class="observe-svc">${esc(raw || "—")}</span></td>`;
      }
      if (n === "source_ip") {
        return `<td class="mono col-observe-ip"><span class="observe-ip">${esc(raw || "—")}</span></td>`;
      }
      if (n === "body") {
        const truncatable = fullBody.length > MSG_PREVIEW_CHARS;
        const truncClass = truncatable ? " is-truncatable" : "";
        const btnAttrs = truncatable
          ? ` role="button" tabindex="0" aria-expanded="false" title="Click to expand"`
          : "";
        return `<td class="observe-body-cell">
          <div class="observe-msg${truncClass}"${btnAttrs}>${esc(preview)}</div>
        </td>`;
      }
      return `<td class="mono ${esc(colClass(name))}"><span class="cell-clip">${esc(raw)}</span></td>`;
    })
    .join("")}</tr>`;
}

if (typeof window !== "undefined") {
  window.addEventListener("resize", () => {
    clearTimeout(resizeSyncTimer);
    resizeSyncTimer = setTimeout(() => syncObserveMessages(), 120);
  });
}

function colClass(name) {
  const n = String(name || "").toLowerCase();
  if (n === "timestamp") return "col-observe-ts";
  if (n === "job" || n === "servicename") return "col-observe-svc";
  if (n === "body") return "col-observe-body";
  if (n === "source_ip") return "col-observe-ip";
  return "";
}

/** Prefer Time · Job · IP · Message; drop empty optional columns. */
function orderObserveColumns(columns, rows) {
  const preferred = ["Timestamp", "job", "source_ip", "Body", "ServiceName"];
  const lower = new Map(columns.map((c) => [String(c).toLowerCase(), c]));
  const indexByName = new Map(columns.map((c, i) => [c, i]));
  const out = [];
  for (const p of preferred) {
    const hit = lower.get(p.toLowerCase());
    if (hit != null) out.push(hit);
  }
  for (const c of columns) {
    if (!out.includes(c)) out.push(c);
  }
  return out.filter((c) => {
    const n = String(c).toLowerCase();
    // Always show job; hide other optional columns when the whole page is dashes.
    if (n === "job") return true;
    if (n !== "servicename") return true;
    const idx = indexByName.get(c);
    if (idx == null || !rows.length) return false;
    return rows.some((row) => {
      const v = cellText(Array.isArray(row) ? row[idx] : "");
      return v && v !== "—" && v !== "-";
    });
  });
}

export async function renderObserveLogs() {
  onObserveExpandChange = () => {};
  const id = state.bucket.id;
  state.observeLogsAbort?.abort();
  state.observeLogsAbort = new AbortController();
  const abortSignal = state.observeLogsAbort.signal;
  let statusError = null;
  const [status, jobsRaw, allocsRaw] = await Promise.all([
    api(`/api/buckets/${id}/observe/clickhouse`, { signal: abortSignal }).catch((err) => {
      if (err?.name === "AbortError") return null;
      statusError = err?.message || String(err);
      return null;
    }),
    api(`/api/buckets/${id}/cat/jobs`, { signal: abortSignal }).catch(() => []),
    api(`/api/buckets/${id}/cat/allocations`, { signal: abortSignal }).catch(() => []),
  ]);
  if (abortSignal.aborted) return;

  // Workspace jobs stay listed as live. A job that only remains as allocation
  // public ids (until kive gc deletes them) is still selectable, marked removed.
  const liveJobs = (Array.isArray(jobsRaw) ? jobsRaw : [])
    .map((j) => (typeof j === "string" ? j : j.name || ""))
    .filter(Boolean);
  const allocs = (Array.isArray(allocsRaw) ? allocsRaw : []).filter((a) => a);
  const liveJobSet = new Set(liveJobs);
  const removedJobNames = new Set();
  for (const a of allocs) {
    if (a.removed && a.job && !liveJobSet.has(a.job)) removedJobNames.add(a.job);
  }
  const jobs = [...new Set([...liveJobs, ...removedJobNames])].sort((a, b) => a.localeCompare(b));
  const storedFilters = readStoredObserveFilters(id);
  const routeQuery = state.route?.query;
  const queryFilters = {
    job: routeQuery?.get("job") || "",
    allocation: routeQuery?.get("allocation") || "",
    search: routeQuery?.get("q") || "",
    preset: routeQuery?.get("preset") || "",
    range: routeQuery?.get("range") || "",
    from: routeQuery?.get("from") || "",
    to: routeQuery?.get("to") || "",
  };
  const ctxFilters = readObserveContext(id);
  const pickFilter = (key) => queryFilters[key] || storedFilters?.[key] || ctxFilters[key] || "";
  let activePreset = Object.prototype.hasOwnProperty.call(PRESETS, pickFilter("preset"))
    ? pickFilter("preset")
    : "recent";
  let activeRange = TIME_RANGES.some((r) => r.id === pickFilter("range")) ? pickFilter("range") : "1h";
  let advanced = false;
  let running = false;
  let pendingQuery = null;
  let liveRawColumns = [];
  let liveRows = [];
  let watermark = "";
  let polling = false;
  let paintGen = 0;

  if (state.observePollTimer != null) {
    clearInterval(state.observePollTimer);
    state.observePollTimer = null;
  }

  const sourceHint =
    status?.source === "bucket"
      ? "Using this bucket’s ClickHouse"
      : status?.source === "server"
        ? "Using server ClickHouse"
        : "";

  const headExtra = status?.configured
    ? `<span class="observe-conn ${status.ok ? "is-ok" : "is-warn"}" title="${esc(status.error || sourceHint)}">${esc(
        status.ok ? sourceHint || "Connected" : "ClickHouse unreachable"
      )}</span>`
    : "";

  $("app").innerHTML = `
    ${observeChromeHtml({ panel: "logs", headExtra })}
    <div id="observe-empty" class="hidden"></div>
    <div id="observe-chrome" class="observe-chrome">
      <div class="panel observe-filters">
        <div class="observe-toolbar" role="toolbar" aria-label="Log filters">
          <div class="observe-toolbar-row observe-guided">
            <select id="observe-job" class="observe-select" aria-label="Job">
              <option value="">All jobs</option>
              ${jobs
                .map((j) => {
                  const label = removedJobNames.has(j) ? `${j} (removed)` : j;
                  return `<option value="${esc(j)}">${esc(label)}</option>`;
                })
                .join("")}
            </select>
            <select id="observe-allocation" class="observe-select observe-select-alloc" aria-label="Allocation">
              <option value="">All allocations</option>
            </select>
            <input type="search" id="observe-search" class="observe-select observe-search-input" placeholder="Search message… (Enter)" aria-label="Search message body" maxlength="256" />
          </div>
          <div class="observe-toolbar-row observe-toolbar-row-meta">
            <div class="observe-guided observe-toolbar-guided">
              <div class="observe-range-chips" role="group" aria-label="Time range">
                ${TIME_RANGES.map(
                  (r) =>
                    `<button type="button" class="chip" data-range="${esc(r.id)}" aria-pressed="${r.id === activeRange ? "true" : "false"}">${esc(r.label)}</button>`
                ).join("")}
              </div>
              <button type="button" class="observe-time-summary mono kive-when-summary" id="observe-time-summary" aria-live="polite"></button>
              <span class="observe-toolbar-sep" aria-hidden="true"></span>
              <div class="observe-preset-row" role="group" aria-label="Severity">
                ${Object.entries(PRESETS)
                  .map(
                    ([k, p]) =>
                      `<button type="button" class="chip" data-preset="${esc(k)}" aria-pressed="${k === activePreset ? "true" : "false"}">${esc(p.label)}</button>`
                  )
                  .join("")}
              </div>
            </div>
            <div class="observe-filter-actions">
              <label class="check-label observe-auto-load observe-guided" title="Prepend new logs every 5 seconds">
                <input type="checkbox" id="observe-auto-load" />
                <span>Auto load</span>
              </label>
              <button type="button" class="btn btn-sm" id="btn-observe-copy-link">Copy link</button>
              <button type="button" class="btn btn-primary" id="btn-observe-run">Run</button>
              <button type="button" class="btn btn-sm observe-sql-toggle" id="btn-observe-sql-toggle" aria-expanded="false" aria-controls="observe-sql-body">
                SQL
              </button>
            </div>
          </div>
        </div>
        <div id="observe-custom-range" class="observe-custom-range observe-guided hidden" hidden>
          <label class="field field-time">
            <span>From</span>
            <input type="datetime-local" id="observe-from" step="60" aria-label="Custom from time (local)" />
          </label>
          <label class="field field-time">
            <span>To</span>
            <input type="datetime-local" id="observe-to" step="60" aria-label="Custom to time (local)" />
          </label>
          <div class="observe-custom-actions">
            <button type="button" class="btn btn-sm" id="btn-observe-apply-range">Apply</button>
            <span class="muted observe-custom-hint">Local time · sent as UTC</span>
          </div>
        </div>
        <div id="observe-sql-body" class="observe-sql-body hidden" hidden>
          <div class="observe-sql-toolbar">
            <label class="sr-only" for="observe-sql">SQL</label>
            <span class="muted observe-sql-hint">Ctrl/⌘+Enter to run</span>
          </div>
          <textarea id="observe-sql" class="observe-sql" spellcheck="false" rows="8" aria-label="ClickHouse SQL"></textarea>
        </div>
      </div>

      <div class="panel observe-results-panel" id="observe-results-panel">
        <div class="observe-results-toolbar">
          <button type="button" class="observe-results-toggle" id="btn-observe-results-toggle" aria-expanded="true" aria-controls="observe-results-body">
            <span class="observe-results-title">Results</span>
          </button>
          <span class="muted observe-status" id="observe-status" role="status" aria-live="polite">Ready</span>
        </div>
        <div class="table-scroll observe-results-scroll" id="observe-results-body">
          <table class="data observe-results-table">
            <thead id="observe-head"></thead>
            <tbody id="observe-body">
              <tr><td class="muted">Run a query to see logs.</td></tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>
  `;

  const emptyHost = $("observe-empty");
  const chrome = $("observe-chrome");
  const resultsPanel = $("observe-results-panel");
  const resultsToggle = $("btn-observe-results-toggle");
  const jobSel = $("observe-job");
  const allocSel = $("observe-allocation");
  const searchEl = $("observe-search");
  const fromEl = $("observe-from");
  const toEl = $("observe-to");
  const customPanel = $("observe-custom-range");
  const timeSummary = $("observe-time-summary");
  const applyRangeBtn = $("btn-observe-apply-range");
  const sqlEl = $("observe-sql");
  const sqlBody = $("observe-sql-body");
  const sqlToggle = $("btn-observe-sql-toggle");
  const statusEl = $("observe-status");
  const autoLoadEl = $("observe-auto-load");
  const runBtn = $("btn-observe-run");
  const copyLinkBtn = $("btn-observe-copy-link");
  const autoLoad = () => autoLoadEl.checked;

  const seedCustomInputs = (from, to) => {
    fromEl.value = toLocalInputValue(from);
    toEl.value = toLocalInputValue(to);
  };
  {
    const now = new Date();
    seedCustomInputs(new Date(now.getTime() - 60 * 60 * 1000), now);
  }

  const resolveBounds = () => {
    const now = new Date();
    if (activeRange === "custom") {
      const fromCH = localInputToClickHouseUTC(fromEl.value);
      const toCH = localInputToClickHouseUTC(toEl.value);
      if (!fromCH || !toCH) {
        return { error: "Choose both From and To times" };
      }
      if (fromCH >= toCH) {
        return { error: "From must be earlier than To" };
      }
      const from = new Date(fromCH.replace(" ", "T") + "Z");
      const to = new Date(toCH.replace(" ", "T") + "Z");
      return { fromCH, toCH, from, to, label: formatRangeLabel(from, to) };
    }
    const range = TIME_RANGES.find((r) => r.id === activeRange) || TIME_RANGES[1];
    const to = now;
    const from = new Date(now.getTime() - (range.ms || 60 * 60 * 1000));
    return {
      fromCH: dateToClickHouseUTC(from),
      toCH: dateToClickHouseUTC(to),
      from,
      to,
      label: formatRangeLabel(from, to),
    };
  };

  const paintTimeSummary = () => {
    const bounds = resolveBounds();
    if (bounds.error) {
      timeSummary.textContent = bounds.error;
      timeSummary.title = bounds.error;
      timeSummary.classList.add("is-error");
      timeSummary.setAttribute("aria-label", bounds.error);
      timeSummary.disabled = true;
      return bounds;
    }
    timeSummary.textContent = bounds.label;
    const otherLabel =
      getTimeDisplayMode() === "local"
        ? formatUTCRangeLabel(bounds.from, bounds.to)
        : formatLocalRangeLabel(bounds.from, bounds.to, { withIana: true });
    timeSummary.title =
      getTimeDisplayMode() === "local" ? `UTC: ${otherLabel}` : `Local: ${otherLabel}`;
    timeSummary.classList.remove("is-error");
    timeSummary.disabled = false;
    timeSummary.setAttribute(
      "aria-label",
      getTimeDisplayMode() === "local" ? "Show range in UTC" : "Show range in local timezone"
    );
    return bounds;
  };

  const setCustomOpen = (open) => {
    customPanel.classList.toggle("hidden", !open);
    customPanel.hidden = !open;
  };

  const setRange = (id, { syncInputs = true } = {}) => {
    activeRange = id;
    chrome.querySelectorAll("[data-range]").forEach((btn) => {
      btn.setAttribute("aria-pressed", btn.getAttribute("data-range") === id ? "true" : "false");
    });
    const isCustom = id === "custom";
    setCustomOpen(isCustom);
    if (!isCustom && syncInputs) {
      const bounds = resolveBounds();
      if (!bounds.error) seedCustomInputs(bounds.from, bounds.to);
    }
    paintTimeSummary();
  };

  const setSQLOpen = (open) => {
    advanced = open;
    chrome.classList.toggle("is-sql", open);
    sqlBody.classList.toggle("hidden", !open);
    sqlBody.hidden = !open;
    sqlToggle.setAttribute("aria-expanded", open ? "true" : "false");
    sqlToggle.classList.toggle("is-active", open);
    sqlToggle.textContent = open ? "Hide" : "SQL";
  };

  resultsToggle.onclick = () => {
    const open = resultsPanel.classList.toggle("is-collapsed") === false;
    resultsToggle.setAttribute("aria-expanded", open ? "true" : "false");
  };

  const setPreset = (key) => {
    activePreset = key;
    setSQLOpen(false);
    chrome.querySelectorAll("[data-preset]").forEach((btn) => {
      btn.setAttribute("aria-pressed", btn.getAttribute("data-preset") === key ? "true" : "false");
    });
  };

  const fillAllocations = () => {
    const job = jobSel.value;
    const prev = allocSel.value;
    const filtered = allocs.filter((a) => !job || a.job === job);
    const opts = [];
    for (const a of filtered) {
      const aid = a.allocation_id || "";
      if (!aid) continue;
      const ip = a.worker_ip || "";
      const host = a.worker || a.host || "";
      const meta = [host, ip].filter(Boolean).join(" · ");
      const label = meta ? `${aid} · ${meta}` : aid;
      const shown = a.removed ? `${label} (removed)` : label;
      opts.push(`<option value="${esc(aid)}">${esc(shown)}</option>`);
    }
    allocSel.innerHTML = `<option value="">All allocations</option>` + opts.join("");
    if (prev && [...allocSel.options].some((o) => o.value === prev)) {
      allocSel.value = prev;
    }
  };

  const saveObserveFilters = () => {
    try {
      localStorage.setItem(
        observeFiltersKey(id),
        JSON.stringify({
          v: 1,
          job: jobSel.value || "",
          allocation: allocSel.value || "",
          search: searchEl.value.trim() || "",
          preset: activePreset,
          range: activeRange,
          from: activeRange === "custom" ? fromEl.value || "" : "",
          to: activeRange === "custom" ? toEl.value || "" : "",
          autoLoad: !!autoLoadEl.checked,
        })
      );
    } catch {
      /* quota / private mode */
    }
    writeObserveContext(id, {
      job: jobSel.value || "",
      range: activeRange,
      from: activeRange === "custom" ? fromEl.value || "" : "",
      to: activeRange === "custom" ? toEl.value || "" : "",
    });
  };

  const restoreObserveFilters = () => {
    const job = pickFilter("job");
    if (job && jobs.includes(job)) jobSel.value = job;
    const search = pickFilter("search");
    if (search) searchEl.value = search;
    fillAllocations();
    const allocation = pickFilter("allocation");
    if (allocation && [...allocSel.options].some((o) => o.value === allocation)) {
      allocSel.value = allocation;
    }
    const from = pickFilter("from");
    const to = pickFilter("to");
    if (activeRange === "custom" && from && to) {
      fromEl.value = from;
      toEl.value = to;
      setRange("custom", { syncInputs: false });
    } else {
      setRange(activeRange);
    }
    setPreset(activePreset);
    if (storedFilters) autoLoadEl.checked = !!storedFilters.autoLoad;
  };

  const observeLogsShareHref = () => {
    const params = new URLSearchParams();
    if (jobSel.value) params.set("job", jobSel.value);
    if (allocSel.value) params.set("allocation", allocSel.value);
    const search = searchEl.value.trim();
    if (search) params.set("q", search);
    if (activeRange) params.set("range", activeRange);
    if (activePreset && activePreset !== "recent") params.set("preset", activePreset);
    if (activeRange === "custom") {
      if (fromEl.value) params.set("from", fromEl.value);
      if (toEl.value) params.set("to", toEl.value);
    }
    return observeLogsHref(id, params.toString());
  };

  const showConfigured = () => {
    if (statusError) {
      emptyHost.classList.remove("hidden");
      chrome.classList.add("hidden");
      emptyHost.innerHTML = emptyStateHtml({
        title: "Could not load ClickHouse status",
        body: esc(statusError),
        actions: [{ label: "Retry", id: "retry", primary: true }],
      });
      emptyHost.querySelector("[data-empty-action='retry']")?.addEventListener("click", () => {
        renderObserveLogs().catch(() => {});
      });
      return false;
    }
    if (status?.configured) {
      emptyHost.classList.add("hidden");
      chrome.classList.remove("hidden");
      return true;
    }
    emptyHost.classList.remove("hidden");
    chrome.classList.add("hidden");
    emptyHost.innerHTML = emptyStateHtml({
      title: "ClickHouse not configured",
      body: "Add <span class=\"mono\">observe.conf</span> to the local Git bucket and push, or set <span class=\"mono\">KIVE_CLICKHOUSE_DSN</span> on the server. Prefer a read-only ClickHouse user.",
      actions: [{ label: "Settings", href: `#/buckets/${id}/settings`, primary: true }],
    });
    return false;
  };

  const trimObserveRows = (body) => {
    const all = body.querySelectorAll("tr.observe-row");
    for (let i = all.length - 1; i >= LIVE_MAX_ROWS; i--) {
      all[i].remove();
    }
  };

  const filterCacheSignature = () =>
    JSON.stringify({
      job: jobSel.value || "",
      allocation: allocSel.value || "",
      search: searchEl.value.trim() || "",
      preset: activePreset,
      range: activeRange,
      // Relative ranges move every minute — only pin absolute bounds for Custom.
      from: activeRange === "custom" ? fromEl.value || "" : "",
      to: activeRange === "custom" ? toEl.value || "" : "",
    });

  // The cache only needs to repaint a grid instantly on next visit — the
  // Body column is displayed truncated anyway, so cache the same preview
  // instead of the full (possibly multi-KB) message text. Without this, a
  // job emitting large log bodies can serialize a many-MB payload on every
  // write, janking the main thread and silently hitting the localStorage
  // quota (after which every write below fails and caching is disabled
  // until the next successful — i.e. small enough — write).
  const cacheableRows = (rawColumns, rows) => {
    const bodyIdx = rawColumns.findIndex((c) => String(c).toLowerCase() === "body");
    if (bodyIdx < 0) return rows;
    return rows.map((row) => {
      if (!Array.isArray(row)) return row;
      const full = cellText(row[bodyIdx]);
      if (full.length <= MSG_PREVIEW_CHARS) return row;
      const trimmed = row.slice();
      trimmed[bodyIdx] = messagePreview(full).preview;
      return trimmed;
    });
  };

  const CACHE_MIN_WRITE_INTERVAL_MS = 4000;
  let lastCacheWriteAt = 0;

  const writeObserveCache = ({ force = false } = {}) => {
    if (!liveRawColumns.length || !liveRows.length) return;
    const now = Date.now();
    // Full re-queries (Run / filter change) always persist immediately;
    // incremental live-poll prepends are throttled since they otherwise
    // re-serialize the whole grid every AUTO_LOAD_POLL_MS.
    if (!force && now - lastCacheWriteAt < CACHE_MIN_WRITE_INTERVAL_MS) return;
    lastCacheWriteAt = now;
    try {
      localStorage.setItem(
        observeCacheKey(id),
        JSON.stringify({
          v: OBSERVE_CACHE_VERSION,
          filter: filterCacheSignature(),
          columns: liveRawColumns,
          rows: cacheableRows(liveRawColumns, liveRows.slice(0, LIVE_MAX_ROWS)),
          watermark,
          savedAt: now,
        })
      );
    } catch {
      /* quota / private mode */
    }
  };

  const readObserveCache = () => {
    try {
      const raw = localStorage.getItem(observeCacheKey(id));
      if (!raw) return null;
      const data = JSON.parse(raw);
      if (!data || data.v !== OBSERVE_CACHE_VERSION) return null;
      if (!data.savedAt || Date.now() - data.savedAt > OBSERVE_CACHE_TTL_MS) return null;
      if (data.filter !== filterCacheSignature()) return null;
      if (!Array.isArray(data.columns) || !Array.isArray(data.rows) || !data.rows.length) return null;
      return data;
    } catch {
      return null;
    }
  };

  const hydrateFromCache = () => {
    const data = readObserveCache();
    if (!data) return false;
    liveRawColumns = data.columns;
    liveRows = data.rows.slice(0, LIVE_MAX_ROWS);
    watermark =
      data.watermark || (liveRows.length ? timestampFromRow(liveRows[0], liveRawColumns) : "");
    renderRowsChunked(liveRawColumns, liveRows);
    statusEl.textContent = `${liveRows.length} rows · cached`;
    return true;
  };

  const ensureWatermark = () => {
    if (!watermark && liveRows.length && liveRawColumns.length) {
      watermark = timestampFromRow(liveRows[0], liveRawColumns);
    }
    return watermark;
  };

  const prependRowNodes = (rawColumns, freshRows) => {
    const body = $("observe-body");
    const head = $("observe-head");
    if (!body || !freshRows.length) return;
    paintGen += 1; // cancel any in-flight chunked paint
    const columns = orderObserveColumns(rawColumns, [...freshRows, ...liveRows]);
    const indexByName = new Map(rawColumns.map((c, i) => [c, i]));
    if (!head.querySelector("th")) {
      head.innerHTML = `<tr>${columns
        .map((c) => `<th class="${esc(colClass(c))}">${esc(friendlyColLabel(c))}</th>`)
        .join("")}</tr>`;
    }
    body.querySelector(".observe-empty-row")?.closest("tr")?.remove();
    const html = freshRows
      .map((row) => buildObserveRowHtml(row, columns, indexByName, { isNew: true }))
      .join("");
    insertRowsHtml(body, "afterbegin", html);
    const trs = [...body.querySelectorAll("tr.observe-row")].slice(0, freshRows.length);
    attachFullMessages(trs, freshRows, indexByName);
    ensureObserveExpandDelegation(body);
    markRowsNew(trs);
    trimObserveRows(body);
    scheduleIdle(() => bindMessageExpand(body));
  };

  const renderRowsChunked = (rawColumns, rows) => {
    const head = $("observe-head");
    const body = $("observe-body");
    const gen = ++paintGen;
    if (!rawColumns.length) {
      head.innerHTML = "";
      body.innerHTML = `<tr><td class="muted">No columns in result.</td></tr>`;
      onObserveExpandChange();
      return;
    }
    const columns = orderObserveColumns(rawColumns, rows);
    const indexByName = new Map(rawColumns.map((c, i) => [c, i]));
    head.innerHTML = `<tr>${columns
      .map((c) => `<th class="${esc(colClass(c))}">${esc(friendlyColLabel(c))}</th>`)
      .join("")}</tr>`;
    if (!rows.length) {
      body.innerHTML = `<tr><td colspan="${Math.max(columns.length, 1)}" class="observe-empty-row">
        <div class="observe-empty-msg">
          <strong>No matching logs</strong>
          <span class="muted">Try another job, allocation, time range, or preset.</span>
        </div>
      </td></tr>`;
      onObserveExpandChange();
      return;
    }

    ensureObserveExpandDelegation(body);
    // First chunk replaces the body atomically — never leave an empty frame.
    const first = rows.slice(0, PAINT_CHUNK_SIZE);
    body.innerHTML = first.map((row) => buildObserveRowHtml(row, columns, indexByName)).join("");
    attachFullMessages([...body.querySelectorAll("tr.observe-row")], first, indexByName);
    onObserveExpandChange();
    let offset = first.length;

    const paintChunk = () => {
      if (gen !== paintGen) return;
      const slice = rows.slice(offset, offset + PAINT_CHUNK_SIZE);
      if (!slice.length) return;
      const start = offset;
      insertRowsHtml(
        body,
        "beforeend",
        slice.map((row) => buildObserveRowHtml(row, columns, indexByName)).join("")
      );
      const trs = [...body.querySelectorAll("tr.observe-row")].slice(start, start + slice.length);
      attachFullMessages(trs, slice, indexByName);
      offset += slice.length;
    };

    const paintRest = () => {
      if (gen !== paintGen || offset >= rows.length) {
        if (gen === paintGen) bindMessageExpand(body);
        return;
      }
      paintChunk();
      if (offset < rows.length) scheduleIdle(paintRest);
      else if (gen === paintGen) bindMessageExpand(body);
    };
    if (offset < rows.length) scheduleIdle(paintRest);
    else bindMessageExpand(body);
  };

  const paintResults = (result, { prepend = false } = {}) => {
    const rawColumns = Array.isArray(result?.columns) ? result.columns : [];
    const rows = Array.isArray(result?.rows) ? result.rows : [];
    let added = 0;

    if (prepend && liveRawColumns.length) {
      const sameCols =
        rawColumns.length === liveRawColumns.length &&
        rawColumns.every((c, i) => c === liveRawColumns[i]);
      // Keep the current grid if the live delta is unusable — never flash empty.
      if (!sameCols || !rows.length) return { added: 0, total: liveRows.length };
      const indexByName = new Map(liveRawColumns.map((c, i) => [c, i]));
      const seen = new Set(liveRows.map((r) => rowFingerprint(r, indexByName)));
      const fresh = [];
      for (const row of rows) {
        const key = rowFingerprint(row, indexByName);
        if (seen.has(key)) continue;
        seen.add(key);
        fresh.push(row);
      }
      added = fresh.length;
      if (added) {
        const prevCount = liveRows.length;
        liveRows = [...fresh, ...liveRows].slice(0, LIVE_MAX_ROWS);
        watermark = timestampFromRow(liveRows[0], liveRawColumns);
        const painted = $("observe-body")?.querySelectorAll("tr.observe-row").length ?? 0;
        // If a chunked paint is still filling the table, rebuild instead of splicing.
        if (painted < prevCount) {
          renderRowsChunked(liveRawColumns, liveRows);
        } else {
          prependRowNodes(liveRawColumns, fresh);
        }
        writeObserveCache();
      }
      return { added, total: liveRows.length };
    }

    liveRawColumns = rawColumns;
    // Always clamp DOM to LIVE_MAX_ROWS (SQL / API may return more).
    liveRows = rows.slice(0, LIVE_MAX_ROWS);
    watermark = liveRows.length ? timestampFromRow(liveRows[0], liveRawColumns) : "";
    renderRowsChunked(liveRawColumns, liveRows);
    writeObserveCache({ force: true });
    return {
      added: 0,
      total: liveRows.length,
      replaced: true,
      clamped: rows.length > liveRows.length,
    };
  };

  const setBusy = (busy) => {
    running = busy;
    runBtn.disabled = busy;
    applyRangeBtn.disabled = busy;
    runBtn.textContent = busy ? "Running…" : "Run";
    chrome
      .querySelectorAll(
        "[data-preset], [data-range], #observe-job, #observe-allocation, #observe-from, #observe-to, #btn-observe-sql-toggle, #btn-observe-apply-range"
      )
      .forEach((el) => {
        el.disabled = busy;
      });
  };

  const runQuery = async ({ guided }) => {
    if (!showConfigured()) return;
    if (running) {
      pendingQuery = { guided };
      return;
    }
    setBusy(true);
    statusEl.textContent = "Querying…";
    try {
      const body = { max_rows: LIVE_MAX_ROWS };
      if (guided) {
        if (jobSel.value) body.job = jobSel.value;
        if (allocSel.value) body.allocation = allocSel.value;
        const search = searchEl.value.trim();
        if (search) body.search = search;
        const bounds = paintTimeSummary();
        if (bounds.error) {
          statusEl.textContent = "Invalid range";
          toast(bounds.error, "err");
          return;
        }
        body.from = bounds.fromCH;
        body.to = bounds.toCH;
        if (activePreset !== "recent") body.preset = activePreset;
      } else {
        body.sql = sqlEl.value;
      }
      const result = await api(`/api/buckets/${id}/observe/clickhouse/query`, {
        method: "POST",
        body: JSON.stringify(body),
        signal: abortSignal,
      });
      if (result.sql != null) sqlEl.value = result.sql;
      const painted = paintResults(result);
      const shown = painted.total ?? 0;
      const apiCount = result.row_count ?? (Array.isArray(result.rows) ? result.rows.length : 0);
      const parts = [`${shown} rows`, `${result.elapsed_ms ?? 0} ms`];
      if (result.truncated || painted.clamped || apiCount > shown) parts.push("truncated");
      statusEl.textContent = parts.join(" · ");
    } catch (e) {
      if (e?.name === "AbortError") return;
      statusEl.textContent = "Query failed";
      toast(e.message || String(e), "err");
    } finally {
      setBusy(false);
      if (pendingQuery) {
        const next = pendingQuery;
        pendingQuery = null;
        runQuery(next);
      }
    }
  };

  const stopAutoPoll = () => {
    if (state.observePollTimer != null) {
      clearInterval(state.observePollTimer);
      state.observePollTimer = null;
    }
  };

  const pollLive = async () => {
    if (!autoLoad() || advanced || running || polling || !showConfigured()) return;
    polling = true;
    try {
      const bounds = resolveBounds();
      if (bounds.error) return;
      const toCH = activeRange === "custom" ? bounds.toCH : dateToClickHouseUTC(new Date());
      const body = { max_rows: 50 };
      if (jobSel.value) body.job = jobSel.value;
      if (allocSel.value) body.allocation = allocSel.value;
      const search = searchEl.value.trim();
      if (search) body.search = search;
      if (activePreset !== "recent") body.preset = activePreset;

      // Prefer incremental prepend once we have a watermark from the current grid.
      const wm = ensureWatermark();
      if (wm) {
        body.from = wm;
        body.to = toCH;
        body.after_exclusive = true;
      } else {
        body.from = bounds.fromCH;
        body.to = toCH;
      }

      const result = await api(`/api/buckets/${id}/observe/clickhouse/query`, {
        method: "POST",
        body: JSON.stringify(body),
        signal: abortSignal,
      });
      if (!autoLoad() || advanced) return;

      if (activeRange !== "custom") paintTimeSummary();

      if (wm || liveRows.length) {
        const { added, total } = paintResults(result, { prepend: true });
        if (added) {
          statusEl.textContent = `+${added} · ${total} rows · ${result.elapsed_ms ?? 0} ms`;
        } else {
          statusEl.textContent = `${liveRows.length} rows · live`;
        }
      } else {
        // Empty grid: first live fill (still atomic — no blank frame).
        paintResults(result);
        const parts = [`${liveRows.length} rows`, `${result.elapsed_ms ?? 0} ms`, "live"];
        statusEl.textContent = parts.join(" · ");
      }
    } catch (e) {
      if (e?.name === "AbortError") return;
      if (autoLoad()) statusEl.textContent = "Live update failed";
    } finally {
      polling = false;
    }
  };

  const startAutoPoll = () => {
    stopAutoPoll();
    if (!autoLoad() || advanced || !showConfigured()) return;
    state.observePollTimer = setInterval(() => {
      pollLive();
    }, AUTO_LOAD_POLL_MS);
  };

  restoreObserveFilters();
  let autoLoadPausedForRead = false;
  const anyExpandedRow = () => Boolean($("observe-body")?.querySelector("tr.observe-row.is-expanded"));
  const pauseAutoLoadForRead = () => {
    if (!autoLoadEl.checked) return;
    autoLoadPausedForRead = true;
    autoLoadEl.checked = false;
    stopAutoPoll();
  };
  const resumeAutoLoadAfterRead = () => {
    if (!autoLoadPausedForRead) return;
    if (anyExpandedRow()) return;
    autoLoadPausedForRead = false;
    autoLoadEl.checked = true;
    if (!advanced) {
      ensureWatermark();
      startAutoPoll();
      pollLive();
    }
  };
  onObserveExpandChange = () => {
    if (anyExpandedRow()) pauseAutoLoadForRead();
    else resumeAutoLoadAfterRead();
  };
  autoLoadEl.onchange = () => {
    autoLoadPausedForRead = false;
    saveObserveFilters();
    // Auto load only gates the live poll — never wipe the grid with a full re-query.
    if (autoLoadEl.checked && !advanced) {
      ensureWatermark();
      startAutoPoll();
      pollLive();
    } else {
      stopAutoPoll();
    }
  };
  jobSel.onchange = () => {
    fillAllocations();
    saveObserveFilters();
    if (!advanced) runQuery({ guided: true });
  };
  allocSel.onchange = () => {
    saveObserveFilters();
    if (!advanced) runQuery({ guided: true });
  };
  const runSearch = () => {
    saveObserveFilters();
    if (!advanced) runQuery({ guided: true });
  };
  searchEl.oninput = () => {
    saveObserveFilters();
  };
  let searchFromEnter = false;
  searchEl.addEventListener("keydown", (e) => {
    if (e.key !== "Enter") return;
    e.preventDefault();
    searchFromEnter = true;
    runSearch();
  });
  searchEl.addEventListener("search", () => {
    // Native clear (X) commits the current value; Enter already ran above.
    if (searchFromEnter) {
      searchFromEnter = false;
      return;
    }
    runSearch();
  });
  chrome.querySelectorAll("[data-range]").forEach((btn) => {
    btn.onclick = () => {
      const rangeId = btn.getAttribute("data-range");
      setRange(rangeId);
      saveObserveFilters();
      if (rangeId !== "custom" && !advanced) runQuery({ guided: true });
    };
  });
  applyRangeBtn.onclick = () => {
    activeRange = "custom";
    setRange("custom", { syncInputs: false });
    saveObserveFilters();
    runQuery({ guided: !advanced });
  };
  fromEl.addEventListener("keydown", (e) => {
    if (e.key === "Enter") {
      e.preventDefault();
      applyRangeBtn.click();
    }
  });
  toEl.addEventListener("keydown", (e) => {
    if (e.key === "Enter") {
      e.preventDefault();
      applyRangeBtn.click();
    }
  });
  chrome.querySelectorAll("[data-preset]").forEach((btn) => {
    btn.onclick = () => {
      setPreset(btn.getAttribute("data-preset"));
      saveObserveFilters();
      runQuery({ guided: true });
    };
  });
  sqlToggle.onclick = () => {
    setSQLOpen(!advanced);
    if (advanced) {
      stopAutoPoll();
      sqlEl.focus();
    } else if (autoLoad()) {
      startAutoPoll();
    }
  };
  runBtn.onclick = () => runQuery({ guided: !advanced });
  copyLinkBtn.onclick = async () => {
    const href = observeLogsShareHref();
    const url = `${location.origin}${location.pathname}${href}`;
    history.replaceState(null, "", href);
    try {
      await navigator.clipboard.writeText(url);
      toast("Link copied");
    } catch {
      toast("Copy the address bar link");
    }
  };
  sqlEl.addEventListener("keydown", (e) => {
    if ((e.ctrlKey || e.metaKey) && e.key === "Enter") {
      e.preventDefault();
      runQuery({ guided: false });
    }
  });

  timeSummary.onclick = (e) => {
    e.preventDefault();
    e.stopPropagation();
    if (timeSummary.disabled) return;
    toggleTimeDisplayMode();
  };
  paintObserveTimeSummary = paintTimeSummary;
  ensureObserveTimeDisplayListener();

  if (showConfigured()) {
    // Show last matching results immediately, then refresh in the background.
    hydrateFromCache();
    runQuery({ guided: true });
    if (autoLoad()) startAutoPoll();
  }
}
