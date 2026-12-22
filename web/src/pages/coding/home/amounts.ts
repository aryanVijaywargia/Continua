/** A sum for a card or a column, where cents of a large one only take room. */
export function moneyText(usd: number): string {
  if (usd > 0 && usd < 0.01) return 'under $0.01';
  const digits = usd >= 100 ? 0 : 2;
  return `$${usd.toLocaleString('en-US', { minimumFractionDigits: digits, maximumFractionDigits: digits })}`;
}

/** The same at the line of an axis: "$5", "$0.25" and "0". */
export const moneyTick = (usd: number) =>
  usd === 0 ? '0' : Number.isInteger(usd) ? `$${usd.toLocaleString('en-US')}` : moneyText(usd);

/** "950", "12.5K", "3M" and "1.2B", because the tokens of a month can be billions. */
export function tokensText(tokens: number): string {
  if (tokens < 1000) return String(Math.round(tokens));
  const [size, unit] =
    tokens < 999_950 ? [1e3, 'K'] : tokens < 999_950_000 ? [1e6, 'M'] : [1e9, 'B'];
  return `${(tokens / size).toLocaleString('en-US', { maximumFractionDigits: 1 })}${unit}`;
}
