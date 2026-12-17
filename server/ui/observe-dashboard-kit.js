// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { formatCount, kiveJobSelector } from "./observe-build.js";
import { readObserveContext, writeObserveContext } from "./observe-context.js";
import { setLiveText, startLiveLoop } from "./observe-live.js";
import {
  card,
  columns,
  dashboardLinks,
  html,
  loadPlot,
  runMarkdownPage,
  stat,
  twoCol,
} from "./observe-md.js";
import { bindMetricTable, metricTableHtml } from "./observe-metric-table.js";
import { statsRowHtml, updateStats } from "./observe-stats.js";
import { bindTimeBar, resolveDashboardRange, timeBarHtml } from "./observe-time.js";
import {
  escInstance,
  formatAxisDiskThroughput,
  formatAxisGB,
  formatAxisIops,
  formatAxisLatencyMs,
  formatAxisMbps,
  formatAxisPercent,
  formatDiskThroughput,
  formatGB,
  formatIops,
  formatLatencyMs,
  formatNetSpeed,
  formatPercent,
  formatUptime,
  pickTopSeriesKeys,
} from "./prom.js";
import { bindEmptyActions, emptyStateHtml, esc } from "./ui-kit.js";

function wrapTimeBar(bucketId) {
  return {
    timeBarHtml: (opts = {}) =>
      timeBarHtml({
        ...opts,
        initial: resolveDashboardRange(opts.initial ?? readObserveContext(bucketId).range),
      }),
    bindTimeBar: (root, opts = {}) =>
      bindTimeBar(root, {
        ...opts,
        initial: resolveDashboardRange(opts.initial ?? readObserveContext(bucketId).range),
        onChange: (win) => {
          if (win?.label && win.label !== "zoom") {
            writeObserveContext(bucketId, { range: win.label });
          }
          opts.onChange?.(win);
        },
      }),
  };
}

/** Helpers exposed to dashboard plugins as ctx.kit. Runs inside the dashboard sandbox. */
export function buildDashboardKit(bucketId) {
  const time = wrapTimeBar(bucketId);
  return {
    esc,
    emptyStateHtml,
    bindEmptyActions,
    escInstance,
    formatPercent,
    formatNetSpeed,
    formatUptime,
    formatGB,
    formatIops,
    formatLatencyMs,
    formatDiskThroughput,
    formatAxisPercent,
    formatAxisGB,
    formatAxisIops,
    formatAxisLatencyMs,
    formatAxisMbps,
    formatAxisDiskThroughput,
    pickTopSeriesKeys,
    loadPlot,
    startLiveLoop,
    setLiveText,
    statsRowHtml,
    updateStats,
    metricTableHtml,
    bindMetricTable,
    timeBarHtml: time.timeBarHtml,
    bindTimeBar: time.bindTimeBar,
    runMarkdownPage,
    html,
    card,
    twoCol,
    columns,
    stat,
    dashboardLinks,
    kiveJobSelector,
    formatCount,
  };
}
