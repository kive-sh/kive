// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

/** PromQL matcher for the scrape label stamped by kive:job expansion. */
export function kiveJobSelector(job) {
  return `kive_job="${String(job || "").replace(/\\/g, "\\\\").replace(/"/g, '\\"')}"`;
}

export function formatCount(v) {
  if (!isFinite(v)) return "—";
  if (Math.abs(v) >= 1e6) return `${(v / 1e6).toFixed(1)}M`;
  if (Math.abs(v) >= 1e3) return `${(v / 1e3).toFixed(1)}k`;
  return String(Math.round(v));
}
