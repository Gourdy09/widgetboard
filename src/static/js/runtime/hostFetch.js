// ctx.http.fetch (spec section 9). Widgets never touch the network themselves: the host forwards the
// request to POST /api/widgets/<id>/fetch, which enforces the widget's permissions, expands
// {{secret:key}} on the server and limits size, time and rate. The same code serves in-page widgets and
// the bridge for framed widgets.

export class HostResponse {
  constructor(raw, url) {
    this.ok = raw.ok;
    this.status = raw.status;
    this.statusText = "";
    this.url = url;
    this.headers = { get: (name) => raw.headers?.[String(name).toLowerCase()] ?? null };
    this._body = raw.body ?? "";
  }
  async text() { return this._body; }
  async json() { return JSON.parse(this._body); }
}

// One proxied request. Returns { ok, status, headers, body }. Throws Error(message) when the host
// refuses the request (not permitted, rate limited, too large, upstream unreachable...).
export async function proxyFetch(widgetId, req, { fetchFn = (...a) => fetch(...a), signal } = {}) {
  const res = await fetchFn(`/api/widgets/${encodeURIComponent(widgetId)}/fetch`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(req),
    signal,
    cache: "no-store",
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    const err = new Error(data.error || `The host refused the request (${res.status})`);
    err.name = "HostFetchError";
    err.status = res.status;
    throw err;
  }
  return data;
}

// Checks what a widget passed to ctx.http.fetch and turns it into the proxy's request body.
export function buildRequest(url, init = {}) {
  if (typeof url !== "string" || !url) throw new TypeError("ctx.http.fetch needs a URL string");
  const method = String(init.method ?? "GET").toUpperCase();
  if (init.body !== undefined && init.body !== null && typeof init.body !== "string") {
    throw new TypeError("ctx.http.fetch only supports string bodies");
  }
  const headers = {};
  for (const [k, v] of Object.entries(init.headers ?? {})) headers[k] = String(v);
  return { url, method, headers, body: init.body ?? "" };
}

export function widgetFetch(widgetId, opts = {}) {
  return async (url, init = {}) => {
    const req = buildRequest(url, init);
    const raw = await proxyFetch(widgetId, req, { ...opts, signal: init.signal ?? opts.signal });
    return new HostResponse(raw, url);
  };
}
