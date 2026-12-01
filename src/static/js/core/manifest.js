// Everything the host derives from a widget manifest, in one place (docs/WIDGET_SPEC.md sections 2 and 7).
// Pure functions: no DOM, no fetch. Unit-tested in Node (test/manifest.test.mjs).

const toSpan = ([col_span, row_span]) => ({ col_span, row_span });

const isObject = (v) => v !== null && typeof v === "object" && !Array.isArray(v);
const optionValues = (opts = []) => opts.map((o) => (typeof o === "string" ? o : o.value));

// The value a setting has when the card does not specify one (or specifies an invalid one).
export function settingDefault(def) {
  if (def.default !== undefined) return def.default;
  switch (def.type) {
    case "number": return def.min ?? 0;
    case "boolean": return false;
    case "select":
    case "combobox": return optionValues(def.options)[0] ?? "";
    default: return "";
  }
}

// The non-secret settings of a manifest.
export function plainSettings(manifest) {
  return Object.entries(manifest.settings ?? {}).filter(([, def]) => def.type !== "secret");
}

export function secretSettings(manifest) {
  return Object.entries(manifest.settings ?? {}).filter(([, def]) => def.type === "secret");
}

function validValue(def, v) {
  switch (def.type) {
    case "string": return typeof v === "string" && v.length <= (def.maxLength ?? 200);
    case "text": return typeof v === "string" && v.length <= (def.maxLength ?? 2000);
    case "number":
      return typeof v === "number" && Number.isFinite(v) && (def.min === undefined || v >= def.min) && (def.max === undefined || v <= def.max);
    case "boolean": return typeof v === "boolean";
    case "select": return typeof v === "string" && optionValues(def.options).includes(v);
    case "combobox":
      return typeof v === "string" && v.length > 0 && v.length <= 200 && (def.allowCustom !== false || optionValues(def.options).includes(v));
    default: return false;
  }
}

// ctx.settings: only the declared non-secret settings, with defaults filled in. A stored value that no
// longer fits its declared type is replaced by the default; undeclared keys are not passed on.
export function coerceSettings(manifest, params) {
  const src = isObject(params) ? params : {};
  const out = {};
  for (const [key, def] of plainSettings(manifest)) {
    out[key] = validValue(def, src[key]) ? src[key] : settingDefault(def);
  }
  return Object.freeze(out);
}

// The card-type description the layout engine and the admin editor already work from.
export function manifestToMeta(manifest, { builtin = false } = {}) {
  const params = {};
  const defaults = {};
  for (const [key, def] of plainSettings(manifest)) {
    params[key] = def;
    defaults[key] = settingDefault(def);
  }
  const size = { default: toSpan(manifest.size.default) };
  if (manifest.size.min) size.min = toSpan(manifest.size.min);
  if (manifest.size.max) size.max = toSpan(manifest.size.max);

  const hasRefresh = Boolean(manifest.refresh);
  const meta = {
    type: manifest.id,
    label: manifest.name,
    description: manifest.description,
    version: manifest.version,
    author: manifest.author,
    category: manifest.category,
    builtin,
    aliases: manifest.aliases ?? [],
    size,
    hasRefresh,
    minRefreshMs: hasRefresh ? manifest.refresh.min ?? 1000 : 1000,
    defaults: { params: defaults },
    params,
    secrets: Object.fromEntries(secretSettings(manifest)),
    elements: manifest.elements ?? null,
    network: manifest.permissions?.network ?? [],
    summary(card) {
      for (const key of Object.keys(params)) {
        const v = card.params?.[key];
        if (typeof v === "string" && v) return v.slice(0, 40);
      }
      return "";
    },
  };
  if (hasRefresh) meta.defaults.refreshMs = manifest.refresh.default;
  return meta;
}

// What the editor and the layout engine see for a card whose widget is not available (not installed,
// disabled, incompatible or broken). The card keeps its type, size and settings so nothing is lost
// when the widget comes back; the layout is never rewritten (spec section 10.3).
export function placeholderMeta(type, label = type) {
  return {
    type,
    label,
    description: "",
    placeholder: true,
    size: { default: { col_span: 2, row_span: 1 }, min: { col_span: 1, row_span: 1 } },
    hasRefresh: false,
    minRefreshMs: 1000,
    defaults: {},
    params: {},
    secrets: {},
    elements: null,
    network: [],
    aliases: [],
    summary: () => "",
  };
}

// Visibility keys a card offers in the editor: the four standard slots, or the widget's own elements.
export function visibilityKeys(meta) {
  return meta.elements ? meta.elements.map((e) => ({ key: e.key, label: e.label })) : null;
}
