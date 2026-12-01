import { createCard, applyPlacement, structuralKey, settingsKey } from "../core/widgetFactory.js";
import { applyTheme, themeToCssVars } from "../core/theme.js";

// Renders a LayoutStore into the page. Untouched cards keep their DOM and timers; moved or resized cards
// only get new CSS variables (and a resize notice); a changed setting calls the widget's update() when it
// has one and otherwise remounts it; cards whose widget was installed, updated, disabled or removed are
// rebuilt; removed cards are destroyed.
export class Dashboard {
  #container;
  #store;
  #registry;
  #mounted = new Map(); // id -> { ...createCard(), card, key, sig }
  #themeKey = "";

  constructor(container, store, registry) {
    this.#container = container;
    this.#store = store;
    this.#registry = registry;
    store.addEventListener("change", () => this.render());
    registry.addEventListener("change", () => this.render());
    this.render();
  }

  render() {
    const { grid, theme, cards } = this.#store.toJSON();
    const c = this.#container;
    c.style.setProperty("--grid-columns", grid.columns);
    c.style.setProperty("--grid-rows", grid.rows);
    applyTheme(theme);
    const themeKey = JSON.stringify(theme);
    const themeChanged = themeKey !== this.#themeKey;
    this.#themeKey = themeKey;

    const liveIds = new Set(cards.map((card) => card.id));
    for (const [id, m] of this.#mounted) {
      if (!liveIds.has(id)) {
        m.destroy();
        this.#mounted.delete(id);
      }
    }

    for (const card of cards) {
      const key = structuralKey(card);
      const sig = this.#registry.signature(card.type);
      let m = this.#mounted.get(card.id);

      if (m && (m.key !== key || m.sig !== sig)) {
        m.destroy();
        this.#mounted.delete(card.id);
        m = undefined;
      }
      if (m) {
        const settingsChanged = settingsKey(m.card) !== settingsKey(card);
        if (settingsChanged && !m.update(card)) {
          m.destroy();
          this.#mounted.delete(card.id);
          m = undefined;
        } else {
          if (m.card.refreshMs !== card.refreshMs) m.setRefresh(card.refreshMs);
          m.place(card);
          m.card = card;
          if (themeChanged) m.setTheme(themeToCssVars(theme));
        }
      }
      if (!m) {
        m = { ...createCard(card, { registry: this.#registry, theme }), card, key, sig };
        this.#mounted.set(card.id, m);
        c.append(m.el);
      }
    }
  }
}
