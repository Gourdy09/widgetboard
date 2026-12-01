import { coerceSettings } from "../core/manifest.js";
import { buildRequest, proxyFetch } from "./hostFetch.js";
import { makeLogger, packageUrl } from "./inpage.js";

// Installed widgets run in a sandboxed frame (docs/WIDGET_SPEC.md section 8):
//   <iframe sandbox="allow-scripts">   no allow-same-origin, ever
// The frame document comes from /widgets/<id>/<version>/_frame with its own CSP (no network at all), and it
// can only talk to this page through the messages handled here. Everything else a widget wants (network,
// logging) is asked for by message and checked here or on the server.
//
// The page accepts a message only when ALL of these hold: it comes from the window of the frame this
// adapter created, its origin is "null" (what a sandboxed frame reports), and it has a known type and the
// right shape. Anything else is ignored.

const MAX_BODY = 64 * 1024 + 4096;
const MAX_INFLIGHT = 6;
const isObject = (v) => v !== null && typeof v === "object" && !Array.isArray(v);

// Validates the request a frame asked the host to make. Returns the proxy request or throws.
export function checkFrameFetch(msg) {
  const init = msg.init ?? {};
  if (!isObject(init)) throw new TypeError("bad init");
  if (typeof msg.url !== "string" || msg.url.length > 2048) throw new TypeError("bad url");
  if (init.method !== undefined && typeof init.method !== "string") throw new TypeError("bad method");
  if (init.body !== undefined && (typeof init.body !== "string" || init.body.length > MAX_BODY)) throw new TypeError("bad body");
  if (init.headers !== undefined) {
    if (!isObject(init.headers) || Object.keys(init.headers).length > 10) throw new TypeError("bad headers");
    for (const v of Object.values(init.headers)) if (typeof v !== "string") throw new TypeError("bad header value");
  }
  return buildRequest(msg.url, init);
}

export class FrameAdapter {
  #frame = null;
  #pending = new Map(); // rid -> { resolve, reject }
  #fetches = new Map(); // rid -> AbortController
  #rid = 0;
  #onMessage = null;
  #readyResolve = null;
  #mounted = null;
  #hasUpdate = false;
  #log;
  #theme;
  #card;

  constructor({ id, version, manifest, card, el, fetchFn, theme }) {
    Object.assign(this, { id, version, manifest, el, fetchFn });
    this.#card = card;
    this.#theme = theme ?? {};
    this.#log = makeLogger(id);
  }

  get frame() { return this.#frame; }

  #post(msg) {
    // The frame has an opaque origin, so the only possible target origin is "*". Nothing sent here is
    // secret: settings are non-secret by definition and the theme is public.
    this.#frame?.contentWindow?.postMessage({ wb: 1, ...msg }, "*");
  }

  #request(msg) {
    const rid = ++this.#rid;
    return new Promise((resolve, reject) => {
      this.#pending.set(rid, { resolve, reject });
      this.#post({ ...msg, rid });
    });
  }

  async mount() {
    const { id, version, manifest, el } = this;
    const ready = new Promise((resolve) => { this.#readyResolve = resolve; });
    const mounted = new Promise((resolve, reject) => { this.#mounted = { resolve, reject }; });

    const frame = document.createElement("iframe");
    frame.className = "widget-frame";
    frame.setAttribute("sandbox", "allow-scripts"); // never add allow-same-origin
    frame.setAttribute("referrerpolicy", "no-referrer");
    frame.setAttribute("title", manifest.name);
    frame.style.cssText = "flex:1 1 0;min-height:0;width:100%;border:0;background:transparent;color-scheme:normal";
    this.#frame = frame;

    this.#onMessage = (ev) => this.#handle(ev);
    window.addEventListener("message", this.#onMessage);
    frame.src = `/widgets/${id}/${version}/_frame`;
    el.append(frame);

    await ready;
    this.#post({
      t: "init",
      id, version,
      entry: new URL(packageUrl(id, version, manifest.entry), location.origin).href,
      instanceId: this.#card.id,
      card: { title: this.#card.title, subtitle: this.#card.subtitle, footer: this.#card.footer, config: this.#card.config },
      elements: manifest.elements ?? null,
      settings: coerceSettings(manifest, this.#card.params),
      size: { cols: this.#card.col_span, rows: this.#card.row_span },
      theme: this.#theme,
    });
    await mounted;
  }

  #handle(ev) {
    if (!this.#frame || ev.source !== this.#frame.contentWindow || ev.origin !== "null") return;
    const m = ev.data;
    if (!isObject(m) || m.wb !== 1 || typeof m.t !== "string") return;
    switch (m.t) {
      case "ready": this.#readyResolve?.(); break;
      case "mounted": this.#hasUpdate = m.hasUpdate === true; this.#mounted?.resolve(); break;
      case "mount-error": this.#mounted?.reject(new Error(String(m.message ?? "mount failed").slice(0, 300))); break;
      case "done": this.#settle(m.rid, true); break;
      case "failed": this.#settle(m.rid, false, m.message); break;
      case "log": this.#log(String(m.level), String(m.message ?? "")); break;
      case "fetch": this.#serveFetch(m); break;
      case "fetch-abort": this.#fetches.get(m.rid)?.abort(); break;
      default: break;
    }
  }

  #settle(rid, ok, message) {
    const p = this.#pending.get(rid);
    if (!p) return;
    this.#pending.delete(rid);
    if (ok) p.resolve();
    else p.reject(new Error(String(message ?? "failed").slice(0, 300)));
  }

  async #serveFetch(m) {
    const rid = m.rid;
    if (!Number.isInteger(rid)) return;
    const reply = (body) => this.#post({ t: "fetch-result", rid, ...body });
    if (this.#fetches.size >= MAX_INFLIGHT) return reply({ ok: false, error: "too many requests at once" });
    let req;
    try { req = checkFrameFetch(m); } catch (err) { return reply({ ok: false, error: err.message }); }
    const ctl = new AbortController();
    this.#fetches.set(rid, ctl);
    try {
      const raw = await proxyFetch(this.id, req, { fetchFn: this.fetchFn, signal: ctl.signal });
      reply({ ok: true, raw });
    } catch (err) {
      reply({ ok: false, error: err?.message ?? "request failed", status: err?.status });
    } finally {
      this.#fetches.delete(rid);
    }
  }

  refresh() { return this.#request({ t: "refresh" }); }
  supportsUpdate() { return this.#hasUpdate; }
  update(params) { return this.#request({ t: "update", settings: coerceSettings(this.manifest, params) }); }

  resize({ cols, rows }) { this.#post({ t: "resize", size: { cols, rows } }); }
  setTheme(vars) { this.#theme = vars; this.#post({ t: "theme", theme: vars }); }

  async destroy() {
    this.#post({ t: "destroy" });
    window.removeEventListener("message", this.#onMessage);
    for (const ctl of this.#fetches.values()) ctl.abort();
    this.#fetches.clear();
    for (const p of this.#pending.values()) p.reject(new Error("widget was removed"));
    this.#pending.clear();
    this.#mounted?.reject(new Error("widget was removed"));
    this.#frame?.remove();
    this.#frame = null;
  }
}
