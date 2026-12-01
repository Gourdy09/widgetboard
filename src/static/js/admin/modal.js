import { h } from "./dom.js";

// A small modal dialog. Resolves true when confirmed, false when cancelled (button, Escape, backdrop).
export function confirmModal({ title, body, confirmLabel = "OK", cancelLabel = "Cancel", danger = false, hideCancel = false }) {
  return new Promise((resolve) => {
    const root = document.getElementById("modal-root");
    const previous = document.activeElement;
    const done = (value) => {
      document.removeEventListener("keydown", onKey, true);
      back.remove();
      previous?.focus?.();
      resolve(value);
    };
    const confirm = h("button", { class: `btn ${danger ? "btn-danger" : "btn-primary"}`, type: "button", onclick: () => done(true) }, confirmLabel);
    const cancel = hideCancel ? null : h("button", { class: "btn", type: "button", onclick: () => done(false) }, cancelLabel);
    const dialog = h("div", { class: "modal", role: "dialog", "aria-modal": "true", "aria-label": title },
      h("div", { class: "modal-head" }, h("h3", {}, title)),
      h("div", { class: "modal-body" }, body),
      h("div", { class: "modal-foot" }, cancel, confirm));
    const back = h("div", { class: "modal-back", onmousedown: (e) => { if (e.target === back) done(false); } }, dialog);

    function onKey(e) {
      if (e.key === "Escape") { e.stopPropagation(); done(false); }
      if (e.key === "Tab") { // keep focus inside the dialog
        const items = [...dialog.querySelectorAll("button, input, select, textarea, a[href]")].filter((el) => !el.disabled);
        if (!items.length) return;
        const first = items[0], last = items.at(-1);
        if (e.shiftKey && document.activeElement === first) { e.preventDefault(); last.focus(); }
        else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first.focus(); }
      }
    }
    document.addEventListener("keydown", onKey, true);
    root.append(back);
    confirm.focus();
  });
}
