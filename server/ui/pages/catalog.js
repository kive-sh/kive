// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { api } from "../api.js";
import { state } from "../state.js";
import {
  $,
  createPager,
  debounce,
  emptyStateHtml,
  esc,
  filterIndexed,
  indexSearch,
  pagerHtml,
  toast,
  toolbarHtml,
  whenHtml,
} from "../ui-kit.js";

/** Catalog/API "YYYY-MM-DD HH:MM:SS UTC" → ISO-8601 for whenHtml. */
function catalogUTCToIso(raw) {
  const text = String(raw || "").trim();
  if (!text) return "";
  const m = text.match(/^(\d{4}-\d{2}-\d{2})[ T](\d{2}:\d{2}:\d{2})(?:\.\d+)?(?:\s*UTC)?$/i);
  if (m) return `${m[1]}T${m[2]}Z`;
  const d = new Date(text);
  return Number.isNaN(d.getTime()) ? "" : d.toISOString();
}

function whenNode(raw) {
  const iso = catalogUTCToIso(raw);
  if (!iso) return document.createTextNode(raw == null || raw === "" ? "—" : String(raw));
  const holder = document.createElement("span");
  holder.innerHTML = whenHtml(iso);
  return holder.firstElementChild || document.createTextNode(String(raw));
}

export async function renderCatTable({
  title,
  lead,
  resource,
  query = "",
  columns,
  searchPlaceholder,
  empty,
  emptyBody,
  emptyActions,
  noun,
  tableClass = "",
  onExtra,
}) {
  const id = state.bucket.id;
  const path = `/api/buckets/${id}/cat/${resource}${query}`;
  const rows = await api(path).catch(() => []);
  const prefix = `cat-${resource}`;
  const tableCls = ["data", tableClass].filter(Boolean).join(" ");
  $("app").innerHTML = `
    <div class="page-head">
      <div>
        <h1>${esc(title)}</h1>
        <p class="lead">${esc(lead)}</p>
      </div>
    </div>
    <div id="${esc(prefix)}-empty" class="hidden"></div>
    <div id="${esc(prefix)}-chrome" class="list-chrome">
    ${toolbarHtml({
      inputId: `${prefix}-q`,
      placeholder: searchPlaceholder,
      reloadId: `${prefix}-reload`,
    })}
    <div class="panel" id="${esc(prefix)}-table-block">
      <div class="table-scroll">
      <table class="${esc(tableCls)}">
        <thead><tr>${columns
          .map((c) => `<th${c.cls ? ` class="${esc(c.cls)}"` : ""}>${esc(c.label)}</th>`)
          .join("")}</tr></thead>
        <tbody id="${esc(prefix)}-body"></tbody>
      </table>
      </div>
      ${pagerHtml(prefix)}
    </div>
    </div>
  `;

  const pager = createPager(prefix);
  let cache = indexSearch(Array.isArray(rows) ? rows : [], (r) =>
    columns.map((c) => (typeof c.value === "function" ? c.value(r) : r[c.key] ?? "")).join(" ").toLowerCase()
  );
  const emptyHost = $(`${prefix}-empty`);
  const chrome = $(`${prefix}-chrome`);

  const paint = () => {
    if (!cache.length) {
      emptyHost.classList.remove("hidden");
      chrome.classList.add("is-empty-hidden");
      emptyHost.innerHTML = emptyStateHtml({
        title: empty || `No ${noun} yet`,
        body: emptyBody || "",
        actions: emptyActions || [],
      });
      pager.paintControls(noun, { total: 0, page: 0, pages: 1, items: [] });
      return;
    }
    emptyHost.classList.add("hidden");
    chrome.classList.remove("is-empty-hidden");
    const list = filterIndexed(cache, $(`${prefix}-q`)?.value);
    const sliced = pager.slice(list);
    const tbody = $(`${prefix}-body`);
    if (!sliced.total) {
      const msg = `No ${noun} match.`;
      tbody.replaceChildren();
      const tr = document.createElement("tr");
      const td = document.createElement("td");
      td.colSpan = columns.length;
      td.className = "muted";
      td.textContent = msg;
      tr.appendChild(td);
      tbody.appendChild(tr);
      pager.paintControls(noun, sliced);
      return;
    }
    tbody.replaceChildren();
    for (const r of sliced.items) {
      const tr = document.createElement("tr");
      for (const c of columns) {
        const td = document.createElement("td");
        if (c.cls) td.className = c.cls;
        const clip = document.createElement("span");
        clip.className = "cell-clip";
        if (typeof c.render === "function") {
          const content = c.render(r);
          clip.append(content instanceof Node ? content : document.createTextNode(String(content ?? "—")));
        } else {
          const raw = typeof c.value === "function" ? c.value(r) : r[c.key];
          const text = raw == null || raw === "" ? "—" : String(raw);
          clip.textContent = text;
          clip.title = text === "—" ? "" : text;
        }
        td.appendChild(clip);
        tr.appendChild(td);
      }
      tbody.appendChild(tr);
    }
    pager.paintControls(noun, sliced);
  };

  paint();
  pager.bind(paint);
  $(`${prefix}-q`).oninput = debounce(() => {
    pager.reset();
    paint();
  });

  const reload = async (nextQuery = query) => {
    cache = indexSearch(await api(`/api/buckets/${id}/cat/${resource}${nextQuery}`), (r) =>
      columns.map((c) => (typeof c.value === "function" ? c.value(r) : r[c.key] ?? "")).join(" ").toLowerCase()
    );
    if (!Array.isArray(cache)) cache = [];
    pager.reset();
    paint();
  };
  $(`${prefix}-reload`).onclick = () => reload().catch((e) => toast(e.message, "err"));
  if (typeof onExtra === "function") onExtra({ reload, id });
}

export async function renderCatalogPorts() {
  await renderCatTable({
    title: "Ports",
    lead: "Listener endpoints (kive cat ports --listeners).",
    resource: "ports",
    query: "?listeners=true",
    tableClass: "ports-table",
    columns: [
      { key: "worker_ip", label: "Worker IP", cls: "mono col-port-worker" },
      { key: "job", label: "Job", cls: "col-port-job" },
      { key: "name", label: "Name", cls: "col-port-name" },
      { key: "port", label: "Port", cls: "mono col-port-port" },
      { key: "protocol", label: "Protocol", cls: "mono col-port-proto" },
      { key: "exposure", label: "Exposure", cls: "col-port-exposure" },
      {
        key: "endpoint",
        label: "ip:port",
        cls: "mono col-port-endpoint",
        render: (r) => {
          const endpoint = r.endpoint == null || r.endpoint === "" ? "" : String(r.endpoint);
          if (!endpoint) return document.createTextNode("—");
          const protocol = String(r.protocol || "").toLowerCase();
          if (protocol === "http" || protocol === "https") {
            const href = `${protocol}://${endpoint}`;
            const link = document.createElement("a");
            link.href = href;
            link.target = "_blank";
            link.rel = "noopener noreferrer";
            link.title = href;
            link.textContent = endpoint;
            return link;
          }
          const span = document.createElement("span");
          span.title = endpoint;
          span.textContent = endpoint;
          return span;
        },
      },
    ],
    searchPlaceholder: "Search worker, job, port, protocol, exposure",
    empty: "No ports yet",
    emptyBody: "Listener ports appear after jobs with ports are built and deployed.",
    emptyActions: [{ label: "Go to Deployments", href: `#/buckets/${state.bucket.id}/deployments` }],
    noun: "ports",
  });
}

function formatKVDisplay(raw) {
  const s = String(raw ?? "");
  try {
    return JSON.stringify(JSON.parse(s.trim()), null, 2);
  } catch {
    return s;
  }
}

function kvSearchText(r) {
  return `${r.namespace || ""} ${r.key || ""} ${r.value || ""} ${r.version || ""} ${r.ttl ?? ""} ${r.created_date || ""}`.toLowerCase();
}

export async function renderCatalogKV() {
  const id = state.bucket.id;
  const rows = await api(`/api/buckets/${id}/cat/kv`).catch(() => []);
  $("app").innerHTML = `
    <div class="page-head">
      <div>
        <h1>KV</h1>
        <p class="lead">Key-value entries (<span class="mono">kive cat kv</span>).</p>
      </div>
    </div>
    <div id="cat-kv-empty" class="hidden"></div>
    <div id="cat-kv-chrome" class="list-chrome">
    ${toolbarHtml({
      inputId: "cat-kv-q",
      placeholder: "Search namespace, key, value",
      reloadId: "cat-kv-reload",
    })}
    <div class="chip-row" id="cat-kv-filters" role="group" aria-label="Filter entries">
      <button type="button" class="chip" data-kv-filter="all" aria-pressed="true">All</button>
      <button type="button" class="chip" data-kv-filter="active" aria-pressed="false">Active</button>
      <button type="button" class="chip" data-kv-filter="deleted" aria-pressed="false">Deleted</button>
    </div>
    <div class="panel create-panel hidden" id="kv-detail">
      <div class="panel-head">
        <div>
          <h2 class="flush" id="kv-detail-title">Value</h2>
          <dl class="kv-meta" id="kv-detail-meta"></dl>
        </div>
        <div class="row-gap">
          <button type="button" class="btn btn-ghost btn-sm hidden" id="kv-reveal">Reveal</button>
          <button type="button" class="btn btn-ghost btn-sm" id="kv-copy">Copy</button>
          <button type="button" class="btn btn-ghost btn-sm" id="kv-detail-close">Close</button>
        </div>
      </div>
      <pre id="kv-detail-value" class="kv-value"></pre>
    </div>
    <div class="panel" id="cat-kv-table-block">
      <div class="table-scroll">
      <table class="data kv-table">
        <thead>
          <tr>
            <th class="col-kv-ns">Namespace</th>
            <th class="col-kv-key">Key</th>
            <th class="col-kv-value">Value</th>
            <th class="col-kv-deleted">Status</th>
            <th class="col-actions"><span class="sr-only">Actions</span></th>
          </tr>
        </thead>
        <tbody id="cat-kv-body"></tbody>
      </table>
      </div>
      ${pagerHtml("cat-kv")}
    </div>
    </div>
  `;

  const pager = createPager("cat-kv");
  const detail = $("kv-detail");
  const emptyHost = $("cat-kv-empty");
  const chrome = $("cat-kv-chrome");
  let cache = indexSearch(Array.isArray(rows) ? rows : [], kvSearchText);
  let viewing = null;
  let detailValue = "";
  let statusFilter = "all";

  const hideDetail = () => {
    detail.classList.add("hidden");
    viewing = null;
    detailValue = "";
    $("kv-detail-title").textContent = "Value";
    $("kv-detail-value").textContent = "";
    $("kv-detail-meta").innerHTML = "";
    $("kv-reveal").classList.add("hidden");
  };

  const showDetail = async (namespace, key, reveal = false) => {
    const q = new URLSearchParams({ namespace, key });
    if (reveal) q.set("reveal", "true");
    const entry = await api(`/api/buckets/${id}/cat/kv?${q}`);
    viewing = { namespace, key, encrypted: !!entry.encrypted };
    detailValue = entry.value == null ? "" : String(entry.value);
    $("kv-detail-title").textContent = `${entry.namespace || namespace} / ${entry.key || key}`;
    const metaRows = [
      ["Namespace", entry.namespace || "—"],
      ["Key", entry.key || "—"],
      ["Version", entry.version == null ? "—" : `v${entry.version}`],
      ["TTL", entry.ttl == null ? "—" : String(entry.ttl)],
      ["Created", entry.created_date || "—"],
      ["Encrypted", entry.encrypted ? "yes" : "no"],
    ];
    if (entry.deleted) metaRows.push(["Deleted", "yes"]);
    $("kv-detail-meta").innerHTML = metaRows
      .map(
        ([label, value]) =>
          `<div class="kv-meta-row"><dt>${esc(label)}</dt><dd class="mono">${esc(value)}</dd></div>`
      )
      .join("");
    $("kv-detail-value").textContent = formatKVDisplay(detailValue);
    $("kv-reveal").classList.toggle("hidden", !entry.encrypted || entry.revealed);
    detail.classList.remove("hidden");
    const reducedMotion = window.matchMedia?.("(prefers-reduced-motion: reduce)").matches;
    detail.scrollIntoView({ behavior: reducedMotion ? "auto" : "smooth", block: "nearest" });
  };

  const paint = () => {
    if (!cache.length) {
      emptyHost.classList.remove("hidden");
      chrome.classList.add("is-empty-hidden");
      emptyHost.innerHTML = emptyStateHtml({
        title: "No KV entries yet",
        body: "KV rows show up after jobs write keys (or after push/deploy). Open a row to view values.",
        actions: [{ label: "Go to Deployments", href: `#/buckets/${id}/deployments` }],
      });
      pager.paintControls("entries", { total: 0, page: 0, pages: 1, items: [] });
      return;
    }
    emptyHost.classList.add("hidden");
    chrome.classList.remove("is-empty-hidden");
    let list = filterIndexed(cache, $("cat-kv-q")?.value);
    if (statusFilter === "active") list = list.filter((r) => !r.deleted);
    else if (statusFilter === "deleted") list = list.filter((r) => r.deleted);
    const sliced = pager.slice(list);
    const tbody = $("cat-kv-body");
    if (!sliced.total) {
      tbody.innerHTML = `<tr><td colspan="5" class="muted">No entries match.</td></tr>`;
      pager.paintControls("entries", sliced);
      return;
    }
    tbody.innerHTML = sliced.items
      .map((r, i) => {
        const ns = r.namespace || "";
        const key = r.key || "";
        const val = r.value == null ? "" : String(r.value);
        const versionBadge =
          r.version == null ? "" : `<span class="badge">v${esc(String(r.version))}</span>`;
        const valueBody =
          val === "[encrypted]"
            ? `<span class="badge">encrypted</span>`
            : `<span class="cell-clip" title="${esc(val)}">${esc(val || "—")}</span>`;
        const statusBody = r.deleted
          ? `<span class="badge warn">deleted</span>`
          : `<span class="muted">—</span>`;
        return `<tr>
          <td class="mono col-kv-ns"><span class="cell-clip" title="${esc(ns)}">${esc(ns || "—")}</span></td>
          <td class="mono col-kv-key"><span class="cell-clip" title="${esc(key)}">${esc(key || "—")}</span></td>
          <td class="mono col-kv-value">${valueBody}</td>
          <td class="col-kv-deleted"><span class="kv-status-cell">${versionBadge}${statusBody}</span></td>
          <td class="col-actions">
            <button type="button" class="btn btn-ghost btn-sm" data-kv-view="${i}">View</button>
          </td>
        </tr>`;
      })
      .join("");
    tbody.querySelectorAll("[data-kv-view]").forEach((btn) => {
      btn.onclick = () => {
        const row = sliced.items[Number(btn.dataset.kvView)];
        if (!row) return;
        showDetail(row.namespace, row.key).catch((e) => toast(e.message, "err"));
      };
    });
    pager.paintControls("entries", sliced);
  };

  paint();
  pager.bind(paint);
  $("cat-kv-q").oninput = debounce(() => {
    pager.reset();
    paint();
  });
  $("cat-kv-filters").querySelectorAll("[data-kv-filter]").forEach((btn) => {
    btn.onclick = () => {
      statusFilter = btn.dataset.kvFilter || "all";
      $("cat-kv-filters").querySelectorAll("[data-kv-filter]").forEach((b) => {
        b.setAttribute("aria-pressed", b === btn ? "true" : "false");
      });
      pager.reset();
      paint();
    };
  });
  $("cat-kv-reload").onclick = async () => {
    try {
      cache = indexSearch(await api(`/api/buckets/${id}/cat/kv`), kvSearchText);
      if (!Array.isArray(cache)) cache = [];
      hideDetail();
      pager.reset();
      paint();
    } catch (e) {
      toast(e.message, "err");
    }
  };
  $("kv-detail-close").onclick = hideDetail;
  $("kv-copy").onclick = async () => {
    if (!detailValue) return toast("Nothing to copy");
    try {
      await navigator.clipboard.writeText(detailValue);
      toast("Copied");
    } catch {
      toast("Copy failed", "err");
    }
  };
  $("kv-reveal").onclick = () => {
    if (!viewing) return;
    showDetail(viewing.namespace, viewing.key, true).catch((e) => toast(e.message, "err"));
  };
}

export async function renderCatalogCerts() {
  await renderCatTable({
    title: "Certs",
    lead: "Certificate inventory (kive cat certs).",
    resource: "certs",
    tableClass: "certs-table",
    columns: [
      { key: "scope", label: "Scope", cls: "col-cert-scope" },
      { key: "job", label: "Job", cls: "col-cert-job" },
      { key: "worker", label: "Worker", cls: "mono col-cert-worker" },
      { key: "cert", label: "Cert", cls: "col-cert-name" },
      { key: "common_name", label: "Common name", cls: "col-cert-cn" },
      {
        key: "not_after",
        label: "Not after",
        cls: "mono col-cert-after",
        render: (r) => whenNode(r.not_after),
      },
      { key: "days_left", label: "Days left", cls: "mono col-cert-days" },
      {
        key: "days_to_renewal",
        label: "Renewal in",
        cls: "mono col-cert-renewal",
        render: (r) => {
          const d = r.days_to_renewal;
          if (d == null || d === "") return document.createTextNode("—");
          const n = Number(d);
          if (Number.isNaN(n)) return document.createTextNode(String(d));
          const st = String(r.status || "");
          let text = `${n}d`;
          let badge = "";
          if (st === "expired" || n < 0) {
            text = n < 0 ? `${n}d` : "overdue";
            badge = "warn";
          } else if (st === "expiring" || n <= 0) {
            text = "due";
            badge = "warn";
          } else if (n <= 14) {
            badge = "warn";
          }
          const span = document.createElement("span");
          if (badge) span.className = `badge ${badge}`;
          else span.title = `${n} days until renewal window`;
          span.textContent = text;
          return span;
        },
      },
      {
        key: "status",
        label: "Status",
        cls: "col-cert-status",
        render: (r) => {
          const st = String(r.status || "—");
          const badge = st === "ok" ? "ok" : st === "expiring" || st === "expired" || st === "invalid" ? "warn" : "";
          const span = document.createElement("span");
          if (badge) span.className = `badge ${badge}`;
          span.textContent = st;
          return span;
        },
      },
    ],
    searchPlaceholder: "Search job, worker, cert, status",
    empty: "No certificates yet",
    emptyBody: "Certificates appear after jobs that manage TLS material are built and deployed.",
    emptyActions: [{ label: "Go to Deployments", href: `#/buckets/${state.bucket.id}/deployments` }],
    noun: "certs",
  });
}
