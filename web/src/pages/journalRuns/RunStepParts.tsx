import type { RunStep } from '../../api/client';
import { StatusPill } from '../../components/ui/StatusPill';
import { formatDuration } from '../../utils/format';
import { runStepDurationMs, runStepName, runStepUndo } from './journalRunsView';

/** A step's status. A call that returned an error result counts as failed, as in its span. */
export function RunStepStatus({ step }: { step: RunStep }) {
  return step.status === 'completed' && step.is_error ? (
    <StatusPill className="text-xs" label="Error result" status="FAILED" />
  ) : (
    <StatusPill className="text-xs" status={step.status} />
  );
}

/**
 * "write", "edited arguments" when a person edited them at a gate, and "resumed" when a later pass
 * of the run got the recorded result.
 */
export function RunStepTraits({ step }: { step: RunStep }) {
  return (
    <>
      <span>{step.kind === 'undo' ? `undo of step ${step.compensates_seq}` : step.effect}</span>
      {step.effective_input ? (
        <>
          {' '}
          <span title="A person edited the arguments of this call before it ran.">
            edited arguments
          </span>
        </>
      ) : null}
      {step.resumed ? (
        <>
          {' '}
          <span title="A later pass of the run got this step's recorded result. The call did not run again.">
            resumed
          </span>
        </>
      ) : null}
    </>
  );
}

/** The seq, name, traits, duration and status of a step: three cells of the caller's grid. */
export function RunStepSummary({ nowMs, step }: { nowMs: number; step: RunStep }) {
  const durationMs = runStepDurationMs(step, nowMs);
  const undo = runStepUndo(step);
  return (
    <>
      <span className="font-mono text-fg-3">{step.seq}</span>{' '}
      <span className="flex min-w-0 flex-col gap-px">
        <span className="font-mono text-fg [overflow-wrap:anywhere]">{runStepName(step)}</span>{' '}
        <span className="flex flex-wrap gap-x-2 text-fg-2">
          <RunStepTraits step={step} />{' '}
          {durationMs !== null ? <span className="font-mono">{formatDuration(durationMs)}</span> : null}
        </span>
        {undo ? (
          <span className="line-clamp-3 text-fg-2 [overflow-wrap:anywhere]" title={undo}>
            {undo}
          </span>
        ) : null}
      </span>{' '}
      <RunStepStatus step={step} />
    </>
  );
}
