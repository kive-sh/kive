// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { api, sessionSatisfies } from "../api.js";
import { state } from "../state.js";
import {
  $,
  bindCustomSelect,
  customSelectHtml,
  emptyStateHtml,
  esc,
  toast,
  toolbarHtml,
} from "../ui-kit.js";

function statusPill(card) {
  if (card.listening > 0) {
    return `<span class="badge ok">Listening (${card.listening})</span>`;
  }
  return `<span class="badge warn">Not deployed</span>`;
}

function cardKey(card) {
  return `${card.job}-${card.entry}`;
}

function secretRow(label, mask, ns, key) {
  if (!mask) return "";
  return `<dt>${esc(label)}</dt>
    <dd class="connect-secret">
      <span class="mono" data-secret-value>${esc(mask)}</span>
      <button type="button" class="btn btn-ghost btn-sm" data-reveal data-ns="${esc(ns)}" data-key="${esc(key)}">Reveal</button>
      <button type="button" class="btn btn-ghost btn-sm" data-copy-secret data-ns="${esc(ns)}" data-key="${esc(key)}">Copy</button>
    </dd>`;
}

function cardHtml(card, app, { compact = false } = {}) {
  const base = `#/buckets/${state.bucket.id}`;
  const key = cardKey(card);
  const eps =
    card.endpoints?.length > 1
      ? `<ul class="connect-eps">${card.endpoints.map((e) => `<li class="mono">${esc(e)}</li>`).join("")}</ul>`
      : `<span class="mono">${esc(card.endpoint || "—")}</span>`;
  const snippets = card.snippets || [];
  const tabBar = snippets
    .map(
      (s, i) =>
        `<button type="button" class="connect-tab${i === 0 ? " active" : ""}" role="tab" aria-selected="${i === 0}" data-tab="${esc(key)}" data-i="${i}">${esc(s.title)}</button>`,
    )
    .join("");
  const panes = snippets
    .map(
      (s, i) => `
    <div class="connect-snippet${i === 0 ? "" : " hidden"}" data-snippet="${esc(key)}-${i}">
      <button type="button" class="btn btn-ghost btn-sm connect-copy" data-copy="${esc(key)}-${i}">Copy</button>
      <pre class="connect-code"><code>${esc(s.content)}</code></pre>
    </div>`,
    )
    .join("");
  const body =
    card.listening === 0
      ? compact
        ? ""
        : emptyStateHtml({
          title: "Endpoint appears after deploy",
          body: "Deploy this job so its client port is listening.",
          actions: [{ label: "Deployments", href: `${base}/deployments`, primary: true }],
        })
      : `<div class="connect-grid">
        <section>
          <h3 class="connect-sub">Connectivity &amp; security</h3>
          <dl class="connect-dl">
            <dt>Endpoint</dt><dd>${eps}</dd>
            <dt>Port</dt><dd class="mono">${esc(card.port || "—")}</dd>
            <dt>TLS</dt><dd class="mono">${esc(card.tls || "—")}</dd>
            <dt>Reachable from</dt><dd>${esc(card.reachable_hint || card.reachable || "—")}</dd>
            ${card.client_cert ? `<dt>Client cert</dt><dd class="mono">${esc(app || "<app>")}.crt, ca-trust.crt</dd>` : ""}
          </dl>
        </section>
        <section>
          <h3 class="connect-sub">Credentials</h3>
          <dl class="connect-dl">
            ${card.user ? `<dt>User</dt><dd class="mono">${esc(card.user)}</dd>` : ""}
            ${secretRow("Password", card.password_mask, card.password_namespace, card.password_key)}
            ${secretRow("Token", card.token_mask, card.token_namespace, card.token_key)}
            ${!card.user && !card.password_mask && !card.token_mask ? `<dd class="muted">Client certificate only</dd>` : ""}
          </dl>
        </section>
      </div>
      ${card.note ? `<p class="connect-note">${esc(card.note)}</p>` : ""}
      ${panes ? `<div class="connect-snippets"><div class="connect-tabs" role="tablist">${tabBar}</div>${panes}</div>` : ""}`;
  return `
    <article class="panel connect-card" data-role="${esc(card.role)}">
      <header class="panel-head connect-card-head">
        <div>
          <h2 class="flush">${esc(card.title || card.entry)}</h2>
          <span class="muted mono">${esc(card.job)} / ${esc(card.entry)}</span>
        </div>
        ${statusPill(card)}
      </header>
      ${body}
    </article>`;
}

function appStatus(app) {
  if (!app) return "";
  if (!app.built) return `<span class="badge warn">Not built &mdash; run Build</span>`;
  if (app.days_left <= 0) return `<span class="badge err">Expired</span>`;
  const cls = app.expiring ? "warn" : "ok";
  return `<span class="badge ${cls}">Valid &middot; ${app.days_left} days left</span>`;
}

export async function renderConnect() {
  const id = state.bucket.id;
  let catalog;
  try {
    catalog = await api(`/api/buckets/${id}/connect`);
  } catch (e) {
    $("app").innerHTML = `
      <div class="page-head"><div><h1>Connect</h1></div></div>
      <div class="panel">${emptyStateHtml({
        title: "Could not load connection details",
        body: esc(e.message || String(e)),
        actions: [{ id: "retry", label: "Retry", primary: true }],
      })}</div>`;
    $("app").querySelector('[data-empty-action="retry"]')?.addEventListener("click", () =>
      renderConnect().catch((err) => toast(err.message, "err")),
    );
    return;
  }
  const apps = catalog.apps || [];
  const appNames = apps.map((a) => a.name);
  const canDownloadBundle = sessionSatisfies("operate");
  $("app").innerHTML = `
    <div id="connect-page">
      <div class="page-head">
        <div>
          <h1>Connect</h1>
          <p class="lead">How clients reach each job: endpoint, TLS, credentials, and snippets from its <span class="mono">connect</span> block.</p>
        </div>
      </div>
      <div id="connect-toolbar">${toolbarHtml({ inputId: "connect-q", placeholder: "Search job or title", reloadId: "btn-connect-reload" })}</div>
      <div id="connect-idle" class="hidden"></div>
      <div id="connect-empty" class="hidden"></div>
      <section class="panel connect-app-bar" id="connect-app-bar">
        <h2 class="flush">App certificate</h2>
        ${
          appNames.length
            ? `<div class="connect-app-row">
          ${customSelectHtml({ id: "connect-app-select", options: appNames, label: "Application" })}
          <span id="connect-app-status"></span>
          ${canDownloadBundle ? `<button type="button" class="btn" id="btn-app-bundle">Download bundle (.zip)</button>` : ""}
        </div>
        <p class="muted connect-trust">Bucket-CA app certificates are trusted by every kit. Kive has no revocation list; remove the app block and rebuild to retire a certificate.</p>`
            : `<p class="muted">Add <span class="mono">app myapp { };</span> to <span class="mono">workspace/apps.conf</span>, then Build.</p>`
        }
      </section>
      <div id="connect-primary" class="connect-stack"></div>
      <details class="connect-backing hidden" id="connect-backing-wrap">
        <summary>Backing &amp; direct node endpoints <span class="muted" id="connect-backing-count"></span></summary>
        <div id="connect-backing" class="connect-stack"></div>
      </details>
    </div>`;
  const root = $("connect-page");

  const selectedApp = () => $("connect-app-select")?.value || "";
  const syncAppBar = () => {
    const app = apps.find((a) => a.name === selectedApp());
    const status = $("connect-app-status");
    if (status) status.innerHTML = appStatus(app);
    const btn = $("btn-app-bundle");
    if (btn) btn.disabled = !app?.built;
  };

  const paint = () => {
    const q = ($("connect-q")?.value || "").trim().toLowerCase();
    const cards = (catalog.cards || []).filter(
      (c) => !q || `${c.job} ${c.title} ${c.entry}`.toLowerCase().includes(q),
    );
    const primary = cards.filter((c) => c.role !== "backing");
    const backing = cards.filter((c) => c.role === "backing");
    const app = selectedApp();
    const all = catalog.cards || [];
    const none = !all.length;
    // Search and refresh only help once there are endpoints; the app bar only once an app or client_cert exists.
    $("connect-toolbar").classList.toggle("hidden", none);
    $("connect-app-bar").classList.toggle("hidden", !appNames.length && !all.some((c) => c.client_cert));
    const idleAll = !none && all.every((c) => !(c.listening > 0));
    const idle = $("connect-idle");
    idle.classList.toggle("hidden", !idleAll);
    idle.innerHTML = idleAll
      ? emptyStateHtml({
          title: "Nothing is deployed yet",
          body: `${all.length === 1 ? "This endpoint fills in" : `These ${all.length} endpoints fill in`} once ${all.length === 1 ? "its job is" : "their jobs are"} deployed and listening.`,
          actions: [{ label: "Go to Deployments", href: `#/buckets/${id}/deployments`, primary: true }],
        })
      : "";
    const empty = $("connect-empty");
    if (none) {
      empty.classList.remove("hidden");
      empty.innerHTML = emptyStateHtml({
        title: "No endpoints to connect to",
        body: 'After build and deploy, jobs with a <span class="mono">connect</span> block show here with their endpoint, TLS, credentials, and client snippets.',
        actions: [
          { label: "Go to Deployments", href: `#/buckets/${id}/deployments`, primary: true },
          { label: "Jobs catalog", href: `#/buckets/${id}/jobs` },
        ],
      });
    } else if (!cards.length) {
      empty.classList.remove("hidden");
      empty.innerHTML = `<p class="muted">No endpoints match &ldquo;${esc(q)}&rdquo;.</p>`;
    } else {
      empty.classList.add("hidden");
    }
    const opts = { compact: idleAll };
    $("connect-primary").innerHTML = primary.map((c) => cardHtml(c, app, opts)).join("");
    const wrap = $("connect-backing-wrap");
    wrap.classList.toggle("hidden", !backing.length);
    // With no client-facing cards, backing endpoints are all there is: show them open.
    if (backing.length && !primary.length) wrap.open = true;
    $("connect-backing-count").textContent = backing.length ? `(${backing.length})` : "";
    $("connect-backing").innerHTML = backing.map((c) => cardHtml(c, app, opts)).join("");
  };

  const reload = async () => {
    const app = selectedApp();
    catalog = await api(`/api/buckets/${id}/connect${app ? `?app=${encodeURIComponent(app)}` : ""}`);
    paint();
  };

  const fetchSecret = async (ns, key) => {
    const q = new URLSearchParams({ namespace: ns, key, reveal: "true" });
    const entry = await api(`/api/buckets/${id}/cat/kv?${q}`);
    return entry.value == null ? "" : String(entry.value);
  };

  if (appNames.length) {
    bindCustomSelect("connect-app-select");
    syncAppBar();
  }
  paint();
  if (appNames.length) reload().catch((e) => toast(e.message, "err"));

  $("connect-q").addEventListener("input", paint);
  $("btn-connect-reload").addEventListener("click", () => renderConnect().catch((e) => toast(e.message, "err")));
  $("connect-app-select")?.addEventListener("change", () => {
    syncAppBar();
    reload().catch((e) => toast(e.message, "err"));
  });
  $("btn-app-bundle")?.addEventListener("click", () => {
    const name = selectedApp();
    if (name) window.open(`/api/buckets/${id}/connect/apps/${encodeURIComponent(name)}/bundle`, "_blank");
  });

  root.addEventListener("click", async (ev) => {
    const tab = ev.target.closest(".connect-tab");
    if (tab) {
      const card = tab.closest(".connect-card");
      card.querySelectorAll(".connect-tab").forEach((b) => {
        b.classList.toggle("active", b === tab);
        b.setAttribute("aria-selected", String(b === tab));
      });
      card.querySelectorAll(".connect-snippet").forEach((s) => {
        s.classList.toggle("hidden", s.dataset.snippet !== `${tab.dataset.tab}-${tab.dataset.i}`);
      });
      return;
    }
    const copy = ev.target.closest("[data-copy]");
    if (copy) {
      const code = root.querySelector(`[data-snippet="${CSS.escape(copy.dataset.copy)}"] code`);
      if (code) navigator.clipboard.writeText(code.textContent || "").then(() => toast("Copied", "ok"));
      return;
    }
    const reveal = ev.target.closest("[data-reveal]");
    if (reveal) {
      const valueEl = reveal.parentElement.querySelector("[data-secret-value]");
      if (reveal.dataset.revealed === "true") {
        valueEl.textContent = "••••••••";
        reveal.dataset.revealed = "false";
        reveal.textContent = "Reveal";
        return;
      }
      try {
        valueEl.textContent = await fetchSecret(reveal.dataset.ns, reveal.dataset.key);
        reveal.dataset.revealed = "true";
        reveal.textContent = "Hide";
      } catch (e) {
        toast(e.message, "err");
      }
      return;
    }
    const copySecret = ev.target.closest("[data-copy-secret]");
    if (copySecret) {
      try {
        const value = await fetchSecret(copySecret.dataset.ns, copySecret.dataset.key);
        await navigator.clipboard.writeText(value);
        toast("Copied", "ok");
      } catch (e) {
        toast(e.message, "err");
      }
    }
  });
}
