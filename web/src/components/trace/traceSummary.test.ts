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

  it('counts attempts as same-name siblings', () => {
    const first = createSpan({ name: 'refund.create', parent_span_id: 'root' });
    const spans = [
      first,
      createSpan({ name: 'refund.create', parent_span_id: 'root' }),
      createSpan({ name: 'refund.create', parent_span_id: 'other' }),
      createSpan({ name: 'lookup', parent_span_id: 'root' }),
    ];
    expect(countAttempts(spans, first)).toBe(2);
  });

  it('formats a step start relative to the trace start', () => {
    const span = createSpan({ started_at: '2026-03-14T10:00:01.310Z' });
    expect(formatStartOffset(span, '2026-03-14T10:00:00.000Z')).toBe('+1.31s');
    expect(formatStartOffset(span, '2026-03-14T10:00:01.026Z')).toBe('+284ms');
    expect(formatStartOffset(span, 'not a date')).toBeNull();
  });
});
