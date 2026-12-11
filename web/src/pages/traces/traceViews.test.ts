import { describe, expect, it } from 'vitest';
import { parseTracesParams } from '../../utils/tracesSearchParams';
import { activeTraceView, clearViewFilters, viewFilters } from './traceViews';

describe('traceViews', () => {
  it('finds the view whose preset matches status and minimum duration exactly', () => {
    expect(activeTraceView({})).toBe('all');
    expect(activeTraceView({ status: 'failed' })).toBe('failed');
    expect(activeTraceView({ status: 'running' })).toBe('running');
    expect(activeTraceView({ min_duration_ms: 10_000 })).toBe('slow');
    expect(activeTraceView({ status: 'completed' })).toBeUndefined();
    expect(activeTraceView({ status: 'failed', min_duration_ms: 10_000 })).toBeUndefined();
  });

  it('sets both preset keys so switching views clears the previous preset', () => {
    expect(viewFilters('slow')).toEqual({ status: undefined, min_duration_ms: 10_000 });
    expect(viewFilters('failed')).toEqual({ status: 'failed', min_duration_ms: undefined });
  });

  it('clears only the view preset from the filters', () => {
    const filters = parseTracesParams(
      new URLSearchParams({ status: 'failed', min_duration_ms: '500', q: 'checkout', offset: '20' })
    );

    expect(clearViewFilters(filters)).toMatchObject({
      status: undefined,
      min_duration_ms: undefined,
      q: 'checkout',
      offset: 20,
    });
  });
});
