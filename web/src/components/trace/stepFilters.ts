import type { Span } from '../../api/client';
import type { SpanTreeRow } from '../../utils/spanTree';
import { isSlowStep, UNKNOWN_DURATION, type StepDuration } from './traceSteps';

export interface StepFilters {
  errorsOnly: boolean;
  slowOnly: boolean;
  /** Span kinds to show; empty shows every kind. */
  kinds: ReadonlySet<string>;
}

export const NO_STEP_FILTERS: StepFilters = {
  errorsOnly: false,
  slowOnly: false,
  kinds: new Set(),
};

export function hasStepFilters(filters: StepFilters): boolean {
  return filters.errorsOnly || filters.slowOnly || filters.kinds.size > 0;
}

/** The span kinds present in the trace, in first-seen order. */
export function listSpanKinds(spans: readonly Span[]): Span['kind'][] {
  return [...new Set(spans.map((span) => span.kind))];
}

/**
 * Rows whose step matches every active filter, plus their ancestors so each
 * match keeps its place in the tree. The selected step always stays visible.
 */
export function filterStepRows(
  rows: readonly SpanTreeRow[],
  spanIndex: ReadonlyMap<string, Span>,
  filters: StepFilters,
  durations: ReadonlyMap<string, StepDuration>,
  selectedSpanId: string | null
): SpanTreeRow[] {
  const matches = (span: Span) =>
    (!filters.errorsOnly || span.status === 'FAILED') &&
    (filters.kinds.size === 0 || filters.kinds.has(span.kind)) &&
    (!filters.slowOnly || isSlowStep(durations.get(span.span_id) ?? UNKNOWN_DURATION));

  const keep = new Set<string>();
  for (const { span } of rows) {
    if (span.span_id !== selectedSpanId && !matches(span)) {
      continue;
    }
    let current: Span | undefined = span;
    while (current && !keep.has(current.span_id)) {
      keep.add(current.span_id);
      current = current.parent_span_id ? spanIndex.get(current.parent_span_id) : undefined;
    }
  }
  return rows.filter((row) => keep.has(row.span.span_id));
}
