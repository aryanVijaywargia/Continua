import type { JsonValue, SessionNarrativeTrace, Span } from '../../api/client';

/** Keys that usually hold the readable text of a prompt or a reply, in priority order. */
const TEXT_KEYS = [
  'content',
  'text',
  'message',
  'prompt',
  'query',
  'question',
  'input',
  'answer',
  'response',
  'reply',
  'output',
  'result',
  'choices',
] as const;
const MAX_TEXT_DEPTH = 4;

type MessageRole = 'user' | 'assistant';

function isRecord(value: JsonValue | undefined): value is { [key: string]: JsonValue } {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function lastMessageText(messages: JsonValue[], role: MessageRole, depth: number): string | null {
  for (let index = messages.length - 1; index >= 0; index -= 1) {
    const message = messages[index];
    if (isRecord(message) && message.role === role) {
      return findText(message.content, role, depth + 1);
    }
  }
  return null;
}

function findText(value: JsonValue | undefined, role: MessageRole, depth: number): string | null {
  if (depth > MAX_TEXT_DEPTH || value == null) {
    return null;
  }
  if (typeof value === 'string') {
    return value.trim() || null;
  }
  if (Array.isArray(value)) {
    if (value.some((item) => isRecord(item) && typeof item.role === 'string')) {
      return lastMessageText(value, role, depth);
    }
    const parts = value
      .map((item) => (isRecord(item) && typeof item.text === 'string' ? item.text.trim() : ''))
      .filter(Boolean);
    if (parts.length > 0) {
      return parts.join('\n');
    }
    return value.length > 0 ? findText(value[0], role, depth + 1) : null;
  }
  if (!isRecord(value)) {
    return null;
  }
  if (Array.isArray(value.messages)) {
    const text = lastMessageText(value.messages, role, depth);
    if (text) {
      return text;
    }
  }
  for (const key of TEXT_KEYS) {
    const text = findText(value[key], role, depth + 1);
    if (text) {
      return text;
    }
  }
  return null;
}

/**
 * The readable text of a trace input (the user's message) or output (the
 * assistant's reply): a plain string, the last chat message with that role,
 * or a common text field such as `content`, `prompt`, or `answer`. Null when
 * the payload holds no such text.
 */
export function extractMessageText(
  value: JsonValue | undefined,
  role: MessageRole
): string | null {
  return findText(value, role, 0);
}

/** One step chip in a turn: a leaf span, or consecutive runs of the same span (retries). */
export interface TurnStep {
  /** External span_id to open: the failed attempt when one failed, else the first. */
  spanId: string;
  name: string;
  kind: string;
  count: number;
  failedCount: number;
  /** Summed duration of the attempts, or null when none has a duration. */
  durationMs: number | null;
}

function spanDurationMs(span: Span): number | null {
  if (span.latency_ms != null && span.latency_ms >= 0) {
    return span.latency_ms;
  }
  if (!span.ended_at) {
    return null;
  }
  const duration = Date.parse(span.ended_at) - Date.parse(span.started_at);
  return Number.isFinite(duration) && duration >= 0 ? duration : null;
}

/**
 * The work steps of one turn: leaf spans in start order. A lone root span is
 * the turn itself (its header row), so it is left out. Consecutive spans with
 * the same name and kind fold into one step with a count.
 */
export function buildTurnSteps(spans: Span[]): TurnStep[] {
  const spanIds = new Set(spans.map((span) => span.span_id));
  const parentIds = new Set(spans.map((span) => span.parent_span_id));
  const roots = spans.filter(
    (span) => !span.parent_span_id || !spanIds.has(span.parent_span_id)
  );
  const soleRootId = roots.length === 1 ? roots[0].span_id : undefined;
  const leaves = spans
    .filter((span) => span.span_id !== soleRootId && !parentIds.has(span.span_id))
    .sort((left, right) => Date.parse(left.started_at) - Date.parse(right.started_at));

  const steps: TurnStep[] = [];
  for (const span of leaves) {
    const failed = span.status === 'FAILED';
    const duration = spanDurationMs(span);
    const previous = steps.at(-1);
    if (previous && previous.name === span.name && previous.kind === span.kind) {
      if (failed && previous.failedCount === 0) {
        previous.spanId = span.span_id;
      }
      previous.count += 1;
      previous.failedCount += failed ? 1 : 0;
      if (duration != null) {
        previous.durationMs = (previous.durationMs ?? 0) + duration;
      }
      continue;
    }
    steps.push({
      spanId: span.span_id,
      name: span.name,
      kind: span.kind,
      count: 1,
      failedCount: failed ? 1 : 0,
      durationMs: duration,
    });
  }
  return steps;
}

function toMs(value: string | null | undefined): number | null {
  if (!value) {
    return null;
  }
  const ms = Date.parse(value);
  return Number.isNaN(ms) ? null : ms;
}

/** The time a turn last did something: its end, else its start. */
function turnEndMs(trace: Pick<SessionNarrativeTrace, 'started_at' | 'ended_at'>): number | null {
  return toMs(trace.ended_at) ?? toMs(trace.started_at);
}

export interface SessionTimeRange {
  startedAt: string;
  lastActivityAt: string;
}

/**
 * The session's first trace start and last trace time (end, else start).
 * Only trace times count, never ingest times, so a backfilled session shows
 * when its traces ran. `latest` is the newest trace when the narrative holds
 * only the oldest traces.
 */
export function getSessionTimeRange(
  traces: ReadonlyArray<Pick<SessionNarrativeTrace, 'started_at' | 'ended_at'>>,
  latest?: Pick<SessionNarrativeTrace, 'started_at' | 'ended_at'>
): SessionTimeRange | null {
  let start: number | null = null;
  let end: number | null = null;
  for (const trace of latest ? [...traces, latest] : traces) {
    const traceStart = toMs(trace.started_at);
    const traceEnd = turnEndMs(trace);
    if (traceStart != null && (start == null || traceStart < start)) {
      start = traceStart;
    }
    if (traceEnd != null && (end == null || traceEnd > end)) {
      end = traceEnd;
    }
  }
  if (start == null || end == null) {
    return null;
  }
  return {
    startedAt: new Date(start).toISOString(),
    lastActivityAt: new Date(Math.max(start, end)).toISOString(),
  };
}

/** Summed run time of the turns that report a duration, or null when none does. */
export function sumAgentTimeMs(
  traces: ReadonlyArray<Pick<SessionNarrativeTrace, 'duration_ms'>>
): number | null {
  const durations = traces
    .map((trace) => trace.duration_ms)
    .filter((duration): duration is number => duration != null && duration >= 0);
  return durations.length > 0 ? durations.reduce((sum, duration) => sum + duration, 0) : null;
}

export interface TurnWait {
  /** 1-based turn numbers. */
  fromTurn: number;
  toTurn: number;
  waitMs: number;
}

/** The longest idle gap between one turn's end and the next turn's start. */
export function findLongestWait(
  traces: ReadonlyArray<Pick<SessionNarrativeTrace, 'started_at' | 'ended_at'>>
): TurnWait | null {
  let longest: TurnWait | null = null;
  for (let index = 1; index < traces.length; index += 1) {
    const previousEnd = turnEndMs(traces[index - 1]);
    const nextStart = toMs(traces[index].started_at);
    if (previousEnd == null || nextStart == null) {
      continue;
    }
    const waitMs = nextStart - previousEnd;
    if (waitMs > 0 && (longest == null || waitMs > longest.waitMs)) {
      longest = { fromTurn: index, toTurn: index + 1, waitMs };
    }
  }
  return longest;
}

export interface TurnMarker {
  turn: number;
  status: SessionNarrativeTrace['status'];
  startedAt: string;
  /** Offset and width as percentages of the session's time range. */
  leftPercent: number;
  widthPercent: number;
}

/** Where each turn sits on a strip that spans the session's first start to its last activity. */
export function buildTurnMarkers(
  traces: ReadonlyArray<SessionNarrativeTrace>,
  range: SessionTimeRange
): TurnMarker[] {
  const start = Date.parse(range.startedAt);
  const span = Date.parse(range.lastActivityAt) - start;
  return traces.map((trace, index) => {
    const traceStart = toMs(trace.started_at) ?? start;
    const traceEnd = turnEndMs(trace) ?? traceStart;
    return {
      turn: index + 1,
      status: trace.status,
      startedAt: trace.started_at,
      leftPercent: span > 0 ? ((traceStart - start) / span) * 100 : 0,
      widthPercent: span > 0 ? ((traceEnd - traceStart) / span) * 100 : 0,
    };
  });
}

/**
 * Evenly spaced axis labels for the turn strip: "HH:MM:SS" within an hour,
 * "HH:MM" within a day, else the calendar day ("Dec 8").
 */
export function buildAxisTicks(range: SessionTimeRange, count = 4): string[] {
  const start = Date.parse(range.startedAt);
  const spanMs = Date.parse(range.lastActivityAt) - start;
  const step = count > 1 ? spanMs / (count - 1) : 0;
  return Array.from({ length: count }, (_, index) => {
    const date = new Date(start + step * index);
    if (spanMs >= 86_400_000) {
      return date.toLocaleDateString('en-US', { month: 'short', day: 'numeric' });
    }
    return date.toLocaleTimeString('en-US', {
      hour: '2-digit',
      minute: '2-digit',
      second: spanMs < 3_600_000 ? '2-digit' : undefined,
      hourCycle: 'h23',
    });
  });
}
