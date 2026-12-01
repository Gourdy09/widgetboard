import test from "node:test";
import assert from "node:assert/strict";
import { WidgetInstance, MAX_BACKOFF_MS } from "../../static/js/runtime/instance.js";
import { buildRequest, proxyFetch, widgetFetch, HostResponse } from "../../static/js/runtime/hostFetch.js";
import { checkFrameFetch } from "../../static/js/runtime/frame.js";
import { compareSemver } from "../../static/js/core/semver.js";

// A manual clock so lifecycle tests are instant and exact.
function fakeTimers() {
  let now = 0, seq = 0;
  const q = new Map();
  return {
    setTimeout: (fn, ms) => { const id = ++seq; q.set(id, { at: now + ms, fn }); return id; },
    clearTimeout: (id) => q.delete(id),
    get pending() { return q.size; },
    // advance time, running due timers (and the promise jobs they start) in order
    async advance(ms) {
      const end = now + ms;
      for (;;) {
        const due = [...q.entries()].filter(([, t]) => t.at <= end).sort((a, b) => a[1].at - b[1].at)[0];
        if (!due) break;
        q.delete(due[0]);
        now = due[1].at;
        due[1].fn();
        for (let i = 0; i < 10; i++) await Promise.resolve();
      }
      now = end;
    },
  };
}

const adapter = (over = {}) => {
  const calls = [];
  return Object.assign({
    calls,
    async mount() { calls.push("mount"); },
    async refresh() { calls.push("refresh"); },
    async destroy() { calls.push("destroy"); },
  }, over);
};

test("mounts, then refreshes immediately and every refreshMs", async () => {
  const t = fakeTimers(), a = adapter();
  const inst = new WidgetInstance(a, { hasRefresh: true, refreshMs: 1000, timers: t });
  await inst.start();
  assert.equal(inst.state, "running");
  await t.advance(0);
  assert.deepEqual(a.calls, ["mount", "refresh"]);
  await t.advance(3000);
  assert.equal(a.calls.filter((c) => c === "refresh").length, 4);
  await inst.destroy();
});

test("a widget without refresh is mounted once and never refreshed", async () => {
  const t = fakeTimers(), a = adapter();
  const inst = new WidgetInstance(a, { hasRefresh: false, refreshMs: 1000, timers: t });
  await inst.start();
  await t.advance(60_000);
  assert.deepEqual(a.calls, ["mount"]);
});

test("refresh never overlaps itself, however slow it is", async () => {
  const t = fakeTimers();
  let running = 0, maxRunning = 0, release;
  const a = adapter({
    async refresh() {
      running++; maxRunning = Math.max(maxRunning, running);
      await new Promise((r) => { release = r; });
      running--;
    },
  });
  const inst = new WidgetInstance(a, { hasRefresh: true, refreshMs: 1000, timers: t });
  await inst.start();
  await t.advance(10_000);
  assert.equal(maxRunning, 1);
  assert.equal(running, 1, "still waiting for the first refresh; no second one was started");
  release();
  await inst.destroy();
});

test("refresh failures back off, keep the widget running, and recover", async () => {
  const t = fakeTimers();
  let fail = true;
  const errors = [];
  const a = adapter({ async refresh() { a.calls.push("refresh"); if (fail) throw new Error("boom"); } });
  const inst = new WidgetInstance(a, { hasRefresh: true, refreshMs: 1000, timers: t, onRefreshError: (e, n) => errors.push(n) });
  await inst.start();
  await t.advance(0);                 // fail 1 -> next in 2s
  assert.equal(a.calls.filter((c) => c === "refresh").length, 1);
  await t.advance(1999);
  assert.equal(a.calls.filter((c) => c === "refresh").length, 1);
  await t.advance(1);                 // fail 2 -> next in 4s
  await t.advance(4000);              // fail 3
  assert.deepEqual(errors, [1, 2, 3]);
  assert.equal(inst.state, "running");
  fail = false;
  await t.advance(8000);              // succeeds, back to the normal interval
  assert.equal(inst.failures, 0);
  const n = a.calls.filter((c) => c === "refresh").length;
  await t.advance(1000);
  assert.equal(a.calls.filter((c) => c === "refresh").length, n + 1);
  await inst.destroy();
});

test("backoff is capped", () => {
  const inst = new WidgetInstance(adapter(), { hasRefresh: true, refreshMs: 60_000, timers: fakeTimers() });
  assert.ok(inst.nextDelay() <= MAX_BACKOFF_MS);
});

test("mount() that never finishes fails after the limit", async () => {
  const t = fakeTimers();
  const a = adapter({ mount: () => new Promise(() => {}) });
  let failure;
  const inst = new WidgetInstance(a, { hasRefresh: true, refreshMs: 1000, timers: t, mountTimeoutMs: 10_000, onFail: (e) => { failure = e; } });
  const started = inst.start();
  await t.advance(10_000);
  await started;
  assert.equal(inst.state, "failed");
  assert.match(failure.message, /10 seconds/);
  await t.advance(60_000);
  assert.ok(!a.calls.includes("refresh"), "a widget that failed to mount is never refreshed");
});

test("mount() that throws fails the card, not the host", async () => {
  const a = adapter({ async mount() { throw new Error("bad widget"); } });
  let failure;
  const inst = new WidgetInstance(a, { hasRefresh: true, refreshMs: 1000, timers: fakeTimers(), onFail: (e) => { failure = e; } });
  await inst.start();
  assert.equal(inst.state, "failed");
  assert.equal(failure.message, "bad widget");
});

test("destroy() stops the schedule, calls the adapter once, and swallows its errors", async () => {
  const t = fakeTimers();
  const a = adapter({ async destroy() { a.calls.push("destroy"); throw new Error("cleanup failed"); } });
  const inst = new WidgetInstance(a, { hasRefresh: true, refreshMs: 1000, timers: t });
  await inst.start();
  await t.advance(0);
  await inst.destroy();
  await inst.destroy();
  await t.advance(60_000);
  assert.equal(a.calls.filter((c) => c === "destroy").length, 1);
  assert.equal(a.calls.filter((c) => c === "refresh").length, 1);
  assert.equal(t.pending, 0);
});

test("destroy() during mount: nothing starts afterwards", async () => {
  const t = fakeTimers();
  let finish;
  const a = adapter({ mount: () => new Promise((r) => { finish = r; }) });
  const inst = new WidgetInstance(a, { hasRefresh: true, refreshMs: 1000, timers: t });
  const started = inst.start();
  await inst.destroy();
  finish();
  await started;
  await t.advance(10_000);
  assert.ok(!a.calls.includes("refresh"));
  assert.equal(inst.state, "destroyed");
});

test("update() is only used when the widget supports it", async () => {
  const t = fakeTimers();
  const without = new WidgetInstance(adapter(), { hasRefresh: false, timers: t });
  await without.start();
  assert.equal(await without.update({}), false, "no hook: the caller remounts");

  const seen = [];
  const withHook = new WidgetInstance(adapter({ supportsUpdate: () => true, async update(s) { seen.push(s); } }), { hasRefresh: false, timers: t });
  await withHook.start();
  assert.equal(await withHook.update({ a: 1 }), true);
  assert.deepEqual(seen, [{ a: 1 }]);
});

test("setRefreshMs changes the schedule", async () => {
  const t = fakeTimers(), a = adapter();
  const inst = new WidgetInstance(a, { hasRefresh: true, refreshMs: 10_000, timers: t });
  await inst.start();
  await t.advance(0);
  inst.setRefreshMs(1000);
  await t.advance(3000);
  assert.ok(a.calls.filter((c) => c === "refresh").length >= 3);
  await inst.destroy();
});

/* ---------- ctx.http.fetch ---------- */

test("buildRequest accepts what a widget may send and rejects the rest", () => {
  assert.deepEqual(buildRequest("https://x.test/a", { method: "post", headers: { Accept: "a", N: 1 }, body: "{}" }),
    { url: "https://x.test/a", method: "POST", headers: { Accept: "a", N: "1" }, body: "{}" });
  assert.equal(buildRequest("https://x.test/").method, "GET");
  assert.throws(() => buildRequest("", {}), TypeError);
  assert.throws(() => buildRequest(5), TypeError);
  assert.throws(() => buildRequest("https://x.test/", { body: new Uint8Array(2) }), TypeError);
  assert.throws(() => buildRequest("https://x.test/", { body: { a: 1 } }), TypeError);
});

test("proxyFetch posts to the widget's own endpoint and maps errors", async () => {
  const seen = [];
  const ok = async (url, init) => { seen.push([url, JSON.parse(init.body)]); return { ok: true, status: 200, json: async () => ({ ok: true, status: 200, headers: { "content-type": "application/json" }, body: '{"a":1}' }) }; };
  const res = await widgetFetch("alice.weather", { fetchFn: ok })("https://api.example.com/x?q=1", { headers: { Accept: "application/json" } });
  assert.equal(seen[0][0], "/api/widgets/alice.weather/fetch");
  assert.equal(seen[0][1].url, "https://api.example.com/x?q=1");
  assert.ok(res instanceof HostResponse);
  assert.equal(res.ok, true);
  assert.equal(res.headers.get("Content-Type"), "application/json");
  assert.deepEqual(await res.json(), { a: 1 });
  assert.equal(await res.text(), '{"a":1}');

  const refused = async () => ({ ok: false, status: 403, json: async () => ({ error: "host is not in this widget's permissions" }) });
  await assert.rejects(proxyFetch("a.b", { url: "https://evil.test/" }, { fetchFn: refused }), (e) => e.name === "HostFetchError" && e.status === 403 && /permissions/.test(e.message));
  const garbled = async () => ({ ok: false, status: 502, json: async () => { throw new Error("html"); } });
  await assert.rejects(proxyFetch("a.b", { url: "https://x.test/" }, { fetchFn: garbled }), /502/);
});

/* ---------- the frame bridge: what the page accepts from a frame ---------- */

test("checkFrameFetch validates everything a frame sends", () => {
  assert.deepEqual(checkFrameFetch({ url: "https://x.test/", init: { method: "GET", headers: { Accept: "a" } } }),
    { url: "https://x.test/", method: "GET", headers: { Accept: "a" }, body: "" });
  const bad = [
    { url: 5 }, { url: "x".repeat(2049) }, { url: "https://x.test/", init: "str" }, { url: "https://x.test/", init: { method: 1 } },
    { url: "https://x.test/", init: { body: 5 } }, { url: "https://x.test/", init: { body: "x".repeat(70_000) } },
    { url: "https://x.test/", init: { headers: ["a"] } }, { url: "https://x.test/", init: { headers: { a: 1 } } },
    { url: "https://x.test/", init: { headers: Object.fromEntries(Array.from({ length: 11 }, (_, i) => [`h${i}`, "v"])) } },
  ];
  for (const m of bad) assert.throws(() => checkFrameFetch(m), TypeError, JSON.stringify(m).slice(0, 60));
});

test("compareSemver", () => {
  assert.equal(compareSemver("1.2.3", "1.2.3"), 0);
  assert.equal(compareSemver("1.10.0", "1.9.9"), 1);
  assert.equal(compareSemver("0.9.0", "1.0.0"), -1);
  assert.equal(compareSemver("2.0.0", "10.0.0"), -1);
});
