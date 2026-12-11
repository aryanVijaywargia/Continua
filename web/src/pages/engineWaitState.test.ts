import { describe, expect, it } from 'vitest';
import { describeEngineWaitState, summarizeEngineWait } from './engineWaitState';

describe('describeEngineWaitState', () => {
  it('describes replay mismatch waits with expected and actual event detail', () => {
    const summary = describeEngineWaitState({
      kind: 'replay_mismatch',
      expected_type: 'activity_scheduled',
      expected_key: 'charge-card',
      actual_type: 'timer_started',
      actual_key: 'timeout',
      detail: 'replay produced a different next event',
    });

    expect(summary?.heading).toBe('Replay mismatch');
    expect(summary?.detail).toContain('activity_scheduled');
    expect(summary?.detail).toContain('timer_started');
    expect(summary?.heading).not.toBe('Waiting on engine state');
  });

  it('describes engine invariant waits', () => {
    const summary = describeEngineWaitState({
      kind: 'engine_invariant',
      detail: 'sequence gap detected',
    });

    expect(summary?.heading).toBe('Engine invariant');
    expect(summary?.detail).toContain('sequence gap detected');
  });

  it('keeps the generic engine-state fallback for unknown kinds', () => {
    const summary = describeEngineWaitState({ kind: 'mystery' });

    expect(summary).toEqual({
      heading: 'Waiting on engine state',
      detail: 'mystery',
    });
  });
});

describe('summarizeEngineWait', () => {
  const now = new Date(2026, 11, 11, 12, 0, 0);

  it('names what a signal, activity, or child workflow wait is for', () => {
    expect(summarizeEngineWait({ kind: 'signal', signal_name: 'payment.captured' }, now)).toEqual({
      text: 'signal payment.captured',
      failed: false,
    });
    expect(
      summarizeEngineWait(
        { kind: 'activity', activity_type: 'reserve_stock', activity_key: 'reserve-1' },
        now
      )?.text
    ).toBe('activity reserve_stock');
    expect(summarizeEngineWait({ kind: 'activity', activity_key: 'reserve-1' }, now)?.text).toBe(
      'activity reserve-1'
    );
    expect(
      summarizeEngineWait({ kind: 'child_workflow', child_key: 'provision_workspace' }, now)?.text
    ).toBe('child provision_workspace');
  });

  it('gives a timer its local due time and how far off it is', () => {
    const dueAt = new Date(2026, 11, 11, 13, 30, 0).toISOString();

    expect(summarizeEngineWait({ kind: 'timer', timer_key: 'reminder', due_at: dueAt }, now)).toEqual({
      text: 'timer until Today 13:30:00',
      suffix: 'in 1h',
      failed: false,
    });
    expect(summarizeEngineWait({ kind: 'timer', timer_key: 'reminder' }, now)?.text).toBe(
      'timer reminder'
    );
  });

  it('marks quarantine waits as failed and keeps their detail', () => {
    const line = summarizeEngineWait({ kind: 'engine_invariant', detail: 'sequence gap detected' }, now);

    expect(line).toEqual({ text: 'Engine invariant: sequence gap detected', failed: true });
  });

  it('returns null when the run waits on nothing', () => {
    expect(summarizeEngineWait(undefined, now)).toBeNull();
    expect(summarizeEngineWait({}, now)).toBeNull();
  });
});
