import type { Gate, GateDecisionRequest, GateScope } from '../../api/client';
import { compactJson } from '../../utils/safeJson';
import { parseJson } from './jsonText';

/** What an approval says besides yes. */
export interface ApprovalTerms {
  scope: GateScope;
  /** The text of the edited arguments, or undefined for the arguments of the call. */
  argsText?: string;
}

/** The scope is for the approvals that a policy asks for (internal/engine/gates). */
export function takesScope(gate: Gate): boolean {
  return gate.kind === 'approval' && gate.policy_version !== undefined;
}

/** The fields of the decision that approves the call with these terms, or what is wrong with them. */
export function approvalRequest(
  gate: Gate,
  { argsText, scope }: ApprovalTerms,
  callArgs: unknown
): Pick<GateDecisionRequest, 'edited_args' | 'scope'> | { error: string } {
  if (argsText === undefined) {
    return takesScope(gate) && scope !== 'once' ? { scope } : {};
  }
  const parsed = parseJson(argsText);
  if (!parsed) {
    return { error: 'The arguments must be valid JSON.' };
  }
  const { value } = parsed;
  // A step of the SDK has no tool, and takes any value.
  if (gate.tool !== undefined && (typeof value !== 'object' || value === null || Array.isArray(value))) {
    return { error: 'The arguments of a tool must be a JSON object.' };
  }
  // The server takes null as no edits.
  if (value === null) {
    return { error: 'The arguments cannot be null.' };
  }
  return compactJson(value) === compactJson(callArgs) ? {} : { edited_args: value };
}
