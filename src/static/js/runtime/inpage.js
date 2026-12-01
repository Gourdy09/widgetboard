import { coerceSettings } from "../core/manifest.js";
import { widgetFetch } from "./hostFetch.js";
import { buildShell } from "./shell.js";

// Built-in (core.*) widgets run as ES modules in the dashboard page. They ship inside the WidgetBoard
// binary and are exactly as trusted as the host. Installed widgets NEVER come through here: they run in a
// sandboxed frame (frame.js), because an in-page module can call the admin API with the admin's cookie.

const styled = new Set();
export function ensureStyles(url) {
  if (!url || styled.has(url)) return;
  styled.add(url);
  const link = document.createElement("link");
  link.rel = "stylesheet";
  link.href = url;
  document.head.append(link);
}

export const packageUrl = (id, version, file) => `/widgets/${id}/${version}/${file}`;

export function contentBox(el) {
  const cs = getComputedStyle(el);
  return {
    width: Math.max(0, Math.round(el.clientWidth - parseFloat(cs.paddingLeft) - parseFloat(cs.paddingRight))),
    height: Math.max(0, Math.round(el.clientHeight - parseFloat(cs.paddingTop) - parseFloat(cs.paddingBottom))),
  };
}

// Allows a widget about 30 log lines a minute so a chatty widget cannot flood the console.
export function makeLogger(prefix, sink = console) {
  let tokens = 30;
  let last = Date.now();
  return (level, message) => {
    const now = Date.now();
    tokens = Math.min(30, tokens + ((now - last) / 60_000) * 30);
    last = now;
    if (tokens < 1) return;
    tokens -= 1;
    const fn = ["debug", "info", "warn", "error"].includes(level) ? level : "info";
    sink[fn](`[${prefix}]`, String(message).slice(0, 500));
  };
}

export class InPageAdapter {
  #mod = null;
  #ctx = null;
  #timers = new Set();
  #resizers = new Set();
  #ro = null;
  #abort = new AbortController();

  constructor({ id, version, manifest, card, el, fetchFn }) {
    Object.assign(this, { id, version, manifest, card, el, fetchFn });
  }

  async mount() {
    const { id, version, manifest, card, el } = this;
    const mod = (await import(packageUrl(id, version, manifest.entry))).default;
    if (!mod || typeof mod.mount !== "function") throw new Error("the widget's default export has no mount() function");
    // One object per card, so a widget that keeps state on `this` cannot leak it between cards.
    this.#mod = Object.create(mod);

    const shell = buildShell(document, card, manifest.elements);
    el.append(...shell.nodes);

    const timers = this.#timers;
    const track = (kind, fn, ms, ...args) => {
      const handle = (kind === "interval" ? setInterval : setTimeout)(() => {
        if (kind === "timeout") timers.delete(handle);
        try { fn(...args); } catch (err) { log("error", err?.message ?? err); }
      }, Math.max(100, Number(ms) || 0));
      timers.add(handle);
      return handle;
    };
    const log = makeLogger(`${id}`);

    const ctx = {
      id, version, instanceId: card.id,
      settings: coerceSettings(manifest, card.params),
      slots: shell.slots,
      part: shell.part,
      root: el,
      size: { ...contentBox(el), cols: card.col_span, rows: card.row_span },
      onResize: (fn) => {
        this.#resizers.add(fn);
        return () => this.#resizers.delete(fn);
      },
      signal: this.#abort.signal,
      setInterval: (fn, ms, ...a) => track("interval", fn, ms, ...a),
      setTimeout: (fn, ms, ...a) => track("timeout", fn, ms, ...a),
      clearInterval: (h) => { clearInterval(h); timers.delete(h); },
      clearTimeout: (h) => { clearTimeout(h); timers.delete(h); },
      http: { fetch: widgetFetch(id, { fetchFn: this.fetchFn, signal: this.#abort.signal }) },
      log,
    };
    this.#ctx = ctx;

    if (typeof ResizeObserver === "function") {
      this.#ro = new ResizeObserver(() => this.#notify());
      this.#ro.observe(el);
    }
    await this.#mod.mount(ctx); // the per-card object, never the shared export
  }

  #notify() {
    if (!this.#ctx) return;
    this.#ctx.size = { ...this.#ctx.size, ...contentBox(this.el) };
    for (const fn of [...this.#resizers]) {
      try { fn(this.#ctx.size); } catch (err) { this.#ctx.log("error", err?.message ?? err); }
    }
  }

  // Moving a card does nothing; resizing it only tells the widget (no remount).
  resize({ cols, rows }) {
    if (!this.#ctx) return;
    this.#ctx.size = { ...this.#ctx.size, cols, rows };
    this.#notify();
  }

  async refresh() { await this.#mod?.refresh?.(this.#ctx); }

  supportsUpdate() { return typeof this.#mod?.update === "function"; }

  async update(params) {
    this.#ctx.settings = coerceSettings(this.manifest, params);
    await this.#mod.update(this.#ctx);
  }

  async destroy() {
    try { await this.#mod?.unmount?.(this.#ctx); } catch (err) { console.error(`[${this.id}] unmount failed`, err); }
    this.#abort.abort();
    for (const t of this.#timers) { clearInterval(t); clearTimeout(t); }
    this.#timers.clear();
    this.#ro?.disconnect();
    this.#resizers.clear();
    this.el.replaceChildren();
  }
}
