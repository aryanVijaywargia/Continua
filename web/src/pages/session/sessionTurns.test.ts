import { describe, expect, it } from 'vitest';
import { createSessionNarrativeTrace, createSpan } from '../../test/traceFixtures';
import {
  buildAxisTicks,
  buildTurnMarkers,
  buildTurnSteps,
  extractMessageText,
  findLongestWait,
  getSessionTimeRange,
  sumAgentTimeMs,
} from './sessionTurns';

describe('extractMessageText', () => {
  it('reads plain strings and common text fields', () => {
    expect(extractMessageText('  Refund one charge. ', 'user')).toBe('Refund one charge.');
    expect(extractMessageText({ prompt: 'hello' }, 'user')).toBe('hello');
    expect(extractMessageText({ answer: 'world' }, 'assistant')).toBe('world');
    expect(extractMessageText({ query: 'Why?', agent_result: { status: 'ok' } }, 'user')).toBe(
      'Why?'
    );
  });

  it('picks the last chat message with the requested role', () => {
    const input = {
      messages: [
        { role: 'system', content: 'You are a support agent.' },
        { role: 'user', content: 'Hi, I see two charges.' },
        { role: 'assistant', content: 'What is the order number?' },
        { role: 'user', content: [{ type: 'text', text: 'It is A-10492.' }] },
      ],
    };

    expect(extractMessageText(input, 'user')).toBe('It is A-10492.');
    expect(extractMessageText(input, 'assistant')).toBe('What is the order number?');
  });

  it('reads provider-style completions', () => {
    const output = {
      choices: [{ message: { role: 'assistant', content: 'Order A-10492 has two charges.' } }],
    };

    expect(extractMessageText(output, 'assistant')).toBe('Order A-10492 has two charges.');
  });

  it('returns null when the payload holds no text', () => {
    expect(extractMessageText(undefined, 'user')).toBeNull();
    expect(extractMessageText({ status: 'failed', attempts: 2 }, 'assistant')).toBeNull();
    expect(extractMessageText('   ', 'user')).toBeNull();
  });
});

describe('buildTurnSteps', () => {
  it('lists leaf spans in start order and leaves out a lone root', () => {
    const spans = [
      createSpan({ span_id: 'root', name: 'support_agent.run', kind: 'AGENT' }),
      createSpan({
        span_id: 'draft',
        parent_span_id: 'root',
        name: 'draft_reply',
        kind: 'LLM',
        started_at: '2026-03-14T10:00:02.000Z',
        latency_ms: 1240,
      }),
      createSpan({
        span_id: 'plan',
        parent_span_id: 'root',
        name: 'plan',
        kind: 'CHAIN',
        started_at: '2026-03-14T10:00:00.500Z',
      }),
      createSpan({
        span_id: 'classify',
        parent_span_id: 'plan',
        name: 'classify_intent',
        kind: 'LLM',
        started_at: '2026-03-14T10:00:01.000Z',
        latency_ms: 980,
      }),
    ];

    expect(buildTurnSteps(spans).map((step) => [step.name, step.kind, step.durationMs])).toEqual([
      ['classify_intent', 'LLM', 980],
      ['draft_reply', 'LLM', 1240],
    ]);
  });

  it('folds consecutive attempts of the same span and points at the failed one', () => {
    const spans = [
      createSpan({ span_id: 'root', kind: 'AGENT' }),
      createSpan({
        span_id: 'refund-1',
        parent_span_id: 'root',
        name: 'refund.create',
        kind: 'TOOL',
        status: 'COMPLETED',
        started_at: '2026-03-14T10:00:01.000Z',
        latency_ms: 300,
      }),
      createSpan({
        span_id: 'refund-2',
        parent_span_id: 'root',
        name: 'refund.create',
        kind: 'TOOL',
        status: 'FAILED',
        started_at: '2026-03-14T10:00:02.000Z',
        latency_ms: 200,
      }),
    ];

    expect(buildTurnSteps(spans)).toEqual([
      {
        spanId: 'refund-2',
        name: 'refund.create',
        kind: 'TOOL',
        count: 2,
        failedCount: 1,
        durationMs: 500,
      },
    ]);
  });

  it('keeps top-level spans when a trace has several roots', () => {
    const spans = [
      createSpan({ span_id: 'a', name: 'lookup_order', kind: 'TOOL' }),
      createSpan({
        span_id: 'b',
        name: 'draft_reply',
        kind: 'LLM',
        started_at: '2026-03-14T10:00:05.000Z',
      }),
    ];

    expect(buildTurnSteps(spans).map((step) => step.name)).toEqual(['lookup_order', 'draft_reply']);
  });
});

describe('session time range and turn layout', () => {
  const traces = [
    createSessionNarrativeTrace({
      started_at: '2026-12-01T10:00:00.000Z',
      ended_at: '2026-12-01T10:00:03.000Z',
      duration_ms: 3000,
    }),
    createSessionNarrativeTrace({
      started_at: '2026-12-01T10:01:03.000Z',
      ended_at: '2026-12-01T10:01:08.000Z',
      duration_ms: 5000,
      status: 'FAILED',
    }),
    {
      ...createSessionNarrativeTrace({
        started_at: '2026-12-01T10:01:10.000Z',
        status: 'RUNNING',
      }),
      duration_ms: undefined,
    },
  ];

  it('spans the first trace start to the last trace time', () => {
    expect(getSessionTimeRange(traces)).toEqual({
      startedAt: '2026-12-01T10:00:00.000Z',
      lastActivityAt: '2026-12-01T10:01:10.000Z',
    });
    expect(
      getSessionTimeRange(traces, {
        started_at: '2026-12-03T08:00:00.000Z',
        ended_at: '2026-12-03T08:00:04.000Z',
      })
    ).toEqual({
      startedAt: '2026-12-01T10:00:00.000Z',
      lastActivityAt: '2026-12-03T08:00:04.000Z',
    });
    expect(getSessionTimeRange([])).toBeNull();
  });

  it('sums the known turn durations', () => {
    expect(sumAgentTimeMs(traces)).toBe(8000);
    expect(sumAgentTimeMs([traces[2]])).toBeNull();
  });

  it('finds the longest wait between turns', () => {
    expect(findLongestWait(traces)).toEqual({ fromTurn: 1, toTurn: 2, waitMs: 60_000 });
    expect(findLongestWait(traces.slice(0, 1))).toBeNull();
  });

  it('places each turn on the session strip', () => {
    const range = getSessionTimeRange(traces)!;
    const markers = buildTurnMarkers(traces, range);

    expect(markers.map((marker) => marker.turn)).toEqual([1, 2, 3]);
    expect(markers[0].leftPercent).toBe(0);
    expect(markers[0].widthPercent).toBeCloseTo((3 / 70) * 100);
    expect(markers[1].leftPercent).toBeCloseTo((63 / 70) * 100);
    expect(markers[2]).toMatchObject({ status: 'RUNNING', leftPercent: 100, widthPercent: 0 });
  });

  it('labels the strip with seconds, minutes, or days by its length', () => {
    const ticks = (startedAt: string, lastActivityAt: string) =>
      buildAxisTicks({ startedAt, lastActivityAt });

    expect(ticks('2026-12-01T10:00:00.000Z', '2026-12-01T10:09:00.000Z')).toEqual(
      expect.arrayContaining([expect.stringMatching(/^\d{2}:\d{2}:\d{2}$/)])
    );
    expect(ticks('2026-12-01T10:00:00.000Z', '2026-12-01T16:00:00.000Z')[0]).toMatch(
      /^\d{2}:\d{2}$/
    );
    expect(ticks('2026-12-01T10:00:00.000Z', '2026-12-04T10:00:00.000Z')).toHaveLength(4);
    expect(ticks('2026-12-01T10:00:00.000Z', '2026-12-04T10:00:00.000Z')[0]).toMatch(
      /^Dec \d+$/
    );
  });
});
