import { WidgetRegistry } from "../core/registry.js";
import { LayoutStore } from "../core/layoutStore.js";
import { Dashboard } from "./dashboard.js";
import { startSync } from "../core/layoutSync.js";

const REGISTRY_POLL_MS = 10_000;

async function main() {
  const container = document.getElementById("dashboard-grid");
  try {
    const registry = new WidgetRegistry();
    // If the list cannot be loaded now, cards show "not installed" until the next poll succeeds.
    await registry.load().catch((err) => console.warn("Widget list unavailable", err));
    const store = await LayoutStore.create(registry);
    new Dashboard(container, store, registry);
    window.dashboard = store; // for console debugging
    setInterval(() => registry.refresh(), REGISTRY_POLL_MS);

    if (new URLSearchParams(location.search).has("preview")) {
      // Embedded in the admin theme editor: render whatever the parent sends instead of the saved layout
      window.addEventListener("message", (e) => {
        if (e.origin === location.origin && e.source === parent && e.data?.type === "wb-preview") store.load(e.data.doc);
      });
      parent.postMessage({ type: "wb-preview-ready" }, location.origin);
    } else {
      await startSync(store);
    }
  } catch (err) {
    console.error(err);
    container.textContent = "Could not load the dashboard.";
  }
}

main();
