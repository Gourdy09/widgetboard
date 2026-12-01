import { getLocalCurrency, getExchangeRate, safeLocale } from "./currency.js";
import { fitText } from "./fit-text.js";
import { renderChart } from "./chart.js";

// Built-in "Stock / Crypto Ticker". Data comes from Yahoo Finance through ctx.http.fetch (the host makes
// the request; this widget is only allowed to reach query1.finance.yahoo.com, see manifest.json).
const CHART_URL = "https://query1.finance.yahoo.com/v8/finance/chart/";
const finite = (values) => values.filter(Number.isFinite);

const money = (value, currency) =>
  value.toLocaleString(safeLocale(), { style: "currency", currency, maximumFractionDigits: 2 });

function chartData(quote, rate) {
  const scale = (list, i) => (Number.isFinite(list?.[i]) ? list[i] * rate : NaN);
  return (quote.close ?? []).map((_, i) => ({
    open: scale(quote.open, i), high: scale(quote.high, i), low: scale(quote.low, i), close: scale(quote.close, i),
  }));
}

export default {
  mount(ctx) {
    const { slots } = ctx;
    const { symbol } = ctx.settings;
    if (slots.title && !slots.title.textContent) slots.title.textContent = symbol.trim().toUpperCase();
    if (slots.subtitle && !slots.subtitle.textContent) slots.subtitle.textContent = "Loading\u2026";

    this.wrapper = document.createElement("div");
    this.wrapper.className = "ticker-widget";
    const header = document.createElement("div");
    header.className = "ticker-header";
    this.price = Object.assign(document.createElement("div"), { className: "ticker-price", textContent: "--" });
    this.change = Object.assign(document.createElement("div"), { className: "ticker-change", textContent: "--" });
    header.append(this.price, this.change);
    this.chart = document.createElementNS("http://www.w3.org/2000/svg", "svg");
    this.chart.classList.add("ticker-sparkline");
    this.chart.setAttribute("role", "img");
    this.range = Object.assign(document.createElement("div"), { className: "ticker-range" });
    this.wrapper.append(header, this.chart, this.range);
    slots.main?.append(this.wrapper);
    this.fit = slots.main ? fitText(this.price, { container: header }) : null;
  },

  async refresh(ctx) {
    const { slots } = ctx;
    const { symbol, range, interval, chartType } = ctx.settings;
    const sym = symbol.trim().toUpperCase();
    this.chart.setAttribute("aria-label", `${sym} price chart`);
    const getJson = async (url) => {
      const res = await ctx.http.fetch(url);
      if (!res.ok) throw new Error(`Quote request failed (${res.status})`);
      return res.json();
    };

    try {
      const json = await getJson(`${CHART_URL}${encodeURIComponent(sym)}?range=${range}&interval=${interval}`);
      const result = json?.chart?.result?.[0];
      if (!result) throw new Error("Invalid chart payload");
      const market = result.meta ?? {};
      const quote = result.indicators?.quote?.[0] ?? {};

      const source = market.currency || "USD";
      const target = getLocalCurrency();
      const rate = await getExchangeRate(source, target, getJson);

      const valid = finite(quote.close ?? []);
      const fallback = valid.at(-1) ?? 0;
      const price = (market.regularMarketPrice ?? fallback) * rate;
      const previous = (market.chartPreviousClose ?? market.previousClose ?? market.regularMarketPrice ?? fallback) * rate;
      const pct = Number.isFinite(market.regularMarketChangePercent)
        ? market.regularMarketChangePercent
        : previous ? ((price - previous) / previous) * 100 : 0;
      const up = pct >= 0;

      this.price.textContent = money(price, target);
      this.fit?.update();
      this.change.textContent = `${up ? "+" : ""}${pct.toFixed(2)}%`;
      this.change.className = `ticker-change ${up ? "is-up" : "is-down"}`;
      this.wrapper.classList.toggle("is-down-trend", !up);

      const low = (market.regularMarketDayLow ?? Math.min(...valid)) * rate;
      const high = (market.regularMarketDayHigh ?? Math.max(...valid)) * rate;
      this.range.textContent = valid.length ? `Day: ${money(low, target)} - ${money(high, target)}` : "";

      if (slots.subtitle) slots.subtitle.textContent = `${up ? "Up" : "Down"} (${up ? "+" : ""}${pct.toFixed(2)}%)`;
      if (slots.main) renderChart(this.chart, { type: chartType, data: chartData(quote, rate) });
      if (slots.footer && market.regularMarketTime) {
        slots.footer.textContent = `Last trade: ${new Date(market.regularMarketTime * 1000).toLocaleTimeString(safeLocale())}`;
      }
    } catch (err) {
      if (err?.name === "AbortError") return;
      this.price.textContent = "Error";
      this.change.textContent = "Failed to fetch";
      if (slots.subtitle) slots.subtitle.textContent = "Unavailable";
      throw err; // the host keeps this on screen, retries with backoff, and logs it
    }
  },

  // The ticker, range, interval or chart style changed: fetch again right away.
  async update(ctx) {
    ctx.slots.title && (ctx.slots.title.textContent ||= ctx.settings.symbol.trim().toUpperCase());
    await this.refresh(ctx);
  },

  unmount() {
    this.fit?.destroy();
  },
};
