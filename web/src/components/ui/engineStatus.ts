import { queryOptions } from '@tanstack/react-query';
import { ApiError, fetchEngineHealth, type EngineHealthResponse } from '../../api/client';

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
 * Reports whether the server has no engine: it stores its data in SQLite (no
 * DATABASE_URL), and every /v1/engine request answers 501 engine_unavailable.
 * The engine needs Postgres until the next release.
 */
export function isEngineUnavailable(error: unknown): boolean {
  return error instanceof ApiError && error.code === 'engine_unavailable';
}

/**
 * The engine health query, shared by the shell pill and the Engine health
 * page so both read one cache entry per project. It stops polling on a 403,
 * since a server that refuses this console's Host or Origin refuses every
 * poll, and on a server without the engine.
 */
export function engineHealthQueryOptions(projectId: string | undefined, pollMs: number) {
  return queryOptions({
    queryKey: ['engine-health', projectId ?? null],
    queryFn: fetchEngineHealth,
    refetchInterval: (query) => {
      const error = query.state.error;
      const final =
        (error instanceof ApiError && error.status === 403) || isEngineUnavailable(error);
      return final ? false : pollMs;
    },
  });
}

/** Summarise the engine health query for the shell pill. */
export function describeEngineStatus(
  health: EngineHealthResponse | undefined,
  error: unknown
): EngineStatus {
  if (isEngineUnavailable(error)) {
    return { tone: 'off', label: 'Engine in next release', short: 'Next release' };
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
