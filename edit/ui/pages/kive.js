// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { api, apiResponse } from "../api.js";
import { bindDropzone } from "../components/dropzone.js";
import { $, bindTabs, esc, readThreeState, threeStateHtml, toast } from "../kit.js";
import { setLeaveGuard } from "../leave-guard.js";
import { bindPreview, withPreviewTabs } from "../preview.js";

const WEBHOOK_EVENT_OPTS = [
  { id: "run.started", label: "Started" },
  { id: "run.succeeded", label: "Succeeded" },
  { id: "run.failed", label: "Failed" },
];

function normalizeWebhookEntries(webhook) {
  if (Array.isArray(webhook?.entries) && webhook.entries.length) {
    return webhook.entries.map((e) => ({
      url: e.url || "",
      timeout: e.timeout || "",
      retry: e.retry || 0,
      events: Array.isArray(e.events) && e.events.length ? e.events : ["run.failed"],
    }));
  }
  if (webhook?.url) {
    return [{ url: webhook.url, timeout: "", retry: 0, events: ["run.failed"] }];
  }
  return [{ url: "", timeout: "", retry: 0, events: ["run.failed"] }];
}

function webhookEntryRowHtml(e, idx) {
  const events = Array.isArray(e.events) ? e.events : ["run.failed"];
  return `
    <div class="panel conn-group webhook-entry" data-webhook-idx="${idx}">
      <div class="form-stack">
        <label class="field">URL
          <input class="mono webhook-url" data-field="url" value="${esc(e.url || "")}" placeholder="https://…" />
        </label>
        <div class="form-row">
          <label class="field">Timeout
            <input class="mono webhook-timeout" data-field="timeout" value="${esc(e.timeout || "")}" placeholder="5s" />
          </label>
          <label class="field">Retry
            <input type="number" min="0" max="10" class="mono webhook-retry" data-field="retry" value="${esc(e.retry || 0)}" />
          </label>
        </div>
        <div class="row-gap" role="group" aria-label="Events">
          ${WEBHOOK_EVENT_OPTS.map(
            (opt) => `
            <label class="check-label">
              <input type="checkbox" class="webhook-event" data-event="${opt.id}" ${events.includes(opt.id) ? "checked" : ""} />
              <span>${esc(opt.label)}</span>
            </label>`
          ).join("")}
        </div>
        <div class="form-actions">
          <button type="button" class="btn btn-danger btn-sm webhook-remove" data-remove="${idx}">Remove</button>
        </div>
      </div>
    </div>`;
}

export async function renderKive() {
  const [kive, push, webhook] = await Promise.all([
    api("/api/kive-conf").catch(() => ({})),
    api("/api/push-conf").catch(() => ({ present: false, server: "", bucket_id: "" })),
    api("/api/webhook-conf").catch(() => ({ state: "unset", url: "" })),
  ]);

  const features = kive.features && typeof kive.features === "object" ? { ...kive.features } : {};
  /** @type {"ssh" | "push" | "webhook" | "advanced"} */
  let mainTab = "ssh";

  const initialWebhookEntries = normalizeWebhookEntries(webhook);

  $("app").innerHTML = `
    <div class="page-head">
      <div>
        <h1>Connection</h1>
        <p class="lead">How this bucket reaches workers and ships updates.</p>
      </div>
      <div class="row-gap">
        <button type="button" class="btn btn-primary" id="btn-save-kive">Save</button>
      </div>
    </div>

    <div class="panel" id="conn-main">
      <div class="tabs" id="conn-tabs" role="tablist">
        <button type="button" class="tab active" data-conn-tab="ssh" role="tab" aria-selected="true">SSH</button>
        <button type="button" class="tab" data-conn-tab="push" role="tab" aria-selected="false">Push</button>
        <button type="button" class="tab" data-conn-tab="webhook" role="tab" aria-selected="false">Webhook</button>
        <button type="button" class="tab" data-conn-tab="advanced" role="tab" aria-selected="false">Advanced</button>
      </div>

      <div class="conn-pane" data-conn-pane="ssh">
        <div class="form-stack">
          <p class="muted section-note flush">SSH used when talking to workers.</p>
          <div class="form-row">
            <label class="field">SSH user
              <input id="k-ssh-user" value="${esc(kive.ssh_user || "")}" autocomplete="off" />
            </label>
            <label class="field">SSH key
              <input id="k-ssh-key" class="mono" value="${esc(kive.ssh_key || "")}" placeholder="secrets/worker.key" />
            </label>
          </div>
          <div class="form-row">
            <label class="field">SSH port
              <input id="k-ssh-port" type="number" class="mono" value="${esc(kive.ssh_port || 22)}" />
            </label>
            <label class="field">Strict host key checking
              <select id="k-strict-hk">
                ${["yes", "accept-new", "no"]
                  .map(
                    (v) =>
                      `<option value="${v}" ${(kive.strict_host_key_checking || "yes") === v ? "selected" : ""}>${v}</option>`
                  )
                  .join("")}
              </select>
            </label>
          </div>
          <div class="form-row">
            <label class="field">Timezone
              <input id="k-timezone" class="mono" value="${esc(kive.timezone || "UTC")}" placeholder="UTC" />
            </label>
            <label class="check-label">
              <input type="checkbox" id="k-use-sudo" ${kive.use_sudo ? "checked" : ""} />
              <span>Use sudo</span>
            </label>
          </div>
          <p class="muted section-note flush">Upload a private key now (saved under secrets/).</p>
          <label class="ssh-dropzone" id="ssh-dropzone" for="ssh-file">
            <input type="file" id="ssh-file" class="sr-only" accept=".key,.pem,text/plain,*/*" />
            <span class="ssh-dropzone-title">Drop private key here</span>
            <span class="ssh-dropzone-hint">or click to browse · OpenSSH / PEM</span>
            <span class="ssh-dropzone-file muted hidden" id="ssh-file-name"></span>
          </label>
          <div class="form-actions ssh-key-actions">
            <button type="button" class="btn btn-primary" id="btn-upload-key" disabled>Upload key</button>
          </div>
        </div>
      </div>

      <div class="conn-pane hidden" data-conn-pane="push" hidden>
        ${withPreviewTabs({
          id: "push-preview",
          panel: false,
          headHtml: `
          <p class="muted section-note flush">
            Local <span class="mono">push.conf</span> only — not uploaded
            <span class="badge ${push.present ? "ok" : "warn"}">${push.present ? "set" : "missing"}</span>
          </p>`,
          editHtml: `
          <div class="form-stack">
            <label class="field">Server URL
              <input id="push-server" class="mono" value="${esc(push.server || "")}" placeholder="https://kive.example:9090" />
            </label>
            <label class="field">Bucket ID
              <input id="push-bucket-id" class="mono" value="${esc(push.bucket_id || "")}" placeholder="abc123" />
            </label>
          </div>`,
        })}
      </div>

      <div class="conn-pane hidden" data-conn-pane="webhook" hidden>
        ${withPreviewTabs({
          id: "webhook-preview",
          panel: false,
          headHtml: `
          <p class="muted section-note flush"><span class="mono">webhook.conf</span> · unset omits on push · default event is <span class="mono">run.failed</span></p>`,
          editHtml: `
          <div class="form-stack">
            ${threeStateHtml("webhook", webhook.state || "unset")}
            <div id="webhook-entries" class="form-stack"></div>
            <div class="form-actions">
              <button type="button" class="btn btn-ghost" id="btn-add-webhook">Add webhook</button>
            </div>
          </div>`,
        })}
      </div>

      <div class="conn-pane hidden" data-conn-pane="advanced" hidden>
        ${withPreviewTabs({
          id: "kive-preview",
          panel: false,
          headHtml: `
          <p class="muted section-note flush">Other settings from <span class="mono">kive.conf</span></p>`,
          editHtml: `
        <div class="conn-groups">
          <section class="panel conn-group">
            <div class="panel-head-stack">
              <h3 class="flush">Placement</h3>
              <p class="muted flush">Ports and rules used when placing jobs on workers.</p>
            </div>
            <div class="form-stack">
              <div class="form-row">
                <label class="field">Port range
                  <input id="k-port-range" class="mono" value="${esc(kive.port_range || "")}" placeholder="10000,20000" />
                </label>
                <label class="field">Jobs profile
                  <input id="k-jobs-profile" class="mono" value="${esc(kive.jobs_profile || "")}" />
                </label>
              </div>
            </div>
          </section>

          <section class="panel conn-group">
            <div class="panel-head-stack">
              <h3 class="flush">Certificates</h3>
              <p class="muted flush">TLS certificate lifetime.</p>
            </div>
            <div class="form-stack">
              <div class="form-row">
                <label class="field">Certs TTL (days)
                  <input id="k-certs-ttl" type="number" class="mono" value="${esc(kive.certs_ttl ?? "")}" />
                </label>
                <label class="field">Certs renewal buffer
                  <input id="k-certs-buf" type="number" class="mono" value="${esc(kive.certs_renewal_buffer ?? "")}" />
                </label>
              </div>
            </div>
          </section>

          <section class="panel conn-group">
            <div class="panel-head-stack">
              <h3 class="flush">Run logs</h3>
              <p class="muted flush">Format and retention for job run output.</p>
            </div>
            <div class="form-stack">
              <label class="field">Log format
                <input id="k-log-format" class="mono" value="${esc(kive.log_format || "")}" />
              </label>
              <div class="form-row">
                <label class="field">Run retention count
                  <input id="k-log-count" type="number" class="mono" value="${esc(kive.log_run_retention_count ?? "")}" />
                </label>
                <label class="field">Run retention days
                  <input id="k-log-days" type="number" class="mono" value="${esc(kive.log_run_retention_days ?? "")}" />
                </label>
              </div>
            </div>
          </section>

          <section class="panel conn-group">
            <div class="panel-head-stack">
              <h3 class="flush">Deploy &amp; sync</h3>
              <p class="muted flush">Health checks and how many workers to sync at once.</p>
            </div>
            <div class="form-stack">
              <div class="form-row">
                <label class="field">Health wait (seconds)
                  <input id="k-health-wait" type="number" class="mono" value="${esc(kive.health_wait_seconds ?? "")}" />
                </label>
                <label class="field">Max concurrent syncs
                  <input id="k-max-syncs" type="number" class="mono" value="${esc(kive.max_concurrent_syncs ?? "")}" />
                </label>
              </div>
            </div>
          </section>

          <section class="panel conn-group">
            <div class="panel-head-stack">
              <h3 class="flush">Job signing</h3>
              <p class="muted flush">Certificates used to sign and verify job packages.</p>
            </div>
            <div class="form-stack">
              <label class="field">Job signer CA
                <input id="k-signer-ca" class="mono" value="${esc(kive.job_signer_ca || "")}" />
              </label>
              <label class="field">Job signer CA trust <span class="muted">(comma-separated)</span>
                <input id="k-signer-trust" class="mono" value="${esc((kive.job_signer_ca_trust || []).join(", "))}" />
              </label>
            </div>
          </section>
        </div>`,
        })}
      </div>
    </div>
  `;

  const sshDropzone = bindDropzone({
    zoneId: "ssh-dropzone",
    inputId: "ssh-file",
    fileNameId: "ssh-file-name",
    dragClass: "drag",
    onFile: (file) => {
      $("btn-upload-key").disabled = !file;
    },
  });
  $("btn-upload-key").onclick = async () => {
    const selectedFile = sshDropzone.getFile();
    if (!selectedFile) return;
    try {
      const buf = await selectedFile.arrayBuffer();
      await apiResponse("/api/secrets/ssh-key", { method: "PUT", body: buf });
      toast("Key uploaded");
      sshDropzone.clear();
    } catch (e) {
      toast(e.message, "err");
    }
  };

  const kivePayload = () => {
    const trust = ($("k-signer-trust")?.value || "")
      .split(",")
      .map((s) => s.trim())
      .filter(Boolean);
    const num = (id) => {
      const raw = ($(id)?.value || "").trim();
      return raw === "" ? 0 : Number(raw);
    };
    return {
      use_sudo: Boolean($("k-use-sudo")?.checked),
      ssh_user: ($("k-ssh-user")?.value || "").trim(),
      ssh_key: ($("k-ssh-key")?.value || "").trim(),
      ssh_port: num("k-ssh-port") || 22,
      strict_host_key_checking: $("k-strict-hk")?.value || "yes",
      timezone: ($("k-timezone")?.value || "").trim(),
      port_range: ($("k-port-range")?.value || "").trim(),
      jobs_profile: ($("k-jobs-profile")?.value || "").trim(),
      certs_ttl: num("k-certs-ttl"),
      certs_renewal_buffer: num("k-certs-buf"),
      log_format: ($("k-log-format")?.value || "").trim(),
      log_run_retention_count: num("k-log-count"),
      log_run_retention_days: num("k-log-days"),
      health_wait_seconds: num("k-health-wait"),
      max_concurrent_syncs: num("k-max-syncs"),
      job_signer_ca: ($("k-signer-ca")?.value || "").trim(),
      job_signer_ca_trust: trust,
      features: { ...features },
    };
  };

  const pushPayload = () => ({
    server: ($("push-server")?.value || "").trim(),
    bucket_id: ($("push-bucket-id")?.value || "").trim(),
  });

  let webhookEntries = initialWebhookEntries;

  function renderWebhookEntries() {
    const root = $("webhook-entries");
    if (!root) return;
    if (!webhookEntries.length) {
      webhookEntries = [{ url: "", timeout: "", retry: 0, events: ["run.failed"] }];
    }
    root.innerHTML = webhookEntries.map((e, i) => webhookEntryRowHtml(e, i)).join("");
  }

  function readWebhookEntriesFromDom() {
    const rows = Array.from(document.querySelectorAll(".webhook-entry"));
    return rows.map((row) => {
      const events = Array.from(row.querySelectorAll(".webhook-event:checked")).map((el) => el.dataset.event);
      return {
        url: (row.querySelector("[data-field=url]")?.value || "").trim(),
        timeout: (row.querySelector("[data-field=timeout]")?.value || "").trim(),
        retry: Number(row.querySelector("[data-field=retry]")?.value || 0) || 0,
        events: events.length ? events : ["run.failed"],
      };
    });
  }

  const webhookPayload = () => ({
    state: readThreeState("webhook"),
    entries: readWebhookEntriesFromDom(),
  });

  renderWebhookEntries();
  $("btn-add-webhook")?.addEventListener("click", () => {
    webhookEntries = readWebhookEntriesFromDom();
    webhookEntries.push({ url: "", timeout: "", retry: 0, events: ["run.failed"] });
    renderWebhookEntries();
    webhookPreview.refresh();
  });
  $("webhook-entries")?.addEventListener("click", (ev) => {
    const btn = ev.target.closest("[data-remove]");
    if (!btn) return;
    const idx = Number(btn.dataset.remove);
    webhookEntries = readWebhookEntriesFromDom().filter((_, i) => i !== idx);
    renderWebhookEntries();
    webhookPreview.refresh();
  });

  const fingerprint = () =>
    JSON.stringify({
      kive: kivePayload(),
      push: pushPayload(),
      webhook: webhookPayload(),
    });
  let snapshot = fingerprint();

  const pushPreview = bindPreview({
    id: "push-preview",
    kind: "push",
    buildPayload: pushPayload,
  });
  const webhookPreview = bindPreview({
    id: "webhook-preview",
    kind: "webhook",
    buildPayload: webhookPayload,
  });
  const kivePreview = bindPreview({
    id: "kive-preview",
    kind: "kive",
    buildPayload: kivePayload,
  });

  bindTabs({
    root: $("conn-main") || $("app"),
    tabAttr: "conn-tab",
    paneAttr: "conn-pane",
    onChange: (tabId) => {
      mainTab = tabId === "push" || tabId === "webhook" || tabId === "advanced" ? tabId : "ssh";
      if (mainTab === "push") pushPreview.refresh();
      if (mainTab === "webhook") webhookPreview.refresh();
      if (mainTab === "advanced") kivePreview.refresh();
    },
  });

  $("app").addEventListener("input", () => {
    pushPreview.refresh();
    webhookPreview.refresh();
    kivePreview.refresh();
  });
  $("app").addEventListener("change", () => {
    pushPreview.refresh();
    webhookPreview.refresh();
    kivePreview.refresh();
  });

  async function saveThreeState(path, payload) {
    const state = payload.state;
    if (state === "unset") {
      await api(path, { method: "DELETE" });
      return;
    }
    await api(path, { method: "PUT", body: JSON.stringify(payload) });
  }

  const saveConnection = async () => {
    await api("/api/kive-conf", { method: "PUT", body: JSON.stringify(kivePayload()) });
    const pushBody = pushPayload();
    if (pushBody.server || pushBody.bucket_id) {
      await api("/api/push-conf", { method: "PUT", body: JSON.stringify(pushBody) });
    }
    await saveThreeState("/api/webhook-conf", webhookPayload());
    snapshot = fingerprint();
    toast("Connection settings saved");
    pushPreview.refresh();
    webhookPreview.refresh();
    kivePreview.refresh();
  };

  setLeaveGuard({
    isDirty: () => fingerprint() !== snapshot,
    save: saveConnection,
  });

  $("btn-save-kive").onclick = async () => {
    try {
      await saveConnection();
    } catch (e) {
      toast(e.message, "err");
    }
  };

  pushPreview.refresh();
  webhookPreview.refresh();
  kivePreview.refresh();
}
