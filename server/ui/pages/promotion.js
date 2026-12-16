// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { api } from "../api.js";
import { loadRunHistory } from "../logs.js";
import { runAction } from "../run-action.js";
import { syncShipBusy } from "../ship-busy.js";
import { state } from "../state.js";
import { $, bindTabs, createPager, emptyStateHtml, esc, formatWhen, formatWhenLocal, pagerHtml, setStatus, toast, whenHtml } from "../ui-kit.js";

const WEEKDAYS = [
  ["mon", "Mon"],
  ["tue", "Tue"],
  ["wed", "Wed"],
  ["thu", "Thu"],
  ["fri", "Fri"],
  ["sat", "Sat"],
  ["sun", "Sun"],
];
const MONTHS = [
  [1, "Jan"],
  [2, "Feb"],
  [3, "Mar"],
  [4, "Apr"],
  [5, "May"],
  [6, "Jun"],
  [7, "Jul"],
  [8, "Aug"],
  [9, "Sep"],
  [10, "Oct"],
  [11, "Nov"],
  [12, "Dec"],
];
const WEEKS = [
  ["first", "first"],
  ["second", "second"],
  ["third", "third"],
  ["fourth", "fourth"],
  ["last", "last"],
];
const WEEKDAY_LABEL = Object.fromEntries(WEEKDAYS.map(([k, lab]) => [k, lab]));

function statusBadge(status) {
  const s = String(status || "").toLowerCase();
  if (s === "succeeded") return `<span class="badge ok">${esc(s)}</span>`;
  if (s === "failed" || s === "cancelled") return `<span class="badge warn">${esc(s)}</span>`;
  if (s === "running") return `<span class="badge warn">${esc(s)}</span>`;
  return `<span class="badge">${esc(s || "—")}</span>`;
}

function defaultWindow() {
  return {
    recurrence: "weekly",
    days: ["sat", "sun"],
    monthly_by: "day",
    week: "first",
    weekday: "sun",
    monthdays: [1],
    months: [],
    limitMonths: false,
    start: "00:00",
    end: "23:59",
  };
}

function normalizeWindow(raw) {
  const w = defaultWindow();
  if (!raw || typeof raw !== "object") return w;
  w.recurrence = ["daily", "weekly", "monthly", "yearly"].includes(raw.recurrence) ? raw.recurrence : "weekly";
  w.days = Array.isArray(raw.days) ? raw.days.map(String) : w.days;
  w.monthly_by = raw.monthly_by === "weekday" ? "weekday" : "day";
  w.week = WEEKS.some(([k]) => k === raw.week) ? raw.week : "first";
  w.weekday = WEEKDAYS.some(([k]) => k === raw.weekday) ? raw.weekday : "sun";
  w.limitMonths = Boolean(Array.isArray(raw.months) && raw.months.length) || raw.recurrence === "yearly";
  w.monthdays = Array.isArray(raw.monthdays) && raw.monthdays.length
    ? raw.monthdays.map((d) => (d === "last" || d === -1 ? "last" : Number(d)))
    : [1];
  w.months = Array.isArray(raw.months) ? raw.months.map(Number).filter((n) => n >= 1 && n <= 12) : [];
  w.start = String(raw.start || "00:00");
  w.end = String(raw.end || "23:59");
  return w;
}

function formatDayList(days) {
  const labels = (days || []).map((d) => WEEKDAY_LABEL[d] || d);
  if (!labels.length) return "(no days selected)";
  if (labels.length === 1) return labels[0];
  if (labels.length === 2) return `${labels[0]} and ${labels[1]}`;
  return `${labels.slice(0, -1).join(", ")}, and ${labels[labels.length - 1]}`;
}

function formatMonthList(months) {
  const labels = (months || []).map((m) => MONTHS[m - 1]?.[1] || String(m));
  if (!labels.length) return "(no months selected)";
  if (labels.length <= 3) return labels.join(", ");
  return `${labels.slice(0, 3).join(", ")}…`;
}

function isOvernight(w) {
  return String(w.end || "") <= String(w.start || "");
}

function summarizeWindow(w) {
  const time = isOvernight(w)
    ? `${w.start}–${w.end} (overnight)`
    : `${w.start}–${w.end}`;
  const monthSuffix = w.months?.length ? ` in ${formatMonthList(w.months)}` : "";
  if (w.recurrence === "daily") {
    return `Every day${monthSuffix}, ${time}`;
  }
  if (w.recurrence === "weekly") {
    return `Every ${formatDayList(w.days)}${monthSuffix}, ${time}`;
  }
  if (w.monthly_by === "weekday") {
    const when = `the ${w.week} ${WEEKDAY_LABEL[w.weekday] || w.weekday}`;
    if (w.recurrence === "yearly") {
      return `${when} of ${formatMonthList(w.months)}, ${time}`;
    }
    return `${when} of every month${monthSuffix}, ${time}`;
  }
  const days = (w.monthdays || []).map((d) => (d === "last" ? "the last day" : `day ${d}`)).join(", ") || "(no days)";
  if (w.recurrence === "yearly") {
    return `On ${days} of ${formatMonthList(w.months)}, ${time}`;
  }
  return `On ${days} of every month${monthSuffix}, ${time}`;
}

function clearPromotionPoll() {
  if (state.promotionPollTimer != null) {
    clearInterval(state.promotionPollTimer);
    state.promotionPollTimer = null;
  }
  if (state.promotionNewTimer != null) {
    clearTimeout(state.promotionNewTimer);
    state.promotionNewTimer = null;
  }
}

function formatRevisionCell(rev, label) {
  const full = String(rev || "").trim();
  if (!full) return "—";
  const lab = String(label || "").trim();
  const text = lab ? `${esc(full)} (${esc(lab)})` : esc(full);
  return `<span class="mono rev-id">${text}</span>`;
}

function derivePromotionView(promotion, buckets) {
  const promoCfg = promotion?.config || {};
  const promoState = promotion?.state || {};
  const historyRows = Array.isArray(promoState.history) ? promoState.history : [];
  const nextEligible = promotion?.next_eligible_at ? String(promotion.next_eligible_at) : "";
  const nextEligibleRevision = String(promotion?.next_eligible_revision || "").trim();
  const nextEligibleRevisionLabel = String(promotion?.next_eligible_revision_label || "").trim();
  const pullBlocked = promotion?.pull_blocked_reason ? String(promotion.pull_blocked_reason) : "";

  const sourceBucketID = String(promoCfg.source_bucket_id || "").trim();
  const sourceBucket = (Array.isArray(buckets) ? buckets : []).find((b) => b && b.id === sourceBucketID);
  const sourceLabel = sourceBucket
    ? `${sourceBucket.project || ""}/${sourceBucket.name || sourceBucket.id}`.replace(/^\//, "") || sourceBucketID
    : (sourceBucketID || "(none)");
  const soakVal = Number.isFinite(Number(promoCfg.soak)) && Number(promoCfg.soak) > 0
    ? Number(promoCfg.soak)
    : (Number.isFinite(Number(promoCfg.wait)) && Number(promoCfg.wait) > 0 ? Number(promoCfg.wait) : 24);
  const soakUnitRaw = String(promoCfg.soak_unit || promoCfg.wait_unit || "hours").toLowerCase();
  const soakUnitPlural = soakUnitRaw === "days" || soakUnitRaw === "minutes" ? soakUnitRaw : "hours";
  const soakUnit = soakVal === 1 && soakUnitPlural.endsWith("s") ? soakUnitPlural.slice(0, -1) : soakUnitPlural;
  const selection = promoCfg.selection === "fifo" ? "fifo" : "latest";
  const selectionLabel = selection === "fifo" ? "fifo · oldest pending" : "latest · newest eligible";
  const stepDelayVal = Number.isFinite(Number(promoCfg.step_delay)) && Number(promoCfg.step_delay) > 0
    ? Number(promoCfg.step_delay)
    : 0;
  const stepDelayUnitRaw = String(promoCfg.step_delay_unit || "hours").toLowerCase();
  const stepDelayUnitPlural = stepDelayUnitRaw === "days" || stepDelayUnitRaw === "minutes" ? stepDelayUnitRaw : "hours";
  const stepDelayUnit = stepDelayVal === 1 && stepDelayUnitPlural.endsWith("s")
    ? stepDelayUnitPlural.slice(0, -1)
    : stepDelayUnitPlural;
  const scheduleCfg = promoCfg.schedule && typeof promoCfg.schedule === "object" ? promoCfg.schedule : null;
  const timezone = scheduleCfg?.timezone ? String(scheduleCfg.timezone) : "";
  const hasSchedule = Boolean(timezone);
  const windows = hasSchedule && Array.isArray(scheduleCfg.windows) ? scheduleCfg.windows.map(normalizeWindow) : [];
  const scheduleEnabled = windows.length > 0;

  const freezeCfg = promoCfg.freeze && typeof promoCfg.freeze === "object" ? promoCfg.freeze : null;
  const freezeEnabled = Boolean(freezeCfg && freezeCfg.enabled);
  const freezeReason = String(freezeCfg?.reason || "").trim();
  const freezeSched = freezeCfg?.schedule && typeof freezeCfg.schedule === "object" ? freezeCfg.schedule : null;
  const freezeTimezone = freezeSched?.timezone ? String(freezeSched.timezone) : "";
  const freezeWindows = freezeSched && Array.isArray(freezeSched.windows)
    ? freezeSched.windows.map(normalizeWindow)
    : [];
  const freezeHasWindows = freezeWindows.length > 0;

  const promoteFrozen = pullBlocked === "promote_freeze";
  const canForcePromote = Boolean(sourceBucketID) && !promoteFrozen;

  let nextEligibleLabel = "—";
  if (promoteFrozen) {
    nextEligibleLabel = freezeReason
      ? `Paused · promote freeze — ${esc(freezeReason)}`
      : "Paused · promote freeze";
  } else if (pullBlocked) {
    nextEligibleLabel = "Paused · waiting for a successful deploy";
  } else if (nextEligible) {
    nextEligibleLabel = `<span class="mono">${esc(formatWhen(nextEligible))}</span> · <span class="mono">${esc(formatWhenLocal(nextEligible))}</span>`;
  } else if (nextEligibleRevision) {
    nextEligibleLabel = "Eligible now";
  } else if (promoCfg.enabled) {
    nextEligibleLabel = "None pending";
  }

  const lastStatus = String(promoState.last_status || "").trim();
  const lastRevision = String(promoState.last_source_revision || "").trim();
  const lastRevisionLabel = String(promoState.last_source_revision_label || "").trim();
  let statusHtml = lastStatus ? statusBadge(lastStatus) : `<span class="muted">No promotes yet</span>`;
  if (pullBlocked) {
    statusHtml += ` <span class="muted">· auto-promote paused (<span class="mono">${esc(pullBlocked)}</span>)</span>`;
  }
  const revisionHtml = formatRevisionCell(lastRevision, lastRevisionLabel);
  const nextRevisionHtml = formatRevisionCell(nextEligibleRevision, nextEligibleRevisionLabel);
  let successHtml = promoState.last_success_at
    ? `<span class="mono">${esc(promoState.last_success_at)}</span>`
    : "—";
  if (promoState.last_error) {
    successHtml += ` <span class="muted">— ${esc(promoState.last_error)}</span>`;
  }

  const sourceHtml = `<span class="mono">${esc(sourceLabel)}</span>${
    sourceBucketID && sourceLabel !== sourceBucketID ? ` <span class="muted mono">(${esc(sourceBucketID)})</span>` : ""
  }`;
  const stepDelayHtml = stepDelayVal > 0
    ? `<span id="promo-step-delay-val">${esc(String(stepDelayVal))}</span> <span id="promo-step-delay-unit">${esc(stepDelayUnit)}</span>${
        selection === "fifo" ? "" : ` <span class="muted">(fifo only)</span>`
      }`
    : "None";
  let scheduleHtml;
  if (!hasSchedule || !scheduleEnabled) {
    scheduleHtml = `<div class="kv-meta-row"><dt>Schedule</dt><dd id="promo-schedule-enabled">None</dd></div>
      <div id="promo-windows" class="hidden"></div>`;
  } else {
    scheduleHtml = `<div class="kv-meta-row"><dt>Schedule</dt><dd id="promo-schedule-enabled">Allow windows</dd></div>
      <div class="kv-meta-row"><dt>Timezone</dt><dd class="mono" id="promo-timezone">${esc(timezone)}</dd></div>
      <div id="promo-windows" class="promo-schedule-box mt-2"></div>`;
  }

  let freezeHtml;
  if (!freezeCfg) {
    freezeHtml = `<div class="kv-meta-row"><dt>Freeze</dt><dd id="promo-freeze-enabled">None</dd></div>
      <div id="promo-freeze-windows" class="hidden"></div>`;
  } else if (!freezeEnabled) {
    freezeHtml = `<div class="kv-meta-row"><dt>Freeze</dt><dd id="promo-freeze-enabled">Disabled</dd></div>
      <div id="promo-freeze-windows" class="hidden"></div>`;
  } else if (freezeHasWindows) {
    freezeHtml = `<div class="kv-meta-row"><dt>Freeze</dt><dd id="promo-freeze-enabled">Windows</dd></div>
      ${freezeReason ? `<div class="kv-meta-row"><dt>Freeze reason</dt><dd id="promo-freeze-reason">${esc(freezeReason)}</dd></div>` : ""}
      <div class="kv-meta-row"><dt>Freeze timezone</dt><dd class="mono" id="promo-freeze-timezone">${esc(freezeTimezone)}</dd></div>
      <div id="promo-freeze-windows" class="promo-schedule-box mt-2"></div>`;
  } else {
    freezeHtml = `<div class="kv-meta-row"><dt>Freeze</dt><dd id="promo-freeze-enabled">Always on</dd></div>
      ${freezeReason ? `<div class="kv-meta-row"><dt>Freeze reason</dt><dd id="promo-freeze-reason">${esc(freezeReason)}</dd></div>` : ""}
      <div id="promo-freeze-windows" class="hidden"></div>`;
  }

  return {
    historyRows,
    statusHtml,
    revisionHtml,
    nextRevisionHtml,
    successHtml,
    lastStatus,
    lastRevision,
    nextEligibleLabel,
    enabledLabel: promoCfg.enabled ? "Yes" : "No",
    sourceHtml,
    soakVal,
    soakUnit,
    selectionLabel,
    stepDelayHtml,
    scheduleHtml,
    freezeHtml,
    scheduleEnabled,
    timezone,
    windows,
    freezeHasWindows,
    freezeTimezone,
    freezeWindows,
    canForcePromote,
  };
}

export async function renderPromotion() {
  clearPromotionPoll();

  const id = state.bucket.id;
  if (!state.bucket?.features?.promotion) {
    $("app").innerHTML = `
      <h1>Promotion</h1>
      ${emptyStateHtml({
        title: "Promotion is not enabled",
        body: `Add <span class="mono">features { promotion(true); }</span> to <span class="mono">kive.conf</span>, then push.`,
        actions: [{ label: "Open Settings", href: `#/buckets/${id}/settings`, primary: true }],
      })}
    `;
    return;
  }
  const buckets = await api("/api/buckets").catch(() => []);
  const promotion = await api(`/api/buckets/${id}/promotion`).catch(() => ({ config: null, state: {} }));
  let view = derivePromotionView(promotion, buckets);
  let scheduleEnabled = view.scheduleEnabled;
  let timezone = view.timezone;
  let windows = view.windows;
  let freezeHasWindows = view.freezeHasWindows;
  let freezeTimezone = view.freezeTimezone;
  let freezeWindows = view.freezeWindows;
  let canForcePromote = view.canForcePromote;
  let prevRevision = view.lastRevision;
  let showNew = false;

  const revisionWithNew = (revisionHtml) =>
    showNew && revisionHtml !== "—"
      ? `<span class="rev-line">${revisionHtml}<span class="badge accent">new</span></span>`
      : revisionHtml;

  $("app").innerHTML = `
    <h1>Promotion</h1>
    <p class="lead">Promote a soaked upstream <span class="mono">workspace/</span> revision into this bucket, then build and deploy.</p>
    <div class="tabs" id="promo-tabs" role="tablist">
      <button type="button" class="tab active" data-promo-tab="setup" role="tab" aria-selected="true">Setup</button>
      <button type="button" class="tab" data-promo-tab="history" role="tab" aria-selected="false">History</button>
      <button type="button" class="tab" data-promo-tab="markers" role="tab" aria-selected="false">Markers</button>
    </div>
    <div class="panel" id="promo-pane-setup" data-promo-pane="setup">
      <div class="panel-head"><h2 class="flush">Last promote</h2></div>
      <dl class="kv-meta" id="promo-last-meta">
        <div class="kv-meta-row"><dt>Status</dt><dd id="promo-last-status">${view.statusHtml}</dd></div>
        <div class="kv-meta-row"><dt>Revision</dt><dd id="promo-last-revision">${revisionWithNew(view.revisionHtml)}</dd></div>
        <div class="kv-meta-row"><dt>Succeeded</dt><dd id="promo-last-success">${view.successHtml}</dd></div>
      </dl>
      <div class="panel-head"><h2 class="flush">Next promote</h2></div>
      <dl class="kv-meta" id="promo-next-meta">
        <div class="kv-meta-row"><dt>Revision</dt><dd id="promo-next-revision">${view.nextRevisionHtml}</dd></div>
        <div class="kv-meta-row"><dt>Eligible</dt><dd id="promo-next-eligible">${view.nextEligibleLabel}</dd></div>
      </dl>
      <div class="panel-head"><h2 class="flush">Configuration</h2></div>
      <p class="muted section-note">Read-only · managed by <span class="mono">kive push</span>. Edit <span class="mono">promotion.conf</span> in the local Git bucket and push; the server reloads without restart.</p>
      <dl class="kv-meta" id="promo-config-readonly">
        <div class="kv-meta-row"><dt>Enabled</dt><dd id="promo-enabled">${view.enabledLabel}</dd></div>
        <div class="kv-meta-row"><dt>Source</dt><dd id="promo-source">${view.sourceHtml}</dd></div>
        <div class="kv-meta-row"><dt>Soak</dt><dd><span id="promo-soak">${esc(String(view.soakVal))}</span> <span id="promo-soak-unit">${esc(view.soakUnit)}</span></dd></div>
        <div class="kv-meta-row"><dt>Selection</dt><dd id="promo-selection">${esc(view.selectionLabel)}</dd></div>
        <div class="kv-meta-row"><dt>Step delay</dt><dd id="promo-step-delay">${view.stepDelayHtml}</dd></div>
        <div id="promo-schedule-block">${view.scheduleHtml}</div>
        <div id="promo-freeze-block">${view.freezeHtml}</div>
      </dl>
      <p class="muted section-note">Gates layer as soak → allow schedule → freeze. Force skips soak and allow windows, not an active freeze.</p>
      <div class="row mt-3">
        <button type="button" class="btn" id="btn-promo-force" data-ship-action ${canForcePromote ? "" : "disabled data-ship-gate"}>Force promote</button>
      </div>
    </div>
    <div class="panel hidden" id="promo-pane-history" data-promo-pane="history">
      <div class="panel-head">
        <h2 class="flush">History</h2>
        <button type="button" class="btn btn-ghost btn-sm" id="btn-promo-history-reload">Refresh</button>
      </div>
      <p class="muted section-note">Promote attempts (newest first). Click a row for Activity.</p>
      <div class="table-scroll">
      <table class="data">
        <thead>
          <tr>
            <th>When</th>
            <th>Status</th>
            <th>Source revision</th>
            <th>Force</th>
            <th>Error</th>
          </tr>
        </thead>
        <tbody id="promo-history-body"></tbody>
      </table>
      </div>
      ${pagerHtml("promo-history")}
    </div>
    <div class="panel hidden" id="promo-pane-markers" data-promo-pane="markers">
      <div class="panel-head">
        <h2 class="flush">Markers</h2>
        <button type="button" class="btn btn-ghost btn-sm" id="btn-promo-markers-reload">Refresh</button>
      </div>
      <p class="muted section-note">Written by downstream buckets on promote. GC keeps pinned source revisions. Expand a row for entries.</p>
      <div id="promo-markers-status" class="muted my-3">Loading…</div>
      <div class="table-scroll">
      <table class="data">
        <thead>
          <tr>
            <th>Consumer</th>
            <th>Selection</th>
            <th>Entries</th>
            <th>Latest revision</th>
            <th></th>
          </tr>
        </thead>
        <tbody id="promo-markers-body"></tbody>
      </table>
      </div>
    </div>
  `;

  const paintWindows = () => {
    const root = $("promo-windows");
    if (root) {
      if (!scheduleEnabled) {
        root.innerHTML = "";
      } else {
        const tzLabel = (timezone || "local").trim() || "local";
        root.innerHTML = windows
          .map((w, idx) => `<div class="promo-window" data-window-idx="${idx}">
          <div class="promo-window-head">
            <div>
              <h3 class="promo-window-title">Window ${idx + 1}</h3>
              <p class="promo-window-summary">${esc(summarizeWindow(w))} · ${esc(tzLabel)}</p>
            </div>
          </div>
        </div>`)
          .join("");
      }
    }
    const freezeRoot = $("promo-freeze-windows");
    if (freezeRoot) {
      if (!freezeHasWindows) {
        freezeRoot.innerHTML = "";
      } else {
        const tzLabel = (freezeTimezone || "local").trim() || "local";
        freezeRoot.innerHTML = freezeWindows
          .map((w, idx) => `<div class="promo-window" data-window-idx="${idx}">
          <div class="promo-window-head">
            <div>
              <h3 class="promo-window-title">Freeze window ${idx + 1}</h3>
              <p class="promo-window-summary">${esc(summarizeWindow(w))} · ${esc(tzLabel)}</p>
            </div>
          </div>
        </div>`)
          .join("");
      }
    }
  };

  const scheduleNewClear = () => {
    if (state.promotionNewTimer != null) {
      clearTimeout(state.promotionNewTimer);
      state.promotionNewTimer = null;
    }
    state.promotionNewTimer = setTimeout(() => {
      state.promotionNewTimer = null;
      showNew = false;
      const revEl = $("promo-last-revision");
      if (revEl && view) revEl.innerHTML = view.revisionHtml;
    }, 15000);
  };

  const paintSetup = (next) => {
    view = derivePromotionView(next, buckets);
    scheduleEnabled = view.scheduleEnabled;
    timezone = view.timezone;
    windows = view.windows;
    freezeHasWindows = view.freezeHasWindows;
    freezeTimezone = view.freezeTimezone;
    freezeWindows = view.freezeWindows;
    canForcePromote = view.canForcePromote;

    const status = String(view.lastStatus || "").toLowerCase();
    if (
      view.lastRevision &&
      view.lastRevision !== prevRevision &&
      (status === "succeeded" || status === "running")
    ) {
      showNew = true;
      scheduleNewClear();
    }
    prevRevision = view.lastRevision;

    const statusEl = $("promo-last-status");
    if (statusEl) statusEl.innerHTML = view.statusHtml;
    const revEl = $("promo-last-revision");
    if (revEl) revEl.innerHTML = revisionWithNew(view.revisionHtml);
    const successEl = $("promo-last-success");
    if (successEl) successEl.innerHTML = view.successHtml;
    const nextRevEl = $("promo-next-revision");
    if (nextRevEl) nextRevEl.innerHTML = view.nextRevisionHtml;
    const nextEl = $("promo-next-eligible");
    if (nextEl) nextEl.innerHTML = view.nextEligibleLabel;
    const enabledEl = $("promo-enabled");
    if (enabledEl) enabledEl.textContent = view.enabledLabel;
    const sourceEl = $("promo-source");
    if (sourceEl) sourceEl.innerHTML = view.sourceHtml;
    const soakEl = $("promo-soak");
    if (soakEl) soakEl.textContent = String(view.soakVal);
    const soakUnitEl = $("promo-soak-unit");
    if (soakUnitEl) soakUnitEl.textContent = view.soakUnit;
    const selectionEl = $("promo-selection");
    if (selectionEl) selectionEl.textContent = view.selectionLabel;
    const stepEl = $("promo-step-delay");
    if (stepEl) stepEl.innerHTML = view.stepDelayHtml;
    const scheduleBlock = $("promo-schedule-block");
    if (scheduleBlock) scheduleBlock.innerHTML = view.scheduleHtml;
    const freezeBlock = $("promo-freeze-block");
    if (freezeBlock) freezeBlock.innerHTML = view.freezeHtml;
    paintWindows();

    const forceBtn = $("btn-promo-force");
    if (forceBtn) {
      forceBtn.toggleAttribute("data-ship-gate", !canForcePromote);
      syncShipBusy();
    }
  };

  paintWindows();

  const historyPager = createPager("promo-history");
  let historyCache = view.historyRows.slice();
  let reloadInFlight = false;

  const { show: showPromoTab } = bindTabs({
    root: $("app"),
    tabAttr: "promo-tab",
    paneAttr: "promo-pane",
    onChange: (tab) => {
      if (tab === "history") paintHistory();
      if (tab === "markers") reloadMarkers().catch((e) => toast(e.message, "err"));
    },
  });

  const paintHistory = () => {
    const tbody = $("promo-history-body");
    if (!tbody) return;
    const sliced = historyPager.slice(historyCache);
    if (!sliced.total) {
      tbody.innerHTML = `<tr><td colspan="5" class="muted">No promotes yet.</td></tr>`;
      historyPager.paintControls("promotions", sliced);
      return;
    }
    tbody.innerHTML = sliced.items
      .map((r) => {
        const when = whenHtml(r.ended_at || r.started_at);
        const rev = String(r.source_revision || "");
        const revLabel = String(r.source_revision_label || "").trim();
        const revCell = formatRevisionCell(rev, revLabel);
        const runId = String(r.run_id || "");
        const err = String(r.error || "").trim();
        const errCell = err
          ? `<td class="muted" title="${esc(err)}">${esc(err.length > 80 ? `${err.slice(0, 80)}…` : err)}</td>`
          : `<td class="muted">—</td>`;
        return `<tr class="clickable" data-promo-run="${esc(runId)}" tabindex="0" role="button">
          <td class="mono">${when}</td>
          <td>${statusBadge(r.status)}</td>
          <td>${revCell}</td>
          <td>${r.force ? '<span class="badge">yes</span>' : '<span class="muted">no</span>'}</td>
          ${errCell}
        </tr>`;
      })
      .join("");
    tbody.querySelectorAll("[data-promo-run]").forEach((row) => {
      const runId = row.getAttribute("data-promo-run");
      if (!runId) return;
      const open = () => loadRunHistory(id, runId, { pin: true });
      row.onclick = open;
      row.onkeydown = (ev) => {
        if (ev.key === "Enter" || ev.key === " ") {
          ev.preventDefault();
          open();
        }
      };
    });
    historyPager.paintControls("promotions", sliced);
  };

  const bucketLabel = (bucketId) => {
    const b = (Array.isArray(buckets) ? buckets : []).find((x) => x && x.id === bucketId);
    if (!b) return bucketId;
    const label = `${b.project || ""}/${b.name || b.id}`.replace(/^\//, "");
    return label || bucketId;
  };

  let markersCache = [];

  const paintMarkers = () => {
    const status = $("promo-markers-status");
    const tbody = $("promo-markers-body");
    if (!status || !tbody) return;
    if (!markersCache.length) {
      status.textContent = "No markers yet. Downstream buckets write one here on each promote.";
      tbody.innerHTML = `<tr><td colspan="5" class="muted">No markers</td></tr>`;
      return;
    }
    status.textContent = `${markersCache.length} marker${markersCache.length === 1 ? "" : "s"} from downstream buckets`;
    tbody.innerHTML = markersCache
      .map((file) => {
        const consumerId = String(file.consumer_bucket_id || "");
        const entries = Array.isArray(file.entries) ? file.entries : [];
        const latest = entries[0];
        const rev = String(latest?.source_revision || "");
        const entryRows = entries
          .map((r) => {
            const entryRev = String(r.source_revision || "");
            const runId = String(r.promote_run_id || "");
            const runShort = runId ? `${runId.slice(0, 8)}…` : "—";
            return `<tr>
              <td class="mono">${whenHtml(r.promoted_at)}</td>
              <td class="mono">${entryRev ? esc(entryRev) : "—"}</td>
              <td class="mono" title="${esc(runId)}">${esc(runShort)}</td>
            </tr>`;
          })
          .join("");
        const details = entries.length
          ? `<details class="marker-details">
              <summary class="muted">${entries.length} entr${entries.length === 1 ? "y" : "ies"}</summary>
              <table class="data nested-table">
                <thead><tr><th>Promoted at</th><th>Source revision</th><th>Promote run</th></tr></thead>
                <tbody>${entryRows}</tbody>
              </table>
            </details>`
          : `<span class="muted">empty</span>`;
        return `<tr>
          <td><span class="mono" title="${esc(consumerId)}">${esc(bucketLabel(consumerId))}</span></td>
          <td>${esc(file.selection || "latest")}</td>
          <td>${details}</td>
          <td class="mono">${rev ? esc(rev) : "—"}</td>
          <td class="col-actions"><button type="button" class="btn btn-danger btn-sm" data-marker-remove="${esc(consumerId)}">Remove</button></td>
        </tr>`;
      })
      .join("");
    tbody.querySelectorAll("[data-marker-remove]").forEach((btn) => {
      const consumerId = btn.getAttribute("data-marker-remove");
      if (!consumerId) return;
      btn.onclick = async () => {
        const label = bucketLabel(consumerId);
        if (!confirm(`Remove marker for ${label}? GC may reclaim revisions pinned only by this marker.`)) return;
        try {
          await api(`/api/buckets/${id}/source/revisions/markers/${consumerId}`, { method: "DELETE" });
          toast("Marker removed");
          markersCache = markersCache.filter((f) => String(f.consumer_bucket_id || "") !== consumerId);
          paintMarkers();
        } catch (e) {
          setStatus("Remove marker", e.message, "err");
          toast(e.message, "err");
        }
      };
    });
  };

  const reloadMarkers = async () => {
    const resp = await api(`/api/buckets/${id}/source/revisions/markers`);
    markersCache = Array.isArray(resp?.markers) ? resp.markers : [];
    markersCache.sort((a, b) => String(a.consumer_bucket_id || "").localeCompare(String(b.consumer_bucket_id || "")));
    paintMarkers();
  };

  const reloadPromotion = async ({ switchToHistory = false } = {}) => {
    if (reloadInFlight) return;
    reloadInFlight = true;
    try {
      const next = await api(`/api/buckets/${id}/promotion`).catch(() => null);
      if (!next) return;
      historyCache = Array.isArray(next?.state?.history) ? next.state.history : [];
      historyPager.reset();
      paintSetup(next);
      paintHistory();
      await reloadMarkers().catch(() => {});
      if (switchToHistory) showPromoTab("history");
    } finally {
      reloadInFlight = false;
    }
  };

  state.promotionReload = () => reloadPromotion();
  state.promotionPollTimer = setInterval(() => {
    if (typeof state.promotionReload !== "function") return;
    state.promotionReload().catch(() => {});
  }, 30000);

  historyPager.bind(paintHistory);
  paintHistory();

  $("btn-promo-history-reload").onclick = () => reloadPromotion().catch((e) => toast(e.message, "err"));
  $("btn-promo-markers-reload").onclick = () => reloadMarkers().catch((e) => toast(e.message, "err"));

  $("btn-promo-force").onclick = async () => {
    if (!canForcePromote) return;
    if (!confirm("Force promote now? Skips soak, allow-schedule windows, and step delay — not an active freeze.")) return;
    try {
      await runAction({
        bucketId: id,
        label: "Force promote",
        startedMessage: "Force promote started",
        awaitPoll: true,
        request: () =>
          api(`/api/buckets/${id}/promote`, {
            method: "POST",
            body: JSON.stringify({ force: true }),
          }),
        onSuccess: () => reloadPromotion({ switchToHistory: true }),
      });
    } catch {
      /* reported by runAction */
    }
  };
}
