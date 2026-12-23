import { useId, useState } from 'react';
import { useMutation } from '@tanstack/react-query';
import {
  settleUndo,
  type RunDetail,
  type UndoDoneRequest,
  type UndoPlan,
  type UndoPlanItem,
} from '../../api/client';
import { CopyButton } from '../../components/CopyButton';
import { Btn } from '../../components/DebuggerKit';
import { queryErrorMessage } from '../traceDetail/queryError';
import { ActionDialog } from './ActionDialog';
import { GateDialog } from './GateDialog';
import { isUndoGate } from './gateChoices';
import { UndoItems } from './UndoItems';
import { currentUndoItem, isSdkUndo, undoItemName } from './undoView';
import { useRefreshUndo, useUndoPlan } from './useUndoPlan';

type HandOutcome = 'done' | 'skipped';

/** The undo of the run: how far it is, what it waits for, and the checklist of its steps. */
export function RunUndo({ run }: { run: RunDetail }) {
  const query = useUndoPlan(run);
  const refresh = useRefreshUndo();
  const [settling, setSettling] = useState<{ seq: number; outcome: HandOutcome } | null>(null);
  const [decidingId, setDecidingId] = useState<string | null>(null);
  const retry = useMutation({
    mutationFn: (seq: number) => settleUndo(run.id, seq, { outcome: 'retry' }),
    onSettled: refresh,
  });
  const plan = query.data;
  if (!plan) {
    return query.error ? (
      <p role="alert" className="m-0 text-xs text-err">
        Could not load the undo of this run: {queryErrorMessage(query.error)}
      </p>
    ) : null;
  }
  if (plan.items.length === 0) {
    return null;
  }
  const settled = plan.items.find((item) => item.seq === settling?.seq);
  const deciding = run.gates.find((gate) => gate.id === decidingId && gate.status === 'pending');

  const settle = (seq: number, outcome: HandOutcome) => {
    retry.reset();
    setSettling({ seq, outcome });
  };

  const actions = (item: UndoPlanItem) => {
    const waits = item.blocks_plan || item.state === 'queued';
    if (!waits) {
      return null;
    }
    const gate = run.gates.find(({ id, status }) => id === item.gate_id && status === 'pending');
    const hasFailed = item.state === 'failed';
    return (
      <div className="flex flex-wrap gap-2 pt-1">
        {gate ? (
          <ItemButton item={item} label="Decide" onClick={() => setDecidingId(gate.id)} />
        ) : null}
        {hasFailed || (item.state === 'in_doubt' && item.compensation_seq && !gate) ? (
          <ItemButton
            disabled={retry.isPending}
            item={item}
            label="Retry"
            onClick={() => retry.mutate(item.seq)}
          />
        ) : null}
        {isCallRunning(run, item) ? null : (
          <ItemButton
            item={item}
            label="Mark as done"
            onClick={() => settle(item.seq, 'done')}
          />
        )}
        <ItemButton
          item={item}
          label="Skip"
          onClick={() => settle(item.seq, 'skipped')}
        />
      </div>
    );
  };

  return (
    <section aria-label="Undo" className="grid gap-1.5 text-xs">
      <h3 className="m-0 text-[11px] uppercase tracking-[0.04em] text-fg-3">
        Undo · {plan.items.filter((item) => item.state === 'done').length} of {plan.items.length} done
      </h3>
      <UndoProgress plan={plan} run={run} />
      {retry.error ? (
        <p role="alert" className="m-0 text-err">
          Could not retry the undo: {queryErrorMessage(retry.error)}
        </p>
      ) : null}
      <UndoItems actions={actions} items={plan.items} label="Steps of the undo" />
      {settled && settling ? (
        <SettleDialog
          item={settled}
          outcome={settling.outcome}
          runId={run.id}
          onClose={() => setSettling(null)}
        />
      ) : null}
      {deciding ? (
        <GateDialog
          forUndo={isUndoGate(run, deciding)}
          gate={deciding}
          sourceRunId={run.source_run_id}
          onClose={() => setDecidingId(null)}
        />
      ) : null}
    </section>
  );
}

function ItemButton({
  disabled,
  item,
  label,
  onClick,
}: {
  disabled?: boolean;
  item: UndoPlanItem;
  label: string;
  onClick: () => void;
}) {
  return (
    <Btn
      kind="secondary"
      size="sm"
      type="button"
      aria-label={`${label}: undo of step ${item.seq}`}
      disabled={disabled}
      onClick={onClick}
    >
      {label}
    </Btn>
  );
}

/** True while the call that the item undoes has not ended: nobody can have undone it. */
function isCallRunning(run: RunDetail, item: UndoPlanItem): boolean {
  return run.steps.some((step) => step.seq === item.seq && step.status === 'running');
}

/** What the undo waits for now. */
function UndoProgress({ plan, run }: { plan: UndoPlan; run: RunDetail }) {
  const current = currentUndoItem(plan);
  if (!current) {
    return (
      <p role="status" className="m-0 text-fg-2">
        The undo has ended.
      </p>
    );
  }
  if (current.blocks_plan) {
    const decided = run.gates.some((gate) => gate.id === current.gate_id && gate.status === 'approved');
    return (
      <p role="status" className="m-0 text-warn">
        {isCallRunning(run, current)
          ? `The undo waits until the call of step ${current.seq} ends.`
          : decided
            ? `The undo waits until the agent makes the call of step ${current.seq} again, as you decided.`
            : `The undo stopped at step ${current.seq} and waits for you.`}
      </p>
    );
  }
  if (current.state === 'running' || current.executor_live !== false) {
    return (
      <p role="status" className="m-0 text-fg-2">
        The undo runs.
      </p>
    );
  }
  if (isSdkUndo(current) || !plan.cli_command) {
    return (
      <p role="status" className="m-0 text-warn">
        Step {current.seq} waits for the program that made this run: only it can make this call. You
        can also undo the step yourself, and mark it as done.
      </p>
    );
  }
  if (!current.upstream_executor_id) {
    return (
      <p role="status" className="m-0 text-warn">
        Continua does not know which MCP server the run used for step {current.seq}, or the run used
        several. Undo the step yourself and mark it as done, or skip it.
      </p>
    );
  }
  return (
    <div className="grid gap-1.5">
      <p role="status" className="m-0 text-warn">
        Step {current.seq} waits for the MCP server{' '}
        <span className="font-mono">{current.undo_spec?.server}</span>. Open an agent that has it in the
        same directory, or run this command in a terminal:
      </p>
      <pre
        aria-label="Undo command"
        className="m-0 whitespace-pre-wrap rounded-[3px] border border-line bg-code px-3 py-2 font-mono text-xs [overflow-wrap:anywhere]"
      >
        {plan.cli_command}
      </pre>
      <CopyButton
        className="justify-self-start text-xs text-accent hover:underline"
        idleLabel="Copy command"
        value={plan.cli_command}
      />
    </div>
  );
}

/** Ticks one item as undone by hand, or skips it, with a note. */
function SettleDialog({
  item,
  onClose,
  outcome,
  runId,
}: {
  item: UndoPlanItem;
  onClose: () => void;
  outcome: HandOutcome;
  runId: string;
}) {
  const refresh = useRefreshUndo();
  const [note, setNote] = useState('');
  const noteId = useId();
  const mutation = useMutation({
    mutationFn: (request: UndoDoneRequest) => settleUndo(runId, item.seq, request),
    onSettled: refresh,
    onSuccess: onClose,
  });
  const done = outcome === 'done';
  return (
    <ActionDialog
      title={done ? `Mark step ${item.seq} as undone` : `Skip the undo of step ${item.seq}`}
      onClose={onClose}
      onSubmit={() => mutation.mutate({ outcome, ...(note.trim() ? { note: note.trim() } : {}) })}
      footer={
        <>
          <Btn kind="secondary" type="button" onClick={onClose}>
            Cancel
          </Btn>
          <Btn kind="primary" type="submit" disabled={mutation.isPending}>
            {done ? 'Mark as done' : 'Skip'}
          </Btn>
        </>
      }
    >
      <p className="m-0">
        {done
          ? 'Say so only when you undid the step yourself, or saw that it is undone. The undo goes on with the next step.'
          : item.undo_spec
            ? 'Continua leaves the step as it is, and the undo goes on with the next step. You can undo the step again after this undo has ended.'
            : 'Continua leaves the step as it is, and the undo goes on with the next step.'}
      </p>
      <p className="m-0 font-mono text-xs [overflow-wrap:anywhere]">
        {item.seq} {undoItemName(item)}
      </p>
      {item.instruction ? (
        <p className="m-0 whitespace-pre-wrap text-fg-2 [overflow-wrap:anywhere]">{item.instruction}</p>
      ) : null}
      <div className="grid gap-1.5">
        <label htmlFor={noteId} className="text-xs font-medium">
          Note (optional)
        </label>
        <textarea
          id={noteId}
          className="app-input min-h-[3.5rem] w-full rounded-md border border-[var(--c-border)] bg-[var(--c-surface)] px-3 py-2 text-xs"
          maxLength={4096}
          value={note}
          onChange={(event) => setNote(event.target.value)}
        />
      </div>
      {mutation.error ? (
        <p role="alert" className="m-0 text-err">
          Could not store it: {queryErrorMessage(mutation.error)}
        </p>
      ) : null}
    </ActionDialog>
  );
}
