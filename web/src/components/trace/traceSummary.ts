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

/**
 * The 1-based position of a step when the steps are ordered by start time,
 * e.g. "step 11 of 13". Steps with the same start keep their list order.
 */
export function getStepPosition(
  spans: readonly Span[],
  spanId: string
): { step: number; total: number } | null {
  const ordered = spans
    .map((span, index) => ({ span, index, startMs: Date.parse(span.started_at) }))
    .sort(
      (left, right) =>
        (Number.isNaN(left.startMs) ? Infinity : left.startMs) -
          (Number.isNaN(right.startMs) ? Infinity : right.startMs) || left.index - right.index
    );
  const position = ordered.findIndex(({ span }) => span.span_id === spanId);
  return position === -1 ? null : { step: position + 1, total: spans.length };
}

/**
 * How many times a step ran: the step plus its siblings (same parent) that
 * have the same name. SDKs and the engine record each retry as its own span.
 */
export function countAttempts(spans: readonly Span[], span: Span): number {
  return spans.filter(
    (candidate) =>
      candidate.name === span.name && candidate.parent_span_id === span.parent_span_id
  ).length;
}

/** The step's start relative to the trace start, e.g. "+284ms". */
export function formatStartOffset(span: Span, traceStartedAt: string): string | null {
  const offsetMs = Date.parse(span.started_at) - Date.parse(traceStartedAt);
  return Number.isFinite(offsetMs) ? `+${formatDuration(Math.max(0, offsetMs))}` : null;
}
