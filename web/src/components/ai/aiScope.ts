import type { AIRunFilters } from '../../api/client';
import { timeRangeMs, type TracesFilterState } from '../../utils/tracesSearchParams';

/** The traces that a question about the project is about, as the user picks them. */
export type AIQuestionScope = Pick<TracesFilterState, 'range' | 'status' | 'engine_only'>;

const SCOPE_START = '\n\nScope: ';

/**
 * The scope as the filters that the server puts on the searches of the run. A
 * rolling range becomes a fixed time, so the question means the same when the
 * user asks it again.
 */
export function scopeFilters({ range, status, engine_only }: AIQuestionScope, now: Date): AIRunFilters {
  const rangeMs = timeRangeMs(range);
  return {
    start_time_from: rangeMs ? localTime(new Date(now.getTime() - rangeMs)) : undefined,
    status,
    engine_only,
  };
}

/**
 * The question with its scope as a last paragraph, so that the model knows why a
 * search finds little. The paragraph also tells the time with the zone of the
 * user: the model needs it for a search by time, and for words such as "today".
 */
export function withScope(question: string, filters: AIRunFilters, now: Date): string {
  const rules: string[] = [];
  if (filters.start_time_from) {
    rules.push(`started at or after ${localTime(new Date(filters.start_time_from))}`);
  }
  if (filters.status) {
    rules.push(`have the status ${filters.status}`);
  }
  if (filters.engine_only) {
    rules.push('are engine runs');
  }
  const scope =
    rules.length > 0
      ? `only traces that ${joinWords(rules)}. Searches and counts find no other traces.`
      : 'all traces.';
  const { timeZone } = Intl.DateTimeFormat().resolvedOptions();
  return `${question}${SCOPE_START}${scope} The time now is ${localTime(now)} (${timeZone}).`;
}

/** Separates the question from the scope that {@link withScope} added. */
export function splitScope(message: string): { question: string; scope: string | null } {
  const at = message.lastIndexOf(SCOPE_START);
  return at < 0
    ? { question: message, scope: null }
    : { question: message.slice(0, at), scope: message.slice(at).trim() };
}

function joinWords(words: string[]): string {
  return words.length < 2 ? words.join() : `${words.slice(0, -1).join(', ')} and ${words.at(-1)}`;
}

/** The time in the zone of the user, to the second: 2026-12-18T01:30:00+05:30. */
function localTime(time: Date): string {
  const offset = -time.getTimezoneOffset();
  const clock = new Date(time.getTime() + offset * 60_000).toISOString().slice(0, 19);
  const [hours, minutes] = [Math.trunc(Math.abs(offset) / 60), Math.abs(offset) % 60].map((part) =>
    String(part).padStart(2, '0')
  );
  return `${clock}${offset < 0 ? '-' : '+'}${hours}:${minutes}`;
}
