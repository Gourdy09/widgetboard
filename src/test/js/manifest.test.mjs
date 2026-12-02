import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { coerceSettings, manifestToMeta, placeholderMeta, settingDefault, secretSettings } from "../../static/js/core/manifest.js";

const fixture = (n) => JSON.parse(readFileSync(new URL(`./fixtures/${n}.manifest.json`, import.meta.url)));
// Copies of the marketplace manifests (gourdy09.ticker, gourdy09.basic): the widgets that used to be built in.
const ticker = fixture("ticker");
const basic = fixture("basic");
const weather = {
  id: "alice.weather", name: "Weather", version: "1.0.0", description: "d", author: "alice", category: "weather",
  size: { default: [3, 2], min: [2, 1], max: [6, 4] },
  refresh: { default: 60000 },
  settings: {
    city: { type: "string", label: "City", default: "Pittsburgh", maxLength: 10 },
    units: { type: "select", label: "Units", options: ["metric", { value: "imperial", label: "Imperial" }], default: "imperial" },
    days: { type: "number", label: "Days", min: 1, max: 5, default: 3 },
    compact: { type: "boolean", label: "Compact" },
    notes: { type: "text", label: "Notes" },
    apiKey: { type: "secret", label: "API key" },
  },
  elements: [{ key: "temp", label: "Temperature" }],
  permissions: { network: ["api.example.com"] },
};

test("manifestToMeta maps size, refresh, settings and secrets", () => {
  const m = manifestToMeta(weather);
  assert.deepEqual(m.size.default, { col_span: 3, row_span: 2 });
  assert.deepEqual(m.size.min, { col_span: 2, row_span: 1 });
  assert.deepEqual(m.size.max, { col_span: 6, row_span: 4 });
  assert.equal(m.hasRefresh, true);
  assert.equal(m.defaults.refreshMs, 60000);
  assert.equal(m.minRefreshMs, 1000);
  assert.deepEqual(Object.keys(m.params), ["city", "units", "days", "compact", "notes"]);
  assert.deepEqual(Object.keys(m.secrets), ["apiKey"]);
  assert.equal(m.defaults.params.apiKey, undefined, "a secret never has a stored default");
  assert.deepEqual(m.network, ["api.example.com"]);
  assert.equal(m.summary({ params: { city: "Paris" } }), "Paris");
});

test("a widget without refresh has none", () => {
  const m = manifestToMeta({ ...weather, refresh: undefined });
  assert.equal(m.hasRefresh, false);
  assert.equal(m.defaults.refreshMs, undefined);
});

test("settingDefault for each type", () => {
  assert.equal(settingDefault({ type: "string" }), "");
  assert.equal(settingDefault({ type: "number", min: 4 }), 4);
  assert.equal(settingDefault({ type: "number" }), 0);
  assert.equal(settingDefault({ type: "boolean" }), false);
  assert.equal(settingDefault({ type: "select", options: [{ value: "a", label: "A" }, "b"] }), "a");
  assert.equal(settingDefault({ type: "string", default: "x" }), "x");
});

test("coerceSettings fills defaults and replaces invalid values", () => {
  const s = coerceSettings(weather, { city: "Pittsburgh, PA!!", units: "kelvin", days: 99, compact: "yes", notes: 5, apiKey: "leak", extra: 1 });
  assert.deepEqual({ ...s }, { city: "Pittsburgh", units: "imperial", days: 3, compact: false, notes: "" });
  assert.ok(!("apiKey" in s) && !("extra" in s), "secrets and undeclared keys are never passed on");
  assert.ok(Object.isFrozen(s));
  assert.deepEqual({ ...coerceSettings(weather, { city: "Rome", units: "metric", days: 5, compact: true, notes: "hi" }) },
    { city: "Rome", units: "metric", days: 5, compact: true, notes: "hi" });
  assert.deepEqual({ ...coerceSettings(weather, null) }, { city: "Pittsburgh", units: "imperial", days: 3, compact: false, notes: "" });
  assert.equal(coerceSettings(weather, { days: NaN }).days, 3);
  assert.equal(coerceSettings(weather, { days: Infinity }).days, 3);
});

test("combobox accepts custom values unless allowCustom is false", () => {
  const open = { settings: { s: { type: "combobox", label: "S", options: ["A", "B"], default: "A" } } };
  assert.equal(coerceSettings(open, { s: "Z" }).s, "Z");
  assert.equal(coerceSettings(open, { s: "" }).s, "A");
  const closed = { settings: { s: { type: "combobox", label: "S", options: ["A", "B"], default: "A", allowCustom: false } } };
  assert.equal(coerceSettings(closed, { s: "Z" }).s, "A");
  assert.equal(coerceSettings(closed, { s: "B" }).s, "B");
});

test("the marketplace ticker's manifest produces a working card type", () => {
  const m = manifestToMeta(ticker);
  assert.equal(m.type, "gourdy09.ticker");
  assert.deepEqual(m.aliases, []);
  assert.equal(m.builtin, false);
  assert.equal(m.defaults.refreshMs, 15000);
  assert.equal(m.minRefreshMs, 5000);
  assert.equal(m.defaults.params.symbol, "AAPL");
  assert.deepEqual(m.network, ["query1.finance.yahoo.com"]);
  // layouts written before the ticker moved out of core stored these as params of a card
  const s = coerceSettings(ticker, { symbol: "BTC-USD", range: "7d", interval: "1h", chartType: "candlestick", apiUrl: "/api/stock" });
  assert.equal(s.symbol, "BTC-USD");
  assert.equal(s.chartType, "candlestick");
  assert.ok(!("apiUrl" in s));
});

test("the marketplace basic card keeps the legacy \"default\" type as an alias", () => {
  const m = manifestToMeta(basic);
  assert.equal(m.type, "gourdy09.basic");
  assert.deepEqual(m.aliases, ["default"]);
  assert.equal(coerceSettings(basic, {}).text, "Edit this text in the admin panel.");
});

test("placeholderMeta keeps a card usable", () => {
  const p = placeholderMeta("gone.widget");
  assert.equal(p.placeholder, true);
  assert.deepEqual(p.size.default, { col_span: 2, row_span: 1 });
  assert.equal(p.summary({}), "");
  assert.deepEqual(secretSettings({}), []);
});
