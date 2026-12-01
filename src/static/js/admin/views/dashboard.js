import { toast, store as ls } from "../dom.js";
import { GridEditor } from "../gridEditor.js";
import { buildPalette } from "../palette.js";
import { Inspector } from "../inspector.js";
import { ThemePanel } from "../themePanel.js";
import { confirmModal } from "../modal.js";
import { ApiError } from "../../core/api.js";

const DRAFT_KEY = "widgetboard.admin.draft"; // unsaved edits survive a reload or a crash
const $ = (sel) => document.querySelector(sel);

// The layout and theme editor. The DOM is in admin.html; this wires it to the LayoutStore.
export class DashboardView {
  #app;
  #store;
  #themePanel = null;
  #savedJSON = "";
  #serverText = "";

  constructor(app) {
    this.#app = app;
    this.#store = app.store;
  }

  isDirty() { return JSON.stringify(this.#store.toJSON()) !== this.#savedJSON; }

  async init() {
    const store = this.#store;
    // 1. what the server has
    this.#serverText = await fetch("/api/layout", { cache: "no-store" }).then((r) => r.text());
    store.load(JSON.parse(this.#serverText));
    this.#savedJSON = JSON.stringify(store.toJSON());

    // 2. unsaved work from last time
    const draft = ls.get(DRAFT_KEY);
    if (draft && draft !== this.#savedJSON) {
      try {
        store.load(JSON.parse(draft));
        $("#banner").hidden = false;
      } catch { ls.remove(DRAFT_KEY); }
    }

    const inspector = new Inspector($("#inspector"), store, { toast });
    const editor = new GridEditor($("#grid-editor"), store, { onSelect: (id) => inspector.show(id), toast });
    buildPalette($("#palette-list"), store, editor, { toast });
    this.#themePanel = new ThemePanel($("#theme-panel"), store);

    this.#wireGrid();
    this.#wireSave();
    for (const b of document.querySelectorAll("[data-sub]")) b.addEventListener("click", () => this.#app.go(`dashboard/${b.dataset.sub}`));
    window.addEventListener("beforeunload", (e) => { if (this.isDirty()) e.preventDefault(); });
  }

  activate(sub = "layout") {
    $("#sub-layout").hidden = sub !== "layout";
    $("#sub-theme").hidden = sub !== "theme";
    for (const b of document.querySelectorAll("[data-sub]")) b.classList.toggle("selected", b.dataset.sub === sub);
    if (sub === "theme") this.#themePanel.activate();
  }

  #wireGrid() {
    const store = this.#store;
    const cols = $("#grid-cols");
    const rows = $("#grid-rows");
    const sync = () => {
      const g = store.grid;
      const t = store.theme.spacing;
      cols.value = g.columns;
      rows.value = g.rows;
      const cw = Math.floor((1920 - 2 * t.padding - t.gap * (g.columns - 1)) / g.columns);
      const ch = Math.floor((1080 - 2 * t.padding - t.gap * (g.rows - 1)) / g.rows);
      const info = $("#cell-info");
      const small = Math.min(cw, ch) < 70;
      info.textContent = `Each cell is about ${cw}\u00d7${ch}px on a 1920\u00d71080 screen.${small ? " That is very small; cards will be hard to read." : ""}`;
      info.classList.toggle("warn", small);
    };
    const apply = async () => {
      const wanted = { columns: Number(cols.value), rows: Number(rows.value) };
      let res = store.setGrid(wanted);
      if (res.needsConfirm) {
        const ok = await confirmModal({ title: "Resize the grid?", body: [`${res.reason} and will be removed.`], confirmLabel: "Resize and remove", danger: true });
        if (!ok) return sync();
        res = store.setGrid(wanted, { force: true });
      }
      if (!res.ok) toast(res.reason, "error");
    };
    cols.addEventListener("change", apply);
    rows.addEventListener("change", apply);
    store.addEventListener("change", sync);
    sync();
  }

  #wireSave() {
    const store = this.#store;
    const saveBtn = $("#save");
    const status = $("#save-status");
    const refresh = () => {
      const dirty = this.isDirty();
      saveBtn.disabled = !dirty;
      status.textContent = dirty ? "Unsaved changes" : "All changes saved";
      status.classList.toggle("dirty", dirty);
      $("#dirty-dot").hidden = !dirty;
      if (dirty) ls.set(DRAFT_KEY, JSON.stringify(store.toJSON()));
      else ls.remove(DRAFT_KEY);
    };
    store.addEventListener("change", refresh);
    refresh();

    saveBtn.addEventListener("click", async () => {
      saveBtn.disabled = true;
      try {
        await store.save();
        this.#savedJSON = JSON.stringify(store.toJSON());
        $("#banner").hidden = true;
        toast("Saved. The dashboard updates within a few seconds.", "success");
      } catch (err) {
        if (!(err instanceof ApiError && err.status === 401)) toast(err.message, "error", 7000);
      }
      refresh();
    });

    $("#discard").addEventListener("click", () => {
      ls.remove(DRAFT_KEY);
      store.load(JSON.parse(this.#serverText));
      this.#savedJSON = JSON.stringify(store.toJSON());
      $("#banner").hidden = true;
      refresh();
    });
  }
}

