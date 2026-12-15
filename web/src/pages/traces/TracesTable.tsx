import { useEffect, useRef, type MouseEvent } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { ArrowDown, ArrowUp, Zap } from 'lucide-react';
import type { Trace } from '../../api/client';
import { DateTime } from '../../components/ui/DateTime';
import { StatusPill } from '../../components/ui/StatusPill';
import { TraceName } from '../../components/ui/TraceName';
import {
  formatCost,
  formatDerivedDuration,
  formatDuration,
  formatTokens,
  getTraceTiming,
  recordedTraceName,
  UNAVAILABLE_DURATION_TITLE,
  UNNAMED_TRACE_LABEL,
} from '../../utils/format';
import { appendProjectToPath } from '../../utils/projectSearchParams';
import type { SortDirection } from '../../utils/tracesSearchParams';
import { TRACE_COLUMNS, type TraceColumnId } from './traceColumns';
import { isTypingTarget } from './keyboard';
import { shortTraceId } from './traceListFormat';

const HIGH_COST_USD = 1;
const ROW_STEPS: Record<string, number> = { j: 1, k: -1 };
const TH_CLASS =
  'whitespace-nowrap border-b border-line px-2.5 py-[7px] text-[11px] font-medium text-fg-3 first:pl-5 last:pr-5';
const TD_CLASS =
  'overflow-hidden border-b border-line px-2.5 py-[7px] align-middle first:pl-5 last:pr-5';

/**
 * The traces table. The whole row opens the trace; the name stays a link for
 * middle-click and new tabs. J and K move the row focus, Enter opens it.
 */
export function TracesTable({
  hiddenColumns,
  onSortStarted,
  p95DurationMs,
  projectId,
  returnTo,
  sortable,
  sortDir,
  sortedByStarted,
  traces,
}: {
  hiddenColumns: ReadonlySet<TraceColumnId>;
  onSortStarted: () => void;
  p95DurationMs: number | null;
  projectId?: string;
  returnTo: string;
  sortable: boolean;
  sortDir?: SortDirection;
  sortedByStarted: boolean;
  traces: Trace[];
}) {
  const bodyRef = useRef<HTMLTableSectionElement>(null);
  const columns = TRACE_COLUMNS.filter((column) => !hiddenColumns.has(column.id));
  // Running traces keep growing, so the bar scale uses finished traces only.
  const longestMs = Math.max(
    0,
    ...traces.map((trace) => {
      const timing = getTraceTiming(trace);
      return timing.running ? 0 : (timing.durationMs ?? 0);
    })
  );

  useEffect(() => {
    const moveRowFocus = (event: KeyboardEvent) => {
      const step = ROW_STEPS[event.key];
      if (!step || event.metaKey || event.ctrlKey || event.altKey || isTypingTarget(event.target)) {
        return;
      }
      const rows = Array.from(bodyRef.current?.rows ?? []);
      if (rows.length === 0) {
        return;
      }
      event.preventDefault();
      const current = rows.findIndex((row) => row.contains(document.activeElement));
      const next = current === -1 ? 0 : Math.min(rows.length - 1, Math.max(0, current + step));
      rows[next].focus();
    };
    window.addEventListener('keydown', moveRowFocus);
    return () => window.removeEventListener('keydown', moveRowFocus);
  }, []);

  return (
    <div className="overflow-x-auto">
      <table className="w-full min-w-[900px] table-fixed border-separate border-spacing-0 text-[13px]">
        <colgroup>
          <col className="w-[10%]" />
          <col />
          {columns.map((column) => (
            <col key={column.id} className={column.widthClass} />
          ))}
        </colgroup>
        <thead>
          <tr>
            <th scope="col" className={`${TH_CLASS} text-left`}>
              Status
            </th>
            <th scope="col" className={`${TH_CLASS} text-left`}>
              Trace
            </th>
            {columns.map((column) => (
              <th
                key={column.id}
                scope="col"
                className={`${TH_CLASS} ${column.align === 'right' ? 'text-right' : 'text-left'}`}
              >
                {column.id === 'started' && sortable ? (
                  <button
                    type="button"
                    onClick={onSortStarted}
                    className={`inline-flex items-center gap-1 hover:text-fg ${sortedByStarted ? 'text-fg' : ''}`}
                  >
                    {column.label}
                    {sortedByStarted ? (
                      sortDir === 'asc' ? (
                        <ArrowUp aria-hidden="true" className="h-3 w-3" />
                      ) : (
                        <ArrowDown aria-hidden="true" className="h-3 w-3" />
                      )
                    ) : null}
                  </button>
                ) : (
                  column.label
                )}
              </th>
            ))}
          </tr>
        </thead>
        <tbody ref={bodyRef}>
          {traces.map((trace) => (
            <TraceRow
              key={trace.id}
              hiddenColumns={hiddenColumns}
              longestMs={longestMs}
              p95DurationMs={p95DurationMs}
              projectId={projectId}
              returnTo={returnTo}
              trace={trace}
            />
          ))}
        </tbody>
      </table>
    </div>
  );
}

function isInteractiveTarget(target: EventTarget): boolean {
  return target instanceof Element && target.closest('a, button, input, select, label') !== null;
}

function TraceRow({
  hiddenColumns,
  longestMs,
  p95DurationMs,
  projectId,
  returnTo,
  trace,
}: {
  hiddenColumns: ReadonlySet<TraceColumnId>;
  longestMs: number;
  p95DurationMs: number | null;
  projectId?: string;
  returnTo: string;
  trace: Trace;
}) {
  const navigate = useNavigate();
  const tracePath = appendProjectToPath(`/traces/${trace.id}`, projectId);
  const openTrace = () => navigate(tracePath, { state: { returnTo } });
  const handleClick = (event: MouseEvent<HTMLTableRowElement>) => {
    if (isInteractiveTarget(event.target) || window.getSelection()?.toString()) {
      return;
    }
    openTrace();
  };

  return (
    <tr
      tabIndex={-1}
      onClick={handleClick}
      onKeyDown={(event) => {
        if (event.key === 'Enter' && event.target === event.currentTarget) {
          openTrace();
        }
      }}
      className="group cursor-pointer hover:bg-hover focus-visible:bg-sel"
    >
      <td className={`${TD_CLASS} group-focus-visible:shadow-[inset_3px_0_0_var(--mark)]`}>
        <StatusPill
          status={trace.status}
          label={trace.status === 'COMPLETED' ? 'OK' : undefined}
          className="text-xs"
        />
      </td>
      <th scope="row" className={`${TD_CLASS} text-left font-normal`}>
        <div className="flex min-w-0 flex-col gap-px">
          {/* Ingest accepts traces without a name; the detail link still needs text. */}
          <Link
            aria-label={
              recordedTraceName(trace.name) ?? `${UNNAMED_TRACE_LABEL} ${shortTraceId(trace.id)}`
            }
            to={tracePath}
            state={{ returnTo }}
            className="min-w-0 truncate font-mono text-xs text-fg hover:text-accent"
          >
            <TraceName name={trace.name} />
          </Link>
          <div className="flex min-w-0 items-center gap-2 text-xs text-fg-2">
            <span className="shrink-0 font-mono text-[11px] text-fg-3" title={trace.id}>
              {shortTraceId(trace.id)}
            </span>
            {trace.engine ? (
              <span className="inline-flex min-w-0 items-center gap-1 truncate">
                <Zap aria-hidden="true" className="h-3 w-3 shrink-0" />
                {trace.engine.definition_name}
              </span>
            ) : null}
          </div>
        </div>
      </th>
      {!hiddenColumns.has('session') ? (
        <td className={TD_CLASS}>
          {trace.session_id ? (
            <Link
              to={appendProjectToPath(`/sessions/${trace.session_id}`, projectId)}
              title={trace.session_external_id ?? trace.session_id}
              className="block truncate font-mono text-xs text-accent hover:underline"
            >
              {trace.session_external_id ?? shortTraceId(trace.session_id)}
            </Link>
          ) : (
            <span className="font-mono text-xs text-fg-3">none</span>
          )}
        </td>
      ) : null}
      {!hiddenColumns.has('steps') ? (
        <td className={`${TD_CLASS} font-mono text-xs`}>
          {trace.error_count == null ? (
            <span className="text-fg-3">—</span>
          ) : trace.error_count > 0 ? (
            <span className="text-err">{trace.error_count} failed</span>
          ) : (
            <span className="text-fg-3">0</span>
          )}
        </td>
      ) : null}
      {!hiddenColumns.has('duration') ? (
        <td className={`${TD_CLASS} text-right`}>
          <DurationCell longestMs={longestMs} p95DurationMs={p95DurationMs} trace={trace} />
        </td>
      ) : null}
      {!hiddenColumns.has('tokens') ? (
        <td className={`${TD_CLASS} text-right font-mono text-xs text-fg-2`}>
          {trace.total_tokens_in == null && trace.total_tokens_out == null
            ? formatTokens(undefined)
            : formatTokens((trace.total_tokens_in ?? 0) + (trace.total_tokens_out ?? 0))}
        </td>
      ) : null}
      {!hiddenColumns.has('cost') ? (
        <td
          className={`${TD_CLASS} text-right font-mono text-xs ${
            (trace.total_cost_usd ?? 0) > HIGH_COST_USD ? 'text-warn' : 'text-fg-2'
          }`}
        >
          {formatCost(trace.total_cost_usd)}
        </td>
      ) : null}
      {!hiddenColumns.has('started') ? (
        <td className={`${TD_CLASS} text-right font-mono text-xs text-fg-2`}>
          <DateTime relative value={trace.started_at} />
        </td>
      ) : null}
    </tr>
  );
}

/**
 * Duration with a bar on a square-root scale against the longest finished
 * trace on the page, so one outlier does not flatten the rest. Durations above
 * the p95 of the summary sample show in the warning tone.
 */
function DurationCell({
  longestMs,
  p95DurationMs,
  trace,
}: {
  longestMs: number;
  p95DurationMs: number | null;
  trace: Trace;
}) {
  const timing = getTraceTiming(trace);
  if (timing.durationMs == null) {
    return (
      <span className="font-mono text-xs text-fg-3" title={UNAVAILABLE_DURATION_TITLE}>
        —
      </span>
    );
  }

  const slow = !timing.running && p95DurationMs != null && timing.durationMs > p95DurationMs;
  const width =
    longestMs > 0 ? Math.min(100, Math.max(2, Math.sqrt(timing.durationMs / longestMs) * 100)) : 2;
  return (
    <span
      className={`inline-flex w-[84px] flex-col items-end gap-[3px] font-mono text-xs ${
        slow ? 'text-warn' : 'text-fg'
      }`}
      title={
        timing.running
          ? 'Running; elapsed time so far.'
          : slow
            ? 'Slower than the p95 duration in the summary.'
            : 'Derived from recorded start and end times.'
      }
    >
      {timing.running ? formatDuration(timing.durationMs) : formatDerivedDuration(timing.durationMs)}
      <span
        aria-hidden="true"
        className={`h-[3px] rounded-sm ${timing.running ? 'bg-accent' : slow ? 'bg-warn' : 'bg-bar'}`}
        style={{ width: `${width}%` }}
      />
    </span>
  );
}
