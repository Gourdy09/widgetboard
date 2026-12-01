import { SECTIONS, VISIBILITY } from "../core/layoutEngine.js";

const TAGS = { title: "h2", subtitle: "h3", main: "div", footer: "p" };
const TEXT = ["title", "subtitle", "footer"];

// The elements a widget renders into (spec 6.3, "Element visibility"). Each element is visible, hidden
// (invisible but keeps its space) or collapsed (not created); the card stores that as
// config.<key>_visibility.
//  - standard widgets get ctx.slots = { title, subtitle, main, footer } (collapsed ones are missing)
//  - widgets that declare `elements` build their own parts with ctx.part(key, tag, className)
// The text the user typed for title, subtitle and footer is already in the slots when mount() runs.
export function buildShell(doc, card, elements) {
  const visibility = (key) => {
    const v = card.config?.[`${key}_visibility`];
    return VISIBILITY.includes(v) ? v : "visible";
  };
  const make = (key, tag, className) => {
    const v = visibility(key);
    if (v === "collapsed") return null;
    const el = doc.createElement(tag);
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
      if (TEXT.includes(key) && typeof card[key] === "string") el.textContent = card[key];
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
