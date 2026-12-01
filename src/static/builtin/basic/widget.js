// Built-in "Basic Card": a title and some text.
export default {
  mount(ctx) {
    const { slots, settings } = ctx;
    if (slots.title && !slots.title.textContent) slots.title.textContent = "Basic card";
    if (slots.main) {
      this.text = document.createElement("div");
      this.text.className = "basic-text";
      this.text.textContent = settings.text;
      slots.main.append(this.text);
    }
  },
  update(ctx) {
    if (this.text) this.text.textContent = ctx.settings.text;
  },
};
