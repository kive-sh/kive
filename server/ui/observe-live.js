// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

export const OBSERVE_LIVE_REFRESH_MS = 5000;
export const OBSERVE_LIVE_TRANSITION_MS = 800;
// Range charts change slowly and are expensive (many series over a window), so
// they refresh far less often than the summary stat cards.
export const OBSERVE_RANGE_REFRESH_MS = 15000;

/**
 * Start a non-overlapping poll loop. Returns a stop() function.
 * Call stop() when navigating away from the page.
 * @param {() => (void|Promise<void>)} tick
 * @param {{ intervalMs?: number, onError?: Function, immediate?: boolean }} [opts]
 */
export function startLiveLoop(tick, { intervalMs = OBSERVE_LIVE_REFRESH_MS, onError, immediate = true } = {}) {
  let busy = false;
  let timer = null;
  let stopped = false;

  const run = async () => {
    if (stopped || busy) return;
    busy = true;
    try {
      await tick();
    } catch (e) {
      if (typeof onError === "function") onError(e);
    } finally {
      busy = false;
    }
  };

  const onVis = () => {
    if (typeof document !== "undefined" && document.visibilityState === "visible") {
      run();
    }
  };
  if (typeof document !== "undefined") {
    document.addEventListener("visibilitychange", onVis);
  }

  if (immediate) run();
  timer = setInterval(run, intervalMs);

  return () => {
    stopped = true;
    if (timer != null) {
      clearInterval(timer);
      timer = null;
    }
    if (typeof document !== "undefined") {
      document.removeEventListener("visibilitychange", onVis);
    }
  };
}

export function progressLevel(percent) {
  return percent >= 90 ? "crit" : percent >= 75 ? "warn" : "";
}

export function ensureProgress(cell, label = "Usage") {
  if (!cell) return null;
  let wrap = cell.querySelector(".progress");
  if (wrap) return wrap;
  const name = cell.classList.contains("metric-cpu")
    ? "CPU"
    : cell.classList.contains("metric-mem")
      ? "Memory"
      : label;
  cell.innerHTML = `
    <div class="progress" role="progressbar" aria-label="${name}" aria-valuemin="0" aria-valuemax="100" aria-valuenow="0">
      <div class="progress-fill"></div>
      <span class="progress-label muted">—</span>
    </div>`;
  return cell.querySelector(".progress");
}

export function updateProgress(cell, percent) {
  if (!cell) return;
  const p = isFinite(percent) ? Math.max(0, Math.min(100, percent)) : 0;
  const wrap = ensureProgress(cell);
  if (!wrap) return;
  const fill = wrap.querySelector(".progress-fill");
  const label = wrap.querySelector(".progress-label");
  fill.style.setProperty("width", `${p.toFixed(1)}%`);
  fill.className = `progress-fill ${progressLevel(p)}`;
  label.textContent = isFinite(percent) ? `${p.toFixed(1)}%` : "—";
  label.classList.remove("muted");
  wrap.setAttribute("aria-valuenow", String(Math.round(p)));
}

export function setLiveText(el, text) {
  if (!el || el.textContent === text) return;
  el.classList.add("value-changing");
  el.textContent = text;
  setTimeout(() => el.classList.remove("value-changing"), OBSERVE_LIVE_TRANSITION_MS);
}

export function setLiveStat(el, text) {
  if (!el || el.textContent === text) return;
  el.classList.add("updating");
  el.textContent = text;
  setTimeout(() => el.classList.remove("updating"), OBSERVE_LIVE_TRANSITION_MS);
}
