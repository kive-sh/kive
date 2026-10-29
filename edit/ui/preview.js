// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { api } from "./api.js";
import { loadHighlight } from "./components/highlight.js";
import { $, bindTabs, debounce, esc } from "./kit.js";

function previewBodyHtml(id) {
  return `
    <p class="muted section-note" id="${esc(id)}-path">What Git will see</p>
    <pre id="${esc(id)}-body" class="conf-editor" tabindex="0" aria-label="Conf preview"></pre>`;
}

function previewTabsShell({ id, editHtml, editLabel, headHtml, fileTabsHtml, panel }) {
  const tabAttr = `${id}-tab`;
  const paneAttr = `${id}-pane`;
  const inner = `
      ${headHtml || ""}
      <div class="tabs" id="${esc(id)}-tabs" role="tablist">
        <button type="button" class="tab active" data-${tabAttr}="edit" role="tab" aria-selected="true">${esc(editLabel)}</button>
        ${fileTabsHtml || `<button type="button" class="tab" data-${tabAttr}="preview" role="tab" aria-selected="false">Preview</button>`}
      </div>
      <div data-${paneAttr}="edit">${editHtml}</div>
      <div data-${paneAttr}="preview" class="hidden" hidden>
        ${previewBodyHtml(id)}
      </div>`;
  if (panel === false) {
    return `<div id="${esc(id)}-wrap">${inner}</div>`;
  }
  return `<div class="panel" id="${esc(id)}-wrap">${inner}</div>`;
}

/**
 * Edit | Preview tabs wrapping a form and live conf output.
 * @param {{ id?: string, editHtml: string, editLabel?: string, headHtml?: string, panel?: boolean }} opts
 */
export function withPreviewTabs({
  id = "preview",
  editHtml,
  editLabel = "Edit",
  headHtml = "",
  panel = true,
}) {
  return previewTabsShell({ id, editHtml, editLabel, headHtml, panel });
}

/**
 * Edit tab plus one Preview tab per conf file (shared preview body).
 * @param {{ id?: string, editHtml: string, editLabel?: string, headHtml?: string, files: { id: string, label: string }[], panel?: boolean }} opts
 */
export function withFormAndFilePreviewTabs({
  id = "preview",
  editHtml,
  editLabel = "Edit",
  headHtml = "",
  files = [],
  panel = true,
}) {
  const tabAttr = `${id}-tab`;
  const fileTabsHtml = files
    .map(
      (f) =>
        `<button type="button" class="tab" data-${tabAttr}="${esc(f.id)}" role="tab" aria-selected="false">${esc(f.label)}</button>`
    )
    .join("");
  return previewTabsShell({ id, editHtml, editLabel, headHtml, fileTabsHtml, panel });
}

/**
 * Bind live preview + Edit/Preview tabs.
 * @param {{
 *   id?: string,
 *   kind: string | (() => string),
 *   buildPayload: () => object,
 *   ms?: number,
 *   files?: { id: string, label: string }[],
 * }} opts
 * When `files` is set, non-edit tabs switch `kind` and show the shared preview pane.
 */
export function bindPreview({ id = "preview", kind, buildPayload, ms = 280, files = null }) {
  const pathEl = $(`${id}-path`);
  const bodyEl = $(`${id}-body`);
  const wrap = $(`${id}-wrap`);
  const fileIds = Array.isArray(files) ? new Set(files.map((f) => f.id)) : null;
  let activeKind = typeof kind === "function" ? null : kind;
  let gen = 0;

  const resolveKind = () => {
    if (fileIds && activeKind) return activeKind;
    return typeof kind === "function" ? kind() : kind;
  };

  const refresh = debounce(async () => {
    const my = ++gen;
    try {
      const kindVal = resolveKind();
      const payload = buildPayload(kindVal) || {};
      const res = await api("/api/preview", {
        method: "POST",
        body: JSON.stringify({ kind: kindVal, ...payload }),
      });
      if (my !== gen) return;
      const hl = await loadHighlight();
      if (pathEl) {
        pathEl.innerHTML = res.path
          ? `<span class="mono">${esc(res.path)}</span>`
          : "What Git will see";
      }
      if (bodyEl) bodyEl.innerHTML = res.content ? hl(res.content) : `<span class="muted">(empty)</span>`;
    } catch (e) {
      if (my !== gen) return;
      if (bodyEl) bodyEl.innerHTML = `<span class="muted">${esc(e.message || "preview failed")}</span>`;
    }
  }, ms);

  if (wrap) {
    const tabAttr = `${id}-tab`;
    const paneAttr = `${id}-pane`;
    const editPane = wrap.querySelector(`[data-${paneAttr}="edit"]`);
    const previewPane = wrap.querySelector(`[data-${paneAttr}="preview"]`);

    bindTabs({
      root: wrap,
      tabAttr,
      onChange: (tabId) => {
        const isEdit = tabId === "edit";
        if (editPane) {
          editPane.classList.toggle("hidden", !isEdit);
          editPane.hidden = !isEdit;
        }
        if (previewPane) {
          const showPreview = !isEdit && (!fileIds || fileIds.has(tabId));
          previewPane.classList.toggle("hidden", !showPreview);
          previewPane.hidden = !showPreview;
        }
        if (fileIds && fileIds.has(tabId)) {
          activeKind = tabId;
          refresh();
        } else if (!isEdit && !fileIds) {
          refresh();
        }
      },
    });
  }

  return { refresh };
}
