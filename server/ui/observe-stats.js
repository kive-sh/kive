// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { esc } from "./ui-kit.js";
import { setLiveStat } from "./observe-live.js";

const STAT_SWATCHES = new Set(["firing", "pending", "resolved"]);

/**
 * @param {{ id: string, label: string, value?: string, suffixId?: string, suffix?: string, swatch?: string, hint?: string, hintId?: string }[]} defs
 */
export function statsRowHtml(defs) {
  const cards = (defs || [])
    .map((d) => {
      const suffix = d.suffixId
        ? `<span class="obs-stat-suffix" id="${esc(d.suffixId)}">${esc(d.suffix || "")}</span>`
        : d.suffix
          ? `<span class="obs-stat-suffix">${esc(d.suffix)}</span>`
          : "";
      const swatch = STAT_SWATCHES.has(d.swatch)
        ? `<i class="obs-stat-swatch ${d.swatch}" aria-hidden="true"></i>`
        : "";
      const hint = d.hintId
        ? `<span class="obs-stat-hint" id="${esc(d.hintId)}">${esc(d.hint || "")}</span>`
        : d.hint
          ? `<span class="obs-stat-hint">${esc(d.hint)}</span>`
          : "";
      return `<div class="obs-stat-card">
        <span class="obs-stat-label">${swatch}${esc(d.label)}</span>
        <span class="obs-stat-value" id="${esc(d.id)}">${esc(d.value ?? "—")}</span>${suffix}
        ${hint}
      </div>`;
    })
    .join("");
  return `<div class="obs-stats-row">${cards}</div>`;
}

/** Update stat values by id → text map. */
export function updateStats(root, values) {
  if (!root || !values) return;
  Object.entries(values).forEach(([id, text]) => {
    const el = root.querySelector(`#${CSS.escape(id)}`) || document.getElementById(id);
    if (el) setLiveStat(el, text == null ? "—" : String(text));
  });
}
