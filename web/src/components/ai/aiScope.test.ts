import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { scopeFilters, splitScope, withScope } from './aiScope';

const NOW = new Date('2026-12-17T20:00:00.123Z');

beforeEach(() => vi.stubEnv('TZ', 'Europe/Berlin'));
afterEach(() => vi.unstubAllEnvs());

describe('withScope', () => {
  it('tells the time of the user also without a scope', () => {
    expect(withScope('What failed today?', {}, NOW)).toBe(
      'What failed today?\n\nScope: all traces. The time now is 2026-12-17T21:00:00+01:00 (Europe/Berlin).'
    );
  });

  it('keeps the sign of an offset behind UTC', () => {
    vi.stubEnv('TZ', 'America/St_Johns');
    expect(withScope('Why?', {}, NOW)).toContain('2026-12-17T16:30:00-03:30 (America/St_Johns)');
  });

  it('names each filter of the run, with a fixed time for a rolling range', () => {
    const filters = scopeFilters({ range: '24h', status: 'failed', engine_only: true }, NOW);
    expect(filters).toEqual({
      start_time_from: '2026-12-16T21:00:00+01:00',
      status: 'failed',
      engine_only: true,
    });
    expect(withScope('What failed?', filters, NOW)).toBe(
      'What failed?\n\nScope: only traces that started at or after 2026-12-16T21:00:00+01:00, ' +
        'have the status failed and are engine runs. Searches and counts find no other traces. ' +
        'The time now is 2026-12-17T21:00:00+01:00 (Europe/Berlin).'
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
