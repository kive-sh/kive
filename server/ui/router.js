// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { bridge } from "./bridge.js";

export function parseHash() {
  const raw = (location.hash || "#/").replace(/^#/, "") || "/";
  const qIndex = raw.indexOf("?");
  const pathOnly = (qIndex >= 0 ? raw.slice(0, qIndex) : raw) || "/";
  const query = qIndex >= 0 ? new URLSearchParams(raw.slice(qIndex + 1)) : new URLSearchParams();
  const parts = pathOnly.split("/").filter(Boolean);
  if (parts.length === 0) return { name: "home", query };
  if (parts[0] === "buckets" && parts[1]) {
    const id = parts[1];
    const tab = parts[2] || "overview";
    const panel = parts[3] || "";
    const job = parts[4] ? decodeURIComponent(parts[4]) : "";
    const slug = parts[5] ? decodeURIComponent(parts[5]) : "";
    const instance = parts[6] ? decodeURIComponent(parts[6]) : "";
    return { name: "bucket", id, tab, panel, job, slug, instance, query };
  }
  return { name: "home", query };
}

export function navigate(path) {
  if (!path.startsWith("#")) path = "#" + path;
  if (location.hash === path) bridge.render();
  else location.hash = path;
}
