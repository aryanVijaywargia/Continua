import type {
  EngineHistoryEvent,
  EnginePendingActivityItem,
  EnginePendingWork,
  EngineWaitState,
} from '../../api/client';
import { formatRelativeTime } from '../../utils/format';
import {
  ENGINE_RUN_STATUS_FILTER_VALUES,
  type EngineRunStatusFilter,
} from '../../utils/tracesSearchParams';

export type EngineRunsTab = 'all' | EngineRunStatusFilter;

/** How often the runs console refreshes a live run; the public demo does not poll. */
export const ENGINE_RUNS_POLL_MS = 5000;

/** The tab counts are one request per status, so they refresh less often than the list. */
export const ENGINE_RUN_COUNTS_POLL_MS = 30_000;

export const PRIMARY_STATUS_TABS: readonly EngineRunStatusFilter[] = [
  'running',
  'waiting',
  'failed',
  'completed',
  'cancelled',
];

/** Queued, suspended, quarantined, terminated, and continued as new. */
export const RARE_STATUS_TABS: readonly EngineRunStatusFilter[] =
  ENGINE_RUN_STATUS_FILTER_VALUES.filter((status) => !PRIMARY_STATUS_TABS.includes(status));

/**
 * The status tabs: All and the five common statuses always. A rarer status
 * gets a tab only while it has runs or the URL selects it.
 */
export function engineRunsTabs(
  counts: Partial<Record<EngineRunStatusFilter, number>>,
  selected: EngineRunStatusFilter | undefined
): EngineRunsTab[] {
  const rare = RARE_STATUS_TABS.filter(
    (status) => status === selected || (counts[status] ?? 0) > 0
  );
  return ['all', ...PRIMARY_STATUS_TABS, ...rare];
}

/**
 * Whether some runs have a rarer status: the All count is more than the
 * common statuses add up to. Unknown while any of those counts is missing.
 */
export function hasRareStatusRuns(counts: Partial<Record<EngineRunsTab, number>>): boolean {
  const all = counts.all;
  const common = PRIMARY_STATUS_TABS.map((status) => counts[status]);
  if (all === undefined || common.some((count) => count === undefined)) {
    return false;
  }
  return all > common.reduce<number>((sum, count) => sum + (count ?? 0), 0);
}

export function plural(count: number, one: string, many: string): string {
  return `${count} ${count === 1 ? one : many}`;
}

/** "none", "1 activity", "2 activities, 1 inbox item". */
export function formatPendingWork(pending: EnginePendingWork | undefined): {
  label: string;
  none: boolean;
  title: string;
} {
  const activities = pending?.pending_activity_tasks ?? 0;
  const inbox = pending?.pending_inbox_items ?? 0;
  const parts = [
    activities > 0 ? plural(activities, 'activity', 'activities') : null,
    inbox > 0 ? plural(inbox, 'inbox item', 'inbox items') : null,
  ].filter((part): part is string => part !== null);
  return {
    label: parts.length > 0 ? parts.join(', ') : 'none',
    none: parts.length === 0,
    title: `${plural(activities, 'pending activity task', 'pending activity tasks')}, ${plural(
      inbox,
      'pending inbox item',
      'pending inbox items'
    )}`,
  };
}

export type EngineHistoryTone = 'default' | 'warn' | 'err';

export interface EngineHistoryLine {
  /** The event type in words: "activity scheduled". */
  label: string;
  /** What the event is about: an activity type, timer key, error code. */
  detail?: string;
  tone: EngineHistoryTone;
}

const FAILURE_EVENTS = new Set([
  'workflow.failed',
  'workflow.terminated',
  'workflow.replay_mismatch',
  'activity.failed',
  'child_workflow.failed',
  'child_workflow.wait_failed',
]);

const WARNING_EVENTS = new Set(['activity.retry_scheduled', 'cancel.requested', 'wait.cancelled']);

function payloadText(event: EngineHistoryEvent, key: string): string | undefined {
  const value = event.payload?.[key];
  return typeof value === 'string' || typeof value === 'number' ? String(value) : undefined;
}

function joinDetail(...parts: Array<string | undefined>): string | undefined {
  const present = parts.filter((part): part is string => Boolean(part));
  return present.length > 0 ? present.join(' · ') : undefined;
}

function historyEventDetail(event: EngineHistoryEvent): string | undefined {
  const errorCode = payloadText(event, 'error_code');
  switch (event.event_type) {
    case 'activity.retry_scheduled': {
      const attempt = payloadText(event, 'failed_attempt');
      return joinDetail(
        payloadText(event, 'activity_type') ?? payloadText(event, 'activity_key'),
        attempt ? `attempt ${attempt} failed` : undefined,
        errorCode
      );
    }
    case 'wait.cancelled':
      return joinDetail(payloadText(event, 'kind'), payloadText(event, 'key'));
    case 'workflow.version_marker': {
      const changeId = payloadText(event, 'change_id');
      const version = payloadText(event, 'version');
      return changeId && version ? `${changeId} → v${version}` : undefined;
    }
    case 'workflow.replay_mismatch':
      return payloadText(event, 'detail');
    default:
      return joinDetail(
        payloadText(event, 'activity_type') ??
          payloadText(event, 'activity_key') ??
          payloadText(event, 'timer_key') ??
          payloadText(event, 'signal_name') ??
          payloadText(event, 'child_key'),
        errorCode
      );
  }
}

/** "activity.retry_scheduled" with its payload → "activity retry scheduled", "reserve_stock · attempt 1 failed". */
export function describeEngineHistoryEvent(event: EngineHistoryEvent): EngineHistoryLine {
  return {
    label: event.event_type.replace('.', ' ').replace(/_/g, ' '),
    detail: historyEventDetail(event),
    tone: FAILURE_EVENTS.has(event.event_type)
      ? 'err'
      : WARNING_EVENTS.has(event.event_type)
        ? 'warn'
        : 'default',
  };
}

const WAIT_START_EVENTS: Record<string, { eventType: string; payloadKey: string; waitKey: string }> = {
  activity: { eventType: 'activity.scheduled', payloadKey: 'activity_key', waitKey: 'activity_key' },
  timer: { eventType: 'timer.scheduled', payloadKey: 'timer_key', waitKey: 'timer_key' },
  child_workflow: {
    eventType: 'child_workflow.scheduled',
    payloadKey: 'child_key',
    waitKey: 'child_key',
  },
};

/**
 * When the run started waiting. An activity, timer, or child wait starts
 * with the event that scheduled it. A signal wait records no event, so the
 * run has waited at least since its last event; that needs the whole
 * history (`complete`).
 */
export function findWaitStart(
  events: readonly EngineHistoryEvent[],
  waitState: EngineWaitState,
  complete: boolean
): string | undefined {
  const start = WAIT_START_EVENTS[waitState.kind ?? ''];
  if (start) {
    const key = waitState[start.waitKey];
    return events
      .filter(
        (event) => event.event_type === start.eventType && event.payload?.[start.payloadKey] === key
      )
      .at(-1)?.created_at;
  }
  if (waitState.kind === 'signal' && complete) {
    return events.at(-1)?.created_at;
  }
  return undefined;
}

/**
 * The state of the activity task a run waits on. The engine counts an
 * attempt when a worker claims the task, so a queued task with attempts
 * has failed that many times and waits for its retry.
 */
export function describePendingActivity(
  item: EnginePendingActivityItem,
  now: Date = new Date()
): string {
  const attempts = item.attempt_count;
  const availableAt = new Date(item.available_at);
  const later = availableAt.getTime() > now.getTime();
  if (item.status === 'claimed') {
    return `Attempt ${attempts} is running${item.claimed_by ? ` on ${item.claimed_by}` : ''}.`;
  }
  if (item.status !== 'queued') {
    return `The task is ${item.status}.`;
  }
  const next = later
    ? `starts ${formatRelativeTime(availableAt, now)}`
    : 'waits for a worker';
  return attempts > 0
    ? `Attempt ${attempts} failed. Attempt ${attempts + 1} ${next}.`
    : `The first attempt ${next}.`;
}
