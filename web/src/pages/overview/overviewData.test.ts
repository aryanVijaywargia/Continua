import { describe, expect, it } from 'vitest';
import type { Trace } from '../../api/client';
import { createSpan, TRACE_ONE, TRACE_THREE } from '../../test/traceFixtures';
import {
  buildTracesLink,
  costByModel,
  describeCountChange,
  describeDurationChange,
  describeRateChange,
  describeSample,
  durationsByName,
  durationStats,
  formatShare,
  groupFailures,
  overviewWindow,
  parseOverviewRange,
  stepCoverage,
  summarizeUsage,
} from './overviewData';

function trace(overrides: Partial<Trace>): Trace {
  return { ...TRACE_THREE, ...overrides };
}

function endedAfter(seconds: number, overrides: Partial<Trace> = {}): Trace {
  return trace({
    started_at: '2026-03-14T09:00:00.000Z',
    ended_at: new Date(Date.parse('2026-03-14T09:00:00.000Z') + seconds * 1000).toISOString(),
    ...overrides,
  });
}

describe('overview range', () => {
  it('falls back to all time for unknown values', () => {
    expect(parseOverviewRange('7d')).toBe('7d');
    expect(parseOverviewRange('90d')).toBe('all');
    expect(parseOverviewRange(null)).toBe('all');
  });

  it('gives the range start and the equal period before it', () => {
    const now = Date.parse('2026-03-14T12:00:00.000Z');
    expect(overviewWindow('24h', now)).toEqual({
      from: '2026-03-13T12:00:00.000Z',
      prior: {
        from: '2026-03-12T12:00:00.000Z',
        to: '2026-03-13T11:59:59.999Z',
        label: 'the prior 24 hours',
      },
    });
    expect(overviewWindow('all', now)).toEqual({});
  });

  it('carries the range start into traces-list links', () => {
    expect(buildTracesLink(undefined)).toBe('/traces');
    expect(buildTracesLink('2026-03-13T12:00:00.000Z', { status: 'failed' })).toBe(
      '/traces?status=failed&start_time_from=2026-03-13T12%3A00%3A00.000Z'
    );
  });
});

describe('formatShare', () => {
  it('uses one decimal under 10% and whole numbers above', () => {
    expect(formatShare(37, 2184)).toBe('1.7%');
    expect(formatShare(2, 100)).toBe('2%');
    expect(formatShare(96, 100)).toBe('96%');
    expect(formatShare(0, 10)).toBe('0%');
    expect(formatShare(10, 10)).toBe('100%');
  });

  it('keeps tiny and near-total shares off 0% and 100%', () => {
    expect(formatShare(1, 10_000)).toBe('<0.1%');
    expect(formatShare(999, 1000)).toBe('>99%');
  });

  it('shows a dash when there is nothing to divide by', () => {
    expect(formatShare(0, 0)).toBe('—');
  });
});

describe('period comparisons', () => {
  const label = 'the prior 24 hours';

  it('describes the trace count change in percent', () => {
    expect(describeCountChange(2184, 2060, label)).toBe('+6% against the prior 24 hours');
    expect(describeCountChange(90, 100, label)).toBe('−10% against the prior 24 hours');
    expect(describeCountChange(100, 100, label)).toBe('No change against the prior 24 hours');
    expect(describeCountChange(5, 0, label)).toBe('None in the prior 24 hours');
    expect(describeCountChange(0, 0, label)).toBe('None in the prior 24 hours either');
  });

  it('describes the failure-rate change in percentage points', () => {
    expect(
      describeRateChange({ failed: 37, total: 2184 }, { failed: 27, total: 2060 }, label)
    ).toBe('+0.4 pts against the prior 24 hours');
    expect(describeRateChange({ failed: 1, total: 10 }, { failed: 3, total: 10 }, label)).toBe(
      '−20 pts against the prior 24 hours'
    );
    expect(describeRateChange({ failed: 1, total: 10 }, { failed: 0, total: 0 }, label)).toBeNull();
  });

  it('describes the p95 change as a duration', () => {
    expect(describeDurationChange(14_800, 12_900, label)).toBe(
      '+1.90s against the prior 24 hours'
    );
    expect(describeDurationChange(1000, 3000, label)).toBe('−2.00s against the prior 24 hours');
  });
});

describe('describeSample', () => {
  it('names a partial sample and a complete one', () => {
    expect(describeSample(100, 2184)).toBe('the 100 most recent of 2,184 traces in range');
    expect(describeSample(12, 12)).toBe('all 12 traces in range');
    expect(describeSample(1, 1)).toBe('the one trace in range');
    expect(describeSample(20, 37, 'with failures')).toBe(
      'the 20 most recent of 37 traces with failures'
    );
  });
});

describe('durations', () => {
  it('takes nearest-rank p50 and p95 of ended traces only', () => {
    const traces = Array.from({ length: 20 }, (_, index) => endedAfter(index + 1));
    traces.push(trace({ status: 'RUNNING', ended_at: undefined }));

    expect(durationStats(traces)).toEqual({ count: 20, p50: 10_000, p95: 19_000 });
    expect(durationStats([trace({ ended_at: undefined })])).toBeNull();
  });

  it('groups by trace name, slowest p95 first, and drops names with no end time', () => {
    const rows = durationsByName([
      endedAfter(1, { name: 'classify' }),
      endedAfter(2, { name: 'classify' }),
      endedAfter(60, { name: 'eval.batch' }),
      trace({ name: 'still.running', status: 'RUNNING', ended_at: undefined }),
    ]);

    expect(rows.map((row) => [row.name, row.count, row.p50, row.p95])).toEqual([
      ['eval.batch', 1, 60_000, 60_000],
      ['classify', 2, 1000, 2000],
    ]);
  });

  it('puts names that differ only in white space, and traces without a name, in one row each', () => {
    const rows = durationsByName([
      endedAfter(1, { name: '' }),
      endedAfter(2, { name: '   ' }),
      endedAfter(3, { name: 'checkout' }),
      endedAfter(4, { name: '  checkout  ' }),
    ]);

    expect(rows.map((row) => [row.name, row.count])).toEqual([
      ['checkout', 2],
      ['', 2],
    ]);
  });
});

describe('summarizeUsage', () => {
  it('sums cost and tokens and spreads cost over every trace', () => {
    expect(
      summarizeUsage([
        trace({ total_cost_usd: 0.3, total_tokens_in: 100, total_tokens_out: 50 }),
        trace({ total_cost_usd: 0, total_tokens_in: 0, total_tokens_out: 0 }),
      ])
    ).toEqual({ costUsd: 0.3, costPerTrace: 0.15, tokens: 150 });
  });

  it('does not report a $0 cost when no trace recorded one', () => {
    expect(summarizeUsage([trace({ total_cost_usd: undefined })]).costUsd).toBeNull();
  });
});

describe('groupFailures', () => {
  it('groups traces by the step that failed first and keeps the latest error', () => {
    const groups = groupFailures([
      {
        trace: { ...TRACE_ONE, id: 'a' },
        spans: [
          createSpan({
            span_id: 'root',
            kind: 'AGENT',
            name: 'support.run',
            status: 'FAILED',
            ended_at: '2026-03-14T10:00:05.000Z',
          }),
          createSpan({
            span_id: 'tool',
            parent_span_id: 'root',
            kind: 'TOOL',
            name: 'refund.create',
            status: 'FAILED',
            ended_at: '2026-03-14T10:00:02.000Z',
            error_message: 'old error',
          }),
        ],
      },
      {
        trace: { ...TRACE_ONE, id: 'b' },
        spans: [
          createSpan({
            kind: 'TOOL',
            name: 'refund.create',
            status: 'FAILED',
            ended_at: '2026-03-14T11:00:00.000Z',
            error_message: 'StripeError: charge_already_refunded',
          }),
        ],
      },
      {
        trace: {
          ...TRACE_ONE,
          id: 'c',
          name: 'nightly.eval',
          ended_at: '2026-03-14T08:00:00.000Z',
        },
        spans: [createSpan({ status: 'COMPLETED' })],
      },
    ]);

    expect(groups).toEqual([
      {
        key: 'TOOL:refund.create',
        kind: 'TOOL',
        step: 'refund.create',
        error: 'StripeError: charge_already_refunded',
        traceCount: 2,
        lastSeen: '2026-03-14T11:00:00.000Z',
      },
      {
        key: 'trace:nightly.eval',
        kind: undefined,
        step: 'nightly.eval',
        error: null,
        traceCount: 1,
        lastSeen: '2026-03-14T08:00:00.000Z',
      },
    ]);
  });

  it('puts failed traces without a name and with no failed step in one group', () => {
    const groups = groupFailures([
      { trace: { ...TRACE_ONE, id: 'a', name: '' }, spans: [] },
      { trace: { ...TRACE_ONE, id: 'b', name: '   ' }, spans: [] },
    ]);

    expect(groups.map((group) => [group.key, group.step, group.traceCount])).toEqual([
      ['trace:', '', 2],
    ]);
  });

  it('puts failed steps without a usable name in one group (#674)', () => {
    const groups = groupFailures(
      ['', '   '].map((name, index) => ({
        trace: { ...TRACE_ONE, id: `t-${index}` },
        spans: [createSpan({ kind: 'TOOL', name, status: 'FAILED' })],
      }))
    );

    expect(groups.map((group) => [group.key, group.step, group.traceCount])).toEqual([
      ['TOOL:', '', 2],
    ]);
  });
});

describe('step figures', () => {
  const spans = [
    createSpan({
      kind: 'LLM',
      model: 'claude-sonnet',
      cost_usd: 0.5,
      tokens_in: 10,
      tokens_out: 5,
    }),
    createSpan({ kind: 'LLM', model: 'claude-sonnet', cost_usd: 0.25 }),
    createSpan({ kind: 'LLM', model: 'claude-haiku', tokens_in: 3 }),
    createSpan({ kind: 'TOOL', cost_usd: 0.1, output_truncated: true }),
    createSpan({ kind: 'TOOL', cost_usd: 0 }),
  ];

  it('sums recorded cost by model, most expensive first', () => {
    expect(costByModel(spans)).toEqual([
      { model: 'claude-sonnet', costUsd: 0.75 },
      { model: null, costUsd: 0.1 },
    ]);
  });

  it('counts LLM token and cost coverage and truncated steps', () => {
    expect(stepCoverage(spans)).toEqual({
      steps: 5,
      llmSteps: 3,
      llmWithTokens: 2,
      llmWithCost: 2,
      truncated: 1,
    });
  });
});
