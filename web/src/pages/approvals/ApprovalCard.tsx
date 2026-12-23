import { useEffect, useRef, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Link, type To } from 'react-router-dom';
import {
  closedGateOf,
  fetchGate,
  isRecordNotFoundError,
  type Gate,
} from '../../api/client';
import { Btn } from '../../components/DebuggerKit';
import { PayloadInspector } from '../../components/PayloadInspector';
import { DateTime } from '../../components/ui/DateTime';
import { StatusPill } from '../../components/ui/StatusPill';
import { formatBytes, formatDateTime, shortId } from '../../utils/format';
import { ENGINE_RUNS_POLL_MS } from '../engineRuns/engineRunsView';
import { GateDialog } from '../journalRuns/GateDialog';
import { GateOrigin } from '../journalRuns/GateOrigin';
import {
  GATE_CHOICES,
  GATE_KIND_LABELS,
  gateDescription,
  gateOutcome,
  gateToolName,
} from '../journalRuns/gateChoices';
import { journalGateKey, newDecisionId, useGateDecision } from '../journalRuns/useGateDecision';
import { useGateInput } from '../journalRuns/usePayloadValue';
import { queryErrorMessage } from '../traceDetail/queryError';
import { CARD_ACTIONS, formatTimeLeft, previewJson, type CardVerdict } from './approvalsView';

const SOON_MS = 5 * 60_000;

/**
 * One call that waits for a decision, with the actions to decide it. When the gate is decided,
 * expires or is cancelled, the card stays and says what happened.
 */
export function ApprovalCard({
  gate,
  isListed,
  nowMs,
  runTo,
}: {
  gate: Gate;
  /** False when the last read of the pending gates does not have this one. */
  isListed: boolean;
  nowMs: number;
  runTo: (runId: string) => To;
}) {
  const [isDialogOpen, setIsDialogOpen] = useState(false);
  const outcomeRef = useRef<HTMLParagraphElement>(null);
  const decidedHere = useRef(false);
  // One id for each choice: a second click after a lost answer is the same decision.
  const [decisionIds] = useState(() => ({ approve: newDecisionId(), reject: newDecisionId() }));
  const decision = useGateDecision(gate);
  const latest = useQuery({
    queryKey: journalGateKey(gate.id),
    queryFn: () => fetchGate(gate.id),
    enabled: !isListed,
    // A gate can be pending and not in the list, when many others expire before it.
    refetchInterval: (query) =>
      query.state.data?.status === 'pending' ? ENGINE_RUNS_POLL_MS : false,
  });
  const closed = latest.data && latest.data.status !== 'pending' ? latest.data : undefined;
  const isGone = !isListed && isRecordNotFoundError(latest.error);

  // The button with the focus goes away with the decision.
  useEffect(() => {
    if (closed && !isDialogOpen && decidedHere.current) {
      outcomeRef.current?.focus();
    }
  }, [closed, isDialogOpen]);

  const actions = CARD_ACTIONS[gate.kind];
  const decide = (verdict: CardVerdict) => {
    decidedHere.current = true;
    decision.mutate({ decision_id: decisionIds[verdict], verdict });
  };
  const wasRefused = closedGateOf(decision.error) !== undefined;
  const name = `${gateToolName(gate)}, step ${gate.seq}`;

  return (
    <li
      aria-label={`${GATE_KIND_LABELS[gate.kind]}: ${name}`}
      className="grid min-w-0 gap-2.5 rounded-[3px] border border-line-strong bg-panel px-4 py-3 text-[13px]"
    >
      <div className="flex flex-wrap items-baseline gap-x-2.5 gap-y-1">
        <h2 className="m-0 min-w-0 font-mono text-sm font-medium text-fg [overflow-wrap:anywhere]">
          {gateToolName(gate)}
        </h2>
        <span className="text-xs text-fg-2">{GATE_KIND_LABELS[gate.kind]}</span>
        <span className="ml-auto self-center text-xs">
          {closed ? <StatusPill status={closed.status} /> : <TimeLeft gate={gate} nowMs={nowMs} />}
        </span>
      </div>

      <p className="m-0 text-xs leading-5 text-fg-2">
        {closed ? (
          'This call no longer waits for a decision.'
        ) : gate.origin_run_id === gate.run_id ? (
          gateDescription(gate)
        ) : (
          <GateOrigin gate={gate} runTo={runTo} />
        )}
      </p>

      <dl className="m-0 flex flex-wrap gap-x-6 gap-y-1 text-xs">
        <div className="flex gap-1.5">
          <dt className="text-fg-3">Run</dt>
          <dd className="m-0">
            <Link
              className="font-mono text-accent hover:underline"
              title={gate.run_id}
              to={runTo(gate.run_id)}
            >
              {shortId(gate.run_id)}
            </Link>
            , step {gate.seq}
          </dd>
        </div>
        <div className="flex gap-1.5">
          <dt className="text-fg-3">Asked</dt>
          <dd className="m-0">
            <DateTime value={gate.requested_at} />
          </dd>
        </div>
        {gate.policy_rule || gate.policy_version !== undefined ? (
          <div className="flex min-w-0 gap-1.5">
            <dt className="text-fg-3">Rule</dt>
            <dd className="m-0 min-w-0 font-mono [overflow-wrap:anywhere]">
              {gate.policy_rule ?? 'default'}
              {gate.policy_version === undefined ? '' : ` (version ${gate.policy_version})`}
            </dd>
          </div>
        ) : null}
      </dl>

      <GateArguments gate={gate} name={name} />

      {closed ? (
        <p
          ref={outcomeRef}
          role={wasRefused ? 'alert' : undefined}
          tabIndex={-1}
          className="m-0 min-h-7 border-t border-line pt-2.5 text-xs leading-5 text-fg outline-none [overflow-wrap:anywhere]"
        >
          {wasRefused ? (
            <strong className="font-medium text-warn">Your decision was not stored. </strong>
          ) : null}
          {gateOutcome(closed)}
        </p>
      ) : isGone ? (
        <p className="m-0 text-xs text-fg-2">This gate is gone: its run was deleted.</p>
      ) : (
        <div className="flex flex-wrap items-center gap-2 border-t border-line pt-2.5">
          {actions.verdicts.map((verdict) => {
            const { help, label } = GATE_CHOICES[gate.kind].find(
              (choice) => choice.verdict === verdict
            )!;
            return (
              <Btn
                key={verdict}
                aria-label={`${label} ${name}`}
                busy={decision.isPending}
                kind={verdict === 'approve' ? 'primary' : 'secondary'}
                size="sm"
                title={help}
                type="button"
                onClick={() => decide(verdict)}
              >
                {label}
              </Btn>
            );
          })}
          <Btn
            aria-label={`${actions.more} ${name}`}
            busy={decision.isPending}
            kind="secondary"
            size="sm"
            type="button"
            onClick={() => {
              decidedHere.current = true;
              setIsDialogOpen(true);
            }}
          >
            {actions.more}
          </Btn>
          {decision.error ? (
            <p role="alert" className="m-0 basis-full text-xs text-err">
              Could not store the decision: {queryErrorMessage(decision.error)}
            </p>
          ) : null}
        </div>
      )}
      {isDialogOpen ? (
        <GateDialog gate={closed ?? gate} onClose={() => setIsDialogOpen(false)} />
      ) : null}
    </li>
  );
}

function TimeLeft({ gate, nowMs }: { gate: Gate; nowMs: number }) {
  const isSoon = Date.parse(gate.expires_at) - nowMs < SOON_MS;
  return (
    <time
      className={isSoon ? 'font-medium text-warn' : 'text-fg-2'}
      dateTime={gate.expires_at}
      title={`Expires ${formatDateTime(gate.expires_at)}`}
    >
      {formatTimeLeft(gate, nowMs)} left, then {gate.on_timeout === 'allow' ? 'allowed' : 'denied'}
    </time>
  );
}

/**
 * The arguments of the call: their start as text, and all of them in the payload inspector. The
 * card says what the text leaves out, so that nobody approves a call that they saw in part. The
 * journal keeps large arguments apart, and they load with the inspector.
 */
function GateArguments({ gate, name }: { gate: Gate; name: string }) {
  const [isInspecting, setIsInspecting] = useState(false);
  const { input } = gate;
  if (!input) {
    return <p className="m-0 text-xs text-fg-2">The gate has no recorded arguments.</p>;
  }
  const preview = input.sha256 === undefined ? previewJson(input.value) : undefined;
  return (
    <section aria-label={`Arguments of ${name}`} className="grid min-w-0 gap-1.5">
      {isInspecting ? (
        <InspectedArguments gate={gate} />
      ) : preview ? (
        <pre className="m-0 whitespace-pre-wrap rounded-[3px] bg-code px-3 py-2 font-mono text-xs leading-5 text-fg [overflow-wrap:anywhere]">
          {preview.text}
        </pre>
      ) : null}
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs">
        {preview?.isCut && !isInspecting ? (
          <span className="font-medium text-warn">This is only the start of the arguments.</span>
        ) : null}
        <button
          type="button"
          aria-expanded={isInspecting}
          className="text-accent hover:underline"
          onClick={() => setIsInspecting(!isInspecting)}
        >
          {isInspecting
            ? 'Close the inspector'
            : preview
              ? 'Inspect the arguments'
              : `Show the arguments (${formatBytes(input.size_bytes)})`}
        </button>
      </div>
    </section>
  );
}

function InspectedArguments({ gate }: { gate: Gate }) {
  const input = useGateInput(gate);
  if (input.error) {
    return (
      <p className="m-0 text-xs text-err">
        Could not load the arguments of the call: {queryErrorMessage(input.error)}
      </p>
    );
  }
  return input.loading ? (
    <p className="m-0 text-xs text-fg-2">Loading the arguments…</p>
  ) : (
    <PayloadInspector className="max-h-[70vh] overflow-y-auto" data={input.value} />
  );
}
