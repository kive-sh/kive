// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { api, apiResponse } from "../api.js";
import { bridge } from "../bridge.js";
import { navigate } from "../router.js";
import { runAction } from "../run-action.js";
import { state } from "../state.js";
import {
  $,
  bindConfEditor,
  bindTabs,
  confEditorMarkup,
  esc,
  setStatus,
  toast,
} from "../ui-kit.js";

function webhookStatus(meta) {
  if (meta?.configured) {
    const entries = Array.isArray(meta.entries) ? meta.entries : [];
    if (entries.length > 0 || meta.url) {
      return { label: "Bucket override", badge: "ok" };
    }
    return { label: "Disabled", badge: "warn" };
  }
  if (meta?.server_default) {
    return { label: "Server default", badge: "ok" };
  }
  return { label: "Not configured", badge: "warn" };
}

function webhookEntriesHtml(webhook) {
  if (!webhook?.configured) {
    const text = webhook?.server_default ? "(server default)" : "(none)";
    return `<div class="kv-meta-row"><dt>URL</dt><dd id="webhook-url" class="mono">${text}</dd></div>`;
  }
  let entries = Array.isArray(webhook.entries) ? webhook.entries : [];
  if (entries.length === 0 && webhook.url) {
    entries = [{ url: webhook.url }];
  }
  if (entries.length === 0) {
    return `<div class="kv-meta-row"><dt>URL</dt><dd id="webhook-url" class="mono">(disabled)</dd></div>`;
  }
  if (entries.length === 1) {
    const e = entries[0] || {};
    const events = Array.isArray(e.events) ? e.events.join(", ") : "";
    const bits = [];
    if (e.timeout_ms && e.timeout_ms !== 5000) bits.push(`${e.timeout_ms}ms`);
    if (e.retry) bits.push(`retry ${e.retry}`);
    if (events) bits.push(events);
    const detail = bits.length ? ` <span class="muted">(${esc(bits.join(" · "))})</span>` : "";
    return `<div class="kv-meta-row"><dt>URL</dt><dd id="webhook-url" class="mono">${esc(e.url || "")}${detail}</dd></div>`;
  }
  const rows = entries
    .map((e, i) => {
      const events = Array.isArray(e.events) ? e.events.join(", ") : "";
      const bits = [];
      if (e.timeout_ms && e.timeout_ms !== 5000) bits.push(`${e.timeout_ms}ms`);
      if (e.retry) bits.push(`retry ${e.retry}`);
      if (events) bits.push(events);
      const detail = bits.length ? ` <span class="muted">(${esc(bits.join(" · "))})</span>` : "";
      const idAttr = i === 0 ? ` id="webhook-url"` : "";
      return `<div class="kv-meta-row"><dt>URL ${i + 1}</dt><dd${idAttr} class="mono">${esc(e.url || "")}${detail}</dd></div>`;
    })
    .join("");
  return rows;
}

export async function renderSettings() {
  const id = state.bucket.id;
  const key = await api(`/api/buckets/${id}/secrets/ssh_key`);
  const webhook = await api(`/api/buckets/${id}/webhook`).catch(() => ({
    configured: false,
    url: "",
    server_default: false,
  }));
  const webhookUI = webhookStatus(webhook);
  const revisions = await api(`/api/buckets/${id}/source/revisions`).catch(() => ({
    current: "",
    last_successful: "",
    revisions: [],
  }));
  const confTabs = [{ id: "kive", label: "kive.conf", path: "kive.conf" }];
  const currentRev = String(revisions.current || "");
  const lastGood = String(revisions.last_successful || "");
  const diverged = Boolean(currentRev && lastGood && currentRev !== lastGood);
  const canRollback = Boolean(lastGood && currentRev !== lastGood);
  const revisionRows = Array.isArray(revisions.revisions) ? revisions.revisions.slice(0, 8) : [];

  $("app").innerHTML = `
    <h1>Settings</h1>
    <p class="lead">SSH and runtime state. Source config and the run webhook are managed by <span class="mono">kive push</span>.</p>
    <div class="tabs" id="settings-tabs" role="tablist">
      <button type="button" class="tab active" data-settings-tab="config" role="tab" aria-selected="true">Config</button>
      <button type="button" class="tab" data-settings-tab="maintenance" role="tab" aria-selected="false">Maintenance</button>
    </div>
    <div data-settings-pane="config">
      ${confEditorMarkup(confTabs, confTabs[0])}
      <div class="panel">
        <div class="panel-head">
          <div class="panel-head-stack">
            <h2 class="flush">SSH private key</h2>
            <p class="muted flush">Connects to workers. Stored under <span class="mono">secrets/</span> (<span class="mono">0600</span>).</p>
          </div>
          <span class="badge ${key.configured ? "ok" : "warn"}" id="ssh-status-badge">${key.configured ? "Configured" : "Missing"}</span>
        </div>
        <div class="ssh-key-status" id="ssh-status">
          ${key.configured
            ? `<p class="muted">Active key <span class="mono">${esc(key.filename)}</span></p>`
            : `<p class="muted">No key yet. Upload one before worker commands.</p>`}
        </div>
        <label class="ssh-dropzone" id="ssh-dropzone" for="ssh-file">
          <input type="file" id="ssh-file" class="sr-only" accept=".key,.pem,text/plain,*/*" />
          <span class="ssh-dropzone-title">${key.configured ? "Drop a file to replace the key" : "Drop your private key here"}</span>
          <span class="ssh-dropzone-hint">or click to browse · OpenSSH / PEM private key</span>
          <span class="ssh-dropzone-file muted hidden" id="ssh-file-name"></span>
        </label>
        <div class="form-actions ssh-key-actions">
          <button type="button" class="btn btn-primary" id="btn-upload-key" disabled>${key.configured ? "Replace key" : "Upload key"}</button>
          <button type="button" class="btn btn-danger" id="btn-remove-key" ${key.configured ? "" : "disabled"}>Remove</button>
        </div>
      </div>
    </div>
    <div class="hidden" data-settings-pane="maintenance">
      <div class="panel">
        <div class="panel-head">
          <div class="panel-head-stack">
            <h2 class="flush">Run webhook</h2>
            <p class="muted flush">Read-only · managed by <span class="mono">kive push</span>. Per-entry <span class="mono">events</span> default to <span class="mono">run.failed</span>.</p>
          </div>
          <span class="badge ${webhookUI.badge}" id="webhook-status-badge">${esc(webhookUI.label)}</span>
        </div>
        <p class="muted section-note">Edit <span class="mono">webhook.conf</span> locally and <span class="mono">kive push</span>. Empty <span class="mono">url</span> disables; omit the file to leave the server copy unchanged.</p>
        <dl class="kv-meta" id="webhook-config-readonly">
          <div class="kv-meta-row"><dt>Status</dt><dd id="webhook-status-label">${esc(webhookUI.label)}</dd></div>
          ${webhookEntriesHtml(webhook)}
        </dl>
      </div>
      <div class="panel">
        <div class="panel-head"><h2 class="flush">Source revisions</h2></div>
        <p class="muted">Immutable push revisions retained on the server. Current can diverge from last successful after a failed push build.</p>
        <p class="muted my-3">Current <span class="mono">${esc(currentRev || "(none)")}</span></p>
        <p class="muted my-3">Last successful <span class="mono">${esc(lastGood || "(none)")}</span>${diverged ? " — diverged" : ""}</p>
        ${revisionRows.length
          ? `<ul class="muted">${revisionRows.map((r) => {
              const hash = String(r.push_hash || "").trim();
              const lab = String(r.label || "").trim();
              const rev = !hash ? "—" : lab ? `${esc(hash)} (${esc(lab)})` : esc(hash);
              return `<li><span class="mono">${rev}</span> ${esc(r.build_result || "")} ${esc(r.kind || "")}</li>`;
            }).join("")}</ul>`
          : `<p class="muted">No retained revisions yet.</p>`}
        <div class="row mt-3">
          <button type="button" class="btn ${canRollback ? "btn-primary" : ""}" id="btn-source-rollback" data-ship-action ${canRollback ? "" : "disabled data-ship-gate"}>Rollback to last successful</button>
        </div>
      </div>
      <details class="danger-zone">
        <summary> Danger zone</summary>
        <div class="danger-zone-body">
          <h3>Delete this bucket</h3>
          <p class="muted">Permanently deletes this bucket’s server directory. Cannot be undone. Does not stop jobs or remove worker trees.</p>
          <label class="field">Type <span class="mono">${esc(state.bucket.name)}</span> to confirm
            <input id="del-confirm" class="mono" autocomplete="off" spellcheck="false" placeholder="${esc(state.bucket.name)}" />
          </label>
          <button type="button" class="btn btn-danger" id="btn-del" disabled>Delete bucket</button>
        </div>
      </details>
    </div>
  `;

  bindTabs({ root: $("app"), tabAttr: "settings-tab", paneAttr: "settings-pane" });
  bindConfEditor(id, confTabs);

  $("btn-source-rollback").onclick = async () => {
    if (!canRollback) return;
    if (!confirm("Roll back to the last successful revision and rebuild? Does not deploy.")) return;
    try {
      await runAction({
        bucketId: id,
        label: "Source rollback",
        startedMessage: "Source rollback started",
        awaitPoll: true,
        request: () => api(`/api/buckets/${id}/source/rollback`, { method: "POST", body: "{}" }),
        onSuccess: () => bridge.render(),
      });
    } catch {
      /* reported by runAction */
    }
  };


  const fileInput = $("ssh-file");
  const dropzone = $("ssh-dropzone");
  const fileNameEl = $("ssh-file-name");
  const uploadBtn = $("btn-upload-key");
  let selectedFile = null;

  const setSelectedFile = (file) => {
    selectedFile = file || null;
    uploadBtn.disabled = !selectedFile;
    if (selectedFile) {
      fileNameEl.textContent = selectedFile.name;
      fileNameEl.classList.remove("hidden");
      dropzone.classList.add("has-file");
    } else {
      fileNameEl.textContent = "";
      fileNameEl.classList.add("hidden");
      dropzone.classList.remove("has-file");
    }
  };

  const uploadSelected = async () => {
    if (!selectedFile) return toast("Choose a key file");
    uploadBtn.disabled = true;
    try {
      const buf = await selectedFile.arrayBuffer();
      await apiResponse(`/api/buckets/${id}/secrets/ssh_key`, { method: "PUT", body: buf });
      toast(key.configured ? "SSH key replaced" : "SSH key uploaded");
      bridge.render();
    } catch (e) {
      uploadBtn.disabled = false;
      setStatus("SSH key upload", e.message, "err");
      toast(e.message, "err");
    }
  };

  fileInput.onchange = () => setSelectedFile(fileInput.files[0] || null);

  ["dragenter", "dragover"].forEach((evt) => {
    dropzone.addEventListener(evt, (e) => {
      e.preventDefault();
      e.stopPropagation();
      dropzone.classList.add("dragover");
    });
  });
  ["dragleave", "drop"].forEach((evt) => {
    dropzone.addEventListener(evt, (e) => {
      e.preventDefault();
      e.stopPropagation();
      dropzone.classList.remove("dragover");
    });
  });
  dropzone.addEventListener("drop", (e) => {
    const file = e.dataTransfer?.files?.[0];
    if (!file) return;
    try {
      const dt = new DataTransfer();
      dt.items.add(file);
      fileInput.files = dt.files;
    } catch {
      /* DataTransfer assignment unsupported — still upload via selectedFile */
    }
    setSelectedFile(file);
  });

  uploadBtn.onclick = uploadSelected;
  $("btn-remove-key").onclick = async () => {
    if (!key.configured) return;
    if (!confirm("Remove the SSH private key from this bucket?")) return;
    try {
      await api(`/api/buckets/${id}/secrets/ssh_key`, { method: "DELETE" });
      toast("SSH key removed");
      bridge.render();
    } catch (e) {
      setStatus("SSH key remove", e.message, "err");
      toast(e.message, "err");
    }
  };

  const delBtn = $("btn-del");
  const delInput = $("del-confirm");
  const expected = state.bucket.name;
  delInput.oninput = () => {
    delBtn.disabled = delInput.value.trim() !== expected;
  };
  delBtn.onclick = async () => {
    if (delInput.value.trim() !== expected) return;
    await api(`/api/buckets/${id}`, { method: "DELETE" });
    toast("Deleted");
    navigate("#/");
  };
}

export async function renderCatalogSettings() {
  const id = state.bucket.id;
  const bucketConf = await api(`/api/buckets/${id}/settings/bucket`).catch(() => ({}));
  const profile = String(bucketConf.jobs_profile || "").trim();
  const jobsConfName =
    !profile || profile === "default"
      ? "bucket.jobs.conf"
      : `bucket.jobs.${profile}.conf`;
  const confTabs = [
    { id: "bucket", label: "bucket.conf", path: "workspace/bucket.conf" },
    { id: "jobs", label: jobsConfName, path: `workspace/${jobsConfName}` },
  ];

  $("app").innerHTML = `
    <div class="page-head">
      <div>
        <h1>Conf</h1>
        <p class="lead">Read-only bucket and job config from the latest <span class="mono">kive push</span>.</p>
      </div>
    </div>
    ${confEditorMarkup(confTabs, confTabs[0])}
  `;

  bindConfEditor(id, confTabs);
}
