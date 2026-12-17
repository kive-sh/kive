// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { api } from "./api.js";
import { bridge } from "./bridge.js";
import {
  cancelCurrentRun,
  clearLiveLogs,
  collapseLogsPanel,
  copyLiveLogs,
  initLogsFollow,
  initLogsResize,
  resumeActiveRun,
  setLogsFollow,
  startActiveRunWatcher,
  stopActiveRunWatcher,
  syncActivityScope,
  toggleLogsPanel,
} from "./logs.js";
import { renderCalendar } from "./pages/calendar.js";
import { renderCatalogCerts, renderCatalogKV, renderCatalogPorts } from "./pages/catalog.js";
import { renderDeployments } from "./pages/deployments.js";
import { renderConnect } from "./pages/connect.js";
import { renderGC } from "./pages/gc.js";
import { renderHealth } from "./pages/health.js";
import { renderHome } from "./pages/home.js";
import { renderJobs } from "./pages/jobs.js";
import { renderOverview } from "./pages/overview.js";
import { renderAllocations } from "./pages/placements.js";
import { renderHooks } from "./pages/hooks.js";
import { renderRunCommand } from "./pages/run-command.js";
import { renderCatalogSettings, renderSettings } from "./pages/settings.js";
import { renderPromotion } from "./pages/promotion.js";
import { renderAlerts, renderAlertsAnalytics, renderAlertsHistory, renderAlertsRunbooks } from "./pages/alerts.js";
import { renderObserveLogs } from "./pages/observe-logs.js";
import { renderObserveMonitoring } from "./pages/observe-prometheus.js";
import { renderObserveDashboard } from "./pages/observe-dashboard.js";
import { renderWorkers } from "./pages/workers.js";
import { navigate, parseHash } from "./router.js";
import { ensureBucket, renderCrumbs, renderNav } from "./shell.js";
import { syncShipBusy } from "./ship-busy.js";
import { state } from "./state.js";
import { initTheme } from "./theme.js";
import { initBrandVersion } from "./brand-version.js";
import { initSidebarCollapse } from "./sidebar.js";
import {
  $,
  announce,
  bindMenus,
  bindStatusRecovery,
  bindWhenToggle,
  clearStatus,
  emptyStateHtml,
  esc,
  setStatus,
  setStatusRecovery,
} from "./ui-kit.js";

let lastFocusedRoute = "";
const mobileNav = window.matchMedia("(max-width: 900px)");

function finishRoute(routeKey) {
  const app = $("app");
  const heading = app.querySelector("h1");
  const label = heading?.textContent?.trim() || "Kive";
  app.querySelectorAll(".table-scroll").forEach((region) => {
    region.setAttribute("tabindex", "0");
    region.setAttribute("role", "region");
    region.setAttribute("aria-label", `${label} table`);
  });
  document.title = label === "Kive" ? label : `${label} · Kive`;
  syncShipBusy();
  if (routeKey === lastFocusedRoute) return;
  lastFocusedRoute = routeKey;
  app.scrollTop = 0;
  const target = heading || app;
  target.setAttribute("tabindex", "-1");
  target.focus({ preventScroll: true });
  announce(`${label} page`);
}

async function render() {
  const routeKey = location.hash || "#/";
  state.route = parseHash();
  try {
    if (state.route.name === "bucket") {
      await ensureBucket(state.route.id);
    } else {
      state.bucket = null;
      stopActiveRunWatcher();
    }
    syncActivityScope(state.route);
    if (!state.buckets.length) {
      state.buckets = await api("/api/buckets").catch(() => []);
    }
    renderNav();
    renderCrumbs();
    if (state.route.tab !== "deployments") {
      state.deploymentsReload = null;
    }
    if (state.route.tab !== "health") {
      state.healthReload = null;
    }
    if (state.route.tab !== "promotion") {
      state.promotionReload = null;
      if (state.promotionPollTimer != null) {
        clearInterval(state.promotionPollTimer);
        state.promotionPollTimer = null;
      }
      if (state.promotionNewTimer != null) {
        clearTimeout(state.promotionNewTimer);
        state.promotionNewTimer = null;
      }
    }
    {
      const onObserveLogs =
        state.route.tab === "observe" && (!state.route.panel || state.route.panel === "logs");
      if (!onObserveLogs) {
        if (state.observePollTimer != null) {
          clearInterval(state.observePollTimer);
          state.observePollTimer = null;
        }
        state.observeLogsAbort?.abort();
        state.observeLogsAbort = null;
      }
      const onDashboardPlugin =
        state.route.tab === "observe" &&
        state.route.panel === "dashboards" &&
        state.route.job &&
        state.route.slug;
      if (!onDashboardPlugin && typeof state.observeDashboardStop === "function") {
        state.observeDashboardStop();
        state.observeDashboardStop = null;
      }
    }
    {
      const onAlertsLive =
        state.route.tab === "alerts" && (!state.route.panel || state.route.panel === "alerts");
      if (!onAlertsLive && state.alertsPollTimer != null) {
        clearInterval(state.alertsPollTimer);
        state.alertsPollTimer = null;
      }
      if (state.route.tab !== "alerts") {
        state.alertsAbort?.abort();
        state.alertsAbort = null;
      }
    }
    if (state.route.tab !== "overview") {
      state.refreshBucketRuns = null;
    }
    const app = $("app");
    app.classList.add("no-animation");
    void app.offsetWidth;
    app.classList.remove("no-animation");
    if (state.route.name === "home") await renderHome();
    else if (state.route.tab === "overview") await renderOverview();
    else if (state.route.tab === "calendar") await renderCalendar();
    else if (state.route.tab === "workers") await renderWorkers();
    else if (state.route.tab === "settings") await renderSettings();
    else if (state.route.tab === "promotion") await renderPromotion();
    else if (state.route.tab === "allocations") await renderAllocations();
    else if (state.route.tab === "deployments") await renderDeployments();
    else if (state.route.tab === "connect") await renderConnect();
    else if (state.route.tab === "gc") await renderGC();
    else if (state.route.tab === "run_command") await renderRunCommand();
    else if (state.route.tab === "hooks") await renderHooks();
    else if (state.route.tab === "catalog") {
      if (state.route.panel === "ports") await renderCatalogPorts();
      else if (state.route.panel === "kv") await renderCatalogKV();
      else if (state.route.panel === "certs") await renderCatalogCerts();
      else if (state.route.panel === "settings") await renderCatalogSettings();
      else await renderCatalogPorts();
    }
    else if (state.route.tab === "jobs") await renderJobs();
    else if (state.route.tab === "health" || state.route.tab === "observe" || state.route.tab === "alerts") {
      if (state.bucket?.features?.observe !== true) {
        const title =
          state.route.tab === "alerts" ? "Alerts" : state.route.tab === "health" ? "Health" : "Observe";
        $("app").innerHTML = `
          <h1>${esc(title)}</h1>
          ${emptyStateHtml({
            title: "Observe is not enabled",
            body: `Add <span class="mono">features { observe(true); }</span> to <span class="mono">kive.conf</span>, then push.`,
            actions: [{ label: "Open Settings", href: `#/buckets/${state.bucket.id}/settings`, primary: true }],
          })}
        `;
      } else if (state.route.tab === "health") await renderHealth();
      else if (state.route.tab === "observe") {
        if (state.route.panel === "dashboards") {
          if (state.route.job && state.route.slug) await renderObserveDashboard();
          else await renderObserveMonitoring();
        } else await renderObserveLogs();
      } else if (state.route.panel === "runbooks") await renderAlertsRunbooks();
      else if (state.route.panel === "history") await renderAlertsHistory();
      else if (state.route.panel === "analytics") await renderAlertsAnalytics();
      else await renderAlerts();
    }
    else await renderOverview();
    finishRoute(routeKey);
    // Start the watcher after the page mounts so Overview's #bucket-logs exists
    // before any resume/poll attaches (refresh during deploy used to leave it blank).
    if (state.route.name === "bucket") {
      startActiveRunWatcher(state.bucket.id);
      if (state.route.tab !== "overview") {
        resumeActiveRun(state.bucket.id);
      }
    }
  } catch (e) {
    if (state.route?.name !== "bucket" || !state.bucket) {
      stopActiveRunWatcher();
    }
    syncActivityScope(state.route?.name === "bucket" && state.bucket ? state.route : { name: "home" });
    setStatus("Error", e.message, "err");
    setStatusRecovery([
      {
        label: "Retry",
        run: () => {
          bridge.render().catch(() => {});
        },
      },
      {
        label: "Back to buckets",
        run: () => navigate("#/"),
      },
    ]);
    $("app").innerHTML = `
      <h1>Error</h1>
      ${emptyStateHtml({
        title: "Something went wrong",
        body: esc(e.message),
        actions: [
          { label: "Retry", id: "retry" },
          { label: "Back to buckets", href: "#/" },
        ],
      })}`;
    $("app").querySelector("[data-empty-action='retry']")?.addEventListener("click", () => {
      bridge.render().catch(() => {});
    });
    finishRoute(routeKey);
  }
}

bridge.render = render;

document.body.addEventListener("click", (e) => {
  const a = e.target.closest("[data-link]");
  if (!a) return;
  e.preventDefault();
  navigate(a.getAttribute("href"));
  setSidebarOpen(false);
});

window.addEventListener("hashchange", render);

function setSidebarOpen(open, { restoreFocus = false } = {}) {
  const shell = $("shell");
  const button = $("btn-sidebar");
  const mobileOpen = mobileNav.matches && open;
  shell.classList.toggle("sidebar-open", open);
  if (mobileNav.matches) {
    button.setAttribute("aria-expanded", open ? "true" : "false");
    button.setAttribute("aria-label", open ? "Close navigation menu" : "Open navigation menu");
    $("sidebar").inert = !mobileOpen;
  }
  if (restoreFocus) button.focus();
}

$("btn-sidebar").onclick = () => {
  if (!mobileNav.matches) return;
  setSidebarOpen(!$("shell").classList.contains("sidebar-open"));
};
document.addEventListener("keydown", (ev) => {
  if (ev.key !== "Escape") return;
  if ($("shell").classList.contains("sidebar-open")) {
    ev.preventDefault();
    setSidebarOpen(false, { restoreFocus: true });
    return;
  }
  const panel = $("logs-panel");
  if (panel && !panel.classList.contains("collapsed")) {
    ev.preventDefault();
    collapseLogsPanel();
  }
});
$("app").addEventListener("click", () => {
  if ($("shell").classList.contains("sidebar-open")) setSidebarOpen(false);
});
mobileNav.addEventListener("change", () => setSidebarOpen(false));
setSidebarOpen(false);
{
  const chk = $("chk-logs-auto-open");
  if (chk) {
    chk.checked = state.logsAutoOpen;
    chk.onchange = () => {
      state.logsAutoOpen = chk.checked;
      localStorage.setItem("kive.logsAutoOpen", chk.checked ? "1" : "0");
    };
  }
}
$("btn-logs-toggle").onclick = toggleLogsPanel;
$("btn-status-open").onclick = toggleLogsPanel;
$("btn-logs-collapse").onclick = collapseLogsPanel;
$("btn-logs-copy").onclick = () => copyLiveLogs();
$("btn-logs-clear").onclick = clearLiveLogs;
$("btn-logs-cancel").onclick = () => cancelCurrentRun();
$("btn-logs-follow").onclick = () => setLogsFollow(!state.logsFollow);
$("btn-status-dismiss").onclick = () => clearStatus();

initTheme();
initSidebarCollapse();
initBrandVersion();
bindWhenToggle(document.body);
bindMenus(document.body);
bindStatusRecovery();
initLogsResize();
initLogsFollow();
if (!location.hash) location.hash = "#/";
else render();
