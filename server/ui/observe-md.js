// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

/**
 * Observable Framework-style page runtime for Observe dashboards.
 * Markdown plugins compile to render(ctx) → runMarkdownPage.
 * Authors never import D3; Plot is vendored and themed here.
 */

import { formatCount, kiveJobSelector } from "./observe-build.js";
import { OBSERVE_RANGE_REFRESH_MS } from "./observe-live.js";
import { readObserveContext, writeObserveContext } from "./observe-context.js";
import { bindTimeBar, DEFAULT_TIME_RANGE, resolveDashboardRange, timeBarHtml } from "./observe-time.js";
import { getTimeDisplayMode } from "./ui-kit.js";
import {
  formatDiskThroughput,
  formatGB,
  formatIops,
  formatLatencyMs,
  formatNetSpeed,
  formatPercent,
  isAbortError,
  isTimeoutError,
  pickTopSeriesKeys,
} from "./prom.js";

let plotModPromise = null;

/** Load vendored Observable Plot once (no CDN). */
export function loadPlot() {
  if (plotModPromise) return plotModPromise;
  plotModPromise = import("/vendor/plot.min.js");
  return plotModPromise;
}

function escapeHtml(s) {
  return String(s)
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&#39;");
}

/** Hypertext-literal-style tagged template. Nodes interpolate as DOM. */
export function html(strings, ...values) {
  if (typeof strings === "string") {
    const wrap = document.createElement("div");
    wrap.className = "obs-md-block";
    wrap.innerHTML = strings;
    unwrapBlockParagraphs(wrap);
    return wrap.childNodes.length === 1 ? wrap.firstChild : wrap;
  }
  const holes = [];
  let src = "";
  strings.forEach((chunk, i) => {
    src += chunk;
    if (i >= values.length) return;
    const v = values[i];
    if (v == null || v === false) return;
    if (v instanceof Node || (Array.isArray(v) && v.some((n) => n instanceof Node))) {
      const id = `h${holes.length}`;
      holes.push({ id, v });
      src += `<span data-obs-hole="${id}"></span>`;
      return;
    }
    src += escapeHtml(typeof v === "number" && !isFinite(v) ? "—" : String(v));
  });
  const tpl = document.createElement("template");
  tpl.innerHTML = src.trim();
  const frag = tpl.content;
  holes.forEach(({ id, v }) => {
    const slot = frag.querySelector(`[data-obs-hole="${id}"]`);
    if (!slot) return;
    if (Array.isArray(v)) slot.replaceWith(...v.filter(Boolean));
    else slot.replaceWith(v);
  });
  unwrapBlockParagraphs(frag);
  if (frag.childNodes.length === 1) return frag.firstChild;
  const wrap = document.createElement("div");
  wrap.className = "obs-md-block";
  wrap.append(frag);
  return wrap;
}

const BLOCK_TAGS = new Set([
  "ADDRESS",
  "ARTICLE",
  "ASIDE",
  "BLOCKQUOTE",
  "DIV",
  "DL",
  "FIELDSET",
  "FIGURE",
  "FOOTER",
  "FORM",
  "H1",
  "H2",
  "H3",
  "H4",
  "H5",
  "H6",
  "HEADER",
  "HR",
  "MAIN",
  "NAV",
  "OL",
  "PRE",
  "SECTION",
  "TABLE",
  "UL",
  "SVG",
]);

/** Goldmark wraps a lone ${twoCol(…)} in <p>; hoist block nodes out. */
function unwrapBlockParagraphs(root) {
  if (!root || typeof root.querySelectorAll !== "function") return;
  [...root.querySelectorAll("p")].forEach((p) => {
    const kids = [...p.childNodes].filter((n) => !(n.nodeType === 3 && !String(n.textContent).trim()));
    if (!kids.length) return;
    if (kids.every((n) => n.nodeType === 1 && BLOCK_TAGS.has(n.tagName))) {
      p.replaceWith(...p.childNodes);
    }
  });
}

function flattenChildren(values) {
  const out = [];
  const add = (v) => {
    if (v == null || v === false) return;
    if (Array.isArray(v)) {
      v.forEach(add);
      return;
    }
    if (typeof v === "string" || typeof v === "number") {
      out.push(document.createTextNode(String(v)));
      return;
    }
    if (typeof DocumentFragment !== "undefined" && v instanceof DocumentFragment) {
      [...v.childNodes].forEach(add);
      return;
    }
    if (v instanceof Node) out.push(v);
  };
  (Array.isArray(values) ? values : [values]).forEach(add);
  return out;
}

function appendChildren(el, ...values) {
  const nodes = flattenChildren(values);
  if (nodes.length) el.append(...nodes);
  return el;
}

/**
 * Chart/stat panel. `card("CPU", body)`, `card({ title, id }, body)`, or `card(body)`.
 */
export function card(titleOrOpts, body) {
  let title = "";
  let id = "";
  let extraClass = "";
  let content = body;
  if (titleOrOpts instanceof Node || Array.isArray(titleOrOpts)) {
    content = arguments.length > 1 ? [titleOrOpts, body] : titleOrOpts;
  } else if (titleOrOpts && typeof titleOrOpts === "object") {
    title = titleOrOpts.title != null ? String(titleOrOpts.title) : "";
    id = titleOrOpts.id ? String(titleOrOpts.id) : "";
    extraClass = titleOrOpts.className ? String(titleOrOpts.className) : "";
    if (titleOrOpts.body != null && body == null) content = titleOrOpts.body;
  } else if (titleOrOpts != null && titleOrOpts !== false) {
    title = String(titleOrOpts);
  }
  const el = document.createElement("div");
  el.className = extraClass ? `card ${extraClass}` : "card";
  if (id) el.id = id;
  if (title) {
    const heading = document.createElement("p");
    heading.className = "obs-card-title";
    heading.textContent = title;
    el.append(heading);
  }
  return appendChildren(el, content);
}

/** Label + value inside a card (metric strip). */
export function stat(label, value) {
  return card(
    html`<div class="obs-stat-label">${label}</div><div class="obs-stat-value">${value == null || value === "" ? "—" : value}</div>`
  );
}

/** 1–4 column grid (`grid grid-cols-N`). Extra children wrap. */
export function columns(count, ...children) {
  const n = Math.min(4, Math.max(1, Math.floor(Number(count)) || 1));
  const el = document.createElement("div");
  el.className = `grid grid-cols-${n}`;
  return appendChildren(el, children);
}

/** Two-column chart row (one column under ~900px). */
export function twoCol(...children) {
  return columns(2, ...children);
}

/** Unique Prometheus targets from an instant vector (`metric.instance`). */
export function instances(rows) {
  const seen = new Set();
  const out = [];
  (Array.isArray(rows) ? rows : []).forEach((row) => {
    const metric = row?.metric || {};
    const instance = metric.instance || row?.instance;
    if (!instance || seen.has(instance)) return;
    seen.add(instance);
    const label =
      metric.hostname || metric.host || row?.label || String(instance).split(":")[0] || instance;
    out.push({ instance, label });
  });
  out.sort((a, b) => String(a.label).localeCompare(String(b.label)));
  return out;
}

/**
 * Bound helpers to open another dashboard in this job.
 * `link("ensemble", "Ensemble")`, `drill("node_detail", instance, host)`,
 * `linkList("node_detail", instances(rows))`, `hrefTo("node_detail", instance)`.
 */
export function dashboardLinks({ href, job } = {}) {
  const plugin =
    href?.plugin ||
    ((j, slug, inst) => {
      let path = `#/${encodeURIComponent(slug || "")}`;
      if (inst) path += `/${encodeURIComponent(inst)}`;
      return path;
    });

  function hrefTo(slugOrOpts, instance) {
    if (slugOrOpts && typeof slugOrOpts === "object") {
      const slug = slugOrOpts.slug;
      const inst = slugOrOpts.instance;
      const j = slugOrOpts.job || job;
      return plugin(j, slug, inst);
    }
    return plugin(job, slugOrOpts, instance);
  }

  function link(slugOrOpts, labelOrInstance, maybeLabel) {
    let slug;
    let inst;
    let label;
    let className = "";
    let j = job;
    if (slugOrOpts && typeof slugOrOpts === "object") {
      slug = slugOrOpts.slug;
      inst = slugOrOpts.instance;
      label = slugOrOpts.label;
      className = slugOrOpts.className ? String(slugOrOpts.className) : "";
      if (slugOrOpts.job) j = slugOrOpts.job;
    } else if (arguments.length >= 3) {
      slug = slugOrOpts;
      inst = labelOrInstance;
      label = maybeLabel;
    } else {
      slug = slugOrOpts;
      label = labelOrInstance;
    }
    const a = document.createElement("a");
    a.setAttribute("href", hrefTo({ slug, instance: inst, job: j }));
    a.setAttribute("data-link", "");
    a.className = className ? `obs-md-link ${className}` : "obs-md-link";
    a.textContent = label != null && label !== "" ? String(label) : String(inst || slug || "");
    return a;
  }

  function drill(slug, instance, label) {
    if (!instance) {
      return document.createTextNode(label != null && label !== "" ? String(label) : "—");
    }
    return link(slug, instance, label != null && label !== "" ? label : instance);
  }

  function linkList(slug, items, opts = {}) {
    const list = (Array.isArray(items) ? items : []).filter(Boolean);
    if (!list.length) return null;
    const nav = document.createElement("nav");
    nav.className = opts.className ? `obs-md-links ${opts.className}` : "obs-md-links";
    nav.setAttribute("aria-label", opts.label || "Nodes");
    list.forEach((item) => {
      if (typeof item === "string") {
        nav.append(drill(slug, item));
        return;
      }
      const inst = item.instance;
      const text = item.label || item.hostname || item.ip || inst;
      nav.append(drill(slug, inst, text));
    });
    return nav;
  }

  return { hrefTo, link, drill, linkList, instances };
}

function sanitizePlotAria(el) {
  if (!el || typeof el.querySelectorAll !== "function") return el;
  // Plot injects <style> for swatches and --plot-background; CSP style-src
  // 'self' blocks those tags, so drop them and theme via first-party CSS.
  el.querySelectorAll("style").forEach((node) => node.remove());
  el.querySelectorAll("g[aria-label]").forEach((g) => {
    if (g.getAttribute("role")) return;
    const label = g.getAttribute("aria-label") || "";
    if (label === "tip" || label.startsWith("crosshair")) {
      g.setAttribute("role", "group");
      return;
    }
    g.removeAttribute("aria-label");
  });
  return el;
}

function watchPlotAria(el) {
  if (!el || typeof MutationObserver !== "function") return el;
  const mo = new MutationObserver(() => sanitizePlotAria(el));
  mo.observe(el, { subtree: true, childList: true });
  return el;
}

/** Plot scale type for the UTC/local display preference. Default remains UTC. */
function chartTimeScaleType() {
  return getTimeDisplayMode() === "local" ? "time" : "utc";
}

/** Apply the display preference to a temporal x scale. Band, linear, and other types stay put. */
function applyChartTimeScale(options) {
  const x = options?.x;
  if (!x || typeof x !== "object" || Array.isArray(x)) return options;
  const type = x.type;
  if (type && type !== "utc" && type !== "time") return options;
  const hasDate = Array.isArray(x.domain) && x.domain.some((v) => v instanceof Date);
  if (!type && !hasDate) return options;
  return { ...options, x: { ...x, type: chartTimeScaleType() } };
}

function themePlot(PlotRaw) {
  const plot = (options = {}) => {
    const themed = applyChartTimeScale(options);
    const incoming = themed.style && typeof themed.style === "object" ? themed.style : {};
    const el = PlotRaw.plot({
      document,
      ...themed,
      className: themed.className || "plot",
      style: {
        background: "transparent",
        color: "var(--text)",
        fontFamily: "inherit",
        overflow: "visible",
        ...incoming,
      },
    });
    if (el && typeof el.setAttribute === "function") {
      const svg = el.tagName === "svg" ? el : el.querySelector?.("svg");
      const target = svg || el;
      if (target && !target.getAttribute("role")) {
        const label = themed.title ? String(themed.title) : themed.y?.label ? String(themed.y.label) : "Chart";
        target.setAttribute("role", "img");
        target.setAttribute("aria-label", label);
      }
    }
    return watchPlotAria(sanitizePlotAria(el));
  };
  return new Proxy(PlotRaw, {
    get(target, prop, recv) {
      if (prop === "plot") return plot;
      const value = Reflect.get(target, prop, recv);
      return typeof value === "function" ? value.bind(target) : value;
    },
  });
}

function emptyChart(message = "No series in this range") {
  const el = document.createElement("p");
  el.className = "obs-md-empty chart-empty";
  el.textContent = message;
  return el;
}

function seriesNames(data) {
  const keys = [];
  const seen = new Set();
  (data || []).forEach((row) => {
    const name = row?.series;
    if (name == null || seen.has(name)) return;
    seen.add(name);
    keys.push(name);
  });
  return keys;
}

/** Hover tip + click-to-pin crosshair for tidy `{date,value,series}` rows. */
function chartPointerTip(tip) {
  if (tip === false) return false;
  const extra = tip && typeof tip === "object" ? tip : {};
  return { maxRadius: Infinity, ...extra };
}

function tidyChartMarks(Plot, data, { type = "line", tip = true, crosshair = true } = {}) {
  const pointerTip = chartPointerTip(tip);
  const seriesMark =
    type === "area"
      ? Plot.areaY(data, { x: "date", y: "value", fill: "series", tip: pointerTip })
      : Plot.lineY(data, { x: "date", y: "value", stroke: "series", tip: pointerTip });
  const marks = [seriesMark];
  if (crosshair !== false) {
    marks.push(Plot.crosshairX(data, { x: "date", y: "value", maxRadius: Infinity }));
  }
  marks.push(Plot.ruleY([0]));
  return marks;
}

function timeXScale(time, x) {
  return {
    ...(time?.start && time?.end ? { domain: [time.start, time.end] } : {}),
    ...(x || {}),
    type: chartTimeScaleType(),
  };
}

function maxTidyValue(data) {
  let max = 0;
  (data || []).forEach((row) => {
    const v = +row?.value;
    if (isFinite(v) && v > max) max = v;
  });
  return max;
}

/** Y scale for tidy series. PromQL percents are already 0–100; do not pass Plot `percent` (that ×100). */
function timeYScale(data, { label, percent, y } = {}) {
  const scale = { grid: true, label, zero: true, nice: true };
  const max = maxTidyValue(data);
  if (percent) scale.domain = [0, Math.max(100, max)];
  else if (max <= 0) scale.domain = [0, 1];
  return { ...scale, ...(y || {}) };
}

function bindLegendToggle(el, allSeries, hidden, redraw) {
  if (!el || typeof el.querySelectorAll !== "function") return el;
  el.querySelectorAll(".plot-swatch").forEach((swatch, i) => {
    const label = (swatch.querySelector(".plot-swatch-label")?.textContent || swatch.textContent || "").trim();
    const name = allSeries.includes(label) ? label : allSeries[i];
    if (name == null || name === "") return;
    swatch.setAttribute("role", "button"); // role="button"
    swatch.setAttribute("tabindex", "0");
    const pressed = !hidden.has(name);
    swatch.setAttribute("aria-pressed", pressed ? "true" : "false");
    swatch.classList.toggle("is-off", !pressed);
    const toggle = (event) => {
      event.preventDefault();
      if (hidden.has(name)) hidden.delete(name);
      else hidden.add(name);
      redraw();
    };
    swatch.addEventListener("click", toggle);
    swatch.addEventListener("keydown", (event) => {
      if (event.key !== "Enter" && event.key !== " ") return;
      toggle(event);
    });
  });
  return el;
}

function makeChartKeys() {
  return {
    seq: 0,
    current: "",
    next() {
      return `plot-${this.seq++}`;
    },
  };
}

/** Wrap a bare Plot SVG so the legend slot and figure share a column. */
function wrapPlotFigure(node) {
  if (!node || node.tagName === "FIGURE") return node;
  const fig = document.createElement("figure");
  fig.append(node);
  return fig;
}

/** Reuse Plot swatches, or insert an empty slot above svg.plot. */
function ensureLegendSlot(node) {
  if (!node) return node;
  const fig = wrapPlotFigure(node);
  if (typeof fig.querySelector !== "function") return fig;
  const swatches = fig.querySelector(".plot-swatches");
  if (swatches) {
    swatches.classList.add("obs-md-legend-slot");
    return fig;
  }
  if (!fig.querySelector(":scope > .obs-md-legend-slot")) {
    const slot = document.createElement("div");
    slot.className = "obs-md-legend-slot";
    slot.setAttribute("aria-hidden", "true");
    const svg = fig.querySelector("svg.plot") || fig.querySelector("svg");
    if (svg) svg.before(slot);
    else fig.prepend(slot);
  }
  return fig;
}

const alignLegendPages = new Set();
let alignLegendRaf = 0;

function scheduleAlignLegendSlots(fromEl) {
  const page = fromEl?.closest?.(".obs-md-page") || fromEl;
  if (page) alignLegendPages.add(page);
  if (alignLegendRaf) return;
  alignLegendRaf = requestAnimationFrame(() => {
    alignLegendRaf = 0;
    const pages = [...alignLegendPages];
    alignLegendPages.clear();
    pages.forEach((el) => alignLegendSlots(el));
  });
}

/** Match legend-slot min-height across cards in the same grid row. */
function alignLegendSlots(fromEl) {
  const page =
    fromEl?.closest?.(".obs-md-page") || (fromEl && typeof fromEl.querySelectorAll === "function" ? fromEl : null);
  if (!page) return;
  page.querySelectorAll(".grid").forEach((grid) => {
    const slots = [...grid.querySelectorAll(":scope > .card .obs-md-legend-slot")];
    if (slots.length < 2) return;
    slots.forEach((slot) => {
      slot.style.minHeight = "";
      slot.classList.remove("is-spaced");
    });
    const rows = new Map();
    slots.forEach((slot) => {
      const card = slot.closest(".card");
      if (!card || !grid.contains(card)) return;
      const key = Math.round(card.offsetTop);
      if (!rows.has(key)) rows.set(key, []);
      rows.get(key).push(slot);
    });
    rows.forEach((row) => {
      if (row.length < 2) return;
      const h = Math.max(0, ...row.map((slot) => slot.offsetHeight));
      row.forEach((slot) => {
        slot.style.minHeight = h ? `${h}px` : "";
        slot.classList.toggle("is-spaced", h > 0 && !slot.classList.contains("plot-swatches"));
      });
    });
  });
}

const CHART_COLOR_RANGE = [
  "var(--chart-1)",
  "var(--chart-2)",
  "var(--chart-3)",
  "var(--chart-4)",
  "var(--chart-5)",
  "var(--chart-6)",
  "var(--chart-7)",
  "var(--chart-8)",
];

function makeChartFactories(Plot, time, hiddenByChart, chartKeys) {
  const paint = (type) => (data, opts = {}) => {
    const key = opts.legendKey || chartKeys.current || chartKeys.next();
    const rows = Array.isArray(data) ? data : [];
    const empty = !rows.length;
    const holder = document.createElement("div");
    holder.className = "obs-md-chart";
    const draw = () => {
      if (!hiddenByChart.has(key)) hiddenByChart.set(key, new Set());
      const hidden = hiddenByChart.get(key);
      const allSeries = seriesNames(rows);
      const visible = rows.filter((row) => !hidden.has(row?.series));
      const { width, label, percent, title, color, height = 240, y, x, tip, crosshair, marks: extraMarks } = opts;
      const marks = visible.length
        ? tidyChartMarks(Plot, visible, { type, tip, crosshair })
        : [Plot.ruleY([0])];
      if (Array.isArray(extraMarks)) marks.push(...extraMarks.filter(Boolean));
      let node = Plot.plot({
        width,
        height,
        title,
        x: timeXScale(time, x),
        y: timeYScale(visible, { label, percent, y }),
        color: {
          legend: allSeries.length > 1,
          domain: allSeries, // color.domain
          range: CHART_COLOR_RANGE,
          ...(color || {}),
        },
        marks,
      });
      bindLegendToggle(node, allSeries, hidden, draw);
      node = ensureLegendSlot(node);
      holder.replaceChildren(node);
      if (empty) holder.append(emptyChart(opts.empty || "No series in this range"));
      scheduleAlignLegendSlots(holder);
    };
    draw();
    return holder;
  };
  return { linePlot: paint("line"), areaPlot: paint("area") };
}

function wrapProm(prom, time, status) {
  const run = async (fn, empty) => {
    try {
      return await fn();
    } catch (e) {
      if (isAbortError(e)) return empty;
      status.failed = true;
      if (isTimeoutError(e)) status.timedOut = true;
      return empty;
    }
  };
  return {
    ...prom,
    fetchInstant: (expr) => run(() => prom.fetchInstant(expr), []),
    fetchRange: (expr, start, end, step) => run(() => prom.fetchRange(expr, start, end, step), []),
    fetchRangeLabeled: (expr, start, end, step, labelKey) =>
      run(() => prom.fetchRangeLabeled(expr, start, end, step, labelKey), {}),
    async series(expr, { label = "series", topN, includeZero = true } = {}) {
      return run(async () => {
        const labeled = await prom.fetchRangeLabeled(
          expr,
          time.startSec,
          time.endSec,
          time.step,
          label
        );
        let keys = Object.keys(labeled || {});
        if (topN) keys = pickTopSeriesKeys(labeled, topN, { includeZero });
        const rows = [];
        keys.forEach((series) => {
          (labeled[series] || []).forEach((point) => {
            rows.push({ date: point.date, value: point.value, series });
          });
        });
        return rows;
      }, []);
    },
    async instant(expr, { label } = {}) {
      return run(async () => {
        const rows = await prom.fetchInstant(expr);
        if (!rows?.length) return null;
        if (label) {
          return rows.map((row) => ({
            series: row.metric?.[label] || "unknown",
            value: parseFloat(row.value?.[1]),
            metric: row.metric,
          }));
        }
        if (rows.length === 1) {
          const n = parseFloat(rows[0].value?.[1]);
          return isFinite(n) ? n : null;
        }
        return rows.map((row) => ({
          value: parseFloat(row.value?.[1]),
          metric: row.metric,
        }));
      }, null);
    },
  };
}

function paintPromStatus(root, status) {
  const el = root.querySelector("#obs-prom-status");
  if (!el) return;
  if (!status.failed) {
    el.classList.add("hidden");
    el.innerHTML = "";
    return;
  }
  el.classList.remove("hidden");
  const cause = status.timedOut
    ? "Prometheus timed out after 15 seconds."
    : "Prometheus returned an error.";
  const hint = status.timedOut
    ? " Try a shorter time range, or retry."
    : " Retry, or check that Prometheus is reachable.";
  el.innerHTML = `<p class="flush">${cause}${hint} Retrying automatically…</p>
    <button type="button" class="btn btn-ghost" data-obs-prom-retry>Retry</button>`;
}

function contentScroller(root) {
  return (root && typeof root.closest === "function" && root.closest(".content")) || document.querySelector(".content");
}

function isVisibleNode(el) {
  if (!el || typeof el.getClientRects !== "function") return false;
  if (!el.getClientRects().length) return false;
  const style = typeof getComputedStyle === "function" ? getComputedStyle(el) : null;
  if (style && (style.visibility === "hidden" || style.display === "none")) return false;
  return true;
}

function liveChartTipPinned(page) {
  if (!page || typeof page.querySelectorAll !== "function") return false;
  return [...page.querySelectorAll("[role='group'][aria-label='tip']")].some((tip) => {
    if (!isVisibleNode(tip)) return false;
    return Boolean(tip.querySelector("path, text"));
  });
}

const ZOOM_DRAG_PX = 6;

function plotScaleRoot(svg) {
  const figure = svg?.closest?.("figure");
  if (figure && typeof figure.scale === "function") return figure;
  return svg;
}

function plotScaleX(svg) {
  const root = plotScaleRoot(svg);
  if (root && typeof root.scale === "function") return root.scale("x") || null;
  if (svg && svg !== root && typeof svg.scale === "function") return svg.scale("x") || null;
  return null;
}

function clientToSvgX(svg, clientX, clientY = 0) {
  const ctm = svg.getScreenCTM?.();
  if (!ctm) return null;
  const inv = ctm.inverse();
  return clientX * inv.a + clientY * inv.c + inv.e;
}

function asDate(value) {
  if (value instanceof Date) {
    const t = value.getTime();
    return isFinite(t) ? value : null;
  }
  if (typeof value === "number" && isFinite(value)) return new Date(value);
  return null;
}

function invertPlotX(svg, scale, clientX, clientY, time) {
  const svgX = clientToSvgX(svg, clientX, clientY);
  if (svgX == null) return null;
  if (typeof scale?.invert === "function") {
    const inverted = asDate(scale.invert(svgX));
    if (inverted) return inverted;
  }
  const range = scale?.range;
  const domain = scale?.domain;
  const t0 = asDate(domain?.[0]) || time?.start;
  const t1 = asDate(domain?.[1]) || time?.end;
  const r0 = Number(range?.[0]);
  const r1 = Number(range?.[1]);
  if (!(t0 instanceof Date) || !(t1 instanceof Date) || !isFinite(r0) || !isFinite(r1) || r0 === r1) {
    return null;
  }
  const t = (svgX - r0) / (r1 - r0);
  return new Date(t0.getTime() + t * (t1.getTime() - t0.getTime()));
}

function invertClientX(svg, scale, clientX, time) {
  const box = svg.getBoundingClientRect();
  const [minX, maxX] = plotScreenXRange(svg, scale);
  const left = isFinite(minX) && isFinite(maxX) && maxX - minX >= 8 ? minX : box.left;
  const right = isFinite(minX) && isFinite(maxX) && maxX - minX >= 8 ? maxX : box.right;
  const t0 = asDate(scale?.domain?.[0]) || time?.start;
  const t1 = asDate(scale?.domain?.[1]) || time?.end;
  if (t0 instanceof Date && t1 instanceof Date && right !== left) {
    const t = Math.min(1, Math.max(0, (clientX - left) / (right - left)));
    return new Date(t0.getTime() + t * (t1.getTime() - t0.getTime()));
  }
  return invertPlotX(svg, scale, clientX, 0, time);
}

function plotFromEventTarget(target, stack) {
  if (!target || typeof target.closest !== "function") return null;
  if (target.closest(".plot-swatch")) return null;
  const tag = String(target.tagName || "");
  if (tag === "BUTTON" || tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT") return null;
  if (tag === "A" && !target.closest("svg.plot")) return null;
  const direct = target.closest("svg.plot");
  if (direct && stack.contains(direct) && !direct.closest(".is-staging")) return direct;
  const holder = target.closest(".obs-md-chart, .obs-md-resize");
  if (!holder || !stack.contains(holder) || holder.closest(".is-staging")) return null;
  return holder.querySelector("svg.plot");
}

function clampDate(value, start, end) {
  if (!(value instanceof Date) || !(start instanceof Date) || !(end instanceof Date)) return value;
  const t = value.getTime();
  return new Date(Math.min(end.getTime(), Math.max(start.getTime(), t)));
}

function chartZoomHolder(svg) {
  return svg.closest(".obs-md-chart") || svg.closest(".obs-md-resize") || svg.parentElement;
}

function ensureZoomOverlay(holder) {
  let overlay = holder.querySelector(":scope > .obs-md-zoom-overlay");
  if (overlay) return overlay;
  overlay = document.createElement("div");
  overlay.className = "obs-md-zoom-overlay";
  overlay.setAttribute("aria-hidden", "true");
  const range = document.createElement("div");
  range.className = "obs-md-zoom-range";
  overlay.append(range);
  holder.append(overlay);
  return overlay;
}

function plotScreenXRange(svg, scale) {
  const box = svg.getBoundingClientRect();
  const range = scale?.range;
  const userWidth = Number(svg.viewBox?.baseVal?.width) || box.width;
  if (!Array.isArray(range) || range.length < 2 || !userWidth) return [box.left, box.right];
  const r0 = Math.min(range[0], range[1]);
  const r1 = Math.max(range[0], range[1]);
  const left = box.left + (r0 / userWidth) * box.width;
  const right = box.left + (r1 / userWidth) * box.width;
  if (!isFinite(left) || !isFinite(right) || right - left < 8) return [box.left, box.right];
  return [left, right];
}

function layoutZoomOverlay(overlay, holder, svg, clientX0, clientX1, xScale) {
  const holderRect = holder.getBoundingClientRect();
  const svgRect = svg.getBoundingClientRect();
  overlay.style.setProperty("top", `${svgRect.top - holderRect.top}px`);
  overlay.style.setProperty("height", `${Math.max(0, svgRect.height)}px`);
  overlay.style.setProperty("left", "0");
  overlay.style.setProperty("width", "100%");
  const [minX, maxX] = plotScreenXRange(svg, xScale);
  const left = Math.max(minX, Math.min(clientX0, clientX1)) - holderRect.left;
  const right = Math.min(maxX, Math.max(clientX0, clientX1)) - holderRect.left;
  const band = overlay.querySelector(".obs-md-zoom-range");
  if (!band) return;
  band.style.setProperty("left", `${left}px`);
  band.style.setProperty("width", `${Math.max(0, right - left)}px`);
}

function suppressNextClick(el) {
  if (!el || typeof el.addEventListener !== "function") return;
  const suppress = (event) => {
    event.preventDefault();
    event.stopPropagation();
  };
  el.addEventListener("click", suppress, { capture: true, once: true });
}

/** Drag a time subset on any svg.plot; setZoom refetches the whole dashboard. */
function bindChartZoom(root, timeCtl) {
  const stack = root?.querySelector?.(".obs-md-stack") || root;
  if (!stack || typeof timeCtl?.setZoom !== "function") return () => {};
  if (typeof stack.setAttribute === "function") stack.setAttribute("data-obs-chart-zoom", "");

  let drag = null;
  const cap = { capture: true };
  const moveCap = { capture: true, passive: false };

  const samePointer = (event, current) => {
    if (event.pointerId == null || current.pointerId == null) return true;
    return event.pointerId === current.pointerId;
  };

  const clearOverlay = (holder) => {
    holder?.classList?.remove("is-selecting");
    holder?.querySelector?.(":scope > .obs-md-zoom-overlay")?.remove();
  };

  const endDrag = (event, cancel) => {
    const current = drag;
    drag = null;
    if (!current) return;
    try {
      if (current.captured && current.pointerId != null && current.svg?.hasPointerCapture?.(current.pointerId)) {
        current.svg.releasePointerCapture(current.pointerId);
      }
    } catch {
      /* ignore */
    }
    clearOverlay(current.holder);
    if (cancel || !current.selecting || !event) return;
    const time = timeCtl.getWindow?.();
    const startRaw = invertClientX(current.svg, current.scale, current.startClientX, time);
    const endRaw = invertClientX(current.svg, current.scale, current.lastClientX, time);
    if (!startRaw || !endRaw) return;
    const start = clampDate(startRaw < endRaw ? startRaw : endRaw, time?.start, time?.end);
    const end = clampDate(startRaw < endRaw ? endRaw : startRaw, time?.start, time?.end);
    if (!(start instanceof Date) || !(end instanceof Date) || end - start < 30000) return;
    suppressNextClick(current.svg);
    timeCtl.setZoom(start, end);
  };

  const onMove = (event) => {
    if (!drag || !samePointer(event, drag)) return;
    drag.lastClientX = event.clientX;
    drag.lastClientY = event.clientY;
    const dx = Math.abs(event.clientX - drag.startClientX);
    if (!drag.selecting && dx < ZOOM_DRAG_PX) return;
    if (!drag.selecting) {
      drag.selecting = true;
      drag.holder = chartZoomHolder(drag.svg);
      if (!drag.holder) return;
      drag.holder.classList.add("is-selecting");
      if (event.pointerId != null) {
        try {
          drag.svg.setPointerCapture?.(event.pointerId);
          drag.captured = true;
        } catch {
          drag.captured = false;
        }
      }
    }
    if (typeof event.preventDefault === "function" && event.cancelable) event.preventDefault();
    const overlay = ensureZoomOverlay(drag.holder);
    layoutZoomOverlay(overlay, drag.holder, drag.svg, drag.startClientX, event.clientX, drag.scale);
  };

  const onUp = (event) => {
    if (!drag || !samePointer(event, drag)) return;
    drag.lastClientX = event.clientX;
    drag.lastClientY = event.clientY;
    endDrag(event, false);
  };

  const onCancel = (event) => {
    if (drag && !samePointer(event, drag)) return;
    endDrag(event, true);
  };

  const onKeyDown = (event) => {
    if (event.key !== "Escape") return;
    endDrag(event, true);
  };

  const onDown = (event) => {
    if (event.button != null && event.button !== 0) return;
    if (drag) return;
    const svg = plotFromEventTarget(event.target, stack);
    if (!svg) return;
    const scale = plotScaleX(svg);
    drag = {
      svg,
      scale,
      holder: null,
      selecting: false,
      captured: false,
      pointerId: event.pointerId,
      startClientX: event.clientX,
      startClientY: event.clientY,
      lastClientX: event.clientX,
      lastClientY: event.clientY,
    };
  };

  document.addEventListener("pointerdown", onDown, cap);
  document.addEventListener("mousedown", onDown, cap);
  document.addEventListener("pointermove", onMove, moveCap);
  document.addEventListener("mousemove", onMove, moveCap);
  document.addEventListener("pointerup", onUp, cap);
  document.addEventListener("mouseup", onUp, cap);
  document.addEventListener("pointercancel", onCancel, cap);
  window.addEventListener("keydown", onKeyDown);
  return () => {
    document.removeEventListener("pointerdown", onDown, cap);
    document.removeEventListener("mousedown", onDown, cap);
    document.removeEventListener("pointermove", onMove, moveCap);
    document.removeEventListener("mousemove", onMove, moveCap);
    document.removeEventListener("pointerup", onUp, cap);
    document.removeEventListener("mouseup", onUp, cap);
    document.removeEventListener("pointercancel", onCancel, cap);
    window.removeEventListener("keydown", onKeyDown);
    endDrag(null, true);
  };
}

function makeResizeStop() {
  const resizeStops = [];
  return {
    register: (fn) => resizeStops.push(fn),
    stop: () => {
      while (resizeStops.length) {
        try {
          resizeStops.pop()();
        } catch {
          /* ignore */
        }
      }
    },
  };
}

function makeDisplay(container) {
  const append = (node) => {
    if (node == null || node === false) return null;
    if (typeof node === "string" || typeof node === "number") {
      const p = document.createElement("p");
      p.textContent = String(node);
      container.append(p);
      return p;
    }
    if (node instanceof Node) {
      if (node.nodeType === 11) {
        const wrap = document.createElement("div");
        wrap.className = "obs-md-block";
        wrap.append(node);
        container.append(wrap);
        return wrap;
      }
      if (node.nodeName === "DIV" && node.classList.contains("obs-md-block")) {
        container.append(node);
        return node;
      }
      const wrap = document.createElement("div");
      wrap.className = "obs-md-block";
      wrap.append(node);
      container.append(wrap);
      return wrap;
    }
    return null;
  };
  const display = (value) => append(value);
  display.html = (strings, ...values) => append(html(strings, ...values));
  return display;
}

function makeResize(registerStop, emptyMessage, chartKeys) {
  const message = () =>
    typeof emptyMessage === "function"
      ? emptyMessage()
      : emptyMessage || "No series in this range";
  const stopFns = [];
  if (typeof registerStop === "function") {
    registerStop(() => {
      while (stopFns.length) {
        try {
          stopFns.pop()();
        } catch {
          /* ignore */
        }
      }
    });
  }
  return (fn) => {
    const el = document.createElement("div");
    el.className = "obs-md-resize";
    const chartKey = chartKeys && typeof chartKeys.next === "function" ? chartKeys.next() : "";
    let lastWidth = 0;
    const paint = () => {
      const width = Math.floor(el.getBoundingClientRect().width || 0);
      if (!width) return;
      if (Math.abs(width - lastWidth) < 1 && el.childNodes.length) return;
      lastWidth = width;
      let node;
      try {
        if (chartKeys) chartKeys.current = chartKey;
        node = fn(width);
      } catch {
        node = emptyChart(message());
      } finally {
        if (chartKeys) chartKeys.current = "";
      }
      el.replaceChildren(node || emptyChart(message()));
    };
    const ro = new ResizeObserver(() => paint());
    ro.observe(el);
    stopFns.push(() => ro.disconnect());
    queueMicrotask(paint);
    return el;
  };
}

/**
 * Host chrome + time bar + re-run Markdown/Plot body when the window changes.
 */
export async function runMarkdownPage(ctx, spec = {}) {
  const { root, prom, onStop, href, job, instance, kit } = ctx;
  const PlotRaw = await loadPlot();
  const Plot = themePlot(PlotRaw);
  const kind = String(spec.kind || ctx.meta?.kind || "list").toLowerCase();
  const list = String(spec.list || "");
  const listHref = list && href?.plugin ? href.plugin(job, list) : href?.monitoring;
  const listLabel = spec.listLabel || list || "Dashboards";
  const title = spec.page?.title || ctx.title || "";
  const timeBarOpt = spec.timeBar;
  const wantTimeBar = timeBarOpt !== false;
  const pinnedRange = typeof timeBarOpt === "string" && timeBarOpt.trim() ? timeBarOpt.trim() : "";
  const initialRange = pinnedRange
    ? resolveDashboardRange(pinnedRange)
    : resolveDashboardRange(readObserveContext(ctx.bucketId).range || DEFAULT_TIME_RANGE);

  const crumbs =
    spec.page?.crumbs ||
    (kind === "detail"
      ? [
          { label: "Dashboards", href: href.monitoring },
          ...(list
            ? [{ label: listLabel, href: listHref }]
            : []),
        ]
      : [
          { label: "Dashboards", href: href.monitoring },
          { label: title || "Dashboard" },
        ]);

  const pageOpts = {
    title: kind === "detail" && instance ? instance : title,
    titleClass: kind === "detail" ? "mono" : spec.page?.titleClass || "",
    titleId: spec.page?.titleId || "",
    crumbs,
    rootClass: spec.page?.rootClass || (kind === "detail" ? "obs-detail" : "obs-md-root"),
    headClass: spec.page?.headClass || (kind === "detail" ? "obs-detail-head" : ""),
    lead: spec.page?.lead || "",
    body:
      (wantTimeBar ? timeBarHtml({ initial: initialRange }) : "") +
      `<div id="obs-prom-status" class="hidden callout callout-warn section-note" role="status"></div>` +
      `<div class="obs-md-stack"><div id="obs-md-body" class="obs-md-page"></div></div>`,
  };
  ctx.page(pageOpts);

  let generation = 0;
  let timeCtl = null;
  if (wantTimeBar) {
    let rangeLoadTimer = 0;
    timeCtl = bindTimeBar(root, {
      initial: initialRange,
      onChange: (win) => {
        if (win?.label && win.label !== "zoom") {
          writeObserveContext(ctx.bucketId, { range: win.label });
        }
        prom.abort?.();
        generation += 1;
        if (rangeLoadTimer) clearTimeout(rangeLoadTimer);
        rangeLoadTimer = setTimeout(() => {
          rangeLoadTimer = 0;
          rerun();
        }, 100);
      },
    });
    const stopZoom = bindChartZoom(root, timeCtl);
    if (typeof onStop === "function") {
      onStop(() => {
        if (rangeLoadTimer) clearTimeout(rangeLoadTimer);
        stopZoom();
        timeCtl.destroy?.();
      });
    }
  }

  const stack = root.querySelector(".obs-md-stack");
  let body = root.querySelector("#obs-md-body");
  let rerunBusy = false;
  let rerunAgain = false;
  let stopResize = () => {};
  let stopStaging = () => {};
  const hiddenByChart = new Map();
  if (typeof onStop === "function") {
    onStop(() => {
      stopResize();
      stopStaging();
    });
  }

  function discardStaging(staging, nextStop) {
    if (typeof nextStop === "function") nextStop();
    if (staging && staging !== body) staging.remove();
  }

  async function rerun() {
    if (rerunBusy) {
      rerunAgain = true;
      return;
    }
    rerunBusy = true;
    const gen = ++generation;
    const status = { failed: false, timedOut: false };
    const live = stack?.querySelector("#obs-md-body") || body;
    const keepLive = Boolean(live && live.childNodes.length);
    const resizeCtl = makeResizeStop();
    let staging = null;
    stopStaging = resizeCtl.stop;
    if (stack) stack.setAttribute("aria-busy", "true");
    try {
      prom.reset?.();
      const time = timeCtl
        ? timeCtl.getWindow()
        : {
            start: new Date(),
            end: new Date(),
            startSec: 0,
            endSec: 0,
            step: 15,
            label: "15m",
          };
      const emptyMsg = () => (status.timedOut ? "Timed out" : "No series in this range");
      let target = live;
      if (keepLive && stack) {
        staging = document.createElement("div");
        staging.className = "obs-md-page is-staging";
        staging.setAttribute("aria-hidden", "true");
        stack.append(staging);
        target = staging;
      }
      const display = makeDisplay(target);
      const chartKeys = makeChartKeys();
      const resize = makeResize(resizeCtl.register, emptyMsg, chartKeys);
      const wrapped = wrapProm(prom, time, status);
      const { linePlot, areaPlot } = makeChartFactories(Plot, time, hiddenByChart, chartKeys);
      const nav = dashboardLinks({ href, job });
      await spec.run?.({
        Plot,
        display,
        resize,
        html,
        card,
        twoCol,
        columns,
        stat,
        hrefTo: nav.hrefTo,
        link: nav.link,
        drill: nav.drill,
        linkList: nav.linkList,
        instances: nav.instances,
        job,
        instance,
        prom: wrapped,
        kiveJobSelector: kit?.kiveJobSelector || kiveJobSelector,
        time,
        emptyChart: (msg) => emptyChart(msg || emptyMsg()),
        linePlot: (data, opts) => linePlot(data, { ...opts, empty: emptyMsg() }),
        areaPlot: (data, opts) => areaPlot(data, { ...opts, empty: emptyMsg() }),
        formatCount: kit?.formatCount || formatCount,
        formatPercent: kit?.formatPercent || formatPercent,
        formatLatencyMs: kit?.formatLatencyMs || formatLatencyMs,
        formatGB: kit?.formatGB || formatGB,
        formatNetSpeed: kit?.formatNetSpeed || formatNetSpeed,
        formatIops: kit?.formatIops || formatIops,
        formatDiskThroughput: kit?.formatDiskThroughput || formatDiskThroughput,
        href,
      });
      if (gen !== generation) {
        discardStaging(staging, resizeCtl.stop);
        stopStaging = () => {};
        return;
      }
      const scroller = contentScroller(root);
      const scrollTop = scroller ? scroller.scrollTop : 0;
      if (staging && staging !== live) {
        if (staging.childNodes.length) {
          const prevStop = stopResize;
          staging.classList.remove("is-staging");
          staging.removeAttribute("aria-hidden");
          staging.id = "obs-md-body";
          live.replaceWith(staging);
          body = staging;
          stopResize = resizeCtl.stop;
          stopStaging = () => {};
          prevStop();
        } else {
          discardStaging(staging, resizeCtl.stop);
          stopStaging = () => {};
        }
      } else {
        stopResize = resizeCtl.stop;
        stopStaging = () => {};
      }
      if (scroller) scroller.scrollTop = scrollTop;
      paintPromStatus(root, status);
      root.querySelector("[data-obs-prom-retry]")?.addEventListener("click", () => {
        rerun();
      });
    } catch (e) {
      discardStaging(staging, resizeCtl.stop);
      stopStaging = () => {};
      if (gen !== generation || isAbortError(e)) return;
      status.failed = true;
      status.timedOut = status.timedOut || isTimeoutError(e);
      paintPromStatus(root, status);
      const liveBody = stack?.querySelector("#obs-md-body") || body;
      if (liveBody && !liveBody.childNodes.length) {
        liveBody.append(emptyChart(status.timedOut ? "Timed out" : e?.message || "Dashboard failed"));
      }
    } finally {
      if (stack) stack.setAttribute("aria-busy", "false");
      rerunBusy = false;
      if (rerunAgain) {
        rerunAgain = false;
        await rerun();
      }
    }
  }

  const onTimeDisplay = () => {
    rerun();
  };
  window.addEventListener("kive:time-display", onTimeDisplay);
  if (typeof onStop === "function") {
    onStop(() => window.removeEventListener("kive:time-display", onTimeDisplay));
  }

  await rerun();

  if (wantTimeBar && timeCtl) {
    ctx.live(
      async () => {
        const label = timeCtl.getWindow()?.label;
        if (label === "custom" || label === "zoom") return;
        const livePage = stack?.querySelector("#obs-md-body") || body;
        if (liveChartTipPinned(livePage)) return;
        await rerun();
      },
      { intervalMs: spec.chartsIntervalMs || OBSERVE_RANGE_REFRESH_MS, immediate: false }
    );
  }

  return { reload: rerun, timeCtl };
}
