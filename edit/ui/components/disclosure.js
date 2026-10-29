// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

/**
 * Show one of several panels at a time (or hide all).
 * @param {{
 *   panels: Record<string, string>,
 *   openTriggers?: { id: string, panel: string }[],
 *   closeIds?: string[],
 *   onShow?: (which: string | null) => void,
 * }} opts
 * @returns {{ show: (which: string | null) => void }}
 */
export function bindDisclosure(opts) {
  const panelIds = opts.panels || {};

  const show = (which) => {
    Object.entries(panelIds).forEach(([key, id]) => {
      const el = document.getElementById(id);
      if (!el) return;
      const open = which != null && key === which;
      el.classList.toggle("hidden", !open);
    });
    if (typeof opts.onShow === "function") opts.onShow(which);
  };

  for (const t of opts.openTriggers || []) {
    document.getElementById(t.id)?.addEventListener("click", () => {
      show(t.panel);
      if (t.scroll) {
        const panel = document.getElementById(panelIds[t.panel]);
        if (panel) {
          const reducedMotion = window.matchMedia?.("(prefers-reduced-motion: reduce)").matches;
          panel.scrollIntoView({ behavior: reducedMotion ? "auto" : "smooth", block: "nearest" });
        }
      }
    });
  }

  for (const id of opts.closeIds || []) {
    document.getElementById(id)?.addEventListener("click", () => show(null));
  }

  return { show };
}
