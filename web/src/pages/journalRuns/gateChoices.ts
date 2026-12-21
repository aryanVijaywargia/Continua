import type { Gate, GateKind, GateVerdict } from '../../api/client';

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
      help: 'The call goes upstream with its own arguments. The replay set stays for later calls.',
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
      help: 'The call goes upstream with its own arguments.',
    },
    REJECT,
  ],
};

/** "github/create_issue", or the tool alone, or "step N" for a gate without one. */
export function gateToolName(gate: Gate): string {
  if (gate.server) {
    return `${gate.server}/${gate.tool ?? ''}`;
  }
  return gate.tool ?? `step ${gate.seq}`;
}

export const GATE_KIND_LABELS: Record<GateKind, string> = {
  approval: 'Approval',
  divergence: 'Divergence',
  in_doubt: 'Call in doubt',
};
