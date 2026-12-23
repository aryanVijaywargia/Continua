import type { Gate, GateDecision, GateKind, GateVerdict, RunDetail } from '../../api/client';
import { formatDateTime } from '../../utils/format';
import { visibleText } from '../../utils/visibleText';

/** One verdict that the server takes on a gate of some kind, as the dialog offers it. */
export interface GateChoice {
  verdict: GateVerdict;
  label: string;
  help: string;
}

const REJECT: GateChoice = {
  verdict: 'reject',
  label: 'Reject',
  help: 'The agent gets a tool error with your comment. Nothing goes upstream.',
};

/**
 * The choices of each gate kind, in the order the dialog shows them. They are the verdicts
 * that the server takes for the kind (internal/engine/gates), so the dialog never offers one
 * that it refuses: a divergence gate takes the five choices of design 3.3, an in_doubt gate
 * those of 3.4, and an approval gate approve or reject.
 */
export const GATE_CHOICES: Record<GateKind, readonly GateChoice[]> = {
  divergence: [
    {
      verdict: 'use_recorded',
      label: 'Use the recorded result',
      help: 'The call gets the result of the recorded step you pick. Nothing goes upstream.',
    },
    {
      verdict: 'approve',
      label: 'Run live',
      help: 'The call goes upstream with its own arguments, unless you edit them. The replay set stays for later calls.',
    },
    {
      verdict: 'supply_result',
      label: 'Supply a result',
      help: 'The call gets the result you write. Nothing goes upstream.',
    },
    REJECT,
    {
      verdict: 'go_live',
      label: 'Go live from here',
      help: 'The run drops the rest of its replay set, and this call and all later calls run live.',
    },
  ],
  in_doubt: [
    {
      verdict: 'supply_result',
      label: 'It ran: supply its result',
      help: 'You checked the target system and the change is there. The call gets the result you write.',
    },
    {
      verdict: 'approve',
      label: 'It did not run: run it live',
      help: 'You checked the target system and the change is not there. The call goes upstream as it was.',
    },
    REJECT,
  ],
  approval: [
    {
      verdict: 'approve',
      label: 'Approve',
      help: 'The call goes upstream with its own arguments, unless you edit them.',
    },
    REJECT,
  ],
};

/**
 * The choices of the in_doubt gate of a compensation: no agent waits for the result, and the undo
 * goes on, or stops, at once.
 */
export const UNDO_GATE_CHOICES: readonly GateChoice[] = [
  {
    verdict: 'supply_result',
    label: 'It ran: supply its result',
    help: 'You checked the target system and the step is undone. The undo goes on with the next step.',
  },
  {
    verdict: 'approve',
    label: 'It did not run: run it again',
    help: 'You checked the target system and the step is not undone. The same call goes upstream again.',
  },
  {
    verdict: 'reject',
    label: 'Reject',
    help: 'The call does not run again. The undo stops at this step until you settle it.',
  },
];

/**
 * True for the gate of the undo of a step of the run. Without its run, no gate is one. A run has the
 * gates that it opened for the calls of other runs too: their seq is of the other run.
 */
export function isUndoGate(run: RunDetail | undefined, gate: Gate): boolean {
  return (
    run?.id === gate.run_id &&
    run.steps.some((step) => step.seq === gate.seq && step.kind === 'undo')
  );
}

/** "github/create_issue", or the tool alone, or "step N" for a gate without one. */
export function gateToolName(gate: Gate): string {
  if (gate.server) {
    return visibleText(`${gate.server}/${gate.tool ?? ''}`);
  }
  return visibleText(gate.tool ?? `step ${gate.seq}`);
}

/** Why the call waits. */
export function gateDescription(gate: Gate): string {
  switch (gate.kind) {
    case 'divergence':
      return 'The replay set has no recorded result for this write call. Nothing went upstream. Pick what the call gets.';
    case 'in_doubt':
      return 'This call may have run, but Continua did not get its result. Look in the system that the tool writes to before you decide.';
    case 'approval':
      return gate.origin_run_id === gate.run_id
        ? 'The policy asks for your approval before this call goes upstream.'
        : 'An armed fork holds this write until you decide. Nothing went upstream.';
  }
}

const SCOPE_LABELS: Record<GateDecision['scope'], string> = {
  once: '',
  run_tool_args: ', also for equal calls of this run',
  run_tool: ', also for all calls of this run to this tool',
};

/** The choice of a decision: "Approve with edited arguments", "Use the recorded result (recorded step 3)". */
export function decisionLabel(decision: GateDecision, choices: readonly GateChoice[]): string {
  const label =
    choices.find((choice) => choice.verdict === decision.verdict)?.label ?? decision.verdict;
  const step =
    decision.candidate_seq === undefined ? '' : ` (recorded step ${decision.candidate_seq})`;
  const edits = decision.edited_args ? ' with edited arguments' : '';
  return `${label}${step}${edits}${SCOPE_LABELS[decision.scope]}`;
}

/** What happened to a gate that is no longer pending: "Decided: Reject, by local, Today 14:02:11". */
export function gateOutcome(
  gate: Gate,
  choices: readonly GateChoice[] = GATE_CHOICES[gate.kind]
): string {
  const { decision } = gate;
  if (!decision) {
    return gate.status === 'expired'
      ? 'It expired before a decision.'
      : 'It was cancelled before a decision: its run was cancelled, or the result of the call arrived.';
  }
  const comment = decision.comment ? ` Comment: ${decision.comment}` : '';
  return `Decided: ${decisionLabel(decision, choices)}, by ${decision.decided_by}, ${formatDateTime(decision.decided_at)}.${comment}`;
}

export const GATE_KIND_LABELS: Record<GateKind, string> = {
  approval: 'Approval',
  divergence: 'Divergence',
  in_doubt: 'Call in doubt',
};
