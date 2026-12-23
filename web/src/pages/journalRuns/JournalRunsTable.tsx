import type { Ref } from 'react';
import { Link, type To } from 'react-router-dom';
import type { Run } from '../../api/client';
import { DateTime } from '../../components/ui/DateTime';
import { StatusPill } from '../../components/ui/StatusPill';
import { calculateDuration, formatDuration } from '../../utils/format';
import { RUN_ORIGIN_LABELS, runEndMs } from './journalRunsView';

const HEAD_CELL = 'border-b border-line px-2.5 py-[7px] font-medium';
const CELL = 'overflow-hidden border-b border-line px-2.5 py-2 align-middle';
/** The panel shows these two as well, so a narrow table leaves them out. */
const WIDE_ONLY = 'hidden md:table-cell';

/**
 * Engine v2 runs, one row each. Clicking anywhere on a row selects the run; the run
 * cell is also a link to the selection, for keyboard users.
 */
export function JournalRunsTable({
  nowMs,
  onSelect,
  runs,
  selectTo,
  selectedLinkRef,
  selectedRunId,
}: {
  /** The time that a run without an end is measured up to. */
  nowMs: number;
  onSelect: (runId: string) => void;
  runs: Run[];
  selectTo: (runId: string) => To;
  /** Gets the link in the row of the selected run. */
  selectedLinkRef: Ref<HTMLAnchorElement>;
  selectedRunId?: string;
}) {
  return (
    <table className="w-full table-fixed border-separate border-spacing-0">
      <thead>
        <tr className="text-left text-[11px] text-fg-3">
          <th scope="col" className={`${HEAD_CELL} w-[36%] pl-5 md:w-[170px]`}>
            Status
          </th>
          <th scope="col" className={HEAD_CELL}>
            Run
          </th>
          <th scope="col" className={`${HEAD_CELL} w-[26%]`}>
            Steps
          </th>
          <th scope="col" className={`${HEAD_CELL} ${WIDE_ONLY} w-[16%]`}>
            Started
          </th>
          <th scope="col" className={`${HEAD_CELL} ${WIDE_ONLY} w-[12%] text-right`}>
            Duration
          </th>
        </tr>
      </thead>
      <tbody>
        {runs.map((run) => {
          const selected = run.id === selectedRunId;
          return (
            <tr
              key={run.id}
              className={`cursor-pointer ${selected ? 'bg-sel' : 'hover:bg-hover'}`}
              onClick={(event) => {
                if (!(event.target as Element).closest('a, button')) {
                  onSelect(run.id);
                }
              }}
            >
              <td
                className={`${CELL} pl-5 text-[13px] ${
                  selected ? 'shadow-[inset_3px_0_0_var(--mark)]' : ''
                }`}
              >
                <StatusPill status={run.status} />
              </td>
              <th scope="row" className={`${CELL} text-left font-normal`}>
                <Link
                  ref={selected ? selectedLinkRef : undefined}
                  to={selectTo(run.id)}
                  aria-current={selected ? 'true' : undefined}
                  className="flex min-w-0 flex-col gap-px font-mono text-xs text-fg"
                >
                  <span className="truncate">{run.name}</span>{' '}
                  <span className="truncate text-fg-2">{RUN_ORIGIN_LABELS[run.origin]}</span>
                </Link>
              </th>
              <td className={`${CELL} font-mono text-xs`}>
                <StepCounts counts={run.step_counts} />
              </td>
              <td className={`${CELL} ${WIDE_ONLY}`}>
                <DateTime className="font-mono text-xs text-fg-2" value={run.created_at} />
              </td>
              <td className={`${CELL} ${WIDE_ONLY} text-right font-mono text-xs text-fg-2`}>
                {formatDuration(calculateDuration(run.created_at, run.ended_at, runEndMs(run, nowMs)))}
              </td>
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}

/** "5 · 1 failed · 1 in doubt". */
function StepCounts({ counts }: { counts: Run['step_counts'] }) {
  if (!counts) {
    return <span className="text-fg-3">—</span>;
  }
  return (
    <span className="flex flex-wrap gap-x-2">
      <span>{counts.total}</span>
      {counts.failed > 0 ? <span className="text-err">{counts.failed} failed</span> : null}
      {counts.in_doubt > 0 ? (
        <span className="font-medium text-warn">{counts.in_doubt} in doubt</span>
      ) : null}
    </span>
  );
}
