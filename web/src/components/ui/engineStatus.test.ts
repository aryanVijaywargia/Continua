import { describe, expect, it } from 'vitest';
import { ApiError, type EngineHealthResponse } from '../../api/client';
import { describeEngineStatus } from './engineStatus';

function health(overrides: Partial<EngineHealthResponse> = {}): EngineHealthResponse {
  return {
    generated_at: '2026-12-11T10:00:00.000Z',
    projector: { lag_rows: 0, runs_catching_up: 0 },
    queues: { runs_ready: 0, activity_tasks_pending: 0, inbox_pending: 0 },
    workers: [],
    retention: { summary_only_runs: 0, journal_expired_runs: 0 },
    ...overrides,
  };
}

describe('describeEngineStatus', () => {
  it('reports a healthy engine with its projector lag', () => {
    expect(describeEngineStatus(health(), null)).toEqual({
      tone: 'ok',
      label: 'Engine healthy',
      short: 'Healthy',
      detail: 'lag 0',
    });
  });

  it('warns when the projector lags or a worker is stale', () => {
    expect(
      describeEngineStatus(health({ projector: { lag_rows: 7, runs_catching_up: 1 } }), null)
    ).toMatchObject({ tone: 'warn', label: 'Engine lagging', short: 'Lagging', detail: 'lag 7' });
    expect(
      describeEngineStatus(
        health({
          workers: [
            {
              id: 'worker-1',
              last_claim_at: '2026-12-11T09:00:00.000Z',
              active_leases: 0,
              expired_leases: 2,
              status: 'stale',
            },
          ],
        }),
        null
      )
    ).toMatchObject({ tone: 'warn', label: 'Engine degraded' });
  });

  it('separates a disabled engine API from an unreachable one', () => {
    expect(describeEngineStatus(undefined, new ApiError(404, 'not_found', 'Not found'))).toEqual({
      tone: 'off',
      label: 'Engine off',
      short: 'Off',
    });
    expect(describeEngineStatus(undefined, new ApiError(500, 'internal', 'boom'))).toEqual({
      tone: 'err',
      label: 'Engine unreachable',
      short: 'Unreachable',
    });
    expect(
      describeEngineStatus(health(), new ApiError(401, 'missing_credentials', 'Authentication required'))
    ).toEqual({ tone: 'off', label: 'Engine: no access', short: 'No access' });
    expect(describeEngineStatus(undefined, null)).toEqual({
      tone: 'off',
      label: 'Engine status',
      short: 'Unknown',
    });
  });
});
