// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

async function readResponseBody(res) {
  const text = await res.text();
  try {
    return text ? JSON.parse(text) : null;
  } catch {
    return text;
  }
}

function requestHeaders(opts = {}) {
  const headers = { ...(opts.headers || {}) };
  const body = opts.body;
  const isForm = typeof FormData !== "undefined" && body instanceof FormData;
  const isBinary =
    body instanceof ArrayBuffer ||
    body instanceof Blob ||
    (typeof Uint8Array !== "undefined" && body instanceof Uint8Array);
  if (body != null && !isForm && !isBinary && !headers["Content-Type"]) {
    headers["Content-Type"] = "application/json";
  }
  return headers;
}

export async function api(path, opts = {}) {
  const headers = requestHeaders(opts);
  const res = await fetch(path, { ...opts, headers, credentials: "same-origin" });
  const body = await readResponseBody(res);
  if (!res.ok) {
    const msg =
      (body && typeof body === "object" && body.error) ||
      (typeof body === "string" && body) ||
      res.statusText ||
      "request failed";
    throw new Error(msg);
  }
  return body;
}

export async function apiResponse(path, opts = {}) {
  const headers = requestHeaders(opts);
  const res = await fetch(path, { ...opts, headers, credentials: "same-origin" });
  if (!res.ok) {
    const body = await readResponseBody(res.clone());
    const msg =
      (body && typeof body === "object" && body.error) ||
      (typeof body === "string" && body) ||
      res.statusText ||
      "request failed";
    throw new Error(msg);
  }
  return res;
}
