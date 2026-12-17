import { timeRangeMs, type TracesFilterState } from '../../utils/tracesSearchParams';

/** The traces that a question about the project is about. */
export type AIQuestionScope = Pick<TracesFilterState, 'range' | 'status' | 'engine_only'>;

const SCOPE_START = '\n\nScope: ';

/**
 * The question with its scope as a last paragraph. The server has no field for a
 * scope, so the model gets it as words: it is told to filter by it, and nothing
 * makes it do so. The paragraph also tells the time, which the model does not
 * know and a search by time needs. A rolling range becomes a fixed time, so the
 * question means the same when the user asks it again.
 */
export function withScope(question: string, scope: AIQuestionScope, now: Date): string {
  const rules: string[] = [];
  const fields: string[] = [];
  const spanFields: string[] = [];
  const rangeMs = timeRangeMs(scope.range);
  if (rangeMs) {
    rules.push(`started at or after ${isoSeconds(new Date(now.getTime() - rangeMs))}`);
    fields.push('start_time');
    spanFields.push('trace_start_time');
  }
  if (scope.status) {
    rules.push(`have the status ${scope.status}`);
    fields.push('status');
    spanFields.push('trace_status');
  }
  if (scope.engine_only) {
    rules.push('are engine runs');
    fields.push('engine_run_id');
    spanFields.push('engine_run_id');
  }
  const traces = rules.length > 0 ? `only traces that ${joinWords(rules)}` : 'all traces';
  const filters =
    rules.length > 0
      ? ` Filter every search by ${joinWords(fields)}, and a search for spans by ${joinWords(spanFields)}.`
      : '';
  return `${question}${SCOPE_START}${traces}. The time now is ${isoSeconds(now)}.${filters}`;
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

function isoSeconds(time: Date): string {
  return time.toISOString().replace(/\.\d+Z$/, 'Z');
}
