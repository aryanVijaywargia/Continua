import { type EngineWaitState } from '../api/client';
import { formatDateTime, formatRelativeTime } from '../utils/format';

export interface EngineWaitStateSummary {
  heading: string;
  detail: string;
}

export function describeEngineWaitState(
  waitState?: EngineWaitState | null
): EngineWaitStateSummary | null {
  if (!waitState?.kind) {
    return null;
  }

  switch (waitState.kind) {
    case 'activity':
      return {
        heading: 'Waiting on activity',
        detail: waitState.activity_type
          ? `${waitState.activity_type}${waitState.activity_key ? ` · ${waitState.activity_key}` : ''}`
          : (waitState.activity_key ?? 'Activity work'),
      };
    case 'timer':
      return {
        heading: 'Waiting on timer',
        detail: waitState.due_at
          ? `Scheduled for ${formatDateTime(waitState.due_at)}`
          : (waitState.timer_key ?? 'Timer wait'),
      };
    case 'signal':
      return {
        heading: 'Waiting on signal',
        detail: waitState.signal_name ?? 'Signal receipt',
      };
    case 'child_workflow':
      return {
        heading: 'Waiting on child workflow',
        detail: waitState.child_key ?? 'Child workflow completion',
      };
    case 'replay_mismatch': {
      const expectedType =
        typeof waitState.expected_type === 'string' ? waitState.expected_type : null;
      const expectedKey =
        typeof waitState.expected_key === 'string' ? waitState.expected_key : null;
      const actualType =
        typeof waitState.actual_type === 'string' ? waitState.actual_type : null;
      const actualKey =
        typeof waitState.actual_key === 'string' ? waitState.actual_key : null;
      const detail = typeof waitState.detail === 'string' ? waitState.detail : null;

      return {
        heading: 'Replay mismatch',
        detail:
          expectedType && expectedKey && actualType && actualKey
            ? `expected ${expectedType} · ${expectedKey}, got ${actualType} · ${actualKey}`
            : (detail ?? 'Replay produced a different event'),
      };
    }
    case 'engine_invariant':
      return {
        heading: 'Engine invariant',
        detail:
          typeof waitState.detail === 'string'
            ? waitState.detail
            : 'Engine state invariant failed',
      };
    default:
      return {
        heading: 'Waiting on engine state',
        detail: waitState.kind,
      };
  }
}

export interface EngineWaitLine {
  /** "signal payment.captured", "timer until Today 09:00:00". */
  text: string;
  /** How far off a timer's due time is: "in 18h". */
  suffix?: string;
  /** A quarantine wait: replay mismatch or engine invariant. */
  failed: boolean;
}

const WAIT_KIND_WORDS: Record<string, string> = {
  activity: 'activity',
  child_workflow: 'child',
  signal: 'signal',
  timer: 'timer',
};

/** Quarantine waits stop the run until someone repairs or resumes it. */
export function isQuarantineWait(waitState: EngineWaitState): boolean {
  return waitState.kind === 'replay_mismatch' || waitState.kind === 'engine_invariant';
}

/** What the run waits on: the signal name, activity type, timer key, or child key. */
export function engineWaitTargetName(waitState: EngineWaitState): string | undefined {
  switch (waitState.kind) {
    case 'signal':
      return waitState.signal_name;
    case 'activity':
      return waitState.activity_type ?? waitState.activity_key;
    case 'timer':
      return waitState.timer_key;
    case 'child_workflow':
      return waitState.child_key;
    default:
      return undefined;
  }
}

/** One line for a run row: "signal payment.captured", "timer until Today 09:00:00 · in 18h". */
export function summarizeEngineWait(
  waitState?: EngineWaitState | null,
  now: Date = new Date()
): EngineWaitLine | null {
  const summary = describeEngineWaitState(waitState);
  if (!waitState || !summary) {
    return null;
  }
  if (waitState.kind === 'timer' && waitState.due_at) {
    return {
      text: `timer until ${formatDateTime(waitState.due_at, now)}`,
      suffix: formatRelativeTime(waitState.due_at, now),
      failed: false,
    };
  }
  const word = WAIT_KIND_WORDS[waitState.kind ?? ''];
  if (word) {
    const name = engineWaitTargetName(waitState);
    return { text: name ? `${word} ${name}` : word, failed: false };
  }
  return { text: `${summary.heading}: ${summary.detail}`, failed: isQuarantineWait(waitState) };
}
