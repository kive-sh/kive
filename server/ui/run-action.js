// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { assertExclusiveIdle } from "./exclusive.js";
import { openLogsPanel, pollRun, resumeActiveRun } from "./logs.js";
import { state } from "./state.js";
import {
  $,
  formatRunError,
  releaseStatusHold,
  setStatus,
  setStatusRecovery,
  toast,
} from "./ui-kit.js";

export { syncShipBusy } from "./ship-busy.js";

function isExclusiveBusy(err) {
  return !!(err && (err.exclusiveBusy || /exclusive operation is already running/i.test(String(err.message || ""))));
}

/**
 * Guided recovery for failed / blocked run actions.
 * @param {string} label
 * @param {unknown} err
 * @param {string} [bucketId]
 */
export function reportRunActionError(label, err, bucketId) {
  const message = err && typeof err === "object" && "message" in err ? String(err.message) : String(err || "");
  const { summary, detail } = formatRunError(message);
  setStatus(label, summary || message || "Action failed", "err");
  const detailEl = $("status-detail");
  if (detailEl && detail) detailEl.title = detail;
  toast(summary || message || "Action failed", "err");

  const actions = [];
  if (isExclusiveBusy(err)) {
    actions.push({
      label: "Attach",
      run: () => {
        const id = bucketId || state.bucket?.id;
        if (!id) return;
        const runId = err && typeof err === "object" && err.runId ? String(err.runId) : "";
        if (runId) pollRun(id, runId, err && typeof err === "object" ? err.op : undefined);
        else resumeActiveRun(id);
        openLogsPanel();
      },
    });
  } else if (state.lastRunAction?.retry) {
    actions.push({
      label: "Retry",
      run: () => {
        const retry = state.lastRunAction?.retry;
        if (retry) retry().catch(() => {});
      },
    });
  }
  actions.push({
    label: "Open Activity",
    run: () => openLogsPanel(),
  });
  setStatusRecovery(actions);
}

/**
 * Shared path for long-running bucket ops: exclusive → POST → toast → pollRun.
 *
 * @param {{
 *   bucketId: string,
 *   label: string,
 *   request: () => Promise<{ run_id?: string }>,
 *   exclusive?: boolean,
 *   awaitPoll?: boolean,
 *   startedMessage?: string,
 *   onSuccess?: () => unknown | Promise<unknown>,
 * }} opts
 */
export async function runAction(opts) {
  const {
    bucketId,
    label,
    request,
    exclusive = true,
    op,
    awaitPoll = false,
    startedMessage,
    onSuccess,
  } = opts;

  const invoke = async () => {
    // A new action supersedes whatever failure is holding the bar.
    releaseStatusHold();
    try {
      if (exclusive) await assertExclusiveIdle(bucketId);
      const r = await request();
      if (!r?.run_id) throw new Error("no run_id returned");
      state.lastRunAction = { retry: () => runAction(opts) };
      toast(startedMessage || `${label} started`);
      const done = pollRun(bucketId, r.run_id, op || (exclusive ? undefined : "health_check")).then(async () => {
        if (typeof onSuccess === "function") await onSuccess();
      });
      if (awaitPoll) await done;
      else done.catch(() => {});
      return r;
    } catch (e) {
      reportRunActionError(label, e, bucketId);
      throw e;
    }
  };

  return invoke();
}
