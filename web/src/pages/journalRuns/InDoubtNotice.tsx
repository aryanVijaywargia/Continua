import { AlertTriangle } from 'lucide-react';
import type { RunStep } from '../../api/client';
import { plural } from '../engineRuns/engineRunsView';
import { runStepName } from './journalRunsView';

/**
 * Names the calls of the agent in doubt and says what that means for the user. Renders nothing
 * when the run has none. An undo in doubt is in the undo of the run (RunUndo).
 */
export function InDoubtNotice({
  className = '',
  onOpenStep,
  steps,
}: {
  className?: string;
  /** Makes each step name a button that opens the step. */
  onOpenStep?: (spanId: string) => void;
  steps: RunStep[];
}) {
  const inDoubt = steps.filter((step) => step.status === 'in_doubt' && step.kind !== 'undo');
  if (inDoubt.length === 0) {
    return null;
  }
  const one = inDoubt.length === 1;

  return (
    <section
      aria-label="Steps in doubt"
      className={`border-warn-line bg-warn-bg py-2.5 text-xs leading-5 text-fg ${className}`}
    >
      <h3 className="m-0 flex items-center gap-1.5 font-medium text-warn">
        <AlertTriangle aria-hidden="true" className="h-3.5 w-3.5" strokeWidth={1.5} />
        {plural(inDoubt.length, 'step', 'steps')} in doubt
      </h3>
      <ul className="m-0 list-none p-0 font-mono">
        {inDoubt.map((step) => {
          const label = `${step.seq} ${runStepName(step)}`;
          return (
            <li key={step.seq} className="break-words">
              {onOpenStep ? (
                <button
                  type="button"
                  aria-label={`Open step ${label}`}
                  className="text-left text-accent hover:underline"
                  onClick={() => onOpenStep(step.span_id)}
                >
                  {label}
                </button>
              ) : (
                label
              )}
            </li>
          );
        })}
      </ul>
      <p className="m-0">
        {one
          ? 'This write may have run, but Continua did not get its result. It does not run again: Continua denies the same call in this run until the result arrives. Look in the system that the tool writes to, and see if the change is there.'
          : 'These writes may have run, but Continua did not get their results. They do not run again: Continua denies the same calls in this run until the results arrive. Look in the systems that the tools write to, and see if the changes are there.'}
      </p>
    </section>
  );
}
