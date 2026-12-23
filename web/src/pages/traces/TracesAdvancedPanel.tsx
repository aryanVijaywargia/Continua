import type { KeyboardEvent, ReactNode } from 'react';
import type {
  TraceStatusFilter,
  TracesFilterState,
} from '../../utils/tracesSearchParams';

type SetFilters = (patch: Partial<TracesFilterState>, mode: 'push' | 'replace') => void;

export interface DraftField {
  value: string;
  onChange: (value: string) => void;
  onKeyDown: (event: KeyboardEvent<HTMLInputElement>) => void;
}

const FIELD_CLASS =
  'h-7 w-full min-w-0 rounded-[3px] border border-line-strong bg-ground px-2 text-xs text-fg outline-none';

const STATUS_OPTIONS: ReadonlyArray<{ value: TraceStatusFilter; label: string }> = [
  { value: 'running', label: 'Running' },
  { value: 'completed', label: 'Completed' },
  { value: 'failed', label: 'Failed' },
];

function Field({ children, label }: { children: ReactNode; label: string }) {
  return (
    <div className="flex min-w-0 flex-col gap-1">
      <span className="text-[11px] font-medium text-fg-3">{label}</span>
      {children}
    </div>
  );
}

export function TracesAdvancedPanel({
  filters,
  id,
  minDuration,
  setFilters,
  userId,
}: {
  filters: TracesFilterState;
  id: string;
  minDuration: DraftField;
  setFilters: SetFilters;
  userId: DraftField;
}) {
  return (
    <div
      id={id}
      className="border-b border-line bg-panel px-5 py-3"
    >
      <fieldset className="min-w-0">
        <legend className="mb-2 text-xs font-semibold text-fg">Trace</legend>
        <div className="grid grid-cols-2 gap-3 md:grid-cols-4">
          <Field label="Status">
            <select
              aria-label="Status"
              value={filters.status ?? ''}
              onChange={(event) =>
                setFilters(
                  { status: (event.target.value || undefined) as TraceStatusFilter | undefined },
                  'push'
                )
              }
              className={FIELD_CLASS}
            >
              <option value="">Any status</option>
              {STATUS_OPTIONS.map((option) => (
                <option key={option.value} value={option.value}>
                  {option.label}
                </option>
              ))}
            </select>
          </Field>
          <Field label="User">
            <input
              aria-label="User ID"
              value={userId.value}
              onChange={(event) => userId.onChange(event.target.value)}
              onKeyDown={userId.onKeyDown}
              placeholder="usr_…"
              className={FIELD_CLASS}
            />
          </Field>
          <Field label="Minimum duration">
            <input
              aria-label="Min Duration (ms)"
              type="number"
              min="1"
              step="1"
              value={minDuration.value}
              onChange={(event) => minDuration.onChange(event.target.value)}
              onKeyDown={minDuration.onKeyDown}
              placeholder="ms"
              className={FIELD_CLASS}
            />
          </Field>
        </div>
        <label className="mt-2.5 flex cursor-pointer items-center gap-2 text-[12.5px] text-fg-2">
          <input
            aria-label="Only show traces with errors"
            type="checkbox"
            checked={Boolean(filters.has_errors)}
            onChange={() =>
              setFilters({ has_errors: filters.has_errors ? undefined : true }, 'push')
            }
            className="h-[13px] w-[13px] accent-[var(--accent)]"
          />
          Only traces with failed steps
        </label>
      </fieldset>
    </div>
  );
}
