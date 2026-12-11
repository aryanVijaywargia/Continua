import { Link, type To } from 'react-router-dom';
import type { Trace } from '../../api/client';
import { DateTime } from '../../components/ui/DateTime';
import { StatusPill } from '../../components/ui/StatusPill';
import { describeEngineWaitState, summarizeEngineWait } from '../engineWaitState';
import { formatPendingWork } from './engineRunsView';

const HEAD_CELL = 'border-b border-line px-2.5 py-[7px] font-medium';
const CELL = 'overflow-hidden border-b border-line px-2.5 py-2 align-middle';

/**
 * Engine runs, one row each. Clicking anywhere on a row selects the run;
 * the run cell is also a link to the selection, for keyboard users.
 */
export function EngineRunsTable({
  onSelect,
  selectTo,
  selectedTraceId,
  traces,
}: {
  onSelect: (traceId: string) => void;
  selectTo: (traceId: string) => To;
  selectedTraceId?: string;
  traces: Trace[];
}) {
  const now = new Date();
  return (
    <div className="overflow-x-auto">
      <table className="w-full min-w-[720px] table-fixed border-separate border-spacing-0">
        <thead>
          <tr className="text-left text-[11px] text-fg-3">
            <th scope="col" className={`${HEAD_CELL} w-[132px] pl-5`}>
              Status
            </th>
            <th scope="col" className={`${HEAD_CELL} w-[28%]`}>
              Run
            </th>
            <th scope="col" className={HEAD_CELL}>
              Waits on
            </th>
            <th scope="col" className={`${HEAD_CELL} w-[15%]`}>
              Pending work
            </th>
            <th scope="col" className={`${HEAD_CELL} w-[11%] text-right`}>
              Updated
            </th>
          </tr>
        </thead>
        <tbody>
          {traces.map((trace) => {
            const engine = trace.engine;
            const selected = trace.id === selectedTraceId;
            const wait = summarizeEngineWait(engine?.wait_state, now);
            const waitDescription = describeEngineWaitState(engine?.wait_state);
            const pending = formatPendingWork(engine?.pending_work);
            return (
              <tr
                key={trace.id}
                className={`cursor-pointer ${selected ? 'bg-sel' : 'hover:bg-hover'}`}
                onClick={(event) => {
                  if (!(event.target as Element).closest('a, button')) {
                    onSelect(trace.id);
                  }
                }}
              >
                <td
                  className={`${CELL} pl-5 text-[13px] ${
                    selected ? 'shadow-[inset_3px_0_0_var(--mark)]' : ''
                  }`}
                >
                  {engine?.status ? (
                    <StatusPill status={engine.status} />
                  ) : (
                    <span className="text-fg-3">—</span>
                  )}
                </td>
                <th scope="row" className={`${CELL} text-left font-normal`}>
                  <Link
                    to={selectTo(trace.id)}
                    aria-current={selected ? 'true' : undefined}
                    className="flex min-w-0 flex-col gap-px font-mono text-xs text-fg"
                  >
                    <span className="truncate">
                      {engine?.definition_name ?? trace.name}
                      {engine?.definition_version ? (
                        <span className="text-fg-3"> {engine.definition_version}</span>
                      ) : null}
                    </span>{' '}
                    <span className="truncate text-fg-2">{engine?.instance_key ?? '—'}</span>
                  </Link>
                </th>
                <td className={CELL}>
                  {wait ? (
                    <span
                      className={`block truncate font-mono text-xs ${wait.failed ? 'text-err' : 'text-fg'}`}
                      title={
                        waitDescription
                          ? `${waitDescription.heading}: ${waitDescription.detail}`
                          : undefined
                      }
                    >
                      {wait.text}
                      {wait.suffix ? <span className="text-fg-3"> · {wait.suffix}</span> : null}
                    </span>
                  ) : (
                    <span className="font-mono text-xs text-fg-3">none</span>
                  )}
                </td>
                <td className={CELL}>
                  <span
                    className={`block truncate font-mono text-xs ${pending.none ? 'text-fg-3' : 'text-fg'}`}
                    title={pending.title}
                  >
                    {pending.label}
                  </span>
                </td>
                <td className={`${CELL} text-right`}>
                  <DateTime
                    relative
                    className="font-mono text-xs text-fg-2"
                    value={engine?.updated_at ?? trace.started_at}
                  />
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}
