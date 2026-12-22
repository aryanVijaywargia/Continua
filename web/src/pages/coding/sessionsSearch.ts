import type { CodingFactKind, CodingSessionSort, CodingSessionsQuery } from '../../api/coding';
import { FACT_FILTERS } from './words';

export const SORT_NAMES: Record<CodingSessionSort, string> = {
  last_activity: 'Newest first',
  length: 'Longest first',
  longest_wait: 'Longest wait first',
  estimated_cost: 'Highest cost first',
  output_tokens: 'Most output first',
};

const oneOf = <T extends string>(names: Record<T, string>, value: string | null) =>
  value !== null && value in names ? (value as T) : undefined;

/**
 * The filters that only the session list has. They live in its URL, so Home can link to exactly
 * the sessions that it counts.
 */
export function readSessionsSearch(
  search: URLSearchParams
): Pick<CodingSessionsQuery, 'fact' | 'problem' | 'q' | 'sort'> {
  return {
    fact: oneOf<CodingFactKind>(FACT_FILTERS, search.get('fact')),
    problem: search.has('problem') || undefined,
    q: search.get('q') ?? undefined,
    sort: oneOf<CodingSessionSort>(SORT_NAMES, search.get('sort')),
  };
}
