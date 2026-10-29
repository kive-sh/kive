// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { esc } from "../kit.js";

let highlightConf = null;

/** Load shared conf highlighter (or escaped-text fallback). */
export async function loadHighlight() {
  if (highlightConf) return highlightConf;
  try {
    const mod = await import("/shared/conf-highlight.js");
    highlightConf = mod.highlightConf || ((s) => esc(s));
  } catch {
    highlightConf = (s) => esc(s);
  }
  return highlightConf;
}
