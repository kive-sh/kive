// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { state } from "./state.js";

/**
 * Disable primary long-running action controls while this bucket has an active run.
 * Buttons marked with data-ship-gate stay disabled even when idle (unavailable action).
 */
export function syncShipBusy() {
  const busy = !!(
    state.runActive &&
    state.runBucketId &&
    state.bucket?.id === state.runBucketId &&
    state.runOp !== "health_check"
  );
  const nodes = document.querySelectorAll(
    "[data-act], [data-ship-action], #btn-gc, #btn-run-command, #btn-run-hooks, #btn-source-rollback, #btn-promo-force"
  );
  for (const el of nodes) {
    if (!(el instanceof HTMLButtonElement)) continue;
    if (el.hasAttribute("data-health-menu") || el.classList.contains("btn-split-toggle")) continue;
    el.disabled = busy || el.hasAttribute("data-ship-gate");
  }
}
