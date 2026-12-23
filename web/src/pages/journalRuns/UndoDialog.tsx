import { useState, type ReactNode } from 'react';
import { useMutation, useQuery } from '@tanstack/react-query';
import { undoRun, type RunDetail, type RunStep, type UndoRequest } from '../../api/client';
import { Btn } from '../../components/DebuggerKit';
import { plural } from '../engineRuns/engineRunsView';
import { queryErrorMessage } from '../traceDetail/queryError';
import { ActionDialog } from './ActionDialog';
import { isUndoableStep, runStepName } from './journalRunsView';
import { UndoItems } from './UndoItems';
import { currentUndoItem } from './undoView';
import { useRefreshUndo, useUndoPlan } from './useUndoPlan';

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
  const refresh = useRefreshUndo();
  const canUndoStep = isUndoableStep(step);
  const [scope, setScope] = useState<Scope>(canUndoStep ? 'step' : 'from');
  // The steps that the user accepted as they stay. A plan that has others now asks again.
  const [accepted, setAccepted] = useState<string | null>(null);
  const selection: Partial<UndoRequest> = scope === 'step' ? { seqs: [step.seq] } : { from_seq: step.seq };
  const preview = useQuery({
    queryKey: ['journal-run-undo', run.id, 'preview', selection],
    queryFn: () => undoRun(run.id, { ...selection, dry_run: true }),
    gcTime: 0,
    staleTime: Infinity,
  });
  const plan = useUndoPlan(run).data;
  const mutation = useMutation({
    // The steps that the dialog shows: the run can have more by now.
    mutationFn: () =>
      undoRun(run.id, {
        seqs: fresh.map((item) => item.seq),
        acknowledge_cannot_undo: cannot.length > 0,
      }),
    onSettled: refresh,
    onSuccess: (plan) => {
      // A preview comes back when the server queued nothing: the run changed since the dialog read it.
      if (!plan.dry_run) {
        onClose();
      }
    },
  });

  const items = preview.data?.items ?? [];
  // A request keeps a step of an undo that has not ended as it is.
  const inUndo = plan && currentUndoItem(plan) ? plan.items.map((item) => item.seq) : [];
  const fresh = items.filter((item) => !inUndo.includes(item.seq));
  const cannot = fresh.filter((item) => item.state === 'cannot_undo');
  const cannotSeqs = cannot.map((item) => item.seq).join(' ');
  const hasWork = fresh.some((item) => ['planned', 'manual', 'in_doubt'].includes(item.state));
  const needsWord = hasWork && cannot.length > 0;
  const pickScope = (picked: Scope) => {
    mutation.reset();
    setScope(picked);
  };

  return (
    <ActionDialog
      title={scope === 'step' ? `Undo step ${step.seq}` : `Undo from step ${step.seq}`}
      onClose={onClose}
      onSubmit={() => mutation.mutate()}
      footer={
        <>
          <Btn kind="secondary" type="button" onClick={onClose}>
            Cancel
          </Btn>
          <Btn
            kind="primary"
            type="submit"
            disabled={
              mutation.isPending ||
              preview.isFetching ||
              !hasWork ||
              (needsWord && accepted !== cannotSeqs)
            }
          >
            {mutation.isPending ? 'Starting…' : 'Start undo'}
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

      {preview.isPending ? <p className="m-0 text-fg-2">Loading the plan…</p> : null}
      {preview.error ? (
        <p role="alert" className="m-0 text-err">
          Could not load the plan: {queryErrorMessage(preview.error)}
        </p>
      ) : null}
      {items.length > 0 ? (
        <section className="grid gap-2">
          <p className="m-0">
            {hasWork
              ? 'This is the order: the step that completed last comes first. The undo stops at a step that fails or that needs you.'
              : fresh.length < items.length
                ? 'These steps are in the undo of this run already. A step that you skip there can be undone again after that undo has ended.'
                : 'There is nothing new to undo in these steps.'}
          </p>
          <UndoItems items={items} label="Undo plan" />
        </section>
      ) : null}
      {hasWork && !run.ended_at ? (
        <p className="m-0 text-warn">
          The run has not ended: its agent can still make changes, also while the undo runs.
        </p>
      ) : null}
      {needsWord ? (
        <label className="flex items-start gap-2">
          <input
            type="checkbox"
            className="mt-1"
            checked={accepted === cannotSeqs}
            onChange={(event) => setAccepted(event.target.checked ? cannotSeqs : null)}
          />
          <span>
            I understand that {plural(cannot.length, 'step', 'steps')} (
            {cannot.map((item) => item.seq).join(', ')}) cannot be undone and{' '}
            {cannot.length === 1 ? 'stays' : 'stay'} as {cannot.length === 1 ? 'it is' : 'they are'}.
          </span>
        </label>
      ) : null}
      {mutation.data?.dry_run ? (
        <p role="alert" className="m-0 text-warn">
          The run changed, so nothing started. Look at the plan again.
        </p>
      ) : null}
      {mutation.error ? (
        <p role="alert" className="m-0 text-err">
          Could not start the undo: {queryErrorMessage(mutation.error)}
        </p>
      ) : null}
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
