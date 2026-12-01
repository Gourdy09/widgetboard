import { h } from "./dom.js";
import { SECTIONS } from "../core/layoutEngine.js";
import { textField, numberField, selectField, fieldFromSchema } from "./fields.js";

const VISIBILITY_OPTIONS = [
  { value: "visible", label: "Visible" },
  { value: "hidden", label: "Hidden (keeps its space)" },
  { value: "collapsed", label: "Removed (others expand)" },
];

// The options panel under the grid for the selected widget.
export class Inspector {
  #root;
  #store;
  #toast;
  #id = null;
  #type = null;
  #fields = []; // { field, read(card) }

  constructor(root, store, { toast }) {
    this.#root = root;
    this.#store = store;
    this.#toast = toast;
    store.addEventListener("change", () => {
      if (this.#id === null) return;
      const card = store.card(this.#id);
      if (!card) return this.show(null);
      if (card.type !== this.#type) this.#render(card);
      else this.#sync(card);
    });
    this.show(null);
  }

  show(id) {
    this.#id = id;
    this.#render(id === null ? null : this.#store.card(id));
  }

  // Apply a change; if the engine refuses (e.g. it would overlap), say why and put the old value back.
  #set(patch) {
    const res = this.#store.update(this.#id, patch);
    if (!res.ok) {
      this.#toast(res.reason, "error");
      this.#sync(this.#store.card(this.#id), true);
    }
  }

  #sync(card, force = false) {
    for (const { field, read } of this.#fields) {
      if (!force && field.el.contains(document.activeElement)) continue;
      field.setValue(read(card));
    }
  }

  #render(card) {
    this.#fields = [];
    if (!card) {
      this.#type = null;
      this.#root.replaceChildren(
        h("div", { class: "Box-body empty" },
          h("strong", {}, "No widget selected"),
          h("p", {}, "Click a widget in the grid to edit it, or drag one from the list onto the grid."),
        ));
      return;
    }

    this.#type = card.type;
    const registry = this.#store.registry;
    const meta = registry.getMeta(card.type);
    const status = registry.state(card.type);
    const grid = this.#store.grid;
    const lim = this.#store.limitsFor(card.type);
    const reg = (field, read) => { this.#fields.push({ field, read }); return field.el; };

    const general = [
      reg(textField({ label: "ID", value: card.id, readonly: true }), (c) => c.id),
      reg(selectField({
        label: "Type", value: meta.placeholder ? card.type : (registry.available().some((t) => t.type === card.type) ? card.type : meta.type),
        options: [
          ...(meta.placeholder ? [{ value: card.type, label: `${card.type} (unavailable)` }] : []),
          ...registry.available().map((t) => ({ value: t.type, label: t.label })),
        ],
        onChange: (v) => this.#set({ type: v }),
        help: "Changing the type resets its options.",
      }), (c) => c.type),
      reg(textField({ label: "Title", value: card.title, onChange: (v) => this.#set({ title: v }) }), (c) => c.title),
      reg(textField({ label: "Subtitle", value: card.subtitle, onChange: (v) => this.#set({ subtitle: v }) }), (c) => c.subtitle),
      reg(textField({ label: "Footer", value: card.footer, onChange: (v) => this.#set({ footer: v }) }), (c) => c.footer),
    ];

    const typeFields = Object.entries(meta.params ?? {}).map(([key, schema]) =>
      reg(fieldFromSchema(schema, card.params[key], (v) => this.#set({ params: { [key]: v } })), (c) => c.params[key] ?? ""));

    const rows = meta.elements ?? SECTIONS.map((s) => ({ key: s, label: s[0].toUpperCase() + s.slice(1) }));
    const visibility = rows.map(({ key, label }) =>
      reg(selectField({
        label: `${label} visibility`, value: card.config?.[`${key}_visibility`] ?? "visible", options: VISIBILITY_OPTIONS,
        onChange: (v) => this.#set({ config: { [`${key}_visibility`]: v } }),
      }), (c) => c.config?.[`${key}_visibility`] ?? "visible"));

    const num = (label, key, min, max) =>
      reg(numberField({ label, value: card[key], min, max, onChange: (v) => this.#set({ [key]: v }) }), (c) => c[key]);
    const layout = [
      num("Column", "col", 1, grid.columns),
      num("Row", "row", 1, grid.rows),
      num("Width (columns)", "col_span", lim.min.col_span, lim.max.col_span),
      num("Height (rows)", "row_span", lim.min.row_span, lim.max.row_span),
    ];

    const advanced = meta.hasRefresh ? [
      reg(numberField({
        label: "Refresh every (ms)", value: card.refreshMs, min: meta.minRefreshMs ?? 1000, step: 1000,
        onChange: (v) => this.#set({ refreshMs: v }),
      }), (c) => c.refreshMs),
    ] : [];

    const notice = (m, st, c) => {
      if (m.placeholder) {
        const why = { missing: "is not installed", disabled: "is turned off", incompatible: "is not compatible with this WidgetBoard", broken: "is damaged" }[st.state] ?? "is not available";
        return h("div", { class: "flash flash-warn", style: { marginBottom: "16px" } },
          `\u201c${c.type}\u201d ${why}. This card keeps its position, size and settings and will work again when the widget is available.`);
      }
      if (Object.keys(m.secrets ?? {}).length) {
        return h("p", { class: "note", style: { margin: "0 0 16px" } }, "This widget uses secrets (such as an API key). They are stored on the server and shared by every card of this widget; set them under Installed.");
      }
      return null;
    };
    const section = (title, ...children) =>
      h("fieldset", { class: "fieldset" }, h("legend", {}, title), h("div", { class: "fieldset-grid" }, children.flat()));

    this.#root.replaceChildren(
      h("div", { class: "Box-header inspector-head" },
        h("div", {}, h("strong", {}, `Widget #${card.id}`), h("span", { class: "Label" }, meta.label)),
        h("div", { class: "btn-group" },
          h("button", { class: "btn btn-sm", type: "button", onclick: () => this.#duplicate() }, "Duplicate"),
          h("button", { class: "btn btn-sm btn-danger", type: "button", onclick: () => this.#store.remove(this.#id) }, "Remove"))),
      h("div", { class: "Box-body inspector-body" },
        notice(meta, status, card),
        section("General", general),
        typeFields.length ? section(`${meta.label} options`, typeFields) : null,
        section("Visibility of each element", visibility),
        section("Position & size", layout),
        advanced.length ? h("details", { class: "advanced" }, h("summary", {}, "Advanced"), h("div", { class: "fieldset-grid" }, advanced)) : null,
      ),
    );
  }

  #duplicate() {
    const { id, col, row, ...rest } = this.#store.card(this.#id);
    const res = this.#store.add(rest);
    if (!res.ok) return this.#toast(res.reason, "error");
    this.#toast(`Duplicated as #${res.card.id}`, "success");
  }
}
