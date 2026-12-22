import type { CodingActivitySplit } from '../../../api/coding';

/** The four numbers of Home. The picked one is in the large chart. */
export const QUESTIONS = ['done', 'wrong', 'cost', 'tokens'] as const;
export type Question = (typeof QUESTIONS)[number];

/** The number that is picked on Home. It is in the URL, so a link can lead to one. */
export const readQuestion = (search: URLSearchParams): Question =>
  QUESTIONS.find((question) => question === search.get('look')) ?? 'done';

export const SPLIT_NAMES: Record<CodingActivitySplit, string> = {
  problem: 'Kind',
  project: 'Project',
  model: 'Model',
  agent: 'Agent',
};

/** What the picked number can be split by, the most useful first. */
export function splitsOf(
  question: Question,
  { agent, projects }: { agent?: string; projects: readonly string[] }
): CodingActivitySplit[] {
  return [
    ...(question === 'wrong' ? (['problem'] as const) : []),
    // One project or one agent has no parts.
    ...(projects.length === 1 ? [] : (['project'] as const)),
    'model',
    ...(agent ? [] : (['agent'] as const)),
  ];
}
