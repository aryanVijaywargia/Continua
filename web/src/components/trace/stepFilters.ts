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

const SPAN_KINDS: ReadonlySet<string> = new Set<Span['kind']>([
  'LLM',
  'TOOL',
  'AGENT',
  'CHAIN',
  'RETRIEVAL',
  'EMBEDDING',
  'GENERATION',
  'EVALUATOR',
  'GUARDRAIL',
  'CUSTOM',
]);

/** Reads the step filters from the URL: `errors=1`, `slow=1`, `kinds=LLM,TOOL`. */
export function parseStepFilters(searchParams: URLSearchParams): StepFilters {
  const kinds = (searchParams.get('kinds') ?? '').split(',').filter((kind) => SPAN_KINDS.has(kind));
  return {
    errorsOnly: searchParams.get('errors') === '1',
    slowOnly: searchParams.get('slow') === '1',
    kinds: new Set(kinds),
  };
}

/** A copy of the URL params with the filters written in and the inactive ones removed. */
export function serializeStepFilters(
  searchParams: URLSearchParams,
  filters: StepFilters
): URLSearchParams {
  const next = new URLSearchParams(searchParams);
  const write = (key: string, value: string) => (value ? next.set(key, value) : next.delete(key));
  write('errors', filters.errorsOnly ? '1' : '');
  write('slow', filters.slowOnly ? '1' : '');
  write('kinds', [...filters.kinds].join(','));
  return next;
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
