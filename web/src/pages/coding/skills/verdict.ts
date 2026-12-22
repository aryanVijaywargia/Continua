import type { CodingExtension } from '../../../api/coding';
import { plural } from '../words';

/** Under so many sessions, the counts do not say much about a skill or a server. */
const ENOUGH_SESSIONS = 20;

/** What the counts say about a skill or a server, and nothing that they cannot say. */
export function verdictOf({ listed_sessions, uses }: CodingExtension): {
  text: string;
  tone: 'good' | 'look' | 'plain';
} {
  if (uses > 0) return { text: 'In use', tone: 'good' };
  return listed_sessions < ENOUGH_SESSIONS
    ? { text: 'No use yet, too few sessions to tell', tone: 'plain' }
    : { text: 'Loaded, never used', tone: 'look' };
}

export function usedInText({ listed_sessions, used_sessions }: CodingExtension): string {
  // A tool can be used without a record that listed it.
  if (listed_sessions < used_sessions) return plural(used_sessions, 'session');
  return `${used_sessions} of ${plural(listed_sessions, 'session')}`;
}
