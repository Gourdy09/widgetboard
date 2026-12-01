import { manifestToMeta, placeholderMeta } from "./manifest.js";

// What the host knows about widget types: built-in and installed, from GET /api/widgets.
// The layout stores a card's `type` as written (an id like "alice.weather" or a legacy alias like "ticker");
// the registry resolves it to a widget, or says why it cannot run. The layout is never rewritten.
export class WidgetRegistry extends EventTarget {
  #entries = new Map(); // id -> { id, version, status, problem, builtin, manifest, meta }
  #aliases = new Map(); // alias -> id
  #text = null;
  host = { version: "", apiVersions: [] };

  constructor(fetchFn = (...a) => fetch(...a)) {
    super();
    this.fetch = fetchFn;
  }

  async #read() {
    const res = await this.fetch("/api/widgets", { cache: "no-store" });
    if (!res.ok) throw new Error(`Could not load the widget list (${res.status})`);
    return res.text();
  }

  // Loads the list; returns true when it differs from what was loaded before.
  async load() {
    return this.apply(await this.#read());
  }

  apply(text) {
    if (text === this.#text) return false;
    const doc = JSON.parse(text);
    this.#text = text;
    this.host = { version: doc.host_version ?? "", apiVersions: doc.api_versions ?? [] };
    this.#entries.clear();
    this.#aliases.clear();
    for (const w of doc.widgets ?? []) {
      const entry = { id: w.id, version: w.version, status: w.status, problem: w.problem ?? "", builtin: Boolean(w.builtin), manifest: w.manifest ?? null, aliases: w.aliases ?? [] };
      entry.meta = entry.manifest ? manifestToMeta(entry.manifest, { builtin: entry.builtin }) : null;
      this.#entries.set(w.id, entry);
      for (const a of entry.aliases) this.#aliases.set(a, w.id);
    }
    this.dispatchEvent(new CustomEvent("change"));
    return true;
  }

  // Poll helper: reload and tell listeners only if something changed.
  async refresh() {
    try { return await this.load(); } catch { return false; }
  }

  resolveId(type) {
    return this.#entries.has(type) ? type : this.#aliases.get(type) ?? type;
  }

  entry(type) {
    return this.#entries.get(this.resolveId(type)) ?? null;
  }

  // "ok", or why not: "disabled", "incompatible", "broken", "missing".
  state(type) {
    const e = this.entry(type);
    return e ? { state: e.status, problem: e.problem } : { state: "missing", problem: "" };
  }

  // Used by the layout engine and the editor. Never throws: an unavailable type gets placeholder metadata.
  getMeta = (type) => {
    const e = this.entry(type);
    return e?.status === "ok" && e.meta ? e.meta : placeholderMeta(type, e?.manifest?.name ?? type);
  };

  // The engine keeps every type; availability is the registry's business, not the layout's.
  hasType = () => true;

  // Widgets that can be added to the dashboard now.
  available() {
    return [...this.#entries.values()].filter((e) => e.status === "ok" && e.meta).map((e) => e.meta)
      .sort((a, b) => Number(b.builtin) - Number(a.builtin) || a.label.localeCompare(b.label));
  }

  // Changes whenever a card must be rebuilt because of the widget behind it.
  signature(type) {
    const e = this.entry(type);
    return e ? `${e.id}@${e.version}:${e.status}` : "missing";
  }
}
