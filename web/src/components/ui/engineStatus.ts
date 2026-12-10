import { isAuthError, isEngineApiDisabled, type EngineHealthResponse } from '../../api/client';

export type EngineStatusTone = 'ok' | 'warn' | 'err' | 'off';

export interface EngineStatus {
  tone: EngineStatusTone;
  label: string;
  /** Projector lag, e.g. "lag 0". Present only with a successful read. */
  detail?: string;
}

/** Summarise the engine health query for the shell pill. */
export function describeEngineStatus(
  health: EngineHealthResponse | undefined,
  error: unknown
): EngineStatus {
  if (isEngineApiDisabled(error)) {
    return { tone: 'off', label: 'Engine off' };
  }
  if (isAuthError(error)) {
    return { tone: 'off', label: 'Engine: no access' };
  }
  if (error) {
    return { tone: 'err', label: 'Engine unreachable' };
  }
  if (!health) {
    return { tone: 'off', label: 'Engine status' };
  }
  const detail = `lag ${health.projector.lag_rows}`;
  if (health.workers.some((worker) => worker.status === 'stale')) {
    return { tone: 'warn', label: 'Engine degraded', detail };
  }
  if (health.projector.lag_rows > 0) {
    return { tone: 'warn', label: 'Engine lagging', detail };
  }
  return { tone: 'ok', label: 'Engine healthy', detail };
}
