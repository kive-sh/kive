// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

export const STORAGE_KEY = "kive.sidebarCollapsed";

const mobileNav = window.matchMedia("(max-width: 900px)");

function $(id) {
  return document.getElementById(id);
}

export function readCollapsed() {
  try {
    return window.localStorage.getItem(STORAGE_KEY) === "1";
  } catch {
    return false;
  }
}

export function writeCollapsed(collapsed) {
  try {
    window.localStorage.setItem(STORAGE_KEY, collapsed ? "1" : "0");
  } catch {
    /* ignore */
  }
}

function syncButtons(collapsed, isMobile) {
  const expand = $("btn-sidebar-expand");
  const collapse = $("btn-sidebar-collapse");
  if (collapse) {
    collapse.hidden = isMobile || collapsed;
    collapse.setAttribute("aria-expanded", collapsed ? "false" : "true");
    collapse.setAttribute("aria-label", "Collapse navigation");
  }
  if (expand) {
    expand.hidden = isMobile || !collapsed;
    expand.setAttribute("aria-expanded", collapsed ? "false" : "true");
    expand.setAttribute("aria-label", "Expand navigation");
  }
}

function applyLayout({ restoreFocus = false } = {}) {
  const shell = $("shell");
  const sidebar = $("sidebar");
  if (!shell || !sidebar) return;
  const isMobile = mobileNav.matches;
  const collapsed = !isMobile && readCollapsed();
  const wasCollapsed = shell.classList.contains("sidebar-collapsed");
  shell.classList.toggle("sidebar-collapsed", collapsed);
  if (isMobile) {
    sidebar.hidden = false;
  } else {
    sidebar.hidden = collapsed;
    sidebar.inert = collapsed;
  }
  syncButtons(collapsed, isMobile);
  if (!restoreFocus) return;
  if (collapsed) $("btn-sidebar-expand")?.focus();
  else if (wasCollapsed) $("btn-sidebar-collapse")?.focus();
}

export function setSidebarCollapsed(collapsed, { restoreFocus = false } = {}) {
  if (mobileNav.matches) return;
  writeCollapsed(Boolean(collapsed));
  applyLayout({ restoreFocus });
}

export function initSidebarCollapse() {
  applyLayout({ restoreFocus: false });
  const collapse = $("btn-sidebar-collapse");
  if (collapse && !collapse.dataset.sidebarBound) {
    collapse.dataset.sidebarBound = "1";
    collapse.addEventListener("click", () => {
      if (mobileNav.matches) return;
      setSidebarCollapsed(true, { restoreFocus: true });
    });
  }
  const expand = $("btn-sidebar-expand");
  if (expand && !expand.dataset.sidebarExpandBound) {
    expand.dataset.sidebarExpandBound = "1";
    expand.addEventListener("click", () => {
      if (mobileNav.matches) return;
      setSidebarCollapsed(false, { restoreFocus: true });
    });
  }
  mobileNav.addEventListener("change", () => applyLayout({ restoreFocus: false }));
  window.addEventListener("storage", (event) => {
    if (event.key === STORAGE_KEY) applyLayout({ restoreFocus: false });
  });
}
