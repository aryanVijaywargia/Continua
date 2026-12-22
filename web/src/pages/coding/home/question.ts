export const QUESTIONS = ['done', 'wrong', 'cost'] as const;
export type Question = (typeof QUESTIONS)[number];

/** The question that is open on Home. It is in the URL, so a link can lead to one. */
export const readQuestion = (search: URLSearchParams): Question =>
  QUESTIONS.find((question) => question === search.get('look')) ?? 'done';
