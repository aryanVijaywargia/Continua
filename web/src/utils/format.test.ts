import { describe, expect, it } from 'vitest';
import {
  formatBytes,
  formatDateTime,
  formatDerivedDuration,
  formatDuration,
  formatRelativeTime,
  getTraceTiming,
  shortId,
  shownTraceStatus,
} from './format';

describe('formatDuration', () => {
  it.each([
    [212, '212ms'],
    [999.6, '1.00s'],
    [1020, '1.02s'],
    [14_210, '14.21s'],
    [59_996, '1m 00s'],
    [128_000, '2m 08s'],
    [8_040_000, '2h 14m'],
    [3_599_600, '1h 00m'],
    [6 * 86_400_000 + 17 * 60_000, '6d 0h 17m'],
    [519_430_000, '6d 0h 17m'],
  ])('formats %d ms as %s', (ms, expected) => {
    expect(formatDuration(ms)).toBe(expected);
  });

  it.each([null, undefined, -1, Number.NaN])('shows a dash for %s', (ms) => {
    expect(formatDuration(ms)).toBe('—');
  });

  it('marks derived durations under 10 ms as unreliable', () => {
    expect(formatDerivedDuration(4)).toBe('<10ms');
    expect(formatDerivedDuration(1500)).toBe('1.50s');
    expect(formatDerivedDuration(null)).toBe('—');
  });
});

describe('formatDateTime', () => {
  const now = new Date(2026, 11, 11, 15, 0, 0);

  it.each([
    [new Date(2026, 11, 11, 14, 2, 11), 'Today 14:02:11'],
    [new Date(2026, 11, 11, 0, 5, 0), 'Today 00:05:00'],
    [new Date(2026, 11, 10, 9, 12, 40), 'Yesterday 09:12:40'],
    [new Date(2026, 11, 12, 9, 0, 0), 'Tomorrow 09:00:00'],
    [new Date(2026, 11, 1, 8, 30, 5), 'Dec 1 08:30:05'],
    [new Date(2025, 11, 8, 14, 2, 11), 'Dec 8, 2025 14:02:11'],
  ])('formats %s as %s', (date, expected) => {
    expect(formatDateTime(date.toISOString(), now)).toBe(expected);
  });

  it('shows a dash for missing or invalid values', () => {
    expect(formatDateTime(undefined, now)).toBe('—');
    expect(formatDateTime('not a date', now)).toBe('—');
  });
});

describe('formatRelativeTime', () => {
  const now = new Date(2026, 11, 11, 15, 0, 0);
  const before = (ms: number) => new Date(now.getTime() - ms).toISOString();

  it.each([
    [2_000, 'just now'],
    [42_000, '42s ago'],
    [3 * 60_000, '3m ago'],
    [5 * 3_600_000, '5h ago'],
    [6 * 86_400_000, '6d ago'],
    [-18 * 3_600_000, 'in 18h'],
    [10 * 86_400_000, 'Dec 1'],
  ])('formats %d ms before now as %s', (ms, expected) => {
    expect(formatRelativeTime(before(ms), now)).toBe(expected);
  });
});

describe('formatBytes', () => {
  it('formats byte counts across supported units', () => {
    expect(formatBytes(512)).toBe('512 B');
    expect(formatBytes(2048)).toBe('2.0 KB');
    expect(formatBytes(1048576)).toBe('1.0 MB');
    expect(formatBytes(1073741824)).toBe('1.0 GB');
  });
});

describe('getTraceTiming', () => {
  const startedAt = '2026-03-14T10:00:00.000Z';

  it.each([
    ['COMPLETED', '2026-03-14T10:00:02.000Z', { running: false, durationMs: 2000 }],
    ['COMPLETED', undefined, { running: false, durationMs: null }],
    ['FAILED', undefined, { running: false, durationMs: null }],
  ] as const)('reads a %s trace ending at %s', (status, endedAt, expected) => {
    expect(getTraceTiming({ status, started_at: startedAt, ended_at: endedAt })).toEqual(expected);
  });

  it('runs the duration to now only for a running trace without an end', () => {
    const timing = getTraceTiming({ status: 'RUNNING', started_at: startedAt });
    expect(timing.running).toBe(true);
    expect(timing.durationMs).toBeGreaterThan(0);
  });
});

describe('a running trace of an engine v2 run', () => {
  const trace = { status: 'RUNNING', started_at: '2026-03-14T10:00:00.000Z' } as const;

  it('shows that its run waits or is inactive, and not that it is open', () => {
    expect(shownTraceStatus({ ...trace, run_status: 'waiting_gate' })).toBe('waiting_gate');
    expect(shownTraceStatus({ ...trace, run_status: 'inactive' })).toBe('inactive');
    expect(shownTraceStatus({ ...trace, run_status: 'open' })).toBe('RUNNING');
    expect(shownTraceStatus(trace)).toBe('RUNNING');
    expect(shownTraceStatus({ status: 'COMPLETED', run_status: 'inactive' })).toBe('COMPLETED');
  });

  it('has no growing duration while its run is inactive', () => {
    const inactive = { ...trace, run_status: 'inactive' } as const;
    expect(getTraceTiming(inactive)).toEqual({ running: true, durationMs: null });
    const lastActivity = Date.parse('2026-03-14T10:00:03.000Z');
    expect(getTraceTiming(inactive, lastActivity).durationMs).toBe(3000);
  });
});

describe('shortId', () => {
  it.each([
    ['UUIDv4', '123e4567-e89b-42d3-a456-426614174000', '14174000'],
    ['UUIDv7', '01a276da-fbbc-795a-9071-2bf46a533100', '6a533100'],
  ])('shows the last 8 characters of a %s', (_kind, id, expected) => {
    expect(shortId(id)).toBe(expected);
  });

  it('tells apart UUIDv7 IDs that were made in the same minute', () => {
    const first = '01a276da-fbbc-795a-9071-2bf46a533100';
    const second = '01a276da-fbd8-760a-a3ce-1a1637c94708';

    expect(shortId(first)).not.toBe(shortId(second));
  });

  it.each(['run-7', '12345678'])('keeps an ID of 8 characters or fewer: %s', (id) => {
    expect(shortId(id)).toBe(id);
  });

  it.each([null, undefined, ''])('shows a dash for %s', (id) => {
    expect(shortId(id)).toBe('—');
  });
});
