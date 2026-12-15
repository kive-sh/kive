// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { api } from "../api.js";
import { runAction } from "../run-action.js";
import { syncShipBusy } from "../ship-busy.js";
import { state } from "../state.js";
import { $, emptyStateHtml, esc, toast } from "../ui-kit.js";

function isCliHook(row) {
  const event = String(row?.executed_on || "").trim();
  return event === "cli";
}

/** One non-empty line per positional argument (cli hooks only). */
function parseHookArgs(raw) {
  return String(raw || "")
    .split("\n")
    .map((s) => s.trim())
    .filter(Boolean);
}

export async function renderHooks() {
  const id = state.bucket.id;
  const base = `#/buckets/${id}`;
  const rows = await api(`/api/buckets/${id}/cat/hooks`).catch(() => []);
  const cliRows = (Array.isArray(rows) ? rows : []).filter(isCliHook);

  const hooksByJob = new Map();
  const allHookSet = new Set();
  for (const row of cliRows) {
    const hook = String(row.hook_name || "").trim();
    const job = String(row.job || "").trim();
    if (!hook || !job) continue;
    if (!hooksByJob.has(job)) hooksByJob.set(job, new Set());
    hooksByJob.get(job).add(hook);
    allHookSet.add(hook);
  }

  const allJobs = [...hooksByJob.keys()].sort();
  const allHooks = [...allHookSet].sort();
  const hasCatalog = allJobs.length > 0;

  const jobOptions = hasCatalog
    ? `<option value="">All jobs</option>` +
      allJobs.map((j) => `<option value="${esc(j)}">${esc(j)}</option>`).join("")
    : `<option value="" disabled>No jobs with cli hooks</option>`;

  $("app").innerHTML = `
    <div class="page-head">
      <div>
        <h1>Hooks</h1>
        <p class="lead">Run a <span class="mono">cli</span> manifest hook (<span class="mono">kive hooks</span>). Output streams in Activity.</p>
      </div>
    </div>
    ${
      hasCatalog
        ? ""
        : `<div class="empty-host">${emptyStateHtml({
            title: "No CLI hooks yet",
            body: `Hooks appear when a job manifest defines <span class="mono">cli</span> hooks.`,
            actions: [
              { label: "Go to Home", href: `${base}/overview`, primary: true },
              { label: "Jobs", href: `${base}/jobs` },
            ],
          })}</div>`
    }
    <div class="panel${hasCatalog ? "" : " hidden"}">
      <div class="form-stack">
        <label class="field">Job
          <select id="hk-job" ${hasCatalog ? "" : "disabled"}>${jobOptions}</select>
        </label>
        <label class="field">Hook
          <select id="hk-hook" ${hasCatalog ? "" : "disabled"}>
            <option value="" disabled>Select a job</option>
          </select>
        </label>
        <p class="muted flush" id="hk-job-help">Runs on the selected job only.</p>
        <label class="field">Arguments
          <textarea id="hk-args" rows="3" placeholder="dry-run&#10;--force" spellcheck="false"></textarea>
        </label>
        <p class="muted flush">One argument per line.</p>
        <label class="check-label"><input type="checkbox" id="hk-less-verbose" checked /> Less verbose</label>
        <div class="actions">
          <button type="button" class="btn btn-primary" id="btn-run-hooks" data-ship-action ${hasCatalog ? "" : "disabled data-ship-gate"}>Run</button>
        </div>
      </div>
    </div>
  `;

  if (!hasCatalog) return;

  const jobSelect = $("hk-job");
  const hookSelect = $("hk-hook");
  const jobHelp = $("hk-job-help");
  const runBtn = $("btn-run-hooks");

  const refreshHooks = () => {
    const job = jobSelect.value;
    const allMode = job === "";

    if (allMode) {
      jobHelp.innerHTML = `Runs on every job with this <span class="mono">cli</span> hook.`;
    } else {
      jobHelp.textContent = "Runs on the selected job only.";
    }

    const prevHook = hookSelect.value;
    const hooks = allMode ? allHooks : [...(hooksByJob.get(job) || [])].sort();

    if (!hooks.length) {
      hookSelect.innerHTML = `<option value="" disabled>No cli hooks</option>`;
      hookSelect.disabled = true;
      runBtn.toggleAttribute("data-ship-gate", true);
      syncShipBusy();
      return;
    }

    hookSelect.disabled = false;
    hookSelect.innerHTML = hooks.map((h) => {
      const row = cliRows.find((r) => String(r.hook_name || "").trim() === h && (allMode || String(r.job || "").trim() === job));
      const desc = String(row?.description || "").trim();
      const label = desc ? `${h} — ${desc}` : h;
      return `<option value="${esc(h)}">${esc(label)}</option>`;
    }).join("");
    if (prevHook && hooks.includes(prevHook)) {
      hookSelect.value = prevHook;
    }
    runBtn.toggleAttribute("data-ship-gate", false);
    syncShipBusy();
  };

  jobSelect.value = allJobs[0];
  jobSelect.onchange = refreshHooks;
  refreshHooks();

  runBtn.onclick = async () => {
    const hook = (hookSelect.value || "").trim();
    if (!hook) {
      toast("Select a hook", "err");
      return;
    }
    const job = (jobSelect.value || "").trim();
    const verbose = !$("hk-less-verbose").checked;
    const args = parseHookArgs($("hk-args").value);
    try {
      await runAction({
        bucketId: id,
        label: "Hooks",
        startedMessage: "Hooks started",
        request: () => {
          const body = { hook, job, verbose };
          if (args.length) body.args = args;
          return api(`/api/buckets/${id}/hooks`, {
            method: "POST",
            body: JSON.stringify(body),
          });
        },
      });
    } catch {
      /* reported by runAction */
    }
  };
}
