import type { RunDetail } from '../../api/client';
import { Btn } from '../../components/DebuggerKit';
import { plural } from '../engineRuns/engineRunsView';
import { queryErrorMessage } from '../traceDetail/queryError';
import { UndoItems } from './UndoItems';
import type { useUndoStart } from './useUndoStart';

/** The plan of an undo that has not started, with the word on each step that nothing can undo. */
export function UndoPreview({
  run,
  undo,
}: {
  run: RunDetail;
  undo: ReturnType<typeof useUndoStart>;
}) {
  const { cannot, hasWork, items, mutation } = undo;
  return (
    <>
      {undo.preview.isPending && !undo.error ? <p className="m-0 text-fg-2">Loading the plan…</p> : null}
      {undo.error ? (
        <div className="flex flex-wrap items-center gap-2">
          <p role="alert" className="m-0 text-err">
            Could not load the plan: {queryErrorMessage(undo.error)}
          </p>
          <Btn kind="secondary" size="sm" type="button" onClick={undo.reload}>
            Load again
          </Btn>
        </div>
      ) : null}
      {items.length > 0 ? (
        <section className="grid gap-2">
          <p className="m-0">
            {hasWork
              ? 'This is the order: the step that completed last comes first. The undo stops at a step that fails or that needs you.'
              : undo.inUndo > 0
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
      {undo.needsWord ? (
        <label className="flex items-start gap-2">
          <input
            type="checkbox"
            className="mt-1"
            checked={undo.hasAccepted}
            onChange={(event) => undo.accept(event.target.checked)}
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
    </>
  );
}
