// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

function rpc(method, args) {
  return new Promise((resolve, reject) => {
    const id = Math.random().toString(36).slice(2);
    function onMsg(ev) {
      if (ev.source !== window.parent) return;
      const data = ev.data;
      if (!data || data.type !== "kive-dashboard-rpc-result" || data.id !== id) return;
      window.removeEventListener("message", onMsg);
      if (data.error) reject(new Error(data.error));
      else resolve(data.result);
    }
    window.addEventListener("message", onMsg);
    window.parent.postMessage({ type: "kive-dashboard-rpc", id, method, args }, "*");
  });
}

function createPromProxy() {
  return new Proxy(
    {},
    {
      get(_, prop) {
        if (prop === "abort" || prop === "reset") {
          return () => rpc("prom." + String(prop), []);
        }
        return (...args) => rpc("prom." + String(prop), args);
      },
    }
  );
}

function createKitProxy() {
  return new Proxy(
    {},
    {
      get(_, prop) {
        return (...args) => rpc("kit." + String(prop), args);
      },
    }
  );
}

function rewriteImports(source, mapUrl) {
  return source.replace(/from\s+["'](\.\/[^"']+)["']/g, (_, rel) => {
    const url = mapUrl.get(rel);
    return url ? `from "${url}"` : _;
  });
}

export async function runSandboxDashboard(init) {
  const mapUrl = new Map();
  for (const [path, source] of Object.entries(init.modules || {})) {
    if (path === init.boot) continue;
    const blob = new Blob([source], { type: "text/javascript" });
    mapUrl.set(path, URL.createObjectURL(blob));
  }
  const entryKey = init.entry || "./plugin.js";
  let entrySrc = init.modules[entryKey];
  if (!entrySrc) throw new Error("dashboard entry module missing");
  entrySrc = rewriteImports(entrySrc, mapUrl);
  const entryBlob = URL.createObjectURL(new Blob([entrySrc], { type: "text/javascript" }));
  const mod = await import(entryBlob);
  const render = typeof mod.default === "function" ? mod.default : null;
  if (!render) throw new Error("dashboard must export default async function");
  const root = document.getElementById("sandbox-root");
  const stopFns = [];
  const prom = createPromProxy();
  const kit = createKitProxy();
  const ctx = {
    bucketId: init.bucketId,
    job: init.job,
    slug: init.slug,
    instance: init.instance || "",
    meta: init.meta || {},
    title: init.title || init.slug,
    root,
    prom,
    kit,
    navigate: (href) => rpc("navigate", [href]),
    onStop: (fn) => {
      if (typeof fn === "function") stopFns.push(fn);
    },
    href: init.href || {},
  };
  Object.assign(ctx, init.linkHelpers || {});
  ctx.fail = async (title, err, opts = {}) => {
    const body = await kit.esc(err?.message || String(err || "Request failed"));
    const actions = [];
    if (typeof opts.retry === "function") actions.push({ label: "Retry", id: "retry", primary: true });
    const back = opts.backHref || ctx.href?.monitoring || "";
    if (back) actions.push({ label: opts.backLabel || "Dashboards", href: back, primary: !actions.length });
    root.innerHTML = await kit.emptyStateHtml({ title, body, actions });
  };
  ctx.page = async (opts = {}) => {
    const body = opts.body || "";
  const crumbs = Array.isArray(opts.crumbs) ? opts.crumbs : [];
    let crumbHtml = "";
    for (let i = 0; i < crumbs.length; i++) {
      const c = crumbs[i];
      if (i) crumbHtml += '<span class="obs-crumb-sep" aria-hidden="true">/</span>';
      const label = await kit.esc(c.label || "");
      crumbHtml += c.href
        ? `<a data-link href="${await kit.esc(c.href)}">${label}</a>`
        : `<span class="obs-crumb-current" aria-current="page">${label}</span>`;
    }
    const titleHtml = opts.title ? `<h2>${await kit.esc(opts.title)}</h2>` : "";
    const leadHtml = opts.lead ? `<p class="lead">${opts.lead}</p>` : "";
    root.innerHTML = `<div class="page-head"><div><nav class="obs-crumbs" aria-label="Dashboard">${crumbHtml}</nav>${titleHtml}${leadHtml}</div></div>${body}`;
  };
  ctx.requirePrometheus = async (opts = {}) => {
    try {
      if (!(await prom.isConfigured())) {
        await ctx.fail("Prometheus not configured", "Set observe.conf prometheus.url or allocate a Prometheus job.", opts);
        return false;
      }
      return true;
    } catch (e) {
      await ctx.fail(opts.errorTitle || "Could not load dashboard", e, opts);
      return false;
    }
  };
  ctx.live = (tick, opts = {}) => {
    const ms = opts.intervalMs || 5000;
    let timer;
    const run = () => {
      Promise.resolve(tick(ctx)).catch(() => {
        const el = opts.summary ? root.querySelector(opts.summary) : null;
        if (el) el.textContent = opts.errorText || "Metrics refresh failed";
      });
    };
    if (opts.immediate !== false) run();
    timer = setInterval(run, ms);
    const stop = () => clearInterval(timer);
    ctx.onStop(stop);
    return stop;
  };
  await render(ctx);
  return () => {
    while (stopFns.length) {
      try {
        stopFns.pop()();
      } catch {
        /* ignore */
      }
    }
    rpc("prom.abort", []);
  };
}