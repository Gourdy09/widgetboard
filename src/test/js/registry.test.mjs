import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { WidgetRegistry } from "../../static/js/core/registry.js";
import * as engine from "../../static/js/core/layoutEngine.js";

const read = (n) => JSON.parse(readFileSync(new URL(`./fixtures/${n}.manifest.json`, import.meta.url)));
// The registry still supports built-in widgets (WidgetBoard just ships none today), so these tests model
// the former built-ins as core.* manifests; the fixtures are copies of the marketplace manifests.
const ticker = { ...read("ticker"), id: "core.ticker", aliases: ["ticker"] };
const basic = { ...read("basic"), id: "core.basic" };
const clock = { ...basic, id: "alice.clock", name: "Clock", aliases: ["clk"], size: { default: [2, 2], min: [2, 2], max: [4, 4] } };

const list = (widgets) => JSON.stringify({ host_version: "1.2.0", api_versions: [1], widgets });
const fakeFetch = (box) => async () => ({ ok: true, status: 200, text: async () => box.text });

function registryWith(widgets) {
  const box = { text: list(widgets) };
  const reg = new WidgetRegistry(fakeFetch(box));
  return { reg, box };
}

const W = [
  { id: "core.ticker", version: "1.0.0", status: "ok", builtin: true, aliases: ["ticker"], manifest: ticker },
  { id: "core.basic", version: "1.0.0", status: "ok", builtin: true, aliases: ["default"], manifest: basic },
  { id: "alice.clock", version: "2.0.0", status: "ok", manifest: clock, aliases: ["clk"] },
  { id: "bob.off", version: "1.0.0", status: "disabled", aliases: ["offalias"] },
  { id: "bob.new", version: "1.0.0", status: "incompatible", problem: "needs widget API 2" },
];

test("loads, resolves aliases, reports state", async () => {
  const { reg } = registryWith(W);
  await reg.load();
  assert.equal(reg.host.version, "1.2.0");
  assert.equal(reg.resolveId("ticker"), "core.ticker");
  assert.equal(reg.resolveId("default"), "core.basic");
  assert.equal(reg.resolveId("alice.clock"), "alice.clock");
  assert.equal(reg.resolveId("never.heard"), "never.heard");
  assert.equal(reg.state("ticker").state, "ok");
  assert.equal(reg.state("offalias").state, "disabled", "a legacy name still finds a disabled widget");
  assert.deepEqual(reg.state("bob.new"), { state: "incompatible", problem: "needs widget API 2" });
  assert.equal(reg.state("never.heard").state, "missing");
});

test("getMeta: real metadata when ok, placeholder otherwise, never throws", async () => {
  const { reg } = registryWith(W);
  await reg.load();
  assert.equal(reg.getMeta("ticker").type, "core.ticker");
  assert.equal(reg.getMeta("ticker").placeholder, undefined);
  for (const t of ["bob.off", "bob.new", "never.heard"]) assert.equal(reg.getMeta(t).placeholder, true, t);
  assert.equal(reg.getMeta("never.heard").type, "never.heard");
  assert.equal(reg.hasType("anything"), true);
});

test("available() lists runnable widgets, built-ins first", async () => {
  const { reg } = registryWith(W);
  await reg.load();
  assert.deepEqual(reg.available().map((m) => m.type), ["core.basic", "core.ticker", "alice.clock"]);
});

test("apply() reports changes and signatures change with the widget", async () => {
  const { reg, box } = registryWith(W);
  assert.equal(await reg.load(), true);
  assert.equal(await reg.load(), false, "an identical list is not a change");
  const before = reg.signature("alice.clock");
  box.text = list(W.map((w) => (w.id === "alice.clock" ? { ...w, version: "2.1.0" } : w)));
  let events = 0;
  reg.addEventListener("change", () => events++);
  assert.equal(await reg.refresh(), true);
  assert.equal(events, 1);
  assert.notEqual(reg.signature("alice.clock"), before);
  box.text = list(W.map((w) => (w.id === "alice.clock" ? { ...w, status: "disabled", manifest: undefined } : w)));
  await reg.refresh();
  assert.match(reg.signature("alice.clock"), /disabled/);
  assert.equal(reg.signature("never.heard"), "missing");
});

test("refresh() survives a failing server", async () => {
  const reg = new WidgetRegistry(async () => { throw new Error("offline"); });
  assert.equal(await reg.refresh(), false);
});

// The layout engine works from the registry exactly as it did from the old card list.
const template = { type: "default", col_span: 2, row_span: 1, params: {}, config: {} };
const ctxOf = (reg) => ({ grid: engine.normalizeGrid({ columns: 12, rows: 6 }), template, getMeta: reg.getMeta });

test("the engine keeps cards of unavailable or unknown types untouched (spec 10.3)", async () => {
  const { reg } = registryWith(W);
  await reg.load();
  const raw = [
    { id: 1, type: "ticker", col: 1, row: 1, col_span: 2, row_span: 2, params: { symbol: "TSLA" } },
    { id: 2, type: "gone.widget", col: 3, row: 1, col_span: 3, row_span: 2, params: { keep: "me" } },
    { id: 3, type: "bob.off", col: 6, row: 1, col_span: 1, row_span: 1, params: { x: 1 } },
  ];
  const { cards } = engine.resolveLayout(raw, ctxOf(reg));
  assert.deepEqual(cards.map((c) => c.type), ["ticker", "gone.widget", "bob.off"], "no type is rewritten");
  assert.deepEqual(cards[1].params, { keep: "me" });
  assert.equal(cards[1].col_span, 3);
  assert.equal(cards[1].row_span, 2);
  assert.equal(cards[0].params.symbol, "TSLA");
  assert.equal(cards[0].refreshMs, 15000, "refresh default and floor come from the manifest");
});

test("the engine enforces manifest size limits for installed widgets", async () => {
  const { reg } = registryWith(W);
  await reg.load();
  const { cards } = engine.resolveLayout([{ id: 1, type: "alice.clock", col: 1, row: 1, col_span: 9, row_span: 1 }], ctxOf(reg));
  assert.equal(cards[0].col_span, 4);
  assert.equal(cards[0].row_span, 2);
});

test("a refresh interval below the widget's floor is raised", async () => {
  const { reg } = registryWith(W);
  await reg.load();
  const { cards } = engine.resolveLayout([{ id: 1, type: "core.ticker", col: 1, row: 1, refreshMs: 1000 }], ctxOf(reg));
  assert.equal(cards[0].refreshMs, 5000);
});
