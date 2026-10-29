// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

export const STORAGE_KEY = "kive.uiTheme";
const DEFAULT_THEME = "dark";

export function isTheme(id) {
  return id === "dark" || id === "light";
}

export function readTheme() {
  try {
    const saved = window.localStorage.getItem(STORAGE_KEY);
    if (isTheme(saved)) return saved;
  } catch {
    /* ignore */
  }
  return DEFAULT_THEME;
}

export function writeTheme(theme) {
  try {
    window.localStorage.setItem(STORAGE_KEY, theme);
  } catch {
    /* ignore */
  }
}

export function currentTheme() {
  return document.documentElement.getAttribute("data-theme") === "light"
    ? "light"
    : "dark";
}

function syncToggle(btn, theme) {
  if (!btn) return;
  const dark = theme === "dark";
  const label = btn.querySelector(".theme-toggle-label");
  if (label) label.textContent = dark ? "Light" : "Dark";
  btn.setAttribute(
    "aria-label",
    dark ? "Switch to light mode" : "Switch to dark mode"
  );
}

function syncToggles(theme) {
  document.querySelectorAll(".theme-toggle").forEach((btn) => {
    syncToggle(btn, theme);
  });
}

export function applyTheme(theme) {
  if (!isTheme(theme)) theme = DEFAULT_THEME;
  document.documentElement.setAttribute("data-theme", theme);
  writeTheme(theme);
  syncToggles(theme);
  return theme;
}

export function toggleTheme() {
  return applyTheme(currentTheme() === "dark" ? "light" : "dark");
}

export function bindThemeToggle(btn) {
  if (!btn || btn.dataset.themeBound) return;
  btn.dataset.themeBound = "1";
  syncToggle(btn, currentTheme());
  btn.addEventListener("click", () => {
    toggleTheme();
  });
}

export function initTheme() {
  applyTheme(readTheme());
  const btn = document.getElementById("theme-toggle");
  if (btn) bindThemeToggle(btn);
}

window.addEventListener("storage", (event) => {
  if (event.key === STORAGE_KEY) {
    applyTheme(readTheme());
  }
});
