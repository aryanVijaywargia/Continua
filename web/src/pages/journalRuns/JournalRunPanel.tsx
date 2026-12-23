import { useState } from 'react';
import { Link, type To } from 'react-router-dom';
import { GitFork, PencilLine, Undo2 } from 'lucide-react';
import { isRecordNotFoundError, type RunDetail, type RunStep } from '../../api/client';
import { ClampedContent } from '../../components/trace/ClampedContent';
import { DateTime } from '../../components/ui/DateTime';
import { LoadErrorState } from '../../components/ui/PageState';
import { StatusPill } from '../../components/ui/StatusPill';
import { calculateDuration, formatDuration } from '../../utils/format';
import { appendProjectToPath } from '../../utils/projectSearchParams';
import { CloseButton, SelectedRunFrame } from '../engineRuns/SelectedRunFrame';
import { queryErrorMessage } from '../traceDetail/queryError';
import { ForkDialog } from './ForkDialog';
import { InDoubtNotice } from './InDoubtNotice';
import { InactiveRunNote } from './InactiveRunNote';
import { RUN_ORIGIN_LABELS, isUndoableStep, lastActivityMs, stepHasOutcome } from './journalRunsView';
import { ArmedForks, ForkLineage, StartedForks } from './RunForks';
import { RunGates } from './RunGates';
import { RunStepSummary } from './RunStepParts';
import { RunUndo } from './RunUndo';
import { UndoDialog } from './UndoDialog';
import { useJournalRun } from './useJournalRun';

/**
 * The selected run: identity, forks, gates, the steps in doubt, and every step with its fork
 * actions.
 */
export function JournalRunPanel({
  listReady,
  onClose,
  projectId,
  returnTo,
  runId,
  runTo,
}: {
  /** False until the list has its first answer: its rows push the panel down. */
  listReady: boolean;
  onClose: () => void;
  projectId?: string;
  returnTo: string;
  runId: string;
  /** This page with another run selected. */
  runTo: (runId: string) => To;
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
          runTo={runTo}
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
  runTo,
}: {
  nowMs: number;
  onClose: () => void;
  projectId?: string;
  returnTo: string;
  run: RunDetail;
  runTo: (runId: string) => To;
}) {
  const tracePath = `/traces/${run.trace_id}`;
  const [forking, setForking] = useState<{ seq: number; editOutput: boolean } | null>(null);
  const forkStep = forking && run.steps.find((step) => step.seq === forking.seq);
  const [undoing, setUndoing] = useState<number | null>(null);
  const undoStep = run.steps.find((step) => step.seq === undoing);
  const lastWrite = run.steps.filter(isUndoableStep).at(-1)?.seq ?? 0;
  // An armed run has no step of its own to fork from: the server refuses it.
  const canFork = run.status !== 'armed';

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
            {formatDuration(
              calculateDuration(
                run.created_at,
                run.ended_at,
                run.status === 'inactive' ? lastActivityMs(run) : nowMs
              )
            )}
          </dd>
        </dl>
        {run.status === 'inactive' ? <InactiveRunNote run={run} /> : null}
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
        <ForkLineage projectId={projectId} run={run} runTo={runTo} />
        <ArmedForks run={run} runTo={runTo} />
        <StartedForks projectId={projectId} run={run} runTo={runTo} />
        <RunGates run={run} runTo={runTo} />
        <RunUndo run={run} />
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
              <li
                key={step.seq}
                className={`flex items-start border-t border-line ${
                  step.status === 'in_doubt' ? 'bg-warn-bg' : ''
                }`}
              >
                <Link
                  className="grid min-w-0 flex-1 grid-cols-[1.75rem_minmax(0,1fr)_auto] items-start gap-x-2 py-2 pl-4 pr-2 text-xs hover:bg-hover"
                  state={{ returnTo, openStep: true }}
                  to={appendProjectToPath(
                    `${tracePath}?span=${encodeURIComponent(step.span_id)}`,
                    projectId
                  )}
                >
                  <RunStepSummary nowMs={nowMs} step={step} />
                </Link>
                {canFork && step.kind !== 'undo' ? (
                  <StepActions
                    canUndo={step.seq <= lastWrite}
                    step={step}
                    onUndo={() => setUndoing(step.seq)}
                    onFork={(editOutput) => setForking({ seq: step.seq, editOutput })}
                  />
                ) : null}
              </li>
            ))}
          </ol>
        )}
      </section>
      {forkStep ? (
        <ForkDialog
          editOutput={forking.editOutput}
          run={run}
          runTo={runTo}
          step={forkStep}
          onClose={() => setForking(null)}
        />
      ) : null}
      {undoStep ? (
        <UndoDialog run={run} step={undoStep} onClose={() => setUndoing(null)} />
      ) : null}
    </>
  );
}

/**
 * Fork from here, Edit output and fork for a step with a result, and Undo when the step or a later
 * one is a write.
 */
function StepActions({
  canUndo,
  onFork,
  onUndo,
  step,
}: {
  canUndo: boolean;
  onFork: (editOutput: boolean) => void;
  onUndo: () => void;
  step: RunStep;
}) {
  const button =
    'inline-flex h-7 w-7 items-center justify-center rounded-[3px] text-fg-3 hover:bg-hover hover:text-fg';
  return (
    <span className="flex shrink-0 gap-0.5 py-1.5 pr-3">
      <button
        type="button"
        aria-label={`Fork from step ${step.seq}`}
        className={button}
        title="Fork from here"
        onClick={() => onFork(false)}
      >
        <GitFork aria-hidden="true" className="h-3.5 w-3.5" />
      </button>
      {stepHasOutcome(step) ? (
        <button
          type="button"
          aria-label={`Edit the output of step ${step.seq} and fork`}
          className={button}
          title="Edit output and fork"
          onClick={() => onFork(true)}
        >
          <PencilLine aria-hidden="true" className="h-3.5 w-3.5" />
        </button>
      ) : null}
      {canUndo ? (
        <button
          type="button"
          aria-label={isUndoableStep(step) ? `Undo step ${step.seq}` : `Undo from step ${step.seq}`}
          className={button}
          title={isUndoableStep(step) ? 'Undo this step, or from here' : 'Undo from here'}
          onClick={onUndo}
        >
          <Undo2 aria-hidden="true" className="h-3.5 w-3.5" />
        </button>
      ) : null}
    </span>
  );
}
