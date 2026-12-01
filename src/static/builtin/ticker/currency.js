// Currency helpers for the ticker. Prices are converted to the currency of the viewer's locale.
const REGION_TO_CURRENCY = {
  US: "USD", CA: "CAD", GB: "GBP", AU: "AUD", NZ: "NZD", JP: "JPY", CN: "CNY", IN: "INR", KR: "KRW",
  CH: "CHF", SE: "SEK", NO: "NOK", DK: "DKK", BR: "BRL", MX: "MXN",
  DE: "EUR", FR: "EUR", ES: "EUR", IT: "EUR", NL: "EUR", IE: "EUR", PT: "EUR", AT: "EUR", BE: "EUR", FI: "EUR",
};

// navigator.language can be a tag the Intl APIs reject (e.g. "en-US@posix" on some Linux setups).
export function safeLocale() {
  try {
    return Intl.NumberFormat.supportedLocalesOf(navigator.language)[0];
  } catch {
    return undefined;
  }
}

export function getLocalCurrency() {
  try {
    const locale = new Intl.Locale(safeLocale() ?? "en-US");
    if (locale.region && REGION_TO_CURRENCY[locale.region]) return REGION_TO_CURRENCY[locale.region];
  } catch { /* fall through */ }
  return "USD";
}

// Exchange rates are cached for 5 minutes so several tickers share one request.
const rateCache = {};

// `getJson(url)` fetches and parses JSON (the widget passes ctx.http.fetch).
export async function getExchangeRate(from, to, getJson) {
  if (!from || !to || from === to) return 1;
  const pair = `${from}${to}=X`;
  const cached = rateCache[pair];
  if (cached && Date.now() - cached.timestamp < 5 * 60 * 1000) return cached.rate;
  try {
    const json = await getJson(`https://query1.finance.yahoo.com/v8/finance/chart/${encodeURIComponent(pair)}?range=1d&interval=1h`);
    const rate = json?.chart?.result?.[0]?.meta?.regularMarketPrice || 1;
    rateCache[pair] = { rate, timestamp: Date.now() };
    return rate;
  } catch {
    return 1; // show the unconverted price if the rate lookup fails
  }
}
