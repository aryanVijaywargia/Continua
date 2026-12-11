import type { Span } from '../../api/client';
import { formatDuration } from '../../utils/format';

export interface ModelUsage {
  model: string;
  count: number;
}

/** The models the trace's steps used, most used first ("claude-sonnet ×2"). */
export function summarizeModels(spans: readonly Span[]): ModelUsage[] {
  const counts = new Map<string, number>();
  for (const span of spans) {
    if (span.model) {
      counts.set(span.model, (counts.get(span.model) ?? 0) + 1);
    }
  }
  return [...counts.entries()]
    .map(([model, count]) => ({ model, count }))
    .sort((left, right) => right.count - left.count || left.model.localeCompare(right.model));
}

export function formatModelUsage(models: readonly ModelUsage[]): string {
  return models.map(({ model, count }) => (count > 1 ? `${model} ×${count}` : model)).join(' · ');
}

/** Steps ordered by start time; steps with the same start keep their list order. */
function orderByStart(spans: readonly Span[]): Span[] {
  return spans
    .map((span, index) => ({ span, index, startMs: Date.parse(span.started_at) }))
    .sort(
      (left, right) =>
        (Number.isNaN(left.startMs) ? Infinity : left.startMs) -
          (Number.isNaN(right.startMs) ? Infinity : right.startMs) || left.index - right.index
    )
    .map(({ span }) => span);
}

/** The 1-based position of a step by start time, e.g. "step 11 of 13". */
export function getStepPosition(
  spans: readonly Span[],
  spanId: string
): { step: number; total: number } | null {
  const position = orderByStart(spans).findIndex((span) => span.span_id === spanId);
  return position === -1 ? null : { step: position + 1, total: spans.length };
}

/**
 * How many attempts ran in the retry run that holds a step. Spans carry no
 * attempt number, so a run is back-to-back siblings (same parent, by start
 * time) with the same name where every step but the last failed. A same-name
 * step after a success or after a different step is a new step, not a retry.
 */
export function countAttempts(spans: readonly Span[], span: Span): number {
  const parentId = span.parent_span_id ?? null;
  const siblings = orderByStart(
    spans.filter((candidate) => (candidate.parent_span_id ?? null) === parentId)
  );
  const index = siblings.findIndex((candidate) => candidate.span_id === span.span_id);
  if (index === -1) {
    return 1;
  }
  const retries = (earlier: Span | undefined, later: Span | undefined) =>
    earlier?.status === 'FAILED' && earlier.name === span.name && later?.name === span.name;

  let first = index;
  while (retries(siblings[first - 1], siblings[first])) {
    first -= 1;
  }
  let last = index;
  while (retries(siblings[last], siblings[last + 1])) {
    last += 1;
  }
  return last - first + 1;
}

/** The step's start relative to the trace start, e.g. "+284ms". */
export function formatStartOffset(span: Span, traceStartedAt: string): string | null {
  const offsetMs = Date.parse(span.started_at) - Date.parse(traceStartedAt);
  return Number.isFinite(offsetMs) ? `+${formatDuration(Math.max(0, offsetMs))}` : null;
}
