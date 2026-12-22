/** The words of the coding agents pages, so one thing has one name everywhere. */

import type {
  CodingAgentId,
  CodingComparison,
  CodingCost,
  CodingFact,
  CodingFactKind,
  CodingDraftKind,
  CodingFinding,
  CodingFindingKind,
  CodingMatch,
  CodingProblemKind,
  CodingSession,
  CodingStep,
  CodingStepRef,
} from '../../api/coding';
import { formatCost, formatDuration } from '../../utils/format';

export const AGENT_NAMES: Record<CodingAgentId, string> = {
  claude_code: 'Claude Code',
  codex: 'Codex',
  gemini_cli: 'Gemini CLI',
};

export const UNTITLED_SESSION = 'Untitled session';

export function uncheckedText({ agent, agent_version }: CodingSession): string {
  const version = agent_version ? `version ${agent_version}` : 'this version';
  return `Continua was not checked with ${version} of ${AGENT_NAMES[agent]}, so the numbers of this session can be wrong.`;
}

export function plural(count: number, one: string, many = `${one}s`): string {
  return `${count.toLocaleString('en-US')} ${count === 1 ? one : many}`;
}

export const FACT_FILTERS: Record<CodingFactKind, string> = {
  unmarked_failures: 'Failed without a mark',
  long_wait: 'Long wait',
  blocked_calls: 'Blocked calls',
  subagent_output: 'Mostly subagents',
  compacted: 'Compacted',
};

export function factText(fact: CodingFact): string {
  const count = fact.count ?? 0;
  switch (fact.kind) {
    case 'unmarked_failures':
      return `${plural(count, 'check')} failed without a mark`;
    case 'long_wait':
      return `${fact.label ?? 'One command'} took ${formatDuration(fact.duration_ms)}`;
    case 'blocked_calls':
      return `${plural(count, 'call')} blocked`;
    case 'subagent_output':
      return `Subagents wrote ${Math.round((fact.share ?? 0) * 100)}% of the output`;
    case 'compacted':
      return `Compacted ${count === 1 ? 'once' : `${count} times`}`;
  }
}

export const PROBLEM_NAMES: Record<CodingProblemKind, string> = {
  unmarked_failure: 'failed without a mark',
  error: 'marked as an error',
  blocked: 'blocked',
  long_wait: 'long wait',
};

const MARK_NAMES: Record<NonNullable<CodingStep['mark']>, string> = {
  ok: 'no error mark',
  error: 'error',
  denied: 'denied',
  hook_blocked: 'stopped by a hook',
  interrupted: 'interrupted',
  no_result: 'no result',
};

/** What the log says about a step, in the words of the pages. */
export function markText(step: CodingStep): string {
  return step.mark ? MARK_NAMES[step.mark] : 'still running';
}

/** The kinds of findings in the order of the pages. */
export const FINDING_KINDS: ReadonlyArray<{ kind: CodingFindingKind; title: string }> = [
  { kind: 'unmarked_failures', title: 'Failed, but the log does not show it' },
  { kind: 'worked_instead', title: 'Failed, and another command worked soon after' },
  { kind: 'repeated', title: 'You repeat this' },
  { kind: 'not_seen_again', title: 'Not seen again' },
];

/** The finding in one sentence. After the change it tells how things were before. */
export function findingTitle(finding: CodingFinding): string {
  const { comparison, not_seen_again, repeated, session_count, unmarked_failures, worked_instead } =
    finding;
  if (unmarked_failures) {
    const { failed, unmarked } = unmarked_failures;
    return `${unmarked} of ${plural(failed, 'failed run')} of ${unmarked_failures.check} ${comparison ? 'had' : 'have'} no error mark`;
  }
  if (worked_instead) {
    const { failed_command, failed_sessions } = worked_instead;
    return `${failed_command} failed in ${plural(failed_sessions, 'session')}`;
  }
  if (repeated) {
    const count = repeated.commands?.length ?? 0;
    const what = count === 0 ? 'request' : count === 1 ? 'long command' : `${count} commands`;
    return `The same ${what} in ${plural(session_count, 'session')}`;
  }
  if (not_seen_again) {
    return `${not_seen_again.command} failed in ${plural(session_count, 'session')}, but not in the last ${not_seen_again.sessions_since} that used it`;
  }
  return 'Finding';
}

export function comparisonText({ after, result }: CodingComparison): string {
  switch (result) {
    case 'still_measuring':
      return `Still measuring: ${after.failed} of the 20 failed checks that a comparison needs.`;
    case 'seen_again':
      return `Seen again: ${after.unmarked} of ${after.failed} failed checks have no mark since the change.`;
    case 'not_seen':
      return `Not seen in ${after.failed} failed checks since the change.`;
    case 'cannot_compare':
      return 'Cannot compare the checks before and after.';
  }
}

/** What came after the change, for the kinds that have no comparison. It gives no verdict. */
export function sinceChangeText({ decision, since_change, worked_instead }: CodingFinding) {
  if (!since_change) return undefined;
  const { sessions, sessions_again, sessions_with_skill } = since_change;
  if (sessions === 0) {
    return worked_instead
      ? 'No session has used one of these commands since the change.'
      : 'No session in this repository since the change.';
  }
  const parts = [
    ...(worked_instead ? [`${sessions_again} failed the same way`] : []),
    ...(sessions_with_skill === undefined
      ? []
      : [`${sessions_with_skill} used the skill ${decision.skill}`]),
  ];
  const since = `${plural(sessions, 'session')} since the change`;
  return `${since}${parts.length > 0 ? `: ${parts.join(', ')}` : ''}.`;
}

/** The user can say that a finding is wrong; then it is only on the findings page. */
export const isOpen = ({ decision, review }: CodingFinding) =>
  decision.state === 'open' && review?.verdict !== 'wrong';

/** The page of a session, open at one step. */
export function stepPath(ref: CodingStepRef): string {
  const agent = ref.subagent_id ? `&subagent=${encodeURIComponent(ref.subagent_id)}` : '';
  return `/agents/sessions/${encodeURIComponent(ref.session_id)}?step=${ref.seq}${agent}`;
}

/** The page of a session, open at the place of a found text, with the search. */
export function matchPath(sessionId: string, match: CodingMatch, q: string): string {
  const place = match.step
    ? stepPath(match.step)
    : `${sessionPath(sessionId)}?request=${match.request_number}`;
  return `${place}&q=${encodeURIComponent(q)}`;
}

export function matchName({ in: place, name }: CodingMatch): string {
  if (place === 'prompt') return 'Prompt';
  if (place === 'answer') return 'Answer';
  return place === 'output' ? `${name}, output` : (name ?? 'Tool');
}

export const COST_EXPLAINED =
  "What the tokens would cost at the API's list prices. A subscription does not charge per token.";

/** An estimate, with a + when it leaves out answers whose model has no known price. */
export function costText({ usd, partial }: CodingCost): string {
  const text = usd > 0 && usd < 0.0001 ? '<$0.0001' : formatCost(usd);
  return partial ? `${text}+` : text;
}

/** The cost of a session, which is never 0 because a price is missing. */
export function sessionCost({ estimated_cost: cost, tokens }: CodingSession): string | null {
  if (cost) return costText(cost);
  return tokens.output > 0 ? 'No price' : null;
}

export const sessionPath = (id: string) => `/agents/sessions/${encodeURIComponent(id)}`;
export const findingPath = (id: string) => `/agents/findings/${encodeURIComponent(id)}`;
export const draftPath = (id: string, kind: CodingDraftKind) => `${findingPath(id)}/${kind}`;
