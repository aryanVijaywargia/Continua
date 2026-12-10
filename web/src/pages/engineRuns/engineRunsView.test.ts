import { describe, expect, it } from 'vitest';
import type { EngineHistoryEvent, EnginePendingActivityItem } from '../../api/client';
import {
  describeEngineHistoryEvent,
  describePendingActivity,
  engineRunsTabs,
  findWaitStart,
  formatPendingWork,
  hasRareStatusRuns,
} from './engineRunsView';

function historyEvent(
  sequence: number,
  eventType: string,
  createdAt: string,
  payload?: Record<string, unknown>
): EngineHistoryEvent {
  return { id: sequence, sequence_no: sequence, event_type: eventType, created_at: createdAt, payload };
}

describe('engineRunsTabs', () => {
  it('always lists All and the five common statuses in design order', () => {
    expect(engineRunsTabs({}, undefined)).toEqual([
      'all',
      'running',
      'waiting',
      'failed',
      'completed',
      'cancelled',
    ]);
  });

  it('adds a rarer status while it has runs or the URL selects it', () => {
    expect(engineRunsTabs({ quarantined: 2, queued: 0 }, 'terminated')).toEqual([
      'all',
      'running',
      'waiting',
      'failed',
      'completed',
      'cancelled',
      'quarantined',
      'terminated',
    ]);
  });
});

describe('hasRareStatusRuns', () => {
  const common = { running: 2, waiting: 1, failed: 0, completed: 3, cancelled: 1 };

  it('is true only when All counts more runs than the common statuses', () => {
    expect(hasRareStatusRuns({ all: 7, ...common })).toBe(false);
    expect(hasRareStatusRuns({ all: 9, ...common })).toBe(true);
  });

  it('is false while any count it needs is missing', () => {
    expect(hasRareStatusRuns(common)).toBe(false);
    expect(hasRareStatusRuns({ ...common, all: 9, failed: undefined })).toBe(false);
  });
});

describe('formatPendingWork', () => {
  it('reads "none" when nothing is pending', () => {
    expect(formatPendingWork(undefined).label).toBe('none');
    expect(formatPendingWork({ pending_activity_tasks: 0, pending_inbox_items: 0 })).toEqual({
      label: 'none',
      none: true,
      title: '0 pending activity tasks, 0 pending inbox items',
    });
  });

  it('counts activities and inbox items with singular and plural nouns', () => {
    expect(formatPendingWork({ pending_activity_tasks: 1, pending_inbox_items: 0 }).label).toBe(
      '1 activity'
    );
    expect(formatPendingWork({ pending_activity_tasks: 2, pending_inbox_items: 1 })).toEqual({
      label: '2 activities, 1 inbox item',
      none: false,
      title: '2 pending activity tasks, 1 pending inbox item',
    });
  });
});

describe('describeEngineHistoryEvent', () => {
  it('turns the event type into words and names its subject', () => {
    expect(
      describeEngineHistoryEvent(
        historyEvent(2, 'activity.scheduled', '2026-12-11T10:00:00Z', {
          activity_key: 'validate-1',
          activity_type: 'validate_order',
        })
      )
    ).toEqual({ label: 'activity scheduled', detail: 'validate_order', tone: 'default' });
    expect(
      describeEngineHistoryEvent(historyEvent(1, 'workflow.started', '2026-12-11T10:00:00Z'))
    ).toEqual({ label: 'workflow started', detail: undefined, tone: 'default' });
    expect(
      describeEngineHistoryEvent(
        historyEvent(8, 'child_workflow.completed', '2026-12-11T10:00:00Z', { child_key: 'provision' })
      )
    ).toMatchObject({ label: 'child workflow completed', detail: 'provision' });
  });

  it('marks failures as errors with their code and retries as warnings', () => {
    expect(
      describeEngineHistoryEvent(
        historyEvent(5, 'activity.failed', '2026-12-11T10:00:00Z', {
          activity_type: 'reserve_stock',
          error_code: 'timeout',
        })
      )
    ).toEqual({ label: 'activity failed', detail: 'reserve_stock · timeout', tone: 'err' });
    expect(
      describeEngineHistoryEvent(
        historyEvent(6, 'activity.retry_scheduled', '2026-12-11T10:00:00Z', {
          activity_type: 'reserve_stock',
          failed_attempt: 1,
          error_code: 'timeout',
        })
      )
    ).toEqual({
      label: 'activity retry scheduled',
      detail: 'reserve_stock · attempt 1 failed · timeout',
      tone: 'warn',
    });
  });

  it('summarises version markers', () => {
    expect(
      describeEngineHistoryEvent(
        historyEvent(3, 'workflow.version_marker', '2026-12-11T10:00:00Z', {
          change_id: 'new-pricing',
          version: 2,
        })
      ).detail
    ).toBe('new-pricing → v2');
  });
});

describe('findWaitStart', () => {
  const events = [
    historyEvent(1, 'workflow.started', '2026-12-11T10:00:00.000Z'),
    historyEvent(2, 'timer.scheduled', '2026-12-11T10:00:01.000Z', { timer_key: 'cool-off' }),
    historyEvent(3, 'timer.fired', '2026-12-11T10:00:06.000Z', { timer_key: 'cool-off' }),
    historyEvent(4, 'activity.scheduled', '2026-12-11T10:00:06.500Z', {
      activity_key: 'charge-1',
      activity_type: 'charge',
    }),
    historyEvent(5, 'signal.received', '2026-12-11T10:00:09.000Z', { signal_name: 'note' }),
  ];

  it('uses the event that scheduled an activity, timer, or child workflow', () => {
    expect(findWaitStart(events, { kind: 'activity', activity_key: 'charge-1' }, false)).toBe(
      '2026-12-11T10:00:06.500Z'
    );
    expect(findWaitStart(events, { kind: 'timer', timer_key: 'cool-off' }, true)).toBe(
      '2026-12-11T10:00:01.000Z'
    );
    expect(findWaitStart(events, { kind: 'child_workflow', child_key: 'missing' }, true)).toBe(
      undefined
    );
  });

  it('uses the last event for a signal wait only when the history is complete', () => {
    expect(findWaitStart(events, { kind: 'signal', signal_name: 'approve' }, true)).toBe(
      '2026-12-11T10:00:09.000Z'
    );
    expect(findWaitStart(events, { kind: 'signal', signal_name: 'approve' }, false)).toBe(undefined);
  });
});

describe('describePendingActivity', () => {
  const now = new Date('2026-12-11T10:00:00.000Z');
  const task: EnginePendingActivityItem = {
    task_id: 'task-1',
    activity_key: 'refund-1',
    activity_type: 'stripe.refund',
    status: 'queued',
    available_at: '2026-12-11T10:00:28.000Z',
    attempt_count: 3,
    execution_target: 'local',
  };

  it('names the failed attempt and when the retry starts', () => {
    expect(describePendingActivity(task, now)).toBe('Attempt 3 failed. Attempt 4 starts in 28s.');
    expect(
      describePendingActivity({ ...task, available_at: '2026-12-11T09:59:00.000Z' }, now)
    ).toBe('Attempt 3 failed. Attempt 4 waits for a worker.');
  });

  it('describes a first attempt and a claimed attempt', () => {
    expect(describePendingActivity({ ...task, attempt_count: 0 }, now)).toBe(
      'The first attempt starts in 28s.'
    );
    expect(
      describePendingActivity({ ...task, status: 'claimed', claimed_by: 'worker-a' }, now)
    ).toBe('Attempt 3 is running on worker-a.');
  });
});
