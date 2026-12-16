// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { api } from "../api.js";
import { navigate } from "../router.js";
import { state } from "../state.js";
import { $, bindEmptyActions, emptyStateHtml, esc, setStatus, toast } from "../ui-kit.js";

export async function renderHome() {
  state.buckets = await api("/api/buckets");
  const buckets = [...state.buckets].sort((a, b) => {
    const p = String(a.project || "").localeCompare(String(b.project || ""));
    if (p) return p;
    return String(a.name || "").localeCompare(String(b.name || ""));
  });
  const projects = [...new Set(buckets.map((b) => b.project || "").filter(Boolean))].sort();

  $("app").innerHTML = `
    <div class="page-head">
      <div>
        <h1>Buckets</h1>
        <p class="lead">Open a bucket to build, deploy, and manage workers.</p>
      </div>
      <button type="button" class="btn btn-ghost" id="btn-show-create">New bucket</button>
    </div>
    <div class="panel create-panel hidden" id="create-panel">
      <div class="panel-head"><h2>New bucket</h2></div>
      <div class="row">
        <label class="field">Project <input id="new-project" placeholder="payments" /></label>
        <label class="field">Bucket <input id="new-name" placeholder="prod" /></label>
        <button type="button" class="btn" id="btn-create">Create</button>
        <button type="button" class="btn btn-ghost" id="btn-cancel-create">Cancel</button>
      </div>
    </div>
    ${
      buckets.length
        ? `<div class="toolbar-row home-filter-row">
      <label class="sr-only" for="home-q">Search buckets</label>
      <input id="home-q" type="search" placeholder="Search project or bucket" />
      ${
        projects.length > 1
          ? `<label class="sr-only" for="home-project">Filter project</label>
      <select id="home-project" aria-label="Filter project">
        <option value="">All projects</option>
        ${projects.map((p) => `<option value="${esc(p)}">${esc(p)}</option>`).join("")}
      </select>`
          : ""
      }
    </div>`
        : ""
    }
    <div class="bucket-card-list" id="bucket-list"></div>
  `;

  const list = $("bucket-list");

  const openCreate = () => {
    const panel = $("create-panel");
    panel.classList.remove("hidden");
    $("new-project").focus();
  };

  const paintList = () => {
    const q = ($("home-q")?.value || "").trim().toLowerCase();
    const project = ($("home-project")?.value || "").trim();
    let filtered = buckets;
    if (project) filtered = filtered.filter((b) => String(b.project || "") === project);
    if (q) {
      filtered = filtered.filter((b) => {
        const hay = `${b.project || ""} ${b.name || ""} ${b.id || ""}`.toLowerCase();
        return hay.includes(q);
      });
    }

    if (!buckets.length) {
      list.innerHTML = emptyStateHtml({
        title: "No buckets yet",
        body: "A bucket is an isolated workspace (project + name) for push, build, and deploy. Create one to get started.",
        actions: [{ label: "New bucket", id: "new-bucket", primary: true }],
      });
      bindEmptyActions(list, { "new-bucket": openCreate });
      return;
    }

    if (!filtered.length) {
      list.innerHTML = `<div class="teach-empty" role="status"><p class="teach-empty-title">No buckets match</p><p class="teach-empty-body">Try another project filter or search.</p></div>`;
      return;
    }

    const multiProject = projects.length > 1 && !project;
    list.innerHTML = "";
    let lastProject = null;
    for (const e of filtered) {
      const proj = e.project || "—";
      if (multiProject && proj !== lastProject) {
        lastProject = proj;
        const h = document.createElement("div");
        h.className = "bucket-group-label";
        h.textContent = proj;
        list.appendChild(h);
      }
      const id = e.id || "";
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "bucket-card";
      btn.innerHTML = `
        <div class="bucket-card-main">
          <div class="bucket-card-kicker">${esc(e.project || "—")}</div>
          <div class="bucket-card-title">${esc(e.name || "—")}</div>
          <div class="bucket-card-id mono muted">${esc(id || "—")}</div>
        </div>
        <div class="bucket-card-meta">
          <span class="muted">generation <span class="mono">${esc(e.generation ?? "—")}</span></span>
        </div>`;
      btn.onclick = () => navigate(`#/buckets/${e.id}/overview`);
      list.appendChild(btn);
    }
  };

  paintList();
  $("home-q")?.addEventListener("input", paintList);
  $("home-project")?.addEventListener("change", paintList);

  const panel = $("create-panel");
  $("btn-show-create").onclick = openCreate;
  $("btn-cancel-create").onclick = () => panel.classList.add("hidden");

  $("btn-create").onclick = async () => {
    try {
      const body = { project: $("new-project").value.trim(), name: $("new-name").value.trim() };
      if (!body.project || !body.name) throw new Error("project and bucket name required");
      const bucket = await api(`/api/buckets`, { method: "POST", body: JSON.stringify(body) });
      toast("Bucket created");
      navigate(`#/buckets/${bucket.id}/overview`);
    } catch (e) {
      setStatus("Create failed", e.message, "err");
      toast(e.message, "err");
    }
  };
}
