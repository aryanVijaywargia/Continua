import { useId, useState } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import {
  decideGate,
  type Gate,
  type GateDecisionRequest,
  type GateVerdict,
  type RunStep,
} from '../../api/client';
import { Btn } from '../../components/DebuggerKit';
import { JsonViewer } from '../../components/JsonViewer';
import { queryErrorMessage } from '../traceDetail/queryError';
import { ActionDialog, JsonField } from './ActionDialog';
import { argumentDiff } from './argumentDiff';
import { GATE_CHOICES, GATE_KIND_LABELS, gateToolName } from './gateChoices';
import { parseJson } from './jsonText';
import { runStepName } from './journalRunsView';
import { useJournalRun } from './useJournalRun';
import { usePayloadValue } from './usePayloadValue';

const GATE_DESCRIPTIONS: Record<Gate['kind'], string> = {
  approval: 'The policy asks for your approval before this call goes upstream.',
  divergence:
    'This replay made a write call that its recording does not have. Nothing went upstream. Pick what the call gets.',
  in_doubt:
    'This call may have run, but Continua did not get its result. Look in the system that the tool writes to before you decide.',
};

function newDecisionId(): string {
  if (typeof crypto !== 'undefined' && 'randomUUID' in crypto) {
    return crypto.randomUUID();
  }
  return `decision-${Date.now()}-${Math.random().toString(16).slice(2)}`;
}

/**
 * The decision on a pending gate. It offers only the verdicts that the server takes for the
 * gate's kind. For a divergence gate it shows how the call's arguments differ from those of the
 * recorded step that is picked.
 */
export function GateDialog({
  gate,
  onClose,
  sourceRunId,
}: {
  gate: Gate;
  onClose: () => void;
  /** The source run of the gate's run, whose steps are the candidates. */
  sourceRunId: string | undefined;
}) {
  const queryClient = useQueryClient();
  const choices = GATE_CHOICES[gate.kind];
  const candidates = gate.candidates ?? [];
  const [verdict, setVerdict] = useState<GateVerdict>(
    // use_recorded needs a candidate: without one the first choice is the next.
    choices.find((choice) => choice.verdict !== 'use_recorded' || candidates.length > 0)!.verdict
  );
  const [pickedSeq, setCandidateSeq] = useState<number | undefined>(candidates[0]);
  // A poll can take the picked candidate away: a later hit or decision used it.
  const candidateSeq =
    pickedSeq !== undefined && candidates.includes(pickedSeq) ? pickedSeq : candidates[0];
  const [resultText, setResultText] = useState('');
  const [comment, setComment] = useState('');
  const [fieldError, setFieldError] = useState<string | null>(null);
  // One id for the dialog: a retry of a decision that reached the server is the same decision.
  const [decisionId] = useState(newDecisionId);
  const commentId = useId();
  const callArgs = usePayloadValue(gate.input);
  const mutation = useMutation({
    mutationFn: (request: GateDecisionRequest) => decideGate(gate.id, request),
    onSettled: () => queryClient.invalidateQueries({ queryKey: ['journal-run'] }),
    onSuccess: onClose,
  });

  const submit = () => {
    const request: GateDecisionRequest = { decision_id: decisionId, verdict };
    if (verdict === 'use_recorded') {
      if (candidateSeq === undefined) {
        setFieldError('Pick a recorded step.');
        return;
      }
      request.candidate_seq = candidateSeq;
    }
    if (verdict === 'supply_result') {
      const parsed = parseJson(resultText);
      if (!parsed) {
        setFieldError('The result must be valid JSON.');
        return;
      }
      request.result = parsed.value;
    }
    if (comment.trim()) {
      request.comment = comment.trim();
    }
    setFieldError(null);
    mutation.mutate(request);
  };

  return (
    <ActionDialog
      title={`${GATE_KIND_LABELS[gate.kind]}: ${gateToolName(gate)}`}
      onClose={onClose}
      onSubmit={submit}
      footer={
        <>
          <Btn kind="secondary" type="button" onClick={onClose}>
            Cancel
          </Btn>
          <Btn kind="primary" type="submit" disabled={mutation.isPending}>
            {mutation.isPending ? 'Deciding…' : 'Decide'}
          </Btn>
        </>
      }
    >
      <p className="m-0">{GATE_DESCRIPTIONS[gate.kind]}</p>

      {gate.kind === 'divergence' ? (
        <CandidateDiff
          callArgs={callArgs.value}
          candidateSeq={candidateSeq}
          candidates={candidates}
          sourceRunId={sourceRunId}
          onPick={setCandidateSeq}
        />
      ) : (
        <section aria-label="Arguments of the call" className="grid gap-1.5">
          <h3 className="m-0 text-xs font-medium">Arguments of the call</h3>
          {callArgs.loading ? (
            <p className="m-0 text-xs text-fg-2">Loading the arguments…</p>
          ) : callArgs.value === undefined ? (
            <p className="m-0 text-xs text-fg-2">The gate has no recorded arguments.</p>
          ) : (
            <JsonViewer className="max-h-56 overflow-y-auto" data={callArgs.value} />
          )}
        </section>
      )}

      <fieldset className="m-0 grid gap-2 border-0 p-0">
        <legend className="mb-1.5 text-xs font-medium">Decision</legend>
        {choices.map((choice) => {
          const noCandidate = choice.verdict === 'use_recorded' && candidates.length === 0;
          return (
            <label
              key={choice.verdict}
              className={`flex items-start gap-2 ${noCandidate ? 'opacity-50' : ''}`}
            >
              <input
                type="radio"
                name="verdict"
                className="mt-1"
                checked={verdict === choice.verdict}
                disabled={noCandidate}
                value={choice.verdict}
                onChange={() => setVerdict(choice.verdict)}
              />
              <span>
                <span className="font-medium">{choice.label}</span>
                <span className="block text-xs text-fg-2">
                  {noCandidate ? 'No recorded step is left for this call.' : choice.help}
                </span>
              </span>
            </label>
          );
        })}
      </fieldset>

      {verdict === 'supply_result' ? (
        <JsonField
          error={fieldError}
          label="Result for the agent (JSON)"
          value={resultText}
          onChange={setResultText}
        />
      ) : fieldError ? (
        <p className="m-0 text-xs text-err">{fieldError}</p>
      ) : null}

      <div className="grid gap-1.5">
        <label htmlFor={commentId} className="text-xs font-medium">
          Comment (optional)
        </label>
        <textarea
          id={commentId}
          className="app-input min-h-[3.5rem] w-full rounded-md border border-[var(--c-border)] bg-[var(--c-surface)] px-3 py-2 text-xs"
          value={comment}
          onChange={(event) => setComment(event.target.value)}
        />
        {verdict === 'reject' ? (
          <p className="m-0 text-xs text-fg-2">The agent gets the comment in its tool error.</p>
        ) : null}
      </div>

      {mutation.error ? (
        <p role="alert" className="m-0 text-err">
          Could not decide the gate: {queryErrorMessage(mutation.error)}
        </p>
      ) : null}
    </ActionDialog>
  );
}

/**
 * The recorded steps that a divergence gate's call can use, and the argument diff between the
 * call and the one that is picked. The candidates are steps of the source run of the gate's run,
 * as the server reads them.
 */
function CandidateDiff({
  callArgs,
  candidateSeq,
  candidates,
  onPick,
  sourceRunId,
}: {
  callArgs: unknown;
  candidateSeq: number | undefined;
  candidates: number[];
  onPick: (seq: number) => void;
  sourceRunId: string | undefined;
}) {
  const source = useJournalRun(sourceRunId);
  const steps = new Map((source.data?.steps ?? []).map((step) => [step.seq, step]));
  const picked = candidateSeq === undefined ? undefined : steps.get(candidateSeq);

  if (candidates.length === 0) {
    return (
      <p className="m-0 text-xs text-fg-2">
        The recording has no unused step for this call, so there is nothing to compare.
      </p>
    );
  }
  return (
    <section aria-label="Recorded candidates" className="grid gap-2">
      <fieldset className="m-0 grid gap-1 border-0 p-0">
        <legend className="mb-1 text-xs font-medium">Recorded step to compare and use</legend>
        {candidates.map((seq) => {
          const step = steps.get(seq);
          return (
            <label key={seq} className="flex items-center gap-2 font-mono text-xs">
              <input
                type="radio"
                name="candidate"
                checked={candidateSeq === seq}
                value={seq}
                onChange={() => onPick(seq)}
              />
              Step {seq}
              {step ? ` ${runStepName(step)}` : ''}
            </label>
          );
        })}
      </fieldset>
      {source.error ? (
        <p className="m-0 text-xs text-err">
          Could not load the recording: {queryErrorMessage(source.error)}
        </p>
      ) : picked ? (
        <ArgumentDiff callArgs={callArgs} step={picked} />
      ) : (
        <p className="m-0 text-xs text-fg-2">Loading the recorded step…</p>
      )}
    </section>
  );
}

function ArgumentDiff({ callArgs, step }: { callArgs: unknown; step: RunStep }) {
  const recorded = usePayloadValue(step.input);
  if (callArgs === undefined || recorded.loading) {
    return <p className="m-0 text-xs text-fg-2">Loading the arguments…</p>;
  }
  if (recorded.error) {
    return (
      <p className="m-0 text-xs text-err">
        Could not load the arguments of step {step.seq}: {queryErrorMessage(recorded.error)}
      </p>
    );
  }
  const changes = argumentDiff(callArgs, recorded.value);
  if (changes.length === 0) {
    return (
      <p className="m-0 text-xs text-fg-2">
        The arguments are the same as those of step {step.seq}.
      </p>
    );
  }
  // A long value scrolls in its cell.
  const show = (value: unknown) => (
    <div className="max-h-24 overflow-y-auto">
      {value === undefined ? '—' : JSON.stringify(value)}
    </div>
  );
  return (
    <table aria-label="Argument diff" className="w-full border-collapse font-mono text-xs">
      <thead>
        <tr className="text-left text-fg-3">
          <th className="border-b border-line py-1 pr-2 font-normal">Path</th>
          <th className="border-b border-line py-1 pr-2 font-normal">This call</th>
          <th className="border-b border-line py-1 font-normal">Step {step.seq}</th>
        </tr>
      </thead>
      <tbody>
        {changes.map((change) => (
          <tr key={change.path} className="align-top">
            <td className="border-b border-line py-1 pr-2 text-fg-2">{change.path}</td>
            <td className="border-b border-line py-1 pr-2 text-accent [overflow-wrap:anywhere]">
              {show(change.call)}
            </td>
            <td className="border-b border-line py-1 text-fg-2 [overflow-wrap:anywhere]">
              {show(change.recorded)}
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}
