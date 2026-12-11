import { QueryClient, QueryObserver } from '@tanstack/react-query';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { ApiError, type EngineHealthResponse } from '../../api/client';
import { describeEngineStatus, engineHealthQueryOptions } from './engineStatus';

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

  it('separates an unreachable engine from an unknown status', () => {
    expect(describeEngineStatus(undefined, new ApiError(500, 'internal', 'boom'))).toEqual({
      tone: 'err',
      label: 'Engine unreachable',
      short: 'Unreachable',
    });
    expect(describeEngineStatus(undefined, null)).toEqual({
      tone: 'off',
      label: 'Engine status',
      short: 'Unknown',
    });
  });
});

describe('engineHealthQueryOptions', () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  async function pollsAfter(status: number): Promise<number> {
    vi.useFakeTimers();
    const fetchMock = vi.fn(async () =>
      status === 200
        ? new Response(JSON.stringify(health()), { status })
        : new Response(JSON.stringify({ code: 'error', message: 'no' }), { status })
    );
    vi.stubGlobal('fetch', fetchMock);
    const observer = new QueryObserver(
      new QueryClient({ defaultOptions: { queries: { retry: false } } }),
      engineHealthQueryOptions('project-1', 1_000)
    );
    const unsubscribe = observer.subscribe(() => {});

    await vi.advanceTimersByTimeAsync(5_500);
    unsubscribe();
    return fetchMock.mock.calls.length;
  }

  it('keeps polling through a success or a server failure', async () => {
    expect(await pollsAfter(200)).toBe(6);
    expect(await pollsAfter(503)).toBe(6);
  });

  it('stops polling once the server refuses this console (403)', async () => {
    expect(await pollsAfter(403)).toBe(1);
  });
});
