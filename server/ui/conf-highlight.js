// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

function esc(s) {
  return String(s)
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&#39;");
}

function span(cls, text) {
  return `<span class="${cls}">${esc(text)}</span>`;
}

function isIdentStart(ch) {
  return ch === "_" || /[A-Za-z]/.test(ch);
}

function isIdentPart(ch) {
  return ch === "_" || /[A-Za-z0-9]/.test(ch);
}

function isSpace(ch) {
  return ch === " " || ch === "\t" || ch === "\r" || ch === "\n";
}

function peekIdentClass(src, i) {
  let j = i;
  while (j < src.length && isSpace(src[j])) j++;
  if (j >= src.length) return "tok-ident";
  const ch = src[j];
  if (ch === "(") return "tok-call";
  if (ch === "{") return "tok-block";
  if (isIdentStart(ch)) {
    let k = j + 1;
    while (k < src.length && isIdentPart(src[k])) k++;
    while (k < src.length && isSpace(src[k])) k++;
    if (k < src.length && src[k] === "{") return "tok-block";
  }
  return "tok-ident";
}

/** Highlight kive block-dialect conf source as escaped HTML spans. */
export function highlightConf(src) {
  const s = String(src ?? "");
  let out = "";
  let i = 0;

  while (i < s.length) {
    const ch = s[i];

    if (isSpace(ch)) {
      let j = i + 1;
      while (j < s.length && isSpace(s[j])) j++;
      out += esc(s.slice(i, j));
      i = j;
      continue;
    }

    if (ch === "#") {
      let j = i + 1;
      while (j < s.length && s[j] !== "\n") j++;
      out += span("tok-comment", s.slice(i, j));
      i = j;
      continue;
    }

    if (ch === "/" && s[i + 1] === "/") {
      let j = i + 2;
      while (j < s.length && s[j] !== "\n") j++;
      out += span("tok-comment", s.slice(i, j));
      i = j;
      continue;
    }

    if (ch === '"') {
      let j = i + 1;
      while (j < s.length) {
        const c = s[j];
        if (c === "\n") break;
        if (c === "\\") {
          j += j + 1 < s.length ? 2 : 1;
          continue;
        }
        if (c === '"') {
          j++;
          break;
        }
        j++;
      }
      out += span("tok-string", s.slice(i, j));
      i = j;
      continue;
    }

    if ("{}(),;:".includes(ch)) {
      out += span("tok-punct", ch);
      i++;
      continue;
    }

    if (ch === "@") {
      let j = i + 1;
      while (j < s.length && isIdentPart(s[j])) j++;
      const text = s.slice(i, j);
      out += span(text === "@version" ? "tok-keyword" : "tok-ident", text);
      i = j;
      continue;
    }

    if (ch === "-" || /[0-9]/.test(ch)) {
      let j = i;
      if (s[j] === "-") j++;
      const digStart = j;
      while (j < s.length && /[0-9]/.test(s[j])) j++;
      if (j > digStart) {
        if (s[j] === ".") {
          let k = j + 1;
          let frac = 0;
          while (k < s.length && /[0-9]/.test(s[k])) {
            k++;
            frac++;
          }
          if (frac > 0) j = k;
        }
        out += span("tok-number", s.slice(i, j));
        i = j;
        continue;
      }
      // lone "-" falls through as plain text
    }

    if (isIdentStart(ch)) {
      let j = i + 1;
      while (j < s.length && isIdentPart(s[j])) j++;
      const text = s.slice(i, j);
      if (text === "true" || text === "false") {
        out += span("tok-bool", text);
      } else {
        out += span(peekIdentClass(s, j), text);
      }
      i = j;
      continue;
    }

    out += esc(ch);
    i++;
  }

  return out;
}
