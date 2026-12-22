/** The words of the coding agents pages, so one thing has one name everywhere. */

import type {
  CodingAgentId,
  CodingComparison,
  CodingFact,
  CodingFactKind,
  CodingFinding,
  CodingProblemKind,
  CodingStep,
  CodingStepRef,
} from '../../api/coding';
import { formatDuration } from '../../utils/format';

export const AGENT_NAMES: Record<CodingAgentId, string> = {
  claude_code: 'Claude Code',
  codex: 'Codex',
  gemini_cli: 'Gemini CLI',
};

export const UNTITLED_SESSION = 'Untitled session';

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

/** A shell command is a long wait from this time on. */
export const LONG_WAIT_MS = 5 * 60_000;

/** Why a step is worth a look, or null for a quiet one. */
export function problemOf(step: CodingStep): CodingProblemKind | null {
  if (step.check?.unmarked) return 'unmarked_failure';
  if (step.mark === 'denied' || step.mark === 'hook_blocked') return 'blocked';
  if (step.mark === 'error') return 'error';
  const waited =
    step.kind === 'TOOL' && !step.started_subagent_id && (step.latency_ms ?? 0) >= LONG_WAIT_MS;
  return waited ? 'long_wait' : null;
}

/** The finding in one sentence. After the change it tells how things were before. */
export function findingTitle({ check, comparison, ...now }: CodingFinding): string {
  const { failed, unmarked } = comparison?.before ?? now;
  return `${unmarked} of ${plural(failed, 'failed run')} of ${check} ${comparison ? 'had' : 'have'} no error mark`;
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
      return 'Cannot compare: Continua understood a different part of the checks before and after.';
  }
}

export const COMPARISON_NAMES: Record<CodingComparison['result'], string> = {
  still_measuring: 'still measuring',
  seen_again: 'seen again',
  not_seen: 'not seen',
  cannot_compare: 'cannot compare',
};

/** The page of a session, open at one step. */
export function stepPath(ref: CodingStepRef): string {
  const agent = ref.subagent_id ? `&subagent=${encodeURIComponent(ref.subagent_id)}` : '';
  return `/agents/sessions/${encodeURIComponent(ref.session_id)}?step=${ref.seq}${agent}`;
}

export const sessionPath = (id: string) => `/agents/sessions/${encodeURIComponent(id)}`;
export const findingPath = (id: string) => `/agents/findings/${encodeURIComponent(id)}`;
