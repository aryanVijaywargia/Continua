import { queryOptions } from '@tanstack/react-query';
import {
  fetchEngineHealth,
  isAuthError,
  isEngineApiDisabled,
  type EngineHealthResponse,
} from '../../api/client';

export type EngineStatusTone = 'ok' | 'warn' | 'err' | 'off';

export interface EngineStatus {
  tone: EngineStatusTone;
  label: string;
  /** The label without "Engine", for the Engine health page header ("Healthy"). */
  short: string;
  /** Projector lag, e.g. "lag 0". Present only with a successful read. */
  detail?: string;
}

/**
 * The engine health query, shared by the shell pill and the Engine health
 * page so both read one cache entry per project. Polling stops once the
 * engine API answers disabled or unauthorised: a retry cannot change either.
 */
export function engineHealthQueryOptions(projectId: string | undefined, pollMs: number) {
  return queryOptions({
    queryKey: ['engine-health', projectId ?? null],
    queryFn: fetchEngineHealth,
    refetchInterval: (query) =>
      isEngineApiDisabled(query.state.error) || isAuthError(query.state.error) ? false : pollMs,
  });
}

/** Summarise the engine health query for the shell pill. */
export function describeEngineStatus(
  health: EngineHealthResponse | undefined,
  error: unknown
): EngineStatus {
  if (isEngineApiDisabled(error)) {
    return { tone: 'off', label: 'Engine off', short: 'Off' };
  }
  if (isAuthError(error)) {
    return { tone: 'off', label: 'Engine: no access', short: 'No access' };
  }
  if (error) {
    return { tone: 'err', label: 'Engine unreachable', short: 'Unreachable' };
  }
  if (!health) {
    return { tone: 'off', label: 'Engine status', short: 'Unknown' };
  }
  const detail = `lag ${health.projector.lag_rows}`;
  if (health.workers.some((worker) => worker.status === 'stale')) {
    return { tone: 'warn', label: 'Engine degraded', short: 'Degraded', detail };
  }
  if (health.projector.lag_rows > 0) {
    return { tone: 'warn', label: 'Engine lagging', short: 'Lagging', detail };
  }
  return { tone: 'ok', label: 'Engine healthy', short: 'Healthy', detail };
}
