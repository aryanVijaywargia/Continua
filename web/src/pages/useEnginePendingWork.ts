import { useQuery } from '@tanstack/react-query';
import {
  ApiError,
  fetchEnginePendingWork,
  type EnginePendingWorkResponse,
  type EngineRunStatus,
} from '../api/client';
import { isEngineUnavailable } from '../components/ui/engineStatus';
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

/**
 * A missing run (404) will not appear on the next poll, a server that refuses
 * this console (403, a Host or Origin it does not answer) will refuse the next
 * poll too, and a server without the engine (501 engine_unavailable) will not
 * get one.
 */
export function stopsEnginePolling(error: unknown): boolean {
  return (
    (error instanceof ApiError && (error.status === 404 || error.status === 403)) ||
    isEngineUnavailable(error)
  );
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
