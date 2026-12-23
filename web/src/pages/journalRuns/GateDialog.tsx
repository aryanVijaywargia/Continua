import { useId, useState } from 'react';
import {
  closedGateOf,
  type Gate,
  type GateDecisionRequest,
  type GateVerdict,
} from '../../api/client';
import { Btn } from '../../components/DebuggerKit';
import { JsonViewer } from '../../components/JsonViewer';
import { queryErrorMessage } from '../traceDetail/queryError';
import { ActionDialog, JsonField } from './ActionDialog';
import { ApprovalOptions } from './ApprovalOptions';
import { approvalRequest, type ApprovalTerms } from './approvalTerms';
import { ArgumentDiffTable } from './ArgumentDiffTable';
import {
  GATE_CHOICES,
  GATE_KIND_LABELS,
  UNDO_GATE_CHOICES,
  gateDescription,
  gateOutcome,
  gateToolName,
  isUndoGate,
} from './gateChoices';
import { parseJson } from './jsonText';
import { runStepName } from './journalRunsView';
import { newDecisionId, useGateDecision } from './useGateDecision';
import { useJournalRun } from './useJournalRun';
import { useGateInput } from './usePayloadValue';

/**
 * The decision on a pending gate. It offers only the verdicts that the server takes for the
 * gate's kind. For a divergence gate it shows how the call's arguments differ from those of the
 * recorded step that is picked. A gate that got a decision meanwhile, or expired, takes no other
 * one: the dialog says what happened to it.
 */
export function GateDialog({ gate, onClose }: { gate: Gate; onClose: () => void }) {
  // Only a call in doubt can be the undo of a step, and only its run tells.
  const run = useJournalRun(gate.kind === 'in_doubt' ? gate.run_id : undefined);
  const forUndo = isUndoGate(run.data, gate);
  const choices = forUndo ? UNDO_GATE_CHOICES : GATE_CHOICES[gate.kind];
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
  const [approval, setApproval] = useState<ApprovalTerms>({ scope: 'once' });
  const [comment, setComment] = useState('');
  const [fieldError, setFieldError] = useState<string | null>(null);
  // One id for the dialog: a retry of a decision that reached the server is the same decision.
  const [decisionId] = useState(newDecisionId);
  const commentId = useId();
  const callArgs = useGateInput(gate);
  const mutation = useGateDecision(gate, onClose);
  const refusedBy = closedGateOf(mutation.error);
  // After its own decision the dialog closes: until then a poll can show the gate decided.
  const closed = refusedBy ?? (gate.status === 'pending' || mutation.isPending ? undefined : gate);

  // A write in doubt runs again as it was, or not at all.
  const takesTerms = verdict === 'approve' && gate.kind !== 'in_doubt';

  const submit = () => {
    if (closed) {
      return;
    }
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
    if (takesTerms) {
      const terms = approvalRequest(gate, approval, callArgs.value);
      if ('error' in terms) {
        setFieldError(terms.error);
        return;
      }
      Object.assign(request, terms);
    }
    if (comment.trim()) {
      request.comment = comment.trim();
    }
    setFieldError(null);
    mutation.mutate(request);
  };

  return (
    <ActionDialog
      title={`${forUndo ? 'Undo in doubt' : GATE_KIND_LABELS[gate.kind]}: ${gateToolName(gate)}`}
      onClose={onClose}
      onSubmit={submit}
      footer={
        <>
          <Btn kind="secondary" type="button" onClick={onClose}>
            {closed ? 'Close' : 'Cancel'}
          </Btn>
          {closed ? null : (
            <Btn kind="primary" type="submit" disabled={mutation.isPending}>
              {mutation.isPending ? 'Deciding…' : 'Decide'}
            </Btn>
          )}
        </>
      }
    >
      <p className="m-0">{gateDescription(gate)}</p>

      {callArgs.error ? (
        <p className="m-0 text-xs text-err">
          Could not load the arguments of the call: {queryErrorMessage(callArgs.error)}
        </p>
      ) : null}
      {gate.kind === 'divergence' ? (
        <CandidateDiff
          callArgs={callArgs}
          candidateSeq={candidateSeq}
          candidates={candidates}
          runId={gate.run_id}
          onPick={setCandidateSeq}
        />
      ) : callArgs.error ? null : (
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
                onChange={() => {
                  setVerdict(choice.verdict);
                  setFieldError(null);
                }}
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
          label={forUndo ? 'Result of the undo (JSON)' : 'Result for the agent (JSON)'}
          value={resultText}
          onChange={setResultText}
        />
      ) : takesTerms ? (
        <ApprovalOptions
          callArgs={callArgs.value}
          error={fieldError}
          gate={gate}
          terms={approval}
          onChange={setApproval}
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
        {verdict === 'reject' && !forUndo ? (
          <p className="m-0 text-xs text-fg-2">The agent gets the comment in its tool error.</p>
        ) : null}
      </div>

      {closed ? (
        <p role="alert" className="m-0 text-err">
          {refusedBy ? 'Your decision was not stored. ' : ''}This gate takes no decision any more.{' '}
          {gateOutcome(closed, choices)}
        </p>
      ) : mutation.error ? (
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
  runId,
}: {
  callArgs: ReturnType<typeof useGateInput>;
  candidateSeq: number | undefined;
  candidates: number[];
  onPick: (seq: number) => void;
  /** The replay run of the gate. */
  runId: string;
}) {
  const replay = useJournalRun(runId);
  const source = useJournalRun(replay.data?.source_run_id);
  const error = replay.error ?? source.error;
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
      {error ? (
        <p className="m-0 text-xs text-err">
          Could not load the recording: {queryErrorMessage(error)}
        </p>
      ) : picked ? (
        callArgs.error ? null : <ArgumentDiffTable callArgs={callArgs.value} step={picked} />
      ) : (
        <p className="m-0 text-xs text-fg-2">Loading the recorded step…</p>
      )}
    </section>
  );
}
