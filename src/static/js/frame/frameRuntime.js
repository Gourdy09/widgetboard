// Host-owned code that runs INSIDE the sandboxed frame of an installed widget, before the widget's own
// code. It is served by WidgetBoard (not by the package), builds the widget's `ctx`, and speaks the
// message protocol of runtime/frame.js with the dashboard page.
//
// It has no imports on purpose: the frame has an opaque origin and the CSP allows scripts from the host
// only. There is no network access here (connect-src 'none'); ctx.http.fetch asks the host to fetch.
(() => {
  "use strict";
  const send = (msg) => parent.postMessage({ wb: 1, ...msg }, "*");
  const SECTIONS = ["title", "subtitle", "main", "footer"];
  const TAGS = { title: "h2", subtitle: "h3", main: "div", footer: "p" };
  const VIS = ["visible", "hidden", "collapsed"];

  let mod = null;
  let ctx = null;
  let state = null;
  const timers = new Set();
  const resizers = new Set();
  const abort = new AbortController();
  const fetches = new Map();
  let rid = 0;
  let logTokens = 30;
  let logLast = Date.now();

  const log = (level, message) => {
    const now = Date.now();
    logTokens = Math.min(30, logTokens + ((now - logLast) / 60000) * 30);
    logLast = now;
    if (logTokens < 1) return;
    logTokens -= 1;
    send({ t: "log", level: ["debug", "info", "warn", "error"].includes(level) ? level : "info", message: String(message).slice(0, 500) });
  };
  window.addEventListener("error", (e) => log("error", e.message));
  window.addEventListener("unhandledrejection", (e) => log("error", e.reason?.message ?? e.reason));

  const applyTheme = (vars) => {
    for (const [k, v] of Object.entries(vars ?? {})) {
      if (/^--wb-[a-z-]+$/.test(k) && typeof v === "string") document.documentElement.style.setProperty(k, v);
    }
  };

  const box = () => ({ width: document.body.clientWidth, height: document.body.clientHeight });
  const notify = () => {
    if (!ctx) return;
    ctx.size = { ...ctx.size, ...box() };
    for (const fn of [...resizers]) {
      try { fn(ctx.size); } catch (err) { log("error", err?.message ?? err); }
    }
  };

  function shell(card, elements) {
    const vis = (key) => (VIS.includes(card.config?.[`${key}_visibility`]) ? card.config[`${key}_visibility`] : "visible");
    const make = (key, tag, className) => {
      const v = vis(key);
      if (v === "collapsed") return null;
      const el = document.createElement(tag);
      el.className = className;
      if (v === "hidden") el.style.visibility = "hidden";
      return el;
    };
    const slots = {};
    const nodes = [];
    if (!elements) {
      for (const key of SECTIONS) {
        const el = make(key, TAGS[key], `card-${key}`);
        if (!el) continue;
        if (key !== "main" && typeof card[key] === "string") el.textContent = card[key];
        slots[key] = el;
        nodes.push(el);
      }
    }
    const part = (key, tag = "div", className = "") => {
      if (!elements?.some((e) => e.key === key)) throw new Error(`ctx.part: "${key}" is not declared in the manifest's elements`);
      return make(key, String(tag), `card-part card-part-${key} ${className}`.trim());
    };
    return { slots, nodes, part };
  }

  function hostFetch(url, init = {}) {
    if (typeof url !== "string" || !url) return Promise.reject(new TypeError("ctx.http.fetch needs a URL string"));
    if (init.body != null && typeof init.body !== "string") return Promise.reject(new TypeError("ctx.http.fetch only supports string bodies"));
    const id = ++rid;
    return new Promise((resolve, reject) => {
      const signal = init.signal;
      const onAbort = () => { send({ t: "fetch-abort", rid: id }); fetches.delete(id); reject(new DOMException("aborted", "AbortError")); };
      if (signal?.aborted) return onAbort();
      signal?.addEventListener("abort", onAbort, { once: true });
      fetches.set(id, { resolve, reject, url });
      send({ t: "fetch", rid: id, url, init: { method: init.method, headers: init.headers, body: init.body } });
    });
  }

  function settle(m) {
    const f = fetches.get(m.rid);
    if (!f) return;
    fetches.delete(m.rid);
    if (!m.ok) {
      const err = new Error(m.error || "request failed");
      err.name = "HostFetchError";
      if (m.status) err.status = m.status;
      return f.reject(err);
    }
    const raw = m.raw;
    f.resolve({
      ok: raw.ok, status: raw.status, statusText: "", url: f.url,
      headers: { get: (n) => raw.headers?.[String(n).toLowerCase()] ?? null },
      text: async () => raw.body ?? "",
      json: async () => JSON.parse(raw.body ?? ""),
    });
  }

  async function init(m) {
    state = m;
    applyTheme(m.theme);
    const base = document.createElement("link");
    base.rel = "stylesheet";
    base.href = "/static/css/core/card.css";
    document.head.insertBefore(base, document.head.firstChild);
    document.body.classList.add("wb-frame-root");
    try {
      const exported = (await import(m.entry)).default;
      if (!exported || typeof exported.mount !== "function") throw new Error("the widget's default export has no mount() function");
      mod = Object.create(exported);
      const sh = shell(m.card, m.elements);
      document.body.append(...sh.nodes);
      const track = (kind, fn, ms, ...args) => {
        const h = (kind === "interval" ? setInterval : setTimeout)(() => {
          if (kind === "timeout") timers.delete(h);
          try { fn(...args); } catch (err) { log("error", err?.message ?? err); }
        }, Math.max(100, Number(ms) || 0));
        timers.add(h);
        return h;
      };
      ctx = {
        id: m.id, version: m.version, instanceId: m.instanceId,
        settings: Object.freeze({ ...m.settings }),
        slots: sh.slots, part: sh.part, root: document.body,
        size: { ...box(), cols: m.size.cols, rows: m.size.rows },
        onResize: (fn) => { resizers.add(fn); return () => resizers.delete(fn); },
        signal: abort.signal,
        setInterval: (fn, ms, ...a) => track("interval", fn, ms, ...a),
        setTimeout: (fn, ms, ...a) => track("timeout", fn, ms, ...a),
        clearInterval: (h) => { clearInterval(h); timers.delete(h); },
        clearTimeout: (h) => { clearTimeout(h); timers.delete(h); },
        http: { fetch: (url, i) => hostFetch(url, { ...i, signal: i?.signal ?? abort.signal }) },
        log,
      };
      new ResizeObserver(notify).observe(document.body);
      await mod.mount(ctx);
      send({ t: "mounted", hasUpdate: typeof mod.update === "function" });
    } catch (err) {
      send({ t: "mount-error", message: err?.message ?? String(err) });
    }
  }

  async function run(m, work) {
    try { await work(); send({ t: "done", rid: m.rid }); } catch (err) { send({ t: "failed", rid: m.rid, message: err?.message ?? String(err) }); }
  }

  async function destroy() {
    try { await mod?.unmount?.(ctx); } catch (err) { log("error", err?.message ?? err); }
    abort.abort();
    for (const t of timers) { clearInterval(t); clearTimeout(t); }
    timers.clear();
    resizers.clear();
  }

  window.addEventListener("message", (ev) => {
    if (ev.source !== parent) return; // only the dashboard page that embeds this frame
    const m = ev.data;
    if (!m || m.wb !== 1 || typeof m.t !== "string") return;
    switch (m.t) {
      case "init": if (!state) init(m); break;
      case "refresh": run(m, () => mod?.refresh?.(ctx)); break;
      case "update": run(m, async () => { ctx.settings = Object.freeze({ ...m.settings }); await mod.update(ctx); }); break;
      case "resize": if (ctx) { ctx.size = { ...ctx.size, cols: m.size.cols, rows: m.size.rows }; notify(); } break;
      case "theme": applyTheme(m.theme); window.dispatchEvent(new Event("wb:relayout")); break;
      case "fetch-result": settle(m); break;
      case "destroy": destroy(); break;
      default: break;
    }
  });

  send({ t: "ready" });
})();
