import type { RunStep } from '../../api/client';
import { StatusPill } from '../../components/ui/StatusPill';

/** A step's status. A call that returned an error result counts as failed, as in its span. */
export function RunStepStatus({ step }: { step: RunStep }) {
  return step.status === 'completed' && step.is_error ? (
    <StatusPill className="text-xs" label="Error result" status="FAILED" />
  ) : (
    <StatusPill className="text-xs" status={step.status} />
  );
}

/** "write", and "resumed" when a later pass of the run got the recorded result. */
export function RunStepTraits({ step }: { step: RunStep }) {
  return (
    <>
      <span>{step.effect}</span>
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
