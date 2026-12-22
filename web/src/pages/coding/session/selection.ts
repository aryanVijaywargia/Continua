import type { CodingRequest, CodingSessionDetail, CodingStepRef } from '../../../api/coding';

/** The open step: its place in the main agent, or in a subagent. */
export interface StepSelection {
  seq: number;
  subagentId?: string;
}

export interface SessionView {
  request?: CodingRequest;
  step?: StepSelection;
  /**
   * The step to reach in each list on the way to the open one: the step that started a
   * subagent, and in the last list the open step itself. The main agent's list is under
   * MAIN_AGENT, and a subagent's under its id.
   */
  path: ReadonlyMap<string, number>;
}

export const MAIN_AGENT = '';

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
  const number = wholeNumber(search.get('request'));
  const chosen =
    requests.find((request) => request.number === number) ??
    requests.find((request) => !request.inherited) ??
    requests[0];
  const path = new Map<string, number>();
  if (seq === undefined) return { request: chosen, path };

  path.set(subagentId ?? MAIN_AGENT, seq);
  let subagent = subagents.find((candidate) => candidate.id === subagentId);
  while (subagent?.parent_step) {
    const parent = subagent.parent_subagent_id ?? MAIN_AGENT;
    if (path.has(parent)) break;
    path.set(parent, subagent.parent_step.seq);
    subagent = subagents.find((candidate) => candidate.id === parent);
  }
  const mainSeq = path.get(MAIN_AGENT);
  const request =
    mainSeq === undefined
      ? // The step belongs to a subagent whose start is not in the history.
        chosen
      : requests.filter((candidate) => (candidate.first_seq ?? Infinity) <= mainSeq).at(-1);
  return { request, step: { seq, subagentId }, path };
}

export const isSameStep = (ref: CodingStepRef, step: StepSelection | undefined) =>
  ref.seq === step?.seq && ref.subagent_id === step.subagentId;
