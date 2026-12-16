import { Link } from 'react-router-dom';
import { Btn } from '../../components/DebuggerKit';
import { StatusPill } from '../../components/ui/StatusPill';
import { TraceName } from '../../components/ui/TraceName';
import {
  buildCompareSearchParams,
  isTerminalTraceStatus,
  type CompareSelectedTrace,
} from '../sessionCompareUtils';
import type { HistoryMode } from './useSessionDetailSearchParams';

/** The sticky baseline/candidate strip shown while a compare pair is being picked. */
export function SessionCompareBar({
  baseline,
  candidate,
  canOpenComparison,
  clearCompare,
  currentSessionDetailUrl,
  isBaselineLookupPending,
  isCandidateLookupPending,
  projectId,
  sessionId,
  swapCompare,
}: {
  baseline?: CompareSelectedTrace;
  candidate?: CompareSelectedTrace;
  canOpenComparison: boolean;
  clearCompare: (mode?: HistoryMode) => void;
  currentSessionDetailUrl: string;
  isBaselineLookupPending: boolean;
  isCandidateLookupPending: boolean;
  projectId?: string;
  sessionId: string;
  swapCompare: (mode?: HistoryMode) => void;
}) {
  const compareSearch = buildCompareSearchParams(projectId, baseline?.id, candidate?.id).toString();
  const compareHref = compareSearch
    ? `/sessions/${sessionId}/compare?${compareSearch}`
    : `/sessions/${sessionId}/compare`;
  const hasRunningSelection =
    (baseline && !isTerminalTraceStatus(baseline.status)) ||
    (candidate && !isTerminalTraceStatus(candidate.status));
  const isLookupPending = isBaselineLookupPending || isCandidateLookupPending;

  return (
    <section
      aria-label="Compare selection"
      className="sticky top-0 z-20 border-b border-line bg-panel px-5 py-3"
    >
      <div className="flex flex-col gap-3 xl:flex-row xl:items-end xl:justify-between">
        <div className="grid gap-2 sm:grid-cols-2 xl:w-[40rem]">
          <CompareSelectionCard isPending={isBaselineLookupPending} label="Baseline" trace={baseline} />
          <CompareSelectionCard
            isPending={isCandidateLookupPending}
            label="Candidate"
            trace={candidate}
          />
        </div>

        <div className="flex flex-wrap gap-1.5">
          <Btn kind="ghost" size="sm" type="button" onClick={() => swapCompare()}>
            Swap
          </Btn>
          <Btn kind="ghost" size="sm" type="button" onClick={() => clearCompare()}>
            Clear
          </Btn>
          {canOpenComparison ? (
            <Link
              to={compareHref}
              state={{ returnTo: currentSessionDetailUrl }}
              className="inline-flex h-7 items-center justify-center rounded-[3px] bg-fg px-2.5 text-xs font-semibold text-ground"
            >
              Open comparison
            </Link>
          ) : (
            <Btn
              disabled
              kind="secondary"
              size="sm"
              title={
                hasRunningSelection
                  ? 'Both selected traces must be terminal before comparison can open'
                  : 'Both selections must resolve before comparison can open'
              }
            >
              Open comparison
            </Btn>
          )}
        </div>
      </div>

      {isLookupPending || hasRunningSelection ? (
        <p className="mt-2 text-xs text-fg-2">
          {isLookupPending
            ? 'Resolving selected trace details...'
            : 'Running traces stay visible here, but comparison remains disabled until they finish.'}
        </p>
      ) : null}
    </section>
  );
}

function CompareSelectionCard({
  label,
  trace,
  isPending,
}: {
  label: string;
  trace?: CompareSelectedTrace;
  isPending: boolean;
}) {
  return (
    <div className="rounded-[3px] border border-line bg-ground px-3 py-2">
      <p className="text-[11px] uppercase tracking-[0.04em] text-fg-3">{label}</p>
      {isPending ? (
        <p className="mt-1 text-xs text-fg-2">Loading trace...</p>
      ) : trace ? (
        <div className="mt-1">
          <div className="flex flex-wrap items-center gap-2 text-xs">
            <p className="font-mono font-medium text-fg">
              <TraceName name={trace.name} />
            </p>
            <StatusPill status={trace.status} />
          </div>
          {trace.trace_id ? (
            <p className="mt-0.5 font-mono text-[11px] text-fg-3">{trace.trace_id}</p>
          ) : null}
        </div>
      ) : (
        <p className="mt-1 text-xs text-fg-2">No trace selected</p>
      )}
    </div>
  );
}

export function CompareRoleButton({
  label,
  disabled,
  isSelected,
  onClick,
  title,
}: {
  label: string;
  disabled: boolean;
  isSelected: boolean;
  onClick: () => void;
  title?: string;
}) {
  return (
    <button
      type="button"
      disabled={disabled}
      onClick={onClick}
      title={title}
      aria-pressed={isSelected}
      className={`rounded-[3px] border px-2 py-0.5 text-[11px] ${
        disabled
          ? 'cursor-not-allowed border-line text-fg-3'
          : isSelected
            ? 'border-accent bg-accent-bg font-medium text-accent'
            : 'border-line text-fg-2 hover:bg-hover hover:text-fg'
      }`}
    >
      {label}
    </button>
  );
}
