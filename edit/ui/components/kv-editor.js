// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { closeDialog, openDialog } from "./dialog.js";
import { esc, toast } from "../kit.js";

/**
 * @param {string} key
 * @param {string} value
 * @param {{
 *   inputClass?: string,
 *   removeAttr?: string,
 *   describe?: (key: string) => string,
 *   placeholder?: string,
 * }} [opts]
 */
export function kvRowHtml(key, value, opts = {}) {
  const inputClass = opts.inputClass || "var-input";
  const removeAttr = opts.removeAttr || "data-remove-var";
  const desc = typeof opts.describe === "function" ? opts.describe(key) : "";
  const placeholder = opts.placeholder ?? "";
  return `
    <div class="var-row" data-var-row="${esc(key)}">
      <p class="var-row-key flush">
        <span class="mono">${esc(key)}</span>
        ${desc ? `<span class="muted"> · ${desc}</span>` : ""}
      </p>
      <div class="var-kv-grid var-kv-grid-single">
        <input class="mono ${esc(inputClass)} var-kv-val" data-var="${esc(key)}" value="${esc(value)}" placeholder="${esc(placeholder)}" autocomplete="off" aria-label="${esc(key)} value" />
        <button type="button" class="btn btn-ghost btn-sm var-kv-btn" ${removeAttr}="${esc(key)}">Remove</button>
      </div>
    </div>`;
}

/**
 * Bind a key/value list with optional add dialog.
 * @param {{
 *   hostId: string,
 *   emptyId: string,
 *   emptyText?: string,
 *   inputClass: string,
 *   removeAttr: string,
 *   addDialogId?: string,
 *   keyInputId?: string,
 *   valInputId?: string,
 *   showAddId?: string,
 *   hideAddIds?: string[],
 *   addBtnId?: string,
 *   describe?: (key: string) => string,
 *   placeholderFor?: (key: string) => string,
 *   onChange?: () => void,
 * }} opts
 */
export function bindKvEditor(opts) {
  const host = document.getElementById(opts.hostId);
  if (!host) {
    return {
      collect: () => ({}),
      ensureEmpty: () => {},
      setRows: () => {},
      closeAdd: () => {},
    };
  }

  const emptyText = opts.emptyText || "No overrides yet.";
  const inputSel = `.${opts.inputClass}`;

  const ensureEmpty = () => {
    if (host.querySelector(inputSel)) {
      host.querySelector(`#${opts.emptyId}`)?.remove();
      return;
    }
    if (!host.querySelector(`#${opts.emptyId}`)) {
      host.innerHTML = `<p class="muted flush" id="${esc(opts.emptyId)}">${esc(emptyText)}</p>`;
    }
  };

  const collect = () => {
    const out = {};
    host.querySelectorAll(inputSel).forEach((input) => {
      const k = input.getAttribute("data-var");
      if (!k) return;
      if (opts.inputClass === "var-input") {
        const v = (input.value || "").trim();
        if (v !== "") out[k] = v;
      } else {
        out[k] = input.value ?? "";
      }
    });
    return out;
  };

  const setRows = (entries) => {
    const keys = Object.keys(entries || {}).sort();
    host.innerHTML = keys.length
      ? keys
          .map((k) =>
            kvRowHtml(k, entries[k] ?? "", {
              inputClass: opts.inputClass,
              removeAttr: opts.removeAttr,
              describe: opts.describe,
              placeholder: opts.placeholderFor?.(k) ?? "",
            })
          )
          .join("")
      : `<p class="muted flush" id="${esc(opts.emptyId)}">${esc(emptyText)}</p>`;
  };

  const notify = () => {
    if (typeof opts.onChange === "function") opts.onChange();
  };

  host.addEventListener("click", (ev) => {
    const btn = ev.target.closest(`[${opts.removeAttr}]`);
    if (!btn || !host.contains(btn)) return;
    btn.closest("[data-var-row]")?.remove();
    ensureEmpty();
    notify();
  });

  host.addEventListener("input", (ev) => {
    if (ev.target.classList?.contains(opts.inputClass)) notify();
  });

  let closeAdd = () => {};
  if (opts.addDialogId && opts.keyInputId && opts.valInputId) {
    const clearInputs = () => {
      const k = document.getElementById(opts.keyInputId);
      const v = document.getElementById(opts.valInputId);
      if (k) k.value = "";
      if (v) v.value = "";
    };

    closeAdd = () => {
      closeDialog(opts.addDialogId);
      clearInputs();
    };

    const openAdd = () => {
      openDialog(opts.addDialogId, {
        focusId: opts.keyInputId,
        onClose: clearInputs,
      });
    };

    if (opts.showAddId) {
      document.getElementById(opts.showAddId)?.addEventListener("click", openAdd);
    }
    for (const id of opts.hideAddIds || []) {
      document.getElementById(id)?.addEventListener("click", closeAdd);
    }
    document.getElementById(opts.addBtnId)?.addEventListener("click", () => {
      const k = (document.getElementById(opts.keyInputId)?.value || "").trim();
      const v = (document.getElementById(opts.valInputId)?.value || "").trim();
      if (!k) {
        toast(opts.inputClass === "bucket-var" ? "Enter a key" : "Enter a variable name");
        return;
      }
      if (host.querySelector(`[data-var="${CSS.escape(k)}"]`)) {
        toast(opts.inputClass === "bucket-var" ? "Key already listed" : "Variable already listed");
        return;
      }
      host.querySelector(`#${opts.emptyId}`)?.remove();
      host.insertAdjacentHTML(
        "beforeend",
        kvRowHtml(k, v, {
          inputClass: opts.inputClass,
          removeAttr: opts.removeAttr,
          describe: opts.describe,
          placeholder: opts.placeholderFor?.(k) ?? "",
        })
      );
      closeAdd();
      notify();
    });
  }

  return { collect, ensureEmpty, setRows, closeAdd };
}
