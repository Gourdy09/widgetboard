import { h, icon } from "./dom.js";

// The list of widget types. Drag one onto the grid, or click it to drop it in the first free spot.
export function buildPalette(root, store, editor, { toast }) {
  const registry = store.registry;
  const addAt = (type, spot) => {
    const res = store.add({ type, ...spot });
    if (!res.ok) return toast(res.reason, "error");
    editor.select(res.card.id);
  };

  const render = () => {
  root.replaceChildren();
  const types = registry.available();
  if (!types.length) {
    root.append(h("div", { class: "note" }, "No widgets are available. Install some from the Marketplace."));
    return;
  }
  for (const t of types) {
    const def = t.size?.default ?? { col_span: 1, row_span: 1 };
    const item = h("div", { class: "palette-item", role: "button", tabindex: "0", title: `Drag onto the grid, or click to add. ${t.description ?? ""}` },
      h("span", { class: "palette-icon" }, icon("widget")),
      h("div", { class: "palette-text" },
        h("div", { class: "palette-label" }, t.label, t.builtin ? h("span", { class: "Label" }, "built-in") : null),
        h("div", { class: "palette-hint" }, `${def.col_span}\u00d7${def.row_span} by default`)),
    );

    item.addEventListener("keydown", (e) => {
      if (e.key === "Enter" || e.key === " ") { e.preventDefault(); addAt(t.type); }
    });

    item.addEventListener("pointerdown", (e) => {
      if (e.button !== 0) return;
      e.preventDefault();
      const start = { x: e.clientX, y: e.clientY };
      let ghost = null;
      let dragging = false;

      const move = (ev) => {
        if (!dragging && Math.hypot(ev.clientX - start.x, ev.clientY - start.y) > 4) {
          dragging = true;
          ghost = h("div", { class: "drag-ghost" }, t.label);
          document.body.append(ghost);
          document.body.classList.add("is-dragging");
        }
        if (!dragging) return;
        ghost.style.transform = `translate(${ev.clientX + 12}px, ${ev.clientY + 12}px)`;
        editor.hover(ev.clientX, ev.clientY, t.type);
      };

      const up = (ev) => {
        window.removeEventListener("pointermove", move);
        window.removeEventListener("pointerup", up);
        window.removeEventListener("pointercancel", cancel);
        if (!dragging) return addAt(t.type); // plain click
        const { inside, target } = editor.hover(ev.clientX, ev.clientY, t.type);
        end();
        if (!inside) return;
        if (target) addAt(t.type, target);
        else toast("No room there. Remove a widget or make the grid bigger.", "error");
      };
      const cancel = () => { window.removeEventListener("pointermove", move); window.removeEventListener("pointerup", up); window.removeEventListener("pointercancel", cancel); end(); };
      const end = () => { ghost?.remove(); document.body.classList.remove("is-dragging"); editor.endHover(); };

      window.addEventListener("pointermove", move);
      window.addEventListener("pointerup", up);
      window.addEventListener("pointercancel", cancel);
    });

    root.append(item);
  }
  };
  registry.addEventListener("change", render);
  render();
  return { render };
}
