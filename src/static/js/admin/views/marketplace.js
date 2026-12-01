import { h } from "../dom.js";
import { api, ApiError } from "../../core/api.js";
import { compareSemver } from "../../core/semver.js";
import { confirmModal } from "../modal.js";
import { emptyState, incompatibility, networkChips, permissionBody } from "./shared.js";

const REPO_URL = "https://github.com/Gourdy09/widgetboard-widgets";

// Browse the community registry and install or update widgets. The server re-checks everything (hashes,
// package rules, permissions); this view's job is to show what will be allowed and ask first.
export class MarketplaceView {
  #root;
  #app;
  #reg = null;
  #installed = new Map();
  #error = "";
  #loading = false;
  #query = "";
  #category = "all";
  #busy = new Set();

  constructor(root, app) {
    this.#root = root;
    this.#app = app;
  }

  async activate() {
    this.render();
    await this.reload();
  }

  async reload() {
    this.#loading = true;
    this.#error = "";
    this.render();
    try {
      const [reg, list] = await Promise.all([api.get("/api/modules/registry"), this.#app.loadInstalled()]);
      this.#reg = reg;
      this.#installed = new Map(list.map((w) => [w.id, w]));
    } catch (err) {
      this.#error = err.message;
    }
    this.#loading = false;
    this.render();
  }

  #latest(entry) {
    return entry.versions.find((v) => v.version === entry.latest);
  }

  #filtered() {
    const q = this.#query.trim().toLowerCase();
    return (this.#reg?.widgets ?? []).filter((e) => {
      const hit = !q || [e.name, e.id, e.description, e.author, ...(e.tags ?? [])].join(" ").toLowerCase().includes(q);
      return hit && (this.#category === "all" || e.category === this.#category);
    });
  }

  // Fills the results container with cards, or with a message when there is nothing to show.
  #fill(results) {
    const entries = this.#filtered();
    if (!entries.length) {
      results.className = "";
      results.replaceChildren(this.#reg?.widgets?.length
        ? emptyState("No matches", "Try a different search or category.")
        : emptyState("No community widgets yet", "The registry is empty at the moment. Widgets appear here once they are published.",
            h("a", { class: "btn btn-sm", href: REPO_URL, target: "_blank", rel: "noopener" }, "How to publish a widget")));
      return;
    }
    results.className = "grid-cards";
    results.replaceChildren(...entries.map((e) => this.#card(e)));
  }

  render() {
    const reg = this.#reg;
    const categories = ["all", ...new Set((reg?.widgets ?? []).map((e) => e.category))];
    const results = h("div", {});
    if (this.#loading && !reg) {
      results.className = "grid-cards";
      results.replaceChildren(...[1, 2, 3].map(() => h("div", { class: "skeleton" })));
    } else if (!this.#error) {
      this.#fill(results);
    }

    const search = h("input", { class: "form-control search", type: "search", placeholder: "Search widgets", value: this.#query, "aria-label": "Search widgets" });
    search.addEventListener("input", () => {
      this.#query = search.value;
      this.#fill(results);
    });

    this.#root.replaceChildren(
      h("header", { class: "view-head" },
        h("div", {}, h("h2", {}, "Marketplace"),
          h("p", {}, reg ? `${reg.description || reg.name} \u00b7 ${reg.repo}` : "Community widgets, installed straight into this dashboard.")),
        h("div", { class: "view-actions" },
          h("button", { class: "btn", type: "button", disabled: this.#loading, onclick: () => this.reload() }, this.#loading ? "Loading\u2026" : "Refresh"))),
      h("div", { class: "toolbar-row" }, search,
        h("div", { class: "chips" }, categories.map((c) =>
          h("button", { class: `chip chip-btn${c === this.#category ? " selected" : ""}`, type: "button", onclick: () => { this.#category = c; this.render(); } }, c === "all" ? "All" : c)))),
      this.#error
        ? h("div", { class: "flash flash-error" }, `Could not load the marketplace: ${this.#error}`, " ", h("button", { class: "btn btn-sm", type: "button", onclick: () => this.reload() }, "Try again"))
        : results,
    );
  }

  #card(entry) {
    const v = this.#latest(entry);
    const inst = this.#installed.get(entry.id);
    const host = this.#app.registry.host;
    const blocked = incompatibility(v, host);
    const upToDate = inst && compareSemver(inst.version, v.version) >= 0;
    const canUpdate = inst && !upToDate;
    const busy = this.#busy.has(entry.id);

    let action;
    if (upToDate) action = h("button", { class: "btn btn-sm", type: "button", onclick: () => this.#app.go("installed") }, "Manage");
    else action = h("button", { class: "btn btn-sm btn-primary", type: "button", disabled: busy || Boolean(blocked), title: blocked, onclick: () => this.#install(entry, v, inst) },
      busy ? "Working\u2026" : canUpdate ? `Update to ${v.version}` : "Install");

    return h("article", { class: "wcard" },
      h("div", { class: "wcard-top" },
        h("div", {}, h("h3", {}, entry.name), h("div", { class: "id" }, entry.id)),
        h("span", { class: "badge" }, entry.category)),
      h("p", {}, entry.description),
      networkChips(v.permissions?.network),
      blocked ? h("div", { class: "meta-line" }, blocked) : null,
      h("div", { class: "wcard-foot" },
        h("span", { class: "meta-line" }, `${entry.author} \u00b7 v${v.version}`, inst && !upToDate ? ` \u00b7 installed ${inst.version}` : ""),
        upToDate ? h("span", { class: "badge badge-ok" }, `Installed ${inst.version}`) : null,
        action));
  }

  async #install(entry, v, inst) {
    const needed = v.permissions?.network ?? [];
    const held = inst?.granted?.network ?? [];
    const added = needed.filter((x) => !held.includes(x));
    let details = [];
    for (;;) {
      const ok = await confirmModal({
        title: inst ? `Update ${entry.name}?` : `Install ${entry.name}?`,
        body: permissionBody({ name: entry.name, version: v.version, author: entry.author, network: needed, added: inst ? added : null, details }),
        confirmLabel: details.length ? "Try again" : inst ? "Update" : needed.length ? "Allow and install" : "Install",
      });
      if (!ok) return;
      this.#busy.add(entry.id);
      this.render();
      try {
        const path = inst ? `/api/widgets/${entry.id}/update` : "/api/widgets/install";
        await api.post(path, { id: entry.id, version: v.version, grant: { network: needed } });
        this.#app.toast(`${inst ? "Updated" : "Installed"} ${entry.name} ${v.version}.`, "success");
        this.#busy.delete(entry.id);
        await this.#app.widgetsChanged();
        await this.reload();
        return;
      } catch (err) {
        this.#busy.delete(entry.id);
        this.render();
        if (err instanceof ApiError && Array.isArray(err.body?.details)) details = err.body.details.slice(0, 6);
        else { this.#app.toast(err.message, "error", 8000); return; }
        details = [`${err.message}:`, ...details];
      }
    }
  }
}
