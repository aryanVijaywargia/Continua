import type { Period } from '../view';

/** The time of the same length before the chosen one, in words. All time has none before it. */
export const BEFORE: Record<Period, string | undefined> = {
  today: 'yesterday',
  '7d': 'the 7 days before',
  '30d': 'the 30 days before',
  all: undefined,
};

/** "2 more than the 7 days before". `write` gives the difference its unit. */
export function differenceText(
  now: number,
  before: number,
  period: Period,
  write: (difference: number) => string = (difference) => difference.toLocaleString('en-US')
): string | undefined {
  const name = BEFORE[period];
  if (!name) return undefined;
  const difference = Math.abs(now - before);
  if (difference === 0) return `Same as ${name}`;
  return `${write(difference)} ${now > before ? 'more' : 'less'} than ${name}`;
}
