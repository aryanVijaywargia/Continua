/** The data of the charts. */

import { keepPreviousData, useQuery, useQueryClient } from '@tanstack/react-query';
import type {
  CodingActivitySplit,
  CodingActivityStep,
  CodingFilter,
  CodingLatestSessions,
  CodingStatus,
} from '../../api/coding';
import { useCodingApi } from './CodingApiContext';
import { CODING_KEY, GROWS } from './queries';

/** The days and hours of a chart are those of the person. */
const TIME_ZONE = Intl.DateTimeFormat().resolvedOptions().timeZone;

/** What the agents did in each hour, day or week. The last answer stays until the next one comes. */
export function useCodingActivity(
  filter: CodingFilter,
  step: CodingActivityStep,
  split?: CodingActivitySplit,
  { enabled = true, polls = true } = {}
) {
  const api = useCodingApi();
  const query = { ...filter, step, time_zone: TIME_ZONE, ...(split ? { split } : {}) };
  return useQuery({
    queryKey: [...CODING_KEY, 'activity', query],
    queryFn: ({ signal }) => api.getActivity(query, signal),
    enabled,
    placeholderData: keepPreviousData,
    ...(polls ? GROWS : { staleTime: Infinity }),
  });
}

/** In which hours of the week the agents worked. */
export function useCodingHours(filter: CodingFilter) {
  const api = useCodingApi();
  const query = { ...filter, time_zone: TIME_ZONE };
  return useQuery({
    queryKey: [...CODING_KEY, 'hours', query],
    queryFn: ({ signal }) => api.getHours(query, signal),
    placeholderData: keepPreviousData,
    ...GROWS,
  });
}

const LATEST_KEY = [...CODING_KEY, 'latest'];

interface LatestSessions extends CodingLatestSessions {
  /** Whether it came after the first import, so that the order stays from here on. */
  isSettled: boolean;
}

/**
 * Every project of any time, each with its last session. The one that was used last is the first
 * when the page loads. Then the order stays, so that no line moves under the mouse while several
 * agents work, and a new project comes last. Only the end of the first import sorts them again.
 */
export function useLatestSessions() {
  const api = useCodingApi();
  const client = useQueryClient();
  return useQuery({
    queryKey: LATEST_KEY,
    queryFn: async ({ signal }): Promise<LatestSessions> => {
      const latest = await api.listLatestSessions({ per_project: 1 }, signal);
      const status = client.getQueryData<CodingStatus>([...CODING_KEY, 'status']);
      const isImporting = status?.state === 'importing';
      const before = client.getQueryData<LatestSessions>(LATEST_KEY);
      return {
        ...latest,
        projects:
          before && (before.isSettled || isImporting)
            ? inOrderOf(before.projects, latest.projects)
            : latest.projects,
        isSettled: !isImporting,
      };
    },
    ...GROWS,
  });
}

type LatestOfProject = CodingLatestSessions['projects'][number];

/** The projects of `next`: first the ones of `before` in their order, then the others. */
function inOrderOf(before: readonly LatestOfProject[], next: readonly LatestOfProject[]) {
  const places = new Map(before.map(({ repository }, place) => [repository.id, place]));
  const placeOf = ({ repository }: LatestOfProject) => places.get(repository.id) ?? places.size;
  return [...next].sort((a, b) => placeOf(a) - placeOf(b));
}
