// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { $, esc, link } from "./kit.js";
import { confirmLeave } from "./leave-guard.js";

const NAV = [
  { href: "#/", name: "home", label: "Home" },
  { href: "#/workers", name: "workers", label: "Workers" },
  { href: "#/jobs", name: "jobs", label: "Jobs" },
  { href: "#/disabled", name: "disabled", label: "Disable" },
  { href: "#/bucket", name: "bucket", label: "Bucket" },
  { href: "#/kive", name: "kive", label: "Connection" },
  { href: "#/review", name: "review", label: "Review" },
];

const TITLES = {
  home: "Home",
  workers: "Workers",
  jobs: "Jobs",
  job: "Job",
  disabled: "Disable",
  bucket: "Bucket",
  kive: "Connection",
  review: "Review",
};

/** Hash navigation that has passed the leave guard (or initial load). */
let confirmedHash = "";
/** When true, the next hashchange is from navigate() after confirm — skip re-prompt. */
let allowNextHashchange = false;
/** When true, hashchange is a revert after blocking back/forward — ignore. */
let revertingHash = false;

export function getConfirmedHash() {
  return confirmedHash || location.hash || "#/";
}

export function markHashConfirmed(hash) {
  confirmedHash = hash || location.hash || "#/";
  allowNextHashchange = false;
}

export function consumeAllowedHashchange() {
  if (revertingHash) {
    revertingHash = false;
    return "revert";
  }
  if (allowNextHashchange) {
    allowNextHashchange = false;
    confirmedHash = location.hash || "#/";
    return "allowed";
  }
  return "external";
}

export function revertHash() {
  const back = confirmedHash || "#/";
  if ((location.hash || "#/") === back) return;
  revertingHash = true;
  location.hash = back;
}

export function parseHash() {
  const raw = (location.hash || "#/").replace(/^#/, "") || "/";
  const pathOnly = raw.split("?")[0] || "/";
  const parts = pathOnly.split("/").filter(Boolean);
  if (parts.length === 0) return { name: "home" };
  if (parts[0] === "workers") return { name: "workers" };
  if (parts[0] === "jobs") {
    if (parts[1]) return { name: "job", job: decodeURIComponent(parts[1]) };
    return { name: "jobs" };
  }
  if (parts[0] === "bucket") return { name: "bucket" };
  if (parts[0] === "disabled") return { name: "disabled" };
  if (parts[0] === "kive") return { name: "kive" };
  if (parts[0] === "review") return { name: "review" };
  return { name: "home" };
}

export async function navigate(path) {
  if (!path.startsWith("#")) path = "#" + path;
  if (!(await confirmLeave())) return false;
  allowNextHashchange = true;
  confirmedHash = path;
  if (location.hash === path) window.dispatchEvent(new Event("hashchange"));
  else location.hash = path;
  return true;
}

export function renderNav(route) {
  const nav = $("side-nav");
  const r = route || parseHash();
  const activeName = r.name === "job" ? "jobs" : r.name;
  nav.innerHTML = `
    <div class="nav-label">Bucket</div>
    ${NAV.map((item) => link(item.href, item.label, activeName === item.name ? "active" : "")).join("")}
  `;
}

export function renderCrumbs(route) {
  const el = $("crumbs");
  const r = route || parseHash();
  if (r.name === "job") {
    el.innerHTML = `
      ${link("#/jobs", "Jobs")}
      <span class="sep">/</span>
      <strong>${esc(r.job || "")}</strong>`;
    return;
  }
  // Leaf pages use page-head h1; crumbs only for nested routes (job detail).
  el.innerHTML = "";
}

export function pageTitle(route) {
  const r = route || parseHash();
  if (r.name === "job") return r.job || "Job";
  return TITLES[r.name] || "Kive";
}

export async function initTheme() {
  try {
    const mod = await import("/shared/theme.js");
    if (typeof mod.initTheme === "function") mod.initTheme();
  } catch {
    const btn = $("theme-toggle");
    if (!btn) return;
    btn.onclick = () => {
      const root = document.documentElement;
      const next = root.getAttribute("data-theme") === "light" ? "dark" : "light";
      root.setAttribute("data-theme", next);
      try {
        localStorage.setItem("kive.uiTheme", next);
      } catch {
        /* ignore */
      }
      const label = btn.querySelector(".theme-toggle-label");
      if (label) label.textContent = next === "dark" ? "Light" : "Dark";
    };
  }
}

export async function initSidebarCollapse() {
  try {
    const mod = await import("/shared/sidebar.js");
    if (typeof mod.initSidebarCollapse === "function") mod.initSidebarCollapse();
  } catch {
    /* ignore */
  }
}
