// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

/**
 * Shared modal open/close: Escape, backdrop click, focus restore.
 */

const sessions = new Map();

function $(id) {
  return document.getElementById(id);
}

/**
 * @param {string} id dialog element id
 * @param {{ focusId?: string, onClose?: () => void }} [opts]
 * @returns {{ close: () => void }}
 */
export function openDialog(id, opts = {}) {
  const el = $(id);
  if (!el) return { close: () => {} };

  // Re-open: tear down any prior session for this id first.
  if (sessions.has(id)) {
    sessions.get(id).close({ skipOnClose: true });
  }

  const previouslyFocused = document.activeElement instanceof HTMLElement ? document.activeElement : null;

  el.classList.remove("hidden");
  el.hidden = false;
  el.setAttribute("aria-hidden", "false");

  const close = ({ skipOnClose = false } = {}) => {
    const sess = sessions.get(id);
    if (!sess || sess.el !== el) return;
    document.removeEventListener("keydown", onKeydown, true);
    el.removeEventListener("click", onBackdrop);
    el.classList.add("hidden");
    el.hidden = true;
    el.setAttribute("aria-hidden", "true");
    sessions.delete(id);
    if (!skipOnClose && typeof opts.onClose === "function") opts.onClose();
    if (previouslyFocused && document.contains(previouslyFocused)) {
      try {
        previouslyFocused.focus({ preventScroll: true });
      } catch {
        /* ignore */
      }
    }
  };

  const onKeydown = (ev) => {
    if (ev.key !== "Escape") return;
    ev.preventDefault();
    ev.stopPropagation();
    close();
  };

  const onBackdrop = (ev) => {
    if (ev.target === el) close();
  };

  document.addEventListener("keydown", onKeydown, true);
  el.addEventListener("click", onBackdrop);
  sessions.set(id, { el, close });

  const focusEl = opts.focusId ? $(opts.focusId) : null;
  (focusEl || el.querySelector("button, [href], input, select, textarea, [tabindex]:not([tabindex='-1'])"))?.focus?.();

  return { close };
}

/**
 * @param {string} id
 */
export function closeDialog(id) {
  const sess = sessions.get(id);
  if (sess) sess.close();
}

/**
 * @param {string} id
 * @returns {boolean}
 */
export function isDialogOpen(id) {
  const el = $(id);
  return !!(el && !el.hidden && !el.classList.contains("hidden"));
}
