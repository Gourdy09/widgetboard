// The admin page's client for the WidgetBoard API. It remembers the CSRF token that GET /api/session hands
// out and sends it with every request that changes state (the server refuses those without it).
let csrfToken = "";

export class ApiError extends Error {
  constructor(status, message, body) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.body = body;
  }
}

export const session = { authenticated: false, user: "" };

export async function loadSession() {
  const res = await fetch("/api/session", { cache: "no-store" }).catch(() => null);
  const s = res?.ok ? await res.json() : { authenticated: false };
  session.authenticated = Boolean(s.authenticated);
  session.user = s.user ?? "";
  csrfToken = s.csrfToken ?? "";
  return session;
}

export async function login(username, password) {
  const res = await fetch("/api/login", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ username, password }),
  });
  if (!res.ok) throw new ApiError(res.status, res.status === 401 ? "Incorrect username or password." : (await res.text()).trim() || "Sign in failed.");
  return loadSession();
}

export async function logout() {
  await fetch("/api/logout", { method: "POST" }).catch(() => {});
  session.authenticated = false;
  csrfToken = "";
}

export async function api(method, path, body) {
  const headers = {};
  if (body !== undefined) headers["Content-Type"] = "application/json";
  if (method !== "GET") headers["X-CSRF-Token"] = csrfToken;
  let res;
  try {
    res = await fetch(path, { method, headers, body: body === undefined ? undefined : JSON.stringify(body), cache: "no-store" });
  } catch {
    throw new ApiError(0, "Could not reach the server.");
  }
  if (res.status === 204) return null;
  const text = await res.text();
  let data = text;
  try { data = JSON.parse(text); } catch { /* plain-text error from the server */ }
  if (!res.ok) {
    const message = (data && typeof data === "object" && data.error) || String(text).trim() || res.statusText;
    if (res.status === 401) window.dispatchEvent(new Event("wb:unauthorized"));
    throw new ApiError(res.status, message, data);
  }
  return data;
}

api.get = (path) => api("GET", path);
api.post = (path, body = {}) => api("POST", path, body);
api.put = (path, body = {}) => api("PUT", path, body);
api.del = (path) => api("DELETE", path);
