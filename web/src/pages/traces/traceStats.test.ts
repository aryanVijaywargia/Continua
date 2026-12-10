import { describe, expect, it } from 'vitest';
import type { Trace } from '../../api/client';
import {
  axisLabels,
  bucketTraces,
  histogramDomain,
  percentile,
  summarizeTraces,
} from './traceStats';

function trace(overrides: Partial<Trace>): Trace {
  return {
    id: 'trace',
    name: 'trace',
    status: 'COMPLETED',
    started_at: '2026-12-11T10:00:00.000Z',
    ...overrides,
  };
}

describe('traceStats', () => {
  it('takes the nearest-rank percentile', () => {
    expect(percentile([], 95)).toBeNull();
    expect(percentile([5], 95)).toBe(5);
    expect(percentile([4, 1, 3, 2], 50)).toBe(2);
    expect(percentile(Array.from({ length: 100 }, (_, index) => index + 1), 95)).toBe(95);
  });

  it('summarizes recorded durations and costs, leaving out what is not recorded', () => {
    expect(
      summarizeTraces([
        trace({ ended_at: '2026-12-11T10:00:02.000Z', total_cost_usd: 0.5 }),
        trace({ ended_at: '2026-12-11T10:00:04.000Z', total_cost_usd: 0.25 }),
        trace({ status: 'RUNNING' }),
        trace({ status: 'FAILED' }),
      ])
    ).toEqual({ p95DurationMs: 4000, costUsd: 0.75 });
    expect(summarizeTraces([trace({ status: 'RUNNING' })])).toEqual({
      p95DurationMs: null,
      costUsd: null,
    });
  });

  it('spans the chart over the filter window, or the sample up to now', () => {
    const now = Date.parse('2026-12-11T12:00:00.000Z');
    const traces = [
      trace({ started_at: '2026-12-11T10:00:00.000Z' }),
      trace({ started_at: '2026-12-11T11:00:00.000Z' }),
    ];

    expect(histogramDomain([], { now })).toBeNull();
    expect(histogramDomain(traces, { now })).toEqual({
      start: Date.parse('2026-12-11T10:00:00.000Z'),
      end: now,
    });
    expect(histogramDomain(traces, { fromMs: now - 86_400_000, now })).toEqual({
      start: now - 86_400_000,
      end: now,
    });
    expect(histogramDomain([trace({ started_at: '2026-12-11T12:00:00.000Z' })], { now })).toEqual({
      start: now - 60_000,
      end: now,
    });
  });

  it('counts traces and failures per time bucket', () => {
    const start = Date.parse('2026-12-11T10:00:00.000Z');
    const buckets = bucketTraces(
      [
        trace({ started_at: '2026-12-11T10:00:00.000Z' }),
        trace({ started_at: '2026-12-11T10:10:00.000Z', status: 'FAILED' }),
        trace({ started_at: '2026-12-11T10:59:59.000Z' }),
        trace({ started_at: '2026-12-11T11:00:00.000Z', status: 'FAILED' }),
        trace({ started_at: '2026-12-11T12:00:00.000Z' }),
      ],
      { start, end: start + 60 * 60 * 1000 },
      4
    );

    expect(buckets.map(({ total, failed }) => [total, failed])).toEqual([
      [2, 1],
      [0, 0],
      [0, 0],
      [2, 1],
    ]);
  });

  it('labels short spans by clock time with the day where it changes, long spans by date', () => {
    const start = new Date(2026, 11, 10, 14, 0).getTime();
    expect(axisLabels({ start, end: start + 24 * 60 * 60 * 1000 }, 5)).toEqual([
      'Thu 14:00',
      '20:00',
      'Fri 02:00',
      '08:00',
      '14:00',
    ]);
    expect(axisLabels({ start, end: start + 4 * 24 * 60 * 60 * 1000 }, 3)).toEqual([
      'Dec 10',
      'Dec 12',
      'Dec 14',
    ]);
    // Two days over five labels would repeat a date, so it stays on clock times.
    expect(axisLabels({ start, end: start + 2 * 24 * 60 * 60 * 1000 }, 5)).toEqual([
      'Thu 14:00',
      'Fri 02:00',
      '14:00',
      'Sat 02:00',
      '14:00',
    ]);
  });
});
