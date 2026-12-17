import { describe, expect, it } from 'vitest';
import { splitScope, withScope } from './aiScope';

const NOW = new Date('2026-12-18T09:00:00.123Z');

describe('withScope', () => {
  it('tells the time also without a scope, because a search by time needs it', () => {
    expect(withScope('What failed?', {}, NOW)).toBe(
      'What failed?\n\nScope: all traces. The time now is 2026-12-18T09:00:00Z.'
    );
  });

  it('names each rule, and the filter fields of traces and of spans', () => {
    expect(
      withScope('What failed?', { range: '24h', status: 'failed', engine_only: true }, NOW)
    ).toBe(
      'What failed?\n\nScope: only traces that started at or after 2026-12-17T09:00:00Z, ' +
        'have the status failed and are engine runs. The time now is 2026-12-18T09:00:00Z. ' +
        'Filter every search by start_time, status and engine_run_id, and a search for spans ' +
        'by trace_start_time, trace_status and engine_run_id.'
    );
  });
});

describe('splitScope', () => {
  it('finds the scope again, also after a question that names one', () => {
    const question = 'First line\n\nScope: mine';
    const message = withScope(question, { status: 'running' }, NOW);
    expect(splitScope(message)).toEqual({
      question,
      scope: expect.stringMatching(/^Scope: only traces that have the status running\./),
    });
  });

  it('leaves a question without one as it is', () => {
    expect(splitScope('Why?')).toEqual({ question: 'Why?', scope: null });
  });
});
