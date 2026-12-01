import { h } from "../dom.js";
import { api } from "../../core/api.js";
import { compareSemver } from "../../core/semver.js";
import { confirmModal } from "../modal.js";
import { emptyState, networkChips, permissionBody, plural, statusBadge } from "./shared.js";

// Everything installed: enable/disable, update, roll back, remove, and the secrets a widget needs.
export class InstalledView {
  #root;
  #app;
  #list = [];
  #latest = new Map(); // id -> registry entry (only when the registry could be reached)
  #open = new Set(); // ids whose secrets panel is open
  #loading = false;

  constructor(root, app) {
    this.#root = root;
    this.#app = app;
  }

  async activate() {
    await this.reload();
    this.#checkUpdates(); // best effort: the list is already usable
  }

  async reload() {
    this.#loading = true;
    try {
      this.#list = await this.#app.loadInstalled();
    } catch (err) {
      this.#app.toast(err.message, "error");
    }
    this.#loading = false;
    this.render();
  }

  async #checkUpdates() {
    try {
      const reg = await api.get("/api/modules/registry");
      this.#latest = new Map(reg.widgets.map((e) => [e.id, e]));
      this.render();
    } catch { /* offline: no update badges */ }
  }

  #cardsUsing(item) {
    const reg = this.#app.registry;
    return this.#app.store.toJSON().cards.filter((c) => reg.resolveId(c.type) === item.id).length;
  }

  #updateFor(item) {
    const entry = this.#latest.get(item.id);
    const v = entry?.versions.find((x) => x.version === entry.latest);
    return v && compareSemver(v.version, item.version) > 0 ? { entry, v } : null;
  }

  render() {
    const [builtin, installed] = [this.#list.filter((w) => w.builtin), this.#list.filter((w) => !w.builtin)];
    this.#root.replaceChildren(
      h("header", { class: "view-head" },
        h("div", {}, h("h2", {}, "Installed widgets"),
          h("p", {}, `${plural(installed.length, "installed widget")} and ${plural(builtin.length, "built-in widget")}.`)),
        h("div", { class: "view-actions" },
          h("button", { class: "btn", type: "button", onclick: () => this.activate() }, "Refresh"))),
      installed.length
        ? h("div", { class: "rows" }, installed.map((w) => this.#row(w)))
        : emptyState("Nothing installed yet", "Widgets you install from the Marketplace show up here.",
            h("button", { class: "btn btn-sm btn-primary", type: "button", onclick: () => this.#app.go("marketplace") }, "Browse the Marketplace")),
      builtin.length ? h("h3", { style: { marginTop: "8px" } }, "Built in") : null,
      builtin.length ? h("div", { class: "rows" }, builtin.map((w) => this.#row(w))) : null,
    );
  }

  #row(item) {
    const m = item.manifest;
    const name = m?.name ?? item.id;
    const upd = item.builtin ? null : this.#updateFor(item);
    const used = this.#cardsUsing(item);
    const secretDefs = Object.entries(m?.settings ?? {}).filter(([, d]) => d.type === "secret");
    const open = this.#open.has(item.id);

    const actions = [];
    if (upd) actions.push(h("button", { class: "btn btn-sm btn-primary", type: "button", onclick: () => this.#update(item, upd) }, `Update to ${upd.v.version}`));
    if (secretDefs.length) actions.push(h("button", { class: "btn btn-sm", type: "button", "aria-expanded": String(open), onclick: () => { open ? this.#open.delete(item.id) : this.#open.add(item.id); this.render(); } }, "Secrets"));
    if (!item.builtin) {
      if (item.previous) actions.push(h("button", { class: "btn btn-sm", type: "button", title: `Go back to ${item.previous}`, onclick: () => this.#rollback(item) }, "Roll back"));
      actions.push(h("button", { class: "btn btn-sm", type: "button", onclick: () => this.#toggle(item) }, item.enabled ? "Turn off" : "Turn on"));
      actions.push(h("button", { class: "btn btn-sm btn-danger", type: "button", onclick: () => this.#remove(item, name, used) }, "Remove"));
    }

    return h("article", { class: "row-card" },
      h("div", { class: "row-main" },
        h("div", { class: "row-info" },
          h("h3", {}, name, statusBadge(item), item.builtin ? h("span", { class: "badge" }, "Built-in") : null, upd ? h("span", { class: "badge badge-accent" }, "Update available") : null),
          h("div", { class: "meta-line" }, h("span", { class: "mono" }, item.id), ` \u00b7 v${item.version}`, m?.author ? ` \u00b7 ${m.author}` : "",
            ` \u00b7 used by ${plural(used, "card")}`),
          item.problem ? h("div", { class: "meta-line", style: { color: "var(--danger)" } }, item.problem) : null,
          h("div", { style: { marginTop: "8px" } }, networkChips(item.granted?.network))),
        h("div", { class: "row-actions" }, actions)),
      open ? this.#secrets(item, secretDefs) : null);
  }

  #secrets(item, defs) {
    return h("div", { class: "row-extra" },
      h("div", { class: "note", style: { margin: 0 } }, "Secrets are stored on this device (mode 0600, not encrypted) and are only ever sent to the hosts this widget may contact. They are never shown again after saving."),
      defs.map(([key, def]) => {
        const isSet = item.secrets?.[key]?.set;
        const input = h("input", { class: "form-control", type: "password", autocomplete: "off", placeholder: isSet ? "\u2022\u2022\u2022\u2022\u2022\u2022\u2022\u2022 (saved)" : "Not set", "aria-label": def.label });
        return h("div", { class: "secret-row" },
          h("div", {}, h("div", { class: "form-label" }, def.label, " ", h("span", { class: `badge ${isSet ? "badge-ok" : ""}` }, isSet ? "set" : "not set")), def.help ? h("div", { class: "note" }, def.help) : null),
          input,
          h("div", { class: "btn-group" },
            h("button", { class: "btn btn-sm btn-primary", type: "button", onclick: async () => {
              if (!input.value) return;
              await this.#run(() => api.put(`/api/widgets/${item.id}/secrets/${key}`, { value: input.value }), `${def.label} saved.`);
            } }, "Save"),
            isSet ? h("button", { class: "btn btn-sm", type: "button", onclick: () => this.#run(() => api.del(`/api/widgets/${item.id}/secrets/${key}`), `${def.label} cleared.`) }, "Clear") : null));
      }));
  }

  async #run(fn, success) {
    try {
      await fn();
      if (success) this.#app.toast(success, "success");
      await this.#app.widgetsChanged();
      await this.reload();
    } catch (err) {
      this.#app.toast(err.message, "error", 8000);
    }
  }

  #toggle(item) {
    return this.#run(() => api.put(`/api/widgets/${item.id}/enabled`, { enabled: !item.enabled }), item.enabled ? "Turned off." : "Turned on.");
  }

  async #rollback(item) {
    const name = item.manifest?.name ?? item.id;
    const ok = await confirmModal({
      title: `Roll back to ${item.previous}?`,
      body: [h("div", {}, `${name} goes back from ${item.version} to ${item.previous}. Its settings are kept.`)],
      confirmLabel: "Roll back",
    });
    if (!ok) return;
    try {
      await api.post(`/api/widgets/${item.id}/rollback`, { grant: { network: [] } });
    } catch (err) {
      const hosts = err.body?.needs_approval?.network;
      if (err.status !== 409 || !hosts?.length) return this.#app.toast(err.message, "error", 8000);
      // the older version needs hosts this one does not: show them and ask again
      const allow = await confirmModal({
        title: `Allow ${name} ${item.previous} to reach more hosts?`,
        body: permissionBody({ name, version: item.previous, author: item.manifest?.author ?? "", network: hosts, added: hosts }),
        confirmLabel: "Allow and roll back",
      });
      if (!allow) return;
      try { await api.post(`/api/widgets/${item.id}/rollback`, { grant: { network: hosts } }); } catch (e2) { return this.#app.toast(e2.message, "error", 8000); }
    }
    this.#app.toast("Rolled back.", "success");
    await this.#app.widgetsChanged();
    await this.reload();
  }

  async #update(item, { entry, v }) {
    const needed = v.permissions?.network ?? [];
    const added = needed.filter((x) => !(item.granted?.network ?? []).includes(x));
    const ok = await confirmModal({
      title: `Update ${entry.name}?`,
      body: permissionBody({ name: entry.name, version: v.version, author: entry.author, network: needed, added }),
      confirmLabel: added.length ? "Allow and update" : "Update",
    });
    if (ok) await this.#run(() => api.post(`/api/widgets/${item.id}/update`, { version: v.version, grant: { network: needed } }), `Updated to ${v.version}.`);
  }

  async #remove(item, name, used) {
    const ok = await confirmModal({
      title: `Remove ${name}?`,
      danger: true,
      confirmLabel: "Remove",
      body: [
        h("div", {}, "Its files, saved secrets and permissions are deleted."),
        used ? h("div", {}, h("strong", {}, plural(used, "card")), " on your dashboard use it. They stay in the layout and show a placeholder until the widget is installed again.") : null,
      ],
    });
    if (ok) await this.#run(() => api.del(`/api/widgets/${item.id}`), `${name} removed.`);
  }
}
