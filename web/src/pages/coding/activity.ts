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
import { CODING_KEY, GROWS, hasReadAll } from './queries';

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
  /** The ids of the projects as the page shows them, also of one that is gone for a moment. */
  order: string[];
  /** Whether the order came after Continua had read all sessions. Then it stays. */
  isSettled: boolean;
}

/**
 * Every project of any time, each with its last session. The one that was used last is the first
 * when the page loads. Then the order stays, so that no line moves under the mouse while several
 * agents work, and a new project comes last. Only for a page that opened before Continua had read
 * all sessions, the end of that sorts them once more.
 */
export function useLatestSessions() {
  const api = useCodingApi();
  const client = useQueryClient();
  return useQuery({
    queryKey: LATEST_KEY,
    queryFn: async ({ signal }): Promise<LatestSessions> => {
      // Before the question, because an answer from the time of the reading is not complete.
      const hasRead = hasReadAll(client.getQueryData<CodingStatus>([...CODING_KEY, 'status']));
      const { projects } = await api.listLatestSessions({ per_project: 1 }, signal);
      const before = client.getQueryData<LatestSessions>(LATEST_KEY);
      const kept = before && (before.isSettled || !hasRead) ? before.order : [];
      const order = [...new Set([...kept, ...projects.map(({ repository }) => repository.id)])];
      const placeOf = ({ repository }: (typeof projects)[number]) => order.indexOf(repository.id);
      return {
        projects: [...projects].sort((a, b) => placeOf(a) - placeOf(b)),
        order,
        isSettled: before?.isSettled || hasRead,
      };
    },
    ...GROWS,
  });
}
