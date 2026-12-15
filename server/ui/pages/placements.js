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
} from "../ui-kit.js";

export async function renderAllocations() {
  const id = state.bucket.id;
  const base = `#/buckets/${id}`;
  const rows = await api(`/api/buckets/${id}/cat/allocations`).catch(() => []);
  $("app").innerHTML = `
    <div class="page-head">
      <div>
        <h1>Placements</h1>
        <p class="lead">Placements from <span class="mono">workers.conf</span> labels plus catalog tombstones (<span class="mono">kive cat allocations</span>). Hash match: <a href="#/buckets/${esc(id)}/deployments" data-link>Deployments → Allocations</a>.</p>
      </div>
    </div>
    <div id="alloc-empty" class="hidden"></div>
    <div id="alloc-chrome" class="list-chrome">
    ${toolbarHtml({
      inputId: "alloc-q",
      placeholder: "Search allocation id, worker, job, zone",
      reloadId: "btn-alloc-reload",
    })}
    <div class="panel" id="alloc-table-block">
      <div class="table-scroll">
      <table class="data placements-table">
        <thead>
          <tr>
            <th class="col-alloc-id">Allocation ID</th>
            <th class="col-alloc-worker">Worker IP</th>
            <th class="col-alloc-zone">Zone</th>
            <th class="col-alloc-job">Job</th>
            <th class="col-alloc-disabled">Disabled</th>
            <th class="col-alloc-removed">Removed</th>
          </tr>
        </thead>
        <tbody id="alloc-body"></tbody>
      </table>
      </div>
      ${pagerHtml("alloc")}
    </div>
    </div>
  `;

  const pager = createPager("alloc");
  const indexAlloc = (list) =>
    indexSearch(list, (r) =>
      `${r.allocation_id || ""} ${r.worker_ip || ""} ${r.zone || ""} ${r.job || ""} ${r.disabled ? "1" : "0"} ${r.removed ? "1" : "0"}`.toLowerCase()
    );
  let cache = indexAlloc(rows);
  const emptyHost = $("alloc-empty");
  const chrome = $("alloc-chrome");

  const paint = () => {
    if (!cache.length) {
      emptyHost.classList.remove("hidden");
      chrome.classList.add("is-empty-hidden");
      emptyHost.innerHTML = emptyStateHtml({
        title: "No placements yet",
        body: "Placements appear when job selectors match worker labels in workers.conf. Removed rows stay until deploy and GC.",
        actions: [
          { label: "Go to Deployments", href: `${base}/deployments`, primary: true },
          { label: "Home", href: `${base}/overview` },
        ],
      });
      pager.paintControls("placements", { total: 0, page: 0, pages: 1, items: [] });
      return;
    }
    emptyHost.classList.add("hidden");
    chrome.classList.remove("is-empty-hidden");
    const list = filterIndexed(cache, $("alloc-q")?.value);
    const sliced = pager.slice(list);
    const tbody = $("alloc-body");
    if (!sliced.total) {
      tbody.innerHTML = `<tr><td colspan="6" class="muted">No placements match.</td></tr>`;
      pager.paintControls("placements", sliced);
      return;
    }
    tbody.innerHTML = sliced.items
      .map(
        (r) => {
          const allocID = r.allocation_id || "—";
          const worker = r.worker_ip || "—";
          const zone = r.zone || "—";
          const job = r.job || "—";
          return `<tr>
        <td class="mono col-alloc-id"><span class="cell-clip" title="${esc(allocID === "—" ? "" : allocID)}">${esc(allocID)}</span></td>
        <td class="mono col-alloc-worker"><span class="cell-clip" title="${esc(worker === "—" ? "" : worker)}">${esc(worker)}</span></td>
        <td class="col-alloc-zone"><span class="cell-clip" title="${esc(zone === "—" ? "" : zone)}">${esc(zone)}</span></td>
        <td class="col-alloc-job"><span class="cell-clip" title="${esc(job === "—" ? "" : job)}"><strong>${esc(job)}</strong></span></td>
        <td class="mono col-alloc-disabled">${r.disabled ? "1" : "0"}</td>
        <td class="mono col-alloc-removed">${r.removed ? "1" : "0"}</td></tr>`;
        }
      )
      .join("");
    pager.paintControls("placements", sliced);
  };

  paint();
  pager.bind(paint);

  const reload = async () => {
    cache = indexAlloc(await api(`/api/buckets/${id}/cat/allocations`));
    pager.reset();
    paint();
  };
  $("btn-alloc-reload").onclick = () => reload().catch((e) => toast(e.message, "err"));
  $("alloc-q").oninput = debounce(() => {
    pager.reset();
    paint();
  });
}
