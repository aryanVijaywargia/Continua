import { useState } from 'react';
import { Link } from 'react-router-dom';
import { isRecordNotFoundError, type RunDetail, type RunStep } from '../../api/client';
import { ClampedContent } from '../../components/trace/ClampedContent';
import { DateTime } from '../../components/ui/DateTime';
import { LoadErrorState } from '../../components/ui/PageState';
import { StatusPill } from '../../components/ui/StatusPill';
import { calculateDuration, formatDuration } from '../../utils/format';
import { appendProjectToPath } from '../../utils/projectSearchParams';
import { CloseButton, SelectedRunFrame } from '../engineRuns/SelectedRunFrame';
import { queryErrorMessage } from '../traceDetail/queryError';
import { InDoubtNotice } from './InDoubtNotice';
import { RUN_ORIGIN_LABELS, runStepDurationMs, runStepName } from './journalRunsView';
import { RunStepStatus, RunStepTraits } from './RunStepParts';
import { useJournalRun } from './useJournalRun';

/** The selected run: identity, the steps in doubt, and every step. */
export function JournalRunPanel({
  listReady,
  onClose,
  projectId,
  returnTo,
  runId,
}: {
  /** False until the list has its first answer: its rows push the panel down. */
  listReady: boolean;
  onClose: () => void;
  projectId?: string;
  returnTo: string;
  runId: string;
}) {
  const runQuery = useJournalRun(runId);
  const [retries, setRetries] = useState(0);
  // A new try clears the error of the query. The panel keeps it until the run is there, so
  // the Retry button stays and keeps the focus.
  const [error, setError] = useState(runQuery.error);
  if (runQuery.error && runQuery.error !== error) {
    setError(runQuery.error);
  }

  return (
    <SelectedRunFrame
      ready={listReady && !runQuery.isPending}
      // A retry brings the run into view like a new selection.
      selectedId={`${runId} ${retries}`}
    >
      {runQuery.data ? (
        <RunDetails
          nowMs={runQuery.dataUpdatedAt}
          projectId={projectId}
          returnTo={returnTo}
          run={runQuery.data}
          onClose={onClose}
        />
      ) : (
        <div className="flex items-start gap-2 px-4 py-3.5">
          {!error ? (
            <p className="m-0 flex-1 text-sm text-fg-2">Loading the run…</p>
          ) : isRecordNotFoundError(error) ? (
            <div className="flex-1 text-sm">
              <h2 className="m-0 font-medium text-fg">Run not found</h2>
              <p className="m-0 text-fg-2">
                This run does not exist in this project, or it was removed.
              </p>
            </div>
          ) : (
            <LoadErrorState
              className="min-w-0 flex-1"
              onRetry={() => {
                void runQuery.refetch();
                setRetries((count) => count + 1);
              }}
            >
              {runQuery.isFetching
                ? 'Loading the run…'
                : `Could not load the run: ${queryErrorMessage(error)}`}
            </LoadErrorState>
          )}
          <CloseButton onClick={onClose} />
        </div>
      )}
    </SelectedRunFrame>
  );
}

function RunDetails({
  nowMs,
  onClose,
  projectId,
  returnTo,
  run,
}: {
  nowMs: number;
  onClose: () => void;
  projectId?: string;
  returnTo: string;
  run: RunDetail;
}) {
  const tracePath = `/traces/${run.trace_id}`;

  return (
    <>
      <section className="flex flex-col gap-2.5 border-b border-line px-4 py-3.5">
        <div className="flex items-center gap-2">
          <h2 className="m-0 min-w-0 flex-1 truncate font-mono text-sm font-medium text-fg">
            {run.name}
          </h2>
          <StatusPill className="text-xs" status={run.status} />
          <CloseButton onClick={onClose} />
        </div>
        <dl className="m-0 grid grid-cols-[96px_minmax(0,1fr)] gap-x-3 gap-y-1 font-mono text-xs">
          <dt className="text-fg-3">run id</dt>
          <dd className="m-0 [overflow-wrap:anywhere]">{run.id}</dd>
          <dt className="text-fg-3">origin</dt>
          <dd className="m-0">{RUN_ORIGIN_LABELS[run.origin]}</dd>
          <dt className="text-fg-3">started</dt>
          <dd className="m-0">
            <DateTime value={run.created_at} />
          </dd>
          <dt className="text-fg-3">duration</dt>
          <dd className="m-0">
            {formatDuration(calculateDuration(run.created_at, run.ended_at, nowMs))}
          </dd>
        </dl>
        {run.error ? (
          <ClampedContent label="error">
            <p className="m-0 whitespace-pre-wrap rounded-[3px] border border-err-line bg-err-bg px-3 py-2 font-mono text-xs text-err [overflow-wrap:anywhere]">
              {run.error}
            </p>
          </ClampedContent>
        ) : null}
        <Link
          className="self-start rounded-[3px] border border-line-strong px-3 py-[5px] text-[13px] text-fg hover:bg-hover"
          state={{ returnTo }}
          to={appendProjectToPath(tracePath, projectId)}
        >
          Open trace
        </Link>
        <InDoubtNotice className="rounded-[3px] border px-3" steps={run.steps} />
      </section>

      <section className="py-3.5">
        <h3 className="m-0 px-4 pb-1.5 text-[11px] uppercase tracking-[0.04em] text-fg-3">
          Steps · {run.steps.length}
        </h3>
        {run.steps.length === 0 ? (
          <p className="m-0 px-4 text-xs text-fg-2">This run has made no calls yet.</p>
        ) : (
          <ol aria-label="Run steps" className="m-0 list-none p-0">
            {run.steps.map((step) => (
              <li key={step.seq}>
                <Link
                  className={`grid grid-cols-[1.75rem_minmax(0,1fr)_auto] items-start gap-x-2 border-t border-line px-4 py-2 text-xs hover:bg-hover ${
                    step.status === 'in_doubt' ? 'bg-warn-bg' : ''
                  }`}
                  state={{ returnTo, openStep: true }}
                  to={appendProjectToPath(
                    `${tracePath}?span=${encodeURIComponent(step.span_id)}`,
                    projectId
                  )}
                >
                  <StepRow nowMs={nowMs} step={step} />
                </Link>
              </li>
            ))}
          </ol>
        )}
      </section>
    </>
  );
}

function StepRow({ nowMs, step }: { nowMs: number; step: RunStep }) {
  const durationMs = runStepDurationMs(step, nowMs);
  return (
    <>
      <span className="font-mono text-fg-3">{step.seq}</span>{' '}
      <span className="flex min-w-0 flex-col gap-px">
        <span className="font-mono text-fg [overflow-wrap:anywhere]">{runStepName(step)}</span>{' '}
        <span className="flex flex-wrap gap-x-2 text-fg-2">
          <RunStepTraits step={step} />{' '}
          {durationMs !== null ? <span className="font-mono">{formatDuration(durationMs)}</span> : null}
        </span>
      </span>{' '}
      <RunStepStatus step={step} />
    </>
  );
}
