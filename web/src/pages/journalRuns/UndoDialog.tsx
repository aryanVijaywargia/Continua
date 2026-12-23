import { useState, type ReactNode } from 'react';
import type { RunDetail, RunStep } from '../../api/client';
import { Btn } from '../../components/DebuggerKit';
import { ActionDialog } from './ActionDialog';
import { isUndoableStep, runStepName } from './journalRunsView';
import { UndoPreview } from './UndoPreview';
import { useUndoStart } from './useUndoStart';

type Scope = 'step' | 'from';

/**
 * "Undo this step" and "Undo from here" for one step (design 5.3): shows the plan first, and asks
 * for a word on each step that nothing can undo. The run panel shows the undo from then on.
 */
export function UndoDialog({
  onClose,
  run,
  step,
}: {
  onClose: () => void;
  run: RunDetail;
  step: RunStep;
}) {
  const canUndoStep = isUndoableStep(step);
  const [scope, setScope] = useState<Scope>(canUndoStep ? 'step' : 'from');
  const undo = useUndoStart(run, scope === 'step' ? { seqs: [step.seq] } : { from_seq: step.seq }, {
    onStarted: onClose,
  });
  const pickScope = (picked: Scope) => {
    undo.mutation.reset();
    setScope(picked);
  };

  return (
    <ActionDialog
      title={scope === 'step' ? `Undo step ${step.seq}` : `Undo from step ${step.seq}`}
      onClose={onClose}
      onSubmit={() => undo.mutation.mutate()}
      footer={
        <>
          <Btn kind="secondary" type="button" onClick={onClose}>
            Cancel
          </Btn>
          <Btn kind="primary" type="submit" disabled={!undo.canStart}>
            {undo.mutation.isPending ? 'Starting…' : 'Start undo'}
          </Btn>
        </>
      }
    >
      {canUndoStep ? (
        <fieldset className="m-0 grid gap-2 border-0 p-0">
          <legend className="mb-1.5 text-xs font-medium">What to undo</legend>
          <ScopeChoice checked={scope === 'step'} onPick={() => pickScope('step')}>
            Only step {step.seq}, <span className="font-mono">{runStepName(step)}</span>
          </ScopeChoice>
          <ScopeChoice checked={scope === 'from'} onPick={() => pickScope('from')}>
            From here: this step and each later write
          </ScopeChoice>
        </fieldset>
      ) : (
        <p className="m-0">Undoes each write from step {step.seq} on.</p>
      )}
      <UndoPreview run={run} undo={undo} />
    </ActionDialog>
  );
}

function ScopeChoice({
  checked,
  children,
  onPick,
}: {
  checked: boolean;
  children: ReactNode;
  onPick: () => void;
}) {
  return (
    <label className="flex items-start gap-2">
      <input type="radio" name="scope" className="mt-1" checked={checked} onChange={onPick} />
      <span>{children}</span>
    </label>
  );
}
