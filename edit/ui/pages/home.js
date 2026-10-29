// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { api } from "../api.js";
import { $, emptyStateHtml, esc } from "../kit.js";

export async function renderHome() {
  const guide = await api("/api/guide").catch((e) => {
    throw e;
  });
  const items = Array.isArray(guide.items) ? guide.items : [];
  let next = guide.next_action || null;
  if (typeof next === "string") {
    next = items.find((i) => i.id === next) || { id: next, label: next };
  }
  const allOk = items.length > 0 && items.every((i) => i.ok);
  const done = items.filter((i) => i.ok).length;
  const push = guide.push || {};
  const ssh = Boolean(guide.ssh_key);

  if (items.length === 0) {
    $("app").innerHTML = `
      <div class="page-head">
        <div>
          <h1>Setup</h1>
          <p class="lead">Finish setup, then validate this bucket.</p>
        </div>
      </div>
      ${emptyStateHtml({
        title: "No guide items",
        body: "The edit API returned an empty checklist.",
        actions: [{ label: "Add a worker", href: "#/workers", primary: true }],
      })}
    `;
    return;
  }

  const hero = next
    ? `<div class="panel create-panel">
      <div class="panel-head">
        <div class="panel-head-stack">
          <h2 class="flush">Next</h2>
          <p class="muted flush">${esc(next.label || next.id || "Continue setup")}</p>
        </div>
        ${
          next.href
            ? `<a class="btn btn-primary" href="${esc(next.href)}" data-link>${esc(next.cta || "Open")}</a>`
            : ""
        }
      </div>
    </div>`
    : allOk
      ? `<div class="panel create-panel">
      <div class="panel-head">
        <div class="panel-head-stack">
          <h2 class="flush">Ready to validate</h2>
          <p class="muted flush">Checklist looks good. Run Validate in the top bar, then push from the CLI when the build is clean.</p>
        </div>
      </div>
    </div>`
      : "";

  const checklistRows = items
    .map((it) => {
      const label = it.href
        ? `<a href="${esc(it.href)}" data-link>${esc(it.label || it.id)}</a>`
        : `<span>${esc(it.label || it.id)}</span>`;
      const cta =
        !it.ok && it.href && it.cta
          ? `<a class="btn btn-ghost btn-sm" href="${esc(it.href)}" data-link>${esc(it.cta)}</a>`
          : "";
      return `<li class="guide-row">
        <div class="guide-row-main">
          <span class="badge ${it.ok ? "ok" : "warn"}">${it.ok ? "ok" : "todo"}</span>
          ${label}
        </div>
        ${cta}
      </li>`;
    })
    .join("");

  $("app").innerHTML = `
    <div class="page-head">
      <div>
        <h1>Setup</h1>
        <p class="lead">${done} of ${items.length} ready. ${
          allOk
            ? "Validate this bucket, then push from the CLI."
            : "Finish setup, then validate this bucket."
        }</p>
      </div>
    </div>

    ${hero}

    <div class="panel">
      <div class="panel-head"><h2 class="flush">Checklist</h2></div>
      <ul class="guide-list" id="guide-list">${checklistRows}</ul>
      <p class="muted section-note mt-3">Connection</p>
      <dl class="kv-meta">
        <div class="kv-meta-row"><dt>Access key</dt><dd>${
          ssh ? `<span class="badge ok">ready</span>` : `<span class="badge warn">needed</span>`
        }</dd></div>
        <div class="kv-meta-row"><dt>Push target</dt><dd class="mono">${
          push.present
            ? esc(`${push.server || "?"} → ${push.bucket_id || "?"}`)
            : "not set"
        }</dd></div>
      </dl>
      <p class="muted section-note">Validate (top bar) runs a full local build. Unsaved form changes are saved first.</p>
    </div>
  `;
}
