import { h } from "../dom.js";
import { api, session } from "../../core/api.js";

// Account and system information. The admin password can be changed here; theme, layout and widgets
// have their own pages.
export class SettingsView {
  #root;
  #app;

  constructor(root, app) {
    this.#root = root;
    this.#app = app;
  }

  activate() {
    const field = (id, label, auto) => h("div", { class: "form-group" },
      h("label", { class: "form-label", for: id }, label),
      h("input", { id, class: "form-control", type: "password", autocomplete: auto, required: true }));
    const current = field("pw-current", "Current password", "current-password");
    const next = field("pw-new", "New password", "new-password");
    const again = field("pw-again", "Repeat the new password", "new-password");
    const error = h("div", { class: "flash flash-error", role: "alert", hidden: true });
    const submit = h("button", { class: "btn btn-primary", type: "submit" }, "Change password");

    const form = h("form", { class: "form-stack" }, current, next, again, error, submit);
    form.addEventListener("submit", async (e) => {
      e.preventDefault();
      const [cur, pw, pw2] = [...form.querySelectorAll("input")].map((i) => i.value);
      const fail = (msg) => { error.textContent = msg; error.hidden = false; };
      error.hidden = true;
      if (pw !== pw2) return fail("The new passwords do not match.");
      submit.disabled = true;
      try {
        await api.post("/api/admin/password", { current: cur, new: pw });
        this.#app.toast("Password changed. Sign in again with the new password.", "success", 6000);
        window.dispatchEvent(new CustomEvent("wb:signed-out"));
      } catch (err) {
        fail(err.message);
      }
      submit.disabled = false;
    });

    const { registry } = this.#app;
    this.#root.replaceChildren(
      h("header", { class: "view-head" }, h("div", {}, h("h2", {}, "Settings"), h("p", {}, "Your account and this installation."))),
      h("section", { class: "panel" },
        h("div", { class: "panel-head" }, h("strong", {}, "Admin password")),
        h("div", { class: "panel-body" }, h("p", { class: "note", style: { margin: "0 0 12px" } }, `Signed in as ${session.user}. Changing the password signs out every open admin session.`), form)),
      h("section", { class: "panel" },
        h("div", { class: "panel-head" }, h("strong", {}, "This installation")),
        h("div", { class: "panel-body" },
          h("dl", { class: "kv" },
            h("dt", {}, "WidgetBoard"), h("dd", {}, registry.host.version || "unknown"),
            h("dt", {}, "Widget API"), h("dd", {}, registry.host.apiVersions.join(", ") || "unknown"),
            h("dt", {}, "Command line"), h("dd", {}, h("code", {}, "sudo setup status"), " \u00b7 ", h("code", {}, "sudo setup theme"), " \u00b7 ", h("code", {}, "sudo setup service"))),
          h("p", { class: "note" }, "Widget secrets are kept in secrets.json inside the data directory (mode 0600). The file is not encrypted."))),
    );
  }
}
