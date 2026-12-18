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
import { queryErrorMessage } from '../traceDetail/queryError';
import { ActionDialog, JsonField } from './ActionDialog';
import { formatJson, parseJson } from './jsonText';
import { runStepName } from './journalRunsView';
import { usePayloadValue } from './usePayloadValue';

/**
 * "Fork from here" and "Edit output and fork" for one step (design 3.6): arms a replay run of
 * the run through the step, with the step's output replaced in the second case. The console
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
  const recorded = usePayloadValue(editOutput ? step.output : undefined);
  const [outputText, setOutputText] = useState<string | null>(null);
  const [fieldError, setFieldError] = useState<string | null>(null);
  const mutation = useMutation({
    mutationFn: (request: ForkRunRequest) => forkRun(run.id, request),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['journal-runs'] }),
  });
  const laterWrites = run.steps.filter(
    (later) => later.seq > step.seq && later.effect === 'write' && later.kind !== 'undo'
  );
  const text = outputText ?? (recorded.value === undefined ? '' : formatJson(recorded.value));

  if (mutation.data) {
    return <ForkArmed fork={mutation.data} run={run} runTo={runTo} onClose={onClose} />;
  }

  const submit = () => {
    const request: ForkRunRequest = { through_seq: step.seq, undo_after: false };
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
      onSubmit={submit}
      footer={
        <>
          <Btn kind="secondary" type="button" onClick={onClose}>
            Cancel
          </Btn>
          <Btn
            kind="primary"
            type="submit"
            disabled={mutation.isPending || (editOutput && recorded.loading && outputText === null)}
          >
            {mutation.isPending ? 'Arming…' : 'Arm fork'}
          </Btn>
        </>
      }
    >
      <p className="m-0">
        The fork replays steps 1 to {step.seq} of this run: a call that matches one of them gets
        its recorded result, and nothing goes upstream. Calls after that run live.
      </p>
      {editOutput ? (
        recorded.error ? (
          <p className="m-0 text-err">
            Could not load the output of step {step.seq}: {queryErrorMessage(recorded.error)}
          </p>
        ) : (
          <>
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
              value={recorded.loading && outputText === null ? '' : text}
              onChange={setOutputText}
            />
          </>
        )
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
            The fork does not undo them. If the fork makes the same calls again, it can repeat
            these changes.
          </p>
        </section>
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
  const manualCommand = `continua run --fork ${forkId} -- `;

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
            yourself:
          </p>
          <div className="flex items-center gap-2">
            <code className="flex-1 font-mono [overflow-wrap:anywhere]">
              {manualCommand}&lt;command&gt;
            </code>
            <CopyButton
              className="text-xs text-accent hover:underline"
              idleLabel="Copy"
              value={manualCommand}
            />
          </div>
          <p className="m-0">
            Or set <code className="font-mono">CONTINUA_RUN_ID={forkId}</code> in the environment
            of the agent.
          </p>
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
