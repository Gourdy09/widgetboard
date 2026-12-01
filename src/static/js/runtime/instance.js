// The lifecycle of one widget on the dashboard, the same for built-in and framed widgets (spec 6.2).
// The host owns the schedule: mount once (10 s limit), then refresh() every refreshMs, never overlapping,
// backing off after failures; update() when settings change; destroy() always cleans up.
// An adapter does the actual work:  { mount(), refresh(), update(settings) -> bool, destroy() }.

export const MOUNT_TIMEOUT_MS = 10_000;
export const MAX_BACKOFF_MS = 5 * 60_000;

export class WidgetInstance {
  #adapter;
  #refreshMs;
  #hasRefresh;
  #timers;
  #timer = null;
  #failures = 0;
  #destroyed = false;
  state = "idle"; // idle | mounting | running | failed | destroyed

  constructor(adapter, { hasRefresh, refreshMs, onFail, onRefreshError, mountTimeoutMs = MOUNT_TIMEOUT_MS, timers = globalThis } = {}) {
    this.#adapter = adapter;
    this.#hasRefresh = Boolean(hasRefresh);
    this.#refreshMs = refreshMs;
    this.onFail = onFail ?? (() => {});
    this.onRefreshError = onRefreshError ?? (() => {});
    this.mountTimeoutMs = mountTimeoutMs;
    this.#timers = timers;
  }

  get failures() { return this.#failures; }

  async start() {
    this.state = "mounting";
    let timeout;
    try {
      await Promise.race([
        Promise.resolve().then(() => this.#adapter.mount()),
        new Promise((_, reject) => {
          timeout = this.#timers.setTimeout(() => reject(new Error(`mount() did not finish within ${this.mountTimeoutMs / 1000} seconds`)), this.mountTimeoutMs);
        }),
      ]);
    } catch (err) {
      this.#timers.clearTimeout(timeout);
      if (this.#destroyed) return;
      this.state = "failed";
      this.onFail(err);
      return;
    }
    this.#timers.clearTimeout(timeout);
    if (this.#destroyed) return;
    this.state = "running";
    if (this.#hasRefresh) this.#schedule(0);
  }

  #schedule(delay) {
    if (this.#destroyed) return;
    this.#timers.clearTimeout(this.#timer);
    this.#timer = this.#timers.setTimeout(() => this.#tick(), delay);
  }

  // Ticks are sequential (the next one is scheduled only after this one finished), so refresh() never
  // runs concurrently with itself.
  async #tick() {
    if (this.#destroyed) return;
    try {
      await this.#adapter.refresh();
      this.#failures = 0;
      this.#schedule(this.#refreshMs);
    } catch (err) {
      if (this.#destroyed) return;
      this.#failures++;
      this.onRefreshError(err, this.#failures); // the last content stays on screen
      this.#schedule(this.nextDelay());
    }
  }

  nextDelay() {
    return Math.min(this.#refreshMs * 2 ** this.#failures, MAX_BACKOFF_MS);
  }

  setRefreshMs(ms) {
    this.#refreshMs = ms;
    if (this.state === "running" && this.#hasRefresh && this.#failures === 0) this.#schedule(ms);
  }

  supportsUpdate() { return this.state === "running" && Boolean(this.#adapter.supportsUpdate?.()); }

  // Settings changed. Returns false when the widget has no update() hook: the caller remounts it.
  async update(settings) {
    if (!this.supportsUpdate()) return false;
    try {
      await this.#adapter.update(settings);
    } catch (err) {
      this.onRefreshError(err, ++this.#failures);
    }
    return true;
  }

  resize(size) { this.#adapter.resize?.(size); }
  setTheme(vars) { this.#adapter.setTheme?.(vars); }

  async destroy() {
    if (this.#destroyed) return;
    this.#destroyed = true;
    this.state = "destroyed";
    this.#timers.clearTimeout(this.#timer);
    try { await this.#adapter.destroy(); } catch { /* teardown must never throw */ }
  }
}
