/** Finds what came back in the made-up sessions, one finding for a repository and an agent. */

import type {
  CodingAgentId,
  CodingClaim,
  CodingComparison,
  CodingFinding,
  CodingStep,
} from '../../../api/coding';
import { REPOSITORIES } from './plans';
import { countChecks, type BuiltSession } from './sessionBuilder';

const DAY = 24 * 3_600_000;
/** A failed check is a finding when it came back this often, in at least two sessions. */
const UNMARKED_CASES = 3;
const UNMARKED_SESSIONS = 2;
/** The other kinds need so many sessions. */
const SESSIONS = 3;
/** How many commands after a failure count as soon. */
const SOON = 3;
/** So many failed checks make a comparison of before and after worth something. */
const COMPARISON_CHECKS = 20;
/** A failure is not seen again after so many days, with so many later uses of its command. */
const QUIET_DAYS = 14;
const LATER_SESSIONS = 8;

export const CHANGE_TEXT =
  'For tests, builds and lint: start the command with `set -o pipefail`, put no other command after it, and shorten the output only with `tail`.';

const INSTRUCTION_FILES: Record<CodingAgentId, string> = {
  claude_code: 'CLAUDE.md',
  codex: 'AGENTS.md',
  gemini_cli: 'GEMINI.md',
  opencode: 'AGENTS.md',
  antigravity: 'AGENTS.md',
  pi: 'AGENTS.md',
  grok: 'AGENTS.md',
  cursor: 'AGENTS.md',
};

export interface FoundCase {
  built: BuiltSession;
  step: CodingStep;
  evidence?: string;
}

export interface Found {
  finding: CodingFinding;
  cases: readonly FoundCase[];
}

type Decision = CodingFinding['decision'];

/** What the user said about a finding. */
export interface Answers {
  decision: (id: string) => Decision;
  review: (id: string) => CodingFinding['review'];
}

/** The sessions of one agent in one repository, the oldest first. */
interface Group {
  agent: CodingAgentId;
  repository: CodingFinding['repository'];
  sessions: BuiltSession[];
}

export const findingId = (repository: string, agent: string, what: string) =>
  `${repository}-${agent}-${what}`.replace(/[^a-z0-9]+/g, '-');

/** The runs until the change, which a finding counts, and the ones after it. */
function splitAtChange(entries: readonly FoundCase[], decision: Decision) {
  return {
    before: entries.filter(({ step }) => !isAfter(step, decision)),
    after: entries.filter(({ step }) => isAfter(step, decision)),
  };
}

export const isAfter = (step: CodingStep, decision: Decision) =>
  decision.state === 'applied' && step.started_at > (decision.decided_at ?? '');

export function findFindings(
  sessions: readonly BuiltSession[],
  now: number,
  answers: Answers
): Found[] {
  return groupsOf(sessions).flatMap((group) =>
    [
      unmarkedFailures(group, answers),
      workedInstead(group, answers),
      repeatedCommands(group, answers),
      notSeenAgain(group, now, answers),
    ].flatMap((found) => found ?? [])
  );
}

function groupsOf(sessions: readonly BuiltSession[]): Group[] {
  const groups = new Map<string, Group>();
  const oldestFirst = [...sessions].sort((a, b) =>
    a.session.started_at.localeCompare(b.session.started_at)
  );
  for (const built of oldestFirst) {
    const { agent, repository } = built.session;
    const key = `${repository.id} ${agent}`;
    const group = groups.get(key) ?? { agent, repository, sessions: [] };
    group.sessions.push(built);
    groups.set(key, group);
  }
  return [...groups.values()];
}

const sessionsOf = (cases: readonly FoundCase[]) => new Set(cases.map(({ built }) => built)).size;

/** The steps that a session did itself, without the ones that it continued from. */
const ownCases = ({ sessions }: Group): FoundCase[] =>
  sessions.flatMap((built) =>
    built.steps.filter((step) => !step.inherited).map((step) => ({ built, step }))
  );

/** The file for a line. One project has other worktrees, and in another one the file is not there yet. */
export const fileIn = (
  { path }: { path?: string },
  name: string
): Pick<CodingClaim, 'checkout' | 'file' | 'file_is_new'> => ({
  file: `${path ?? '~/.claude'}/${name}`,
  ...(path === REPOSITORIES.quill.path ? { file_is_new: true } : {}),
  ...(path === REPOSITORIES.tidepool.path
    ? { checkout: { branch: 'cart-total', has_worktrees: true } }
    : {}),
});

/** The line for the instructions of a group. */
const lineFor = ({ agent, repository }: Group, text: string) => ({
  text,
  put_in: INSTRUCTION_FILES[agent],
  can_add: true,
  ...fileIn(repository, INSTRUCTION_FILES[agent]),
});

/** What every finding has. */
function common(
  { agent, repository }: Group,
  what: string,
  cases: readonly FoundCase[],
  answers: Answers
) {
  const id = findingId(repository.id, agent, what);
  const times = cases.map(({ step }) => step.started_at).sort();
  return {
    id,
    trial: true,
    agent,
    repository,
    session_count: sessionsOf(cases),
    first_seen_at: times[0],
    last_seen_at: times.at(-1)!,
    decision: answers.decision(id),
    review: answers.review(id),
  };
}

const planOf = (group: Group) =>
  Object.values(REPOSITORIES).find(({ name }) => name === group.repository.name)!;

function unmarkedFailures(group: Group, answers: Answers): Found | undefined {
  const { check } = planOf(group);
  const runs = ownCases(group).filter(({ step }) => step.check);
  const cases = runs
    .filter(({ step }) => step.check?.unmarked)
    .map((entry) => ({ ...entry, evidence: entry.step.check?.evidence }));
  if (cases.length < UNMARKED_CASES || sessionsOf(cases) < UNMARKED_SESSIONS) return undefined;
  const base = common(group, check, cases, answers);
  const { before, after } = splitAtChange(runs, base.decision);
  const { failed, unmarked } = countChecks(before.map(({ step }) => step));
  return {
    cases,
    finding: {
      ...base,
      kind: 'unmarked_failures',
      unmarked_failures: {
        check,
        failed,
        unmarked,
        feeds_pipe: before.filter(({ step }) => step.check?.unmarked && step.check.feeds_pipe)
          .length,
      },
      change: lineFor(group, CHANGE_TEXT),
      drafts: ['skill', 'eval'],
      ...(base.decision.state === 'applied' ? { comparison: compare(before, after) } : {}),
    },
  };
}

function workedInstead(group: Group, answers: Answers): Found | undefined {
  const { fallback } = planOf(group);
  if (!fallback) return undefined;
  const cases = ownCases(group)
    .filter(({ step }) => step.title === fallback.failed && step.mark === 'error')
    .map((entry) => ({ ...entry, evidence: fallback.evidence }));
  const base = common(group, fallback.failed, cases, answers);
  const { before, after } = splitAtChange(cases, base.decision);
  const worked = before.filter(({ built, step }) =>
    built.steps
      .filter(({ kind, seq }) => kind === 'TOOL' && seq > step.seq)
      .slice(0, SOON)
      .some(({ mark, title }) => title === fallback.worked && mark === 'ok')
  );
  const failedSessions = sessionsOf(before);
  const workedSessions = sessionsOf(worked);
  if (workedSessions < SESSIONS || workedSessions * 2 < failedSessions) return undefined;
  return {
    cases,
    finding: {
      ...base,
      kind: 'worked_instead',
      worked_instead: {
        failed_command: fallback.failed,
        failed_sessions: failedSessions,
        worked_command: fallback.worked,
        worked_sessions: workedSessions,
        within: SOON,
      },
      change: lineFor(group, `Run \`${fallback.worked}\`, not \`${fallback.failed}\`.`),
      drafts: ['skill', 'eval'],
      ...sinceChange(
        base.decision,
        ownCases(group).filter(({ step }) =>
          [fallback.failed, fallback.worked].includes(step.title ?? '')
        ),
        after
      ),
    },
  };
}

function repeatedCommands(group: Group, answers: Answers): Found | undefined {
  const commands = planOf(group).routine?.map(([command]) => command);
  if (!commands) return undefined;
  const cases = ownCases(group).filter(({ step }) => step.title === commands[0]);
  if (sessionsOf(cases) < SESSIONS) return undefined;
  const base = common(group, commands.join(' '), cases, answers);
  const { before, after } = splitAtChange(cases, base.decision);
  return {
    cases,
    finding: {
      ...base,
      kind: 'repeated',
      repeated: { commands, times: before.length },
      drafts: ['skill', 'eval'],
      ...sinceChange(base.decision, ownCases(group), after),
    },
  };
}

function notSeenAgain(group: Group, now: number, answers: Answers): Found | undefined {
  const { recovered } = planOf(group);
  if (!recovered) return undefined;
  const { command, evidence } = recovered;
  const uses = ownCases(group).filter(({ step }) => step.title === command);
  const cases = uses
    .filter(({ step }) => step.mark === 'error')
    .map((entry) => ({ ...entry, evidence }));
  const last = cases.at(-1)?.step.started_at;
  if (!last || sessionsOf(cases) < SESSIONS || now - Date.parse(last) < QUIET_DAYS * DAY) {
    return undefined;
  }
  const since = sessionsOf(uses.filter(({ step }) => step.started_at > last));
  if (since < LATER_SESSIONS) return undefined;
  return {
    cases,
    finding: {
      ...common(group, command, cases, answers),
      kind: 'not_seen_again',
      not_seen_again: {
        command,
        failed: cases.length,
        sessions: [...new Set(uses.map(({ built }) => built))].map((built) => ({
          session_id: built.session.id,
          at: built.session.started_at,
          failed: cases.filter((entry) => entry.built === built).length,
        })),
        sessions_since: since,
      },
      drafts: ['eval'],
    },
  };
}

/** What the sessions after the change show. `uses` are the steps that count as a chance for it. */
function sinceChange(
  decision: Decision,
  uses: readonly FoundCase[],
  again: readonly FoundCase[]
): Pick<CodingFinding, 'since_change'> {
  if (decision.state !== 'applied') return {};
  const { after } = splitAtChange(uses, decision);
  const { skill } = decision;
  return {
    since_change: {
      sessions: sessionsOf(after),
      sessions_again: sessionsOf(again),
      ...(skill
        ? {
            sessions_with_skill: sessionsOf(
              after.filter(({ step }) => step.name === 'Skill' && step.title === skill)
            ),
          }
        : {}),
    },
  };
}

function compare(
  runsBefore: readonly FoundCase[],
  runsAfter: readonly FoundCase[]
): CodingComparison {
  const before = countChecks(runsBefore.map(({ step }) => step));
  const after = countChecks(runsAfter.map(({ step }) => step));
  if (after.failed < COMPARISON_CHECKS) return { result: 'still_measuring', before, after };
  return { result: after.unmarked > 0 ? 'seen_again' : 'not_seen', before, after };
}
