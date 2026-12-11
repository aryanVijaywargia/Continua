import type {
  TraceStatusFilter,
  TracesFilterState,
} from '../../utils/tracesSearchParams';

export type TraceViewId = 'all' | 'failed' | 'running' | 'slow';

type ViewFilters = Pick<TracesFilterState, 'status' | 'min_duration_ms'>;

/**
 * Views are URL presets over status and minimum duration. Choosing one keeps
 * every other filter.
 */
export const TRACE_VIEWS: ReadonlyArray<{
  id: TraceViewId;
  label: string;
  status?: TraceStatusFilter;
  min_duration_ms?: number;
}> = [
  { id: 'all', label: 'All traces' },
  { id: 'failed', label: 'Failures', status: 'failed' },
  { id: 'running', label: 'Running', status: 'running' },
  { id: 'slow', label: 'Slower than 10s', min_duration_ms: 10_000 },
];

export function viewFilters(id: TraceViewId): ViewFilters {
  const view = TRACE_VIEWS.find((candidate) => candidate.id === id);
  return { status: view?.status, min_duration_ms: view?.min_duration_ms };
}

/** The view whose preset matches the filters exactly, if any. */
export function activeTraceView(filters: ViewFilters): TraceViewId | undefined {
  return TRACE_VIEWS.find(
    (view) =>
      view.status === filters.status && view.min_duration_ms === filters.min_duration_ms
  )?.id;
}

/** The filters without the view preset: the scope that view counts and KPIs describe. */
export function clearViewFilters(filters: TracesFilterState): TracesFilterState {
  return { ...filters, ...viewFilters('all') };
}
