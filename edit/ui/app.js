// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { initBrandVersion } from "/shared/brand-version.js";
import { $, announce, emptyStateHtml, esc, setStatus } from "./kit.js";
import { clearLeaveGuard, confirmLeave, isLeaveGuardDirty } from "./leave-guard.js";
import {
  collapseLogsPanel,
  initLogs,
} from "./logs.js";
import { renderBucket } from "./pages/bucket.js";
import { renderDisabled } from "./pages/disabled.js";
import { renderHome } from "./pages/home.js";
import { renderJobDetail, renderJobs } from "./pages/jobs.js";
import { renderKive } from "./pages/kive.js";
import { renderReview } from "./pages/review.js";
import { renderWorkers } from "./pages/workers.js";
import {
  consumeAllowedHashchange,
  initTheme,
  initSidebarCollapse,
  markHashConfirmed,
  navigate,
  pageTitle,
  parseHash,
  renderCrumbs,
  renderNav,
  revertHash,
} from "./shell.js";

let lastFocusedRoute = "";
const mobileNav = window.matchMedia("(max-width: 900px)");

function finishRoute(routeKey, route) {
  const app = $("app");
  const heading = app.querySelector("h1");
  const label = heading?.textContent?.trim() || pageTitle(route);
  document.title = label === "Kive" ? label : `${label} · Kive`;
  if (routeKey === lastFocusedRoute) return;
  lastFocusedRoute = routeKey;
  app.scrollTop = 0;
  const target = heading || app;
  target.setAttribute("tabindex", "-1");
  target.focus({ preventScroll: true });
  announce(`${label} page`);
}

async function render() {
  clearLeaveGuard();
  const routeKey = location.hash || "#/";
  const route = parseHash();
  try {
    renderNav(route);
    renderCrumbs(route);
    const app = $("app");
    app.classList.add("no-animation");
    void app.offsetWidth;
    app.classList.remove("no-animation");
    if (route.name === "home") await renderHome();
    else if (route.name === "workers") await renderWorkers();
    else if (route.name === "jobs") await renderJobs();
    else if (route.name === "job") await renderJobDetail(route.job);
    else if (route.name === "disabled") await renderDisabled();
    else if (route.name === "bucket") await renderBucket();
    else if (route.name === "kive") await renderKive();
    else if (route.name === "review") await renderReview();
    else await renderHome();
    markHashConfirmed(routeKey);
    finishRoute(routeKey, route);
  } catch (e) {
    setStatus("Error", e.message, "err");
    $("app").innerHTML = `
      <h1>Error</h1>
      ${emptyStateHtml({
        title: "Something went wrong",
        body: esc(e.message),
        actions: [
          { label: "Retry", id: "retry" },
          { label: "Home", href: "#/" },
        ],
      })}`;
    $("app").querySelector("[data-empty-action='retry']")?.addEventListener("click", () => {
      render().catch(() => {});
    });
    markHashConfirmed(routeKey);
    finishRoute(routeKey, route);
  }
}

document.body.addEventListener("click", (e) => {
  const a = e.target.closest("[data-link]");
  if (!a) return;
  e.preventDefault();
  navigate(a.getAttribute("href")).then(() => setSidebarOpen(false));
});

window.addEventListener("hashchange", () => {
  onHashChange().catch(() => {});
});

async function onHashChange() {
  const kind = consumeAllowedHashchange();
  if (kind === "revert") return;
  if (kind === "allowed") {
    await render();
    return;
  }
  const intended = location.hash || "#/";
  if (isLeaveGuardDirty()) {
    revertHash();
    if (!(await confirmLeave())) return;
    await navigate(intended);
    return;
  }
  await render();
}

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
  if ($("leave-guard-dialog") && !$("leave-guard-dialog").hidden) return;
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

initLogs();
initBrandVersion();
Promise.all([initTheme(), initSidebarCollapse()]).then(() => {
  if (!location.hash) location.hash = "#/";
  else {
    markHashConfirmed(location.hash || "#/");
    render().catch(() => {});
  }
});
