// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { api } from "../api.js";
import { bindKvEditor } from "../components/kv-editor.js";
import { $, esc, toast } from "../kit.js";
import { setLeaveGuard } from "../leave-guard.js";
import { bindPreview, withPreviewTabs } from "../preview.js";

export async function renderBucket() {
  const conf = (await api("/api/bucket-conf").catch(() => ({}))) || {};
  const vars = conf.vars && typeof conf.vars === "object" ? conf.vars : {};
  const varKeys = Object.keys(vars).sort();

  $("app").innerHTML = `
    <div class="page-head">
      <div>
        <h1>Bucket</h1>
        <p class="lead">Settings shared by every job in this bucket.</p>
      </div>
      <div class="row-gap">
        <button type="button" class="btn btn-primary" id="btn-save-bucket">Save</button>
      </div>
    </div>

    ${withPreviewTabs({
      id: "preview",
      editHtml: `
      <div class="form-stack">
        <div>
          <h2 class="flush">Data retention</h2>
          <p class="muted flush">How long stored key-value data is kept.</p>
        </div>
        <label class="field">KV retain days
          <input id="b-kv-retain" type="number" min="0" class="mono" value="${esc(conf.kv_retain_days ?? "")}" />
        </label>
      </div>

      <div class="form-stack job-vars-section">
        <div>
          <h2 class="flush">Variables</h2>
          <p class="muted flush">Values kits can read from this bucket.</p>
        </div>
        <div class="row-gap">
          <button type="button" class="btn btn-ghost btn-sm" id="btn-show-add-bvar">Add variable</button>
        </div>
        <div id="bucket-vars" class="vars-rows">
          ${
            varKeys.length
              ? varKeys
                  .map(
                    (k) => `
            <div class="var-row" data-var-row="${esc(k)}">
              <p class="var-row-key flush">
                <span class="mono">${esc(k)}</span>
              </p>
              <div class="var-kv-grid var-kv-grid-single">
                <input class="mono bucket-var var-kv-val" data-var="${esc(k)}" value="${esc(vars[k] ?? "")}" autocomplete="off" aria-label="${esc(k)} value" />
                <button type="button" class="btn btn-ghost btn-sm var-kv-btn" data-remove-bvar="${esc(k)}">Remove</button>
              </div>
            </div>`
                  )
                  .join("")
              : `<p class="muted flush" id="bucket-vars-empty">No variables yet.</p>`
          }
        </div>
      </div>

      <div class="modal-backdrop hidden" id="bucket-vars-add" role="dialog" aria-modal="true" aria-labelledby="bucket-vars-add-title" hidden>
        <div class="modal-card" role="document">
          <div class="panel-head flush">
            <h3 class="flush" id="bucket-vars-add-title">Add variable</h3>
            <button type="button" class="btn btn-ghost btn-sm" id="btn-hide-add-bvar">Close</button>
          </div>
          <div class="form-stack">
            <label class="field">Key
              <input id="bv-key" class="mono" placeholder="NAME" autocomplete="off" />
            </label>
            <label class="field">Value
              <input id="bv-val" class="mono" placeholder="value" autocomplete="off" />
            </label>
            <div class="form-actions">
              <button type="button" class="btn btn-primary" id="btn-add-bvar">Add</button>
              <button type="button" class="btn btn-ghost" id="btn-cancel-add-bvar">Cancel</button>
            </div>
          </div>
        </div>
      </div>`,
    })}
  `;

  const preview = bindPreview({
    kind: "bucket",
    buildPayload: () => payload(),
  });

  const kv = bindKvEditor({
    hostId: "bucket-vars",
    emptyId: "bucket-vars-empty",
    emptyText: "No variables yet.",
    inputClass: "bucket-var",
    removeAttr: "data-remove-bvar",
    addDialogId: "bucket-vars-add",
    keyInputId: "bv-key",
    valInputId: "bv-val",
    showAddId: "btn-show-add-bvar",
    hideAddIds: ["btn-hide-add-bvar", "btn-cancel-add-bvar"],
    addBtnId: "btn-add-bvar",
    onChange: () => preview.refresh(),
  });

  const payload = () => {
    const raw = ($("b-kv-retain")?.value || "").trim();
    return {
      kv_retain_days: raw,
      vars: kv.collect(),
    };
  };

  const fingerprint = () => JSON.stringify(payload());
  let snapshot = fingerprint();

  const saveBucket = async () => {
    await api("/api/bucket-conf", { method: "PUT", body: JSON.stringify(payload()) });
    snapshot = fingerprint();
    toast("Bucket conf saved");
    preview.refresh();
  };

  setLeaveGuard({
    isDirty: () => fingerprint() !== snapshot,
    save: saveBucket,
  });

  $("b-kv-retain")?.addEventListener("input", () => preview.refresh());

  $("btn-save-bucket").onclick = async () => {
    try {
      await saveBucket();
    } catch (e) {
      toast(e.message, "err");
    }
  };

  preview.refresh();
}
