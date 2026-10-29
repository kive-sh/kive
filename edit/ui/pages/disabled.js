// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { api } from "../api.js";
import { bindDisclosure } from "../components/disclosure.js";
import { $, emptyStateHtml, esc, toast } from "../kit.js";
import { setLeaveGuard } from "../leave-guard.js";
import { bindPreview, withPreviewTabs } from "../preview.js";

function normalizeState(raw) {
  const jobs = {};
  const src = raw?.jobs && typeof raw.jobs === "object" ? raw.jobs : {};
  Object.entries(src).forEach(([name, entry]) => {
    if (!name) return;
    const allocs = Array.isArray(entry?.allocations)
      ? entry.allocations.map((a) => String(a || "").trim()).filter(Boolean)
      : [];
    jobs[name] = allocs;
  });
  const workers = Array.isArray(raw?.workers)
    ? raw.workers.map((w) => String(w || "").trim()).filter(Boolean)
    : [];
  return { jobs, workers };
}

function parseHosts(text) {
  return String(text || "")
    .split(/[,;\s]+/)
    .map((s) => s.trim())
    .filter(Boolean);
}

export async function renderDisabled() {
  const [disabledRaw, jobsRaw, workersRaw] = await Promise.all([
    api("/api/disabled-conf").catch(() => ({})),
    api("/api/jobs").catch(() => []),
    api("/api/workers").catch(() => []),
  ]);

  let state = normalizeState(disabledRaw);
  const jobNames = (Array.isArray(jobsRaw) ? jobsRaw : [])
    .map((j) => (typeof j === "string" ? j : j?.name))
    .filter(Boolean)
    .sort();
  const hostOptions = (Array.isArray(workersRaw) ? workersRaw : [])
    .map((w) => w?.host)
    .filter(Boolean)
    .sort();

  const paint = () => {
    const jobEntries = Object.keys(state.jobs).sort();
    const isEmpty = jobEntries.length === 0 && state.workers.length === 0;

    const jobsList = jobEntries.length
      ? `<ul class="guide-list" id="disabled-jobs-list">
        ${jobEntries
          .map((name) => {
            const allocs = state.jobs[name] || [];
            const scope =
              allocs.length === 0
                ? `<span class="muted">All workers</span>`
                : `<span class="mono">${esc(allocs.join(", "))}</span>`;
            return `<li class="guide-row">
              <div class="guide-row-main">
                <strong class="mono">${esc(name)}</strong>
                ${scope}
              </div>
              <button type="button" class="btn btn-ghost btn-sm" data-remove-job="${esc(name)}">Remove</button>
            </li>`;
          })
          .join("")}
      </ul>`
      : `<p class="muted flush">No jobs disabled.</p>`;

    const workersList = state.workers.length
      ? `<ul class="guide-list" id="disabled-workers-list">
        ${state.workers
          .map(
            (host) => `<li class="guide-row">
              <div class="guide-row-main"><span class="mono">${esc(host)}</span></div>
              <button type="button" class="btn btn-ghost btn-sm" data-remove-worker="${esc(host)}">Remove</button>
            </li>`
          )
          .join("")}
      </ul>`
      : `<p class="muted flush">No workers drained.</p>`;

    const jobSelectOpts = [
      `<option value="">Select a job</option>`,
      ...jobNames.map((n) => `<option value="${esc(n)}">${esc(n)}</option>`),
    ].join("");
    const hostSelectOpts = [
      `<option value="">Select a worker</option>`,
      ...hostOptions.map((h) => `<option value="${esc(h)}">${esc(h)}</option>`),
    ].join("");

    $("app").innerHTML = `
      <div class="page-head">
        <div>
          <h1>Disable</h1>
          <p class="lead">Drain jobs or workers without deleting them. Validate after save.</p>
        </div>
        <div class="row-gap">
          <button type="button" class="btn btn-ghost" id="btn-show-add-job">Add job</button>
          <button type="button" class="btn btn-ghost" id="btn-show-add-worker">Add worker</button>
          <button type="button" class="btn btn-primary" id="btn-save-disabled">Save</button>
        </div>
      </div>

      <div class="panel create-panel hidden" id="add-job-panel">
        <div class="panel-head">
          <div class="panel-head-stack">
            <h2 class="flush">Disable job</h2>
            <p class="muted flush">Entire job, or only on selected workers.</p>
          </div>
          <button type="button" class="btn btn-ghost btn-sm" id="btn-cancel-add-job">Close</button>
        </div>
        <div class="form-stack">
          <label class="field">Job
            <select id="dj-name">${jobSelectOpts}</select>
          </label>
          <label class="field">Scope
            <select id="dj-scope">
              <option value="all">Entire job (all workers)</option>
              <option value="hosts">Specific workers</option>
            </select>
          </label>
          <label class="field hidden" id="dj-hosts-field">Workers <span class="muted">comma-separated IPs</span>
            <input id="dj-hosts" class="mono" list="dj-hosts-list" placeholder="10.0.0.2, 10.0.0.3" autocomplete="off" />
            <datalist id="dj-hosts-list">
              ${hostOptions.map((h) => `<option value="${esc(h)}"></option>`).join("")}
            </datalist>
          </label>
          <div class="form-actions">
            <button type="button" class="btn btn-primary" id="btn-add-job">Add</button>
          </div>
        </div>
      </div>

      <div class="panel create-panel hidden" id="add-worker-panel">
        <div class="panel-head">
          <div class="panel-head-stack">
            <h2 class="flush">Drain worker</h2>
            <p class="muted flush">Disable every job on this worker.</p>
          </div>
          <button type="button" class="btn btn-ghost btn-sm" id="btn-cancel-add-worker">Close</button>
        </div>
        <div class="form-stack">
          <label class="field">Worker
            <select id="dw-pick">${hostSelectOpts}</select>
          </label>
          <label class="field">Or type IP / DNS
            <input id="dw-host" class="mono" placeholder="10.0.0.3" autocomplete="off" />
          </label>
          <div class="form-actions">
            <button type="button" class="btn btn-primary" id="btn-add-worker">Add</button>
          </div>
        </div>
      </div>

      ${withPreviewTabs({
        id: "preview",
        editHtml: isEmpty
          ? emptyStateHtml({
              title: "Nothing disabled",
              body: "Drain a job or worker for maintenance. Changes apply after Validate.",
            })
          : `
          <div class="form-stack">
            <div>
              <h2 class="flush">Jobs</h2>
              <p class="muted flush">Whole job, or only on listed workers.</p>
            </div>
            ${jobsList}
          </div>
          <div class="form-stack mt-3">
            <div>
              <h2 class="flush">Workers</h2>
              <p class="muted flush">Every job on these workers.</p>
            </div>
            ${workersList}
          </div>`,
      })}
    `;

    bindInteractions();
    snapshot = fingerprint();
    preview?.refresh();
  };

  const payload = () => {
    const jobs = {};
    Object.keys(state.jobs)
      .sort()
      .forEach((name) => {
        jobs[name] = { allocations: [...(state.jobs[name] || [])] };
      });
    return {
      jobs,
      workers: [...state.workers].sort(),
    };
  };

  const fingerprint = () => JSON.stringify(payload());
  let snapshot = fingerprint();
  /** @type {{ refresh: () => void } | null} */
  let preview = null;

  const saveDisabled = async () => {
    await api("/api/disabled-conf", {
      method: "PUT",
      body: JSON.stringify(payload()),
    });
    snapshot = fingerprint();
    toast("disabled.conf saved");
    preview?.refresh();
  };

  /** @type {(which: string | null) => void} */
  let showPanel = () => {};

  const bindInteractions = () => {
    setLeaveGuard({
      isDirty: () => fingerprint() !== snapshot,
      save: saveDisabled,
    });

    preview = bindPreview({
      kind: "disabled",
      buildPayload: payload,
    });

    const disclosure = bindDisclosure({
      panels: {
        job: "add-job-panel",
        worker: "add-worker-panel",
      },
      openTriggers: [
        { id: "btn-show-add-job", panel: "job" },
        { id: "btn-show-add-worker", panel: "worker" },
      ],
      closeIds: ["btn-cancel-add-job", "btn-cancel-add-worker"],
    });
    showPanel = disclosure.show;

    const scope = $("dj-scope");
    const hostsField = $("dj-hosts-field");
    const syncScope = () => {
      if (!hostsField || !scope) return;
      hostsField.classList.toggle("hidden", scope.value !== "hosts");
    };
    scope?.addEventListener("change", syncScope);
    syncScope();

    $("btn-add-job")?.addEventListener("click", () => {
      const name = ($("dj-name")?.value || "").trim();
      if (!name) return toast("Select a job");
      const entire = ($("dj-scope")?.value || "all") === "all";
      const hosts = entire ? [] : parseHosts($("dj-hosts")?.value);
      if (!entire && hosts.length === 0) return toast("Enter at least one worker");
      state.jobs[name] = hosts;
      showPanel(null);
      paint();
    });

    $("btn-add-worker")?.addEventListener("click", () => {
      const host = (($("dw-host")?.value || "").trim() || ($("dw-pick")?.value || "").trim());
      if (!host) return toast("Select or type a worker");
      if (!state.workers.includes(host)) state.workers.push(host);
      state.workers.sort();
      showPanel(null);
      paint();
    });

    $("app").querySelectorAll("[data-remove-job]").forEach((btn) => {
      btn.addEventListener("click", () => {
        const name = btn.getAttribute("data-remove-job");
        if (!name) return;
        delete state.jobs[name];
        paint();
      });
    });

    $("app").querySelectorAll("[data-remove-worker]").forEach((btn) => {
      btn.addEventListener("click", () => {
        const host = btn.getAttribute("data-remove-worker");
        if (!host) return;
        state.workers = state.workers.filter((w) => w !== host);
        paint();
      });
    });

    $("btn-save-disabled")?.addEventListener("click", async () => {
      try {
        await saveDisabled();
      } catch (e) {
        toast(e.message, "err");
      }
    });
  };

  paint();
}
