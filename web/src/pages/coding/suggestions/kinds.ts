/** The problems that come back, in plain words. Those of one kind are one thing to read. */

import type { CodingClaim } from '../../../api/coding';
import type { Mark } from '../simple';
import { plural, type Area } from '../words';
import { placeOf, type Suggestion } from './useSuggestions';

type ClaimKind = CodingClaim['kind'];

interface Words {
  area: Area;
  mark: Mark;
  title: string;
  /** Why it matters, and nothing that the sessions do not show. */
  why: string;
}

export const KINDS: Record<ClaimKind, Words> = {
  unmarked_failures: {
    area: 'instructions',
    mark: 'repair',
    title: 'A check fails, but your agent sees no error',
    why: 'So it can go on as if the check had passed.',
  },
  said_passed: {
    area: 'instructions',
    mark: 'repair',
    title: 'Your agent says the tests pass, without proof',
    why: 'The last test run failed, or no test ran at all.',
  },
  worked_instead: {
    area: 'instructions',
    mark: 'repair',
    title: 'Your agent starts with a command that fails',
    why: 'Another command works, but each new session tries the wrong one first.',
  },
  failing_command: {
    area: 'instructions',
    mark: 'repair',
    title: 'A command fails again and again',
    why: 'Continua saw no other command that works.',
  },
  failing_extension: {
    area: 'tools',
    mark: 'repair',
    title: 'A skill or an MCP server fails again and again',
    why: 'Many of its calls end with an error.',
  },
  refused_command: {
    area: 'instructions',
    mark: 'decide',
    title: 'Your agent keeps trying a command that is refused',
    why: 'Each time it has to stop, and try something else.',
  },
  repeated: {
    area: 'skills',
    mark: 'decide',
    title: 'The same steps come back in many sessions',
    why: 'A skill can do them, so that nobody has to ask or find them again.',
  },
  long_sessions: {
    area: 'instructions',
    mark: 'decide',
    title: 'Long sessions take a large part of the cost',
    why: 'In a long session, each answer reads the whole chat again.',
  },
  lost_cache: {
    area: 'instructions',
    mark: 'decide',
    title: 'You pay again for text that was already read',
    why: 'This happens after a pause, or after a change of the model.',
  },
  large_setup: {
    area: 'instructions',
    mark: 'decide',
    title: 'A lot is loaded before you type anything',
    why: 'Instructions, skills and lists of tools are read in each session.',
  },
  large_output: {
    area: 'instructions',
    mark: 'decide',
    title: 'Some results are much too long',
    why: 'Your agent has to read all of it, and that costs tokens.',
  },
  repeated_compactions: {
    area: 'instructions',
    mark: 'decide',
    title: 'Sessions get too full',
    why: 'Then your agent goes on from a summary, and can miss details.',
  },
  unused_extension: {
    area: 'tools',
    mark: 'decide',
    title: 'You could switch off some skills or MCP servers',
    why: 'An agent loads them in each session and never used them.',
  },
  not_seen_again: {
    area: 'instructions',
    mark: 'good',
    title: 'This was not seen again',
    why: 'The last sessions did not have it.',
  },
};

/** All suggestions about one kind of problem. */
export interface Problem extends Words {
  kind: ClaimKind;
  suggestions: readonly [Suggestion, ...Suggestion[]];
}

/** The kinds in the order of their most useful suggestion, what is broken first. */
export function problemsOf(suggestions: readonly Suggestion[]): Problem[] {
  const byKind = new Map<ClaimKind, [Suggestion, ...Suggestion[]]>();
  for (const suggestion of suggestions) {
    const own = byKind.get(suggestion.claim.kind);
    if (own) own.push(suggestion);
    else byKind.set(suggestion.claim.kind, [suggestion]);
  }
  const rank = ({ mark }: Problem) => (mark === 'repair' ? 0 : 1);
  return [...byKind]
    .map(([kind, own]) => ({ kind, suggestions: own, ...KINDS[kind] }))
    .sort((a, b) => rank(a) - rank(b));
}

/** "4 projects", or the name of the one that it is about. One change can be for several cases. */
export function placesOf({ suggestions }: Problem): string {
  const places = [...new Set(suggestions.map(({ claim }) => placeOf(claim)))];
  const where = places.length > 1 ? plural(places.length, 'project') : places[0];
  const cases = suggestions.reduce((sum, { reasons }) => sum + reasons.length, 0);
  return cases > places.length ? `${where}, ${plural(cases, 'case')}` : where;
}
