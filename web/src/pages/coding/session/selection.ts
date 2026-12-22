import type { CodingRequest, CodingSessionDetail, CodingStepRef } from '../../../api/coding';

/** The open step: its place in the main agent, or in a subagent. */
export interface StepSelection {
  seq: number;
  subagentId?: string;
}

export interface SessionView {
  request?: CodingRequest;
  step?: StepSelection;
  /** The subagents around the open step, which have to be unfolded to show it. */
  unfolded: ReadonlySet<string>;
}

const wholeNumber = (value: string | null) =>
  value !== null && /^\d{1,9}$/.test(value) ? Number(value) : undefined;

/**
 * What the URL of a session's page opens. `step` with `subagent` names a step, and the request
 * follows from it; `request` names a request by its number.
 */
export function readSessionView(
  { requests, subagents }: CodingSessionDetail,
  search: URLSearchParams
): SessionView {
  const seq = wholeNumber(search.get('step'));
  const subagentId = search.get('subagent') ?? undefined;
  const unfolded = new Set<string>();
  let mainSeq = subagentId ? undefined : seq;
  let subagent = subagents.find((candidate) => candidate.id === subagentId);
  while (subagent && !unfolded.has(subagent.id)) {
    unfolded.add(subagent.id);
    const { parent_step, parent_subagent_id } = subagent;
    if (!parent_subagent_id) mainSeq = parent_step?.seq;
    subagent = subagents.find((candidate) => candidate.id === parent_subagent_id);
  }
  if (seq !== undefined && mainSeq !== undefined) {
    const at = mainSeq;
    const request = requests.filter((candidate) => (candidate.first_seq ?? Infinity) <= at).at(-1);
    return { request, step: { seq, subagentId }, unfolded };
  }
  const number = wholeNumber(search.get('request'));
  return {
    request:
      requests.find((request) => request.number === number) ??
      requests.find((request) => !request.inherited) ??
      requests[0],
    unfolded,
  };
}

export const isSameStep = (ref: CodingStepRef, step: StepSelection | undefined) =>
  ref.seq === step?.seq && ref.subagent_id === step.subagentId;
