// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { api } from "../api.js";
import { loadRunHistory, pollRun } from "../logs.js";
import { state } from "../state.js";
import {
  $,
  createPager,
  emptyStateHtml,
  esc,
  formatWhenLocal,
  opLabel,
  pagerHtml,
  toast,
} from "../ui-kit.js";

const CALENDAR_OPS = new Set(["push", "build", "deploy", "scheduled_deploy", "promote", "health_check"]);
const WEEKDAYS = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"];
const MONTHS = [
  "January",
  "February",
  "March",
  "April",
  "May",
  "June",
  "July",
  "August",
  "September",
  "October",
  "November",
  "December",
];

function storageKey(bucketId) {
  return `kive.calendar.${bucketId}`;
}

function pad2(n) {
  return String(n).padStart(2, "0");
}

function localDayKey(iso) {
  const d = new Date(iso || "");
  if (Number.isNaN(d.getTime())) return "";
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`;
}

function todayKey() {
  const d = new Date();
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`;
}

function monthLabel(year, month) {
  return `${MONTHS[month]} ${year}`;
}

function dayLabel(dayKey) {
  const [y, m, d] = dayKey.split("-").map(Number);
  if (!y || !m || !d) return dayKey;
  const dt = new Date(y, m - 1, d);
  return dt.toLocaleDateString(undefined, {
    weekday: "short",
    month: "short",
    day: "numeric",
    year: "numeric",
  });
}

function timeLabel(iso) {
  const d = new Date(iso || "");
  if (Number.isNaN(d.getTime())) return "—";
  return `${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
}

function statusBadgeClass(st) {
  if (st === "succeeded") return "ok";
  if (st === "failed" || st === "cancelled") return "warn";
  return "";
}

function loadPrefs(bucketId) {
  const defaults = {
    year: new Date().getFullYear(),
    month: new Date().getMonth(),
    selectedDay: todayKey(),
    ops: { push: true, build: true, deploy: true, scheduled_deploy: true, promote: true, health_check: true },
    outcome: "all",
  };
  try {
    const raw = sessionStorage.getItem(storageKey(bucketId));
    if (!raw) return defaults;
    const parsed = JSON.parse(raw);
    return {
      year: Number.isInteger(parsed.year) ? parsed.year : defaults.year,
      month: Number.isInteger(parsed.month) && parsed.month >= 0 && parsed.month <= 11 ? parsed.month : defaults.month,
      selectedDay: typeof parsed.selectedDay === "string" && parsed.selectedDay ? parsed.selectedDay : defaults.selectedDay,
      ops: {
        push: parsed.ops?.push !== false,
        build: parsed.ops?.build !== false,
        deploy: parsed.ops?.deploy !== false,
        // Default on for existing sessions that predate this filter.
        scheduled_deploy: parsed.ops?.scheduled_deploy !== false,
        promote: parsed.ops?.promote !== false,
        health_check: parsed.ops?.health_check !== false,
      },
      outcome: ["all", "succeeded", "failed", "running"].includes(parsed.outcome)
        ? parsed.outcome
        : defaults.outcome,
    };
  } catch {
    return defaults;
  }
}

function savePrefs(bucketId, prefs) {
  try {
    sessionStorage.setItem(storageKey(bucketId), JSON.stringify(prefs));
  } catch {
    /* ignore quota / private mode */
  }
}

function filterRuns(runs, prefs) {
  return runs.filter((r) => {
    const op = String(r.op || "");
    if (!CALENDAR_OPS.has(op)) return false;
    if (!prefs.ops[op]) return false;
    const st = String(r.status || "");
    if (prefs.outcome === "succeeded" && st !== "succeeded") return false;
    if (prefs.outcome === "failed" && st !== "failed") return false;
    if (prefs.outcome === "running" && st !== "running") return false;
    return true;
  });
}

function groupByDay(runs) {
  const map = new Map();
  for (const r of runs) {
    const key = localDayKey(r.started_at);
    if (!key) continue;
    if (!map.has(key)) map.set(key, []);
    map.get(key).push(r);
  }
  for (const list of map.values()) {
    list.sort((a, b) => String(b.started_at || "").localeCompare(String(a.started_at || "")));
  }
  return map;
}

function buildMonthCells(year, month) {
  const first = new Date(year, month, 1);
  const startPad = first.getDay();
  const daysInMonth = new Date(year, month + 1, 0).getDate();
  const cells = [];
  for (let i = 0; i < startPad; i++) cells.push(null);
  for (let day = 1; day <= daysInMonth; day++) {
    cells.push(`${year}-${pad2(month + 1)}-${pad2(day)}`);
  }
  while (cells.length % 7 !== 0) cells.push(null);
  return cells;
}

function dotsHtml(dayRuns) {
  if (!dayRuns?.length) return "";
  const seen = [];
  const hasFailed = dayRuns.some((r) => r.status === "failed");
  for (const r of dayRuns) {
    const op = r.op;
    if (!seen.includes(op) && seen.length < 5) seen.push(op);
  }
  return `<span class="cal-dots${hasFailed ? " has-failed" : ""}" aria-hidden="true">${seen
    .map((op) => `<span class="cal-dot cal-dot-${esc(op)}"></span>`)
    .join("")}</span>`;
}

function openRun(bucketId, run) {
  if (!run?.id) return;
  if (run.status === "running") pollRun(bucketId, run.id, run.op);
  else loadRunHistory(bucketId, run.id, { pin: true });
}

export async function renderCalendar() {
  const id = state.bucket.id;
  const prefs = loadPrefs(id);
  let runs = [];
  try {
    const raw = await api(`/api/buckets/${id}/runs`);
    runs = Array.isArray(raw) ? raw : [];
  } catch (e) {
    toast(e.message, "err");
  }

  $("app").innerHTML = `
    <div class="page-head">
      <div>
        <h1>Calendar</h1>
        <p class="lead">Push, build, deploy, promote, and health-check runs for this bucket.</p>
      </div>
      <button type="button" class="btn btn-ghost" id="cal-refresh">Refresh</button>
    </div>
    <div class="panel cal-panel">
      <div class="cal-toolbar">
        <div class="cal-nav" role="group" aria-label="Month">
          <button type="button" class="btn btn-ghost btn-sm" id="cal-prev" aria-label="Previous month">←</button>
          <h2 class="cal-month-label flush" id="cal-month-label"></h2>
          <button type="button" class="btn btn-ghost btn-sm" id="cal-next" aria-label="Next month">→</button>
          <button type="button" class="btn btn-ghost btn-sm" id="cal-today">Today</button>
        </div>
        <div class="cal-filters">
          <div class="cal-chips" role="group" aria-label="Event types">
            <button type="button" class="cal-chip" data-cal-op="push" aria-pressed="true">Push</button>
            <button type="button" class="cal-chip" data-cal-op="build" aria-pressed="true">Build</button>
            <button type="button" class="cal-chip" data-cal-op="deploy" aria-pressed="true">Deploy</button>
            <button type="button" class="cal-chip" data-cal-op="scheduled_deploy" aria-pressed="true">Scheduled</button>
            <button type="button" class="cal-chip" data-cal-op="promote" aria-pressed="true">Promote</button>
            <button type="button" class="cal-chip" data-cal-op="health_check" aria-pressed="true">Health</button>
          </div>
          <label class="cal-outcome-label">
            <span class="sr-only">Outcome</span>
            <select id="cal-outcome" aria-label="Filter by outcome">
              <option value="all">All outcomes</option>
              <option value="succeeded">Succeeded</option>
              <option value="failed">Failed</option>
              <option value="running">Running</option>
            </select>
          </label>
        </div>
      </div>
      <div class="cal-weekdays" aria-hidden="true">
        ${WEEKDAYS.map((d) => `<div class="cal-weekday">${d}</div>`).join("")}
      </div>
      <div class="cal-grid" id="cal-grid" role="grid" aria-labelledby="cal-month-label"></div>
      <div class="cal-agenda" id="cal-agenda"></div>
    </div>
  `;

  const grid = $("cal-grid");
  const agenda = $("cal-agenda");
  const monthLabelEl = $("cal-month-label");
  const outcomeSel = $("cal-outcome");
  const agendaPager = createPager("cal-agenda");
  outcomeSel.value = prefs.outcome;

  const syncChips = () => {
    $("app").querySelectorAll("[data-cal-op]").forEach((btn) => {
      const op = btn.dataset.calOp;
      const on = !!prefs.ops[op];
      btn.setAttribute("aria-pressed", on ? "true" : "false");
      btn.classList.toggle("is-on", on);
    });
  };

  const paint = () => {
    monthLabelEl.textContent = monthLabel(prefs.year, prefs.month);
    const filtered = filterRuns(runs, prefs);
    const byDay = groupByDay(filtered);
    const cells = buildMonthCells(prefs.year, prefs.month);
    const today = todayKey();

    // Keep selected day in-month when possible
    const selectedInMonth = prefs.selectedDay?.startsWith(
      `${prefs.year}-${pad2(prefs.month + 1)}-`
    );
    if (!selectedInMonth) {
      const firstWithEvents = cells.find((k) => k && byDay.has(k));
      prefs.selectedDay = firstWithEvents || `${prefs.year}-${pad2(prefs.month + 1)}-01`;
    }
    savePrefs(id, prefs);

    grid.innerHTML = "";
    let weekRow = null;
    cells.forEach((dayKey, i) => {
      if (i % 7 === 0) {
        weekRow = document.createElement("div");
        weekRow.className = "cal-week";
        weekRow.setAttribute("role", "row");
        grid.appendChild(weekRow);
      }
      const cell = document.createElement("div");
      cell.className = "cal-cell";
      cell.setAttribute("role", "gridcell");
      if (!dayKey) {
        cell.classList.add("is-empty");
        cell.innerHTML = `<span class="cal-day-pad"></span>`;
        weekRow.appendChild(cell);
        return;
      }
      const dayRuns = byDay.get(dayKey) || [];
      const dayNum = Number(dayKey.slice(-2));
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "cal-day";
      btn.dataset.day = dayKey;
      if (dayKey === today) btn.classList.add("is-today");
      if (dayKey === prefs.selectedDay) btn.classList.add("is-selected");
      if (dayRuns.length) btn.classList.add("has-events");
      if (dayRuns.some((r) => r.status === "failed")) btn.classList.add("has-failed");
      const countLabel = dayRuns.length
        ? `, ${dayRuns.length} event${dayRuns.length === 1 ? "" : "s"}`
        : ", no events";
      btn.setAttribute("aria-label", `${dayLabel(dayKey)}${countLabel}`);
      if (dayKey === prefs.selectedDay) btn.setAttribute("aria-current", "date");
      btn.innerHTML = `<span class="cal-day-num">${dayNum}</span>${dotsHtml(dayRuns)}`;
      btn.onclick = () => {
        prefs.selectedDay = dayKey;
        agendaPager.reset();
        paint();
      };
      cell.appendChild(btn);
      weekRow.appendChild(cell);
    });

    const dayRuns = byDay.get(prefs.selectedDay) || [];
    const monthHasAny = filtered.some((r) => {
      const key = localDayKey(r.started_at);
      return key.startsWith(`${prefs.year}-${pad2(prefs.month + 1)}-`);
    });

    if (!dayRuns.length) {
      agenda.innerHTML = `
        <div class="cal-agenda-head">
          <h3 class="flush">${esc(dayLabel(prefs.selectedDay))}</h3>
        </div>
        ${
          monthHasAny
            ? `<p class="muted section-note">No matching events on this day.</p>`
            : emptyStateHtml({
                title: "No matching events",
                body: "No push, build, deploy, scheduled deploy, promote, or health-check runs match the current filters in this month. Retention limits how far back runs appear.",
              })
        }`;
      return;
    }

    agenda.innerHTML = `
      <div class="cal-agenda-head">
        <h3 class="flush">${esc(dayLabel(prefs.selectedDay))}</h3>
        <span class="muted">${dayRuns.length} event${dayRuns.length === 1 ? "" : "s"}</span>
      </div>
      <div class="cal-agenda-list" id="cal-agenda-list"></div>
      ${pagerHtml("cal-agenda")}`;
    const sliced = agendaPager.slice(dayRuns);
    agendaPager.paintControls("events", sliced);
    agendaPager.bind(() => paint());
    const list = $("cal-agenda-list");
    for (const r of sliced.items) {
      const row = document.createElement("button");
      row.type = "button";
      row.className = "cal-event-row";
      const st = r.status || "—";
      const badge = statusBadgeClass(st);
      const runId = String(r.id || "");
      const shortId = runId ? runId.slice(0, 8) : "—";
      const whenFull = formatWhenLocal(r.started_at);
      row.innerHTML = `
        <time class="cal-event-time mono" datetime="${esc(r.started_at || "")}" title="${esc(whenFull)}">${esc(
          timeLabel(r.started_at)
        )}</time>
        <div class="cal-event-main">
          <strong>${esc(opLabel(r.op))}</strong>
          <span class="badge ${badge}">${esc(st)}</span>
        </div>
        <span class="mono muted cal-event-id" title="${esc(runId)}">${esc(shortId)}</span>`;
      row.onclick = () => openRun(id, r);
      list.appendChild(row);
    }
  };

  syncChips();
  paint();

  $("cal-prev").onclick = () => {
    prefs.month -= 1;
    if (prefs.month < 0) {
      prefs.month = 11;
      prefs.year -= 1;
    }
    agendaPager.reset();
    paint();
  };
  $("cal-next").onclick = () => {
    prefs.month += 1;
    if (prefs.month > 11) {
      prefs.month = 0;
      prefs.year += 1;
    }
    agendaPager.reset();
    paint();
  };
  $("cal-today").onclick = () => {
    const now = new Date();
    prefs.year = now.getFullYear();
    prefs.month = now.getMonth();
    prefs.selectedDay = todayKey();
    agendaPager.reset();
    paint();
  };
  $("cal-refresh").onclick = async () => {
    try {
      const raw = await api(`/api/buckets/${id}/runs`);
      runs = Array.isArray(raw) ? raw : [];
      paint();
      toast("Calendar refreshed");
    } catch (e) {
      toast(e.message, "err");
    }
  };
  outcomeSel.onchange = () => {
    prefs.outcome = outcomeSel.value;
    agendaPager.reset();
    paint();
  };
  $("app").querySelectorAll("[data-cal-op]").forEach((btn) => {
    btn.onclick = () => {
      const op = btn.dataset.calOp;
      prefs.ops[op] = !prefs.ops[op];
      // Keep at least one op selected
      if (!prefs.ops.push && !prefs.ops.build && !prefs.ops.deploy && !prefs.ops.scheduled_deploy && !prefs.ops.promote && !prefs.ops.health_check) {
        prefs.ops[op] = true;
        toast("Keep at least one event type selected");
      }
      syncChips();
      agendaPager.reset();
      paint();
    };
  });

  // Keyboard: arrow keys move between days when focus is in the grid
  grid.addEventListener("keydown", (ev) => {
    const focused = ev.target.closest(".cal-day");
    if (!focused) return;
    const days = [...grid.querySelectorAll(".cal-day")];
    const idx = days.indexOf(focused);
    if (idx < 0) return;
    let next = -1;
    if (ev.key === "ArrowRight") next = idx + 1;
    else if (ev.key === "ArrowLeft") next = idx - 1;
    else if (ev.key === "ArrowDown") next = idx + 7;
    else if (ev.key === "ArrowUp") next = idx - 7;
    else if (ev.key === "Home") next = 0;
    else if (ev.key === "End") next = days.length - 1;
    else return;
    if (next < 0 || next >= days.length) return;
    ev.preventDefault();
    prefs.selectedDay = days[next].dataset.day;
    agendaPager.reset();
    paint();
    $("cal-grid").querySelector(`.cal-day[data-day="${CSS.escape(prefs.selectedDay)}"]`)?.focus();
  });
}
