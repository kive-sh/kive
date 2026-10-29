// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

/** Local UI helpers — server /shared/ui-kit.js imports server-only modules. */

export const $ = (id) => document.getElementById(id);

let liveTimer = 0;

export function esc(s) {
  return String(s ?? "")
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&#39;");
}

export function link(href, label, cls = "") {
  const current = cls.split(/\s+/).includes("active") ? ` aria-current="page"` : "";
  return `<a href="${esc(href)}" class="${esc(cls)}" data-link${current}>${esc(label)}</a>`;
}

export function toast(msg, kind = "") {
  const el = document.createElement("div");
  el.className = "toast " + kind;
  el.textContent = msg;
  el.setAttribute("role", kind === "err" ? "alert" : "status");
  $("toast-root")?.appendChild(el);
  setTimeout(() => el.remove(), kind === "err" ? 5200 : 3200);
}

export function announce(message, priority = "polite") {
  const el = $(priority === "assertive" ? "live-assertive" : "live-polite");
  if (!el || !message) return;
  clearTimeout(liveTimer);
  el.textContent = "";
  liveTimer = setTimeout(() => {
    el.textContent = String(message);
  }, 20);
}

export function clearStatus() {
  const bar = $("status-bar");
  if (!bar) return;
  bar.classList.remove("ok", "err", "run");
  bar.classList.add("idle");
  bar.dataset.kind = "";
  const title = $("status-title");
  const detail = $("status-detail");
  if (title) title.textContent = "Build";
  if (detail) {
    detail.textContent = "No active build";
    detail.title = "";
  }
}

export function setStatus(title, detail, kind) {
  const bar = $("status-bar");
  if (!bar) return;
  const detailText = detail || "";
  bar.classList.remove("hidden", "ok", "err", "run", "idle");
  if (kind) bar.classList.add(kind);
  else bar.classList.add("idle");
  bar.dataset.kind = kind || "";
  $("status-title").textContent = title;
  const detailEl = $("status-detail");
  detailEl.textContent = detailText;
  detailEl.title = detailText;
  if (kind === "err") announce([title, detail].filter(Boolean).join(": "), "assertive");
}

export function emptyStateHtml({ title, body = "", actions = [] }) {
  const acts = (Array.isArray(actions) ? actions : [])
    .map((a) => {
      const cls = a.primary ? "btn btn-primary" : "btn btn-ghost";
      if (a.href) {
        return `<a href="${esc(a.href)}" class="${cls}" data-link>${esc(a.label)}</a>`;
      }
      return `<button type="button" class="${cls}" data-empty-action="${esc(a.id || "")}">${esc(a.label)}</button>`;
    })
    .join("");
  return `<div class="teach-empty" role="status">
    <p class="teach-empty-title">${esc(title)}</p>
    ${body ? `<p class="teach-empty-body">${body}</p>` : ""}
    ${acts ? `<div class="teach-empty-actions">${acts}</div>` : ""}
  </div>`;
}

export function bindEmptyActions(root, handlers = {}) {
  if (!root) return;
  root.querySelectorAll("[data-empty-action]").forEach((btn) => {
    const id = btn.getAttribute("data-empty-action");
    if (!id || typeof handlers[id] !== "function") return;
    btn.addEventListener("click", () => handlers[id]());
  });
}

export function bindTabs({ root = document, tabAttr, paneAttr, onChange } = {}) {
  const tabSel = `[data-${tabAttr}]`;
  const paneSel = paneAttr ? `[data-${paneAttr}]` : null;
  const tabs = [...root.querySelectorAll(tabSel)];
  const show = (tabId) => {
    let activeBtn = null;
    tabs.forEach((btn) => {
      const on = btn.getAttribute(`data-${tabAttr}`) === tabId;
      btn.classList.toggle("active", on);
      btn.setAttribute("aria-selected", on ? "true" : "false");
      if (on) activeBtn = btn;
    });
    activeBtn?.scrollIntoView({ inline: "nearest", block: "nearest" });
    if (paneSel) {
      root.querySelectorAll(paneSel).forEach((pane) => {
        const on = pane.getAttribute(`data-${paneAttr}`) === tabId;
        pane.classList.toggle("hidden", !on);
        pane.hidden = !on;
      });
    }
    if (typeof onChange === "function") onChange(tabId);
  };
  const container = root.querySelector(tabSel)?.closest(".tabs") || root;
  container.addEventListener("click", (ev) => {
    const btn = ev.target.closest(tabSel);
    if (!btn || !container.contains(btn)) return;
    show(btn.getAttribute(`data-${tabAttr}`));
  });
  return { show };
}

export function debounce(fn, ms = 200) {
  let t = 0;
  return (...args) => {
    clearTimeout(t);
    t = setTimeout(() => fn(...args), ms);
  };
}

export function field(label, inputHtml) {
  return `<label class="field">${esc(label)}${inputHtml}</label>`;
}

export function threeStateHtml(name, state = "unset", labels = { unset: "Unset", off: "Off", on: "On" }) {
  const cur = state === "off" || state === "on" ? state : "unset";
  return `
    <div class="row-gap" role="radiogroup" aria-label="${esc(name)} state">
      ${["unset", "off", "on"]
        .map(
          (v) => `
        <label class="check-label">
          <input type="radio" name="${esc(name)}-state" value="${v}" ${cur === v ? "checked" : ""} />
          <span>${esc(labels[v] || v)}</span>
        </label>`
        )
        .join("")}
    </div>`;
}

export function readThreeState(name) {
  const el = document.querySelector(`input[name="${name}-state"]:checked`);
  return el?.value || "unset";
}
