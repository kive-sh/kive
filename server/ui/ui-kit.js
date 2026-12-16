// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { apiResponse } from "./api.js";
import { highlightConf } from "./conf-highlight.js";
import { state } from "./state.js";

export const $ = (id) => document.getElementById(id);

export const TABLE_PAGE_SIZE = 10;
let liveTimer = 0;
// A blocked/failed action owns the status bar until the user acts on it, so an
// attached run's poll ticks cannot quietly drop it (and its recovery actions).
let statusHeld = false;

export function esc(s) {
  return String(s)
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&#39;");
}

export function link(href, label, cls = "") {
  const current = cls.split(/\s+/).includes("active") ? ` aria-current="page"` : "";
  return `<a href="${esc(href)}" class="${esc(cls)}" data-link${current}>${esc(label)}</a>`;
}

export function pagerHtml(idPrefix) {
  const id = esc(idPrefix);
  return `
    <div class="table-pager hidden" id="${id}-pager">
      <button type="button" class="btn btn-ghost btn-sm" id="${id}-prev">Previous</button>
      <span class="muted" id="${id}-label" role="status" aria-live="polite"></span>
      <button type="button" class="btn btn-ghost btn-sm" id="${id}-next">Next</button>
    </div>`;
}

export function toolbarHtml({ inputId, placeholder, reloadId, label = placeholder }) {
  const reload = reloadId
    ? `<button type="button" class="btn btn-ghost" id="${esc(reloadId)}">Refresh</button>`
    : "";
  return `
    <div class="toolbar-row">
      <label class="sr-only" for="${esc(inputId)}">${esc(label)}</label>
      <input id="${esc(inputId)}" type="search" placeholder="${esc(placeholder)}" />
      ${reload}
    </div>`;
}

export function customSelectHtml({ id, options, placeholder = "Select…", label = placeholder }) {
  const list = Array.isArray(options) ? options.filter(Boolean) : [];
  const initial = list[0] || "";
  const opts = list.length
    ? list
        .map(
          (v, i) =>
            `<button type="button" class="select-option${v === initial ? " active" : ""}" id="${esc(id)}-option-${i}" role="option" tabindex="-1" aria-selected="${v === initial ? "true" : "false"}" data-value="${esc(v)}">${esc(v)}</button>`
        )
        .join("")
    : `<div class="select-empty">${esc(placeholder)}</div>`;
  return `
    <div class="select" data-select="${esc(id)}">
      <input type="hidden" id="${esc(id)}" value="${esc(initial)}" />
      <button type="button" class="select-trigger" id="${esc(id)}-trigger" aria-label="${esc(label)}" aria-haspopup="listbox" aria-controls="${esc(id)}-menu" aria-expanded="false">
        <span class="select-value${initial ? "" : " is-placeholder"}">${esc(initial || placeholder)}</span>
        <span class="select-caret" aria-hidden="true"></span>
      </button>
      <div class="select-menu hidden" id="${esc(id)}-menu" role="listbox" aria-label="${esc(label)}">${opts}</div>
    </div>`;
}

export function bindCustomSelect(id, { placeholder = "Select…" } = {}) {
  const root = document.querySelector(`[data-select="${id}"]`);
  if (!root) return;
  const hidden = $(id);
  const trigger = $(`${id}-trigger`);
  const menu = $(`${id}-menu`);
  const valueEl = trigger?.querySelector(".select-value");
  if (!hidden || !trigger || !menu || !valueEl) return;
  const options = () => [...menu.querySelectorAll('[role="option"]')];
  let search = "";
  let searchTimer = 0;

  const close = ({ focusTrigger = false } = {}) => {
    root.classList.remove("open");
    menu.classList.add("hidden");
    trigger.setAttribute("aria-expanded", "false");
    if (focusTrigger) trigger.focus();
  };
  const open = (where = "selected") => {
    document.querySelectorAll(".select.open").forEach((el) => {
      if (el !== root) {
        el.classList.remove("open");
        el.querySelector(".select-menu")?.classList.add("hidden");
        el.querySelector(".select-trigger")?.setAttribute("aria-expanded", "false");
      }
    });
    root.classList.add("open");
    menu.classList.remove("hidden");
    trigger.setAttribute("aria-expanded", "true");
    const opts = options();
    const target =
      where === "last"
        ? opts.at(-1)
        : where === "first"
          ? opts[0]
          : opts.find((opt) => opt.getAttribute("aria-selected") === "true") || opts[0];
    target?.focus();
  };

  trigger.onclick = (ev) => {
    ev.preventDefault();
    ev.stopPropagation();
    if (menu.classList.contains("hidden")) open();
    else close();
  };
  trigger.onkeydown = (ev) => {
    if (["ArrowDown", "Enter", " "].includes(ev.key)) {
      ev.preventDefault();
      open("first");
    } else if (ev.key === "ArrowUp") {
      ev.preventDefault();
      open("last");
    }
  };

  menu.onclick = (ev) => {
    const opt = ev.target.closest(".select-option");
    if (!opt) return;
    selectOption(opt);
  };
  const selectOption = (opt) => {
    const value = opt.dataset.value || "";
    hidden.value = value;
    valueEl.textContent = value || placeholder;
    valueEl.classList.toggle("is-placeholder", !value);
    options().forEach((o) => {
      const selected = o === opt;
      o.classList.toggle("active", selected);
      o.setAttribute("aria-selected", selected ? "true" : "false");
    });
    hidden.dispatchEvent(new Event("change", { bubbles: true }));
    close({ focusTrigger: true });
  };
  menu.onkeydown = (ev) => {
    const opts = options();
    const current = document.activeElement?.closest?.('[role="option"]');
    const index = Math.max(0, opts.indexOf(current));
    let next = null;
    if (ev.key === "ArrowDown") next = opts[(index + 1) % opts.length];
    else if (ev.key === "ArrowUp") next = opts[(index - 1 + opts.length) % opts.length];
    else if (ev.key === "Home") next = opts[0];
    else if (ev.key === "End") next = opts.at(-1);
    else if (ev.key === "Escape") {
      ev.preventDefault();
      close({ focusTrigger: true });
      return;
    } else if (ev.key === "Tab") {
      close();
      return;
    } else if (["Enter", " "].includes(ev.key) && current) {
      ev.preventDefault();
      selectOption(current);
      return;
    } else if (ev.key.length === 1 && /\S/.test(ev.key)) {
      clearTimeout(searchTimer);
      search += ev.key.toLowerCase();
      searchTimer = setTimeout(() => {
        search = "";
      }, 500);
      next = opts.find((opt) => opt.textContent.trim().toLowerCase().startsWith(search));
    }
    if (next) {
      ev.preventDefault();
      next.focus();
    }
  };

  if (!state.selectCloserBound) {
    state.selectCloserBound = true;
    document.addEventListener("click", (ev) => {
      if (ev.target.closest("[data-select]")) return;
      document.querySelectorAll(".select.open").forEach((el) => {
        el.classList.remove("open");
        el.querySelector(".select-menu")?.classList.add("hidden");
        el.querySelector(".select-trigger")?.setAttribute("aria-expanded", "false");
      });
    });
  }
}

export function createPager(idPrefix, pageSize = TABLE_PAGE_SIZE) {
  let page = 0;
  return {
    reset() {
      page = 0;
    },
    slice(items) {
      const list = Array.isArray(items) ? items : [];
      const total = list.length;
      const pages = Math.max(1, Math.ceil(total / pageSize) || 1);
      if (page >= pages) page = pages - 1;
      if (page < 0) page = 0;
      const start = page * pageSize;
      return {
        page,
        pages,
        total,
        items: list.slice(start, start + pageSize),
      };
    },
    paintControls(noun, sliced) {
      const pager = $(`${idPrefix}-pager`);
      if (!pager) return;
      if (!sliced.total) {
        pager.classList.add("hidden");
        announce(`No ${noun}`);
        return;
      }
      pager.classList.remove("hidden");
      $(`${idPrefix}-label`).textContent =
        `Page ${sliced.page + 1} of ${sliced.pages} · ${sliced.total} ${noun}`;
      $(`${idPrefix}-prev`).disabled = sliced.page <= 0;
      $(`${idPrefix}-next`).disabled = sliced.page >= sliced.pages - 1;
    },
    bind(onChange) {
      const prev = $(`${idPrefix}-prev`);
      const next = $(`${idPrefix}-next`);
      if (prev) {
        prev.onclick = () => {
          page -= 1;
          onChange();
        };
      }
      if (next) {
        next.onclick = () => {
          page += 1;
          onChange();
        };
      }
    },
  };
}

export function debounce(fn, ms = 160) {
  let t = 0;
  return (...args) => {
    clearTimeout(t);
    t = setTimeout(() => fn(...args), ms);
  };
}

/** Precompute lowercase search text once per row so filters stay O(n) string includes. */
export function indexSearch(rows, toText) {
  const list = Array.isArray(rows) ? rows : [];
  for (const r of list) r._q = toText(r);
  return list;
}

export function filterIndexed(rows, q) {
  const needle = (q || "").trim().toLowerCase();
  if (!needle) return rows;
  return rows.filter((r) => (r._q || "").includes(needle));
}

export function toast(msg, kind = "") {
  const el = document.createElement("div");
  el.className = "toast " + kind;
  el.textContent = msg;
  el.setAttribute("role", kind === "err" ? "alert" : "status");
  $("toast-root").appendChild(el);
  const ms = kind === "err" ? 5200 : 3200;
  setTimeout(() => el.remove(), ms);
}

export function clearToasts() {
  const root = $("toast-root");
  if (root) root.replaceChildren();
}

export function announce(message, priority = "polite") {
  const el = $(priority === "assertive" ? "live-assertive" : "live-polite");
  if (!el || !message) return;
  clearTimeout(liveTimer);
  el.textContent = "";
  liveTimer = setTimeout(() => {
    el.textContent = String(message);
  }, 20);
}

export function clearStatusRecovery() {
  state.statusRecovery = null;
  paintStatusRecovery();
}

/** Let run status take the bar back after the user acts on a failure. */
export function releaseStatusHold() {
  statusHeld = false;
}

/** @param {{ label: string, run: () => void }[] | null | undefined} actions */
export function setStatusRecovery(actions) {
  state.statusRecovery = Array.isArray(actions) && actions.length ? actions : null;
  paintStatusRecovery();
}

function paintStatusRecovery() {
  const el = $("status-recovery");
  if (!el) return;
  const actions = state.statusRecovery;
  if (!actions?.length) {
    el.classList.add("hidden");
    el.replaceChildren();
    return;
  }
  el.classList.remove("hidden");
  el.innerHTML = actions
    .map(
      (a, i) =>
        `<button type="button" class="btn btn-ghost btn-sm" data-status-recovery="${i}">${esc(a.label)}</button>`
    )
    .join("");
}

export function bindStatusRecovery() {
  const el = $("status-recovery");
  if (!el || el.dataset.bound) return;
  el.dataset.bound = "1";
  el.addEventListener("click", (ev) => {
    const btn = ev.target.closest("[data-status-recovery]");
    if (!btn) return;
    const idx = Number(btn.getAttribute("data-status-recovery"));
    const action = state.statusRecovery?.[idx];
    if (!action?.run) return;
    releaseStatusHold();
    action.run();
  });
}

export function clearStatus() {
  const bar = $("status-bar");
  if (!bar) return;
  statusHeld = false;
  bar.classList.remove("ok", "err", "run");
  bar.classList.add("idle");
  bar.dataset.kind = "";
  bar.setAttribute("aria-live", "polite");
  const title = $("status-title");
  const detail = $("status-detail");
  if (title) title.textContent = "Activity";
  if (detail) {
    detail.textContent = "No active run";
    detail.title = "";
  }
  clearStatusRecovery();
}

export function setStatus(title, detail, kind) {
  const bar = $("status-bar");
  if (!bar) return;
  if (statusHeld && kind === "run") return;
  statusHeld = kind === "err";
  const detailText = detail || "";
  const changed =
    $("status-title").textContent !== title ||
    $("status-detail").textContent !== detailText ||
    bar.dataset.kind !== (kind || "");
  bar.classList.remove("hidden", "ok", "err", "run", "idle");
  if (kind) bar.classList.add(kind);
  else bar.classList.add("idle");
  bar.dataset.kind = kind || "";
  bar.setAttribute("aria-live", kind === "err" ? "off" : "polite");
  if (changed) $("status-title").textContent = title;
  const detailEl = $("status-detail");
  if (changed) detailEl.textContent = detailText;
  detailEl.title = detailText;
  if (kind !== "err") clearStatusRecovery();
  if (changed && kind === "err") announce([title, detail].filter(Boolean).join(": "), "assertive");
}

/**
 * Teaching empty surface (true empty, not filter miss).
 * Left-aligned prose + CTAs — not a dashed card in empty space.
 * `body` may include trusted HTML (e.g. mono spans); titles/labels are escaped.
 *
 * @param {{
 *   title: string,
 *   body?: string,
 *   actions?: { label: string, href?: string, id?: string, primary?: boolean }[],
 * }} opts
 */
export function emptyStateHtml({ title, body = "", actions = [] }) {
  const acts = (Array.isArray(actions) ? actions : [])
    .map((a) => {
      const cls = a.primary ? "btn btn-primary" : "btn btn-ghost";
      if (a.href) {
        return `<a href="${esc(a.href)}" class="${cls}" data-link>${esc(a.label)}</a>`;
      }
      return `<button type="button" class="${cls}" data-empty-action="${esc(a.id || "")}">${esc(a.label)}</button>`;
    })
    .join("");
  return `<div class="teach-empty" role="status">
    <p class="teach-empty-title">${esc(title)}</p>
    ${body ? `<p class="teach-empty-body">${body}</p>` : ""}
    ${acts ? `<div class="teach-empty-actions">${acts}</div>` : ""}
  </div>`;
}

/** Wire `data-empty-action` buttons inside a host element. */
export function bindEmptyActions(root, handlers = {}) {
  if (!root) return;
  root.querySelectorAll("[data-empty-action]").forEach((btn) => {
    const id = btn.getAttribute("data-empty-action");
    if (!id || typeof handlers[id] !== "function") return;
    btn.addEventListener("click", () => handlers[id]());
  });
}

/** Human-readable project/name for a bucket id (shared-ops orientation). */
export function bucketScopeLabel(bucketId) {
  const id = String(bucketId || "");
  if (!id) return "";
  const fromList = (Array.isArray(state.buckets) ? state.buckets : []).find((b) => b?.id === id);
  const b = fromList || (state.bucket?.id === id ? state.bucket : null);
  if (!b) return id.slice(0, 8);
  if (b.project && b.name) return `${b.project}/${b.name}`;
  return b.name || id.slice(0, 8);
}

/** Normalize run/API errors for status + toast (first line summary, full text for title/logs). */
export function formatRunError(err) {
  let raw = String(err || "").trim();
  if (!raw) return { summary: "", detail: "" };
  raw = raw.replace(/^(error:\s*)+/i, "");
  const lines = raw
    .split(/\n+|(?:;\s+)/)
    .map((l) => l.trim())
    .filter(Boolean);
  if (!lines.length) return { summary: "", detail: "" };
  if (lines.length === 1) return { summary: lines[0], detail: lines[0] };
  return {
    summary: `${lines[0]} (+${lines.length - 1} more)`,
    detail: lines.join("\n"),
  };
}

export function opLabel(op) {
  const key = String(op || "").trim();
  const labels = {
    health_check: "Health check",
    run_command: "Run command",
    hooks: "Hooks",
    worker_facts: "Facts",
    worker_uptime: "Uptime",
    worker_sysstat: "Sysstat",
    worker_setup: "Setup",
    worker_trust: "Trust",
    job_start: "Start",
    job_stop: "Stop",
    job_stop_forget: "Stop (forget)",
    job_restart: "Restart",
    job_status: "Status",
    build: "Build",
    push: "Push",
    deploy: "Deploy",
    scheduled_deploy: "Scheduled deploy",
    promote: "Promote",
    gc: "GC",
    init: "Init",

  };
  return labels[key] || key || "Run";
}

/** Compact UTC timestamp for run lists (drops subseconds). */
export function formatWhen(iso) {
  const raw = String(iso || "").trim();
  if (!raw) return "—";
  const d = new Date(raw);
  if (Number.isNaN(d.getTime())) return raw;
  const pad = (n) => String(n).padStart(2, "0");
  return `${d.getUTCFullYear()}-${pad(d.getUTCMonth() + 1)}-${pad(d.getUTCDate())} ${pad(d.getUTCHours())}:${pad(d.getUTCMinutes())}:${pad(d.getUTCSeconds())} UTC`;
}

/** Compact browser-local timestamp with short zone (no IANA name). */
export function formatWhenLocal(iso) {
  const raw = String(iso || "").trim();
  if (!raw) return "—";
  const d = new Date(raw);
  if (Number.isNaN(d.getTime())) return raw;
  const pad = (n) => String(n).padStart(2, "0");
  const local = `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
  let short = "";
  try {
    const parts = new Intl.DateTimeFormat(undefined, { timeZoneName: "short" }).formatToParts(d);
    short = (parts.find((p) => p.type === "timeZoneName") || {}).value || "";
  } catch (_) {
    /* ignore */
  }
  return short ? `${local} ${short}` : local;
}

/** Local timestamp with short zone and IANA name (for tooltips). */
export function formatWhenLocalFull(iso) {
  const compact = formatWhenLocal(iso);
  if (compact === "—" || !String(iso || "").trim()) return compact;
  const d = new Date(String(iso).trim());
  if (Number.isNaN(d.getTime())) return compact;
  let iana = "";
  try {
    iana = Intl.DateTimeFormat().resolvedOptions().timeZone || "";
  } catch (_) {
    /* ignore */
  }
  return iana ? `${compact} (${iana})` : compact;
}

/** localStorage key for UTC ↔ local timestamp display preference. */
export const TIME_DISPLAY_KEY = "kive.timeDisplay";

export function getTimeDisplayMode() {
  try {
    return window.localStorage.getItem(TIME_DISPLAY_KEY) === "local" ? "local" : "utc";
  } catch {
    return "utc";
  }
}

export function setTimeDisplayMode(mode) {
  const next = mode === "local" ? "local" : "utc";
  try {
    window.localStorage.setItem(TIME_DISPLAY_KEY, next);
  } catch {
    /* ignore */
  }
  window.dispatchEvent(new CustomEvent("kive:time-display", { detail: { mode: next } }));
  return next;
}

export function toggleTimeDisplayMode() {
  return setTimeDisplayMode(getTimeDisplayMode() === "local" ? "utc" : "local");
}

/** Format using the current (or given) UTC/local display preference. */
export function formatWhenMode(iso, mode = getTimeDisplayMode()) {
  return mode === "local" ? formatWhenLocal(iso) : formatWhen(iso);
}

function whenAriaLabel(mode) {
  return mode === "local" ? "Show time in UTC" : "Show time in local timezone";
}

/** Tooltip for the opposite zone (local includes IANA name). */
export function whenTitle(iso, mode = getTimeDisplayMode()) {
  const other = mode === "local" ? "utc" : "local";
  const formatted = other === "local" ? formatWhenLocalFull(iso) : formatWhen(iso);
  if (formatted === "—" || !String(iso || "").trim()) return "";
  return other === "local" ? `Local: ${formatted}` : `UTC: ${formatted}`;
}

/** Short timezone label for stacked timestamps (e.g. EDT). */
function shortTimeZoneName(d) {
  try {
    const parts = new Intl.DateTimeFormat(undefined, { timeZoneName: "short" }).formatToParts(d);
    return (parts.find((p) => p.type === "timeZoneName") || {}).value || "";
  } catch {
    return "";
  }
}

/** Stacked date/time parts for observe log rows (UTC or local). */
export function formatWhenStacked(iso, mode = getTimeDisplayMode()) {
  const raw = String(iso || "").trim();
  if (!raw) return { date: "", time: "" };
  const d = new Date(raw);
  if (Number.isNaN(d.getTime())) return { date: "", time: raw };
  const pad = (n) => String(n).padStart(2, "0");
  let frac = "";
  const fm = raw.match(/\.\d+/);
  if (fm) frac = fm[0].slice(0, 4);
  if (mode === "local") {
    const day = `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
    const zone = shortTimeZoneName(d);
    return {
      date: zone ? `${day} (${zone})` : day,
      time: `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}${frac}`,
    };
  }
  return {
    date: `${d.getUTCFullYear()}-${pad(d.getUTCMonth() + 1)}-${pad(d.getUTCDate())} (UTC)`,
    time: `${pad(d.getUTCHours())}:${pad(d.getUTCMinutes())}:${pad(d.getUTCSeconds())}${frac}`,
  };
}

/**
 * Clickable timestamp markup. Preference toggles globally on click.
 * @param {string} iso
 * @param {{ className?: string, layout?: "" | "stacked" }} [opts]
 */
export function whenHtml(iso, { className = "", layout = "" } = {}) {
  const raw = String(iso || "").trim();
  if (!raw) return `<span class="muted">—</span>`;
  const d = new Date(raw);
  if (Number.isNaN(d.getTime())) return `<span class="mono">${esc(raw)}</span>`;
  const mode = getTimeDisplayMode();
  const title = whenTitle(raw, mode);
  const aria = whenAriaLabel(mode);
  const cls = ["kive-when", className].filter(Boolean).join(" ");
  const layoutAttr = layout === "stacked" ? ` data-when-layout="stacked"` : "";
  if (layout === "stacked") {
    const parts = formatWhenStacked(raw, mode);
    return `<button type="button" class="${esc(cls)}" data-iso="${esc(raw)}"${layoutAttr} title="${esc(title)}" aria-label="${esc(aria)}">
      <span class="observe-time">${esc(parts.time)}</span>
      ${parts.date ? `<span class="observe-date">${esc(parts.date)}</span>` : ""}
    </button>`;
  }
  return `<button type="button" class="${esc(cls)}" data-iso="${esc(raw)}" title="${esc(title)}" aria-label="${esc(aria)}">${esc(formatWhenMode(raw, mode))}</button>`;
}

/** Rewrite all `.kive-when[data-iso]` elements to match the current preference. */
export function refreshWhenElements(root = document) {
  const mode = getTimeDisplayMode();
  root.querySelectorAll(".kive-when[data-iso]").forEach((el) => {
    const iso = el.getAttribute("data-iso") || "";
    if (!iso) return;
    const title = whenTitle(iso, mode);
    const aria = whenAriaLabel(mode);
    if (el.getAttribute("data-when-layout") === "stacked") {
      const parts = formatWhenStacked(iso, mode);
      const timeEl = el.querySelector(".observe-time");
      const dateEl = el.querySelector(".observe-date");
      if (timeEl) timeEl.textContent = parts.time;
      if (dateEl) {
        if (parts.date) {
          dateEl.textContent = parts.date;
          dateEl.hidden = false;
        } else {
          dateEl.textContent = "";
          dateEl.hidden = true;
        }
      } else if (parts.date) {
        const span = document.createElement("span");
        span.className = "observe-date";
        span.textContent = parts.date;
        el.appendChild(span);
      }
      el.title = title;
      el.setAttribute("aria-label", aria);
      return;
    }
    el.textContent = formatWhenMode(iso, mode);
    el.title = title;
    el.setAttribute("aria-label", aria);
  });
}

let whenToggleBound = false;

/** One delegated click handler + preference refresh for `.kive-when`. */
export function bindWhenToggle(root = document) {
  if (whenToggleBound) return;
  whenToggleBound = true;
  root.addEventListener("click", (e) => {
    const el = e.target.closest?.(".kive-when[data-iso]");
    if (!el || !root.contains(el)) return;
    e.preventDefault();
    e.stopPropagation();
    toggleTimeDisplayMode();
  });
  window.addEventListener("kive:time-display", () => refreshWhenElements(document));
}

/**
 * Bind tab buttons to panes.
 * @param {object} opts
 * @param {ParentNode} [opts.root=document]
 * @param {string} opts.tabAttr data attribute name without data- prefix, e.g. "dep-tab"
 * @param {string} [opts.paneAttr] data attribute for panes, e.g. "dep-pane"
 * @param {string} [opts.panelId] id of one dynamic panel shared by all tabs
 * @param {(tabId: string) => void} [opts.onChange]
 */
export function bindTabs({ root = document, tabAttr, paneAttr, panelId, onChange } = {}) {
  const tabSel = `[data-${tabAttr}]`;
  const paneSel = paneAttr ? `[data-${paneAttr}]` : null;
  const tabs = [...root.querySelectorAll(tabSel)];
  const sharedPane = panelId ? document.getElementById(panelId) : null;
  if (sharedPane) {
    sharedPane.setAttribute("role", "tabpanel");
    sharedPane.setAttribute("tabindex", "0");
  }
  tabs.forEach((btn, index) => {
    if (!btn.id) btn.id = `${tabAttr}-tab-${index}`;
    const tabId = btn.getAttribute(`data-${tabAttr}`);
    const pane = paneSel
      ? [...root.querySelectorAll(paneSel)].find((el) => el.getAttribute(`data-${paneAttr}`) === tabId)
      : null;
    if (pane) {
      if (!pane.id) pane.id = `${tabAttr}-panel-${index}`;
      pane.setAttribute("role", "tabpanel");
      pane.setAttribute("aria-labelledby", btn.id);
      pane.setAttribute("tabindex", "0");
      btn.setAttribute("aria-controls", pane.id);
    } else if (sharedPane) {
      btn.setAttribute("aria-controls", sharedPane.id);
    }
  });
  const show = (tabId, { focus = false } = {}) => {
    let activeBtn = null;
    tabs.forEach((btn) => {
      const on = btn.getAttribute(`data-${tabAttr}`) === tabId;
      btn.classList.toggle("active", on);
      btn.setAttribute("aria-selected", on ? "true" : "false");
      btn.setAttribute("tabindex", on ? "0" : "-1");
      if (on) {
        activeBtn = btn;
        if (sharedPane) sharedPane.setAttribute("aria-labelledby", btn.id);
        if (focus) btn.focus();
      }
    });
    activeBtn?.scrollIntoView({ inline: "nearest", block: "nearest" });
    if (paneSel) {
      root.querySelectorAll(paneSel).forEach((pane) => {
        const on = pane.getAttribute(`data-${paneAttr}`) === tabId;
        pane.classList.toggle("hidden", !on);
        pane.hidden = !on;
      });
    }
    if (typeof onChange === "function") onChange(tabId);
  };
  const container = root.querySelector(tabSel)?.closest(".tabs") || root;
  container.addEventListener("click", (ev) => {
    const btn = ev.target.closest(tabSel);
    if (!btn || !container.contains(btn)) return;
    show(btn.getAttribute(`data-${tabAttr}`));
  });
  container.addEventListener("keydown", (ev) => {
    const btn = ev.target.closest(tabSel);
    if (!btn || !container.contains(btn)) return;
    const index = tabs.indexOf(btn);
    let next = null;
    if (ev.key === "ArrowRight") next = tabs[(index + 1) % tabs.length];
    else if (ev.key === "ArrowLeft") next = tabs[(index - 1 + tabs.length) % tabs.length];
    else if (ev.key === "Home") next = tabs[0];
    else if (ev.key === "End") next = tabs.at(-1);
    if (!next) return;
    ev.preventDefault();
    show(next.getAttribute(`data-${tabAttr}`), { focus: true });
  });
  return { show };
}

export function bindMenus(root = document) {
  if (!root || root.dataset?.menusBound === "1") return;
  if (root.dataset) root.dataset.menusBound = "1";
  let openMenu = null;
  let openTrigger = null;
  let typeahead = "";
  let typeaheadTimer = 0;

  const items = (menu) => [...menu.querySelectorAll('[role="menuitem"]:not(:disabled)')];
  const close = ({ restoreFocus = false } = {}) => {
    if (!openMenu) return;
    openMenu.classList.add("hidden");
    openTrigger?.setAttribute("aria-expanded", "false");
    if (restoreFocus) openTrigger?.focus();
    openMenu = null;
    openTrigger = null;
  };
  const open = (trigger, where = "first") => {
    close();
    const holder = trigger.closest(".btn-menu, .btn-split");
    const menu = holder?.querySelector('[role="menu"]');
    if (!menu) return;
    if (!menu.id) menu.id = `menu-${Math.random().toString(36).slice(2)}`;
    trigger.setAttribute("aria-controls", menu.id);
    items(menu).forEach((item) => item.setAttribute("tabindex", "-1"));
    menu.classList.remove("hidden");
    trigger.setAttribute("aria-expanded", "true");
    openMenu = menu;
    openTrigger = trigger;
    const target = where === "last" ? items(menu).at(-1) : items(menu)[0];
    target?.focus();
  };

  root.addEventListener("click", (ev) => {
    const trigger = ev.target.closest("[aria-haspopup='menu']");
    if (trigger && root.contains(trigger)) {
      ev.preventDefault();
      ev.stopPropagation();
      if (openTrigger === trigger) close({ restoreFocus: true });
      else open(trigger);
      return;
    }
    const item = ev.target.closest('[role="menuitem"]');
    if (item && openMenu?.contains(item)) close({ restoreFocus: true });
  });
  root.addEventListener("keydown", (ev) => {
    const trigger = ev.target.closest("[aria-haspopup='menu']");
    if (trigger && root.contains(trigger)) {
      if (["ArrowDown", "Enter", " "].includes(ev.key)) {
        ev.preventDefault();
        open(trigger);
      } else if (ev.key === "ArrowUp") {
        ev.preventDefault();
        open(trigger, "last");
      }
      return;
    }
    if (!openMenu || !openMenu.contains(ev.target)) return;
    const menuItems = items(openMenu);
    const index = Math.max(0, menuItems.indexOf(document.activeElement));
    let next = null;
    if (ev.key === "ArrowDown") next = menuItems[(index + 1) % menuItems.length];
    else if (ev.key === "ArrowUp") next = menuItems[(index - 1 + menuItems.length) % menuItems.length];
    else if (ev.key === "Home") next = menuItems[0];
    else if (ev.key === "End") next = menuItems.at(-1);
    else if (ev.key === "Escape") {
      ev.preventDefault();
      close({ restoreFocus: true });
      return;
    } else if (ev.key === "Tab") {
      close();
      return;
    } else if (ev.key.length === 1 && /\S/.test(ev.key)) {
      clearTimeout(typeaheadTimer);
      typeahead += ev.key.toLowerCase();
      typeaheadTimer = setTimeout(() => {
        typeahead = "";
      }, 500);
      next = menuItems.find((item) => item.textContent.trim().toLowerCase().startsWith(typeahead));
    }
    if (next) {
      ev.preventDefault();
      next.focus();
    }
  });
  document.addEventListener("click", (ev) => {
    if (openMenu && !openMenu.contains(ev.target) && ev.target !== openTrigger) close();
  });
}

export function confEditorMarkup(confTabs, activeConf) {
  return `
    <div class="panel">
      <div class="tabs" id="conf-tabs" role="tablist">
        ${confTabs
          .map(
            (t, i) =>
              `<button type="button" class="tab${i === 0 ? " active" : ""}" data-conf-tab="${esc(t.id)}" role="tab" aria-selected="${i === 0 ? "true" : "false"}">${esc(t.label)}</button>`
          )
          .join("")}
      </div>
      <div id="conf-panel">
        <p class="muted section-note" id="conf-path"><span class="mono">${esc(activeConf.path)}</span> · Managed by <span class="mono">kive push</span></p>
        <pre id="raw-conf" class="conf-editor" tabindex="0" aria-label="Configuration contents"></pre>
        <div class="row">
          <button type="button" class="btn" id="btn-load-conf">Reload</button>
        </div>
      </div>
    </div>
  `;
}

export function bindConfEditor(id, confTabs) {
  let activeConf = confTabs[0];
  let loadGen = 0;

  const loadConf = async () => {
    const conf = activeConf;
    const gen = ++loadGen;
    const el = $("raw-conf");
    const pathEl = $("conf-path");
    el.innerHTML = "";
    pathEl.innerHTML = `<span class="mono">${esc(conf.path)}</span> · Managed by <span class="mono">kive push</span>`;
    try {
      const res = await apiResponse(`/api/buckets/${id}/files/${conf.path}`);
      const text = await res.text();
      if (gen !== loadGen) return;
      el.innerHTML = text ? highlightConf(text) : "";
    } catch (e) {
      if (gen !== loadGen) return;
      el.innerHTML = "";
      throw e;
    }
  };

  bindTabs({
    root: $("conf-tabs") || document,
    tabAttr: "conf-tab",
    panelId: "conf-panel",
    onChange: (tabId) => {
      const next = confTabs.find((t) => t.id === tabId);
      if (!next) return;
      activeConf = next;
      loadConf().catch((e) => toast(e.message, "err"));
    },
  });

  $("btn-load-conf").onclick = () => loadConf().catch((e) => toast(e.message, "err"));
  loadConf().catch((e) => toast(e.message, "err"));
}
