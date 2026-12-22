import type { Period } from '../view';

/**
 * The time that the server compares with: the chosen one, moved back by whole days, so a morning
 * is compared with a morning. All time has none before it.
 */
export const BEFORE: Record<Period, string | undefined> = {
  today: 'at this time yesterday',
  '7d': 'in the 7 days before',
  '30d': 'in the 30 days before',
  all: undefined,
};

/** "2 more than in the 7 days before". `write` gives the difference its unit. */
export function differenceText(
  now: number,
  before: number,
  period: Period,
  /** For what is not counted in whole things, such as money. */
  write?: (difference: number) => string
): string | undefined {
  const name = BEFORE[period];
  if (!name) return undefined;
  const difference = Math.abs(now - before);
  if (difference === 0) return `Same as ${name}`;
  const amount = write ? write(difference) : difference.toLocaleString('en-US');
  return `${amount} ${now > before ? 'more' : write ? 'less' : 'fewer'} than ${name}`;
}
