// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { api } from "../api.js";
import { runAction } from "../run-action.js";
import { state } from "../state.js";
import { $, emptyStateHtml, esc, toast } from "../ui-kit.js";

export async function renderRunCommand() {
  const id = state.bucket.id;
  const base = `#/buckets/${id}`;
  const [workers, scripts] = await Promise.all([
    api(`/api/buckets/${id}/cat/workers`).catch(() => []),
    api(`/api/buckets/${id}/run_command/scripts`).catch(() => []),
  ]);
  const workerList = Array.isArray(workers) ? workers : [];
  const hosts = workerList.map((w) => w.worker_ip).filter(Boolean);
  const labelSet = new Set();
  for (const w of workerList) {
    for (const l of w.labels || []) {
      if (l) labelSet.add(String(l));
    }
  }
  const labels = [...labelSet].sort();
  const scriptNames = Array.isArray(scripts) ? scripts : [];
  const noWorkers = !hosts.length;

  $("app").innerHTML = `
    <div class="page-head">
      <div>
        <h1>Run command</h1>
        <p class="lead">Run a shell command on workers over SSH (<span class="mono">kive run_command</span>). Output streams in Activity.</p>
      </div>
    </div>
    ${
      noWorkers
        ? `<div class="empty-host">${emptyStateHtml({
            title: "No workers to target",
            body: `Push workers and Build on Home so hosts appear here. You can still type a command once workers exist.`,
            actions: [
              { label: "Go to Workers", href: `${base}/workers`, primary: true },
              { label: "Home", href: `${base}/overview` },
            ],
          })}</div>`
        : ""
    }
    <div class="panel">
      <div class="form-stack">
        <label class="field">Saved script
          <select id="rc-script">
            <option value="">— none —</option>
            ${scriptNames.map((n) => `<option value="${esc(n)}">${esc(n)}</option>`).join("")}
          </select>
        </label>
        <p class="muted flush">Scripts live in <span class="mono">workspace/commands/&lt;name&gt;.sh</span> and arrive via <span class="mono">kive push</span>.</p>
        <label class="field">Command
          <textarea id="rc-command" rows="4" placeholder="uptime" spellcheck="false"></textarea>
        </label>
        <p class="muted flush">Use a saved script or type a command — not both. CWD is the bucket dir when deployed.</p>
        <div class="form-row">
          <label class="field">Workers
            <input id="rc-workers" placeholder="all workers" />
          </label>
          <label class="field">Labels
            <input id="rc-labels" placeholder="optional labels" />
          </label>
        </div>
        <p class="muted flush">Workers or labels — not both. Comma-separated.</p>
        ${hosts.length ? `<div class="chip-row" id="rc-host-chips">${hosts.map((h) => `<button type="button" class="chip" data-host="${esc(h)}">${esc(h)}</button>`).join("")}</div>` : ""}
        ${labels.length ? `<div class="chip-row" id="rc-label-chips">${labels.map((l) => `<button type="button" class="chip" data-label="${esc(l)}">${esc(l)}</button>`).join("")}</div>` : ""}
        <label class="field"><span id="rc-concurrency-label">Concurrency</span>
          <input id="rc-concurrency" type="number" min="1" value="1" />
        </label>
        <div class="form-row form-row-spaced">
          <label class="check-label"><input type="checkbox" id="rc-rolling" /> Rolling patch</label>
          <label class="check-label"><input type="checkbox" id="rc-health" /> Health check after each batch (wait until pass)</label>
          <label class="check-label"><input type="checkbox" id="rc-ignore" /> Ignore failure</label>
        </div>
        <p class="muted flush" id="rc-rolling-help">Stop deployed jobs on each wave, run the command, wait for SSH, start those jobs, and wait for health before the next wave. Hosts still come from Workers or Labels. Wave size follows each job's max_concurrent_restarts.</p>
        <div class="actions">
          <button type="button" class="btn btn-primary" id="btn-run-command" data-ship-action>Run</button>
        </div>
      </div>
    </div>
  `;

  const workersInput = $("rc-workers");
  const labelsInput = $("rc-labels");
  const health = $("rc-health");
  const ignore = $("rc-ignore");
  const rolling = $("rc-rolling");
  const concurrencyInput = $("rc-concurrency");
  const concurrencyLabel = $("rc-concurrency-label");
  const scriptSelect = $("rc-script");
  const commandInput = $("rc-command");
  let concurrencyEdited = false;

  const syncRolling = () => {
    const on = rolling.checked;
    health.disabled = on;
    ignore.disabled = on;
    if (on) {
      health.checked = false;
      ignore.checked = false;
      concurrencyLabel.textContent = "Max hosts per wave";
      concurrencyInput.min = "0";
      concurrencyInput.placeholder = "per job";
      if (!concurrencyEdited && concurrencyInput.value === "1") concurrencyInput.value = "";
    } else {
      concurrencyLabel.textContent = "Concurrency";
      concurrencyInput.min = "1";
      concurrencyInput.placeholder = "";
      if (!concurrencyInput.value) concurrencyInput.value = "1";
    }
  };
  rolling.onchange = syncRolling;
  concurrencyInput.addEventListener("input", () => {
    concurrencyEdited = true;
  });

  const appendCSV = (input, value) => {
    const cur = (input.value || "").split(",").map((s) => s.trim()).filter(Boolean);
    if (!cur.includes(value)) cur.push(value);
    input.value = cur.join(",");
  };

  scriptSelect.onchange = () => {
    if (scriptSelect.value) commandInput.value = "";
  };
  commandInput.addEventListener("input", () => {
    if ((commandInput.value || "").trim()) scriptSelect.value = "";
  });

  $("rc-host-chips")?.querySelectorAll("[data-host]").forEach((btn) => {
    btn.onclick = () => {
      labelsInput.value = "";
      appendCSV(workersInput, btn.getAttribute("data-host"));
    };
  });
  $("rc-label-chips")?.querySelectorAll("[data-label]").forEach((btn) => {
    btn.onclick = () => {
      workersInput.value = "";
      appendCSV(labelsInput, btn.getAttribute("data-label"));
    };
  });

  $("btn-run-command").onclick = async () => {
    const command = (commandInput.value || "").trim();
    const script = (scriptSelect.value || "").trim();
    if (command && script) {
      toast("Use a saved script or a command, not both", "err");
      return;
    }
    if (!command && !script) {
      toast("Choose a saved script or enter a command", "err");
      return;
    }
    const workersCSV = (workersInput.value || "").trim();
    const labelsCSV = (labelsInput.value || "").trim();
    if (workersCSV && labelsCSV) {
      toast("Use workers or labels, not both", "err");
      return;
    }
    let concurrency = Number(concurrencyInput.value);
    if (rolling.checked && (concurrencyInput.value || "").trim() === "") {
      concurrency = 0;
    } else if (!Number.isFinite(concurrency) || concurrency < 1) {
      concurrency = rolling.checked ? 0 : 1;
    }
    try {
      await runAction({
        bucketId: id,
        label: script ? `run_command ${script}` : "run_command",
        awaitPoll: true,
        request: () => {
          const body = {
            workers: workersCSV,
            labels: labelsCSV,
            concurrency,
            health_check: health.checked,
            ignore_failure: ignore.checked,
          };
          if (rolling.checked) body.rolling = true;
          if (script) body.script = script;
          else body.command = command;
          return api(`/api/buckets/${id}/run_command`, {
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
