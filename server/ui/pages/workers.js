// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { api } from "../api.js";
import { runAction } from "../run-action.js";
import { state } from "../state.js";
import {
  $,
  createPager,
  emptyStateHtml,
  esc,
  pagerHtml,
  toast,
  toolbarHtml,
} from "../ui-kit.js";

function workerActionsMenu(host = "") {
  const hostAttr = host ? ` data-worker-host="${esc(host)}"` : "";
  const label = host ? "Actions" : "Worker Actions";
  const btnClass = host ? "btn btn-sm" : "btn btn-ghost";
  return `<span class="btn-menu">
    <button type="button" class="${btnClass}" data-worker-actions-menu aria-expanded="false" aria-haspopup="menu">${label} ▾</button>
    <div class="btn-split-menu hidden" role="menu">
      <button type="button" role="menuitem" data-worker-probe="uptime"${hostAttr}>Uptime</button>
      <button type="button" role="menuitem" data-worker-probe="sysstat"${hostAttr}>Sysstat</button>
      <button type="button" role="menuitem" data-worker-probe="facts"${hostAttr}>Facts</button>
      <button type="button" role="menuitem" data-worker-probe="setup"${hostAttr}>Setup</button>
      <button type="button" role="menuitem" data-worker-probe="trust"${hostAttr}>Trust</button>
      <button type="button" role="menuitem" data-worker-probe="trust" data-worker-trust-force${hostAttr}>Trust (force)</button>
    </div>
  </span>`;
}

export async function renderWorkers() {
  const id = state.bucket.id;
  const base = `#/buckets/${id}`;
  const workers = await api(`/api/buckets/${id}/cat/workers`).catch(() => []);
  let cache = Array.isArray(workers) ? workers : [];

  $("app").innerHTML = `
    <div class="page-head">
      <div>
        <h1>Workers</h1>
        <p class="lead">Hosts from <span class="mono">workspace/workers.conf</span>. Probe workers and trust host keys.</p>
      </div>
      <div class="row-gap" id="workers-head-actions">
        ${workerActionsMenu()}
      </div>
    </div>
    <div id="workers-empty" class="hidden"></div>
    <div id="workers-chrome" class="list-chrome">
    ${toolbarHtml({
      inputId: "workers-q",
      placeholder: "Search worker_id, IP, zone, labels, memory, cpu",
      reloadId: "btn-workers-reload",
    })}
    <div class="panel" id="workers-table-block">
      <div class="table-scroll">
      <table class="data workers-table">
        <thead><tr>
          <th class="col-worker-id">ID</th>
          <th class="col-worker-host">IP</th>
          <th class="col-worker-zone">Zone</th>
          <th class="col-worker-pos">Pos</th>
          <th class="col-worker-mem">Memory</th>
          <th class="col-worker-cpu">CPU</th>
          <th class="col-worker-labels">Labels</th>
          <th class="col-actions"><span class="sr-only">Actions</span></th>
        </tr></thead>
        <tbody id="w-body"></tbody>
      </table>
      </div>
      ${pagerHtml("workers")}
    </div>
    </div>
  `;

  const pager = createPager("workers");
  const emptyHost = $("workers-empty");
  const chrome = $("workers-chrome");
  const headActions = $("workers-head-actions");

  const filtered = () => {
    const q = ($("workers-q")?.value || "").trim().toLowerCase();
    let list = cache;
    if (q) {
      list = list.filter((w) => {
        const hay = `${w.worker_id || ""} ${w.worker_ip || ""} ${w.tags?.zone || ""} ${(w.labels || []).join(" ")} ${w.memory || ""} ${w.cpu || ""} ${w.position ?? ""}`.toLowerCase();
        return hay.includes(q);
      });
    }
    return list;
  };

  const paint = () => {
    if (!cache.length) {
      emptyHost.classList.remove("hidden");
      chrome.classList.add("is-empty-hidden");
      if (headActions) headActions.classList.add("hidden");
      emptyHost.innerHTML = emptyStateHtml({
        title: "No workers yet",
        body: `Add hosts in <span class="mono">workspace/workers.conf</span> (or the editor). They show up here without a build.`,
        actions: [
          { label: "Go to Home", href: `${base}/overview`, primary: true },
          { label: "Jobs", href: `${base}/jobs` },
        ],
      });
      pager.paintControls("workers", { total: 0, page: 0, pages: 1, items: [] });
      return;
    }
    emptyHost.classList.add("hidden");
    chrome.classList.remove("is-empty-hidden");
    if (headActions) headActions.classList.remove("hidden");
    const tbody = $("w-body");
    const matched = filtered();
    const sliced = pager.slice(matched);
    if (!sliced.total) {
      tbody.innerHTML = `<tr><td colspan="8" class="muted">No workers match.</td></tr>`;
      pager.paintControls("workers", sliced);
      return;
    }
    tbody.innerHTML = "";
    const trim = (s, n) => {
      const text = s == null ? "" : String(s);
      if (!text) return "—";
      if (text.length <= n) return text;
      return `${text.slice(0, n)}…`;
    };
    for (const w of sliced.items) {
      const labelsFull = (w.labels || []).join(", ");
      const workerID = w.worker_id || "";
      const host = w.worker_ip || "";
      const zone = w.tags?.zone || "";
      const position = w.position == null ? "" : String(w.position);
      const memory = w.memory || "";
      const cpu = w.cpu || "";
      const tr = document.createElement("tr");
      tr.innerHTML = `<td class="mono col-worker-id" title="${esc(workerID)}"><span class="cell-clip">${esc(trim(workerID, 8))}</span></td>
        <td class="mono col-worker-host" title="${esc(host)}"><span class="cell-clip">${esc(trim(host, 18))}</span></td>
        <td class="col-worker-zone" title="${esc(zone)}"><span class="cell-clip">${esc(trim(zone, 8))}</span></td>
        <td class="col-worker-pos" title="${esc(position)}"><span class="cell-clip">${esc(trim(position, 4))}</span></td>
        <td class="col-worker-mem" title="${esc(memory)}"><span class="cell-clip">${esc(trim(memory, 12))}</span></td>
        <td class="col-worker-cpu" title="${esc(cpu)}"><span class="cell-clip">${esc(trim(cpu, 12))}</span></td>
        <td class="col-worker-labels" title="${esc(labelsFull)}"><span class="cell-clip cell-labels">${esc(labelsFull || "—")}</span></td>
        <td class="col-actions">
          ${workerActionsMenu(host)}
        </td>`;
      tbody.appendChild(tr);
    }
    pager.paintControls("workers", sliced);
  };

  paint();
  pager.bind(paint);

  const reload = async () => {
    cache = await api(`/api/buckets/${id}/cat/workers`).catch(() => []);
    if (!Array.isArray(cache)) cache = [];
    pager.reset();
    paint();
  };
  $("btn-workers-reload").onclick = () => reload().catch((e) => toast(e.message, "err"));
  $("workers-q").oninput = () => {
    pager.reset();
    paint();
  };

  if (!state.workerActionsBound) {
    state.workerActionsBound = true;
    $("app").addEventListener("click", async (ev) => {
      const item = ev.target.closest("[data-worker-probe]");
      if (!item) return;

      const kind = item.dataset.workerProbe;
      const host = (item.dataset.workerHost || "").trim();
      const forceTrust = item.hasAttribute("data-worker-trust-force");
      const bucketId = state.bucket?.id;
      if (!bucketId) return;
      try {
        if (kind === "setup") {
          const scope = host || "all workers";
          if (!confirm(`Run worker setup on ${scope}? This pins host keys for unpinned workers, installs missing tools, and applies the host profile as root.`)) {
            return;
          }
        }
        if (kind === "trust") {
          if (forceTrust) {
            const scope = host || "all workers";
            if (!confirm(`Force re-trust ${scope}? Replaces pinned host keys.`)) {
              return;
            }
          }
          const body = host ? { workers: host } : {};
          if (forceTrust) body.force = true;
          await runAction({
            bucketId,
            label: forceTrust ? "Force trust" : "Trust",
            startedMessage: host
              ? forceTrust
                ? `Force trust ${host} started`
                : `Trust ${host} started`
              : forceTrust
                ? "Force trust started"
                : "Trust started",
            request: () =>
              api(`/api/buckets/${bucketId}/workers/trust`, {
                method: "POST",
                body: JSON.stringify(body),
              }),
          });
          return;
        }
        const body = host ? { workers: host } : {};
        await runAction({
          bucketId,
          label: kind,
          startedMessage: host ? `${kind} ${host} started` : `${kind} started`,
          request: () =>
            api(`/api/buckets/${bucketId}/workers/${kind}`, {
              method: "POST",
              body: JSON.stringify(body),
            }),
        });
      } catch {
        /* reported by runAction */
      }
    });
  }
}
