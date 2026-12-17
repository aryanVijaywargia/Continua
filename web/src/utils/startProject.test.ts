import { describe, expect, it } from 'vitest';
import { pickStartProject } from './startProject';

describe('pickStartProject', () => {
  const project = (name: string, lastTraceAt?: string) => ({
    id: name,
    name,
    created_at: '2026-03-14T10:00:00.000Z',
    updated_at: '2026-03-14T10:00:00.000Z',
    ...(lastTraceAt ? { last_trace_at: lastTraceAt } : {}),
  });

  it('picks the project with the newest trace', () => {
    const picked = pickStartProject([
      project('default'),
      project('older', '2026-03-01T10:00:00Z'),
      project('newer', '2026-03-02T10:00:00Z'),
    ]);
    expect(picked?.name).toBe('newer');
  });

  it('does not count the traces of the AI runs', () => {
    const picked = pickStartProject([
      project('continua-ai', '2026-03-03T10:00:00Z'),
      project('mine', '2026-03-02T10:00:00Z'),
    ]);
    expect(picked?.name).toBe('mine');
  });

  it('keeps default when no project has a trace', () => {
    expect(pickStartProject([project('demo'), project('default')])?.name).toBe('default');
  });

  it('falls back to the first project when there is no default', () => {
    expect(pickStartProject([project('a'), project('b')])?.name).toBe('a');
    expect(pickStartProject([])).toBeUndefined();
  });
});
