/** The data of the charts. */

import { keepPreviousData, useQuery } from '@tanstack/react-query';
import type { CodingActivitySplit, CodingActivityStep, CodingFilter } from '../../api/coding';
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

/** Every project of any time, each with its last session. */
export function useLatestSessions() {
  const api = useCodingApi();
  return useQuery({
    queryKey: [...CODING_KEY, 'latest'],
    queryFn: ({ signal }) => api.listLatestSessions({ per_project: 1 }, signal),
    ...GROWS,
  });
}
