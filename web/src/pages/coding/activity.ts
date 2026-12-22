/** The data of the charts. */

import { hashKey, keepPreviousData, useQuery } from '@tanstack/react-query';
import type { CodingActivitySplit, CodingActivityStep, CodingFilter } from '../../api/coding';
import { useCodingApi } from './CodingApiContext';
import { CODING_KEY, LIST_POLL_MS } from './queries';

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
    ...(polls ? { refetchInterval: LIST_POLL_MS } : { staleTime: Infinity }),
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
    refetchInterval: LIST_POLL_MS,
  });
}

/**
 * Every project with its last sessions. More of them take the place of fewer when they come, but
 * the sessions of one filter never stand for those of another.
 */
export function useLatestSessions(filter: CodingFilter, perProject: number) {
  const api = useCodingApi();
  const key = [...CODING_KEY, 'latest', filter];
  return useQuery({
    queryKey: [...key, perProject],
    queryFn: ({ signal }) => api.listLatestSessions({ ...filter, per_project: perProject }, signal),
    placeholderData: (previous, query) =>
      query && hashKey(query.queryKey.slice(0, -1)) === hashKey(key) ? previous : undefined,
    refetchInterval: LIST_POLL_MS,
  });
}
