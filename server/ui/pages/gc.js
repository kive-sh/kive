// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { api } from "../api.js";
import { runAction } from "../run-action.js";
import { state } from "../state.js";
import { $, esc } from "../ui-kit.js";

export async function renderGC() {
  const id = state.bucket.id;
  const bucketConf = await api(`/api/buckets/${id}/settings/bucket`).catch(() => ({}));
  const defaultRetain = Number.isFinite(Number(bucketConf.kv_retain_days))
    ? Number(bucketConf.kv_retain_days)
    : 7;
  $("app").innerHTML = `
    <div class="page-head">
      <div>
        <h1>Garbage collection</h1>
        <p class="lead">Clean removed workers, jobs, and stale KV (<span class="mono">kive gc</span>).</p>
      </div>
    </div>
    <div class="panel">
      <div class="panel-head"><h2 class="flush">What GC cleans</h2></div>
      <ul class="gc-clean-list">
        <li>Removed allocation trees under <span class="mono">jobs/&lt;job&gt;/</span></li>
        <li>KV for removed allocations and jobs with no active allocations</li>
        <li>Removed allocation and hash rows from the catalog</li>
        <li>Stale KV history older than <span class="mono">retain_days</span></li>
        <li>Old <span class="mono">logs/runs/</span> sessions (per <span class="mono">kive.conf</span>)</li>
      </ul>
    </div>
    <div class="panel">
      <div class="form-stack">
        <label class="field">retain_days
          <input id="gc-retain" type="number" min="0" value="${esc(String(defaultRetain))}" />
        </label>
        <p class="muted flush">Purge KV history older than this many days. Default from <span class="mono">kv_retain_days</span> in <span class="mono">workspace/bucket.conf</span>. Use <span class="mono">0</span> to purge all eligible history.</p>
        <div class="actions">
          <span class="btn-split health-split btn-split-start">
            <button type="button" class="btn btn-primary" id="btn-gc" data-ship-action>Run GC</button>
            <button type="button" class="btn btn-primary btn-split-toggle" aria-expanded="false" aria-haspopup="menu" aria-label="More GC options">▾</button>
            <div class="btn-split-menu hidden" role="menu">
              <button type="button" role="menuitem" id="btn-gc-delete-secrets" data-ship-action>GC (Delete secrets KV)</button>
            </div>
          </span>
        </div>
      </div>
    </div>
  `;

  const retainDays = () => {
    const retain = Number($("gc-retain").value);
    return Number.isFinite(retain) ? retain : defaultRetain;
  };

  const runGC = () =>
    runAction({
      bucketId: id,
      label: "GC",
      startedMessage: "GC started",
      request: () =>
        api(`/api/buckets/${id}/gc`, {
          method: "POST",
          body: JSON.stringify({ retain_days: retainDays() }),
        }),
    });

  const closeSplitMenu = (el) => {
    const menuRoot = el.closest(".btn-split");
    if (!menuRoot) return;
    menuRoot.querySelector(".btn-split-menu")?.classList.add("hidden");
    menuRoot.querySelector("[aria-haspopup='menu']")?.setAttribute("aria-expanded", "false");
  };

  $("btn-gc").onclick = async () => {
    try {
      await runGC();
    } catch {
      /* reported by runAction */
    }
  };

  $("btn-gc-delete-secrets").onclick = async (ev) => {
    closeSplitMenu(ev.currentTarget);
    try {
      await runAction({
        bucketId: id,
        label: "Build",
        startedMessage: "Build started (--delete-secrets-kv)",
        awaitPoll: true,
        request: () =>
          api(`/api/buckets/${id}/build`, {
            method: "POST",
            body: JSON.stringify({ delete_secrets_kv: true }),
          }),
        onSuccess: () => runGC(),
      });
    } catch {
      /* reported by runAction */
    }
  };
}
