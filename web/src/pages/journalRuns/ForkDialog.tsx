import { useState } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { Link, type To } from 'react-router-dom';
import { AlertTriangle } from 'lucide-react';
import {
  forkRun,
  type ForkRunRequest,
  type ForkRunResponse,
  type RunDetail,
  type RunStep,
} from '../../api/client';
import { CopyButton } from '../../components/CopyButton';
import { Btn } from '../../components/DebuggerKit';
import { plural } from '../engineRuns/engineRunsView';
import { queryErrorMessage } from '../traceDetail/queryError';
import { ActionDialog, JsonField } from './ActionDialog';
import { formatJson, parseJson } from './jsonText';
import { forkCommandPrefix, runStepName } from './journalRunsView';
import { ForkStartHint } from './RunForks';
import { RunUndo } from './RunUndo';
import { UndoItems } from './UndoItems';
import { UndoPreview } from './UndoPreview';
import { useStepValue } from './usePayloadValue';
import { useRefreshUndo } from './useUndoPlan';
import { useUndoStart } from './useUndoStart';

/** The states of a write that changed something, or that may have. */
const HAPPENED: Array<RunStep['status']> = ['completed', 'running', 'in_doubt', 'replayed'];

/**
 * "Fork from here" and "Edit output and fork" for one step (design 3.6): arms a replay run of
 * the run through the step, with the step's output replaced in the second case. With "Undo the
 * steps after N first" it arms the fork only after that undo has ended (#605). The console
 * never starts the agent (decision D6): it shows the command that the server returns.
 */
export function ForkDialog({
  editOutput,
  onClose,
  run,
  runTo,
  step,
}: {
  editOutput: boolean;
  onClose: () => void;
  run: RunDetail;
  runTo: (runId: string) => To;
  step: RunStep;
}) {
  const queryClient = useQueryClient();
  const recorded = useStepValue(editOutput ? step : undefined, 'output');
  const [outputText, setOutputText] = useState<string | null>(null);
  const [fieldError, setFieldError] = useState<string | null>(null);
  const [undoFirst, setUndoFirst] = useState(false);
  const undo = useUndoStart(run, { from_seq: step.seq + 1 }, {
    enabled: undoFirst,
    keepSkipped: true,
  });
  const refreshUndo = useRefreshUndo();
  const mutation = useMutation({
    mutationFn: (request: ForkRunRequest) => forkRun(run.id, request),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['journal-runs'] }),
    // The server can know of a later write that this page has not read yet.
    onError: () => (undoFirst ? refreshUndo() : undefined),
  });
  const later = run.steps.filter(
    ({ effect, kind, seq }) => seq > step.seq && effect === 'write' && kind !== 'undo'
  );
  const laterWrites = later.filter(({ status }) => HAPPENED.includes(status));
  // An approval still runs these in this run: calls that wait, and writes in doubt, also undone ones.
  const undecided = later.filter(
    ({ seq }) =>
      !run.ended_at &&
      run.gates.some(
        (gate) => gate.run_id === run.id && gate.seq === seq && gate.status === 'pending'
      )
  );
  const waiting = undecided.filter(({ status }) => status !== 'in_doubt');
  const undoState = undoFirst ? undoStateOf(undo) : 'settled';
  const text = outputText ?? (recorded.value === undefined ? '' : formatJson(recorded.value));

  if (mutation.data) {
    return <ForkArmed fork={mutation.data} run={run} runTo={runTo} onClose={onClose} />;
  }

  const submit = () => {
    if (undoState === 'to_start') {
      undo.mutation.mutate();
      return;
    }
    const request: ForkRunRequest = { through_seq: step.seq, undo_after: undoFirst };
    if (editOutput) {
      const parsed = parseJson(text);
      if (!parsed) {
        setFieldError('The output must be valid JSON.');
        return;
      }
      request.overrides = [{ seq: step.seq, output: parsed.value }];
    }
    setFieldError(null);
    mutation.mutate(request);
  };

  return (
    <ActionDialog
      title={
        editOutput ? `Edit the output of step ${step.seq} and fork` : `Fork from step ${step.seq}`
      }
      onClose={onClose}
      footer={
        <>
          <Btn kind="secondary" type="button" onClick={onClose}>
            Cancel
          </Btn>
          <Btn
            kind="primary"
            type="button" // no form: the dialogs of RunUndo have one
            onClick={submit}
            disabled={
              undoState === 'to_start'
                ? !undo.canStart
                : undoState !== 'settled' ||
                  mutation.isPending ||
                  (editOutput && recorded.loading && outputText === null)
            }
          >
            {undoState === 'to_start'
              ? 'Start undo'
              : mutation.isPending
                ? 'Arming…'
                : 'Arm fork'}
          </Btn>
        </>
      }
    >
      <p className="m-0">
        The fork replays steps 1 to {step.seq} of this run: a call that matches one of them gets
        its recorded result, and nothing goes upstream. Calls after that run live.
      </p>
      {editOutput ? (
        <>
          {recorded.error ? (
            <p className="m-0 text-err">
              Could not load the output of step {step.seq}: {queryErrorMessage(recorded.error)}{' '}
              You can write the whole output yourself.
            </p>
          ) : null}
          {step.output?.truncated ? (
            <p className="m-0 text-warn">
              The recorded output is over 8 MiB and the journal kept only its start. Write the
              whole output.
            </p>
          ) : null}
          <JsonField
            error={fieldError}
            label={`Output of step ${step.seq} ${runStepName(step)} (JSON)`}
            help="The fork serves this output in place of the recorded one, once."
            value={text}
            onChange={setOutputText}
          />
        </>
      ) : null}
      {laterWrites.length > 0 ? (
        <section
          aria-label="Writes after this step"
          className="rounded-[3px] border border-warn-line bg-warn-bg px-3 py-2 text-xs"
        >
          <h3 className="m-0 flex items-center gap-1.5 font-medium text-warn">
            <AlertTriangle aria-hidden="true" className="h-3.5 w-3.5" strokeWidth={1.5} />
            Writes after step {step.seq} already happened
          </h3>
          <ul className="m-0 list-none p-0 font-mono">
            {laterWrites.map((write) => (
              <li key={write.seq}>
                {write.seq} {runStepName(write)}
              </li>
            ))}
          </ul>
          <p className="m-0">
            {undoFirst ? null : 'The fork does not undo them. '}If the fork makes the same calls again, it can repeat
            these changes.
          </p>
          <label className="mt-1.5 flex items-center gap-2">
            <input
              type="checkbox"
              checked={undoFirst}
              disabled={mutation.isPending || undo.mutation.isPending}
              onChange={(event) => {
                undo.mutation.reset();
                mutation.reset();
                setUndoFirst(event.target.checked);
              }}
            />
            Undo the steps after {step.seq} first
          </label>
        </section>
      ) : null}
      {waiting.length > 0 ? (
        <p className="m-0 text-warn">
          {waiting.map((call) => `Step ${call.seq} (${runStepName(call)})`).join(', ')}{' '}
          {waiting.length === 1
            ? 'waits for a decision and did not run. If you approve it, its agent can still run it in this run, also after you fork.'
            : 'wait for a decision and did not run. If you approve them, their agent can still run them in this run, also after you fork.'}
        </p>
      ) : null}
      {undoFirst ? (
        <UndoFirst
          laterWrites={laterWrites}
          run={run}
          runTo={runTo}
          seq={step.seq}
          state={undoState}
          undecided={undecided}
          undo={undo}
        />
      ) : null}
      <p className="m-0 text-fg-2">
        Continua does not start the agent. Arm the fork, then start the agent on it with the
        command that the next screen shows.
      </p>
      {mutation.error ? (
        <p role="alert" className="m-0 text-err">
          Could not arm the fork: {queryErrorMessage(mutation.error)}
        </p>
      ) : null}
    </ActionDialog>
  );
}

/**
 * How far the undo of the steps after the fork is: a step of it is still to start, or the undo
 * runs, or no step holds up the fork.
 */
function undoStateOf(
  undo: ReturnType<typeof useUndoStart>
): 'loading' | 'to_start' | 'runs' | 'settled' {
  if (!undo.preview.data || undo.error) {
    return 'loading';
  }
  if (undo.settled) {
    return 'settled';
  }
  return undo.toStart ? 'to_start' : 'runs';
}

/** The undo of the steps after the fork: its plan, then how far it is. */
function UndoFirst({
  laterWrites,
  run,
  runTo,
  seq,
  state,
  undecided,
  undo,
}: {
  laterWrites: RunStep[];
  run: RunDetail;
  runTo: (runId: string) => To;
  seq: number;
  state: ReturnType<typeof undoStateOf>;
  /** The later calls that wait for a decision: an approval runs them after the undo. */
  undecided: RunStep[];
  undo: ReturnType<typeof useUndoStart>;
}) {
  const replayed = laterWrites.filter((write) => write.status === 'replayed');
  const plan = undo.plan?.items.length ? <RunUndo run={run} /> : null;
  return (
    <section aria-label="Undo before the fork" className="grid gap-3">
      {replayed.length > 0 && run.source_run_id ? (
        <p className="m-0 text-warn">
          This run replayed {plural(replayed.length, 'step', 'steps')} (
          {replayed.map((write) => write.seq).join(', ')}) and did not make{' '}
          {replayed.length === 1 ? 'its call' : 'their calls'}. This undo leaves out what the calls
          changed: undo that in{' '}
          <Link className="text-accent hover:underline" to={runTo(run.source_run_id)}>
            the source run
          </Link>
          .
        </p>
      ) : null}
      {state === 'loading' || state === 'to_start' ? <UndoPreview run={run} undo={undo} /> : null}
      {state === 'runs' ? (
        <>
          <p role="status" className="m-0">
            You can arm the fork when the undo of the steps after {seq} has ended. To fork without
            it, clear the check mark: the undo goes on.
          </p>
          {plan}
        </>
      ) : null}
      {state === 'settled' ? (
        <>
          <p role="status" className="m-0">
            {undo.preview.data?.items.length
              ? `Nothing is left to undo after step ${seq}: each write is undone or skipped, or nothing can undo it.`
              : `No write after step ${seq} changed something in this run, so there is nothing to undo here.`}{' '}
            {undecided.length > 0
              ? `Decide on step ${undecided.map(({ seq: waits }) => waits).join(', ')} first${undecided.some(({ status }) => status === 'in_doubt') ? '.' : ', unless the agent of this run has stopped.'}`
              : 'You can arm the fork now.'}
          </p>
          {plan ?? <UndoItems items={undo.items} label="Undo plan" />}
        </>
      ) : null}
    </section>
  );
}

/** The armed fork and how to start the agent on it. */
function ForkArmed({
  fork,
  onClose,
  run,
  runTo,
}: {
  fork: ForkRunResponse;
  onClose: () => void;
  run: RunDetail;
  runTo: (runId: string) => To;
}) {
  const forkId = fork.run.id;

  return (
    <ActionDialog
      title="Fork armed"
      onClose={onClose}
      footer={
        <>
          <Link
            className="inline-flex h-8 items-center rounded-md border border-line-strong px-3 text-[13px] text-fg hover:bg-hover"
            to={runTo(forkId)}
            onClick={onClose}
          >
            Open the fork
          </Link>
          <Btn kind="primary" type="button" onClick={onClose}>
            Done
          </Btn>
        </>
      }
    >
      <p className="m-0">
        The fork <span className="font-mono [overflow-wrap:anywhere]">{forkId}</span> waits for
        an agent. It replays steps 1 to {fork.run.replay_through_seq ?? 'the last'} of this run.
      </p>
      {fork.launch_command ? (
        <div className="grid gap-1.5">
          <div className="flex items-center justify-between gap-2">
            <h3 className="m-0 text-xs font-medium">Start the agent on the fork</h3>
            <CopyButton
              className="text-xs text-accent hover:underline"
              idleLabel="Copy command"
              value={fork.launch_command}
            />
          </div>
          <pre
            aria-label="Launch command"
            className="m-0 whitespace-pre-wrap rounded-[3px] border border-line bg-code px-3 py-2 font-mono text-xs [overflow-wrap:anywhere]"
          >
            {fork.launch_command}
          </pre>
          <p className="m-0 text-xs text-fg-2">
            Run it in a terminal. Continua does not run it for you.
          </p>
        </div>
      ) : (
        <section
          aria-label="No launch command"
          className="grid gap-1.5 rounded-[3px] border border-line px-3 py-2 text-xs"
        >
          <p className="m-0">
            The server gives no launch command: this run has no recorded command, or a part of
            the command was not recorded because it can hold a secret. Start the agent on the fork
            yourself with <ForkStartHint runId={forkId} />.
          </p>
          <CopyButton
            className="self-start text-xs text-accent hover:underline"
            idleLabel="Copy the start of the command"
            value={forkCommandPrefix(forkId)}
          />
        </section>
      )}
      {run.origin === 'gateway' ? (
        <p className="m-0 text-fg-2">
          Then give the agent the same task. Continua cannot send its prompt again.
        </p>
      ) : null}
    </ActionDialog>
  );
}
