const PROPS = new Set(["value", "checked", "disabled", "readOnly", "hidden", "selected"]);

// Tiny hyperscript helper: h("div", { class: "x", onclick: fn }, child, "text", ...)
export function h(tag, attrs, ...children) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs ?? {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k === "class") el.className = v;
    else if (k === "style" && typeof v === "object") {
      for (const [sk, sv] of Object.entries(v)) sk.startsWith("--") ? el.style.setProperty(sk, sv) : (el.style[sk] = sv);
    } else if (k.startsWith("on") && typeof v === "function") el.addEventListener(k.slice(2), v);
    else if (PROPS.has(k)) el[k] = v;
    else el.setAttribute(k, v === true ? "" : v);
  }
  for (const c of children.flat(Infinity)) {
    if (c === null || c === undefined || c === false) continue;
    el.append(c instanceof Node ? c : document.createTextNode(String(c)));
  }
  return el;
}

export const clamp = (n, lo, hi) => Math.min(Math.max(n, lo), hi);

// Stable colour per card type so blocks of the same type look alike in the editor.
export function hueFor(type) {
  let hash = 0;
  for (const ch of type) hash = (hash * 31 + ch.charCodeAt(0)) % 360;
  return hash;
}

export function toast(message, kind = "info", ms = 4000) {
  const host = document.getElementById("toasts");
  if (!host) return;
  const el = h("div", { class: `toast toast-${kind}`, role: "status" }, message);
  host.append(el);
  setTimeout(() => el.remove(), ms);
}

export const store = {
  get(key) {
    try { return localStorage.getItem(key); } catch { return null; }
  },
  set(key, value) {
    try { localStorage.setItem(key, value); } catch { /* storage unavailable */ }
  },
  remove(key) {
    try { localStorage.removeItem(key); } catch { /* storage unavailable */ }
  },
};

/* ---------- icons ---------- */
// Static markup only (never user input), so setting innerHTML is safe here.
const ICONS = {
  logo: '<path fill="currentColor" d="M1.75 1h5.5c.966 0 1.75.784 1.75 1.75v3.5A1.75 1.75 0 0 1 7.25 8h-5.5A1.75 1.75 0 0 1 0 6.25v-3.5C0 1.784.784 1 1.75 1ZM9.75 9h4.5c.966 0 1.75.784 1.75 1.75v2.5A1.75 1.75 0 0 1 14.25 15h-4.5A1.75 1.75 0 0 1 8 13.25v-2.5C8 9.784 8.784 9 9.75 9ZM9 1.75C9 .784 9.784 0 10.75 0h3.5C15.216 0 16 .784 16 1.75v3.5A1.75 1.75 0 0 1 14.25 7h-3.5A1.75 1.75 0 0 1 9 5.25Z"/>',
  overview: '<rect x="2" y="2" width="5" height="5" rx="1.2"/><rect x="9" y="2" width="5" height="5" rx="1.2"/><rect x="2" y="9" width="5" height="5" rx="1.2"/><rect x="9" y="9" width="5" height="5" rx="1.2"/>',
  dashboard: '<rect x="2" y="2.5" width="12" height="11" rx="1.6"/><path d="M6.5 2.5v11M6.5 8H14"/>',
  marketplace: '<path d="M2.5 5.5h11l-.8 7.2a1 1 0 0 1-1 .8H4.3a1 1 0 0 1-1-.8L2.5 5.5Z"/><path d="M5.5 5.5V4.2a2.5 2.5 0 0 1 5 0v1.3"/>',
  installed: '<path d="M8 1.8 13.8 4.6v6.8L8 14.2 2.2 11.4V4.6L8 1.8Z"/><path d="M2.4 4.7 8 7.5l5.6-2.8M8 7.5v6.6"/>',
  settings: '<path d="M2.5 4.5h6M11.5 4.5h2M2.5 11.5h2M7.5 11.5h6"/><circle cx="10" cy="4.5" r="1.6"/><circle cx="6" cy="11.5" r="1.6"/>',
  widget: '<rect x="2" y="2" width="12" height="12" rx="2.2"/><path d="M2 6h12"/>',
};

export function icon(name, size = 16) {
  const span = document.createElement("span");
  span.style.display = "inline-flex";
  const stroke = name === "logo" ? "" : ' fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round"';
  span.innerHTML = `<svg viewBox="0 0 16 16" width="${size}" height="${size}" aria-hidden="true"${stroke}>${ICONS[name] ?? ""}</svg>`;
  return span;
}

export function hydrateIcons(root = document) {
  for (const el of root.querySelectorAll("[data-icon]")) {
    el.replaceChildren(icon(el.dataset.icon, el.classList.contains("logo-mark") ? 22 : 16));
    el.removeAttribute("data-icon");
  }
}
