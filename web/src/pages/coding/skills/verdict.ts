import type { CodingExtension } from '../../../api/coding';
import type { Period } from '../view';
import { plural, whenText } from '../words';

/** Under so many sessions, the counts do not say much about a skill or a server. */
const ENOUGH_SESSIONS = 20;

/** The counts are only about the chosen time, so they do not say "never" about more. */
const NOT_USED: Record<Period, string> = {
  today: 'Not used today',
  '7d': 'Not used in the last 7 days',
  '30d': 'Not used in the last 30 days',
  all: 'Loaded, never used',
};

export const lastUseText = ({ last_used_at }: CodingExtension) =>
  last_used_at ? whenText(last_used_at) : 'no use seen';

/**
 * What the counts say about a skill or a server, and nothing that they cannot say. `ever` has the
 * counts of all time, so that this page and the suggestions say the same.
 */
export function verdictOf(
  { listed_sessions, uses }: CodingExtension,
  period: Period,
  ever?: CodingExtension
): {
  text: string;
  tone: 'good' | 'look' | 'plain';
} {
  if (uses > 0) return { text: 'In use', tone: 'good' };
  if (ever && ever.uses === 0) return verdictOfUnused(ever.listed_sessions, 'all');
  return verdictOfUnused(listed_sessions, period);
}

/** When it was last used, or what it says that nobody used it. */
export const lastUseOrVerdict = (
  extension: CodingExtension,
  period: Period,
  ever?: CodingExtension
) => (extension.uses > 0 ? lastUseText(extension) : verdictOf(extension, period, ever).text);

const verdictOfUnused = (sessions: number, period: Period) =>
  sessions < ENOUGH_SESSIONS
    ? ({ text: 'No use yet, too few sessions to tell', tone: 'plain' } as const)
    : ({ text: NOT_USED[period], tone: 'look' } as const);

export function usedInText({ listed_sessions, used_sessions }: CodingExtension): string {
  // A tool can be used without a record that listed it.
  if (listed_sessions < used_sessions) return plural(used_sessions, 'session');
  return `${used_sessions} of ${plural(listed_sessions, 'session')}`;
}
