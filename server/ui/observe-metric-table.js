// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { esc } from "./ui-kit.js";
import { setLiveText, updateProgress } from "./observe-live.js";
import { formatNetSpeed, formatUptime } from "./prom.js";

/**
 * @param {{ key: string, label: string, sortable?: boolean }[]} columns
 * @param {{ instance: string, hostname?: string, ip?: string, os?: string, href: string, search?: string }[]} rows
 */
export function metricTableHtml({ columns, rows, tableId = "obsMetricTable", emptyLabel = "No targets" }) {
  const head = columns
    .map((c) => {
      const colClass = `col-obs-${esc(c.key)}`;
      if (c.sortable) {
        return `<th class="sortable ${colClass}" data-key="${esc(c.key)}" scope="col">${esc(c.label)}<span class="sort-arrow" aria-hidden="true"></span></th>`;
      }
      return `<th class="${colClass}" scope="col">${esc(c.label)}</th>`;
    })
    .join("");

  const body =
    rows.length === 0
      ? `<tr><td colspan="${columns.length}" class="muted">${esc(emptyLabel)}</td></tr>`
      : rows
          .map((r) => {
            const name = esc(r.hostname || r.instance);
            const search = esc((r.search || `${r.hostname || ""} ${r.instance} ${r.ip || ""} ${r.os || ""}`).toLowerCase());
            return `<tr class="obs-metric-row" data-instance="${esc(r.instance)}" data-search="${search}" tabindex="0">
              <td class="col-obs-name"><a class="obs-metric-name" data-link href="${esc(r.href)}" title="${name}">${name}</a></td>
              <td class="col-obs-status">
                <span class="obs-status">
                  <span class="obs-status-dot" aria-hidden="true"></span>
                  <span class="obs-status-text muted">…</span>
                  <span class="obs-uptime-text muted"></span>
                </span>
              </td>
              <td class="mono col-obs-ip cell-ip">${esc(r.ip || "—")}</td>
              <td class="col-obs-cpu metric-cpu"></td>
              <td class="col-obs-mem metric-mem"></td>
              <td class="col-obs-net obs-net">
                <span>↓ <span class="val-rx muted">…</span></span>
                <span class="obs-net-sep" aria-hidden="true">·</span>
                <span>↑ <span class="val-tx muted">…</span></span>
              </td>
              <td class="muted col-obs-os cell-os" title="${esc(r.os || "")}">${esc(r.os || "—")}</td>
            </tr>`;
          })
          .join("");

  return `
    <div class="table-scroll">
      <table class="data obs-metric-table" id="${esc(tableId)}">
        <thead><tr>${head}</tr></thead>
        <tbody>${body}</tbody>
      </table>
    </div>`;
}

/**
 * Bind search, sort, row click, and expose updateRows(metricsByInstance).
 */
export function bindMetricTable(root, { onNavigate } = {}) {
  const table = root.querySelector(".obs-metric-table");
  if (!table) return { updateRows() {}, applyFilter() {} };
  const tbody = table.querySelector("tbody");
  const rows = Array.from(table.querySelectorAll(".obs-metric-row"));
  const searchInput = root.querySelector("[data-obs-search]");
  const shownCount = root.querySelector("[data-obs-shown-count]");

  const applyFilter = () => {
    const q = (searchInput?.value || "").trim().toLowerCase();
    let visible = 0;
    rows.forEach((r) => {
      const match = !q || (r.dataset.search || "").includes(q);
      r.classList.toggle("hidden", !match);
      if (match) visible++;
    });
    if (shownCount) {
      shownCount.textContent = q ? `${visible} of ${rows.length} shown` : "";
    }
  };
  searchInput?.addEventListener("input", applyFilter);

  const ipToNum = (ip) =>
    (ip || "").split(".").reduce((acc, oct) => acc * 256 + (parseInt(oct, 10) || 0), 0);
  const num = (v) => {
    const n = Number(v);
    return isFinite(n) ? n : -1;
  };

  const getVal = (row, key) => {
    switch (key) {
      case "name":
        return (row.querySelector(".obs-metric-name")?.textContent || "").trim().toLowerCase();
      case "ip":
        return ipToNum(row.querySelector(".cell-ip")?.textContent.trim());
      case "os":
        return (row.querySelector(".cell-os")?.textContent || "").trim().toLowerCase();
      case "status":
        return num(row.dataset.up) * 1e12 + num(row.dataset.uptime);
      case "cpu":
        return num(row.dataset.cpu);
      case "mem":
        return num(row.dataset.mem);
      case "net":
        return num(row.dataset.net);
      default:
        return 0;
    }
  };

  const textKeys = new Set(["name", "os"]);
  let sort = { key: null, dir: 1 };

  const applySort = () => {
    if (!sort.key || !tbody) return;
    const sorted = rows.slice().sort((a, b) => {
      const va = getVal(a, sort.key);
      const vb = getVal(b, sort.key);
      if (typeof va === "string") return va.localeCompare(vb) * sort.dir;
      return (va - vb) * sort.dir;
    });
    sorted.forEach((r) => tbody.appendChild(r));
  };

  const updateIndicators = () => {
    table.querySelectorAll("th.sortable").forEach((th) => {
      const active = th.dataset.key === sort.key;
      th.classList.toggle("sorted", active);
      const arrow = th.querySelector(".sort-arrow");
      if (arrow) arrow.textContent = active ? (sort.dir === 1 ? "▲" : "▼") : "";
    });
  };

  table.querySelectorAll("th.sortable").forEach((th) => {
    th.addEventListener("click", () => {
      const key = th.dataset.key;
      if (sort.key === key) sort.dir *= -1;
      else sort = { key, dir: textKeys.has(key) ? 1 : -1 };
      updateIndicators();
      applySort();
    });
  });

  rows.forEach((r) => {
    const go = () => {
      const link = r.querySelector(".obs-metric-name");
      if (link && typeof onNavigate === "function") onNavigate(link.getAttribute("href"));
      else if (link) location.hash = link.getAttribute("href").replace(/^#/, "#");
    };
    r.addEventListener("click", (e) => {
      if (e.target.closest("a")) return;
      go();
    });
    r.addEventListener("keydown", (e) => {
      if (e.key === "Enter" || e.key === " ") {
        e.preventDefault();
        go();
      }
    });
  });

  /**
   * @param {{
   *   up: Record<string, number|null>,
   *   cpu: Record<string, number|null>,
   *   mem: Record<string, number|null>,
   *   rx: Record<string, number|null>,
   *   tx: Record<string, number|null>,
   *   uptime: Record<string, number|null>,
   * }} maps
   */
  const updateRows = (maps) => {
    let upCount = 0;
    let cpuSum = 0;
    let cpuN = 0;
    let memSum = 0;
    let memN = 0;
    let rxSum = 0;
    let txSum = 0;

    rows.forEach((row) => {
      const inst = row.getAttribute("data-instance");
      const isUp = maps.up[inst] === 1;
      if (isUp) upCount++;
      row.classList.toggle("is-down", !isUp);

      const dot = row.querySelector(".obs-status-dot");
      const statusText = row.querySelector(".obs-status-text");
      const uptimeText = row.querySelector(".obs-uptime-text");
      if (dot) dot.className = `obs-status-dot ${isUp ? "up" : "down"}`;
      setLiveText(statusText, isUp ? "up" : "down");
      statusText?.classList.toggle("muted", !isUp);
      setLiveText(uptimeText, maps.uptime[inst] != null ? ` · ${formatUptime(maps.uptime[inst])}` : "");

      updateProgress(row.querySelector(".metric-cpu"), maps.cpu[inst]);
      updateProgress(row.querySelector(".metric-mem"), maps.mem[inst]);

      const rxVal = maps.rx[inst] || 0;
      const txVal = maps.tx[inst] || 0;
      const rxEl = row.querySelector(".val-rx");
      const txEl = row.querySelector(".val-tx");
      setLiveText(rxEl, formatNetSpeed(rxVal));
      setLiveText(txEl, formatNetSpeed(txVal));
      rxEl?.classList.remove("muted");
      txEl?.classList.remove("muted");

      row.dataset.up = isUp ? "1" : "0";
      row.dataset.uptime = maps.uptime[inst] != null ? String(maps.uptime[inst]) : "-1";
      row.dataset.cpu = isFinite(maps.cpu[inst]) ? String(maps.cpu[inst]) : "-1";
      row.dataset.mem = isFinite(maps.mem[inst]) ? String(maps.mem[inst]) : "-1";
      row.dataset.net = String(rxVal + txVal);

      if (isUp && isFinite(maps.cpu[inst])) {
        cpuSum += maps.cpu[inst];
        cpuN++;
      }
      if (isUp && isFinite(maps.mem[inst])) {
        memSum += maps.mem[inst];
        memN++;
      }
      rxSum += rxVal;
      txSum += txVal;
    });

    applySort();
    return {
      upCount,
      total: rows.length,
      avgCpu: cpuN ? cpuSum / cpuN : null,
      avgMem: memN ? memSum / memN : null,
      rxSum,
      txSum,
    };
  };

  return { updateRows, applyFilter, rowCount: rows.length };
}
