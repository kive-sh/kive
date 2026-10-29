// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

/** Shared unsaved-changes leave guard for edit pages. */

import { closeDialog, openDialog } from "./components/dialog.js";
import { toast } from "./kit.js";

let guard = null;
/** @type {Promise<boolean> | null} */
let pendingPrompt = null;

function $(id) {
  return document.getElementById(id);
}

function onBeforeUnload(ev) {
  if (!isLeaveGuardDirty()) return;
  ev.preventDefault();
  ev.returnValue = "";
}

export function isLeaveGuardDirty() {
  try {
    return !!(guard && typeof guard.isDirty === "function" && guard.isDirty());
  } catch {
    return false;
  }
}

/**
 * @param {{ isDirty: () => boolean, save: () => Promise<void> }} next
 */
export function setLeaveGuard(next) {
  window.removeEventListener("beforeunload", onBeforeUnload);
  if (!next || typeof next.isDirty !== "function" || typeof next.save !== "function") {
    guard = null;
    return;
  }
  guard = next;
  window.addEventListener("beforeunload", onBeforeUnload);
}

export function clearLeaveGuard() {
  window.removeEventListener("beforeunload", onBeforeUnload);
  guard = null;
  closeDialog("leave-guard-dialog");
  pendingPrompt = null;
}

function ensureLeaveModal() {
  let el = $("leave-guard-dialog");
  if (el) return el;
  el = document.createElement("div");
  el.id = "leave-guard-dialog";
  el.className = "modal-backdrop hidden";
  el.hidden = true;
  el.setAttribute("role", "dialog");
  el.setAttribute("aria-modal", "true");
  el.setAttribute("aria-labelledby", "leave-guard-title");
  el.setAttribute("aria-hidden", "true");
  el.innerHTML = `
    <div class="modal-card" role="document">
      <div class="panel-head flush">
        <h3 class="flush" id="leave-guard-title">Unsaved changes</h3>
      </div>
      <p class="muted flush">Save to keep your changes, or cancel to stay here.</p>
      <div class="form-actions">
        <button type="button" class="btn btn-primary" id="leave-guard-save">Save</button>
        <button type="button" class="btn btn-ghost" id="leave-guard-cancel">Cancel</button>
      </div>
    </div>`;
  document.body.appendChild(el);
  return el;
}

/**
 * @returns {Promise<boolean>} true if navigation may proceed
 */
export function confirmLeave() {
  if (!isLeaveGuardDirty()) return Promise.resolve(true);
  if (pendingPrompt) return pendingPrompt;

  pendingPrompt = new Promise((resolve) => {
    ensureLeaveModal();

    let settled = false;
    const finish = (ok) => {
      if (settled) return;
      settled = true;
      $("leave-guard-save")?.removeEventListener("click", onSave);
      $("leave-guard-cancel")?.removeEventListener("click", onCancel);
      closeDialog("leave-guard-dialog");
      pendingPrompt = null;
      resolve(ok);
    };

    const onCancel = () => finish(false);
    const onSave = async () => {
      const btn = $("leave-guard-save");
      if (btn) btn.disabled = true;
      try {
        await guard.save();
        finish(true);
      } catch (e) {
        if (btn) btn.disabled = false;
        if (e?.message) toast(e.message, "err");
      }
    };

    $("leave-guard-save")?.addEventListener("click", onSave);
    $("leave-guard-cancel")?.addEventListener("click", onCancel);

    openDialog("leave-guard-dialog", {
      focusId: "leave-guard-save",
      onClose: () => finish(false),
    });
  });

  return pendingPrompt;
}
