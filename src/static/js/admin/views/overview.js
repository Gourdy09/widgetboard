import { h } from "../dom.js";
import { emptyState, plural } from "./shared.js";

// The at-a-glance page: what is on the dashboard and what needs attention.
export class OverviewView {
  #root;
  #app;

  constructor(root, app) {
    this.#root = root;
    this.#app = app;
  }

  async activate() {
    this.render([]);
    try {
      this.render(await this.#app.loadInstalled());
    } catch { /* keep the partial page */ }
  }

  render(installed) {
    const { registry, store } = this.#app;
    const doc = store.toJSON();
    const real = installed.filter((w) => !w.builtin);

    // card types in the layout that cannot run right now, grouped
    const problems = new Map();
    for (const c of doc.cards) {
      const { state, problem } = registry.state(c.type);
      if (state === "ok") continue;
      const key = registry.resolveId(c.type);
      const p = problems.get(key) ?? { type: c.type, state, problem, n: 0 };
      p.n++;
      problems.set(key, p);
    }
    for (const w of real) {
      if ((w.status === "broken" || w.status === "incompatible") && !problems.has(w.id)) problems.set(w.id, { type: w.id, state: w.status, problem: w.problem, n: 0 });
    }

    const verb = { missing: "isn\u2019t installed", disabled: "is turned off", incompatible: "isn\u2019t compatible", broken: "is damaged" };
    const action = (p) => (p.state === "missing"
      ? h("button", { class: "btn btn-sm", type: "button", onclick: () => this.#app.go("marketplace") }, "Find in Marketplace")
      : h("button", { class: "btn btn-sm", type: "button", onclick: () => this.#app.go("installed") }, "Open Installed"));

    const tile = (label, value, hint) => h("div", { class: "tile" }, h("div", { class: "label" }, label), h("div", { class: "big" }, String(value)), hint ? h("div", { class: "note" }, hint) : null);

    this.#root.replaceChildren(
      h("header", { class: "view-head" },
        h("div", {}, h("h2", {}, "Overview"), h("p", {}, "Everything about this WidgetBoard at a glance.")),
        h("div", { class: "view-actions" },
          h("a", { class: "btn", href: "/", target: "_blank", rel: "noopener" }, "Open dashboard"),
          h("button", { class: "btn btn-primary", type: "button", onclick: () => this.#app.go("dashboard") }, "Edit layout"))),
      h("div", { class: "tiles" },
        tile("Cards on the dashboard", doc.cards.length, `${doc.grid.columns} \u00d7 ${doc.grid.rows} grid`),
        tile("Installed widgets", real.length, `${plural(installed.filter((w) => w.builtin).length, "built-in widget")} available too`),
        tile("Theme", doc.theme.preset ?? "custom"),
        tile("WidgetBoard", registry.host.version || "\u2014", `Widget API ${registry.host.apiVersions.join(", ") || "\u2014"}`)),
      h("section", { class: "panel" },
        h("div", { class: "panel-head" }, h("strong", {}, "Needs attention")),
        problems.size
          ? [...problems.values()].map((p) => h("div", { class: "attention-item" },
              h("div", {}, h("strong", {}, p.type), ` ${verb[p.state]}`, p.n ? ` \u00b7 ${plural(p.n, "card")} affected` : "",
                p.problem ? h("div", { class: "note" }, p.problem) : null),
              action(p)))
          : h("div", { class: "panel-body" }, emptyState("All good", "Every card on the dashboard has a working widget.")),
      ),
    );
  }
}
