// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

/** In-app auth gate for API token entry (replaces native browser dialogs). */

let activePrompt = null;

function $(id) {
  return document.getElementById(id);
}

function setShellInert(on) {
  const shell = $("shell");
  const dock = $("activity-dock");
  if (shell) shell.inert = on;
  if (dock) dock.inert = on;
  document.documentElement.classList.toggle("auth-gate-open", on);
}

function setGateError(message) {
  const el = $("auth-gate-error");
  if (!el) return;
  if (message) {
    el.textContent = message;
    el.hidden = false;
  } else {
    el.textContent = "";
    el.hidden = true;
  }
}

function setGateBusy(busy) {
  const input = $("auth-gate-input");
  const submit = $("auth-gate-submit");
  const cancel = $("auth-gate-cancel");
  if (input) input.disabled = busy;
  if (submit) {
    submit.disabled = busy;
    submit.textContent = busy ? "Checking…" : "Continue";
  }
  if (cancel) cancel.disabled = busy;
}

function closeAuthGate() {
  const gate = $("auth-gate");
  const input = $("auth-gate-input");
  if (input) {
    input.value = "";
    input.disabled = false;
  }
  setGateError("");
  setGateBusy(false);
  if (gate) {
    gate.classList.add("hidden");
    gate.hidden = true;
    gate.setAttribute("aria-hidden", "true");
  }
  setShellInert(false);
}

function openAuthGate({ title, message, label }) {
  const gate = $("auth-gate");
  const input = $("auth-gate-input");
  const titleEl = $("auth-gate-title");
  const messageEl = $("auth-gate-message");
  const labelEl = $("auth-gate-label");
  if (!gate || !input) {
    throw new Error("auth gate markup missing");
  }

  if (titleEl) titleEl.textContent = title || "Sign in";
  if (messageEl) messageEl.textContent = message || "";
  if (labelEl) labelEl.textContent = label || "API token";

  input.type = "password";
  input.inputMode = "text";
  input.autocomplete = "off";
  input.removeAttribute("pattern");

  input.value = "";
  setGateError("");
  setGateBusy(false);
  gate.classList.remove("hidden");
  gate.hidden = false;
  gate.setAttribute("aria-hidden", "false");
  setShellInert(true);
  requestAnimationFrame(() => input.focus());
}

/**
 * Show the auth gate and resolve with the validated result (or the entered string).
 * @param {{ kind?: "token", title?: string, message?: string, label?: string, validate?: (value: string) => Promise<any> }} opts
 */
export function promptAuth(opts = {}) {
  if (activePrompt) {
    return activePrompt.promise;
  }

  let resolve;
  let reject;
  const promise = new Promise((res, rej) => {
    resolve = res;
    reject = rej;
  });

  const onKeyDown = (ev) => {
    if (ev.key === "Escape") {
      ev.preventDefault();
      finish(null, new Error("unauthorized"));
    }
  };

  const finish = (value, error) => {
    const form = $("auth-gate-form");
    const cancel = $("auth-gate-cancel");
    form?.removeEventListener("submit", onSubmit);
    cancel?.removeEventListener("click", onCancel);
    document.removeEventListener("keydown", onKeyDown);
    closeAuthGate();
    activePrompt = null;
    if (error) reject(error);
    else resolve(value);
  };

  const onCancel = () => {
    finish(null, new Error("unauthorized"));
  };

  const onSubmit = async (ev) => {
    ev.preventDefault();
    const input = $("auth-gate-input");
    const value = (input?.value || "").trim();
    if (!value) {
      setGateError("Enter the API token.");
      input?.focus();
      return;
    }
    if (typeof opts.validate === "function") {
      setGateBusy(true);
      setGateError("");
      try {
        const result = await opts.validate(value);
        finish(result !== undefined ? result : value, null);
      } catch (err) {
        setGateBusy(false);
        setGateError(err?.message || "Authentication failed");
        input?.select();
        input?.focus();
      }
      return;
    }
    finish(value, null);
  };

  openAuthGate({
    title: opts.title,
    message: opts.message,
    label: opts.label,
  });

  const form = $("auth-gate-form");
  const cancel = $("auth-gate-cancel");
  form?.addEventListener("submit", onSubmit);
  cancel?.addEventListener("click", onCancel);
  document.addEventListener("keydown", onKeyDown);

  activePrompt = { promise };
  return promise;
}
