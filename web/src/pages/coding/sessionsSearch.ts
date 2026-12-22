import type {
  CodingAgentId,
  CodingFactKind,
  CodingSessionSort,
  CodingSessionsQuery,
} from '../../api/coding';
import { AGENT_NAMES, FACT_FILTERS } from './words';

export const SORT_NAMES: Record<CodingSessionSort, string> = {
  last_activity: 'Newest first',
  length: 'Longest first',
  longest_wait: 'Longest wait first',
  output_tokens: 'Most output first',
  estimated_cost: 'Highest cost first',
};

const oneOf = <T extends string>(names: Record<T, string>, value: string | null) =>
  value !== null && value in names ? (value as T) : undefined;

/** The filters of the session list live in its URL, so a view can be kept as a link. */
export function readSessionsSearch(search: URLSearchParams): CodingSessionsQuery {
  const agent = oneOf<CodingAgentId>(AGENT_NAMES, search.get('agent'));
  const project = search.get('project');
  return {
    agent: agent && [agent],
    project: project === null ? undefined : [project],
    fact: oneOf<CodingFactKind>(FACT_FILTERS, search.get('fact')),
    q: search.get('q') ?? undefined,
    sort: oneOf<CodingSessionSort>(SORT_NAMES, search.get('sort')),
  };
}
