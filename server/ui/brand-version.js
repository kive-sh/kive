// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

export function applyBrandVersion(el, info) {
  if (!el || !info) return;
  const version = String(info.version || "dev");
  const hash = String(info.git_hash || "dev");
  let label;
  if (version === "dev" && hash === "dev") {
    label = "dev";
  } else {
    const short = hash === "dev" ? hash : hash.slice(0, 7);
    label = `${version} · ${short}`;
  }
  el.textContent = label;
  el.title = `kive version ${version} (${hash})`;
  el.hidden = false;
  el.removeAttribute("hidden");
}

/** Load build identity into #brand-version without triggering the auth gate. */
export async function initBrandVersion() {
  const el = document.getElementById("brand-version");
  if (!el) return;
  try {
    const res = await fetch("/api/version", { credentials: "same-origin" });
    if (!res.ok) return;
    const body = await res.json();
    applyBrandVersion(el, body);
  } catch {
    /* ignore */
  }
}