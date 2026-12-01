import { InPageAdapter, ensureStyles, packageUrl } from "../runtime/inpage.js";
import { FrameAdapter } from "../runtime/frame.js";
import { WidgetInstance } from "../runtime/instance.js";
import { themeToCssVars } from "./theme.js";

// Position and size are CSS variables so the stylesheet decides how to use them.
export function applyPlacement(el, card) {
  el.style.setProperty("--col", card.col);
  el.style.setProperty("--row", card.row);
  el.style.setProperty("--col-span", card.col_span);
  el.style.setProperty("--row-span", card.row_span);
}

// What decides whether a card must be rebuilt. Position and size never do, and a change to the widget's
// settings or refresh interval only calls update() when the widget supports it.
export function structuralKey(card) {
  const { col, row, col_span, row_span, params, refreshMs, ...rest } = card;
  return JSON.stringify(rest);
}
export const settingsKey = (card) => JSON.stringify(card.params ?? {});

function message(title, text) {
  const box = document.createElement("div");
  box.className = "widget-message";
  const h = document.createElement("strong");
  h.textContent = title;
  const p = document.createElement("span");
  p.textContent = text;
  box.append(h, p);
  return box;
}

const UNAVAILABLE = {
  missing: (type) => ["Widget not installed", `\u201c${type}\u201d is not installed. Install it from Admin \u203a Marketplace.`],
  disabled: (type, e) => ["Widget turned off", `${e?.manifest?.name ?? type} is disabled. Turn it on in Admin \u203a Installed.`],
  incompatible: (type, e) => ["Widget not compatible", e?.problem || "This widget needs a different WidgetBoard version."],
  broken: (type, e) => ["Widget damaged", e?.problem || "Its files could not be loaded. Reinstall it from Admin \u203a Installed."],
};

// Builds one card. Built-in (core.*) widgets run in the page; installed widgets run in a sandboxed frame.
// A widget that is not available (or throws) becomes a message on its card; it never affects other cards.
export function createCard(card, { registry, theme, fetchFn }) {
  const el = document.createElement("div");
  el.id = `card-${card.id}`;
  el.dataset.cardId = card.id;
  el.dataset.cardType = card.type;
  el.classList.add("grid-item");
  applyPlacement(el, card);

  const entry = registry.entry(card.type);
  const { state } = registry.state(card.type);
  if (state !== "ok") {
    el.classList.add("is-unavailable");
    const [title, text] = UNAVAILABLE[state](card.type, entry);
    el.append(message(title, text));
    return { el, place: (c) => applyPlacement(el, c), update: () => false, setRefresh() {}, setTheme() {}, destroy: () => el.remove() };
  }

  const manifest = entry.manifest;
  const meta = registry.getMeta(card.type);
  const adapter = entry.builtin
    ? new InPageAdapter({ id: entry.id, version: entry.version, manifest, card, el, fetchFn })
    : new FrameAdapter({ id: entry.id, version: entry.version, manifest, card, el, fetchFn, theme: themeToCssVars(theme) });
  if (entry.builtin && manifest.styles) ensureStyles(packageUrl(entry.id, entry.version, manifest.styles));

  const instance = new WidgetInstance(adapter, {
    hasRefresh: meta.hasRefresh,
    refreshMs: card.refreshMs,
    onFail(err) {
      console.error(`Widget ${entry.id} (card ${card.id}) failed`, err);
      adapter.destroy();
      el.replaceChildren(message("This widget failed", `${manifest.name} could not start. ${String(err?.message ?? err).slice(0, 160)}`));
      el.classList.add("is-unavailable");
    },
    onRefreshError(err, n) {
      console.warn(`Widget ${entry.id} (card ${card.id}) refresh failed (${n} in a row)`, err);
    },
  });
  instance.start();

  return {
    el,
    place(next) {
      applyPlacement(el, next);
      instance.resize({ cols: next.col_span, rows: next.row_span });
    },
    update(next) {
      if (!instance.supportsUpdate()) return false;
      instance.update(next.params);
      return true;
    },
    setRefresh: (ms) => instance.setRefreshMs(ms),
    setTheme: (vars) => instance.setTheme(vars),
    destroy() {
      instance.destroy();
      el.remove();
    },
  };
}
