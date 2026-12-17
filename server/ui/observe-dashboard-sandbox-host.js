// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { apiText } from "../api.js";
import { dashboardLinks } from "../observe-md.js";
import { navigate } from "../router.js";

const IMPORT_RE = /from\s+["'](\.\/[^"']+)["']/g;

// Methods exposed to sandboxed dashboard plugins (must match buildKit / createPromClient).
const KIT_RPC_ALLOW = new Set([
  "esc",
  "emptyStateHtml",
  "bindEmptyActions",
  "escInstance",
  "formatPercent",
  "formatNetSpeed",
  "formatUptime",
  "formatGB",
  "formatIops",
  "formatLatencyMs",
  "formatDiskThroughput",
  "formatAxisPercent",
  "formatAxisGB",
  "formatAxisIops",
  "formatAxisLatencyMs",
  "formatAxisMbps",
  "formatAxisDiskThroughput",
  "pickTopSeriesKeys",
  "loadPlot",
  "startLiveLoop",
  "setLiveText",
  "statsRowHtml",
  "updateStats",
  "metricTableHtml",
  "bindMetricTable",
  "timeBarHtml",
  "bindTimeBar",
  "runMarkdownPage",
  "html",
  "card",
  "twoCol",
  "columns",
  "stat",
  "dashboardLinks",
  "kiveJobSelector",
  "formatCount",
]);
const PROM_RPC_ALLOW = new Set([
  "abort",
  "reset",
  "fetchInstant",
  "fetchRange",
  "fetchRangeLabeled",
  "isConfigured",
  "byInstance",
  "byLabel",
  "parseDuration",
  "formatNetSpeed",
  "formatAxisPercent",
  "formatPercent",
  "formatAxisGB",
  "formatGB",
  "formatMemoryTotal",
  "formatAxisMbps",
  "formatAxisIops",
  "formatIops",
  "formatAxisLatencyMs",
  "formatLatencyMs",
  "formatAxisDiskThroughput",
  "formatDiskThroughput",
  "formatUptime",
  "pickTopSeriesKeys",
  "escInstance",
]);

async function fetchText(path) {
  const url = path.startsWith("/") ? path : `/${path}`;
  return apiText(url);
}

function slugFromRel(rel) {
  return rel.replace(/^\.\//, "").replace(/\.js$/, "");
}

async function collectPluginModules(bucketId, job, slug) {
  const modules = {};
  const seen = new Set();

  async function loadPlugin(slugName, key) {
    const mapKey = key || `./${slugName}.js`;
    if (seen.has(mapKey)) return;
    seen.add(mapKey);
    const url = `/api/buckets/${bucketId}/dashboards/${encodeURIComponent(job)}/${encodeURIComponent(slugName)}`;
    const source = await fetchText(url);
    modules[mapKey] = source;
    for (const m of source.matchAll(IMPORT_RE)) {
      const childSlug = slugFromRel(m[1]);
      await loadPlugin(childSlug, m[1]);
    }
  }

  await loadPlugin(slug, "./plugin.js");
  modules["./sandbox-boot.js"] = await fetchText("/observe-dashboard-sandbox-boot.js");
  return modules;
}

function allowedNavigate(bucketId, href) {
  const h = String(href || "");
  if (!h.startsWith("#")) return false;
  const prefix = `#/buckets/${bucketId}/observe/dashboards`;
  return h === prefix || h.startsWith(`${prefix}/`);
}

export async function mountSandboxedObserveDashboard(root, opts) {
  const { bucketId, job, slug, instance, meta, title, monitoringHref, kit, prom, pluginHref } =
    opts;

  const iframe = document.createElement("iframe");
  iframe.setAttribute("title", title || "Dashboard");
  iframe.setAttribute("sandbox", "allow-scripts");
  iframe.src = "/observe-dashboard-sandbox.html";
  iframe.className = "obs-dashboard-sandbox";
  root.innerHTML = "";
  root.appendChild(iframe);

  await new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error("dashboard sandbox timeout")), 30000);
    function onReady(ev) {
      if (ev.source !== iframe.contentWindow) return;
      if (ev.data?.type !== "kive-dashboard-sandbox-ready") return;
      window.removeEventListener("message", onReady);
      clearTimeout(timer);
      resolve();
    }
    window.addEventListener("message", onReady);
  });

  const modules = await collectPluginModules(bucketId, job, slug);
  const linkHelpers = dashboardLinks({
    href: {
      monitoring: monitoringHref,
      plugin: (j, s, inst) => pluginHref(bucketId, j || job, s, inst),
    },
    job,
  });

  function handleRpc(method, args) {
    if (method.startsWith("prom.")) {
      const fn = method.slice(5);
      if (!PROM_RPC_ALLOW.has(fn)) throw new Error("rpc not allowed: " + method);
      if (typeof prom[fn] !== "function") throw new Error("unknown rpc " + method);
      return prom[fn](...args);
    }
    if (method.startsWith("kit.")) {
      const fn = method.slice(4);
      if (!KIT_RPC_ALLOW.has(fn)) throw new Error("rpc not allowed: " + method);
      if (typeof kit[fn] !== "function") throw new Error("unknown rpc " + method);
      return kit[fn](...args);
    }
    if (method === "navigate") {
      if (allowedNavigate(bucketId, args[0])) navigate(args[0]);
      return;
    }
    throw new Error("unknown rpc " + method);
  }

  function onMessage(ev) {
    if (ev.source !== iframe.contentWindow) return;
    const data = ev.data;
    if (!data || data.type !== "kive-dashboard-rpc") return;
    void (async () => {
      let result;
      let error;
      try {
        result = await handleRpc(data.method, data.args || []);
      } catch (e) {
        error = e?.message || String(e);
      }
      iframe.contentWindow?.postMessage(
        { type: "kive-dashboard-rpc-result", id: data.id, result, error },
        "*"
      );
    })();
  }
  window.addEventListener("message", onMessage);

  iframe.contentWindow.postMessage(
    {
      type: "kive-dashboard-init",
      modules,
      entry: "./plugin.js",
      boot: "./sandbox-boot.js",
      bucketId,
      job,
      slug,
      instance,
      meta,
      title,
      href: { monitoring: monitoringHref },
      linkHelpers,
    },
    "*"
  );

  return () => {
    window.removeEventListener("message", onMessage);
    prom.abort();
  };
}