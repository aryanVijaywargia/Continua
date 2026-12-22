import { useState, type ReactNode } from 'react';
import { ReasonForm } from '../findings/ReasonForm';
import { Action, QUIET_ACTION } from '../kit';
import { useDecideCoding } from '../queries';
import type { Reason } from './useSuggestions';

/** What the person does with a suggestion: one decision for all that asks for the change. */
export function Decide({
  canApply = true,
  children,
  reasons,
}: {
  /** False for a skill to make, because its page asks for the name. */
  canApply?: boolean;
  /** What else the person can do with it, before the decisions. */
  children?: ReactNode;
  reasons: readonly Reason[];
}) {
  const [asking, setAsking] = useState(false);
  const decide = useDecideCoding();
  const ids = reasons.map(({ finding, id }) => finding?.id ?? id);
  return (
    <div className="mt-5">
      {asking ? (
        <div className="max-w-[480px]">
          <ReasonForm
            busy={decide.isPending}
            label="Why is this not useful?"
            onCancel={() => setAsking(false)}
            onSave={(reason) => decide.mutate({ ids, state: 'rejected', reason })}
          />
        </div>
      ) : (
        <div className="flex flex-wrap items-center gap-2">
          {children}
          {canApply ? (
            <Action
              busy={decide.isPending}
              onClick={() => decide.mutate({ ids, state: 'applied' })}
            >
              I applied this
            </Action>
          ) : null}
          <button
            type="button"
            className={`ml-auto ${QUIET_ACTION}`}
            onClick={() => setAsking(true)}
          >
            Dismiss
          </button>
        </div>
      )}
      {decide.isError ? (
        <p role="alert" className="m-0 mt-2 text-[13px] text-err">
          {decide.error.message}
        </p>
      ) : null}
    </div>
  );
}
