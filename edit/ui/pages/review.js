// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { api } from "../api.js";
import { loadHighlight } from "../components/highlight.js";
import { $, bindTabs, emptyStateHtml, esc, toast } from "../kit.js";

export async function renderReview() {
  const review = await api("/api/review").catch(() => ({ files: [] }));
  const files = Array.isArray(review.files) ? review.files : [];
  const gitDiff = review.git_diff || "";

  $("app").innerHTML = `
    <div class="page-head">
      <div>
        <h1>Review</h1>
        <p class="lead">Preview what you’ll commit and push. Edit on the other pages.</p>
      </div>
      <button type="button" class="btn btn-ghost" id="btn-review-reload">Refresh</button>
    </div>

    ${
      files.length
        ? `
    <div class="panel">
      <div class="tabs" id="review-tabs" role="tablist" aria-label="Review files">
        ${files
          .map(
            (f, i) => `
          <button type="button" class="tab${i === 0 ? " active" : ""}" data-review-tab="${esc(f.path)}" role="tab" aria-selected="${i === 0 ? "true" : "false"}">
            ${esc(f.path.split("/").pop() || f.path)}
            ${f.badge ? `<span class="badge">${esc(f.badge)}</span>` : ""}
          </button>`
          )
          .join("")}
        ${
          gitDiff
            ? `<button type="button" class="tab" data-review-tab="__git_diff__" role="tab" aria-selected="false">git diff</button>`
            : ""
        }
      </div>
      <div id="review-panel">
        <p class="muted section-note" id="review-path"></p>
        <div class="row mb-2">
          <button type="button" class="btn btn-ghost btn-sm" id="btn-copy-file">Copy</button>
        </div>
        <pre id="review-body" class="conf-editor" tabindex="0" aria-label="File contents"></pre>
      </div>
    </div>`
        : emptyStateHtml({
            title: "Nothing to review yet",
            body: "Add workers, jobs, or connection settings — then come back to see the conf Git will track.",
            actions: [
              { label: "Home", href: "#/", primary: true },
              { label: "Workers", href: "#/workers" },
            ],
          })
    }
  `;

  if (!files.length) {
    $("btn-review-reload")?.addEventListener("click", () => renderReview());
    return;
  }

  const byPath = new Map(files.map((f) => [f.path, f]));
  let active = files[0].path;
  let currentText = files[0].content || "";

  const show = async (tabId) => {
    active = tabId;
    const hl = await loadHighlight();
    const pathEl = $("review-path");
    const bodyEl = $("review-body");
    if (tabId === "__git_diff__") {
      pathEl.textContent = "git diff (staged + unstaged for UI-owned paths)";
      bodyEl.textContent = gitDiff || "(no diff)";
      currentText = gitDiff || "";
      return;
    }
    const f = byPath.get(tabId);
    if (!f) return;
    pathEl.innerHTML = `<span class="mono">${esc(f.path)}</span>${
      f.badge ? ` · <span class="badge">${esc(f.badge)}</span>` : ""
    }`;
    currentText = f.content || "";
    bodyEl.innerHTML = currentText ? hl(currentText) : `<span class="muted">(empty / missing)</span>`;
  };

  bindTabs({
    root: $("review-tabs") || $("app"),
    tabAttr: "review-tab",
    onChange: (tabId) => {
      show(tabId).catch((e) => toast(e.message, "err"));
    },
  });

  $("btn-copy-file").onclick = async () => {
    try {
      await navigator.clipboard.writeText(currentText || "");
      toast("Copied");
    } catch {
      toast("Copy failed", "err");
    }
  };

  $("btn-review-reload").onclick = () => renderReview();
  await show(active);
}
