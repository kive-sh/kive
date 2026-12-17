// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

import { promptAuth } from "./auth-gate.js";
import { state } from "./state.js";

const SCOPE_RANK = { read: 1, operate: 2, source: 3, admin: 4 };

function applySessionScopes(body) {
  if (body && Array.isArray(body.scopes)) state.sessionScopes = body.scopes.map(String);
}

/** True when the browser session satisfies at least the given API scope. */
export function sessionSatisfies(need) {
  const want = SCOPE_RANK[need] || 0;
  const scopes = state.sessionScopes;
  if (!scopes?.length) return false;
  return scopes.some((s) => (SCOPE_RANK[s] || 0) >= want);
}

const CSRF_HEADER = "X-Kive-CSRF";
let sessionLoginPromise = null;
let csrfToken = "";
let csrfFetchPromise = null;

/** Fetch and cache the per-session CSRF token (bound to the session cookie). */
async function ensureCsrfToken() {
  if (csrfToken) return csrfToken;
  if (!csrfFetchPromise) {
    csrfFetchPromise = (async () => {
      try {
        const res = await fetch("/api/auth/csrf", { credentials: "same-origin" });
        if (!res.ok) return "";
        const body = await readResponseBody(res);
        if (body) applySessionScopes(body);
        return (body && body.csrf_token) || "";
      } catch {
        return "";
      }
    })();
  }
  try {
    csrfToken = await csrfFetchPromise;
  } finally {
    csrfFetchPromise = null;
  }
  return csrfToken;
}

async function loginSession(message = "Enter the kive server API token to continue.") {
  if (sessionLoginPromise) return sessionLoginPromise;
  sessionLoginPromise = promptAuth({
    kind: "token",
    title: "Sign in",
    message,
    label: "API token",
    validate: async (token) => {
      const res = await fetch("/api/auth/session", {
        method: "POST",
        credentials: "same-origin",
        headers: { Authorization: `Bearer ${token}` },
      });
      const body = await readResponseBody(res);
      if (!res.ok) throw new Error((body && body.error) || res.statusText || "unauthorized");
      if (body && body.csrf_token) csrfToken = body.csrf_token;
      applySessionScopes(body);
      return body;
    },
  });
  try {
    return await sessionLoginPromise;
  } finally {
    sessionLoginPromise = null;
  }
}

async function readResponseBody(res) {
  const text = await res.text();
  try {
    return text ? JSON.parse(text) : null;
  } catch {
    return text;
  }
}

async function requestHeaders(opts) {
  const headers = { ...(opts.headers || {}) };
  if (opts.body && !(opts.body instanceof ArrayBuffer) && !(opts.body instanceof Blob)) {
    headers["Content-Type"] = "application/json";
  }
  if (!["GET", "HEAD", "OPTIONS"].includes(String(opts.method || "GET").toUpperCase())) {
    headers[CSRF_HEADER] = await ensureCsrfToken();
  }
  return headers;
}

export async function apiResponse(path, opts = {}) {
  const doFetch = async () => {
    const headers = await requestHeaders(opts);
    const res = await fetch(path, { ...opts, headers, credentials: "same-origin" });
    return { res, body: await readResponseBody(res.clone()) };
  };

  let { res, body } = await doFetch();
  if (res.status === 401) {
    await loginSession();
    ({ res, body } = await doFetch());
  } else if (res.status === 403) {
    // Stale CSRF token (e.g. after a session change); refresh once and retry.
    csrfToken = "";
    ({ res, body } = await doFetch());
  }
  if (!res.ok) throw new Error((body && body.error) || res.statusText || "request failed");
  return res;
}

export async function api(path, opts = {}) {
  const res = await apiResponse(path, opts);
  const body = await readResponseBody(res);
  return body;
}

/**
 * Conditional GET for long-poll endpoints. Sends If-None-Match when an etag is
 * provided and resolves 304 as { notModified: true } instead of throwing.
 * GET requires no CSRF token; 401 triggers a single session login + retry.
 */
export async function apiPoll(path, { etag, signal } = {}) {
  const doFetch = async () => {
    const headers = {};
    if (etag) headers["If-None-Match"] = etag;
    return fetch(path, { method: "GET", headers, credentials: "same-origin", signal });
  };

  let res = await doFetch();
  if (res.status === 401) {
    await loginSession();
    res = await doFetch();
  }
  if (res.status === 304) {
    return { notModified: true, etag: res.headers.get("ETag") || etag || "" };
  }
  if (!res.ok) {
    const body = await readResponseBody(res);
    throw new Error((body && body.error) || res.statusText || "request failed");
  }
  const body = await readResponseBody(res);
  return { notModified: false, etag: res.headers.get("ETag") || "", body };
}

/** Fetch a response body as text (e.g. dashboard plugin modules). */
export async function apiText(path, opts = {}) {
  const res = await apiResponse(path, opts);
  return res.text();
}

export async function signOut() {
  await api("/api/auth/session", { method: "DELETE" });
  state.sessionScopes = null;
}
