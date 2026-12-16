// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { api } from "./api.js";
import { state } from "./state.js";

export class ExclusiveBusyError extends Error {
  /**
   * @param {string} message
   * @param {{ op?: string, runId?: string }} [opts]
   */
  constructor(message, opts = {}) {
    super(message);
    this.name = "ExclusiveBusyError";
    this.exclusiveBusy = true;
    this.op = opts.op || "";
    this.runId = opts.runId || "";
  }
}

/**
 * Throws if another async run is already active for this bucket (Activity / runs list).
 * Runs in other buckets do not block this bucket.
 *
 * @param {string} bucketId
 */
function isExclusiveOp(op) {
  return op !== "health_check";
}

export async function assertExclusiveIdle(bucketId) {
  if (state.runActive && state.runBucketId === bucketId && isExclusiveOp(state.runOp)) {
    const op = state.runOp || "run";
    throw new ExclusiveBusyError(`another exclusive operation is already running (${op})`, {
      op,
      runId: state.runId || "",
    });
  }

  const runs = await api(`/api/buckets/${bucketId}/runs`).catch(() => []);
  const busy = (Array.isArray(runs) ? runs : []).find(
    (r) => r && r.status === "running" && isExclusiveOp(r.op)
  );
  if (busy) {
    throw new ExclusiveBusyError(
      `another exclusive operation is already running (${busy.op || "run"})`,
      { op: busy.op || "run", runId: busy.id || "" }
    );
  }
}
