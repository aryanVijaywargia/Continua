import { useQuery } from '@tanstack/react-query';
import {
  ApiError,
  fetchEnginePendingWork,
  isAuthError,
  type EnginePendingWorkResponse,
  type EngineRunStatus,
} from '../api/client';
import { TIMELINE_POLL_INTERVAL_MS } from './useTraceTimeline';

const ENGINE_PENDING_WORK_POLL_STATUSES: ReadonlySet<EngineRunStatus> = new Set([
  'QUEUED',
  'RUNNING',
  'WAITING',
  'SUSPENDED',
  'QUARANTINED',
]);

export function shouldPollEnginePendingWork(
  engineStatus?: EngineRunStatus | null
): boolean {
  return Boolean(
    engineStatus && ENGINE_PENDING_WORK_POLL_STATUSES.has(engineStatus)
  );
}

/** A missing run (404) or missing access (401, 403) will not change on the next poll. */
export function stopsEnginePolling(error: unknown): boolean {
  return (error instanceof ApiError && error.status === 404) || isAuthError(error);
}

export function useEnginePendingWork(
  runId: string | undefined,
  engineStatus: EngineRunStatus | undefined
) {
  const pollingEnabled = shouldPollEnginePendingWork(engineStatus);

  return useQuery<EnginePendingWorkResponse>({
    queryKey: ['enginePendingWork', runId],
    queryFn: () => {
      if (!runId) {
        throw new Error('Engine run ID is required to fetch pending work');
      }

      return fetchEnginePendingWork(runId);
    },
    enabled: Boolean(runId),
    refetchInterval: (query) =>
      pollingEnabled && !stopsEnginePolling(query.state.error) ? TIMELINE_POLL_INTERVAL_MS : false,
    refetchOnWindowFocus: false,
  });
}
