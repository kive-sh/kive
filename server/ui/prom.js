// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { api } from "./api.js";

export function isAbortError(e) {
  return e?.name === "AbortError";
}

export function isTimeoutError(e) {
  return String(e?.message || e || "").toLowerCase().includes("timed out");
}

/**
 * Authenticated PromQL client for a bucket (control-plane proxy).
 * Job dashboards should depend on this instead of talking to Prometheus directly.
 */
export function createPromClient(bucketId) {
  const base = `/api/buckets/${bucketId}/observe/prometheus`;
  let controller = new AbortController();

  // Short-TTL cache of raw server data + in-flight dedup. Identical queries
  // (several charts sharing an expr, the live loop, revisiting a preset, or a
  // second tab) reuse one fetch instead of each hitting the control plane and
  // Prometheus. The cache stores the raw server `data`; each caller runs its
  // own parse so different label shapes for the same series stay correct.
  const DATA_TTL_INSTANT = 4000;
  const DATA_TTL_RANGE_MAX = 10000;
  const MAX_CACHE = 200;
  const dataCache = new Map();
  const inflight = new Map();

  const floorToStep = (v, step) => {
    const n = Number(v);
    const s = Number(step);
    if (!isFinite(n) || !isFinite(s) || s <= 0) return String(v ?? "");
    return String(Math.floor(n / s) * s);
  };

  const cacheKey = (item) => {
    if (item.kind === "range") {
      return `range|${item.query}|${floorToStep(item.start, item.step)}|${floorToStep(item.end, item.step)}|${item.step}`;
    }
    return `instant|${item.query}`;
  };

  const ttlFor = (item) => {
    if (item.kind !== "range") return DATA_TTL_INSTANT;
    const stepMs = (Number(item.step) || 0) * 1000;
    if (!stepMs) return DATA_TTL_RANGE_MAX;
    return Math.max(1000, Math.min(stepMs, DATA_TTL_RANGE_MAX));
  };

  const safeParse = (item, data) => {
    try {
      return item.parse(data);
    } catch {
      return item.empty();
    }
  };

  const pruneCache = () => {
    if (dataCache.size <= MAX_CACHE) return;
    const now = Date.now();
    for (const [k, v] of dataCache) {
      if (v.expires <= now) dataCache.delete(k);
      if (dataCache.size <= MAX_CACHE) return;
    }
    while (dataCache.size > MAX_CACHE) {
      const oldest = dataCache.keys().next().value;
      if (oldest === undefined) break;
      dataCache.delete(oldest);
    }
  };

  /** Cancel in-flight requests and arm a fresh controller for the next load. */
  const abort = () => {
    controller.abort();
    const dropped = queue;
    queue = [];
    flushScheduled = false;
    dropped.forEach((entry) => entry.settle({ aborted: true }));
    controller = new AbortController();
  };
  /** Arm a fresh controller without aborting (used before a new load). */
  const reset = () => {
    controller = new AbortController();
  };

  // Coalesce query/query_range calls from one synchronous turn, then POST
  // /batch in chunks of PROM_BATCH_MAX (matches observePrometheusMaxBatch).
  // Sequential chunks keep one browser socket; the control plane fans out
  // at most observePrometheusBatchConcurrent queries to Prometheus.
  const PROM_BATCH_MAX = 8;
  let queue = [];
  let flushScheduled = false;

  const settleChunk = (batch, data) => {
    const configured = data?.configured !== false;
    const results = data?.results || [];
    batch.forEach((entry, i) => {
      if (!configured) {
        entry.settle({ configured: false });
        return;
      }
      const r = results[i];
      if (!r || r.status === "error") {
        entry.settle(null, new Error(r?.error || "prometheus query failed"));
        return;
      }
      entry.settle({ configured: true, data: r.data });
    });
  };

  const flushChunk = async (batch, signal) => {
    const queries = batch.map((entry, i) => {
      const it = entry.item;
      const q = { id: String(i), kind: it.kind, query: it.query };
      if (it.kind === "range") {
        q.start = String(it.start);
        q.end = String(it.end);
        q.step = String(it.step);
      }
      return q;
    });
    try {
      const data = await api(`${base}/batch`, {
        method: "POST",
        body: JSON.stringify({ queries }),
        signal,
      });
      settleChunk(batch, data);
    } catch (e) {
      if (isAbortError(e)) {
        batch.forEach((entry) => entry.settle({ aborted: true }));
        return;
      }
      batch.forEach((entry) => entry.settle(null, e));
    }
  };

  const flush = async () => {
    flushScheduled = false;
    const pending = queue;
    queue = [];
    if (!pending.length) return;
    // A range change aborts the previous controller before the next load is
    // enqueued; any straggler on the old signal resolves empty here.
    pending
      .filter((entry) => entry.signal.aborted)
      .forEach((entry) => entry.settle({ aborted: true }));
    const active = pending.filter((entry) => !entry.signal.aborted);
    if (!active.length) return;
    const signal = active[0].signal;
    for (let offset = 0; offset < active.length; offset += PROM_BATCH_MAX) {
      if (signal.aborted) {
        active.slice(offset).forEach((entry) => entry.settle({ aborted: true }));
        return;
      }
      await flushChunk(active.slice(offset, offset + PROM_BATCH_MAX), signal);
    }
  };

  const enqueue = (item) => {
    const key = cacheKey(item);
    const cached = dataCache.get(key);
    if (cached && cached.expires > Date.now()) {
      return Promise.resolve(
        cached.configured === false ? item.empty() : safeParse(item, cached.data)
      );
    }

    let dataPromise = inflight.get(key);
    if (!dataPromise) {
      const signal = controller.signal;
      dataPromise = new Promise((resolve) => {
        const settle = (payload, err) => {
          if (err) {
            resolve({ error: err });
            return;
          }
          if (payload?.aborted) {
            resolve({ aborted: true });
            return;
          }
          if (payload?.configured === false) {
            resolve({ configured: false });
            return;
          }
          dataCache.set(key, {
            configured: true,
            data: payload.data,
            expires: Date.now() + ttlFor(item),
          });
          pruneCache();
          resolve({ configured: true, data: payload.data });
        };
        queue.push({ item, signal, settle });
        if (!flushScheduled) {
          flushScheduled = true;
          queueMicrotask(flush);
        }
      });
      dataPromise.finally(() => {
        if (inflight.get(key) === dataPromise) inflight.delete(key);
      });
      inflight.set(key, dataPromise);
    }

    return dataPromise.then((res) => {
      if (res.error) throw res.error;
      if (res.aborted || res.configured === false) return item.empty();
      return safeParse(item, res.data);
    });
  };

  const rangePoints = (result) =>
    (result?.[0]?.values || [])
      .map((pair) => ({ date: new Date(pair[0] * 1000), value: parseFloat(pair[1]) }))
      .filter((d) => isFinite(d.value));

  const fetchInstant = (expr) =>
    enqueue({
      kind: "instant",
      query: expr,
      empty: () => [],
      parse: (data) => data?.result || [],
    });

  const fetchRange = (expr, start, end, step) =>
    enqueue({
      kind: "range",
      query: expr,
      start,
      end,
      step,
      empty: () => [],
      parse: (data) => (data?.result?.length ? rangePoints(data.result) : []),
    });

  const fetchRangeLabeled = (expr, start, end, step, labelKey = "mode") =>
    enqueue({
      kind: "range",
      query: expr,
      start,
      end,
      step,
      empty: () => ({}),
      parse: (data) => {
        if (!data?.result) return {};
        const series = {};
        data.result.forEach((row) => {
          const key = (row.metric && row.metric[labelKey]) || "unknown";
          series[key] = (row.values || [])
            .map((pair) => ({ date: new Date(pair[0] * 1000), value: parseFloat(pair[1]) }))
            .filter((d) => isFinite(d.value));
        });
        return series;
      },
    });

  /** Probe whether Prometheus is configured (empty query rejected; use up{}). */
  const isConfigured = async () => {
    try {
      const data = await api(`${base}/query?query=${encodeURIComponent("up")}`, {
        signal: controller.signal,
      });
      return data?.configured !== false;
    } catch (e) {
      if (String(e.message || e).includes("not configured")) return false;
      throw e;
    }
  };

  const byInstance = (results) => {
    const map = {};
    (results || []).forEach((row) => {
      const inst = row.metric?.instance;
      if (!inst) return;
      const v = parseFloat(row.value[1]);
      map[inst] = isFinite(v) ? v : null;
    });
    return map;
  };

  const byLabel = (results, labelKey) => {
    const map = {};
    (results || []).forEach((row) => {
      const key = row.metric?.[labelKey];
      if (key == null) return;
      const v = parseFloat(row.value[1]);
      map[key] = isFinite(v) ? v : null;
    });
    return map;
  };

  return {
    abort,
    reset,
    fetchInstant,
    fetchRange,
    fetchRangeLabeled,
    isConfigured,
    byInstance,
    byLabel,
    parseDuration,
    formatNetSpeed,
    formatAxisPercent,
    formatPercent,
    formatAxisGB,
    formatGB,
    formatMemoryTotal,
    formatAxisMbps,
    formatAxisIops,
    formatIops,
    formatAxisLatencyMs,
    formatLatencyMs,
    formatAxisDiskThroughput,
    formatDiskThroughput,
    formatUptime,
    pickTopSeriesKeys,
    escInstance,
  };
}

export function parseDuration(text) {
  const m = String(text).trim().match(/^(\d+(?:\.\d+)?)(y|w|d|h|m|s)$/);
  if (!m) return 3600;
  const n = parseFloat(m[1]);
  const u = { y: 31536000, w: 604800, d: 86400, h: 3600, m: 60, s: 1 };
  return n * u[m[2]];
}

export function formatNetSpeed(bytesPerSec) {
  if (!isFinite(bytesPerSec) || bytesPerSec <= 0) return "0 bps";
  const bps = bytesPerSec * 8;
  if (bps >= 1e6) return `${(bps / 1e6).toFixed(1)} Mbps`;
  if (bps >= 1e3) return `${(bps / 1e3).toFixed(1)} Kbps`;
  return `${bps.toFixed(0)} bps`;
}

export function formatAxisPercent(v) {
  return isFinite(v) ? `${Math.round(v)}%` : "";
}

export function formatPercent(v) {
  return isFinite(v) ? `${v.toFixed(1)}%` : "—";
}

export function formatAxisGB(v) {
  return isFinite(v) ? `${v >= 10 ? v.toFixed(0) : v.toFixed(1)}G` : "";
}

export function formatGB(v) {
  return isFinite(v) ? `${v.toFixed(1)} GB` : "—";
}

export function formatMemoryTotal(v) {
  return isFinite(v) ? `${v >= 10 ? Math.round(v) : v.toFixed(1)} GB` : null;
}

export function formatAxisMbps(bytesPerSec) {
  if (!isFinite(bytesPerSec) || bytesPerSec <= 0) return "0M";
  const mbps = (bytesPerSec * 8) / 1e6;
  if (mbps >= 100) return `${Math.round(mbps)}M`;
  if (mbps >= 10) return `${mbps.toFixed(0)}M`;
  return `${mbps.toFixed(1)}M`;
}

export function formatAxisIops(v) {
  if (!isFinite(v) || v <= 0) return "0";
  if (v >= 1000) return `${(v / 1000).toFixed(v >= 10000 ? 0 : 1)}k`;
  return Math.round(v).toString();
}

export function formatIops(v) {
  if (!isFinite(v)) return "—";
  if (v >= 1000) return `${(v / 1000).toFixed(1)}k IOPS`;
  return `${Math.round(v)} IOPS`;
}

export function formatAxisLatencyMs(v) {
  if (!isFinite(v) || v <= 0) return "0";
  if (v >= 1000) return `${(v / 1000).toFixed(1)}s`;
  if (v >= 100) return `${Math.round(v)}`;
  if (v >= 10) return `${v.toFixed(0)}`;
  return `${v.toFixed(1)}`;
}

export function formatLatencyMs(v) {
  if (!isFinite(v) || v <= 0) return "—";
  if (v >= 1000) return `${(v / 1000).toFixed(2)} s`;
  if (v >= 100) return `${v.toFixed(0)} ms`;
  if (v >= 10) return `${v.toFixed(1)} ms`;
  return `${v.toFixed(2)} ms`;
}

export function formatAxisDiskThroughput(bytesPerSec) {
  if (!isFinite(bytesPerSec) || bytesPerSec <= 0) return "0";
  const mbps = bytesPerSec / 1e6;
  if (mbps >= 1000) return `${(mbps / 1000).toFixed(0)}G`;
  if (mbps >= 100) return `${Math.round(mbps)}M`;
  if (mbps >= 10) return `${mbps.toFixed(0)}M`;
  return `${mbps.toFixed(1)}M`;
}

export function formatDiskThroughput(bytesPerSec) {
  if (!isFinite(bytesPerSec) || bytesPerSec <= 0) return "—";
  const mbps = bytesPerSec / 1e6;
  if (mbps >= 1000) return `${(mbps / 1000).toFixed(2)} GB/s`;
  if (mbps >= 10) return `${mbps.toFixed(1)} MB/s`;
  return `${mbps.toFixed(2)} MB/s`;
}

export function formatUptime(seconds) {
  if (!isFinite(seconds) || seconds < 0) return "";
  if (seconds < 60) return `${Math.floor(seconds)}s`;
  if (seconds < 3600) return `${Math.floor(seconds / 60)}m`;
  if (seconds < 86400) return `${Math.floor(seconds / 3600)}h`;
  return `${Math.floor(seconds / 86400)}d`;
}

export function escInstance(instance) {
  return String(instance).replace(/\\/g, "\\\\").replace(/"/g, '\\"');
}

export function pickTopSeriesKeys(series, topN = 5, opts = {}) {
  const includeZero = !!opts.includeZero;
  return Object.keys(series || {})
    .map((key) => {
      const points = series[key] || [];
      let peak = 0;
      points.forEach((point) => {
        if (point.value > peak) peak = point.value;
      });
      return { key, peak, n: points.length };
    })
    .filter((row) => row.n > 0 && (includeZero || row.peak > 0))
    .sort((a, b) => b.peak - a.peak || a.key.localeCompare(b.key))
    .slice(0, topN)
    .map((row) => row.key);
}

