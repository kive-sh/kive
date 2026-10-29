// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { api } from "../api.js";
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

function splitResourceDisplay(value) {
  const text = String(value || "—");
  const match = text.match(/^(.*?)\s+\(([^()]*)\)$/);
  if (!match) return { value: text, source: "" };
  return { value: match[1], source: match[2] };
}

export async function renderJobs() {
  const id = state.bucket.id;
  const base = `#/buckets/${id}`;
  const jobsRaw = await api(`/api/buckets/${id}/cat/jobs`).catch(() => []);
  const jobs = Array.isArray(jobsRaw) ? jobsRaw : [];

  $("app").innerHTML = `
    <div class="page-head">
      <div>
        <h1>Jobs</h1>
        <p class="lead">Jobs from <span class="mono">workspace/jobs</span> (<span class="mono">kive cat jobs</span>). Managed by <span class="mono">kive push</span>.</p>
      </div>
    </div>

    <div id="jobs-empty" class="hidden"></div>
    <div id="jobs-chrome" class="list-chrome">
    ${toolbarHtml({
      inputId: "jobs-q",
      placeholder: "Search job, version, selectors",
      reloadId: "btn-jobs-reload",
    })}
    <div class="panel" id="jobs-table-block">
      <div class="table-scroll">
      <table class="data jobs-table">
        <thead>
          <tr>
            <th class="col-job-name">Job</th>
            <th class="col-job-version">Version</th>
            <th class="col-job-provenance">Provenance</th>
            <th class="col-job-disabled">Disabled</th>
            <th class="col-job-order">Deploy order</th>
            <th class="col-job-cpu">CPU</th>
            <th class="col-job-mem">Memory</th>
          </tr>
        </thead>
        <tbody id="job-list"></tbody>
      </table>
      </div>
      ${pagerHtml("jobs")}
    </div>
    </div>
  `;

  const pager = createPager("jobs");
  let cache = Array.isArray(jobs) ? jobs : [];
  const emptyHost = $("jobs-empty");
  const chrome = $("jobs-chrome");

  const filtered = () => {
    const q = ($("jobs-q")?.value || "").trim().toLowerCase();
    let list = cache;
    if (q) {
      list = list.filter((j) => {
        const name = j.name || j;
        const hay = `${name} ${j.version ?? ""} ${j.signature ?? ""} ${j.signer ?? ""} ${j.disabled ?? ""} ${j.deployment_order ?? ""} ${j.deployment_priority ?? ""} ${j.deployment_seq ?? ""} ${j.cpu || ""} ${j.memory || ""} ${j.selectors || ""}`.toLowerCase();
        return hay.includes(q);
      });
    }
    return list;
  };

  const paint = () => {
    if (!cache.length) {
      emptyHost.classList.remove("hidden");
      chrome.classList.add("is-empty-hidden");
      emptyHost.innerHTML = emptyStateHtml({
        title: "No jobs yet",
        body: `Add a job under <span class="mono">workspace/jobs</span>. The list updates from the manifest without a build. Deploy still needs Build.`,
        actions: [
          { label: "Go to Home", href: `${base}/overview`, primary: true },
          { label: "Workers", href: `${base}/workers` },
        ],
      });
      pager.paintControls("jobs", { total: 0, page: 0, pages: 1, items: [] });
      return;
    }
    emptyHost.classList.add("hidden");
    chrome.classList.remove("is-empty-hidden");
    const list = $("job-list");
    const matched = filtered();
    const sliced = pager.slice(matched);
    if (!sliced.total) {
      list.innerHTML = `<tr><td colspan="7" class="muted">No jobs match.</td></tr>`;
      pager.paintControls("jobs", sliced);
      return;
    }
    list.innerHTML = "";
    for (const j of sliced.items) {
      const name = j.name || j;
      const version = j.version ?? "—";
      const signatureStatus = j.signature || "unsigned";
      const signature = signatureStatus === "signed"
        ? "Signed"
        : signatureStatus === "invalid"
          ? "Invalid"
          : "Unsigned";
      const signer = j.signer || "—";
      const cpu = j.cpu || "—";
      const memory = j.memory || "—";
      const cpuDisplay = splitResourceDisplay(cpu);
      const memoryDisplay = splitResourceDisplay(memory);
      const selectors = j.selectors || "—";
      const selectorsHtml = selectors === "—"
        ? ""
        : `<span class="job-selectors-sub cell-clip" title="${esc(selectors)}">${esc(selectors)}</span>`;
      const signerHtml = signature === "Signed" && signer !== "—"
        ? `<span class="job-signer cell-clip" title="${esc(signer)}">${esc(signer)}</span>`
        : "";
      const tr = document.createElement("tr");
      tr.innerHTML = `
        <td class="col-job-name"><span class="cell-clip" title="${esc(name)}"><strong>${esc(name)}</strong></span>${selectorsHtml}</td>
        <td class="mono col-job-version"><span class="cell-clip" title="${esc(String(version === "—" ? "" : version))}">${esc(version)}</span></td>
        <td class="col-job-provenance"><span class="badge ${signature === "Signed" ? "ok" : "warn"}">${esc(signature)}</span>${signerHtml}</td>
        <td class="mono col-job-disabled">${esc(j.disabled ?? 0)}</td>
        <td class="mono col-job-order">${esc(`${j.deployment_order ?? 0} (${j.deployment_priority ?? 0}, ${j.deployment_seq ?? 0})`)}</td>
        <td class="mono col-job-cpu"><span class="cell-clip" title="${esc(cpu === "—" ? "" : cpu)}">${esc(cpuDisplay.value)}</span>${cpuDisplay.source ? `<span class="job-resource-source cell-clip">${esc(cpuDisplay.source)}</span>` : ""}</td>
        <td class="mono col-job-mem"><span class="cell-clip" title="${esc(memory === "—" ? "" : memory)}">${esc(memoryDisplay.value)}</span>${memoryDisplay.source ? `<span class="job-resource-source cell-clip">${esc(memoryDisplay.source)}</span>` : ""}</td>`;
      list.appendChild(tr);
    }
    pager.paintControls("jobs", sliced);
  };

  paint();
  pager.bind(paint);

  const reload = async () => {
    cache = await api(`/api/buckets/${id}/cat/jobs`).catch(() => []);
    if (!Array.isArray(cache)) cache = [];
    pager.reset();
    paint();
  };
  $("btn-jobs-reload").onclick = () => reload().catch((e) => toast(e.message, "err"));
  $("jobs-q").oninput = () => {
    pager.reset();
    paint();
  };
}
