import { beforeEach, describe, expect, it } from 'vitest';
import { createSpan, resetTestEntityCounter } from '../../test/traceFixtures';
import {
  countAttempts,
  formatModelUsage,
  formatStartOffset,
  getStepPosition,
  summarizeModels,
} from './traceSummary';

beforeEach(() => {
  resetTestEntityCounter();
});

describe('traceSummary', () => {
  it('summarizes models by use count', () => {
    const spans = [
      createSpan({ model: 'haiku' }),
      createSpan({ model: 'sonnet' }),
      createSpan({ model: 'sonnet' }),
      createSpan({}),
    ];
    const models = summarizeModels(spans);
    expect(models).toEqual([
      { model: 'sonnet', count: 2 },
      { model: 'haiku', count: 1 },
    ]);
    expect(formatModelUsage(models)).toBe('sonnet ×2 · haiku');
  });

  it('numbers a step by start time', () => {
    const spans = [
      createSpan({ span_id: 'late', started_at: '2026-03-14T10:00:05.000Z' }),
      createSpan({ span_id: 'early', started_at: '2026-03-14T10:00:01.000Z' }),
      createSpan({ span_id: 'middle', started_at: '2026-03-14T10:00:03.000Z' }),
    ];
    expect(getStepPosition(spans, 'middle')).toEqual({ step: 2, total: 3 });
    expect(getStepPosition(spans, 'late')).toEqual({ step: 3, total: 3 });
    expect(getStepPosition(spans, 'missing')).toBeNull();
  });

  it('counts back-to-back same-name siblings after a failure as attempts', () => {
    const at = (second: number) => `2026-03-14T10:00:0${second}.000Z`;
    const first = createSpan({ name: 'refund.create', parent_span_id: 'root', status: 'FAILED', started_at: at(1) });
    const second = createSpan({ name: 'refund.create', parent_span_id: 'root', status: 'FAILED', started_at: at(2) });
    const spans = [
      createSpan({ name: 'lookup', parent_span_id: 'root', started_at: at(0) }),
      second,
      first,
      createSpan({ name: 'refund.create', parent_span_id: 'root', status: 'COMPLETED', started_at: at(3) }),
      createSpan({ name: 'refund.create', parent_span_id: 'other', status: 'FAILED', started_at: at(1) }),
      createSpan({ name: 'notify', parent_span_id: 'root', started_at: at(4) }),
    ];
    expect(countAttempts(spans, first)).toBe(3);
    expect(countAttempts(spans, second)).toBe(3);
  });

  it('does not count distinct same-name steps as attempts', () => {
    const at = (second: number) => `2026-03-14T10:00:0${second}.000Z`;
    const failedTurn = createSpan({ name: 'llm.call', parent_span_id: 'root', status: 'FAILED', started_at: at(5) });
    const afterOtherStep = createSpan({ name: 'send', parent_span_id: 'root', status: 'FAILED', started_at: at(8) });
    const spans = [
      createSpan({ name: 'llm.call', parent_span_id: 'root', started_at: at(1) }),
      createSpan({ name: 'tool.search', parent_span_id: 'root', started_at: at(2) }),
      createSpan({ name: 'llm.call', parent_span_id: 'root', started_at: at(3) }),
      createSpan({ name: 'llm.call', parent_span_id: 'root', started_at: at(4) }),
      failedTurn,
      createSpan({ name: 'send', parent_span_id: 'root', status: 'FAILED', started_at: at(6) }),
      createSpan({ name: 'lookup', parent_span_id: 'root', started_at: at(7) }),
      afterOtherStep,
    ];
    expect(countAttempts(spans, failedTurn)).toBe(1);
    expect(countAttempts(spans, afterOtherStep)).toBe(1);
  });

  it('formats a step start relative to the trace start', () => {
    const span = createSpan({ started_at: '2026-03-14T10:00:01.310Z' });
    expect(formatStartOffset(span, '2026-03-14T10:00:00.000Z')).toBe('+1.31s');
    expect(formatStartOffset(span, '2026-03-14T10:00:01.026Z')).toBe('+284ms');
    expect(formatStartOffset(span, 'not a date')).toBeNull();
  });
});
