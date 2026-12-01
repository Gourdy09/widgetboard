import { WidgetRegistry } from "../core/registry.js";
import { LayoutStore } from "../core/layoutStore.js";
import { api, loadSession, login, logout, session } from "../core/api.js";
import { toast, hydrateIcons } from "./dom.js";
import { DashboardView } from "./views/dashboard.js";
import { OverviewView } from "./views/overview.js";
import { MarketplaceView } from "./views/marketplace.js";
import { InstalledView } from "./views/installed.js";
import { SettingsView } from "./views/settings.js";

const $ = (sel) => document.querySelector(sel);
const VIEWS = ["overview", "dashboard", "marketplace", "installed", "settings"];

let started = false;
let app = null;

/* ---------- sign in ---------- */

function showLogin(message) {
  $("#app").hidden = true;
  $("#login").hidden = false;
  const err = $("#login-error");
  err.hidden = !message;
  err.textContent = message ?? "";
  $("#username").focus();
}

$("#login-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  try {
    await login($("#username").value, $("#password").value);
    $("#password").value = "";
    await start();
  } catch (err) {
    showLogin(err.message);
  }
});

async function signOut(message) {
  await logout();
  showLogin(message);
}
$("#logout").addEventListener("click", () => signOut());
window.addEventListener("wb:signed-out", () => signOut("Sign in with your new password."));
window.addEventListener("wb:unauthorized", () => { if (session.authenticated) { session.authenticated = false; showLogin("Your session expired. Sign in again; your edits are kept."); } });

/* ---------- the app ---------- */

async function start() {
  $("#login").hidden = true;
  $("#app").hidden = false;
  $("#user").textContent = session.user;
  if (started) return; // signing in again after a timeout keeps the views and any unsaved edits
  started = true;
  hydrateIcons();

  const registry = new WidgetRegistry();
  await registry.load().catch((err) => toast(err.message, "error"));
  const store = await LayoutStore.create(registry);
  window.wbStore = store; // handy for console debugging

  app = {
    registry, store, toast,
    async loadInstalled() {
      const { widgets } = await api.get("/api/widgets/installed");
      $("#installed-count").textContent = String(widgets.filter((w) => !w.builtin).length || "");
      return widgets;
    },
    // Called after anything that installs, updates, removes or switches a widget.
    async widgetsChanged() {
      await registry.load().catch(() => {});
      await app.loadInstalled().catch(() => {});
    },
    go: (route) => { location.hash = `#${route}`; },
  };

  const dashboard = new DashboardView(app);
  await dashboard.init();
  const views = {
    overview: new OverviewView($("#view-overview"), app),
    marketplace: new MarketplaceView($("#view-marketplace"), app),
    installed: new InstalledView($("#view-installed"), app),
    settings: new SettingsView($("#view-settings"), app),
  };
  app.loadInstalled().catch(() => {});
  setInterval(() => registry.refresh(), 15_000); // pick up changes made elsewhere (the CLI, another browser)

  const route = () => {
    const [name, sub] = location.hash.slice(1).split("/");
    const view = VIEWS.includes(name) ? name : "overview";
    for (const v of VIEWS) $(`#view-${v}`).hidden = v !== view;
    for (const b of document.querySelectorAll(".nav-item")) b.classList.toggle("selected", b.dataset.view === view);
    if (view === "dashboard") dashboard.activate(sub === "theme" ? "theme" : "layout");
    else views[view].activate();
  };
  for (const b of document.querySelectorAll(".nav-item")) b.addEventListener("click", () => app.go(b.dataset.view));
  window.addEventListener("hashchange", route);
  route();
}

/* ---------- boot ---------- */

(async function boot() {
  hydrateIcons();
  const s = await loadSession();
  if (s.authenticated) start();
  else showLogin();
})();
