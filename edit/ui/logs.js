// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { api } from "./api.js";
import { $, clearStatus, setStatus, toast } from "./kit.js";
import { confirmLeave } from "./leave-guard.js";

const NEAR_BOTTOM_PX = 40;
let follow = true;
let pollTimer = null;
let lastLog = "";

function logsPanel() {
  return $("logs-panel");
}

function isNearBottom(el) {
  return el.scrollHeight - el.scrollTop - el.clientHeight <= NEAR_BOTTOM_PX;
}

function syncFollowBtn() {
  const btn = $("btn-logs-follow");
  if (!btn) return;
  btn.textContent = follow ? "Pause" : "Follow";
  btn.setAttribute("aria-pressed", follow ? "true" : "false");
}

function scrollIfFollowing() {
  if (!follow) return;
  const el = $("logs-live");
  if (el) el.scrollTop = el.scrollHeight;
}

function setValidateBusy(busy) {
  const btn = $("btn-validate");
  if (btn) btn.disabled = !!busy;
}

export function setLogsFollow(on) {
  follow = !!on;
  syncFollowBtn();
  if (follow) scrollIfFollowing();
}

export function toggleLogsPanel() {
  const panel = logsPanel();
  if (!panel) return;
  const open = panel.classList.contains("collapsed");
  if (open) openLogsPanel();
  else collapseLogsPanel();
}

export function openLogsPanel() {
  const panel = logsPanel();
  if (!panel) return;
  panel.classList.remove("collapsed");
  panel.setAttribute("aria-hidden", "false");
  panel.inert = false;
  $("btn-logs-toggle")?.setAttribute("aria-expanded", "true");
  $("btn-status-open")?.setAttribute("aria-expanded", "true");
  scrollIfFollowing();
}

export function collapseLogsPanel() {
  const panel = logsPanel();
  if (!panel) return;
  panel.classList.add("collapsed");
  panel.setAttribute("aria-hidden", "true");
  panel.inert = true;
  $("btn-logs-toggle")?.setAttribute("aria-expanded", "false");
  $("btn-status-open")?.setAttribute("aria-expanded", "false");
}

export function clearLiveLogs() {
  lastLog = "";
  const el = $("logs-live");
  if (el) el.textContent = "";
  const label = $("logs-run-label");
  if (label) label.textContent = "";
}

function writeLog(text) {
  const el = $("logs-live");
  if (!el) return;
  el.textContent = text || "";
  scrollIfFollowing();
}

function stopPoll() {
  if (pollTimer != null) {
    clearInterval(pollTimer);
    pollTimer = null;
  }
}

async function tickStatus() {
  try {
    const st = await api("/api/build/status");
    const log = st.log || "";
    if (log !== lastLog) {
      lastLog = log;
      writeLog(log);
    }
    if (st.running) {
      setValidateBusy(true);
      setStatus("Build", "Running…", "run");
      const label = $("logs-run-label");
      if (label) label.textContent = "· running";
      return true;
    }
    setValidateBusy(false);
    if (st.error) {
      setStatus("Build failed", st.error, "err");
      const label = $("logs-run-label");
      if (label) label.textContent = "· failed";
      stopPoll();
      return false;
    }
    if (st.ok) {
      setStatus("Build", "Succeeded", "ok");
      const label = $("logs-run-label");
      if (label) label.textContent = "· ok";
      stopPoll();
      return false;
    }
    stopPoll();
    return false;
  } catch (e) {
    setValidateBusy(false);
    setStatus("Build status", e.message, "err");
    stopPoll();
    return false;
  }
}

/** Start a build and poll status into the activity dock. */
export async function startBuild() {
  setValidateBusy(true);
  openLogsPanel();
  clearLiveLogs();
  setStatus("Build", "Starting…", "run");
  try {
    await api("/api/build", { method: "POST", body: "{}" });
  } catch (e) {
    setValidateBusy(false);
    setStatus("Build", e.message, "err");
    throw e;
  }
  stopPoll();
  await tickStatus();
  pollTimer = setInterval(() => {
    tickStatus().catch(() => {});
  }, 800);
}

async function onValidateClick() {
  const btn = $("btn-validate");
  if (btn?.disabled) return;
  if (!(await confirmLeave())) return;
  try {
    await startBuild();
    toast("Validate started");
  } catch (e) {
    toast(e.message, "err");
  }
}

export function initLogs() {
  syncFollowBtn();
  const panel = logsPanel();
  if (panel) {
    panel.inert = panel.classList.contains("collapsed");
  }
  $("btn-logs-toggle").onclick = toggleLogsPanel;
  $("btn-status-open").onclick = toggleLogsPanel;
  $("btn-logs-collapse").onclick = collapseLogsPanel;
  $("btn-logs-clear").onclick = clearLiveLogs;
  $("btn-logs-follow").onclick = () => setLogsFollow(!follow);
  $("btn-status-dismiss").onclick = () => clearStatus();
  $("btn-validate")?.addEventListener("click", () => {
    onValidateClick().catch(() => {});
  });
  $("logs-live")?.addEventListener("scroll", (e) => {
    const near = isNearBottom(e.currentTarget);
    if (near !== follow) setLogsFollow(near);
  });
  // Resume if a build is already running (page reload).
  api("/api/build/status")
    .then((st) => {
      if (st?.running || st?.log) {
        lastLog = st.log || "";
        writeLog(lastLog);
        if (st.running) {
          setValidateBusy(true);
          openLogsPanel();
          setStatus("Build", "Running…", "run");
          pollTimer = setInterval(() => {
            tickStatus().catch(() => {});
          }, 800);
        } else if (st.error) {
          setStatus("Build failed", st.error, "err");
        } else if (st.ok) {
          setStatus("Build", "Succeeded", "ok");
        }
      }
    })
    .catch(() => {});
}
