// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

window.ui = SwaggerUIBundle({
  url: "/openapi.yaml",
  dom_id: "#swagger-ui",
  deepLinking: true,
  tryItOutEnabled: true,
  persistAuthorization: false,
  withCredentials: true,
  presets: [SwaggerUIBundle.presets.apis],
  layout: "BaseLayout",
  requestInterceptor: (req) => {
    const method = String(req.method || "GET").toUpperCase();
    if (!["GET", "HEAD", "OPTIONS"].includes(method)) {
      req.headers["X-Kive-CSRF"] = window.__kiveCsrfToken || "";
    }
    return req;
  },
});

// Fetch the per-session CSRF token (bound to the session cookie) for Try-It-Out
// mutations. Refreshed on 403 by re-fetching before the next attempt.
async function refreshKiveCsrf() {
  try {
    const res = await fetch("/api/auth/csrf", { credentials: "same-origin" });
    if (!res.ok) return;
    const body = await res.json();
    window.__kiveCsrfToken = (body && body.csrf_token) || "";
  } catch {
    /* ignore; mutations will 403 until a token is available */
  }
}
refreshKiveCsrf();
