// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { api } from "../api.js";
import { bindDisclosure } from "../components/disclosure.js";
import { bindDropzone } from "../components/dropzone.js";
import { bindKvEditor, kvRowHtml } from "../components/kv-editor.js";
import { $, emptyStateHtml, esc, toast } from "../kit.js";
import { confirmLeave, setLeaveGuard } from "../leave-guard.js";
import { bindPreview, withPreviewTabs } from "../preview.js";
import { navigate } from "../shell.js";

export async function renderJobs() {
  const jobsRaw = await api("/api/jobs").catch(() => []);
  const jobs = Array.isArray(jobsRaw) ? jobsRaw : [];

  $("app").innerHTML = `
    <div class="page-head">
      <div>
        <h1>Jobs</h1>
        <p class="lead">Import kits and size each job.</p>
      </div>
      <div class="row-gap">
        <button type="button" class="btn btn-ghost" id="btn-show-import">Import</button>
      </div>
    </div>

    <div class="panel create-panel hidden" id="import-panel">
      <div class="panel-head">
        <div class="panel-head-stack">
          <h2 class="flush">Import kit</h2>
          <p class="muted flush">One kit zip becomes a named job in this bucket.</p>
        </div>
        <button type="button" class="btn btn-ghost btn-sm" id="btn-cancel-import">Close</button>
      </div>
      <div class="import-kit-fields">
        <label class="ssh-dropzone" id="import-dropzone" for="import-file">
          <input type="file" id="import-file" class="sr-only" accept=".zip,application/zip" />
          <span class="ssh-dropzone-title">Drop kit zip here</span>
          <span class="ssh-dropzone-hint">or click to browse · must include job.conf</span>
          <span class="ssh-dropzone-file muted hidden" id="import-file-name"></span>
        </label>
        <div class="form-stack">
          <label class="field">Job name
            <input id="import-name" class="mono" autocomplete="off" placeholder="my_job" />
          </label>
        </div>
        <div class="form-actions form-actions-stack">
          <label class="check-label">
            <input type="checkbox" id="import-replace" />
            <span>Replace if it already exists</span>
          </label>
          <button type="button" class="btn btn-primary" id="btn-import">Import</button>
        </div>
      </div>
    </div>

    ${
      jobs.length
        ? `<div class="panel">
      <div class="table-scroll">
        <table class="data">
          <thead>
            <tr>
              <th>Job</th>
              <th>Version</th>
              <th>Selectors</th>
              <th>Memory</th>
              <th>CPU</th>
              <th>Signature</th>
              <th></th>
            </tr>
          </thead>
          <tbody id="jobs-body"></tbody>
        </table>
      </div>
    </div>`
        : emptyStateHtml({
            title: "No jobs yet",
            body: "Import a kit zip and give the job a name.",
            actions: [{ label: "Import", id: "open-import", primary: true }],
          })
    }
  `;

  const body = $("jobs-body");
  if (body) {
    body.innerHTML = "";
    for (const j of jobs) {
      const name = j.name || "";
      const mem =
        j.memory_min || j.memory_max
          ? `${j.memory_min || "?"}–${j.memory_max || "?"}`
          : "—";
      const cpu =
        j.cpu_min || j.cpu_max ? `${j.cpu_min || "?"}–${j.cpu_max || "?"}` : "—";
      const tr = document.createElement("tr");
      tr.innerHTML = `
        <td><a href="#/jobs/${encodeURIComponent(name)}" data-link><strong>${esc(name)}</strong></a>
          ${j.description ? `<div class="muted">${esc(j.description)}</div>` : ""}</td>
        <td class="mono">${esc(j.version || "—")}</td>
        <td class="mono">${esc(j.selectors || "—")}</td>
        <td class="mono">${esc(mem)}</td>
        <td class="mono">${esc(cpu)}</td>
        <td><span class="badge">${esc(j.signature || "—")}</span></td>
        <td><button type="button" class="btn btn-ghost btn-sm" data-del="${esc(name)}">Delete</button></td>`;
      body.appendChild(tr);
    }
    body.addEventListener("click", async (ev) => {
      const btn = ev.target.closest("[data-del]");
      if (!btn) return;
      const name = btn.getAttribute("data-del");
      if (!confirm(`Delete job ${name}?`)) return;
      try {
        await api(`/api/jobs/${encodeURIComponent(name)}`, { method: "DELETE" });
        toast(`Deleted ${name}`);
        renderJobs();
      } catch (e) {
        toast(e.message, "err");
      }
    });
  }

  const disclosure = bindDisclosure({
    panels: { import: "import-panel" },
    openTriggers: [{ id: "btn-show-import", panel: "import", scroll: true }],
    closeIds: ["btn-cancel-import"],
  });

  $("app").querySelector("[data-empty-action='open-import']")?.addEventListener("click", () => {
    disclosure.show("import");
    const panel = $("import-panel");
    if (panel) {
      const reducedMotion = window.matchMedia?.("(prefers-reduced-motion: reduce)").matches;
      panel.scrollIntoView({ behavior: reducedMotion ? "auto" : "smooth", block: "nearest" });
    }
  });

  const dropzone = bindDropzone({
    zoneId: "import-dropzone",
    inputId: "import-file",
    fileNameId: "import-file-name",
    dragClass: "dragover",
    onFile: (file) => {
      if (!file) return;
      const jobName = $("import-name");
      if (jobName && !jobName.value.trim()) {
        const base = file.name.replace(/\.zip$/i, "").trim();
        if (base) jobName.value = base;
      }
    },
  });

  $("btn-import").onclick = async () => {
    const replace = $("import-replace").checked;
    const file = dropzone.getFile();
    const name = ($("import-name").value || "").trim();
    if (!file) {
      toast("Choose a kit zip");
      return;
    }
    if (!name) {
      toast("Enter a job name");
      return;
    }
    try {
      const fd = new FormData();
      fd.append("file", file);
      fd.append("name", name);
      if (replace) fd.append("replace", "true");
      const res = await api("/api/jobs/import", { method: "POST", body: fd });
      const jobName = res?.name || name;
      toast(`Installed job ${jobName}`);
      navigate(`#/jobs/${encodeURIComponent(jobName)}`);
    } catch (e) {
      toast(e.message, "err");
    }
  };
}

export async function renderJobDetail(name) {
  let job = await api(`/api/jobs/${encodeURIComponent(name)}`);
  let selectedProfile = typeof job.profile === "string" ? job.profile : "";
  const activeProfile = typeof job.active_profile === "string" ? job.active_profile : "";
  const profiles = Array.isArray(job.profiles) ? job.profiles.map((p) => (p == null ? "" : String(p))) : [""];
  const varsDefaults = job.vars_defaults || job.vars || {};

  const memHint =
    job.memory_min || job.memory_max
      ? `${job.memory_min || "?"} – ${job.memory_max || "?"}`
      : "";
  const cpuHint =
    job.cpu_min || job.cpu_max ? `${job.cpu_min || "?"} – ${job.cpu_max || "?"}` : "";
  const selectors = Array.isArray(job.selectors)
    ? job.selectors.join(", ")
    : job.selectors || "";
  const sig = job.signature || "—";
  const sigBadge =
    sig === "signed" ? "ok" : sig === "unsigned" || sig === "invalid" ? "warn" : "";

  const splitOverrides = (overrides) => {
    const o = overrides && typeof overrides === "object" ? overrides : {};
    const resource = {
      memory: o.memory || "",
      cpu: o.cpu || "",
    };
    const vars = {};
    if (o.vars && typeof o.vars === "object") {
      Object.entries(o.vars).forEach(([k, v]) => {
        if (k) vars[k] = v == null ? "" : String(v);
      });
    }
    Object.entries(o).forEach(([k, v]) => {
      if (k === "memory" || k === "cpu" || k === "vars") return;
      vars[k] = v == null ? "" : String(v);
    });
    return { resource, vars };
  };

  const profileLabel = (p) => {
    const base = p === "" ? "default" : p;
    return p === activeProfile ? `${base} · active` : base;
  };

  const profileSelectHtml =
    profiles.length > 1
      ? `<label class="field">Profile
          <select id="j-profile">
            ${profiles
              .map(
                (p) =>
                  `<option value="${esc(p)}"${p === selectedProfile ? " selected" : ""}>${esc(profileLabel(p))}</option>`
              )
              .join("")}
          </select>
        </label>`
      : "";

  const initial = splitOverrides(job.overrides || {});
  const varKeys = [...new Set([...Object.keys(varsDefaults || {}), ...Object.keys(initial.vars)])].sort();

  const describeVar = (k) => {
    const defaultVal = varsDefaults[k] ?? "";
    return defaultVal ? `kit default ${esc(defaultVal)}` : "custom";
  };

  $("app").innerHTML = `
    <div class="page-head">
      <div>
        <h1>${esc(name)}</h1>
        <p class="lead">${esc(job.description || "Size this job and set optional overrides.")}</p>
        <dl class="job-spec">
          <div class="job-spec-item">
            <dt>Version</dt>
            <dd class="mono">${esc(job.version || "—")}</dd>
          </div>
          <div class="job-spec-item">
            <dt>Selectors</dt>
            <dd class="mono">${esc(selectors || "—")}</dd>
          </div>
          <div class="job-spec-item">
            <dt>Signature</dt>
            <dd><span class="badge ${sigBadge}">${esc(sig)}</span></dd>
          </div>
          ${
            memHint
              ? `<div class="job-spec-item">
            <dt>Memory</dt>
            <dd class="mono">${esc(memHint)}</dd>
          </div>`
              : ""
          }
          ${
            cpuHint
              ? `<div class="job-spec-item">
            <dt>CPU</dt>
            <dd class="mono">${esc(cpuHint)}</dd>
          </div>`
              : ""
          }
        </dl>
      </div>
      <div class="row-gap">
        <a class="btn btn-ghost" href="#/jobs" data-link>All jobs</a>
      </div>
    </div>

    ${withPreviewTabs({
      id: "preview",
      editHtml: `
      <div class="form-stack">
        ${profileSelectHtml}
        <p class="muted section-note flush">How much capacity this job may use.</p>
        <div class="form-row">
          <label class="field">Memory ${memHint ? `<span class="muted">${esc(memHint)}</span>` : ""}
            <input id="j-memory" class="mono" value="${esc(initial.resource.memory || job.memory_min || "")}" placeholder="${esc(job.memory_min || "1024 mb")}" />
          </label>
          <label class="field">CPU ${cpuHint ? `<span class="muted">${esc(cpuHint)}</span>` : ""}
            <input id="j-cpu" class="mono" value="${esc(initial.resource.cpu || job.cpu_min || "")}" placeholder="${esc(job.cpu_min || "1000 mhz")}" />
          </label>
        </div>
      </div>

      <div class="form-stack job-vars-section">
        <div>
          <h2 class="flush">Variables</h2>
          <p class="muted flush">Overrides for this job. Leave blank to use the kit default.</p>
        </div>
        <div class="row-gap">
          <button type="button" class="btn btn-ghost btn-sm" id="btn-show-add-var">Add variable</button>
        </div>
        <div id="vars-rows" class="vars-rows">
          ${
            varKeys.length
              ? varKeys
                  .map((k) =>
                    kvRowHtml(k, initial.vars[k] ?? "", {
                      inputClass: "var-input",
                      removeAttr: "data-remove-var",
                      describe: describeVar,
                      placeholder: varsDefaults[k] ?? "",
                    })
                  )
                  .join("")
              : `<p class="muted flush" id="vars-empty">No overrides yet.</p>`
          }
        </div>
        <div class="form-actions">
          <button type="button" class="btn btn-primary" id="btn-save-job">Save</button>
          <a class="btn btn-ghost" href="#/jobs" data-link id="btn-cancel-job">Cancel</a>
        </div>
      </div>

      <div class="modal-backdrop hidden" id="vars-add" role="dialog" aria-modal="true" aria-labelledby="vars-add-title" hidden>
        <div class="modal-card" role="document">
          <div class="panel-head flush">
            <h3 class="flush" id="vars-add-title">Add variable</h3>
            <button type="button" class="btn btn-ghost btn-sm" id="btn-hide-add-var">Close</button>
          </div>
          <div class="form-stack">
            <label class="field">Key
              <input id="var-new-key" class="mono" placeholder="NAME" autocomplete="off" />
            </label>
            <label class="field">Value
              <input id="var-new-val" class="mono" placeholder="value" autocomplete="off" />
            </label>
            <div class="form-actions">
              <button type="button" class="btn btn-primary" id="btn-add-var">Add</button>
              <button type="button" class="btn btn-ghost" id="btn-cancel-add-var">Cancel</button>
            </div>
          </div>
        </div>
      </div>`,
    })}
  `;

  const preview = bindPreview({
    kind: "job",
    buildPayload: () => payload(),
  });

  const kv = bindKvEditor({
    hostId: "vars-rows",
    emptyId: "vars-empty",
    emptyText: "No overrides yet.",
    inputClass: "var-input",
    removeAttr: "data-remove-var",
    addDialogId: "vars-add",
    keyInputId: "var-new-key",
    valInputId: "var-new-val",
    showAddId: "btn-show-add-var",
    hideAddIds: ["btn-hide-add-var", "btn-cancel-add-var"],
    addBtnId: "btn-add-var",
    describe: describeVar,
    placeholderFor: (k) => varsDefaults[k] ?? "",
    onChange: () => preview.refresh(),
  });

  const applyOverrides = (overrides) => {
    const { resource, vars } = splitOverrides(overrides);
    if ($("j-memory")) $("j-memory").value = resource.memory || job.memory_min || "";
    if ($("j-cpu")) $("j-cpu").value = resource.cpu || job.cpu_min || "";
    const keys = [...new Set([...Object.keys(varsDefaults || {}), ...Object.keys(vars)])].sort();
    const entries = {};
    keys.forEach((k) => {
      entries[k] = vars[k] ?? "";
    });
    kv.setRows(entries);
  };

  const payload = () => ({
    name,
    profile: selectedProfile,
    memory: ($("j-memory")?.value || "").trim(),
    cpu: ($("j-cpu")?.value || "").trim(),
    vars: kv.collect(),
  });

  const fingerprint = () => JSON.stringify(payload());
  let snapshot = fingerprint();

  const saveJob = async () => {
    const body = payload();
    await api(`/api/jobs/${encodeURIComponent(name)}`, {
      method: "PUT",
      body: JSON.stringify({
        profile: body.profile,
        memory: body.memory,
        cpu: body.cpu,
        vars: body.vars,
      }),
    });
    snapshot = fingerprint();
    toast("Job overrides saved");
    preview.refresh();
  };

  setLeaveGuard({
    isDirty: () => fingerprint() !== snapshot,
    save: saveJob,
  });

  const profileSelect = $("j-profile");
  if (profileSelect) {
    profileSelect.addEventListener("change", async () => {
      const next = profileSelect.value;
      if (next === selectedProfile) return;
      if (!(await confirmLeave())) {
        profileSelect.value = selectedProfile;
        return;
      }
      try {
        const q = new URLSearchParams({ profile: next });
        job = await api(`/api/jobs/${encodeURIComponent(name)}?${q}`);
        selectedProfile = typeof job.profile === "string" ? job.profile : next;
        profileSelect.value = selectedProfile;
        applyOverrides(job.overrides || {});
        snapshot = fingerprint();
        preview.refresh();
      } catch (e) {
        profileSelect.value = selectedProfile;
        toast(e.message, "err");
      }
    });
  }

  ["j-memory", "j-cpu"].forEach((id) => {
    $(id)?.addEventListener("input", () => preview.refresh());
  });

  $("btn-save-job").onclick = async () => {
    try {
      await saveJob();
    } catch (e) {
      toast(e.message, "err");
    }
  };

  preview.refresh();
}
