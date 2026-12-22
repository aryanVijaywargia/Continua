import { useState, type ReactNode } from 'react';
import type { CodingDecisionRequest } from '../../../api/coding';
import { ReasonForm } from '../findings/ReasonForm';
import { Action, QUIET_ACTION } from '../kit';
import { useDecideCoding } from '../queries';
import { CopyChange } from './CopyChange';
import { useOnSaved } from './saved';
import type { Reason } from './useSuggestions';

/** What the person does with a suggestion: one decision for all that asks for the change. */
export function Decide({
  canApply = true,
  change,
  children,
  reasons,
}: {
  /** False for a skill to make, because its page asks for the name. */
  canApply?: boolean;
  /** The text to copy, for a change that is one. */
  change?: string;
  /** What else the person can do with it, before the decisions. */
  children?: ReactNode;
  reasons: readonly Reason[];
}) {
  const [asking, setAsking] = useState(false);
  const decide = useDecideCoding();
  const onSaved = useOnSaved();
  const ids = reasons.map(({ finding, id }) => finding?.id ?? id);
  const save = (decision: Pick<CodingDecisionRequest, 'reason' | 'state'>) =>
    decide.mutate({ ...decision, ids }, { onSuccess: () => onSaved({ ...decision, ids }) });
  return (
    <div className="mt-5">
      {asking ? (
        <div className="max-w-[480px]">
          <ReasonForm
            busy={decide.isPending}
            label="Why is this not useful?"
            onCancel={() => setAsking(false)}
            onSave={(reason) => save({ state: 'rejected', reason })}
          />
        </div>
      ) : (
        <div className="flex flex-wrap items-center gap-2">
          {change ? <CopyChange change={change} /> : null}
          {children}
          {canApply ? (
            <Action busy={decide.isPending} onClick={() => save({ state: 'applied' })}>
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
