// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { api } from "../api.js";
import { $, bindTabs, emptyStateHtml, esc, toast } from "../kit.js";
import { setLeaveGuard } from "../leave-guard.js";
import { bindPreview } from "../preview.js";

function emptyWorker(position) {
  return {
    host: "",
    labels: ["worker"],
    memory: "1024 mb",
    cpu: "1000 mhz",
    tags: {},
    position,
  };
}

function tagsToText(tags) {
  if (!tags || typeof tags !== "object") return "";
  return Object.entries(tags)
    .map(([k, v]) => `${k}=${v}`)
    .join(", ");
}

function textToTags(text) {
  const out = {};
  String(text || "")
    .split(/[,;\n]/)
    .map((s) => s.trim())
    .filter(Boolean)
    .forEach((pair) => {
      const i = pair.indexOf("=");
      if (i === -1) return;
      const k = pair.slice(0, i).trim();
      const v = pair.slice(i + 1).trim();
      if (k) out[k] = v;
    });
  return out;
}

function labelsToText(labels) {
  return (Array.isArray(labels) ? labels : []).join(", ");
}

function textToLabels(text) {
  return String(text || "")
    .split(/[,;\s]+/)
    .map((s) => s.trim().toLowerCase())
    .filter(Boolean);
}

function effectivePosition(w, index) {
  if (w?.position != null && w.position !== "" && !Number.isNaN(Number(w.position))) {
    return Number(w.position);
  }
  return index;
}

function nextPosition(workers) {
  let max = -1;
  workers.forEach((w, i) => {
    const p = effectivePosition(w, i);
    if (p > max) max = p;
  });
  return max + 1;
}

export async function renderWorkers() {
  let workers = await api("/api/workers").catch(() => []);
  if (!Array.isArray(workers)) workers = [];
  /** @type {number | null} index into workers when editing an existing row */
  let editing = null;
  /** @type {ReturnType<typeof emptyWorker> | null} unsaved new worker (not in grid) */
  let draft = null;
  /** @type {"grid" | "preview"} */
  let mainTab = "grid";
  let savedSnapshot = "";

  const fingerprint = () => {
    readFormIntoTarget();
    return JSON.stringify(snapshotForPreview());
  };

  const bindLeave = () => {
    setLeaveGuard({
      isDirty: () => fingerprint() !== savedSnapshot,
      save: saveWorkers,
    });
  };

  const saveWorkers = async () => {
    readFormIntoTarget();
    const host = draft
      ? (draft.host || "").trim()
      : editing != null
        ? (workers[editing]?.host || "").trim()
        : "";
    if (draft || editing != null) {
      if (!host) {
        $("w-host")?.focus();
        throw new Error("Host IP or DNS is required");
      }
    }
    let next = workers.map((w) => ({ ...w }));
    if (draft) next.push({ ...draft });
    await api("/api/workers", { method: "PUT", body: JSON.stringify(serializeWorkers(next)) });
    toast(draft ? "Worker added" : "Worker saved");
    workers = await api("/api/workers");
    if (!Array.isArray(workers)) workers = [];
    draft = null;
    editing = null;
    savedSnapshot = JSON.stringify(serializeWorkers(workers));
    paint();
  };

  const paint = () => {
    const isNew = draft != null;
    const open = isNew || (editing != null && editing >= 0 && editing < workers.length);
    const w = isNew ? draft : open ? workers[editing] : null;
    const posValue = open
      ? effectivePosition(w, isNew ? workers.length : editing)
      : "";

    $("app").innerHTML = `
      <div class="page-head">
        <div>
          <h1>Workers</h1>
          <p class="lead">Machines that can run jobs for this bucket.</p>
        </div>
        <div class="row-gap">
          <button type="button" class="btn btn-ghost" id="btn-add-host">Add worker</button>
        </div>
      </div>

      <div class="panel create-panel${open ? "" : " hidden"}" id="host-edit-panel">
        ${
          open
            ? `<div class="panel-head">
          <div class="panel-head-stack">
            <h2 class="flush" id="host-edit-title">${esc(w.host || (isNew ? "New worker" : "Edit worker"))}</h2>
            <p class="muted flush">${isNew ? "Add an address, then Save to include it." : "Save to apply changes."}</p>
          </div>
          ${isNew ? "" : `<div class="row-gap">
            <button type="button" class="btn btn-danger btn-sm" id="btn-remove-host">Remove</button>
          </div>`}
        </div>
        <div class="form-stack">
          <label class="field">Host <span class="muted">IP or DNS · required</span>
            <input id="w-host" class="mono" value="${esc(w.host || "")}" autocomplete="off" required placeholder="10.0.0.12" />
          </label>
          <div class="form-row">
            <label class="field">Memory
              <input id="w-memory" class="mono" value="${esc(w.memory || "")}" placeholder="1024 mb" />
            </label>
            <label class="field">CPU
              <input id="w-cpu" class="mono" value="${esc(w.cpu || "")}" placeholder="1000 mhz" />
            </label>
          </div>
          <label class="field">Labels <span class="muted">comma-separated · include worker</span>
            <input id="w-labels" value="${esc(labelsToText(w.labels))}" placeholder="worker, zookeeper" />
          </label>
          <label class="field">Tags <span class="muted">key=value</span>
            <input id="w-tags" class="mono" value="${esc(tagsToText(w.tags))}" placeholder="zone=a" />
          </label>
          <label class="field">Position <span class="muted">placement priority</span>
            <input id="w-position" type="number" class="mono" value="${esc(posValue)}" />
          </label>
          <div class="form-actions">
            <button type="button" class="btn btn-primary" id="btn-save-hosts" ${w.host ? "" : "disabled"}>Save</button>
            <button type="button" class="btn btn-ghost" id="btn-close-host">${isNew ? "Cancel" : "Close"}</button>
          </div>
        </div>`
            : ""
        }
      </div>

      <div class="panel" id="hosts-main">
        <div class="tabs" id="hosts-tabs" role="tablist">
          <button type="button" class="tab${mainTab === "grid" ? " active" : ""}" data-hosts-tab="grid" role="tab" aria-selected="${mainTab === "grid" ? "true" : "false"}">Workers</button>
          <button type="button" class="tab${mainTab === "preview" ? " active" : ""}" data-hosts-tab="preview" role="tab" aria-selected="${mainTab === "preview" ? "true" : "false"}">Preview</button>
        </div>
        <div data-hosts-pane="grid"${mainTab === "grid" ? "" : ' class="hidden" hidden'}>
          ${
            workers.length
              ? `<div class="table-scroll">
            <table class="data">
              <thead><tr><th>Host</th><th>Memory</th><th>CPU</th><th>Labels</th><th>Position</th><th class="col-actions"><span class="sr-only">Actions</span></th></tr></thead>
              <tbody id="hosts-body"></tbody>
            </table>
          </div>`
              : emptyStateHtml({
                  title: "No workers yet",
                  body: "Add a machine address, then Save.",
                  actions: [{ label: "Add worker", id: "add-first", primary: true }],
                })
          }
        </div>
        <div data-hosts-pane="preview"${mainTab === "preview" ? "" : ' class="hidden" hidden'}>
          <p class="muted section-note" id="preview-path">workspace/workers.conf</p>
          <pre id="preview-body" class="conf-editor" tabindex="0" aria-label="workers.conf preview"></pre>
        </div>
      </div>
    `;

    const tbody = $("hosts-body");
    if (tbody) {
      tbody.innerHTML = "";
      workers.forEach((row, i) => {
        const tr = document.createElement("tr");
        if (!isNew && editing === i) tr.className = "is-selected";
        tr.innerHTML = `
          <td class="mono">${esc(row.host || "—")}</td>
          <td class="mono">${esc(row.memory || "—")}</td>
          <td class="mono">${esc(row.cpu || "—")}</td>
          <td>${esc(labelsToText(row.labels) || "—")}</td>
          <td class="mono">${esc(effectivePosition(row, i))}</td>
          <td class="col-actions">
            <button type="button" class="btn btn-ghost btn-sm" data-edit="${i}">Edit</button>
          </td>`;
        tbody.appendChild(tr);
      });
      tbody.onclick = (ev) => {
        const btn = ev.target.closest("[data-edit]");
        if (!btn) return;
        openEdit(Number(btn.dataset.edit));
      };
    }

    const preview = bindPreview({
      kind: "workers",
      buildPayload: () => ({ workers: snapshotForPreview() }),
    });

    bindTabs({
      root: $("hosts-main") || $("app"),
      tabAttr: "hosts-tab",
      paneAttr: "hosts-pane",
      onChange: (tabId) => {
        mainTab = tabId === "preview" ? "preview" : "grid";
        if (mainTab === "preview") preview.refresh();
      },
    });

    const syncSaveEnabled = () => {
      const btn = $("btn-save-hosts");
      if (btn) btn.disabled = !($("w-host")?.value || "").trim();
    };

    const onChange = () => {
      readFormIntoTarget();
      const title = $("host-edit-title");
      if (title) {
        title.textContent = ($("w-host")?.value || "").trim() || (draft ? "New worker" : "Edit worker");
      }
      syncSaveEnabled();
      if (mainTab === "preview") preview.refresh();
    };
    ["w-host", "w-memory", "w-cpu", "w-position", "w-labels", "w-tags"].forEach((id) => {
      $(id)?.addEventListener("input", onChange);
    });
    syncSaveEnabled();

    $("btn-add-host")?.addEventListener("click", () => addHost());
    $("app").querySelector("[data-empty-action='add-first']")?.addEventListener("click", () => addHost());
    $("btn-close-host")?.addEventListener("click", () => {
      draft = null;
      editing = null;
      paint();
    });
    $("btn-remove-host")?.addEventListener("click", async () => {
      if (editing == null || draft) return;
      workers.splice(editing, 1);
      editing = null;
      try {
        await api("/api/workers", { method: "PUT", body: JSON.stringify(serializeWorkers(workers)) });
        toast("Worker removed");
        workers = await api("/api/workers");
        if (!Array.isArray(workers)) workers = [];
        savedSnapshot = JSON.stringify(serializeWorkers(workers));
        paint();
      } catch (e) {
        toast(e.message, "err");
        paint();
      }
    });
    $("btn-save-hosts")?.addEventListener("click", async () => {
      try {
        await saveWorkers();
      } catch (e) {
        toast(e.message || "Save failed", "err");
      }
    });

    if (mainTab === "preview") preview.refresh();

    if (open) {
      const reducedMotion = window.matchMedia?.("(prefers-reduced-motion: reduce)").matches;
      $("host-edit-panel")?.scrollIntoView({ behavior: reducedMotion ? "auto" : "smooth", block: "nearest" });
      $("w-host")?.focus();
    }
    bindLeave();
  };

  function openEdit(index) {
    if (index < 0 || index >= workers.length) return;
    draft = null;
    const row = workers[index];
    if (row.position == null || row.position === "") {
      row.position = effectivePosition(row, index);
    }
    editing = index;
    mainTab = "grid";
    paint();
  }

  function addHost() {
    editing = null;
    draft = emptyWorker(nextPosition(workers));
    mainTab = "grid";
    paint();
  }

  function readFormIntoTarget() {
    if (!$("w-host")) return;
    const posRaw = ($("w-position")?.value || "").trim();
    const indexHint = draft ? workers.length : editing;
    const prev = draft || (editing != null ? workers[editing] : null);
    if (!prev) return;
    const next = {
      ...prev,
      host: ($("w-host")?.value || "").trim(),
      memory: ($("w-memory")?.value || "").trim(),
      cpu: ($("w-cpu")?.value || "").trim(),
      labels: textToLabels($("w-labels")?.value),
      tags: textToTags($("w-tags")?.value),
      position: posRaw === "" ? effectivePosition(prev, indexHint ?? 0) : Number(posRaw),
    };
    if (draft) draft = next;
    else if (editing != null) workers[editing] = next;
  }

  function serializeWorkers(list) {
    return list.map((w, i) => {
      const row = {
        host: w.host || "",
        labels: Array.isArray(w.labels) ? w.labels : [],
        memory: w.memory || "",
        cpu: w.cpu || "",
        tags: w.tags && typeof w.tags === "object" ? w.tags : {},
        position: effectivePosition(w, i),
      };
      if (w.hostname) row.hostname = w.hostname;
      return row;
    });
  }

  function snapshotForPreview() {
    readFormIntoTarget();
    const list = workers.map((w) => ({ ...w }));
    if (draft) list.push({ ...draft });
    return serializeWorkers(list);
  }

  savedSnapshot = JSON.stringify(serializeWorkers(workers));
  paint();
}
