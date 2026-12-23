import type { Period } from '../view';

/**
 * The time that the server compares with: the chosen one, moved back by whole days, so a morning
 * is compared with a morning. All time has none before it.
 */
const BEFORE: Record<Period, string | undefined> = {
  today: 'this time yesterday',
  '7d': 'the 7 days before',
  '30d': 'the 30 days before',
  all: undefined,
};
/** A part of fewer things than this says little, so then the difference is a number. */
const ENOUGH = 10;
/** So many points fewer are worth the color of something good. */
const CLEARLY = 3;

/** "+36% from the 7 days before", and "2 more than in the 7 days before" for small numbers. */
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
  const percent = Math.round((100 * difference) / before);
  if (before >= ENOUGH) {
    return percent === 0
      ? `About the same as ${name}`
      : `${now > before ? '+' : '−'}${percent.toLocaleString('en-US')}% from ${name}`;
  }
  const amount = write ? write(difference) : difference.toLocaleString('en-US');
  const than = period === 'today' ? `at ${name}` : `in ${name}`;
  return `${amount} ${now > before ? 'more' : write ? 'less' : 'fewer'} than ${than}`;
}

interface Problems {
  sessions: number;
  with_problems: number;
  /** Those of an agent that keeps no results. Nobody knows if they had a problem. */
  without_results?: number;
}

const known = ({ sessions, without_results = 0 }: Problems) => sessions - without_results;

/** The part of the sessions with a problem, now and before, and whether it is clearly smaller. */
export function problemShareText(
  now: Problems,
  before: Problems | undefined,
  period: Period
): { text: string; isBetter: boolean } {
  const percent = (totals: Problems) =>
    Math.round((100 * totals.with_problems) / Math.max(1, known(totals)));
  const share = percent(now);
  const text = `${share}% of sessions${now.without_results ? ' with results' : ''}`;
  if (!before || known(before) === 0 || !BEFORE[period]) return { text, isBetter: false };
  const past = percent(before);
  const isEnough = known(now) >= ENOUGH && known(before) >= ENOUGH;
  return {
    text: `${text}, ${period === 'today' ? 'yesterday' : 'before'} ${past}%`,
    isBetter: isEnough && past - share > CLEARLY,
  };
}
