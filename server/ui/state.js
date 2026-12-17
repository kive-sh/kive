// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

const logsAutoOpenStored = localStorage.getItem("kive.logsAutoOpen");

export const state = {
  buckets: [],
  bucket: null,
  runId: null,
  runBucketId: null,
  runOp: null,
  runActive: false,
  pollGen: 0,
  logCursor: 0,
  logAbort: null,
  logsAutoOpen: logsAutoOpenStored !== "0",
  logsFollow: true,
  activityBucketId: null,
  /** True when the user opened a finished run and Activity must not jump to a scheduled health_check. */
  activityPinned: false,
  route: { name: "home" },
  /** @type {number | null} */
  firingAlertCount: null,
  /** @type {string | null} */
  firingAlertCountBucketId: null,
  workerActionsBound: false,
  selectCloserBound: false,
  deploymentsReload: null,
  promotionReload: null,
  promotionPollTimer: null,
  promotionNewTimer: null,
  observePollTimer: null,
  /** @type {AbortController | null} */
  observeLogsAbort: null,
  /** @type {null | (() => void)} */
  observeDashboardStop: null,
  /** @type {number | null} */
  alertsPollTimer: null,
  /** @type {AbortController | null} */
  alertsAbort: null,
  refreshBucketRuns: null,
  /** @type {{ label: string, run: () => void }[] | null} */
  statusRecovery: null,
  /** @type {{ retry: () => Promise<unknown> } | null} */
  lastRunAction: null,
  /** @type {string[] | null} */
  sessionScopes: null,
};
