// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { apiText } from "./api.js";
import { navigate } from "./router.js";
import { emptyStateHtml, esc } from "./ui-kit.js";

const PLUGIN_IMPORT_RE = /from\s+["'](\.\/[^"']+)["']/g;
const UI_PREFIX = "kive-ui/";
const UI_SPEC_RE = /(\bfrom\s*|\bimport\s*\(\s*|\bimport\s+)(["'])([^"']+\.js)\2/g;
const SANDBOX_BOOT = "observe-dashboard-sandbox-boot.js";

// Prometheus calls that need the parent's session. Pure helpers run in the frame.
const PROM_RPC_ALLOW = new Set([
  "abort",
  "reset",
  "fetchInstant",
  "fetchRange",
  "fetchRangeLabeled",
  "isConfigured",
]);

function storageKeysFor(bucketId) {
  return ["kive.timeDisplay", `kive.observeContext.${bucketId}`];
}

let sandboxUIPromise = null;

function resolveUISpecifier(fromPath, spec) {
  if (spec.startsWith(UI_PREFIX)) return spec.slice(UI_PREFIX.length);
  if (spec.startsWith("/")) return spec.slice(1);
  if (spec.startsWith("./") || spec.startsWith("../")) {
    return new URL(spec, `http://ui/${fromPath}`).pathname.slice(1);
  }
  return null;
}

async function fetchUIAsset(path) {
  const res = await fetch(`/${path}`, { credentials: "same-origin" });
  if (!res.ok) throw new Error(`load ${path}: ${res.status}`);
  return res.text();
}

/** First-party UI modules the sandbox imports, keyed by path, imports rewritten to kive-ui/. */
async function collectSandboxUI() {
  const modules = {};
  async function load(path) {
    if (path in modules) return;
    modules[path] = "";
    const source = await fetchUIAsset(path);
    const children = [];
    modules[path] = source.replace(UI_SPEC_RE, (match, lead, quote, spec) => {
      const target = resolveUISpecifier(path, spec);
      if (target == null) return match;
      children.push(target);
      return `${lead}${quote}${UI_PREFIX}${target}${quote}`;
    });
    await Promise.all(children.map(load));
  }
  const [css] = await Promise.all([fetchUIAsset("style.css"), load(SANDBOX_BOOT)]);
  return { modules, css };
}

function sandboxUI() {
  if (!sandboxUIPromise) {
    sandboxUIPromise = collectSandboxUI().catch((e) => {
      sandboxUIPromise = null;
      throw e;
    });
  }
  return sandboxUIPromise;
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
    const source = await apiText(url);
    modules[mapKey] = source;
    for (const m of source.matchAll(PLUGIN_IMPORT_RE)) {
      await loadPlugin(slugFromRel(m[1]), m[1]);
    }
  }

  await loadPlugin(slug, "./plugin.js");
  return modules;
}

function allowedNavigate(bucketId, href) {
  const h = String(href || "");
  return h.startsWith(`#/buckets/${bucketId}/`) && !h.includes("..");
}

function storageSnapshot(keys) {
  const out = {};
  for (const key of keys) {
    try {
      const value = localStorage.getItem(key);
      if (value != null) out[key] = value;
    } catch {
      /* storage unavailable */
    }
  }
  return out;
}

export async function mountSandboxedObserveDashboard(root, opts) {
  const { bucketId, job, slug, instance, title, monitoringHref, prom } = opts;
  const storageKeys = new Set(storageKeysFor(bucketId));

  const iframe = document.createElement("iframe");
  iframe.setAttribute("title", title || "Dashboard");
  iframe.setAttribute("sandbox", "allow-scripts");
  iframe.src = "/observe-dashboard-sandbox.html";
  iframe.className = "obs-dashboard-sandbox";
  root.innerHTML = "";
  root.appendChild(iframe);

  const [ui, pluginModules] = await Promise.all([
    sandboxUI(),
    collectPluginModules(bucketId, job, slug),
    new Promise((resolve, reject) => {
      const timer = setTimeout(() => reject(new Error("dashboard sandbox timeout")), 30000);
      function onReady(ev) {
        if (ev.source !== iframe.contentWindow) return;
        if (ev.data?.type !== "kive-dashboard-sandbox-ready") return;
        window.removeEventListener("message", onReady);
        clearTimeout(timer);
        resolve();
      }
      window.addEventListener("message", onReady);
    }),
  ]);

  async function handleRpc(method, args) {
    if (method.startsWith("prom.")) {
      const fn = method.slice(5);
      if (!PROM_RPC_ALLOW.has(fn)) throw new Error("rpc not allowed: " + method);
      return prom[fn](...args);
    }
    if (method === "navigate") {
      if (allowedNavigate(bucketId, args[0])) navigate(args[0]);
      return undefined;
    }
    throw new Error("rpc not allowed: " + method);
  }

  function onMessage(ev) {
    if (ev.source !== iframe.contentWindow) return;
    const data = ev.data;
    if (!data) return;
    if (data.type === "kive-dashboard-size") {
      const h = Number(data.height);
      if (Number.isFinite(h) && h > 0) iframe.style.setProperty("height", `${Math.min(h, 100000)}px`);
      return;
    }
    if (data.type === "kive-dashboard-error") {
      root.innerHTML = emptyStateHtml({
        title: "Could not load dashboard",
        body: esc(String(data.message || "Dashboard failed")),
        actions: [{ label: "Dashboards", href: monitoringHref, primary: true }],
      });
      return;
    }
    if (data.type === "kive-dashboard-storage") {
      if (storageKeys.has(data.key) && typeof data.value === "string") {
        try {
          localStorage.setItem(data.key, data.value);
        } catch {
          /* storage unavailable */
        }
      }
      return;
    }
    if (data.type !== "kive-dashboard-rpc") return;
    void (async () => {
      let result;
      let error;
      try {
        result = await handleRpc(String(data.method || ""), data.args || []);
      } catch (e) {
        error = { message: e?.message || String(e), name: e?.name || "Error" };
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
      uiModules: ui.modules,
      css: ui.css,
      theme: document.documentElement.getAttribute("data-theme") || "",
      storage: storageSnapshot(storageKeys),
      pluginModules,
      entry: "./plugin.js",
      bucketId,
      job,
      slug,
      instance,
      monitoringHref,
    },
    "*"
  );

  const themeObserver = new MutationObserver(() => {
    iframe.contentWindow?.postMessage(
      {
        type: "kive-dashboard-theme",
        theme: document.documentElement.getAttribute("data-theme") || "",
      },
      "*"
    );
  });
  themeObserver.observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme"] });

  return () => {
    themeObserver.disconnect();
    window.removeEventListener("message", onMessage);
    prom.abort();
  };
}
