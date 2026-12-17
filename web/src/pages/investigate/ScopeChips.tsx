import { TRACE_TIME_RANGES } from '../../utils/tracesSearchParams';
import type { useQuestionScope } from './useQuestionScope';

const STATUS_OPTIONS = [
  ['failed', 'Failed'],
  ['running', 'Running'],
  ['completed', 'Completed'],
] as const;

const chipClass = (active: boolean) =>
  `h-[26px] rounded-[3px] border px-2 text-xs ${
    active
      ? 'border-accent bg-accent-bg font-medium text-fg'
      : 'border-line-strong bg-panel text-fg-2 hover:bg-hover'
  }`;

/** Limits the searches and counts of the next question. A read by ID is not limited. */
export function ScopeChips({ scope, setScope }: ReturnType<typeof useQuestionScope>) {
  return (
    <div
      role="group"
      aria-label="Scope of the question"
      className="flex flex-wrap items-center gap-1.5"
    >
      <span className="text-[11px] text-fg-3">Limit searches and counts to</span>
      <select
        aria-label="Time range"
        className={chipClass(scope.range !== undefined)}
        value={scope.range ?? ''}
        onChange={(event) => setScope('range', event.target.value)}
      >
        <option value="">All time</option>
        {TRACE_TIME_RANGES.map(({ label, value }) => (
          <option key={value} value={value}>
            {label}
          </option>
        ))}
      </select>
      <select
        aria-label="Trace status"
        className={chipClass(scope.status !== undefined)}
        value={scope.status ?? ''}
        onChange={(event) => setScope('status', event.target.value)}
      >
        <option value="">Any status</option>
        {STATUS_OPTIONS.map(([value, label]) => (
          <option key={value} value={value}>
            {label}
          </option>
        ))}
      </select>
      <button
        type="button"
        aria-pressed={scope.engine_only ?? false}
        className={chipClass(scope.engine_only ?? false)}
        onClick={() => setScope('engine_only', scope.engine_only ? '' : 'true')}
      >
        Engine runs only
      </button>
    </div>
  );
}
