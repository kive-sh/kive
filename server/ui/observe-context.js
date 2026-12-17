// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

const CONTEXT_VERSION = 1;
const RECENTS_MAX = 3;

function contextKey(bucketId) {
  return `kive.observeContext.${bucketId}`;
}

function emptyContext() {
  return { job: "", range: "", from: "", to: "", recents: [] };
}

/** Session job, time range, and recent dashboards for one bucket. */
export function readObserveContext(bucketId) {
  if (!bucketId) return emptyContext();
  try {
    const raw = localStorage.getItem(contextKey(bucketId));
    if (!raw) return emptyContext();
    const data = JSON.parse(raw);
    if (!data || data.v !== CONTEXT_VERSION) return emptyContext();
    return {
      job: String(data.job || ""),
      range: String(data.range || ""),
      from: String(data.from || ""),
      to: String(data.to || ""),
      recents: Array.isArray(data.recents) ? data.recents : [],
    };
  } catch {
    return emptyContext();
  }
}

export function writeObserveContext(bucketId, patch = {}) {
  if (!bucketId) return emptyContext();
  const prev = readObserveContext(bucketId);
  const next = {
    v: CONTEXT_VERSION,
    job: patch.job !== undefined ? String(patch.job || "") : prev.job,
    range: patch.range !== undefined ? String(patch.range || "") : prev.range,
    from: patch.from !== undefined ? String(patch.from || "") : prev.from,
    to: patch.to !== undefined ? String(patch.to || "") : prev.to,
    recents: patch.recents !== undefined ? patch.recents : prev.recents,
  };
  try {
    localStorage.setItem(contextKey(bucketId), JSON.stringify(next));
  } catch {
    /* quota / private mode */
  }
  return {
    job: next.job,
    range: next.range,
    from: next.from,
    to: next.to,
    recents: next.recents,
  };
}

export function rememberDashboard(bucketId, { job, slug, title } = {}) {
  const j = String(job || "").trim();
  const s = String(slug || "").trim();
  if (!bucketId || !j || !s) return;
  const prev = readObserveContext(bucketId);
  const recents = [
    { job: j, slug: s, title: String(title || s), at: Date.now() },
    ...(prev.recents || []).filter((row) => !(row.job === j && row.slug === s)),
  ].slice(0, RECENTS_MAX);
  writeObserveContext(bucketId, { recents, job: j });
}

export function recentDashboards(bucketId) {
  return readObserveContext(bucketId).recents || [];
}
