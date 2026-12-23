/**
 * Formatting utilities.
 */

import type { Trace } from '../api/client';

const MINUTE_SECONDS = 60;
const HOUR_SECONDS = 3600;
const DAY_SECONDS = 86_400;

function pad2(value: number): string {
  return String(value).padStart(2, '0');
}

/**
 * Format a duration in milliseconds: "212ms", "14.21s", "2m 08s",
 * "2h 14m", "6d 0h 17m".
 */
export function formatDuration(ms: number | undefined | null): string {
  if (ms == null || !Number.isFinite(ms) || ms < 0) return '—';
  if (Math.round(ms) < 1000) return `${Math.round(ms)}ms`;
  const hundredths = Math.round(ms / 10);
  if (hundredths < 6000) return `${(hundredths / 100).toFixed(2)}s`;
  const totalSeconds = Math.round(ms / 1000);
  if (totalSeconds < HOUR_SECONDS) {
    return `${Math.floor(totalSeconds / MINUTE_SECONDS)}m ${pad2(totalSeconds % MINUTE_SECONDS)}s`;
  }
  const totalMinutes = Math.floor(totalSeconds / MINUTE_SECONDS);
  const minutes = pad2(totalMinutes % 60);
  if (totalSeconds < DAY_SECONDS) {
    return `${Math.floor(totalMinutes / 60)}h ${minutes}m`;
  }
  const days = Math.floor(totalMinutes / 1440);
  const hours = Math.floor((totalMinutes % 1440) / 60);
  return `${days}d ${hours}h ${minutes}m`;
}

/**
 * Format a token count with K/M suffix.
 */
export function formatTokens(count: number | undefined | null): string {
  if (count === undefined || count === null) return '-';
  if (count < 1000) return count.toString();
  if (count < 1000000) return `${(count / 1000).toFixed(1)}K`;
  return `${(count / 1000000).toFixed(1)}M`;
}

/**
 * Format a cost in USD.
 */
export function formatCost(amount: number | undefined | null): string {
  if (amount === undefined || amount === null) return '-';
  if (amount < 0.01) return `$${amount.toFixed(4)}`;
  return `$${amount.toFixed(2)}`;
}

/**
 * Format a byte count using binary units.
 */
export function formatBytes(bytes: number | undefined | null): string {
  if (bytes === undefined || bytes === null) return '-';
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 ** 2) return `${(bytes / 1024).toFixed(1)} KB`;
  if (bytes < 1024 ** 3) return `${(bytes / 1024 ** 2).toFixed(1)} MB`;
  return `${(bytes / 1024 ** 3).toFixed(1)} GB`;
}

function parseDate(value: string | Date | undefined | null): Date | null {
  if (!value) return null;
  const date = value instanceof Date ? value : new Date(value);
  return Number.isNaN(date.getTime()) ? null : date;
}

function startOfLocalDay(date: Date): number {
  return new Date(date.getFullYear(), date.getMonth(), date.getDate()).getTime();
}

function formatCalendarDay(date: Date, now: Date): string {
  return date.toLocaleDateString('en-US', {
    month: 'short',
    day: 'numeric',
    year: date.getFullYear() === now.getFullYear() ? undefined : 'numeric',
  });
}

/**
 * The one local date-time format for timestamps: "Today 14:02:11",
 * "Yesterday 09:12:40", "Dec 8 14:02:11", "Dec 8, 2025 14:02:11".
 * Pair it with formatTimestamp for the UTC ISO value in a title tooltip
 * (components/ui/DateTime does both).
 */
export function formatDateTime(
  value: string | Date | undefined | null,
  now: Date = new Date()
): string {
  const date = parseDate(value);
  if (!date) return '—';
  const time = date.toLocaleTimeString('en-US', {
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
    hourCycle: 'h23',
  });
  const dayOffset = Math.round((startOfLocalDay(now) - startOfLocalDay(date)) / 86_400_000);
  const day =
    dayOffset === 0
      ? 'Today'
      : dayOffset === 1
        ? 'Yesterday'
        : dayOffset === -1
          ? 'Tomorrow'
          : formatCalendarDay(date, now);
  return `${day} ${time}`;
}

/**
 * Format a time relative to now: "just now", "42s ago", "3m ago", "5h ago",
 * "6d ago", "in 18h". Older than a week shows the calendar day.
 */
export function formatRelativeTime(
  value: string | Date | undefined | null,
  now: Date = new Date()
): string {
  const date = parseDate(value);
  if (!date) return '—';
  const diffSec = Math.round((now.getTime() - date.getTime()) / 1000);
  const absSec = Math.abs(diffSec);
  if (absSec < 5) return 'just now';
  if (absSec >= 7 * DAY_SECONDS) return formatCalendarDay(date, now);
  const amount =
    absSec < MINUTE_SECONDS
      ? `${absSec}s`
      : absSec < HOUR_SECONDS
        ? `${Math.floor(absSec / MINUTE_SECONDS)}m`
        : absSec < DAY_SECONDS
          ? `${Math.floor(absSec / HOUR_SECONDS)}h`
          : `${Math.floor(absSec / DAY_SECONDS)}d`;
  return diffSec > 0 ? `${amount} ago` : `in ${amount}`;
}

/**
 * Format a timestamp as its UTC ISO string, for title tooltips and exports.
 */
export function formatTimestamp(dateStr: string | undefined | null): string {
  const date = parseDate(dateStr);
  return date ? date.toISOString() : '—';
}

/**
 * Calculate duration from start and end times. Without an end time the
 * duration runs to `nowMs`.
 */
export function calculateDuration(
  startedAt: string | undefined,
  endedAt: string | undefined | null,
  nowMs = Date.now()
): number | null {
  if (!startedAt) return null;
  const start = new Date(startedAt).getTime();
  const end = endedAt ? new Date(endedAt).getTime() : nowMs;
  return end - start;
}

/** Whether a trace is still running, and its derived duration. */
export interface TraceTiming {
  running: boolean;
  durationMs: number | null;
}

/** Shown for a trace recorded without a name; ingest accepts one. */
export const UNNAMED_TRACE_LABEL = 'Unnamed trace';

/** Shown for a step without a usable name; ingest accepts a name of only white space. */
export const UNNAMED_STEP_LABEL = 'Unnamed step';

/**
 * A recorded name without its outer white space, or null when the name is
 * missing, empty, or only white space.
 */
export function recordedName(name: string | null | undefined): string | null {
  return name?.trim() || null;
}

/** The text that stands for a trace: its name, else UNNAMED_TRACE_LABEL. */
export function traceLabel(name: string | null | undefined): string {
  return recordedName(name) ?? UNNAMED_TRACE_LABEL;
}

/** The text that stands for a step: its name, else UNNAMED_STEP_LABEL. */
export function stepLabel(name: string | null | undefined): string {
  return recordedName(name) ?? UNNAMED_STEP_LABEL;
}

/** Shown for a session without a usable name or external ID; ingest accepts an ID of only white space. */
export const UNNAMED_SESSION_LABEL = 'Unnamed session';

/**
 * The text that stands for a session: its name, else its external ID, else
 * UNNAMED_SESSION_LABEL. Display only: links and queries keep the recorded ID.
 */
export function sessionLabel(
  name: string | null | undefined,
  externalId: string | null | undefined
): string {
  return recordedName(name) ?? recordedName(externalId) ?? UNNAMED_SESSION_LABEL;
}

/** Tooltip for a terminal trace whose duration is unknown. */
export const UNAVAILABLE_DURATION_TITLE = 'No end time recorded, so the duration is unavailable.';

/**
 * The status that a pill shows for a trace. A running trace of an engine v2 run shows that its run
 * waits for a decision, or that no agent is connected to it.
 */
export function shownTraceStatus(trace: Pick<Trace, 'status' | 'run_status'>): string {
  const { status, run_status: runStatus } = trace;
  return status === 'RUNNING' && (runStatus === 'waiting_gate' || runStatus === 'inactive')
    ? runStatus
    : status;
}

/**
 * Status decides whether a missing end time means "still running". A RUNNING
 * trace without an end runs its duration to `nowMs` (default: now); a terminal
 * trace without an end has no known duration, and neither has one whose run is
 * inactive, unless `nowMs` says when it was last active.
 */
export function getTraceTiming(
  trace: Pick<Trace, 'status' | 'started_at' | 'ended_at' | 'run_status'>,
  nowMs?: number
): TraceTiming {
  const running = trace.status === 'RUNNING' && !trace.ended_at;
  if (running && trace.run_status === 'inactive' && nowMs === undefined) {
    return { running, durationMs: null };
  }
  return {
    running,
    durationMs:
      running || trace.ended_at
        ? calculateDuration(trace.started_at, trace.ended_at, nowMs)
        : null,
  };
}

/**
 * Formats a derived duration. Values under 10 ms show as "<10ms" because
 * timestamp rounding makes smaller differences unreliable.
 */
export function formatDerivedDuration(ms: number | null | undefined): string {
  if (ms != null && ms >= 0 && ms < 10) {
    return '<10ms';
  }
  return formatDuration(ms);
}

/**
 * Format an exact local time, e.g. "Aug 17, 03:02". Lists show exact times
 * instead of relative ones so two rows can be compared.
 */
export function formatExactTime(dateStr: string | undefined | null): string {
  if (!dateStr) return '-';
  const date = new Date(dateStr);
  if (Number.isNaN(date.getTime())) return '-';
  return date.toLocaleString('en-US', {
    month: 'short',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  });
}

/**
 * The console's short form of an ID: its last 8 characters, e.g. "6a533100".
 * The end of a UUIDv4 or UUIDv7 is random. The start of a UUIDv7 is a
 * timestamp, so IDs made in the same minute share their first 8 characters.
 * Show the full ID in a `title` or a copy control.
 */
export function shortId(id: string | null | undefined): string {
  if (!id) return '—';
  return id.slice(-8);
}
