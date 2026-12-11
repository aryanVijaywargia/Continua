import type { TracesFilterState } from '../../utils/tracesSearchParams';

/** A count with thousands separators, e.g. "2,184". */
export function formatCount(count: number): string {
  return count.toLocaleString('en-US');
}

export function shortTraceId(id: string): string {
  return id.slice(0, 8);
}

/** Filter keys that live behind the Advanced control. */
export const ADVANCED_FILTER_KEYS = [
  'user_id',
  'min_duration_ms',
  'has_errors',
  'engine_run_id',
  'engine_instance_key',
  'engine_definition_name',
  'engine_definition_version',
  'engine_run_status',
  'engine_parent_run_id',
  'engine_root_run_id',
  'engine_child_key',
  'engine_child_depth',
  'engine_projection_state',
  'engine_only',
] as const satisfies ReadonlyArray<keyof TracesFilterState>;

export function countAdvancedFilters(filters: TracesFilterState): number {
  return ADVANCED_FILTER_KEYS.filter((key) => {
    const value = filters[key];
    return value !== undefined && value !== '' && value !== false;
  }).length;
}
