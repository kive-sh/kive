// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

// Runs inside the sandboxed dashboard iframe. UI modules resolve through the
// kive-ui/ import map installed by observe-dashboard-sandbox.html; the frame has
// no network access, so Prometheus reads and navigation go to the parent.

import { buildDashboardKit } from "kive-ui/observe-dashboard-kit.js";
import { dashboardLinks } from "kive-ui/observe-md.js";
import { fail, live, page, requirePrometheus } from "kive-ui/observe-plugin-host.js";
import { createPromClient } from "kive-ui/prom.js";

const PROM_REMOTE = ["abort", "reset", "fetchInstant", "fetchRange", "fetchRangeLabeled", "isConfigured"];

function rpc(method, args) {
  return new Promise((resolve, reject) => {
    const id = Math.random().toString(36).slice(2);
    function onMsg(ev) {
      if (ev.source !== window.parent) return;
      const data = ev.data;
      if (!data || data.type !== "kive-dashboard-rpc-result" || data.id !== id) return;
      window.removeEventListener("message", onMsg);
      if (data.error) {
        const err = new Error(data.error.message || "Request failed");
        if (data.error.name) err.name = data.error.name;
        reject(err);
      } else {
        resolve(data.result);
      }
    }
    window.addEventListener("message", onMsg);
    window.parent.postMessage({ type: "kive-dashboard-rpc", id, method, args }, "*");
  });
}

function createSandboxProm(bucketId) {
  const prom = { ...createPromClient(bucketId) };
  for (const fn of PROM_REMOTE) {
    prom[fn] = (...args) => rpc("prom." + fn, args);
  }
  return prom;
}

function observeDashboardsHref(bucketId, job, slug, instance) {
  let href = `#/buckets/${bucketId || ""}/observe/dashboards`;
  if (job && slug) {
    href += `/${encodeURIComponent(job)}/${encodeURIComponent(slug)}`;
    if (instance) href += `/${encodeURIComponent(instance)}`;
  }
  return href;
}

function rewriteImports(source, mapUrl) {
  return source.replace(/from\s+["'](\.\/[^"']+)["']/g, (_, rel) => {
    const url = mapUrl.get(rel);
    return url ? `from "${url}"` : _;
  });
}

async function importPlugin(modules, entryKey) {
  const mapUrl = new Map();
  for (const [path, source] of Object.entries(modules)) {
    if (path === entryKey) continue;
    mapUrl.set(path, URL.createObjectURL(new Blob([source], { type: "text/javascript" })));
  }
  const entrySrc = modules[entryKey];
  if (!entrySrc) throw new Error("dashboard entry module missing");
  const entryUrl = URL.createObjectURL(
    new Blob([rewriteImports(entrySrc, mapUrl)], { type: "text/javascript" })
  );
  return import(entryUrl);
}

function reportHeight() {
  const height = Math.ceil(document.documentElement.scrollHeight);
  window.parent.postMessage({ type: "kive-dashboard-size", height }, "*");
}

export async function runSandboxDashboard(init) {
  const root = document.getElementById("sandbox-root");
  new ResizeObserver(reportHeight).observe(root);

  const bucketId = init.bucketId;
  const job = init.job;
  const navigate = (href) => rpc("navigate", [href]);
  const stopFns = [];
  const prom = createSandboxProm(bucketId);

  document.body.addEventListener("click", (e) => {
    const a = e.target.closest("[data-link]");
    if (!a) return;
    const href = a.getAttribute("href");
    if (!href) return;
    e.preventDefault();
    navigate(href);
  });
  window.addEventListener("hashchange", () => {
    if (location.hash.startsWith("#/")) navigate(location.hash);
  });

  const mod = await importPlugin(init.pluginModules || {}, init.entry || "./plugin.js");
  const render = typeof mod.default === "function" ? mod.default : null;
  if (!render) throw new Error("dashboard must export default async function");
  const meta = mod.meta && typeof mod.meta === "object" ? mod.meta : {};
  const title = typeof meta.title === "string" && meta.title.trim() ? meta.title.trim() : init.slug;

  const ctx = {
    bucketId,
    job,
    slug: init.slug,
    instance: init.instance || "",
    meta,
    title,
    root,
    prom,
    kit: buildDashboardKit(bucketId),
    navigate,
    onStop: (fn) => {
      if (typeof fn === "function") stopFns.push(fn);
    },
    href: {
      monitoring: init.monitoringHref,
      plugin: (j, s, inst) => observeDashboardsHref(bucketId, j || job, s, inst),
    },
  };
  Object.assign(ctx, dashboardLinks({ href: ctx.href, job }));
  ctx.requirePrometheus = (opts) => requirePrometheus(ctx, opts);
  ctx.fail = (failTitle, err, opts) => fail(ctx, failTitle, err, opts);
  ctx.page = (opts) => page(ctx, opts);
  ctx.live = (tick, opts) => live(ctx, tick, opts);

  const stop = () => {
    while (stopFns.length) {
      try {
        stopFns.pop()();
      } catch {
        /* ignore plugin cleanup errors */
      }
    }
  };
  const run = async () => {
    try {
      await render(ctx);
    } catch (e) {
      stop();
      fail(ctx, "Dashboard failed", e, { retry: run });
    }
    reportHeight();
  };
  await run();
  return stop;
}
