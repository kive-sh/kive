// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { esc, getTimeDisplayMode, toggleTimeDisplayMode } from "./ui-kit.js";
import { parseDuration } from "./prom.js";

const PRESETS = ["15m", "1h", "6h", "24h"];

export const DEFAULT_TIME_RANGE = "15m";

/** Shared Observe range ids (Logs also has 7d). Unknown values fall back to 15m. */
export function resolveDashboardRange(initial) {
  const raw = String(initial || "").trim();
  if (!raw) return DEFAULT_TIME_RANGE;
  if (raw === "custom" || PRESETS.includes(raw)) return raw;
  return DEFAULT_TIME_RANGE;
}

function resolveTimeRange(initial) {
  return resolveDashboardRange(initial);
}

function shortZoneName(d = new Date()) {
  try {
    const parts = new Intl.DateTimeFormat(undefined, { timeZoneName: "short" }).formatToParts(d);
    return (parts.find((p) => p.type === "timeZoneName") || {}).value || "Local";
  } catch {
    return "Local";
  }
}

function timeZoneButtonLabel() {
  return getTimeDisplayMode() === "local" ? shortZoneName() : "UTC";
}

function timeZoneButtonAria() {
  return getTimeDisplayMode() === "local" ? "Show time in UTC" : "Show time in local timezone";
}

export function timeBarHtml({ presets = PRESETS, initial } = {}) {
  initial = resolveTimeRange(initial);
  const buttons = presets
    .map(
      (p) =>
        `<button type="button" class="obs-time-preset${p === initial ? " active" : ""}" data-range="${esc(p)}">${esc(p)}</button>`
    )
    .join("");
  return `
    <div class="obs-time-bar">
      <div class="obs-time-controls" role="group" aria-label="Time range">
        ${buttons}
        <button type="button" class="obs-time-preset" data-range="custom" id="obsCustomToggle">Custom</button>
        <button type="button" class="obs-time-refresh" data-obs-refresh aria-label="Refresh charts">Refresh</button>
        <button type="button" class="obs-time-refresh" data-obs-reset-zoom hidden>Reset zoom</button>
        <button type="button" class="obs-time-refresh" data-obs-time-zone aria-label="${esc(timeZoneButtonAria())}">${esc(timeZoneButtonLabel())}</button>
      </div>
      <div class="obs-time-custom" id="obsTimeCustom" hidden>
        <label>From <input type="datetime-local" id="obsTimeStart" step="1" /></label>
        <label>To <input type="datetime-local" id="obsTimeEnd" step="1" /></label>
        <button type="button" class="obs-time-refresh" data-obs-custom-apply>Apply</button>
      </div>
    </div>`;
}

/**
 * Bind time bar. onChange({ startSec, endSec, step, label }) when range changes.
 * Returns { getWindow, setZoom, clearZoom, destroy }.
 */
export function bindTimeBar(root, { initial, onChange } = {}) {
  let currentRange = resolveTimeRange(initial);
  let zoomWindow = null;
  let customRange = null;

  const pad = (n) => String(n).padStart(2, "0");
  const toLocalInput = (d) =>
    `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;

  const getWindow = () => {
    if (zoomWindow) {
      const duration = Math.max(60, zoomWindow.endSec - zoomWindow.startSec);
      const step = Math.max(15, Math.floor(duration / 240));
      return {
        start: new Date(zoomWindow.startSec * 1000),
        end: new Date(zoomWindow.endSec * 1000),
        startSec: zoomWindow.startSec,
        endSec: zoomWindow.endSec,
        step,
        label: "zoom",
      };
    }
    if (customRange) {
      const duration = Math.max(60, customRange.endSec - customRange.startSec);
      const step = Math.max(15, Math.floor(duration / 240));
      return { ...customRange, step, label: "custom", start: new Date(customRange.startSec * 1000), end: new Date(customRange.endSec * 1000) };
    }
    const now = Math.floor(Date.now() / 1000);
    const duration = parseDuration(currentRange);
    const step = Math.max(15, Math.floor(duration / 240));
    const endSec = now - (now % step);
    const startSec = endSec - duration;
    return {
      start: new Date(startSec * 1000),
      end: new Date(endSec * 1000),
      startSec,
      endSec,
      step,
      label: currentRange,
    };
  };

  const emit = () => {
    if (typeof onChange === "function") onChange(getWindow());
  };

  const resetBtn = root.querySelector("[data-obs-reset-zoom]");
  const customPanel = root.querySelector("#obsTimeCustom");
  const customToggle = root.querySelector("#obsCustomToggle");

  const setActivePreset = (range) => {
    root.querySelectorAll(".obs-time-preset").forEach((btn) => {
      btn.classList.toggle("active", btn.dataset.range === range);
    });
  };

  root.querySelectorAll(".obs-time-preset").forEach((btn) => {
    btn.addEventListener("click", () => {
      const range = btn.dataset.range;
      if (range === "custom") {
        customPanel.hidden = !customPanel.hidden;
        customToggle.classList.toggle("active", !customPanel.hidden);
        if (!customPanel.hidden) {
          const win = getWindow();
          root.querySelector("#obsTimeStart").value = toLocalInput(win.start);
          root.querySelector("#obsTimeEnd").value = toLocalInput(win.end);
        }
        return;
      }
      currentRange = range;
      customRange = null;
      zoomWindow = null;
      customPanel.hidden = true;
      customToggle.classList.remove("active");
      if (resetBtn) resetBtn.hidden = true;
      setActivePreset(range);
      emit();
    });
  });

  root.querySelector("[data-obs-custom-apply]")?.addEventListener("click", () => {
    const startVal = root.querySelector("#obsTimeStart")?.value;
    const endVal = root.querySelector("#obsTimeEnd")?.value;
    if (!startVal || !endVal) return;
    const startSec = Math.floor(new Date(startVal).getTime() / 1000);
    const endSec = Math.floor(new Date(endVal).getTime() / 1000);
    if (!(endSec > startSec)) return;
    customRange = { startSec, endSec };
    zoomWindow = null;
    currentRange = "custom";
    setActivePreset("custom");
    if (resetBtn) resetBtn.hidden = true;
    emit();
  });

  root.querySelector("[data-obs-refresh]")?.addEventListener("click", emit);

  const zoneBtn = root.querySelector("[data-obs-time-zone]");
  const paintZone = () => {
    if (!zoneBtn) return;
    zoneBtn.textContent = timeZoneButtonLabel();
    zoneBtn.setAttribute("aria-label", timeZoneButtonAria());
  };
  paintZone();
  zoneBtn?.addEventListener("click", () => {
    toggleTimeDisplayMode();
  });
  const onTimeDisplay = () => paintZone();
  window.addEventListener("kive:time-display", onTimeDisplay);

  resetBtn?.addEventListener("click", () => {
    zoomWindow = null;
    resetBtn.hidden = true;
    setActivePreset(currentRange);
    emit();
  });

  setActivePreset(currentRange);

  const setZoom = (startDate, endDate) => {
    const startSec = Math.floor(startDate.getTime() / 1000);
    const endSec = Math.ceil(endDate.getTime() / 1000);
    if (endSec - startSec < 30) return;
    zoomWindow = { startSec, endSec };
    root.querySelectorAll(".obs-time-preset").forEach((btn) => btn.classList.remove("active"));
    if (resetBtn) resetBtn.hidden = false;
    emit();
  };

  const clearZoom = () => {
    if (!zoomWindow) return;
    zoomWindow = null;
    if (resetBtn) resetBtn.hidden = true;
    setActivePreset(currentRange);
    emit();
  };

  const destroy = () => {
    window.removeEventListener("kive:time-display", onTimeDisplay);
  };

  return { getWindow, setZoom, clearZoom, emit, destroy };
}
